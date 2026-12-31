// Package fila implementa a fila de comprovantes baseada em pastas:
//
//	entrada/      → arquivos aguardando processamento (Slack ou colocados à mão)
//	processando/  → arquivo sendo lido agora
//	processados/  → lidos com sucesso (o original fica guardado)
//	erro/         → não foi possível ler; para reprocessar, mova de volta para entrada/
package fila

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/marlonseben1/fincer/internal/erros"
)

const (
	// Pastas com setgid: arquivos novos herdam o grupo, e quem é do grupo (ex.: usuário do SMB) pode mexer.
	permPasta               = os.ModeSetgid | 0o770
	permArquivo os.FileMode = 0o660
)

type Pastas struct {
	Raiz string
}

func (p Pastas) Entrada() string     { return filepath.Join(p.Raiz, "entrada") }
func (p Pastas) Processando() string { return filepath.Join(p.Raiz, "processando") }
func (p Pastas) Processados() string { return filepath.Join(p.Raiz, "processados") }
func (p Pastas) Erro() string        { return filepath.Join(p.Raiz, "erro") }

// tmp guarda downloads incompletos; fica dentro da raiz para o rename ser atômico.
func (p Pastas) tmp() string { return filepath.Join(p.Raiz, ".tmp") }

// Criar garante que todas as pastas existam com as permissões certas.
func (p Pastas) Criar() error {
	for _, dir := range []string{p.Entrada(), p.Processando(), p.Processados(), p.Erro(), p.tmp()} {
		if err := os.MkdirAll(dir, permPasta); err != nil {
			return erros.Wrap(err, "criar pasta %s", dir)
		}
		// MkdirAll respeita a umask; aplica a permissão explicitamente.
		if err := os.Chmod(dir, permPasta); err != nil {
			return erros.Wrap(err, "ajustar permissão de %s", dir)
		}
	}
	return nil
}

// LimparTmp apaga downloads interrompidos. Chame antes de começar a receber arquivos.
func (p Pastas) LimparTmp() error {
	itens, err := os.ReadDir(p.tmp())
	if err != nil {
		return err
	}
	for _, e := range itens {
		if err := os.RemoveAll(filepath.Join(p.tmp(), e.Name())); err != nil {
			return err
		}
	}
	return nil
}

var extensaoValida = regexp.MustCompile(`^\.[a-z0-9]{1,8}$`)

// extensao devolve a extensão normalizada (".png") ou "" se for estranha.
func extensao(nome string) string {
	ext := strings.ToLower(strings.TrimSpace(filepath.Ext(strings.TrimSpace(nome))))
	if !extensaoValida.MatchString(ext) {
		return ""
	}
	return ext
}

// nomeNaFila gera um nome único, ordenável e seguro: 20261231-153000-<hash>.png
func nomeNaFila(hash, nomeOriginal string, agora time.Time) string {
	return fmt.Sprintf("%s-%s%s", agora.UTC().Format("20060102-150405"), hash[:12], extensao(nomeOriginal))
}

func hashArquivo(caminho string) (string, error) {
	f, err := os.Open(caminho)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func existe(caminho string) bool {
	_, err := os.Stat(caminho)
	return err == nil
}

// ignorar diz se uma entrada de diretório não deve ser tratada como comprovante.
func ignorar(e os.DirEntry) bool {
	nome := e.Name()
	return e.IsDir() || strings.HasPrefix(nome, ".") || strings.HasPrefix(nome, "~$") ||
		strings.EqualFold(nome, "Thumbs.db") || strings.EqualFold(nome, "desktop.ini")
}

// truncar corta s em no máximo n bytes sem quebrar caracteres.
func truncar(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func utf8RuneStart(b byte) bool { return b&0xC0 != 0x80 }
