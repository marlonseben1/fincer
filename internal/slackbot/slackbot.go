// Package slackbot é a porta de entrada pelo Slack: recebe arquivos do canal via Socket Mode
// (sem abrir porta no roteador), coloca na fila e responde na thread com o resultado; recebe
// também as reações aos lançamentos e o comando /fincer.
//
// O laço de eventos só confirma (ack) e enfileira; o download e as respostas rodam num
// consumidor separado. Assim o ack sai em milissegundos e o Slack não reenvia eventos.
// A exceção é o /fincer: a resposta vai no próprio ack (ver comando).
package slackbot

import (
	"cmp"
	"context"
	"encoding/json"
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
	"github.com/marlonseben1/fincer/internal/erros"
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
	api         *slack.Client
	sm          *socketmode.Client
	receptor    Receptor
	lancamentos *lancamentos.Repo
	canalID     string
	usuarios    []string
	log         *slog.Logger
	botUserID   string
	urlSlack    string // do workspace, sem a barra final: base dos links para mensagens

	mensagens chan *slackevents.MessageEvent
	reacoes   chan reacao
	mu        sync.Mutex
	vistas    map[string]time.Time // eventos já enfileirados (o Slack pode reenviar o mesmo evento)
}

// reacao é um emoji que um usuário autorizado pôs ou tirou de uma mensagem do canal.
type reacao struct {
	canal, ts  string // mensagem que recebeu a reação
	emoji      string // shortname sem os dois-pontos e sem tom de pele
	adicionada bool
}

func Novo(cfg config.Slack, receptor Receptor, lanc *lancamentos.Repo, log *slog.Logger) *Bot {
	api := slack.New(cfg.BotToken,
		slack.OptionAppLevelToken(cfg.AppToken),
		slack.OptionHTTPClient(&http.Client{Timeout: tempoHTTP}))
	return &Bot{
		api:         api,
		sm:          socketmode.New(api),
		receptor:    receptor,
		lancamentos: lanc,
		canalID:     cfg.CanalID,
		usuarios:    cfg.Usuarios,
		log:         log.With("componente", "slack"),
		mensagens:   make(chan *slackevents.MessageEvent, 100),
		reacoes:     make(chan reacao, 100),
		vistas:      map[string]time.Time{},
	}
}

// Rodar conecta ao Slack e trata eventos até o contexto ser cancelado.
func (b *Bot) Rodar(ctx context.Context) error {
	auth, err := b.api.AuthTestContext(ctx)
	if err != nil {
		return erros.Wrap(err, "autenticar no Slack (confira SLACK_BOT_TOKEN)")
	}
	b.botUserID = auth.UserID
	b.urlSlack = strings.TrimSuffix(auth.URL, "/")
	b.log.Info("autenticado", "workspace", auth.Team, "bot", auth.User, "canal", b.canalID)

	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		err := b.sm.RunContext(ctx)
		if ctx.Err() != nil {
			return nil
		}
		return erros.Wrap(err, "socket mode (confira SLACK_APP_TOKEN)")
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
		switch e := ev.InnerEvent.Data.(type) {
		case *slackevents.MessageEvent:
			b.enfileirar(ctx, e)
		case slackevents.MessageEvent:
			b.enfileirar(ctx, &e)
		case *slackevents.ReactionAddedEvent:
			b.enfileirarReacao(ctx, *e, true)
		case *slackevents.ReactionRemovedEvent:
			b.enfileirarReacao(ctx, slackevents.ReactionAddedEvent(*e), false)
		}
	case socketmode.EventTypeSlashCommand:
		b.comando(ctx, evt)
	case socketmode.EventTypeInteractive:
		b.ack(ctx, evt) // botões entram numa próxima etapa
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
	if b.repetido(msg.Channel + "/" + msg.TimeStamp) {
		b.log.Debug("evento reenviado ignorado", "ts", msg.TimeStamp)
		return
	}
	select {
	case b.mensagens <- msg:
	case <-ctx.Done():
	}
}

// enfileirarReacao filtra a reação e a entrega ao consumidor, ignorando reenvios.
func (b *Bot) enfileirarReacao(ctx context.Context, ev slackevents.ReactionAddedEvent, adicionada bool) {
	r, ok := b.traduzirReacao(ev, adicionada)
	if !ok {
		return
	}
	// No reenvio o event_ts é o mesmo; pôr, tirar e pôr de novo geram três event_ts diferentes.
	if b.repetido(fmt.Sprintf("reacao/%t/%s/%s/%s/%s/%s", adicionada, ev.User, r.canal, r.ts, ev.Reaction, ev.EventTimestamp)) {
		b.log.Debug("reação reenviada ignorada", "ts", r.ts, "emoji", r.emoji)
		return
	}
	select {
	case b.reacoes <- r:
	case <-ctx.Done():
	}
}

