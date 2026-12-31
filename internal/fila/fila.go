package fila

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/marlonseben1/fincer/internal/comprovantes"
)

// TamanhoMaximo de um comprovante. Comprovantes têm poucas centenas de KB.
const TamanhoMaximo = 20 << 20

var (
	ErrArquivoGrande = fmt.Errorf("arquivo maior que %d MB", TamanhoMaximo>>20)
	ErrArquivoVazio  = errors.New("arquivo vazio")
)

// Fila recebe comprovantes de qualquer porta de entrada (hoje: Slack) e os coloca em entrada/.
type Fila struct {
	pastas Pastas
	repo   *comprovantes.Repo
	avisar func(arquivo string) // acorda o worker; o arquivo foi gravado de forma atômica
	agora  func() time.Time
}

func Nova(p Pastas, repo *comprovantes.Repo, avisar func(arquivo string)) *Fila {
	if avisar == nil {
		avisar = func(string) {}
	}
	return &Fila{pastas: p, repo: repo, avisar: avisar, agora: time.Now}
}

type Entrada struct {
	NomeOriginal  string
	Origem        comprovantes.Origem
	SlackCanal    string
	SlackTS       string
	SlackThreadTS string
}

// Receber grava o conteúdo em entrada/ e registra o comprovante.
// Se o mesmo arquivo (mesmo hash) já foi recebido, devolve o existente com duplicado = true.
func (f *Fila) Receber(ctx context.Context, r io.Reader, e Entrada) (c comprovantes.Comprovante, duplicado bool, err error) {
	tmp, err := os.CreateTemp(f.pastas.tmp(), "recebendo-*")
	if err != nil {
		return c, false, fmt.Errorf("criar arquivo temporário: %w", err)
	}
	defer os.Remove(tmp.Name()) // no-op depois do rename

	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(r, TamanhoMaximo+1))
	if err == nil {
		err = tmp.Chmod(permArquivo)
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	switch {
	case err != nil:
		return c, false, fmt.Errorf("gravar comprovante: %w", err)
	case n > TamanhoMaximo:
		return c, false, ErrArquivoGrande
	case n == 0:
		return c, false, ErrArquivoVazio
	}
	hash := hex.EncodeToString(h.Sum(nil))

	c = comprovantes.Comprovante{
		Hash:          hash,
		Arquivo:       nomeNaFila(hash, e.NomeOriginal, f.agora()),
		NomeOriginal:  truncar(e.NomeOriginal, 255),
		Origem:        e.Origem,
		Status:        comprovantes.StatusRecebido,
		SlackCanal:    e.SlackCanal,
		SlackTS:       e.SlackTS,
		SlackThreadTS: e.SlackThreadTS,
	}
	criado, err := f.repo.CriarSeNovo(ctx, &c)
	if err != nil {
		return c, false, err
	}
	if !criado {
		return f.jaRecebido(ctx, tmp.Name(), hash, e)
	}

	if err := os.Rename(tmp.Name(), filepath.Join(f.pastas.Entrada(), c.Arquivo)); err != nil {
		// Desfaz o registro: sem isso, todo reenvio seria tratado como duplicado e nunca processado.
		if rerr := f.repo.Remover(context.WithoutCancel(ctx), c.ID); rerr != nil {
			err = errors.Join(err, rerr)
		}
		return c, false, fmt.Errorf("mover para entrada/: %w", err)
	}
	f.avisar(c.Arquivo)
	return c, false, nil
}

// jaRecebido trata um hash que já está no banco. Se o registro ficou órfão
// (status recebido, mas sem arquivo — ex.: queda de energia no meio do recebimento),
// aproveita o arquivo novo em vez de recusá-lo como duplicado.
func (f *Fila) jaRecebido(ctx context.Context, tmp, hash string, e Entrada) (comprovantes.Comprovante, bool, error) {
	existente, achou, err := f.repo.BuscarPorHash(ctx, hash)
	if err != nil {
		return existente, false, err
	}
	if !achou {
		return existente, false, fmt.Errorf("comprovante %s sumiu durante o recebimento", hash[:12])
	}
	destino := filepath.Join(f.pastas.Entrada(), existente.Arquivo)
	if existente.Status != comprovantes.StatusRecebido || existe(destino) {
		return existente, true, nil
	}

	existente.Origem, existente.SlackCanal = e.Origem, e.SlackCanal
	existente.SlackTS, existente.SlackThreadTS = e.SlackTS, e.SlackThreadTS
	if err := f.repo.Atualizar(ctx, &existente); err != nil {
		return existente, false, err
	}
	if err := os.Rename(tmp, destino); err != nil {
		return existente, false, fmt.Errorf("mover para entrada/: %w", err)
	}
	f.avisar(existente.Arquivo)
	return existente, false, nil
}
