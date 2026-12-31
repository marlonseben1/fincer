// Package lancamentos guarda os lançamentos financeiros e o que eles referenciam
// (conta, categoria e favorecido). Saldos e totais são sempre calculados a partir daqui.
package lancamentos

import (
	"context"
	"database/sql"
	"fmt"
	"time"
	_ "time/tzdata" // fuso embutido: não depende do tzdata do sistema

	"github.com/marlonseben1/fincer/internal/erros"
)

type Tipo string

const (
	TipoIndefinido Tipo = "" // direção desconhecida (NULL no banco); não pode ser confirmado
	Receita        Tipo = "receita"
	Despesa        Tipo = "despesa"
	Transferencia  Tipo = "transferencia"
)

type Status string

const (
	Pendente   Status = "pendente"
	Confirmado Status = "confirmado"
	Ignorado   Status = "ignorado"
)

type Meio string

const (
	Pix    Meio = "pix"
	Debito Meio = "debito"
)

// Todo comprovante lido hoje é do Nubank.
const contaComprovantes = "Nubank"

// Conta do outro lado de toda transferência marcada por reação (aplicação ou resgate).
const contaInvestimentos = "Investimentos"

// Mesmo layout de comprovantes: largura fixa, ordenar o texto equivale a ordenar no tempo.
const layoutData = "2006-01-02T15:04:05.000000000Z07:00"

// Fuso de Lancamento.Data e dos meses do resumo.
var Fuso = func() *time.Location {
	loc, err := time.LoadLocation("America/Sao_Paulo")
	if err != nil {
		panic(err) // impossível com time/tzdata embutido
	}
	return loc
}()

type Categoria struct {
	ID    int64 // 0 = sem categoria
	Nome  string
	Emoji string // shortname do Slack sem os dois-pontos
}

type Lancamento struct {
	ID               int64
	Tipo             Tipo
	Status           Status
	Valor            int64  // centavos; negativo só no ajuste que baixa o saldo
	Data             string // AAAA-MM-DD em America/Sao_Paulo
	Descricao        string
	Meio             Meio // "" só no ajuste
	ContaID          int64
	ContaNome        string
	ContaDestinoID   int64     // só em transferência; 0 nos outros tipos
	ContaDestinoNome string    // só em transferência
	FavorecidoID     int64     // 0 = sem favorecido
	FavorecidoNome   string    // como no primeiro comprovante dele; "" = sem favorecido
	Categoria        Categoria // sugerida ou escolhida; ID 0 = sem categoria
	IDExterno        string
	ComprovanteID    int64
	SlackCanal       string
	SlackTS          string // mensagem do bot com o resumo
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
		return l, false, erros.Wrap(err, "iniciar transação")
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
		return l, false, erros.Wrap(err, "buscar conta %s", contaComprovantes)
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
		if err != nil && !erros.Is(err, sql.ErrNoRows) {
			return l, false, erros.Wrap(err, "buscar categoria padrão")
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
		return l, false, erros.Wrap(err, "criar lançamento")
	}
	if l, _, err = buscar(ctx, tx, `l.id = ?`, id); err != nil {
		return l, false, err
	}
	if err := tx.Commit(); err != nil {
		return l, false, erros.Wrap(err, "gravar lançamento")
	}
	return l, false, nil
}

