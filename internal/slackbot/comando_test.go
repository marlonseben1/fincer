package slackbot

import (
	"strings"
	"testing"
	"time"

	"github.com/slack-go/slack"

	"github.com/marlonseben1/fincer/internal/lancamentos"
)

func TestTraduzirComando(t *testing.T) {
	b := &Bot{canalID: "C1", usuarios: []string{"U1"}}
	hoje := time.Date(2026, 12, 31, 22, 0, 0, 0, lancamentos.Fuso)
	janeiro := time.Date(2027, 1, 5, 9, 0, 0, 0, lancamentos.Fuso)
	casos := []struct {
		texto string
		hoje  time.Time
		cmd   comando
	}{
		{"", hoje, comando{acao: "ajuda"}},
		{"  ", hoje, comando{acao: "ajuda"}},
		{"ajuda", hoje, comando{acao: "ajuda"}},
		{"AJUDA", hoje, comando{acao: "ajuda"}},
		{"pendentes", hoje, comando{acao: "pendentes"}},
		{"categorias", hoje, comando{acao: "categorias"}},
		{"saldo", hoje, comando{acao: "saldo"}},

		{"resumo", hoje, comando{acao: "resumo", ano: 2026, mes: time.December}},
		{"resumo", janeiro, comando{acao: "resumo", ano: 2027, mes: time.January}},
		{"resumo 12", hoje, comando{acao: "resumo", ano: 2026, mes: time.December}},
		{"resumo 1", hoje, comando{acao: "resumo", ano: 2026, mes: time.January}},
		{"resumo 01", hoje, comando{acao: "resumo", ano: 2026, mes: time.January}},
		{"resumo 12", janeiro, comando{acao: "resumo", ano: 2026, mes: time.December}}, // o último dezembro
		{"resumo 1", janeiro, comando{acao: "resumo", ano: 2027, mes: time.January}},
		{"resumo dezembro", hoje, comando{acao: "resumo", ano: 2026, mes: time.December}},
		{"resumo Dez", hoje, comando{acao: "resumo", ano: 2026, mes: time.December}},
		{"resumo março", hoje, comando{acao: "resumo", ano: 2026, mes: time.March}},
		{"resumo marco", hoje, comando{acao: "resumo", ano: 2026, mes: time.March}},
		{"resumo 12/2025", hoje, comando{acao: "resumo", ano: 2025, mes: time.December}},
		{"resumo 3/2025", hoje, comando{acao: "resumo", ano: 2025, mes: time.March}},
		{"resumo dezembro/2025", hoje, comando{acao: "resumo", ano: 2025, mes: time.December}},
		{"resumo dezembro 2025", hoje, comando{acao: "resumo", ano: 2025, mes: time.December}},
		{"resumo dezembro de 2025", hoje, comando{acao: "resumo", ano: 2025, mes: time.December}},
		{"resumo 2025-11", hoje, comando{acao: "resumo", ano: 2025, mes: time.November}},
		{"resumo 2027-1", hoje, comando{acao: "resumo", ano: 2027, mes: time.January}},

		{"saldo Nubank 1.234,56", hoje, comando{acao: "ajuste", conta: "nubank", valor: 123456}},
		{"saldo nubank R$ 1.234,56", hoje, comando{acao: "ajuste", conta: "nubank", valor: 123456}},
		{"saldo nubank R$1234,5", hoje, comando{acao: "ajuste", conta: "nubank", valor: 123450}},
		{"saldo Investimentos 10000", hoje, comando{acao: "ajuste", conta: "investimentos", valor: 1000000}},
		{"saldo Nubank 0", hoje, comando{acao: "ajuste", conta: "nubank", valor: 0}},
		{"saldo Nubank -50,05", hoje, comando{acao: "ajuste", conta: "nubank", valor: -5005}},
		{"saldo Nubank -R$ 50", hoje, comando{acao: "ajuste", conta: "nubank", valor: -5000}},
		{"saldo Nubank Caixinha 1,00", hoje, comando{acao: "ajuste", conta: "nubank caixinha", valor: 100}},
	}
	for _, c := range casos {
		cmd, resposta := b.traduzirComando(slack.SlashCommand{UserID: "U1", ChannelID: "C1", Text: c.texto}, c.hoje)
		if resposta != "" || cmd != c.cmd {
			t.Errorf("%q: %+v %q, esperava %+v", c.texto, cmd, resposta, c.cmd)
		}
	}

	recusados := map[string]string{ // texto → trecho da resposta
		"relatorio":              "Não entendi `/fincer relatorio`",
		"pendentes 12":           "Não entendi `/fincer pendentes 12`",
		"resumo 13":              "Não entendi o mês `13`",
		"resumo 0":               "Não entendi o mês `0`",
		"resumo 2026-13":         "Não entendi o mês `2026-13`",
		"resumo 12/26":           "Não entendi o mês `12/26`",
		"resumo ontem":           "Não entendi o mês `ontem`",
		"resumo dezembro 2025 x": "Não entendi o mês `dezembro 2025 x`",
		"resumo <!channel>":      "Não entendi o mês `&lt;!channel&gt;`",
		"saldo Nubank":           "informe a conta e o valor",
		"saldo Nubank 1234.56":   "Não entendi o valor `1234.56`",
		"saldo Nubank 1,234":     "Não entendi o valor `1,234`",
		"saldo Nubank muito":     "Não entendi o valor `muito`",
	}
	for texto, trecho := range recusados {
		cmd, resposta := b.traduzirComando(slack.SlashCommand{UserID: "U1", ChannelID: "C1", Text: texto}, hoje)
		if cmd.acao != "" || !strings.Contains(resposta, trecho) || strings.Contains(resposta, "<!channel>") {
			t.Errorf("%q: %+v %q, esperava o trecho %q", texto, cmd, resposta, trecho)
		}
	}

	if _, r := b.traduzirComando(slack.SlashCommand{UserID: "U1", ChannelID: "C2", Text: "saldo"}, hoje); r != "O /fincer só responde em <#C1>." {
		t.Errorf("outro canal: %q", r)
	}
	if _, r := b.traduzirComando(slack.SlashCommand{UserID: "U2", ChannelID: "C1", Text: "saldo"}, hoje); r != "Você não tem permissão para usar o /fincer." {
		t.Errorf("não autorizado: %q", r)
	}
	b.usuarios = nil // sem SLACK_USUARIOS: qualquer membro do canal
	if cmd, r := b.traduzirComando(slack.SlashCommand{UserID: "U2", ChannelID: "C1", Text: "saldo"}, hoje); r != "" || cmd.acao != "saldo" {
		t.Errorf("sem lista de usuários: %+v %q", cmd, r)
	}
}

