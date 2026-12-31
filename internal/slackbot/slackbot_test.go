package slackbot

import (
	"testing"
	"time"

	"github.com/marlonseben1/fincer/internal/comprovantes"
	"github.com/marlonseben1/fincer/internal/fila"
	"github.com/marlonseben1/fincer/internal/lancamentos"
	"github.com/marlonseben1/fincer/internal/nubank"
)

func TestReais(t *testing.T) {
	casos := map[int64]string{0: "R$ 0,00", 5: "R$ 0,05", 1400: "R$ 14,00", 94478: "R$ 944,78",
		123456: "R$ 1.234,56", 100000000: "R$ 1.000.000,00"}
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
	pix := nubank.Leitura{Valor: 94478, Quando: dia, Meio: "pix", Descricao: "IPVA",
		Contraparte: nubank.Parte{Nome: "SEFAZ"}, Origem: nubank.Parte{Nome: "Fulano"}, Destino: nubank.Parte{Nome: "SEFAZ"}}
	casos := []struct {
		nome     string
		r        fila.Resultado
		esperado string
	}{
		{"despesa sem categoria", fila.Resultado{Situacao: fila.Lancado, Leitura: debito,
			Lancamento: lancamentos.Lancamento{ID: 3, Tipo: lancamentos.Despesa}},
			":money_with_wings: *Despesa · R$ 14,00* · 29/12 · MP *LOJAEXEMPLO · débito\nSem categoria"},
		{"despesa com categoria e descrição", fila.Resultado{Situacao: fila.Lancado, Leitura: pix,
			Lancamento: lancamentos.Lancamento{ID: 3, Tipo: lancamentos.Despesa,
				Categoria: lancamentos.Categoria{ID: 8, Nome: "Impostos", Emoji: "receipt"}}},
			":money_with_wings: *Despesa · R$ 944,78* · 29/12 · SEFAZ · Pix · IPVA\nCategoria sugerida: :receipt: Impostos"},
		{"receita", fila.Resultado{Situacao: fila.Lancado, Leitura: pix,
			Lancamento: lancamentos.Lancamento{ID: 3, Tipo: lancamentos.Receita}},
			":moneybag: *Receita · R$ 944,78* · 29/12 · SEFAZ · Pix · IPVA\nSem categoria"},
		{"direção desconhecida", fila.Resultado{Situacao: fila.Lancado, Leitura: pix,
			Lancamento: lancamentos.Lancamento{ID: 3}},
			":grey_question: *R$ 944,78* · 29/12 · Fulano → SEFAZ · Pix\nNão identifiquei se é receita ou despesa: o titular não aparece só de um lado. Indique qual é."},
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