// GravarMensagem guarda a mensagem do Slack com o resumo do lançamento (onde o usuário vai reagir).
func (r *Repo) GravarMensagem(ctx context.Context, id int64, canal, ts string) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE lancamentos SET slack_canal = ?, slack_ts = ?, atualizado_em = ? WHERE id = ?`,
		canal, ts, r.agora().UTC().Format(layoutData), id)
	if err != nil {
		return erros.Wrap(err, "gravar mensagem do lançamento %d", id)
	}
	return nil
}

// Emojis com significado fixo (shortname do Slack). Os de categoria ficam em categorias.emoji.
const (
	EmojiInverter      = "repeat"           // receita ↔ despesa, ou o sentido da transferência
	EmojiTransferencia = "left_right_arrow" // transferência entre a conta do comprovante e Investimentos
	EmojiIgnorar       = "no_entry_sign"    // fora das contas
)

// Reacao é o efeito de um emoji sobre o lançamento de uma mensagem do Slack.
type Reacao struct {
	Lancamento Lancamento // como ficou; ID 0 se a reação não chegou a um lançamento
	Mudou      bool       // o estado mudou: o resumo precisa ser reescrito
	Aviso      string     // frase completa para o usuário quando a reação não pôde valer; "" nos outros casos
	ThreadTS   string     // thread do comprovante, onde publicar o aviso
	Dados      string     // comprovantes.dados (campos lidos, em JSON), para reescrever o resumo
}

// AplicarReacao aplica o emoji que o usuário pôs (adicionada) ou tirou da mensagem canal/ts, que
// pode ser o resumo do bot (lancamentos.slack_ts) ou a mensagem original com a imagem
// (comprovantes.slack_ts). A original só vale se tiver um comprovante só.
//
// Regras: a última reação vence; tirar uma reação só desfaz o efeito dela se ele ainda vale.
// Categoria e transferência confirmam; 🔁 inverte ao pôr e ao tirar (é a única que não é
// idempotente: o chamador descarta eventos repetidos).
//
// Erros: erros.ErrEmojiDesconhecido e erros.ErrSemLancamento quando não há nada a fazer.
func (r *Repo) AplicarReacao(ctx context.Context, canal, ts, emoji string, adicionada bool) (Reacao, error) {
	var res Reacao
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return res, erros.Wrap(err, "iniciar transação")
	}
	defer tx.Rollback()

	// Com uma conexão só (db.Abrir), tudo aqui dentro precisa usar tx, nunca r.db.
	var cat Categoria
	var catTipo Tipo
	switch emoji {
	case EmojiInverter, EmojiTransferencia, EmojiIgnorar:
	default:
		err := tx.QueryRowContext(ctx, `
			SELECT id, nome, emoji, tipo FROM categorias WHERE emoji = ? AND arquivada_em IS NULL`,
			emoji).Scan(&cat.ID, &cat.Nome, &cat.Emoji, &catTipo)
		if erros.Is(err, sql.ErrNoRows) {
			return res, erros.ErrEmojiDesconhecido
		}
		if err != nil {
			return res, erros.Wrap(err, "buscar categoria do emoji %s", emoji)
		}
	}

	// Qual lançamento: primeiro o resumo do bot; senão, a mensagem original.
	l, achou, err := buscar(ctx, tx, `l.slack_canal = ? AND l.slack_ts = ?`, canal, ts)
	if err != nil {
		return res, err
	}
	if achou {
		err = tx.QueryRowContext(ctx, `
			SELECT coalesce(nullif(slack_thread_ts, ''), slack_ts), dados FROM comprovantes WHERE id = ?`,
			l.ComprovanteID).Scan(&res.ThreadTS, &res.Dados)
		if err != nil && !erros.Is(err, sql.ErrNoRows) {
			return res, erros.Wrap(err, "buscar thread do lançamento %d", l.ID)
		}
	} else {
		var n int
		var compID int64
		var emAndamento bool
		err := tx.QueryRowContext(ctx, `
			SELECT count(*), coalesce(min(id), 0), coalesce(max(status IN ('recebido', 'processando')), 0),
			       coalesce(min(nullif(slack_thread_ts, '')), min(slack_ts), ''), coalesce(min(dados), '')
			FROM comprovantes WHERE slack_canal = ? AND slack_ts = ?`,
			canal, ts).Scan(&n, &compID, &emAndamento, &res.ThreadTS, &res.Dados)
		if err != nil {
			return res, erros.Wrap(err, "buscar comprovantes da mensagem")
		}
		switch {
		case n == 0:
			return res, erros.ErrSemLancamento
		case n > 1:
			if adicionada {
				res.Aviso = fmt.Sprintf("Esta mensagem tem %d comprovantes. Reaja na resposta de cada um, aqui na thread.", n)
			}
			return res, nil
		}
		if l, achou, err = buscar(ctx, tx, `l.comprovante_id = ?`, compID); err != nil {
			return res, err
		}
		if !achou {
			switch {
			case !adicionada:
			case emAndamento:
				res.Aviso = "Ainda estou lendo este comprovante. Reaja de novo quando o resumo aparecer aqui na thread."
			default:
				res.Aviso = "Este comprovante não gerou lançamento novo, então a reação aqui não muda nada."
			}
			return res, nil
		}
	}
	res.Lancamento = l

	var investimentos int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM contas WHERE nome = ?`, contaInvestimentos).Scan(&investimentos); err != nil {
		return res, erros.Wrap(err, "buscar conta %s", contaInvestimentos)
	}
	// Direção do dinheiro em relação à conta do comprovante, que é o lado que não é Investimentos.
	entrada := l.Tipo == Receita || (l.Tipo == Transferencia && l.ContaID == investimentos)
	saida := l.Tipo == Despesa || (l.Tipo == Transferencia && l.ContaID != investimentos)
	base := l.ContaID
	if l.Tipo == Transferencia && l.ContaID == investimentos {
		base = l.ContaDestinoID
	}

	type estado struct {
		tipo                      Tipo
		status                    Status
		categoria, conta, destino int64
	}
	antes := estado{l.Tipo, l.Status, l.Categoria.ID, l.ContaID, l.ContaDestinoID}
	novo := antes
	desconfirmar := func() {
		if novo.status == Confirmado {
			novo.status = Pendente
		}
	}
	aprender := false

	switch {
	case emoji == EmojiIgnorar && adicionada:
		novo.status = Ignorado
	case emoji == EmojiIgnorar:
		if novo.status == Ignorado {
			novo.status = Pendente
		}
	case emoji == EmojiTransferencia && adicionada:
		if l.Tipo != Transferencia {
			novo = estado{Transferencia, Confirmado, 0, base, investimentos}
			if entrada {
				novo.conta, novo.destino = investimentos, base
			}
		}
	case emoji == EmojiTransferencia:
		if l.Tipo == Transferencia {
			novo.tipo, novo.conta, novo.destino = Despesa, base, 0
			if entrada {
				novo.tipo = Receita
			}
			desconfirmar()
		}
	case emoji == EmojiInverter:
		switch l.Tipo {
		case TipoIndefinido:
			if adicionada {
				res.Aviso = "Não sei se este lançamento é receita ou despesa, então não há o que inverter. " +
					"Reaja com uma categoria para definir."
			}
		case Transferencia:
			novo.conta, novo.destino = l.ContaDestinoID, l.ContaID
		default:
			novo.tipo, novo.categoria = Receita, 0
			if l.Tipo == Receita {
				novo.tipo = Despesa
			}
			desconfirmar()
		}
	case adicionada: // categoria
		if (catTipo == Despesa && entrada) || (catTipo == Receita && saida) {
			oQue := map[Tipo]string{Receita: "uma receita", Despesa: "uma despesa"}[l.Tipo]
			if l.Tipo == Transferencia {
				oQue = fmt.Sprintf("uma transferência de %s para %s", l.ContaNome, l.ContaDestinoNome)
			}
			res.Aviso = fmt.Sprintf(":%s: %s é uma categoria de %s, mas este lançamento é %s, então não a apliquei. "+
				"Se a direção estiver errada, reaja com :%s: e depois tire e ponha :%s: de novo.",
				cat.Emoji, cat.Nome, catTipo, oQue, EmojiInverter, cat.Emoji)
		} else {
			novo = estado{catTipo, Confirmado, cat.ID, base, 0}
			aprender = true
		}
	default: // categoria tirada
		if l.Categoria.ID == cat.ID {
			novo.categoria = 0
			desconfirmar()
		}
	}

	agora := r.agora().UTC().Format(layoutData)
	if novo != antes {
		_, err := tx.ExecContext(ctx, `
			UPDATE lancamentos
			SET tipo = ?, status = ?, categoria_id = ?, conta_id = ?, conta_destino_id = ?,
			    confirmado_em = CASE WHEN ? = 'confirmado' THEN coalesce(confirmado_em, ?) END,
			    atualizado_em = ?
			WHERE id = ?`,
			sql.NullString{String: string(novo.tipo), Valid: novo.tipo != TipoIndefinido}, novo.status,
			sql.NullInt64{Int64: novo.categoria, Valid: novo.categoria != 0}, novo.conta,
			sql.NullInt64{Int64: novo.destino, Valid: novo.destino != 0},
			novo.status, agora, agora, l.ID)
		if err != nil {
			return res, erros.Wrap(err, "atualizar lançamento %d", l.ID)
		}
	}
	if aprender && l.FavorecidoID != 0 {
		_, err := tx.ExecContext(ctx, `
			UPDATE favorecidos SET categoria_padrao_id = ?, atualizado_em = ?
			WHERE id = ? AND categoria_padrao_id IS NOT ?`, cat.ID, agora, l.FavorecidoID, cat.ID)
		if err != nil {
			return res, erros.Wrap(err, "guardar categoria padrão do favorecido %d", l.FavorecidoID)
		}
	}
	if res.Lancamento, _, err = buscar(ctx, tx, `l.id = ?`, l.ID); err != nil {
		return res, err
	}
	if err := tx.Commit(); err != nil {
		return res, erros.Wrap(err, "gravar reação")
	}
	res.Mudou = res.Lancamento != l
	return res, nil
}

