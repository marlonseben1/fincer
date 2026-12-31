package fila

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/marlonseben1/fincer/internal/comprovantes"
	"github.com/marlonseben1/fincer/internal/lancamentos"
	"github.com/marlonseben1/fincer/internal/nubank"
)

// Extrator transforma um arquivo de comprovante em texto.
type Extrator interface {
	Extrair(ctx context.Context, caminho string) (string, error)
}

// Notificador avisa a porta de entrada (ex.: Slack) sobre o resultado.
// restantes = quantos comprovantes da mesma mensagem ainda estão na fila.
type Notificador interface {
	// Processado devolve o ts da resposta publicada no canal c.SlackCanal ("" se não respondeu).
	// Quando há lançamento novo, o worker guarda esse ts nele: é ali que o usuário vai reagir.
	Processado(ctx context.Context, c comprovantes.Comprovante, r Resultado, restantes int) (ts string)
	Falhou(ctx context.Context, c comprovantes.Comprovante, restantes int)
}

// Situacao do comprovante depois de lido com sucesso.
type Situacao string

const (
	Lancado        Situacao = "lancado"         // lançamento pendente criado (ou retomado após queda)
	JaLancado      Situacao = "ja_lancado"      // outro comprovante com o mesmo ID de transação já gerou o lançamento
	NaoReconhecido Situacao = "nao_reconhecido" // o texto não é de um comprovante conhecido
	Incompleto     Situacao = "incompleto"      // tipo reconhecido, mas sem valor ou data legível
)

// Resultado é o que a porta de entrada precisa para avisar o usuário.
type Resultado struct {
	Situacao   Situacao
	Leitura    nubank.Leitura         // o que foi entendido do texto (valor, data, contraparte…)
	Lancamento lancamentos.Lancamento // Lancado: o pendente; JaLancado: o que já existia
}

type Worker struct {
	Pastas        Pastas
	Repo          *comprovantes.Repo
	Lancamentos   *lancamentos.Repo
	Extrator      Extrator
	Notificador   Notificador
	Titular       string // nome completo do dono da conta: decide se um Pix é receita ou despesa
	Log           *slog.Logger
	Intervalo     time.Duration // varredura periódica (para arquivos colocados à mão)
	TempoLimite   time.Duration // por arquivo
	MaxTentativas int           // retomadas após queda antes de desistir do arquivo

	mu         sync.Mutex
	vistos     map[string]assinatura // tamanho e data na varredura anterior
	confiaveis map[string]bool       // gravados de forma atômica pela Fila: não precisam esperar
	acordar    chan struct{}
}

type assinatura struct {
	tamanho int64
	mtime   time.Time
}

func NovoWorker(p Pastas, repo *comprovantes.Repo, lanc *lancamentos.Repo, ext Extrator, titular string, log *slog.Logger) *Worker {
	return &Worker{
		Pastas:        p,
		Repo:          repo,
		Lancamentos:   lanc,
		Extrator:      ext,
		Titular:       titular,
		Log:           log,
		Intervalo:     15 * time.Second,
		TempoLimite:   2 * time.Minute,
		MaxTentativas: 3,
		vistos:        map[string]assinatura{},
		confiaveis:    map[string]bool{},
		acordar:       make(chan struct{}, 1),
	}
}

// Avisar marca um arquivo recém-gravado pela Fila como pronto e acorda o worker.
func (w *Worker) Avisar(arquivo string) {
	w.mu.Lock()
	w.confiaveis[arquivo] = true
	w.mu.Unlock()
	select {
	case w.acordar <- struct{}{}:
	default:
	}
}