func TestTextoResumo(t *testing.T) {
	r := lancamentos.ResumoMes{Ano: 2026, Mes: time.December, Entradas: 500000, Saidas: 4000, Pendentes: 2,
		Categorias: []lancamentos.TotalCategoria{
			{Tipo: lancamentos.Receita, Categoria: lancamentos.Categoria{ID: 11, Nome: "Salário", Emoji: "moneybag"}, Total: 500000},
			{Tipo: lancamentos.Despesa, Categoria: lancamentos.Categoria{ID: 1, Nome: "Alimentação", Emoji: "hamburger"}, Total: 2500},
			{Tipo: lancamentos.Despesa, Total: 1500},
		},
		Transferencias: []lancamentos.TotalTransferencia{{De: "Nubank", Para: "Investimentos", Total: 10000}}}
	const esperado = "*Resumo de dezembro de 2026*\n" +
		"Entradas: R$ 5.000,00\nSaídas: R$ 40,00\n*Saldo do mês: R$ 4.960,00*\n\n" +
		"*Entradas por categoria*\n:moneybag: Salário · R$ 5.000,00\n\n" +
		"*Saídas por categoria*\n:hamburger: Alimentação · R$ 25,00\n:grey_question: Sem categoria · R$ 15,00\n\n" +
		"*Transferências* (fora das entradas e saídas)\n:left_right_arrow: Nubank → Investimentos · R$ 100,00\n\n" +
		":hourglass_flowing_sand: Fora dos totais: 2 lançamentos pendentes neste mês. Veja com `/fincer pendentes`."
	if got := textoResumo(r); got != esperado {
		t.Errorf("resumo:\n got: %q\nwant: %q", got, esperado)
	}

	negativo := lancamentos.ResumoMes{Ano: 2026, Mes: time.November, Saidas: 1000,
		Categorias: []lancamentos.TotalCategoria{{Tipo: lancamentos.Despesa, Total: 1000}}}
	if got := textoResumo(negativo); !strings.Contains(got, "*Saldo do mês: -R$ 10,00*") || strings.Contains(got, "Entradas por categoria") {
		t.Errorf("mês negativo: %q", got)
	}

	vazio := lancamentos.ResumoMes{Ano: 2026, Mes: time.March, Pendentes: 1}
	if got := textoResumo(vazio); got != "*Resumo de março de 2026*\nNenhum lançamento confirmado neste mês.\n\n"+
		":hourglass_flowing_sand: Fora dos totais: 1 lançamento pendente neste mês. Veja com `/fincer pendentes`." {
		t.Errorf("mês vazio: %q", got)
	}
}

