// Package slackbot é a porta de entrada pelo Slack: recebe arquivos do canal via Socket Mode
// (sem abrir porta no roteador), coloca na fila e responde na thread com o resultado.
//
// O laço de eventos só confirma (ack) e enfileira; o download e as respostas rodam num
// consumidor separado. Assim o ack sai em milissegundos e o Slack não reenvia eventos.
package slackbot

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/slack-go/slack"
	"github.com/slack-go/slack/slackevents"
	"github.com/slack-go/slack/socketmode"
	"golang.org/x/sync/errgroup"

	"github.com/marlonseben1/fincer/internal/comprovantes"
	"github.com/marlonseben1/fincer/internal/config"
	"github.com/marlonseben1/fincer/internal/fila"
	"github.com/marlonseben1/fincer/internal/lancamentos"
)

const (
	tempoHTTP = 60 * time.Second

	emojiAguardando = "hourglass_flowing_sand"
	emojiOK         = "white_check_mark"
	emojiAviso      = "warning"
	emojiErro       = "x"
)

type Receptor interface {
	Receber(ctx context.Context, r io.Reader, e fila.Entrada) (comprovantes.Comprovante, bool, error)
}

type Bot struct {
	api       *slack.Client
	sm        *socketmode.Client
	receptor  Receptor
	canalID   string
	usuarios  []string
	log       *slog.Logger
	botUserID string

	mensagens chan *slackevents.MessageEvent
	mu        sync.Mutex
	vistas    map[string]time.Time // canal/ts já enfileirados (o Slack pode reenviar o mesmo evento)
}

func Novo(cfg config.Slack, receptor Receptor, log *slog.Logger) *Bot {
	api := slack.New(cfg.BotToken,
		slack.OptionAppLevelToken(cfg.AppToken),
		slack.OptionHTTPClient(&http.Client{Timeout: tempoHTTP}))
	return &Bot{
		api:       api,
		sm:        socketmode.New(api),
		receptor:  receptor,
		canalID:   cfg.CanalID,
		usuarios:  cfg.Usuarios,
		log:       log.With("componente", "slack"),
		mensagens: make(chan *slackevents.MessageEvent, 100),
		vistas:    map[string]time.Time{},
	}
}

// Rodar conecta ao Slack e trata eventos até o contexto ser cancelado.
func (b *Bot) Rodar(ctx context.Context) error {
	auth, err := b.api.AuthTestContext(ctx)
	if err != nil {
		return fmt.Errorf("autenticar no Slack (confira SLACK_BOT_TOKEN): %w", err)
	}
	b.botUserID = auth.UserID
	b.log.Info("autenticado", "workspace", auth.Team, "bot", auth.User, "canal", b.canalID)

	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		err := b.sm.RunContext(ctx)
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("socket mode (confira SLACK_APP_TOKEN): %w", err)
	})
	g.Go(func() error { b.lacoDeEventos(ctx); return nil })
	g.Go(func() error { b.consumir(ctx); return nil })
	return g.Wait()
}

func (b *Bot) lacoDeEventos(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case evt, ok := <-b.sm.Events:
			if !ok {
				return
			}
			b.tratar(ctx, evt)
		}
	}
}

func (b *Bot) tratar(ctx context.Context, evt socketmode.Event) {
	switch evt.Type {
	case socketmode.EventTypeConnecting:
		b.log.Debug("conectando ao Slack")
	case socketmode.EventTypeConnected:
		b.log.Info("conectado ao Slack (Socket Mode)")
	case socketmode.EventTypeConnectionError:
		b.log.Warn("erro de conexão com o Slack; tentando de novo", "detalhe", evt.Data)
	case socketmode.EventTypeEventsAPI:
		b.ack(ctx, evt)
		ev, ok := evt.Data.(slackevents.EventsAPIEvent)
		if !ok || ev.Type != slackevents.CallbackEvent {
			return
		}
		switch msg := ev.InnerEvent.Data.(type) {
		case *slackevents.MessageEvent:
			b.enfileirar(ctx, msg)
		case slackevents.MessageEvent:
			b.enfileirar(ctx, &msg)
		}
	case socketmode.EventTypeInteractive, socketmode.EventTypeSlashCommand:
		b.ack(ctx, evt) // botões e /fincer entram numa próxima etapa
	}
}

func (b *Bot) ack(ctx context.Context, evt socketmode.Event) {
	if evt.Request == nil {
		return
	}
	if err := b.sm.AckCtx(ctx, evt.Request.EnvelopeID, nil); err != nil && ctx.Err() == nil {
		b.log.Warn("falha ao confirmar evento", "erro", err)
	}
}

// enfileirar filtra a mensagem e a entrega ao consumidor, ignorando reenvios.
func (b *Bot) enfileirar(ctx context.Context, msg *slackevents.MessageEvent) {
	if !b.aceita(msg) {
		return
	}
	chave := msg.Channel + "/" + msg.TimeStamp
	agora := time.Now()
	b.mu.Lock()
	_, repetida := b.vistas[chave]
	b.vistas[chave] = agora
	for k, t := range b.vistas {
		if agora.Sub(t) > time.Hour {
			delete(b.vistas, k)
		}
	}
	b.mu.Unlock()
	if repetida {
		b.log.Debug("evento reenviado ignorado", "ts", msg.TimeStamp)
		return
	}
	select {
	case b.mensagens <- msg:
	case <-ctx.Done():
	}
}

