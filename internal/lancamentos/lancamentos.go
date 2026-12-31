// Package lancamentos guarda os lançamentos financeiros e o que eles referenciam
// (conta, categoria e favorecido). Saldos e totais são sempre calculados a partir daqui.
package lancamentos

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

type Tipo string

const (
	TipoIndefinido Tipo = "" // direção desconhecida (NULL no banco); só enquanto pendente
	Receita        Tipo = "receita"
	Despesa        Tipo = "despesa"
)

type Status string

const Pendente Status = "pendente"

type Meio string

const (
	Pix    Meio = "pix"
	Debito Meio = "debito"
)

// Todo comprovante lido hoje é do Nubank.
const contaComprovantes = "Nubank"

// Mesmo layout de comprovantes: largura fixa, ordenar o texto equivale a ordenar no tempo.
const layoutData = "2006-01-02T15:04:05.000000000Z07:00"

type Categoria struct {
	ID    int64 // 0 = sem categoria
	Nome  string
	Emoji string // shortname do Slack sem os dois-pontos
}

type Lancamento struct {
	ID            int64
	Tipo          Tipo
	Status        Status
	Valor         int64  // centavos
	Data          string // AAAA-MM-DD em America/Sao_Paulo
	Descricao     string
	Meio          Meio
	ContaID       int64
	FavorecidoID  int64     // 0 = sem favorecido
	Categoria     Categoria // sugerida ou escolhida; ID 0 = sem categoria
	IDExterno     string
	ComprovanteID int64
	SlackCanal    string
	SlackTS       string
}

type Favorecido struct {
	Nome            string // como veio no comprovante; "" = sem favorecido
	NomeNormalizado string // chave única (nubank.Normalizar)
	Documento       string // CPF/CNPJ só com dígitos; "" se desconhecido
}

// Novo é um lançamento lido de um comprovante, que entra como pendente.
type Novo struct {
	Tipo          Tipo // TipoIndefinido quando não deu para saber a direção
	Valor         int64
	Data          string
	Descricao     string
	Meio          Meio
	IDExterno     string // ID da transação no banco; "" se não foi lido
	ComprovanteID int64
	Favorecido    Favorecido
}

type Repo struct {
	db    *sql.DB
	agora func() time.Time
}

func NovoRepo(db *sql.DB) *Repo {
	return &Repo{db: db, agora: time.Now}
}