func TestTextoPendentes(t *testing.T) {
	if got := textoPendentes(nil, 0, "https://exemplo.slack.com"); got != ":white_check_mark: Nenhum lançamento pendente." {
		t.Errorf("sem pendentes: %q", got)
	}
	lista := []lancamentos.ItemPendente{
		{Lancamento: lancamentos.Lancamento{ID: 3, Tipo: lancamentos.Despesa, Status: lancamentos.Pendente, Valor: 1400,
			Data: "2026-12-29", Meio: lancamentos.Debito, FavorecidoNome: "LOJA <!channel>", SlackCanal: "C1",
			SlackTS: "1767000000.000200"}, ThreadTS: "1766999990.000100"},
		{Lancamento: lancamentos.Lancamento{ID: 4, Status: lancamentos.Pendente, Valor: 94478, Data: "2026-12-30",
			Meio: lancamentos.Pix}, Dados: `{"Origem/Nome":"Fulano","Destino/Nome":"SEFAZ"}`},
	}
	const esperado = "*25 lançamentos pendentes*; estes são os 2 mais antigos:\n" +
		"• :money_with_wings: *Despesa · R$ 14,00* · 29/12 · LOJA &lt;!channel&gt; · débito · " +
		"<https://exemplo.slack.com/archives/C1/p1767000000000200?thread_ts=1766999990.000100|abrir>\n" +
		"• :grey_question: *R$ 944,78* · 30/12 · Fulano → SEFAZ · Pix · sem resumo no Slack\n" +
		"Reaja no resumo de cada um: a categoria confirma, :left_right_arrow: marca transferência " +
		"e :no_entry_sign: ignora. Os emojis estão em `/fincer categorias`."
	if got := textoPendentes(lista, 25, "https://exemplo.slack.com"); got != esperado {
		t.Errorf("pendentes:\n got: %q\nwant: %q", got, esperado)
	}
	if got := textoPendentes(lista[1:], 1, ""); !strings.HasPrefix(got, "*1 lançamento pendente*:\n") {
		t.Errorf("um pendente: %q", got)
	}
}

func TestTextoSaldos(t *testing.T) {
	got := textoSaldos([]lancamentos.Saldo{
		{Conta: "Nubank", Valor: -5000, Pendentes: 1, SemDirecao: 2},
		{Conta: "Investimentos", Valor: 300000},
	})
	const esperado = "*Saldo das contas*\n" +
		"Nubank: *-R$ 50,00* · inclui 1 pendente\n" +
		"Investimentos: *R$ 3.000,00*\n" +
		":warning: Fora do saldo: 2 lançamentos pendentes sem direção. Veja com `/fincer pendentes`.\n" +
		"Para corrigir um saldo: `/fincer saldo Nubank 1.234,56`."
	if got != esperado {
		t.Errorf("saldos:\n got: %q\nwant: %q", got, esperado)
	}
}

func TestTextoCategorias(t *testing.T) {
	got := textoCategorias(
		[]lancamentos.Categoria{{ID: 1, Nome: "Alimentação", Emoji: "hamburger"}, {ID: 2, Nome: "Mercado", Emoji: "shopping_trolley"}},
		[]lancamentos.Categoria{{ID: 11, Nome: "Salário", Emoji: "moneybag"}})
	for _, trecho := range []string{"*Despesas*\n:hamburger: Alimentação\n:shopping_trolley: Mercado\n",
		"*Receitas*\n:moneybag: Salário\n", ":repeat: inverte", ":left_right_arrow: transferência", ":no_entry_sign: ignora"} {
		if !strings.Contains(got, trecho) {
			t.Errorf("categorias sem %q:\n%s", trecho, got)
		}
	}
}

func TestTextoAjudaSemSinaisCrus(t *testing.T) {
	// O ack não escapa o texto: "<" e ">" crus virariam link ou menção.
	if strings.ContainsAny(textoAjuda, "<>") {
		t.Errorf("textoAjuda com < ou > sem escape: %q", textoAjuda)
	}
}
