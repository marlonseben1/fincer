package lancamentos

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/marlonseben1/fincer/internal/comprovantes"
	"github.com/marlonseben1/fincer/internal/db"
	"github.com/marlonseben1/fincer/internal/erros"
)

type ambiente struct {
	conn  *sql.DB
	repo  *Repo
	comps *comprovantes.Repo
}

func novoAmbiente(t *testing.T) *ambiente {
	t.Helper()
	conn, err := db.Abrir(context.Background(), filepath.Join(t.TempDir(), "teste.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return &ambiente{conn: conn, repo: NovoRepo(conn), comps: comprovantes.NovoRepo(conn)}
}

// comprovante cria o registro que o lançamento referencia (a FK é verificada).
func (a *ambiente) comprovante(t *testing.T) int64 {
	t.Helper()
	c := comprovantes.Comprovante{Hash: fmt.Sprint(t.Name(), a.contar(t, "comprovantes")),
		Origem: comprovantes.OrigemSlack, Status: comprovantes.StatusProcessando}
	c.Arquivo, c.NomeOriginal = c.Hash+".png", "x.png"
	if _, err := a.comps.CriarSeNovo(context.Background(), &c); err != nil {
		t.Fatal(err)
	}
	return c.ID
}

func (a *ambiente) contar(t *testing.T, tabela string) int {
	t.Helper()
	var n int
	if err := a.conn.QueryRow(`SELECT count(*) FROM ` + tabela).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func debito(comprovanteID int64, idExterno string) Novo {
	return Novo{Tipo: Despesa, Valor: 1400, Data: "2026-12-29", Meio: Debito, IDExterno: idExterno,
		ComprovanteID: comprovanteID,
		Favorecido:    Favorecido{Nome: "MP *LOJAEXEMPLO", NomeNormalizado: "mp *lojaexemplo"}}
}

func TestCriarPendente(t *testing.T) {
	a := novoAmbiente(t)
	ctx := context.Background()
	compID := a.comprovante(t)

	l, dup, err := a.repo.CriarPendente(ctx, debito(compID, "0a0a"))
	if err != nil || dup {
		t.Fatalf("dup=%v err=%v", dup, err)
	}
	if l.ID == 0 || l.Status != Pendente || l.Tipo != Despesa || l.Valor != 1400 || l.Data != "2026-12-29" ||
		l.Meio != Debito || l.IDExterno != "0a0a" || l.ComprovanteID != compID || l.FavorecidoID == 0 ||
		l.Categoria.ID != 0 || l.ContaNome != "Nubank" || l.ContaDestinoID != 0 || l.FavorecidoNome != "MP *LOJAEXEMPLO" {
		t.Fatalf("lançamento: %+v", l)
	}
	var conta, origem string
	a.conn.QueryRow(`SELECT c.nome, l.origem FROM lancamentos l JOIN contas c ON c.id = l.conta_id WHERE l.id = ?`, l.ID).Scan(&conta, &origem)
	if conta != "Nubank" || origem != "comprovante" {
		t.Fatalf("conta %q origem %q", conta, origem)
	}

	// Retomada: o mesmo comprovante não gera outro lançamento.
	l2, dup, err := a.repo.CriarPendente(ctx, debito(compID, "0a0a"))
	if err != nil || dup || l2.ID != l.ID {
		t.Fatalf("retomada: id=%d dup=%v err=%v", l2.ID, dup, err)
	}

	// Outro comprovante (outra imagem) da mesma transação: duplicado.
	l3, dup, err := a.repo.CriarPendente(ctx, debito(a.comprovante(t), "0a0a"))
	if err != nil || !dup || l3.ID != l.ID {
		t.Fatalf("duplicado: id=%d dup=%v err=%v", l3.ID, dup, err)
	}
	if n := a.contar(t, "lancamentos"); n != 1 {
		t.Fatalf("%d lançamentos, esperava 1", n)
	}
}

func TestSemIDExternoNaoDeduplica(t *testing.T) {
	a := novoAmbiente(t)
	for range 2 {
		if _, dup, err := a.repo.CriarPendente(context.Background(), debito(a.comprovante(t), "")); err != nil || dup {
			t.Fatalf("dup=%v err=%v", dup, err)
		}
	}
	if n := a.contar(t, "lancamentos"); n != 2 {
		t.Fatalf("%d lançamentos, esperava 2", n)
	}
}

func TestFavorecidoReaproveitadoECategoriaSugerida(t *testing.T) {
	a := novoAmbiente(t)
	ctx := context.Background()
	l1, _, err := a.repo.CriarPendente(ctx, debito(a.comprovante(t), "1"))
	if err != nil {
		t.Fatal(err)
	}
	a.conn.Exec(`UPDATE favorecidos SET categoria_padrao_id = (SELECT id FROM categorias WHERE emoji = 'hamburger')`)

	l2, _, err := a.repo.CriarPendente(ctx, debito(a.comprovante(t), "2"))
	if err != nil {
		t.Fatal(err)
	}
	if l2.FavorecidoID != l1.FavorecidoID || a.contar(t, "favorecidos") != 1 {
		t.Fatalf("favorecido deveria ser reaproveitado: %d %d", l1.FavorecidoID, l2.FavorecidoID)
	}
	if l2.Categoria != (Categoria{ID: l2.Categoria.ID, Nome: "Alimentação", Emoji: "hamburger"}) || l2.Categoria.ID == 0 {
		t.Fatalf("categoria sugerida: %+v", l2.Categoria)
	}

	// Categoria de despesa não é sugerida para receita (ex.: estorno da loja).
	receita := debito(a.comprovante(t), "3")
	receita.Tipo = Receita
	l3, _, err := a.repo.CriarPendente(ctx, receita)
	if err != nil || l3.Categoria.ID != 0 {
		t.Fatalf("receita não deveria receber categoria de despesa: %+v %v", l3.Categoria, err)
	}
}

func TestDirecaoDesconhecidaESemFavorecido(t *testing.T) {
	a := novoAmbiente(t)
	n := debito(a.comprovante(t), "x")
	n.Tipo, n.Meio, n.Favorecido = TipoIndefinido, Pix, Favorecido{}
	l, _, err := a.repo.CriarPendente(context.Background(), n)
	if err != nil {
		t.Fatal(err)
	}
	if l.Tipo != TipoIndefinido || l.FavorecidoID != 0 {
		t.Fatalf("lançamento: %+v", l)
	}
	var tipo sql.NullString
	a.conn.QueryRow(`SELECT tipo FROM lancamentos WHERE id = ?`, l.ID).Scan(&tipo)
	if tipo.Valid {
		t.Fatalf("tipo deveria ser NULL, veio %q", tipo.String)
	}
}

func TestGravarMensagem(t *testing.T) {
	a := novoAmbiente(t)
	ctx := context.Background()
	compID := a.comprovante(t)
	l, _, _ := a.repo.CriarPendente(ctx, debito(compID, "x"))
	if err := a.repo.GravarMensagem(ctx, l.ID, "C1", "123.456"); err != nil {
		t.Fatal(err)
	}
	l, _, _ = a.repo.CriarPendente(ctx, debito(compID, "x")) // devolve o existente
	if l.SlackCanal != "C1" || l.SlackTS != "123.456" {
		t.Fatalf("mensagem: %q %q", l.SlackCanal, l.SlackTS)
	}
}

// naMensagem cria um comprovante da mensagem original canal C1/ts e devolve o id.
func (a *ambiente) naMensagem(t *testing.T, ts string) int64 {
	t.Helper()
	c := comprovantes.Comprovante{Hash: fmt.Sprint(t.Name(), a.contar(t, "comprovantes")),
		Origem: comprovantes.OrigemSlack, Status: comprovantes.StatusProcessado, SlackCanal: "C1", SlackTS: ts}
	c.Arquivo, c.NomeOriginal = c.Hash+".png", "x.png"
	if _, err := a.comps.CriarSeNovo(context.Background(), &c); err != nil {
		t.Fatal(err)
	}
	return c.ID
}

// lancado cria o lançamento pendente de n numa mensagem original "orig-<id>" com resumo "resumo-<id>".
func (a *ambiente) lancado(t *testing.T, n Novo) Lancamento {
	t.Helper()
	ts := fmt.Sprint("orig-", a.contar(t, "comprovantes"))
	n.ComprovanteID = a.naMensagem(t, ts)
	l, _, err := a.repo.CriarPendente(context.Background(), n)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.repo.GravarMensagem(context.Background(), l.ID, "C1", "resumo-"+ts); err != nil {
		t.Fatal(err)
	}
	l.SlackCanal, l.SlackTS = "C1", "resumo-"+ts
	return l
}

func (a *ambiente) reagir(t *testing.T, l Lancamento, emoji string, adicionada bool) Reacao {
	t.Helper()
	res, err := a.repo.AplicarReacao(context.Background(), l.SlackCanal, l.SlackTS, emoji, adicionada)
	if err != nil {
		t.Fatalf("%s (%v): %v", emoji, adicionada, err)
	}
	return res
}

func (a *ambiente) confirmadoEm(t *testing.T, id int64) sql.NullString {
	t.Helper()
	var s sql.NullString
	a.conn.QueryRow(`SELECT confirmado_em FROM lancamentos WHERE id = ?`, id).Scan(&s)
	return s
}

func TestReacaoCategoriaConfirmaEAprende(t *testing.T) {
	a := novoAmbiente(t)
	l := a.lancado(t, debito(0, "1"))

	res := a.reagir(t, l, "hamburger", true)
	if !res.Mudou || res.Aviso != "" || res.Lancamento.Status != Confirmado || res.Lancamento.Categoria.Emoji != "hamburger" ||
		res.ThreadTS != "orig-0" || !a.confirmadoEm(t, l.ID).Valid {
		t.Fatalf("categoria: %+v", res)
	}
	var padrao string
	a.conn.QueryRow(`SELECT c.emoji FROM favorecidos f JOIN categorias c ON c.id = f.categoria_padrao_id`).Scan(&padrao)
	if padrao != "hamburger" {
		t.Fatalf("categoria padrão do favorecido: %q", padrao)
	}

	// Na mensagem original, a última categoria vence.
	res, err := a.repo.AplicarReacao(context.Background(), "C1", "orig-0", "shopping_trolley", true)
	if err != nil || !res.Mudou || res.Lancamento.Categoria.Emoji != "shopping_trolley" || res.Lancamento.Status != Confirmado {
		t.Fatalf("original: %+v %v", res, err)
	}
	// Repetida: nada muda.
	if res := a.reagir(t, l, "shopping_trolley", true); res.Mudou {
		t.Fatalf("repetida mudou: %+v", res)
	}

	// O próximo comprovante do mesmo favorecido já vem com a categoria aprendida.
	l2, _, _ := a.repo.CriarPendente(context.Background(), debito(a.comprovante(t), "2"))
	if l2.Categoria.Emoji != "shopping_trolley" || l2.Status != Pendente {
		t.Fatalf("sugestão: %+v", l2)
	}
}

func TestReacaoCategoriaIncompativel(t *testing.T) {
	a := novoAmbiente(t)
	n := debito(0, "1")
	n.Tipo = Receita
	l := a.lancado(t, n)
	res := a.reagir(t, l, "hamburger", true)
	if res.Mudou || !strings.Contains(res.Aviso, "categoria de despesa") || !strings.Contains(res.Aviso, "uma receita") ||
		res.Lancamento.Status != Pendente || res.Lancamento.Categoria.ID != 0 {
		t.Fatalf("incompatível: %+v", res)
	}
	if res := a.reagir(t, l, "hamburger", false); res.Mudou || res.Aviso != "" {
		t.Fatalf("tirar a recusada: %+v", res)
	}
}

func TestReacaoCategoriaDefineDirecaoDesconhecida(t *testing.T) {
	a := novoAmbiente(t)
	n := debito(0, "1")
	n.Tipo, n.Favorecido = TipoIndefinido, Favorecido{}
	l := a.lancado(t, n)
	res := a.reagir(t, l, "moneybag", true)
	if !res.Mudou || res.Lancamento.Tipo != Receita || res.Lancamento.Status != Confirmado || res.Lancamento.Categoria.Emoji != "moneybag" {
		t.Fatalf("direção pela categoria: %+v", res)
	}
}

func TestReacaoTirarCategoria(t *testing.T) {
	a := novoAmbiente(t)
	l := a.lancado(t, debito(0, "1"))
	a.reagir(t, l, "hamburger", true)
	if res := a.reagir(t, l, "shopping_trolley", false); res.Mudou {
		t.Fatalf("tirar outra categoria mudou: %+v", res)
	}
	res := a.reagir(t, l, "hamburger", false)
	if !res.Mudou || res.Lancamento.Status != Pendente || res.Lancamento.Categoria.ID != 0 || a.confirmadoEm(t, l.ID).Valid {
		t.Fatalf("tirar categoria: %+v", res)
	}
}

func TestReacaoInverter(t *testing.T) {
	a := novoAmbiente(t)
	l := a.lancado(t, debito(0, "1"))
	a.reagir(t, l, "hamburger", true)
	res := a.reagir(t, l, EmojiInverter, true)
	if res.Lancamento.Tipo != Receita || res.Lancamento.Categoria.ID != 0 || res.Lancamento.Status != Pendente {
		t.Fatalf("inverter: %+v", res)
	}
	if res := a.reagir(t, l, EmojiInverter, false); res.Lancamento.Tipo != Despesa || res.Lancamento.Status != Pendente {
		t.Fatalf("desinverter: %+v", res)
	}

	n := debito(0, "2")
	n.Tipo, n.Favorecido = TipoIndefinido, Favorecido{}
	d := a.lancado(t, n)
	if res := a.reagir(t, d, EmojiInverter, true); res.Mudou || res.Aviso == "" {
		t.Fatalf("inverter direção desconhecida: %+v", res)
	}
	if res := a.reagir(t, d, EmojiInverter, false); res.Mudou || res.Aviso != "" {
		t.Fatalf("tirar inversão de direção desconhecida: %+v", res)
	}
}

func TestReacaoTransferencia(t *testing.T) {
	a := novoAmbiente(t)
	l := a.lancado(t, debito(0, "1"))
	res := a.reagir(t, l, EmojiTransferencia, true)
	if got := res.Lancamento; got.Tipo != Transferencia || got.Status != Confirmado || got.Categoria.ID != 0 ||
		got.ContaNome != "Nubank" || got.ContaDestinoNome != "Investimentos" {
		t.Fatalf("transferência: %+v", got)
	}
	res = a.reagir(t, l, EmojiInverter, true)
	if got := res.Lancamento; got.ContaNome != "Investimentos" || got.ContaDestinoNome != "Nubank" || got.Status != Confirmado {
		t.Fatalf("inverter transferência: %+v", got)
	}
	// Categoria de despesa numa transferência que entra: recusa.
	if res := a.reagir(t, l, "hamburger", true); res.Mudou || !strings.Contains(res.Aviso, "transferência de Investimentos para Nubank") {
		t.Fatalf("categoria incompatível com transferência: %+v", res)
	}
	res = a.reagir(t, l, EmojiTransferencia, false)
	if got := res.Lancamento; got.Tipo != Receita || got.ContaNome != "Nubank" || got.ContaDestinoID != 0 || got.Status != Pendente {
		t.Fatalf("tirar transferência: %+v", got)
	}

	// Categoria compatível numa transferência: vira despesa com categoria.
	s := a.lancado(t, debito(0, "2"))
	a.reagir(t, s, EmojiTransferencia, true)
	res = a.reagir(t, s, "hamburger", true)
	if got := res.Lancamento; got.Tipo != Despesa || got.ContaDestinoID != 0 || got.Categoria.Emoji != "hamburger" || got.Status != Confirmado {
		t.Fatalf("categoria em transferência: %+v", got)
	}
	if res := a.reagir(t, s, EmojiTransferencia, false); res.Mudou {
		t.Fatalf("tirar transferência que já não vale mudou: %+v", res)
	}

	// Direção desconhecida: sai do Nubank.
	n := debito(0, "3")
	n.Tipo, n.Favorecido = TipoIndefinido, Favorecido{}
	d := a.lancado(t, n)
	if got := a.reagir(t, d, EmojiTransferencia, true).Lancamento; got.ContaNome != "Nubank" || got.Status != Confirmado {
		t.Fatalf("transferência de direção desconhecida: %+v", got)
	}
}

func TestReacaoIgnorar(t *testing.T) {
	a := novoAmbiente(t)
	l := a.lancado(t, debito(0, "1"))
	a.reagir(t, l, "hamburger", true)
	res := a.reagir(t, l, EmojiIgnorar, true)
	if res.Lancamento.Status != Ignorado || res.Lancamento.Categoria.Emoji != "hamburger" || a.confirmadoEm(t, l.ID).Valid {
		t.Fatalf("ignorar: %+v", res)
	}
	if res := a.reagir(t, l, EmojiIgnorar, false); res.Lancamento.Status != Pendente || res.Lancamento.Categoria.Emoji != "hamburger" {
		t.Fatalf("tirar ignorar: %+v", res)
	}

	// Categoria depois do 🚫 vence; tirar o 🚫 depois não muda nada.
	a.reagir(t, l, EmojiIgnorar, true)
	a.reagir(t, l, "shopping_trolley", true)
	if res := a.reagir(t, l, EmojiIgnorar, false); res.Mudou || res.Lancamento.Status != Confirmado {
		t.Fatalf("tirar 🚫 vencido: %+v", res)
	}

	n := debito(0, "2")
	n.Tipo, n.Favorecido = TipoIndefinido, Favorecido{}
	d := a.lancado(t, n)
	if res := a.reagir(t, d, EmojiIgnorar, true); res.Lancamento.Status != Ignorado || res.Lancamento.Tipo != TipoIndefinido {
		t.Fatalf("ignorar direção desconhecida: %+v", res)
	}
}

func TestReacaoMensagens(t *testing.T) {
	a := novoAmbiente(t)
	ctx := context.Background()
	l := a.lancado(t, debito(0, "1"))

	if _, err := a.repo.AplicarReacao(ctx, l.SlackCanal, l.SlackTS, "thumbsup", true); !erros.Is(err, erros.ErrEmojiDesconhecido) {
		t.Fatalf("emoji desconhecido: %v", err)
	}
	a.conn.Exec(`UPDATE categorias SET arquivada_em = '2026-12-31T00:00:00.000000000Z' WHERE emoji = 'tada'`)
	if _, err := a.repo.AplicarReacao(ctx, l.SlackCanal, l.SlackTS, "tada", true); !erros.Is(err, erros.ErrEmojiDesconhecido) {
		t.Fatalf("categoria arquivada: %v", err)
	}
	if _, err := a.repo.AplicarReacao(ctx, "C1", "outra", "hamburger", true); !erros.Is(err, erros.ErrSemLancamento) {
		t.Fatalf("mensagem sem comprovante: %v", err)
	}

	// Mensagem original com dois comprovantes: não aplica e pede para reagir em cada resumo.
	for _, id := range []string{"2", "3"} {
		n := debito(a.naMensagem(t, "orig-varios"), id)
		if _, _, err := a.repo.CriarPendente(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	res, err := a.repo.AplicarReacao(ctx, "C1", "orig-varios", "hamburger", true)
	if err != nil || res.Mudou || !strings.Contains(res.Aviso, "2 comprovantes") || res.ThreadTS != "orig-varios" {
		t.Fatalf("vários comprovantes: %+v %v", res, err)
	}
	if res, _ := a.repo.AplicarReacao(ctx, "C1", "orig-varios", "hamburger", false); res.Aviso != "" {
		t.Fatalf("tirar em vários comprovantes avisou: %+v", res)
	}

	// Comprovante ainda na fila ou que não gerou lançamento.
	c := comprovantes.Comprovante{Hash: "na-fila", Arquivo: "na-fila.png", NomeOriginal: "x.png",
		Origem: comprovantes.OrigemSlack, Status: comprovantes.StatusRecebido, SlackCanal: "C1", SlackTS: "orig-fila",
		SlackThreadTS: "pai"}
	a.comps.CriarSeNovo(ctx, &c)
	res, err = a.repo.AplicarReacao(ctx, "C1", "orig-fila", "hamburger", true)
	if err != nil || !strings.Contains(res.Aviso, "Ainda estou lendo") || res.ThreadTS != "pai" {
		t.Fatalf("na fila: %+v %v", res, err)
	}
	c.Status = comprovantes.StatusProcessado
	a.comps.Atualizar(ctx, &c)
	res, err = a.repo.AplicarReacao(ctx, "C1", "orig-fila", "hamburger", true)
	if err != nil || !strings.Contains(res.Aviso, "não gerou lançamento novo") {
		t.Fatalf("sem lançamento: %+v %v", res, err)
	}
}

func TestReacaoDevolveDadosDoComprovante(t *testing.T) {
	a := novoAmbiente(t)
	l := a.lancado(t, debito(0, "idteste00001"))
	const dados = `{"Destino/Nome":"SEFAZ"}`
	if _, err := a.conn.Exec(`UPDATE comprovantes SET dados = ? WHERE id = ?`, dados, l.ComprovanteID); err != nil {
		t.Fatal(err)
	}
	// Pelo resumo do bot e pela mensagem original.
	for _, ts := range []string{l.SlackTS, "orig-0"} {
		res, err := a.repo.AplicarReacao(t.Context(), "C1", ts, "hamburger", true)
		if err != nil || res.Dados != dados {
			t.Fatalf("%s: dados = %q, erro = %v", ts, res.Dados, err)
		}
	}
}