// Rodar processa a pasta entrada/ até o contexto ser cancelado.
func (w *Worker) Rodar(ctx context.Context) error {
	if err := w.recuperarInterrompidos(); err != nil {
		return err
	}
	ticker := time.NewTicker(w.Intervalo)
	defer ticker.Stop()
	for {
		if err := w.ProcessarPendentes(ctx); err != nil {
			w.Log.Error("falha ao varrer entrada/", "erro", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		case <-w.acordar:
		}
	}
}

// recuperarInterrompidos devolve para entrada/ o que ficou em processando/ (ex.: o container reiniciou).
func (w *Worker) recuperarInterrompidos() error {
	itens, err := os.ReadDir(w.Pastas.Processando())
	if err != nil {
		return fmt.Errorf("ler processando/: %w", err)
	}
	for _, e := range itens {
		if ignorar(e) {
			continue
		}
		w.Log.Warn("retomando comprovante interrompido", "arquivo", e.Name())
		if err := os.Rename(filepath.Join(w.Pastas.Processando(), e.Name()),
			filepath.Join(w.Pastas.Entrada(), e.Name())); err != nil {
			return fmt.Errorf("retomar %s: %w", e.Name(), err)
		}
		w.Avisar(e.Name())
	}
	return nil
}

// ProcessarPendentes processa, em ordem de nome, os arquivos prontos em entrada/.
//
// Um arquivo colocado à mão só é considerado pronto quando tamanho e data não mudam
// entre duas varreduras: assim uma cópia lenta via SMB não é lida pela metade.
func (w *Worker) ProcessarPendentes(ctx context.Context) error {
	itens, err := os.ReadDir(w.Pastas.Entrada()) // já vem ordenado por nome
	if err != nil {
		return err
	}

	atuais := make(map[string]assinatura, len(itens))
	for _, e := range itens {
		if ctx.Err() != nil {
			break
		}
		if ignorar(e) {
			continue
		}
		info, err := e.Info()
		if err != nil || info.Size() == 0 {
			continue
		}
		nome, sig := e.Name(), assinatura{info.Size(), info.ModTime()}

		w.mu.Lock()
		pronto := w.confiaveis[nome] || w.vistos[nome] == sig
		w.mu.Unlock()
		if !pronto {
			atuais[nome] = sig
			continue
		}

		if err := w.processar(ctx, nome); err != nil && !errors.Is(err, context.Canceled) {
			w.Log.Error("falha ao processar comprovante", "arquivo", nome, "erro", err)
		}
		w.mu.Lock()
		delete(w.confiaveis, nome)
		w.mu.Unlock()
	}

	w.mu.Lock()
	w.vistos = atuais
	w.mu.Unlock()
	return nil
}

func (w *Worker) processar(ctx context.Context, nome string) error {
	origem := filepath.Join(w.Pastas.Entrada(), nome)
	hash, err := hashArquivo(origem)
	if err != nil {
		return fmt.Errorf("calcular hash: %w", err)
	}

	c, err := w.registro(ctx, nome, hash)
	if err != nil {
		return err
	}
	if c.Status == comprovantes.StatusProcessado && nome != c.Arquivo {
		// Cópia de um comprovante já lido (ex.: veio pelo Slack e depois pela pasta).
		// O original está em processados/; descarta a cópia sem notificar de novo.
		w.Log.Info("cópia de comprovante já processado descartada", "arquivo", nome, "comprovante", c.ID)
		return os.Remove(origem)
	}

	emProcesso := filepath.Join(w.Pastas.Processando(), c.Arquivo)
	if err := os.Rename(origem, emProcesso); err != nil {
		return fmt.Errorf("mover para processando/: %w", err)
	}
	if c.Status != comprovantes.StatusProcessando {
		c.Tentativas = 0 // nova rodada (primeira vez ou reprocessamento pedido); só quedas acumulam
	}
	c.Tentativas++
	c.Status, c.Erro = comprovantes.StatusProcessando, ""
	if err := w.Repo.Atualizar(ctx, &c); err != nil {
		if rerr := os.Rename(emProcesso, origem); rerr != nil {
			err = errors.Join(err, rerr)
		}
		return err
	}

	log := w.Log.With("comprovante", c.ID, "arquivo", c.Arquivo)
	inicio := time.Now()
	texto, errExtracao := w.extrair(ctx, c, emProcesso)
	if ctx.Err() != nil {
		// Desligando: o arquivo fica em processando/ e é retomado no próximo boot.
		log.Info("extração interrompida pelo desligamento; será retomada")
		return ctx.Err()
	}

	// A partir daqui a finalização não pode ser interrompida pela metade.
	fim, cancelar := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancelar()

	// O lançamento é criado ANTES de mover o arquivo: se o processo cair entre os dois, o arquivo
	// volta de processando/ no próximo boot e CriarPendente devolve o lançamento já criado.
	var res Resultado
	if errExtracao == nil {
		c.Texto = texto
		res, errExtracao = w.lancar(fim, &c, log)
	}
	destino := w.Pastas.Processados()
	if errExtracao != nil {
		destino = w.Pastas.Erro()
		c.Status, c.Erro = comprovantes.StatusErro, errExtracao.Error()
		c.TipoDetectado, c.Dados, c.IDTransacao = "", "", ""
	} else {
		c.Status = comprovantes.StatusProcessado
	}
	if err := os.Rename(emProcesso, filepath.Join(destino, c.Arquivo)); err != nil {
		return fmt.Errorf("mover para %s: %w", filepath.Base(destino), err)
	}
	if err := w.Repo.Atualizar(fim, &c); err != nil {
		return err
	}

	restantes, err := w.Repo.PendentesNaMensagem(fim, c.SlackCanal, c.SlackTS)
	if err != nil {
		log.Warn("não consegui contar pendentes da mensagem", "erro", err)
	}
	if errExtracao != nil {
		log.Warn("comprovante com erro", "erro", errExtracao, "duracao", time.Since(inicio))
		w.Notificador.Falhou(fim, c, restantes)
		return nil
	}
	log.Info("comprovante processado", "situacao", res.Situacao, "lancamento", res.Lancamento.ID,
		"duracao", time.Since(inicio))
	ts := w.Notificador.Processado(fim, c, res, restantes)
	if res.Situacao == Lancado && ts != "" {
		if err := w.Lancamentos.GravarMensagem(fim, res.Lancamento.ID, c.SlackCanal, ts); err != nil {
			log.Warn("não consegui guardar a mensagem do resumo no lançamento", "erro", err)
		}
	}
	return nil
}

// lancar interpreta o texto, preenche os campos de interpretação de c e cria o lançamento pendente.
// Comprovante não reconhecido ou incompleto não é erro: o OCR deu certo e o usuário é avisado.
// Só devolve erro se o banco falhar; aí o comprovante vai para erro/ e pode ser reprocessado.
func (w *Worker) lancar(ctx context.Context, c *comprovantes.Comprovante, log *slog.Logger) (Resultado, error) {
	leitura, errLeitura := nubank.Interpretar(c.Texto, w.Titular)
	dados, err := json.Marshal(leitura.Campos)
	if err != nil {
		return Resultado{}, fmt.Errorf("converter campos lidos: %w", err)
	}
	c.TipoDetectado, c.Dados, c.IDTransacao = string(leitura.Tipo), string(dados), leitura.IDTransacao

	res := Resultado{Leitura: leitura}
	switch {
	case errors.Is(errLeitura, nubank.ErrDesconhecido):
		res.Situacao = NaoReconhecido
		return res, nil
	case errLeitura != nil:
		log.Warn("comprovante reconhecido, mas incompleto", "tipo", leitura.Tipo, "erro", errLeitura)
		res.Situacao = Incompleto
		return res, nil
	}

	tipo := lancamentos.TipoIndefinido
	switch leitura.Direcao {
	case nubank.Entrada:
		tipo = lancamentos.Receita
	case nubank.Saida:
		tipo = lancamentos.Despesa
	}
	l, duplicado, err := w.Lancamentos.CriarPendente(ctx, lancamentos.Novo{
		Tipo:          tipo,
		Valor:         leitura.Valor,
		Data:          leitura.Quando.Format(time.DateOnly),
		Descricao:     leitura.Descricao,
		Meio:          lancamentos.Meio(leitura.Meio),
		IDExterno:     leitura.IDTransacao,
		ComprovanteID: c.ID,
		Favorecido: lancamentos.Favorecido{
			Nome:            leitura.Contraparte.Nome,
			NomeNormalizado: nubank.Normalizar(leitura.Contraparte.Nome),
			Documento:       leitura.Contraparte.Documento,
		},
	})
	if err != nil {
		log.Error("falha ao registrar lançamento", "erro", err)
		return res, errors.New("o texto foi lido, mas não foi possível registrar o lançamento")
	}
	res.Situacao, res.Lancamento = Lancado, l
	if duplicado {
		res.Situacao = JaLancado
	}
	return res, nil
}

// registro encontra o comprovante pelo hash ou cria um (arquivo colocado à mão em entrada/).
func (w *Worker) registro(ctx context.Context, nome, hash string) (comprovantes.Comprovante, error) {
	c, achou, err := w.Repo.BuscarPorHash(ctx, hash)
	if err != nil || achou {
		return c, err
	}
	c = comprovantes.Comprovante{
		Hash:         hash,
		Arquivo:      nomeNaFila(hash, nome, time.Now()),
		NomeOriginal: truncar(nome, 255),
		Origem:       comprovantes.OrigemPasta,
		Status:       comprovantes.StatusRecebido,
	}
	criado, err := w.Repo.CriarSeNovo(ctx, &c)
	if err != nil || criado {
		return c, err
	}
	// O Slack registrou o mesmo arquivo neste meio-tempo.
	c, _, err = w.Repo.BuscarPorHash(ctx, hash)
	return c, err
}

// extrair roda o extrator com tempo limite e protege contra arquivos que derrubam o serviço.
func (w *Worker) extrair(ctx context.Context, c comprovantes.Comprovante, caminho string) (string, error) {
	if c.Tentativas > w.MaxTentativas {
		return "", fmt.Errorf("desisti depois de %d tentativas interrompidas (o arquivo pode estar derrubando o serviço)",
			c.Tentativas-1)
	}
	ctxExt, cancelar := context.WithTimeout(ctx, w.TempoLimite)
	defer cancelar()
	texto, err := w.Extrator.Extrair(ctxExt, caminho)
	if err != nil && errors.Is(ctxExt.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
		return "", fmt.Errorf("leitura passou do limite de %s", w.TempoLimite)
	}
	return texto, err
}
