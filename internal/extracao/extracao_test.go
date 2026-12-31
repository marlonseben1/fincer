package extracao

import (
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/marlonseben1/fincer/internal/erros"
)

func TestFormatosNaoSuportados(t *testing.T) {
	for _, nome := range []string{"/tmp/foto.HEIC", "/tmp/comprovante.pdf", "/tmp/planilha.xlsx", "/tmp/sem-extensao"} {
		if _, err := (Padrao{}).Extrair(context.Background(), nome); !erros.Is(err, erros.ErrFormatoNaoSuportado) {
			t.Errorf("%s: esperava erros.ErrFormatoNaoSuportado, veio %v", nome, err)
		}
	}
}

func TestImagemCorrompida(t *testing.T) {
	caminho := filepath.Join(t.TempDir(), "x.png")
	os.WriteFile(caminho, []byte("não é png"), 0o600)
	if _, err := prepararImagem(caminho); !erros.Is(err, erros.ErrFormatoNaoSuportado) {
		t.Fatalf("esperava erros.ErrFormatoNaoSuportado, veio %v", err)
	}
}

func TestPrepararImagemAmpliaPequenasEApliFundoBranco(t *testing.T) {
	// 300x10, totalmente transparente: deve virar 1200x40 (fator 4), branca.
	src := image.NewNRGBA(image.Rect(0, 0, 300, 10))
	caminho := filepath.Join(t.TempDir(), "pequena.png")
	f, _ := os.Create(caminho)
	png.Encode(f, src)
	f.Close()

	saida, err := prepararImagem(caminho)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(saida)
	g, _ := os.Open(saida)
	defer g.Close()
	img, err := png.Decode(g)
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 1200 || b.Dy() != 40 {
		t.Fatalf("tamanho %v, esperava 1200x40", b.Size())
	}
	if c := color.GrayModel.Convert(img.At(5, 5)).(color.Gray); c.Y != 255 {
		t.Fatalf("fundo deveria ser branco, veio %v", c.Y)
	}
}

func TestLimitadoInterrompeSaidaGrande(t *testing.T) {
	l := &limitado{max: 4}
	if _, err := l.Write([]byte("abc")); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Write([]byte("de")); err == nil || !l.estourou {
		t.Fatal("deveria recusar a escrita que passa do limite")
	}
}
