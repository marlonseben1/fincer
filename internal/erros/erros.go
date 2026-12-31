// Package erros reúne os erros conhecidos do Fincer e a frase que o usuário vê para cada um.
// O resto do código importa este pacote no lugar do errors da biblioteca padrão.
package erros

import (
	"errors"
	"fmt"
)

// Erros conhecidos. Quem precisa decidir algo pelo motivo da falha usa Is com um destes;
// a frase para o usuário sai de Mensagem.
var (
	// Recebimento
	ErrArquivoGrande = errors.New("arquivo grande demais")
	ErrArquivoVazio  = errors.New("arquivo vazio")

	// Leitura (OCR)
	ErrFormatoNaoSuportado = errors.New("formato não suportado")
	ErrSemTexto            = errors.New("nenhum texto encontrado")
	ErrTextoGrande         = errors.New("texto lido grande demais")
	ErrTempoEsgotado       = errors.New("leitura passou do tempo limite")
	ErrMuitasTentativas    = errors.New("tentativas interrompidas demais")

	// Interpretação: o tipo não é conhecido, ou foi reconhecido mas faltou valor ou data.
	ErrComprovanteDesconhecido = errors.New("comprovante de tipo desconhecido")
	ErrComprovanteIncompleto   = errors.New("comprovante incompleto")

	// Banco
	ErrComprovanteNaoEncontrado = errors.New("comprovante não encontrado")
	ErrRegistrarLancamento      = errors.New("não foi possível registrar o lançamento")

	// Reações que não se aplicam a nenhum lançamento (ignoradas em silêncio).
	ErrEmojiDesconhecido = errors.New("emoji sem significado para lançamentos")
	ErrSemLancamento     = errors.New("mensagem sem comprovante nem lançamento")

	// Comando /fincer
	ErrContaDesconhecida = errors.New("conta desconhecida")
)

// frases que o usuário vê no Slack, na ordem em que são testadas.
var frases = []struct {
	err   error
	frase string
}{
	{ErrArquivoGrande, "O arquivo é grande demais para ser um comprovante."},
	{ErrArquivoVazio, "O arquivo veio vazio."},
	{ErrFormatoNaoSuportado, "Envie a imagem do comprovante, em PNG ou JPG."},
	{ErrSemTexto, "Não encontrei texto na imagem."},
	{ErrTextoGrande, "A imagem tem texto demais para ser um comprovante."},
	{ErrTempoEsgotado, "A leitura demorou demais. Tente enviar a imagem de novo."},
	{ErrMuitasTentativas, "Desisti depois de várias tentativas: o arquivo pode estar derrubando o serviço."},
	{ErrRegistrarLancamento, "O texto foi lido, mas não consegui registrar o lançamento."},
	{ErrContaDesconhecida, "Não conheço essa conta. Veja os nomes com `/fincer saldo`."},
}

// Mensagem devolve a frase que o usuário vê para err, sem detalhe interno.
// Erro desconhecido vira uma frase genérica; o detalhe fica no log.
func Mensagem(err error) string {
	for _, f := range frases {
		if errors.Is(err, f.err) {
			return f.frase
		}
	}
	return "Aconteceu um erro inesperado. Tente de novo."
}

// Wrap acrescenta contexto a err: Wrap(err, "mover %s", nome) vira "mover x: <err>".
// Com err nil, devolve nil.
func Wrap(err error, formato string, args ...any) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", fmt.Sprintf(formato, args...), err)
}

// Newf cria um erro com mensagem formatada. Aceita %w quando a causa não vai no fim.
func Newf(formato string, args ...any) error { return fmt.Errorf(formato, args...) }

// New, Is, As e Join são os do pacote errors da biblioteca padrão.
func New(texto string) error      { return errors.New(texto) }
func Is(err, alvo error) bool     { return errors.Is(err, alvo) }
func As(err error, alvo any) bool { return errors.As(err, alvo) }
func Join(errs ...error) error    { return errors.Join(errs...) }