// traduzirReacao filtra o evento de reação; ok = false quando ele deve ser ignorado.
// reaction_added e reaction_removed têm os mesmos campos.
func (b *Bot) traduzirReacao(ev slackevents.ReactionAddedEvent, adicionada bool) (r reacao, ok bool) {
	emoji, _, _ := strings.Cut(ev.Reaction, "::") // "+1::skin-tone-2" → "+1"
	switch {
	case ev.User == b.botUserID:
		return r, false // ⏳ ✅ ⚠️ ❌ do próprio bot
	case ev.Item.Type != "message" || ev.Item.Channel != b.canalID || ev.Item.Timestamp == "" || emoji == "":
		return r, false
	case len(b.usuarios) > 0 && !slices.Contains(b.usuarios, ev.User):
		b.log.Debug("reação de usuário não autorizado ignorada", "usuario", ev.User)
		return r, false
	}
	return reacao{canal: ev.Item.Channel, ts: ev.Item.Timestamp, emoji: emoji, adicionada: adicionada}, true
}

// repetido marca a chave como vista e diz se ela já tinha sido vista na última hora.
func (b *Bot) repetido(chave string) bool {
	agora := time.Now()
	b.mu.Lock()
	defer b.mu.Unlock()
	_, visto := b.vistas[chave]
	b.vistas[chave] = agora
	for k, t := range b.vistas {
		if agora.Sub(t) > time.Hour {
			delete(b.vistas, k)
		}
	}
	return visto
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
		case r := <-b.reacoes:
			b.reagiu(ctx, r)
		}
	}
}

