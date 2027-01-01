package lancamentos

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/marlonseben1/fincer/internal/comprovantes"
	"github.com/marlonseben1/fincer/internal/erros"
)

// em cria o lançamento pendente de valor e data e aplica as reações, na ordem.
func (a *ambiente) em(t *testing.T, tipo Tipo, valor int64, data string, reacoes ...string) Lancamento {
	t.Helper()
	n := debito(0, fmt.Sprint("id-", a.contar(t, "comprovantes")))
	n.Tipo, n.Valor, n.Data = tipo, valor, data
	if tipo == TipoIndefinido {
		n.Favorecido = Favorecido{}
	}
	l := a.lancado(t, n)
	for _, emoji := range reacoes {
		l = a.reagir(t, l, emoji, true).Lancamento
	}
	return l
}

func TestResumoDoMes(t *testing.T) {
	a := novoAmbiente(t)
	ctx := context.Background()
	a.em(t, Despesa, 1400, "2026-12-01", "hamburger")
	a.em(t, Despesa, 600, "2026-12-31", "hamburger")
	a.em(t, Despesa, 2000, "2026-12-15", "shopping_trolley")
	a.em(t, Receita, 500000, "2026-12-05", "moneybag")
	a.em(t, Despesa, 999, "2026-12-20")                                // pendente
	a.em(t, TipoIndefinido, 300, "2026-12-21")                         // pendente sem direção
	a.em(t, Despesa, 777, "2026-12-22", EmojiIgnorar)                  // ignorado
	a.em(t, Despesa, 10000, "2026-12-10", EmojiTransferencia)          // Nubank → Investimentos
	a.em(t, Receita, 3000, "2026-12-11", EmojiTransferencia)           // Investimentos → Nubank
	a.em(t, Despesa, 500, "2026-11-30", "hamburger")                   // outro mês
	a.em(t, Despesa, 500, "2027-01-01", "hamburger")                   // outro mês
	if _, err := a.repo.AjustarSaldo(ctx, "Nubank", 123); err != nil { // ajuste não é receita nem despesa
		t.Fatal(err)
	}

	r, err := a.repo.ResumoDoMes(ctx, 2026, time.December)
	if err != nil {
		t.Fatal(err)
	}
	if r.Ano != 2026 || r.Mes != time.December || r.Entradas != 500000 || r.Saidas != 4000 || r.Pendentes != 2 {
		t.Fatalf("totais: %+v", r)
	}
	var cats []string
	for _, c := range r.Categorias {
		cats = append(cats, fmt.Sprintf("%s %s %d", c.Tipo, c.Categoria.Emoji, c.Total))
	}
	if want := []string{"receita moneybag 500000", "despesa hamburger 2000", "despesa shopping_trolley 2000"}; !slices.Equal(cats, want) {
		t.Fatalf("categorias: %q, esperava %q", cats, want)
	}
	if want := []TotalTransferencia{{"Investimentos", "Nubank", 3000}, {"Nubank", "Investimentos", 10000}}; !slices.Equal(r.Transferencias, want) {
		t.Fatalf("transferências: %+v", r.Transferencias)
	}

	vazio, err := a.repo.ResumoDoMes(ctx, 2026, time.October)
	if err != nil || vazio.Entradas != 0 || vazio.Saidas != 0 || vazio.Categorias != nil || vazio.Transferencias != nil || vazio.Pendentes != 0 {
		t.Fatalf("mês vazio: %+v %v", vazio, err)
	}
}