func (b *Bot) aceita(msg *slackevents.MessageEvent) bool {
	switch {
	case msg.BotID != "" || msg.User == b.botUserID:
		return false // mensagens do próprio bot
	case msg.SubType != "" && msg.SubType != "file_share":
		return false // edições, exclusões, entradas no canal…
	case msg.Channel != b.canalID:
		return false
	case msg.Message == nil || len(msg.Message.Files) == 0:
		return false
	case len(b.usuarios) > 0 && !slices.Contains(b.usuarios, msg.User):
		b.log.Warn("arquivo de usuário não autorizado ignorado", "usuario", msg.User)
		return false
	}
	return true
}

func (b *Bot) consumir(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case msg := <-b.mensagens:
			b.mensagem(ctx, msg)
		}
	}
}

func (b *Bot) mensagem(ctx context.Context, msg *slackevents.MessageEvent) {
	ref := slack.NewRefToMessage(msg.Channel, msg.TimeStamp)
	thread := cmp.Or(msg.ThreadTimeStamp, msg.TimeStamp)
	b.reagir(ctx, emojiAguardando, ref)

	novos := 0
	for _, arq := range msg.Message.Files {
		if b.receberArquivo(ctx, msg, thread, arq) {
			novos++
		}
	}
	if novos == 0 {
		b.desreagir(ctx, emojiAguardando, ref)
	}
}

// receberArquivo baixa um arquivo direto para a fila. Devolve true se ele entrou na fila.
func (b *Bot) receberArquivo(ctx context.Context, msg *slackevents.MessageEvent, thread string, arq slack.File) bool {
	log := b.log.With("arquivo", arq.Name, "slack_file", arq.ID)
	falhar := func(texto string) bool {
		b.responder(ctx, msg.Channel, thread, ":x: "+texto)
		return false
	}

	// Em alguns eventos o arquivo vem incompleto; busca os detalhes.
	if arq.URLPrivateDownload == "" {
		completo, _, _, err := b.api.GetFileInfoContext(ctx, arq.ID, 0, 0)
		if err != nil {
			log.Error("falha ao obter detalhes do arquivo", "erro", err)
			return falhar(fmt.Sprintf("Não consegui acessar `%s`.", arq.Name))
		}
		arq = *completo
	}
	if arq.Size > fila.TamanhoMaximo {
		return falhar(fmt.Sprintf("`%s` passa de %d MB; não parece um comprovante.", arq.Name, fila.TamanhoMaximo>>20))
	}

	// Baixa em streaming: o arquivo vai direto para o disco, sem ficar inteiro na memória.
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(b.api.GetFileContext(ctx, arq.URLPrivateDownload, pw)) }()
	c, duplicado, err := b.receptor.Receber(ctx, pr, fila.Entrada{
		NomeOriginal:  arq.Name,
		Origem:        comprovantes.OrigemSlack,
		SlackCanal:    msg.Channel,
		SlackTS:       msg.TimeStamp,
		SlackThreadTS: thread,
	})
	pr.CloseWithError(io.ErrClosedPipe) // libera o download se o recebimento parou antes do fim

	switch {
	case errors.Is(err, fila.ErrArquivoGrande):
		return falhar(fmt.Sprintf("`%s` passa de %d MB; não parece um comprovante.", arq.Name, fila.TamanhoMaximo>>20))
	case errors.Is(err, fila.ErrArquivoVazio):
		return falhar(fmt.Sprintf("`%s` veio vazio.", arq.Name))
	case err != nil:
		log.Error("falha ao receber arquivo", "erro", err)
		return falhar(fmt.Sprintf("Não consegui receber `%s`. Tente de novo.", arq.Name))
	case duplicado:
		b.responder(ctx, msg.Channel, thread, fmt.Sprintf(
			":recycle: `%s` já tinha sido recebido em %s (comprovante #%d, status: %s).",
			arq.Name, c.CriadoEm.Local().Format("02/01/2006 15:04"), c.ID, c.Status))
		return false
	}
	log.Info("comprovante na fila", "comprovante", c.ID)
	return true
}

// Processado implementa fila.Notificador: responde na thread com o resumo do lançamento.
func (b *Bot) Processado(ctx context.Context, c comprovantes.Comprovante, r fila.Resultado, restantes int) string {
	if c.Origem != comprovantes.OrigemSlack {
		return ""
	}
	emoji := emojiOK
	if r.Situacao == fila.NaoReconhecido || r.Situacao == fila.Incompleto {
		emoji = emojiAviso
	}
	b.finalizar(ctx, c, restantes, emoji)
	return b.responder(ctx, c.SlackCanal, cmp.Or(c.SlackThreadTS, c.SlackTS), resumo(c, r))
}

