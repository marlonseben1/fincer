// Package comprovantes guarda o registro de cada comprovante recebido e o estado do processamento.
package comprovantes

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

type Status string

const (
	StatusRecebido    Status = "recebido"
	StatusProcessando Status = "processando"
	StatusProcessado  Status = "processado"
	StatusErro        Status = "erro"
)

type Origem string

const (
	OrigemSlack Origem = "slack"
	OrigemPasta Origem = "pasta" // arquivo colocado direto em entrada/ (ex.: via Tailscale + SMB)
)

type Comprovante struct {
	ID            int64
	Hash          string
	Arquivo       string
	NomeOriginal  string
	Origem        Origem
	Status        Status
	Tentativas    int
	SlackCanal    string
	SlackTS       string
	SlackThreadTS string
	Texto         string
	Erro          string
	TipoDetectado string // nubank.Tipo; "" = ainda não interpretado
	Dados         string // JSON rótulo → valor do que foi lido; "" = ainda não interpretado
	IDTransacao   string // ID da transação no banco, quando lido
	CriadoEm      time.Time
	AtualizadoEm  time.Time
}

var ErrNaoEncontrado = errors.New("comprovante não encontrado")

// Layout de largura fixa: ordenar o texto equivale a ordenar no tempo.
const layoutData = "2006-01-02T15:04:05.000000000Z07:00"

type Repo struct {
	db    *sql.DB
	agora func() time.Time
}

func NovoRepo(db *sql.DB) *Repo {
	return &Repo{db: db, agora: time.Now}
}

const colunas = `id, hash, arquivo, nome_original, origem, status, tentativas,
	slack_canal, slack_ts, slack_thread_ts, texto, erro, tipo_detectado, dados, id_transacao,
	criado_em, atualizado_em`

// BuscarPorHash devolve o comprovante com esse hash, se existir.
func (r *Repo) BuscarPorHash(ctx context.Context, hash string) (Comprovante, bool, error) {
	row := r.db.QueryRowContext(ctx, `SELECT `+colunas+` FROM comprovantes WHERE hash = ?`, hash)
	c, err := scan(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Comprovante{}, false, nil
	}
	if err != nil {
		return Comprovante{}, false, fmt.Errorf("buscar comprovante: %w", err)
	}
	return c, true, nil
}

// CriarSeNovo insere o comprovante, a menos que já exista outro com o mesmo hash.
// Devolve criado = false nesse caso, sem erro (o Slack e a pasta podem trazer o mesmo arquivo juntos).
func (r *Repo) CriarSeNovo(ctx context.Context, c *Comprovante) (criado bool, err error) {
	agora := r.agora().UTC()
	var id int64
	err = r.db.QueryRowContext(ctx, `
		INSERT INTO comprovantes (hash, arquivo, nome_original, origem, status, tentativas,
			slack_canal, slack_ts, slack_thread_ts, texto, erro, criado_em, atualizado_em)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (hash) DO NOTHING
		RETURNING id`,
		c.Hash, c.Arquivo, c.NomeOriginal, c.Origem, c.Status, c.Tentativas,
		c.SlackCanal, c.SlackTS, c.SlackThreadTS, c.Texto, c.Erro,
		formatar(agora), formatar(agora)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("criar comprovante: %w", err)
	}
	c.ID, c.CriadoEm, c.AtualizadoEm = id, agora, agora
	return true, nil
}

// Atualizar grava os campos mutáveis do comprovante.
func (r *Repo) Atualizar(ctx context.Context, c *Comprovante) error {
	agora := r.agora().UTC()
	res, err := r.db.ExecContext(ctx, `
		UPDATE comprovantes
		SET origem = ?, status = ?, tentativas = ?, slack_canal = ?, slack_ts = ?, slack_thread_ts = ?,
		    texto = ?, erro = ?, tipo_detectado = ?, dados = ?, id_transacao = ?, atualizado_em = ?
		WHERE id = ?`,
		c.Origem, c.Status, c.Tentativas, c.SlackCanal, c.SlackTS, c.SlackThreadTS,
		c.Texto, c.Erro, c.TipoDetectado, c.Dados, c.IDTransacao, formatar(agora), c.ID)
	if err != nil {
		return fmt.Errorf("atualizar comprovante %d: %w", c.ID, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return fmt.Errorf("atualizar comprovante %d: %w", c.ID, ErrNaoEncontrado)
	}
	c.AtualizadoEm = agora
	return nil
}

// Remover apaga o registro (usado para desfazer um recebimento que falhou no meio).
func (r *Repo) Remover(ctx context.Context, id int64) error {
	if _, err := r.db.ExecContext(ctx, `DELETE FROM comprovantes WHERE id = ?`, id); err != nil {
		return fmt.Errorf("remover comprovante %d: %w", id, err)
	}
	return nil
}

// PendentesNaMensagem conta os comprovantes de uma mensagem do Slack que ainda não terminaram.
func (r *Repo) PendentesNaMensagem(ctx context.Context, canal, ts string) (int, error) {
	var n int
	err := r.db.QueryRowContext(ctx, `
		SELECT count(*) FROM comprovantes
		WHERE slack_canal = ? AND slack_ts = ? AND status IN ('recebido', 'processando')`,
		canal, ts).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("contar pendentes: %w", err)
	}
	return n, nil
}

func scan(row *sql.Row) (Comprovante, error) {
	var c Comprovante
	var criado, atualizado string
	err := row.Scan(&c.ID, &c.Hash, &c.Arquivo, &c.NomeOriginal, &c.Origem, &c.Status, &c.Tentativas,
		&c.SlackCanal, &c.SlackTS, &c.SlackThreadTS, &c.Texto, &c.Erro,
		&c.TipoDetectado, &c.Dados, &c.IDTransacao, &criado, &atualizado)
	if err != nil {
		return c, err
	}
	if c.CriadoEm, err = time.Parse(layoutData, criado); err != nil {
		return c, err
	}
	c.AtualizadoEm, err = time.Parse(layoutData, atualizado)
	return c, err
}

func formatar(t time.Time) string { return t.UTC().Format(layoutData) }
