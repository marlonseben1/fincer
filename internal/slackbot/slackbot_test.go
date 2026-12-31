package slackbot

import (
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/slack-go/slack/slackevents"

	"github.com/marlonseben1/fincer/internal/comprovantes"
	"github.com/marlonseben1/fincer/internal/fila"
	"github.com/marlonseben1/fincer/internal/lancamentos"
	"github.com/marlonseben1/fincer/internal/nubank"
)

func TestReais(t *testing.T) {
	casos := map[int64]string{0: "R$ 0,00", 5: "R$ 0,05", 1400: "R$ 14,00", 94478: "R$ 944,78",
		123456: "R$ 1.234,56", 100000000: "R$ 1.000.000,00", -5: "-R$ 0,05", -123456: "-R$ 1.234,56"}
	for centavos, esperado := range casos {
		if got := reais(centavos); got != esperado {
			t.Errorf("reais(%d) = %q, esperava %q", centavos, got, esperado)
		}
	}
}

func TestResumo(t *testing.T) {
	sp, _ := time.LoadLocation("America/Sao_Paulo")
	dia := time.Date(2026, 12, 29, 14, 24, 0, 0, sp)
	c := comprovantes.Comprovante{ID: 7}
	debito := nubank.Leitura{Valor: 1400, Quando: dia, Meio: "debito", Contraparte: nubank.Parte{Nome: "MP *LOJAEXEMPLO"}}
	casos := []struct {
		nome     string
		r        fila.Resultado
		esperado string
	}{
		{"lançado usa o lançamento", fila.Resultado{Situacao: fila.Lancado, Leitura: debito,
			Lancamento: lancamentos.Lancamento{ID: 3, Tipo: lancamentos.Despesa, Status: lancamentos.Pendente,
				Valor: 1400, Data: "2026-12-29", Meio: lancamentos.Debito, FavorecidoNome: "MP *LOJAEXEMPLO"}},
			":money_with_wings: *Despesa · R$ 14,00* · 29/12 · MP *LOJAEXEMPLO · débito\nSem categoria · reaja com o emoji da categoria para confirmar"},
		{"já lançado", fila.Resultado{Situacao: fila.JaLancado, Leitura: debito, Lancamento: lancamentos.Lancamento{ID: 3}},
			":recycle: Esta transação já foi lançada (lançamento #3, R$ 14,00 de 29/12). Nenhum lançamento novo foi criado."},
		{"não reconhecido", fila.Resultado{Situacao: fila.NaoReconhecido},
			":grey_question: Li o comprovante #7, mas não reconheci o tipo. Por enquanto entendo Pix e compras no débito do Nubank."},
		{"incompleto", fila.Resultado{Situacao: fila.Incompleto},
			":grey_question: Li o comprovante #7, mas não consegui ler o valor ou a data. Nenhum lançamento foi criado."},
	}
	for _, caso := range casos {
		if got := resumo(c, caso.r); got != caso.esperado {
			t.Errorf("%s:\n got: %q\nwant: %q", caso.nome, got, caso.esperado)
		}
	}
}

func TestResumoLancamento(t *testing.T) {
	base := lancamentos.Lancamento{ID: 3, Tipo: lancamentos.Despesa, Status: lancamentos.Pendente, Valor: 94478,
		Data: "2026-12-29", Meio: lancamentos.Pix, Descricao: "IPVA", ContaNome: "Nubank", FavorecidoNome: "SEFAZ"}
	impostos := lancamentos.Categoria{ID: 8, Nome: "Impostos", Emoji: "receipt"}
	com := func(f func(*lancamentos.Lancamento)) lancamentos.Lancamento { l := base; f(&l); return l }
	casos := []struct {
		nome     string
		l        lancamentos.Lancamento
		esperado string
	}{
		{"pendente sem categoria", base,
			":money_with_wings: *Despesa · R$ 944,78* · 29/12 · SEFAZ · Pix · IPVA\nSem categoria · reaja com o emoji da categoria para confirmar"},
		{"pendente com sugestão", com(func(l *lancamentos.Lancamento) { l.Categoria = impostos }),
			":money_with_wings: *Despesa · R$ 944,78* · 29/12 · SEFAZ · Pix · IPVA\nCategoria sugerida: :receipt: Impostos · reaja com ela para confirmar"},
		{"confirmado", com(func(l *lancamentos.Lancamento) { l.Categoria, l.Status = impostos, lancamentos.Confirmado }),
			":money_with_wings: *Despesa · R$ 944,78* · 29/12 · SEFAZ · Pix · IPVA\n:white_check_mark: Confirmado · :receipt: Impostos"},
		{"receita ignorada", com(func(l *lancamentos.Lancamento) { l.Tipo, l.Status = lancamentos.Receita, lancamentos.Ignorado }),
			":moneybag: *Receita · R$ 944,78* · 29/12 · SEFAZ · Pix · IPVA\n:no_entry_sign: Ignorado"},
		{"transferência", com(func(l *lancamentos.Lancamento) {
			l.Tipo, l.Status, l.ContaDestinoNome = lancamentos.Transferencia, lancamentos.Confirmado, "Investimentos"
		}),
			":left_right_arrow: *Transferência · R$ 944,78* · 29/12 · Nubank → Investimentos · SEFAZ · Pix · IPVA\n:white_check_mark: Confirmado"},
		{"direção desconhecida", com(func(l *lancamentos.Lancamento) { l.Tipo, l.FavorecidoNome = lancamentos.TipoIndefinido, "" }),
			":grey_question: *R$ 944,78* · 29/12 · Pix · IPVA\nNão identifiquei se é receita ou despesa. " +
				"Reaja com uma categoria, com :left_right_arrow: se for transferência ou com :no_entry_sign: para ignorar."},
	}
	for _, caso := range casos {
		if got := resumoLancamento(caso.l, ""); got != caso.esperado {
			t.Errorf("%s:\n got: %q\nwant: %q", caso.nome, got, caso.esperado)
		}
	}
}