// favorecido devolve o id do favorecido com esse nome normalizado, criando-o se preciso.
func favorecido(ctx context.Context, tx *sql.Tx, f Favorecido, agora string) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM favorecidos WHERE nome_normalizado = ?`, f.NomeNormalizado).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !erros.Is(err, sql.ErrNoRows) {
		return 0, erros.Wrap(err, "buscar favorecido")
	}
	err = tx.QueryRowContext(ctx, `
		INSERT INTO favorecidos (nome, nome_normalizado, documento, criado_em, atualizado_em)
		VALUES (?, ?, ?, ?, ?) RETURNING id`,
		f.Nome, f.NomeNormalizado, f.Documento, agora, agora).Scan(&id)
	if err != nil {
		return 0, erros.Wrap(err, "criar favorecido")
	}
	return id, nil
}

// colunasLancamento e deLancamento montam a consulta que camposLancamento lê.
const (
	colunasLancamento = `l.id, coalesce(l.tipo, ''), l.status, l.valor, l.data, l.descricao, l.meio,
		l.conta_id, co.nome, coalesce(l.conta_destino_id, 0), coalesce(cd.nome, ''),
		coalesce(l.favorecido_id, 0), coalesce(f.nome, ''),
		coalesce(c.id, 0), coalesce(c.nome, ''), coalesce(c.emoji, ''),
		l.id_externo, coalesce(l.comprovante_id, 0), l.slack_canal, l.slack_ts`
	deLancamento = `FROM lancamentos l
		JOIN contas co ON co.id = l.conta_id
		LEFT JOIN contas cd ON cd.id = l.conta_destino_id
		LEFT JOIN favorecidos f ON f.id = l.favorecido_id
		LEFT JOIN categorias c ON c.id = l.categoria_id`
)

func camposLancamento(l *Lancamento) []any {
	return []any{&l.ID, &l.Tipo, &l.Status, &l.Valor, &l.Data, &l.Descricao, &l.Meio,
		&l.ContaID, &l.ContaNome, &l.ContaDestinoID, &l.ContaDestinoNome,
		&l.FavorecidoID, &l.FavorecidoNome,
		&l.Categoria.ID, &l.Categoria.Nome, &l.Categoria.Emoji,
		&l.IDExterno, &l.ComprovanteID, &l.SlackCanal, &l.SlackTS}
}

func buscar(ctx context.Context, tx *sql.Tx, onde string, args ...any) (Lancamento, bool, error) {
	var l Lancamento
	err := tx.QueryRowContext(ctx, `SELECT `+colunasLancamento+` `+deLancamento+` WHERE `+onde, args...).
		Scan(camposLancamento(&l)...)
	if erros.Is(err, sql.ErrNoRows) {
		return l, false, nil
	}
	if err != nil {
		return l, false, erros.Wrap(err, "buscar lançamento")
	}
	return l, true, nil
}