// reagiu aplica a reação ao lançamento da mensagem e reescreve o resumo com o estado novo.
func (b *Bot) reagiu(ctx context.Context, r reacao) {
	// Gravar e avisar o Slack não podem ficar pela metade no desligamento.
	ctx, cancelar := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancelar()
	log := b.log.With("ts", r.ts, "emoji", r.emoji, "adicionada", r.adicionada)

	res, err := b.lancamentos.AplicarReacao(ctx, r.canal, r.ts, r.emoji, r.adicionada)
	switch {
	case erros.Is(err, erros.ErrEmojiDesconhecido), erros.Is(err, erros.ErrSemLancamento):
		log.Debug("reação sem efeito", "motivo", err)
		return
	case err != nil:
		log.Error("falha ao aplicar reação", "erro", err)
		return
	}
	if res.Aviso != "" {
		b.responder(ctx, r.canal, res.ThreadTS, ":warning: "+res.Aviso)
	}
	l := res.Lancamento
	if !res.Mudou || l.SlackTS == "" {
		return
	}
	log.Info("lançamento atualizado por reação", "lancamento", l.ID, "tipo", l.Tipo, "status", l.Status,
		"categoria", l.Categoria.Emoji)
	// escape = true, como em responder: um nome com <!channel> não notifica o canal.
	if _, _, _, err := b.api.UpdateMessageContext(ctx, l.SlackCanal, l.SlackTS,
		slack.MsgOptionText(resumoLancamento(l, res.Dados), true)); err != nil {
		log.Warn("falha ao atualizar o resumo no Slack", "erro", err)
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
	falhar := func(err error) bool {
		b.responder(ctx, msg.Channel, thread, fmt.Sprintf(":x: Não consegui receber `%s`. %s", arq.Name, erros.Mensagem(err)))
		return false
	}

	// Em alguns eventos o arquivo vem incompleto; busca os detalhes.
	if arq.URLPrivateDownload == "" {
		completo, _, _, err := b.api.GetFileInfoContext(ctx, arq.ID, 0, 0)
		if err != nil {
			log.Error("falha ao obter detalhes do arquivo", "erro", err)
			return falhar(err)
		}
		arq = *completo
	}
	if arq.Size > fila.TamanhoMaximo {
		return falhar(erros.ErrArquivoGrande)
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
	case erros.Is(err, erros.ErrArquivoGrande), erros.Is(err, erros.ErrArquivoVazio):
		return falhar(err)
	case err != nil:
		log.Error("falha ao receber arquivo", "erro", err)
		return falhar(err)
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
	// O resumo também vai para o canal ("Also send to channel"): é o mesmo ts, então reações e
	// chat.update valem nas duas cópias.
	return b.responder(ctx, c.SlackCanal, cmp.Or(c.SlackThreadTS, c.SlackTS), resumo(c, r),
		slack.MsgOptionBroadcast())
}

// Falhou implementa fila.Notificador.
func (b *Bot) Falhou(ctx context.Context, c comprovantes.Comprovante, err error, restantes int) {
	if c.Origem != comprovantes.OrigemSlack {
		return
	}
	b.finalizar(ctx, c, restantes, emojiErro)
	b.responder(ctx, c.SlackCanal, cmp.Or(c.SlackThreadTS, c.SlackTS),
		fmt.Sprintf(":x: Não consegui processar o comprovante #%d. %s", c.ID, erros.Mensagem(err)))
}

// resumo monta a resposta da thread. Com lançamento criado, é o resumoLancamento dele.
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
	return resumoLancamento(r.Lancamento, c.Dados)
}

// resumoLancamento mostra o lançamento como está no banco, ex.:
//
//	:money_with_wings: *Despesa · R$ 14,00* · 29/12 · MP *LOJAEXEMPLO · débito
//	Categoria sugerida: :hamburger: Alimentação · reaja com ela para confirmar
//
// É a resposta na thread e é reescrito (chat.update) a cada reação que muda o lançamento.
// dados é o comprovantes.dados dele: sem tipo, é de onde saem os nomes de origem e destino.
func resumoLancamento(l lancamentos.Lancamento, dados string) string {
	titulo := map[lancamentos.Tipo]string{
		lancamentos.Despesa:        ":money_with_wings: *Despesa · %s*",
		lancamentos.Receita:        ":moneybag: *Receita · %s*",
		lancamentos.Transferencia:  ":left_right_arrow: *Transferência · %s*",
		lancamentos.TipoIndefinido: ":grey_question: *%s*",
	}[l.Tipo]
	partes := []string{fmt.Sprintf(titulo, reais(l.Valor))}
	if d, err := time.Parse(time.DateOnly, l.Data); err == nil {
		partes = append(partes, d.Format("02/01"))
	}
	if l.Tipo == lancamentos.Transferencia {
		partes = append(partes, l.ContaNome+" → "+l.ContaDestinoNome)
	}
	quem := l.FavorecidoNome
	if quem == "" {
		// Sem direção lida não há favorecido: mostra os dois lados lidos, se o JSON tiver algum.
		var campos map[string]string
		if json.Unmarshal([]byte(dados), &campos) == nil {
			origem, destino := campos["Origem/Nome"], campos["Destino/Nome"]
			if origem != "" || destino != "" {
				quem = cmp.Or(origem, "?") + " → " + cmp.Or(destino, "?")
			}
		}
	}
	meio := map[lancamentos.Meio]string{lancamentos.Pix: "Pix", lancamentos.Debito: "débito"}[l.Meio]
	for _, p := range []string{quem, meio, l.Descricao} {
		if p != "" {
			partes = append(partes, p)
		}
	}

	var categoria string
	if c := l.Categoria; c.ID != 0 {
		categoria = fmt.Sprintf(":%s: %s", c.Emoji, c.Nome)
	}
	var estado string
	switch {
	case l.Status == lancamentos.Ignorado:
		estado = ":no_entry_sign: Ignorado"
	case l.Status == lancamentos.Confirmado && categoria != "":
		estado = ":white_check_mark: Confirmado · " + categoria
	case l.Status == lancamentos.Confirmado:
		estado = ":white_check_mark: Confirmado"
	case l.Tipo == lancamentos.TipoIndefinido:
		estado = "Não identifiquei se é receita ou despesa. Reaja com uma categoria, " +
			"com :left_right_arrow: se for transferência ou com :no_entry_sign: para ignorar."
	case l.Tipo == lancamentos.Transferencia:
		estado = "Pendente"
	case categoria != "":
		estado = "Categoria sugerida: " + categoria + " · reaja com ela para confirmar"
	default:
		estado = "Sem categoria · reaja com o emoji da categoria para confirmar"
	}
	return strings.Join(partes, " · ") + "\n" + estado
}

// reais formata centavos no padrão brasileiro: 123456 → "R$ 1.234,56"; -5 → "-R$ 0,05".
// Lançamentos têm valor positivo (o sinal vem do tipo); saldos e ajustes podem ser negativos.
func reais(centavos int64) string {
	sinal := ""
	if centavos < 0 {
		sinal, centavos = "-", -centavos
	}
	inteiro := strconv.FormatInt(centavos/100, 10)
	for i := len(inteiro) - 3; i > 0; i -= 3 {
		inteiro = inteiro[:i] + "." + inteiro[i:]
	}
	return fmt.Sprintf("%sR$ %s,%02d", sinal, inteiro, centavos%100)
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
func (b *Bot) responder(ctx context.Context, canal, threadTS, texto string, extras ...slack.MsgOption) string {
	// escape = true: um nome de arquivo com <!channel> não notifica o canal inteiro.
	opcoes := append([]slack.MsgOption{slack.MsgOptionText(texto, true), slack.MsgOptionTS(threadTS)}, extras...)
	_, ts, err := b.api.PostMessageContext(ctx, canal, opcoes...)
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
	return erros.As(err, &resp) && resp.Err == codigo
}
