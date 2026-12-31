// Package extracao transforma a imagem do comprovante em texto: amplia e converte para
// tons de cinza em Go, depois faz OCR com tesseract. O tempo limite vem do contexto.
package extracao

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // registra o decodificador para image.Decode
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/image/draw"
)

const (
	maxSaida      = 2 << 20  // 2 MB de texto é muito mais que qualquer comprovante
	maxPixels     = 50 << 20 // evita "bombas" de descompressão
	larguraMinima = 1000     // abaixo disso a imagem é ampliada antes do OCR
	larguraAlvo   = 1200
	ampliacaoMax  = 4
)

var (
	ErrFormatoNaoSuportado = errors.New("formato não suportado")
	ErrSemTexto            = errors.New("nenhum texto encontrado")
)

type Padrao struct{}

func (Padrao) Extrair(ctx context.Context, caminho string) (string, error) {
	switch ext := strings.ToLower(filepath.Ext(caminho)); ext {
	case ".png", ".jpg", ".jpeg":
		return imagem(ctx, caminho)
	default:
		return "", fmt.Errorf("%w: %q (envie a imagem do comprovante, PNG ou JPG)", ErrFormatoNaoSuportado, ext)
	}
}

func imagem(ctx context.Context, caminho string) (string, error) {
	preparada, err := prepararImagem(caminho)
	if err != nil {
		return "", err
	}
	defer os.Remove(preparada)
	// --psm 4: uma coluna de texto com linhas de tamanhos variados (rótulo à esquerda, valor à direita).
	return executar(ctx, "tesseract", preparada, "-", "-l", "por", "--psm", "4")
}

// prepararImagem amplia imagens pequenas, aplica fundo branco e converte para tons de cinza.
// No teste com comprovantes reais, ampliar uma imagem de 336 px de largura eliminou todos os erros do OCR.
func prepararImagem(caminho string) (string, error) {
	f, err := os.Open(caminho)
	if err != nil {
		return "", err
	}
	defer f.Close()

	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return "", fmt.Errorf("%w: imagem ilegível: %v", ErrFormatoNaoSuportado, err)
	}
	if cfg.Width*cfg.Height > maxPixels {
		return "", fmt.Errorf("imagem grande demais (%dx%d)", cfg.Width, cfg.Height)
	}
	if _, err := f.Seek(0, 0); err != nil {
		return "", err
	}
	img, _, err := image.Decode(f)
	if err != nil {
		return "", fmt.Errorf("%w: imagem ilegível: %v", ErrFormatoNaoSuportado, err)
	}

	fator := 1
	if cfg.Width < larguraMinima {
		fator = min(ampliacaoMax, (larguraAlvo+cfg.Width-1)/cfg.Width)
	}
	b := img.Bounds()
	dst := image.NewGray(image.Rect(0, 0, b.Dx()*fator, b.Dy()*fator))
	draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src) // fundo branco (PNG com transparência)
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, b, draw.Over, nil)   // amplia e converte para cinza

	out, err := os.CreateTemp("", "fincer-ocr-*.png")
	if err != nil {
		return "", err
	}
	if err := png.Encode(out, dst); err != nil {
		out.Close()
		os.Remove(out.Name())
		return "", err
	}
	if err := out.Close(); err != nil {
		os.Remove(out.Name())
		return "", err
	}
	return out.Name(), nil
}

// executar roda um comando externo com saída limitada e devolve o texto, sem espaços nas pontas.
func executar(ctx context.Context, nome string, args ...string) (string, error) {
	var stderr bytes.Buffer
	saida := &limitado{max: maxSaida}
	cmd := exec.CommandContext(ctx, nome, args...)
	cmd.Stdout, cmd.Stderr = saida, &stderr
	if err := cmd.Run(); err != nil {
		switch {
		case errors.Is(err, exec.ErrNotFound):
			return "", fmt.Errorf("%s não encontrado no sistema", nome)
		case saida.estourou:
			return "", fmt.Errorf("%s gerou mais de %d MB de texto; não parece um comprovante", nome, maxSaida>>20)
		case ctx.Err() != nil:
			return "", ctx.Err()
		}
		return "", fmt.Errorf("%s: %w: %s", nome, err, strings.TrimSpace(stderr.String()))
	}
	texto := strings.TrimSpace(saida.String())
	if texto == "" {
		return "", ErrSemTexto
	}
	return texto, nil
}

// limitado é um io.Writer que falha depois de max bytes (o processo externo recebe erro de escrita e para).
type limitado struct {
	bytes.Buffer
	max      int
	estourou bool
}

func (l *limitado) Write(p []byte) (int, error) {
	if l.Len()+len(p) > l.max {
		l.estourou = true
		return 0, errors.New("saída grande demais")
	}
	return l.Buffer.Write(p)
}