func TestResumoSemTipoMostraOrigemEDestino(t *testing.T) {
	l := lancamentos.Lancamento{ID: 3, Status: lancamentos.Pendente, Valor: 94478, Data: "2026-12-29", Meio: lancamentos.Pix}
	const pergunta = "\nNão identifiquei se é receita ou despesa. Reaja com uma categoria, " +
		"com :left_right_arrow: se for transferência ou com :no_entry_sign: para ignorar."
	casos := map[string]string{ // dados → trecho entre a data e o meio
		`{"Origem/Nome":"Fulano","Destino/Nome":"SEFAZ"}`: " · Fulano → SEFAZ",
		`{"Destino/Nome":"SEFAZ"}`:                        " · ? → SEFAZ",
		`{}`:                                              "",
		``:                                                "",
		`não é JSON`:                                      "",
	}
	for dados, quem := range casos {
		esperado := ":grey_question: *R$ 944,78* · 29/12" + quem + " · Pix" + pergunta
		if got := resumoLancamento(l, dados); got != esperado {
			t.Errorf("%q:\n got: %q\nwant: %q", dados, got, esperado)
		}
		// A primeira resposta na thread usa o JSON do comprovante que acabou de ser lido.
		c := comprovantes.Comprovante{ID: 7, Dados: dados}
		if got := resumo(c, fila.Resultado{Situacao: fila.Lancado, Lancamento: l}); got != esperado {
			t.Errorf("resumo %q:\n got: %q\nwant: %q", dados, got, esperado)
		}
	}

	l.Tipo, l.FavorecidoNome = lancamentos.Despesa, "SEFAZ"
	if got := resumoLancamento(l, `{"Origem/Nome":"Fulano","Destino/Nome":"SEFAZ"}`); strings.Contains(got, "→") {
		t.Errorf("com favorecido, mostra só o favorecido: %q", got)
	}

	// Direção definida por reação: continua sem favorecido, então mantém os nomes lidos.
	l.FavorecidoNome = ""
	if got := resumoLancamento(l, `{"Origem/Nome":"Fulano","Destino/Nome":"SEFAZ"}`); !strings.Contains(got, "Fulano → SEFAZ") {
		t.Errorf("sem favorecido, mostra os nomes lidos: %q", got)
	}
}

func TestTraduzirReacao(t *testing.T) {
	b := &Bot{canalID: "C1", botUserID: "UBOT", usuarios: []string{"U1"}, log: slog.New(slog.DiscardHandler)}
	evento := func(f func(*slackevents.ReactionAddedEvent)) slackevents.ReactionAddedEvent {
		ev := slackevents.ReactionAddedEvent{User: "U1", Reaction: "hamburger", EventTimestamp: "9.1",
			Item: slackevents.Item{Type: "message", Channel: "C1", Timestamp: "1.2"}}
		f(&ev)
		return ev
	}
	if r, ok := b.traduzirReacao(evento(func(*slackevents.ReactionAddedEvent) {}), false); !ok ||
		r != (reacao{canal: "C1", ts: "1.2", emoji: "hamburger", adicionada: false}) {
		t.Fatalf("reação válida: %+v %v", r, ok)
	}
	if r, ok := b.traduzirReacao(evento(func(ev *slackevents.ReactionAddedEvent) { ev.Reaction = "+1::skin-tone-2" }), true); !ok || r.emoji != "+1" {
		t.Fatalf("tom de pele: %+v %v", r, ok)
	}
	ignoradas := map[string]func(*slackevents.ReactionAddedEvent){
		"do próprio bot": func(ev *slackevents.ReactionAddedEvent) { ev.User = "UBOT" },
		"outro canal":    func(ev *slackevents.ReactionAddedEvent) { ev.Item.Channel = "C2" },
		"num arquivo":    func(ev *slackevents.ReactionAddedEvent) { ev.Item.Type = "file" },
		"não autorizado": func(ev *slackevents.ReactionAddedEvent) { ev.User = "U2" },
		"sem emoji":      func(ev *slackevents.ReactionAddedEvent) { ev.Reaction = "" },
	}
	for nome, f := range ignoradas {
		if r, ok := b.traduzirReacao(evento(f), true); ok {
			t.Errorf("%s: deveria ignorar, veio %+v", nome, r)
		}
	}
	b.usuarios = nil // sem SLACK_USUARIOS: qualquer membro do canal
	if _, ok := b.traduzirReacao(evento(func(ev *slackevents.ReactionAddedEvent) { ev.User = "U2" }), true); !ok {
		t.Fatal("sem lista de usuários deveria aceitar qualquer um")
	}
}

func TestRepetido(t *testing.T) {
	b := &Bot{vistas: map[string]time.Time{}}
	if b.repetido("a") || !b.repetido("a") || b.repetido("b") {
		t.Fatal("repetido deveria ser falso só na primeira vez de cada chave")
	}
}