// CriarPendente cria o lançamento pendente de um comprovante, com o favorecido (criado se
// ainda não existe) e a categoria padrão dele como sugestão.
//
// Não cria nada se o lançamento já existe:
//   - do mesmo comprovante (o processo caiu antes de terminar): devolve ele, duplicado = false;
//   - de outro comprovante com o mesmo ID de transação: devolve o existente, duplicado = true.
func (r *Repo) CriarPendente(ctx context.Context, n Novo) (l Lancamento, duplicado bool, err error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return l, false, fmt.Errorf("iniciar transação: %w", err)
	}
	defer tx.Rollback()

	// Com uma conexão só (db.Abrir), tudo aqui dentro precisa usar tx, nunca r.db.
	if l, achou, err := buscar(ctx, tx, `l.comprovante_id = ?`, n.ComprovanteID); err != nil || achou {
		return l, false, err
	}
	if n.IDExterno != "" {
		if l, achou, err := buscar(ctx, tx, `l.origem = 'comprovante' AND l.id_externo = ?`, n.IDExterno); err != nil || achou {
			return l, achou, err
		}
	}

	agora := r.agora().UTC().Format(layoutData)
	var contaID int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM contas WHERE nome = ?`, contaComprovantes).Scan(&contaID); err != nil {
		return l, false, fmt.Errorf("buscar conta %s: %w", contaComprovantes, err)
	}

	var favorecidoID, categoriaID sql.NullInt64
	if n.Favorecido.NomeNormalizado != "" {
		id, err := favorecido(ctx, tx, n.Favorecido, agora)
		if err != nil {
			return l, false, err
		}
		favorecidoID = sql.NullInt64{Int64: id, Valid: true}
		err = tx.QueryRowContext(ctx, `
			SELECT c.id FROM favorecidos f JOIN categorias c ON c.id = f.categoria_padrao_id
			WHERE f.id = ? AND c.tipo = ? AND c.arquivada_em IS NULL`, id, n.Tipo).Scan(&categoriaID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return l, false, fmt.Errorf("buscar categoria padrão: %w", err)
		}
	}

	tipo := sql.NullString{String: string(n.Tipo), Valid: n.Tipo != TipoIndefinido}
	var id int64
	err = tx.QueryRowContext(ctx, `
		INSERT INTO lancamentos (tipo, status, valor, data, descricao, meio, conta_id, categoria_id,
			favorecido_id, origem, id_externo, comprovante_id, criado_em, atualizado_em)
		VALUES (?, 'pendente', ?, ?, ?, ?, ?, ?, ?, 'comprovante', ?, ?, ?, ?)
		RETURNING id`,
		tipo, n.Valor, n.Data, n.Descricao, n.Meio, contaID, categoriaID,
		favorecidoID, n.IDExterno, n.ComprovanteID, agora, agora).Scan(&id)
	if err != nil {
		return l, false, fmt.Errorf("criar lançamento: %w", err)
	}
	if l, _, err = buscar(ctx, tx, `l.id = ?`, id); err != nil {
		return l, false, err
	}
	if err := tx.Commit(); err != nil {
		return l, false, fmt.Errorf("gravar lançamento: %w", err)
	}
	return l, false, nil
}

// GravarMensagem guarda a mensagem do Slack com o resumo do lançamento (onde o usuário vai reagir).
func (r *Repo) GravarMensagem(ctx context.Context, id int64, canal, ts string) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE lancamentos SET slack_canal = ?, slack_ts = ?, atualizado_em = ? WHERE id = ?`,
		canal, ts, r.agora().UTC().Format(layoutData), id)
	if err != nil {
		return fmt.Errorf("gravar mensagem do lançamento %d: %w", id, err)
	}
	return nil
}

// favorecido devolve o id do favorecido com esse nome normalizado, criando-o se preciso.
func favorecido(ctx context.Context, tx *sql.Tx, f Favorecido, agora string) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM favorecidos WHERE nome_normalizado = ?`, f.NomeNormalizado).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("buscar favorecido: %w", err)
	}
	err = tx.QueryRowContext(ctx, `
		INSERT INTO favorecidos (nome, nome_normalizado, documento, criado_em, atualizado_em)
		VALUES (?, ?, ?, ?, ?) RETURNING id`,
		f.Nome, f.NomeNormalizado, f.Documento, agora, agora).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("criar favorecido: %w", err)
	}
	return id, nil
}

func buscar(ctx context.Context, tx *sql.Tx, onde string, args ...any) (Lancamento, bool, error) {
	var l Lancamento
	err := tx.QueryRowContext(ctx, `
		SELECT l.id, coalesce(l.tipo, ''), l.status, l.valor, l.data, l.descricao, l.meio, l.conta_id,
		       coalesce(l.favorecido_id, 0), coalesce(c.id, 0), coalesce(c.nome, ''), coalesce(c.emoji, ''),
		       l.id_externo, coalesce(l.comprovante_id, 0), l.slack_canal, l.slack_ts
		FROM lancamentos l LEFT JOIN categorias c ON c.id = l.categoria_id
		WHERE `+onde, args...).Scan(
		&l.ID, &l.Tipo, &l.Status, &l.Valor, &l.Data, &l.Descricao, &l.Meio, &l.ContaID,
		&l.FavorecidoID, &l.Categoria.ID, &l.Categoria.Nome, &l.Categoria.Emoji,
		&l.IDExterno, &l.ComprovanteID, &l.SlackCanal, &l.SlackTS)
	if errors.Is(err, sql.ErrNoRows) {
		return l, false, nil
	}
	if err != nil {
		return l, false, fmt.Errorf("buscar lançamento: %w", err)
	}
	return l, true, nil
}