func TestPendentes(t *testing.T) {
	a := novoAmbiente(t)
	ctx := context.Background()
	if lista, total, err := a.repo.Pendentes(ctx); err != nil || lista != nil || total != 0 {
		t.Fatalf("sem pendentes: %v %d %v", lista, total, err)
	}

	a.em(t, Despesa, 100, "2026-12-01", "hamburger")  // confirmado
	a.em(t, Despesa, 100, "2026-12-01", EmojiIgnorar) // ignorado
	for i := range LimitePendentes + 2 {
		a.em(t, Despesa, int64(100+i), fmt.Sprintf("2026-12-%02d", 28-i))
	}
	lista, total, err := a.repo.Pendentes(ctx)
	if err != nil || len(lista) != LimitePendentes || total != LimitePendentes+2 {
		t.Fatalf("len %d total %d err %v", len(lista), total, err)
	}
	// Mais antigos primeiro: o último criado tem a data mais antiga.
	if p := lista[0]; p.Valor != 100+LimitePendentes+1 || p.Data != "2026-12-07" || p.Status != Pendente ||
		p.ThreadTS == "" || p.SlackTS == "" || p.FavorecidoNome != "MP *LOJAEXEMPLO" {
		t.Fatalf("primeiro: %+v", p)
	}
	for i := 1; i < len(lista); i++ {
		if lista[i-1].Data > lista[i].Data {
			t.Fatalf("fora de ordem: %s antes de %s", lista[i-1].Data, lista[i].Data)
		}
	}
}

func TestPendenteTrazThreadEDados(t *testing.T) {
	a := novoAmbiente(t)
	ctx := context.Background()
	c := comprovantes.Comprovante{Hash: "h", Arquivo: "h.png", NomeOriginal: "x.png", Origem: comprovantes.OrigemSlack,
		Status: comprovantes.StatusProcessado, SlackCanal: "C1", SlackTS: "2.0", SlackThreadTS: "1.0",
		Dados: `{"Destino/Nome":"SEFAZ"}`}
	if _, err := a.comps.CriarSeNovo(ctx, &c); err != nil {
		t.Fatal(err)
	}
	if _, err := a.conn.Exec(`UPDATE comprovantes SET dados = ? WHERE id = ?`, c.Dados, c.ID); err != nil {
		t.Fatal(err)
	}
	n := debito(c.ID, "x")
	n.Tipo, n.Favorecido = TipoIndefinido, Favorecido{}
	if _, _, err := a.repo.CriarPendente(ctx, n); err != nil {
		t.Fatal(err)
	}
	lista, _, err := a.repo.Pendentes(ctx)
	if err != nil || len(lista) != 1 || lista[0].ThreadTS != "1.0" || lista[0].Dados != c.Dados || lista[0].Tipo != TipoIndefinido {
		t.Fatalf("pendente: %+v %v", lista, err)
	}
}

