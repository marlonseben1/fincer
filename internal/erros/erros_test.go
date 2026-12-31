package erros

import (
	"context"
	"testing"
)

func TestMensagem(t *testing.T) {
	casos := []struct {
		err  error
		quer string
	}{
		{Wrap(ErrArquivoVazio, "gravar %s", "x.png"), "O arquivo veio vazio."},
		{Join(ErrRegistrarLancamento, New("database is locked")), "O texto foi lido, mas não consegui registrar o lançamento."},
		{Newf("%w: extensão %q", ErrFormatoNaoSuportado, ".pdf"), "Envie a imagem do comprovante, em PNG ou JPG."},
		{Wrap(ErrTempoEsgotado, "limite de %s", "2m0s"), "A leitura demorou demais. Tente enviar a imagem de novo."},
		{Wrap(ErrContaDesconhecida, "ajustar %q", "banco x"), "Não conheço essa conta. Veja os nomes com `/fincer saldo`."},
		// Erro interno não vaza para o usuário.
		{New("tesseract (exit status 1)"), "Aconteceu um erro inesperado. Tente de novo."},
		{context.DeadlineExceeded, "Aconteceu um erro inesperado. Tente de novo."},
	}
	for _, c := range casos {
		if got := Mensagem(c.err); got != c.quer {
			t.Errorf("Mensagem(%v) = %q, quer %q", c.err, got, c.quer)
		}
	}
}

func TestWrap(t *testing.T) {
	if Wrap(nil, "contexto") != nil {
		t.Fatal("Wrap(nil) deveria ser nil")
	}
	err := Wrap(ErrSemTexto, "ler %s", "x.png")
	if got, quer := err.Error(), "ler x.png: nenhum texto encontrado"; got != quer {
		t.Errorf("Error() = %q, quer %q", got, quer)
	}
	if !Is(err, ErrSemTexto) {
		t.Error("Wrap deveria manter a causa para Is")
	}
	// O formato não interpreta verbos vindos do contexto já formatado.
	if got := Wrap(ErrSemTexto, "%s", "100%").Error(); got != "100%: nenhum texto encontrado" {
		t.Errorf("Error() = %q", got)
	}
}