// Falhou implementa fila.Notificador.
func (b *Bot) Falhou(ctx context.Context, c comprovantes.Comprovante, restantes int) {
	if c.Origem != comprovantes.OrigemSlack {
		return
	}
	b.finalizar(ctx, c, restantes, emojiErro)
	b.responder(ctx, c.SlackCanal, cmp.Or(c.SlackThreadTS, c.SlackTS),
		fmt.Sprintf(":x: Não consegui processar o comprovante #%d: %s", c.ID, c.Erro))
}

// resumo monta a resposta da thread, ex.:
//
//	:money_with_wings: *Despesa · R$ 14,00* · 29/12 · MP *LOJAEXEMPLO · débito
//	Sem categoria
func resumo(c comprovantes.Comprovante, r fila.Resultado) string {
	l := r.Leitura
	switch r.Situacao {
	case fila.NaoReconhecido:
		return fmt.Sprintf(":grey_question: Li o comprovante #%d, mas não reconheci o tipo. "+
			"Por enquanto entendo Pix e compras no débito do Nubank.", c.ID)
	case fila.Incompleto:
		return fmt.Sprintf(":grey_question: Li o comprovante #%d, mas não consegui ler o valor ou a data. "+
			"Nenhum lançamento foi criado.", c.ID)
	case fila.JaLancado:
		return fmt.Sprintf(":recycle: Esta transação já foi lançada (lançamento #%d, %s de %s). "+
			"Nenhum lançamento novo foi criado.", r.Lancamento.ID, reais(l.Valor), l.Quando.Format("02/01"))
	}

	meio := map[string]string{"pix": "Pix", "debito": "débito"}[l.Meio]
	if r.Lancamento.Tipo == lancamentos.TipoIndefinido {
		return fmt.Sprintf(":grey_question: *%s* · %s · %s → %s · %s\n"+
			"Não identifiquei se é receita ou despesa: o titular não aparece só de um lado. Indique qual é.",
			reais(l.Valor), l.Quando.Format("02/01"), cmp.Or(l.Origem.Nome, "?"), cmp.Or(l.Destino.Nome, "?"), meio)
	}

	emoji, tipo := ":money_with_wings:", "Despesa"
	if r.Lancamento.Tipo == lancamentos.Receita {
		emoji, tipo = ":moneybag:", "Receita"
	}
	partes := []string{fmt.Sprintf("%s *%s · %s*", emoji, tipo, reais(l.Valor)), l.Quando.Format("02/01")}
	for _, p := range []string{l.Contraparte.Nome, meio, l.Descricao} {
		if p != "" {
			partes = append(partes, p)
		}
	}
	categoria := "Sem categoria"
	if cat := r.Lancamento.Categoria; cat.ID != 0 {
		categoria = fmt.Sprintf("Categoria sugerida: :%s: %s", cat.Emoji, cat.Nome)
	}
	return strings.Join(partes, " · ") + "\n" + categoria
}

// reais formata centavos no padrão brasileiro: 123456 → "R$ 1.234,56".
// Lançamentos têm sempre valor positivo; o sinal vem do tipo.
func reais(centavos int64) string {
	inteiro := strconv.FormatInt(centavos/100, 10)
	for i := len(inteiro) - 3; i > 0; i -= 3 {
		inteiro = inteiro[:i] + "." + inteiro[i:]
	}
	return fmt.Sprintf("R$ %s,%02d", inteiro, centavos%100)
}

// finalizar troca a reação da mensagem; o ⏳ só sai quando todos os arquivos dela terminaram.
func (b *Bot) finalizar(ctx context.Context, c comprovantes.Comprovante, restantes int, emoji string) {
	ref := slack.NewRefToMessage(c.SlackCanal, c.SlackTS)
	if restantes == 0 {
		b.desreagir(ctx, emojiAguardando, ref)
	}
	b.reagir(ctx, emoji, ref)
}

// responder publica na thread e devolve o ts da mensagem ("" se falhou).
func (b *Bot) responder(ctx context.Context, canal, threadTS, texto string) string {
	// escape = true: um nome de arquivo com <!channel> não notifica o canal inteiro.
	_, ts, err := b.api.PostMessageContext(ctx, canal, slack.MsgOptionText(texto, true), slack.MsgOptionTS(threadTS))
	if err != nil {
		b.log.Warn("falha ao responder no Slack", "erro", err)
		return ""
	}
	return ts
}

func (b *Bot) reagir(ctx context.Context, emoji string, ref slack.ItemRef) {
	if err := b.api.AddReactionContext(ctx, emoji, ref); err != nil && !erroSlack(err, "already_reacted") {
		b.log.Warn("falha ao reagir (confira o escopo reactions:write)", "emoji", emoji, "erro", err)
	}
}

func (b *Bot) desreagir(ctx context.Context, emoji string, ref slack.ItemRef) {
	if err := b.api.RemoveReactionContext(ctx, emoji, ref); err != nil && !erroSlack(err, "no_reaction") {
		b.log.Warn("falha ao remover reação", "emoji", emoji, "erro", err)
	}
}

func erroSlack(err error, codigo string) bool {
	var resp slack.SlackErrorResponse
	return errors.As(err, &resp) && resp.Err == codigo
}