func TestSaldos(t *testing.T) {
	a := novoAmbiente(t)
	ctx := context.Background()
	a.em(t, Despesa, 1400, "2026-12-01")                     // pendente com direção: conta
	a.em(t, Despesa, 600, "2026-12-02", "hamburger")         // confirmado
	a.em(t, Receita, 10000, "2026-12-03", "moneybag")        // confirmado
	a.em(t, Despesa, 777, "2026-12-04", EmojiIgnorar)        // ignorado: não conta
	a.em(t, TipoIndefinido, 999, "2026-12-05")               // sem direção: fora, só contado
	a.em(t, Despesa, 3000, "2026-12-06", EmojiTransferencia) // Nubank → Investimentos
	a.conn.Exec(`UPDATE contas SET saldo_inicial = 100 WHERE nome = 'Nubank'`)

	lista, err := a.repo.Saldos(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []Saldo{
		{ContaID: lista[0].ContaID, Conta: "Nubank", Valor: 100 + 10000 - 1400 - 600 - 3000, Pendentes: 1, SemDirecao: 1},
		{ContaID: lista[1].ContaID, Conta: "Investimentos", Valor: 3000},
	}
	if !slices.Equal(lista, want) {
		t.Fatalf("saldos:\n got %+v\nwant %+v", lista, want)
	}

	a.conn.Exec(`UPDATE contas SET arquivada_em = '2026-12-31T00:00:00.000000000Z' WHERE nome = 'Investimentos'`)
	if lista, _ := a.repo.Saldos(ctx); len(lista) != 1 || lista[0].Conta != "Nubank" {
		t.Fatalf("conta arquivada listada: %+v", lista)
	}
}

func TestAjustarSaldo(t *testing.T) {
	a := novoAmbiente(t)
	ctx := context.Background()
	// 01:30 UTC de 1º de janeiro ainda é 31/12 em São Paulo.
	a.repo.agora = func() time.Time { return time.Date(2027, 1, 1, 1, 30, 0, 0, time.UTC) }
	pendente := a.em(t, Despesa, 1400, "2026-12-30")
	a.em(t, Receita, 10000, "2026-12-03", "moneybag")

	aj, err := a.repo.AjustarSaldo(ctx, "nubank", 8000)
	if err != nil || aj != (AjusteSaldo{Conta: "Nubank", Anterior: 8600, Diferenca: -600}) {
		t.Fatalf("ajuste: %+v %v", aj, err)
	}
	var tipo, status, meio, origem, data string
	var valor int64
	a.conn.QueryRow(`SELECT tipo, status, meio, origem, data, valor FROM lancamentos WHERE tipo = 'ajuste'`).
		Scan(&tipo, &status, &meio, &origem, &data, &valor)
	if status != "confirmado" || meio != "" || origem != "manual" || data != "2026-12-31" || valor != -600 {
		t.Fatalf("lançamento de ajuste: %s %s %q %s %s %d", tipo, status, meio, origem, data, valor)
	}
	if lista, _ := a.repo.Saldos(ctx); lista[0].Valor != 8000 {
		t.Fatalf("saldo depois do ajuste: %+v", lista)
	}

	// O mesmo valor de novo não grava nada.
	if aj, err := a.repo.AjustarSaldo(ctx, "Nubank", 8000); err != nil || aj.Diferenca != 0 || a.contar(t, "lancamentos WHERE tipo = 'ajuste'") != 1 {
		t.Fatalf("repetido: %+v %v", aj, err)
	}

	// Confirmar o pendente depois do ajuste não muda o saldo: ele já contava.
	a.reagir(t, pendente, "hamburger", true)
	if lista, _ := a.repo.Saldos(ctx); lista[0].Valor != 8000 {
		t.Fatalf("saldo depois de confirmar o pendente: %+v", lista)
	}

	if aj, err := a.repo.AjustarSaldo(ctx, " Investimentos ", 2500); err != nil || aj.Diferenca != 2500 {
		t.Fatalf("investimentos: %+v %v", aj, err)
	}
	if _, err := a.repo.AjustarSaldo(ctx, "Banco X", 1); !erros.Is(err, erros.ErrContaDesconhecida) {
		t.Fatalf("conta desconhecida: %v", err)
	}
	// O ajuste não aparece entre os pendentes.
	if lista, total, _ := a.repo.Pendentes(ctx); total != 0 || lista != nil {
		t.Fatalf("pendentes: %+v", lista)
	}
}

func TestCategorias(t *testing.T) {
	a := novoAmbiente(t)
	a.conn.Exec(`UPDATE categorias SET arquivada_em = '2026-12-31T00:00:00.000000000Z' WHERE emoji = 'tada'`)
	despesas, receitas, err := a.repo.Categorias(context.Background())
	if err != nil || len(despesas) != 18 || len(receitas) != 4 {
		t.Fatalf("%d despesas, %d receitas, %v", len(despesas), len(receitas), err)
	}
	// Em ordem alfabética, para achar a categoria na lista.
	if despesas[0].Emoji != "weight_lifter" || despesas[0].Nome != "Academia" || receitas[0].Emoji != "dollar" ||
		slices.ContainsFunc(despesas, func(c Categoria) bool { return c.Emoji == "tada" }) {
		t.Fatalf("despesas %+v receitas %+v", despesas, receitas)
	}
}
