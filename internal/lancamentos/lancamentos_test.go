package lancamentos

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/marlonseben1/fincer/internal/comprovantes"
	"github.com/marlonseben1/fincer/internal/db"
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
		l.Categoria.ID != 0 {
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
