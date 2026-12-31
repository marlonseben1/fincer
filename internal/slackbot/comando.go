package slackbot

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/slack-go/slack"
	"github.com/slack-go/slack/slackutilsx"
	"github.com/slack-go/slack/socketmode"

	"github.com/marlonseben1/fincer/internal/erros"
	"github.com/marlonseben1/fincer/internal/lancamentos"
)

// comando é o /fincer já filtrado e interpretado.
type comando struct {
	acao  string     // "ajuda", "resumo", "pendentes", "categorias", "saldo" ou "ajuste"
	ano   int        // resumo
	mes   time.Month // resumo
	conta string     // ajuste: nome como foi digitado
	valor int64      // ajuste: saldo informado, em centavos
}

// textoAjuda vai sem escape automático (é o texto do ack): "<" e ">" já escritos como entidades.
const textoAjuda = "*Comandos do /fincer*\n" +
	"`/fincer resumo [mês]` · entradas, saídas e saldo do mês, por categoria. " +
	"Mês: `12`, `dezembro`, `12/2026` ou `2026-12`; sem mês, o atual\n" +
	"`/fincer pendentes` · lançamentos esperando reação, com link para o resumo de cada um\n" +
	"`/fincer saldo` · saldo calculado de cada conta\n" +
	"`/fincer saldo &lt;conta&gt; &lt;valor&gt;` · corrige o saldo com um lançamento de ajuste, " +
	"ex.: `/fincer saldo Nubank 1.234,56`\n" +
	"`/fincer categorias` · emojis das categorias e das ações\n" +
	"`/fincer ajuda` · esta lista"

var nomesMeses = [...]string{"janeiro", "fevereiro", "março", "abril", "maio", "junho",
	"julho", "agosto", "setembro", "outubro", "novembro", "dezembro"}

// meses aceitos no /fincer resumo: número (1 ou 01), nome e as três primeiras letras.
var meses = func() map[string]time.Month {
	m := map[string]time.Month{"marco": time.March}
	for i, nome := range nomesMeses {
		mes := time.Month(i + 1)
		m[nome], m[nome[:3]], m[strconv.Itoa(i+1)], m[fmt.Sprintf("%02d", i+1)] = mes, mes, mes, mes
	}
	return m
}()

var (
	reAno    = regexp.MustCompile(`^20\d\d$`)
	reAnoMes = regexp.MustCompile(`^(20\d\d)-(\d{1,2})$`) // 2026-12
	// 1234 | 1234,5 | 1.234,56 | -50,00; ponto só como separador de milhar, para "1234.56" não virar 123456
	reValor = regexp.MustCompile(`^(-?)(\d{1,3}(?:\.\d{3}){1,3}|\d{1,12})(?:,(\d{1,2}))?$`)
	reReal  = regexp.MustCompile(`(-?)r\$\s*`) // "r$ 1,00" → "1,00"; "-r$ 1,00" → "-1,00"
)

// comando responde ao /fincer no próprio ack, só para quem pediu (efêmero): sem outra chamada à
// API e sem esperar o consumidor, que pode estar baixando um arquivo. As consultas são leituras
// curtas no SQLite; o tempo limite garante a resposta dentro dos 3 s que o Slack espera.
func (b *Bot) comando(ctx context.Context, evt socketmode.Event) {
	sc, ok := evt.Data.(slack.SlashCommand)
	if !ok || evt.Request == nil {
		b.ack(ctx, evt)
		return
	}
	cmd, texto := b.traduzirComando(sc, time.Now().In(lancamentos.Fuso))

	consulta, cancelar := context.WithTimeout(ctx, 2*time.Second)
	defer cancelar()
	var err error
	switch cmd.acao {
	case "ajuda":
		texto = textoAjuda
	case "resumo":
		var r lancamentos.ResumoMes
		r, err = b.lancamentos.ResumoDoMes(consulta, cmd.ano, cmd.mes)
		texto = textoResumo(r)
	case "pendentes":
		var lista []lancamentos.ItemPendente
		var total int
		lista, total, err = b.lancamentos.Pendentes(consulta)
		texto = textoPendentes(lista, total, b.urlSlack)
	case "categorias":
		var despesas, receitas []lancamentos.Categoria
		despesas, receitas, err = b.lancamentos.Categorias(consulta)
		texto = textoCategorias(despesas, receitas)
	case "saldo":
		var lista []lancamentos.Saldo
		lista, err = b.lancamentos.Saldos(consulta)
		texto = textoSaldos(lista)
	case "ajuste":
		var a lancamentos.AjusteSaldo
		a, err = b.lancamentos.AjustarSaldo(consulta, cmd.conta, cmd.valor)
		texto = fmt.Sprintf("%s: o saldo já era %s. Nada foi gravado.", a.Conta, reais(cmd.valor))
		if err == nil && a.Diferenca != 0 {
			b.log.Info("saldo ajustado pelo /fincer", "conta", a.Conta, "usuario", sc.UserID, "diferenca", a.Diferenca)
			texto = fmt.Sprintf(":white_check_mark: %s: saldo ajustado de %s para %s (ajuste de %s).",
				a.Conta, reais(a.Anterior), reais(cmd.valor), reais(a.Diferenca))
		}
	}
	switch {
	case erros.Is(err, erros.ErrContaDesconhecida):
		texto = ":warning: " + erros.Mensagem(err)
	case err != nil:
		b.log.Error("falha no /fincer", "acao", cmd.acao, "erro", err)
		texto = ":x: " + erros.Mensagem(err)
	}

	payload := map[string]string{"response_type": slack.ResponseTypeEphemeral, "text": texto}
	if err := b.sm.AckCtx(ctx, evt.Request.EnvelopeID, payload); err != nil && ctx.Err() == nil {
		b.log.Warn("falha ao responder o /fincer", "erro", err)
	}
}

// traduzirComando filtra e interpreta o /fincer. Quando ele não deve ser executado (usuário não
// autorizado, outro canal, texto que não entendi), devolve a resposta pronta no lugar do comando.
// hoje, em America/Sao_Paulo, decide o mês do resumo.
func (b *Bot) traduzirComando(sc slack.SlashCommand, hoje time.Time) (c comando, resposta string) {
	switch {
	case len(b.usuarios) > 0 && !slices.Contains(b.usuarios, sc.UserID):
		return c, "Você não tem permissão para usar o /fincer."
	case sc.ChannelID != b.canalID:
		return c, fmt.Sprintf("O /fincer só responde em <#%s>.", b.canalID)
	}
	// Minúsculas e sem "R$": o nome da conta é comparado sem diferenciar maiúsculas.
	campos := strings.Fields(reReal.ReplaceAllString(strings.ToLower(sc.Text), "$1"))
	if len(campos) == 0 {
		return comando{acao: "ajuda"}, ""
	}
	naoEntendi := fmt.Sprintf("Não entendi `/fincer %s`.\n\n%s", slackutilsx.EscapeMessage(strings.TrimSpace(sc.Text)), textoAjuda)
	acao, args := campos[0], campos[1:]
	switch acao {
	case "ajuda", "pendentes", "categorias":
		if len(args) > 0 {
			return c, naoEntendi
		}
		return comando{acao: acao}, ""

	case "resumo":
		// "dezembro de 2026" = "dezembro 2026" = "dezembro/2026" = "12/2026"
		var partes []string
		for _, p := range strings.FieldsFunc(strings.Join(args, " "), func(r rune) bool { return r == ' ' || r == '/' }) {
			if p != "de" {
				partes = append(partes, p)
			}
		}
		ano, mes := hoje.Year(), hoje.Month()
		switch m := reAnoMes.FindStringSubmatch(strings.Join(partes, " ")); {
		case len(partes) == 0:
		case m != nil && meses[m[2]] != 0:
			ano, _ = strconv.Atoi(m[1])
			mes = meses[m[2]]
		case len(partes) == 1 && meses[partes[0]] != 0:
			// O último que já começou: em janeiro, "12" é o dezembro que passou.
			mes = meses[partes[0]]
			if mes > hoje.Month() {
				ano--
			}
		case len(partes) == 2 && meses[partes[0]] != 0 && reAno.MatchString(partes[1]):
			mes = meses[partes[0]]
			ano, _ = strconv.Atoi(partes[1])
		default:
			return c, fmt.Sprintf("Não entendi o mês `%s`. Use, por exemplo, `12`, `dezembro`, `12/2026` ou `2026-12`.",
				slackutilsx.EscapeMessage(strings.Join(args, " ")))
		}
		return comando{acao: "resumo", ano: ano, mes: mes}, ""

	case "saldo":
		switch len(args) {
		case 0:
			return comando{acao: "saldo"}, ""
		case 1:
			return c, "Para corrigir o saldo, informe a conta e o valor, ex.: `/fincer saldo Nubank 1.234,56`."
		}
		texto := args[len(args)-1]
		m := reValor.FindStringSubmatch(texto)
		if m == nil {
			return c, fmt.Sprintf("Não entendi o valor `%s`. Use o formato `1.234,56`.", slackutilsx.EscapeMessage(texto))
		}
		centavos, _ := strconv.ParseInt(strings.ReplaceAll(m[2], ".", "")+(m[3] + "00")[:2], 10, 64)
		if m[1] == "-" {
			centavos = -centavos
		}
		return comando{acao: "ajuste", conta: strings.Join(args[:len(args)-1], " "), valor: centavos}, ""
	}
	return c, naoEntendi
}

// textoResumo é a resposta do /fincer resumo.
func textoResumo(r lancamentos.ResumoMes) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "*Resumo de %s de %d*\n", nomesMeses[r.Mes-1], r.Ano)
	if len(r.Categorias) == 0 && len(r.Transferencias) == 0 {
		sb.WriteString("Nenhum lançamento confirmado neste mês.\n")
	} else {
		fmt.Fprintf(&sb, "Entradas: %s\nSaídas: %s\n*Saldo do mês: %s*\n", reais(r.Entradas), reais(r.Saidas),
			reais(r.Entradas-r.Saidas))
	}
	titulos := map[lancamentos.Tipo]string{lancamentos.Receita: "\n*Entradas por categoria*\n",
		lancamentos.Despesa: "\n*Saídas por categoria*\n"}
	for i, t := range r.Categorias {
		if i == 0 || r.Categorias[i-1].Tipo != t.Tipo {
			sb.WriteString(titulos[t.Tipo])
		}
		nome := ":grey_question: Sem categoria"
		if t.Categoria.ID != 0 {
			nome = fmt.Sprintf(":%s: %s", t.Categoria.Emoji, t.Categoria.Nome)
		}
		fmt.Fprintf(&sb, "%s · %s\n", nome, reais(t.Total))
	}
	if len(r.Transferencias) > 0 {
		sb.WriteString("\n*Transferências* (fora das entradas e saídas)\n")
		for _, t := range r.Transferencias {
			fmt.Fprintf(&sb, ":left_right_arrow: %s → %s · %s\n", t.De, t.Para, reais(t.Total))
		}
	}
	if r.Pendentes > 0 {
		fmt.Fprintf(&sb, "\n:hourglass_flowing_sand: Fora dos totais: %s neste mês. Veja com `/fincer pendentes`.\n",
			plural(r.Pendentes, "lançamento pendente", "lançamentos pendentes"))
	}
	return strings.TrimSuffix(sb.String(), "\n")
}

// textoPendentes é a resposta do /fincer pendentes. Cada item repete a primeira linha do resumo
// da thread, com o link para ele (urlSlack é a do workspace, sem a barra final).
func textoPendentes(lista []lancamentos.ItemPendente, total int, urlSlack string) string {
	if total == 0 {
		return ":white_check_mark: Nenhum lançamento pendente."
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "*%s*", plural(total, "lançamento pendente", "lançamentos pendentes"))
	if total > len(lista) {
		fmt.Fprintf(&sb, "; estes são os %d mais antigos", len(lista))
	}
	sb.WriteString(":\n")
	for _, p := range lista {
		linha, _, _ := strings.Cut(resumoLancamento(p.Lancamento, p.Dados), "\n")
		// O texto vem do OCR: escapado à mão, porque o ack não passa pelo MsgOptionText.
		fmt.Fprintf(&sb, "• %s · ", slackutilsx.EscapeMessage(linha))
		if p.SlackTS == "" {
			sb.WriteString("sem resumo no Slack\n")
			continue
		}
		link := fmt.Sprintf("%s/archives/%s/p%s", urlSlack, p.SlackCanal, strings.ReplaceAll(p.SlackTS, ".", ""))
		if p.ThreadTS != "" && p.ThreadTS != p.SlackTS {
			link += "?thread_ts=" + p.ThreadTS
		}
		fmt.Fprintf(&sb, "<%s|abrir>\n", link)
	}
	sb.WriteString("Reaja no resumo de cada um: a categoria confirma, :left_right_arrow: marca transferência " +
		"e :no_entry_sign: ignora. Os emojis estão em `/fincer categorias`.")
	return sb.String()
}

// textoCategorias é a resposta do /fincer categorias: a cola das reações.
func textoCategorias(despesas, receitas []lancamentos.Categoria) string {
	var sb strings.Builder
	for _, grupo := range []struct {
		titulo string
		cats   []lancamentos.Categoria
	}{{"*Despesas*\n", despesas}, {"\n*Receitas*\n", receitas}} {
		sb.WriteString(grupo.titulo)
		for _, c := range grupo.cats {
			fmt.Fprintf(&sb, ":%s: %s\n", c.Emoji, c.Nome)
		}
	}
	fmt.Fprintf(&sb, "\n*Ações*\n"+
		":%s: inverte receita e despesa, ou o sentido da transferência\n"+
		":%s: transferência entre a conta e Investimentos; confirma\n"+
		":%s: ignora o lançamento\n\n"+
		"Reaja no resumo do bot ou na mensagem com a imagem, se ela tiver um comprovante só. "+
		"A categoria confirma; a última reação vence; tirar a reação desfaz o efeito dela.",
		lancamentos.EmojiInverter, lancamentos.EmojiTransferencia, lancamentos.EmojiIgnorar)
	return sb.String()
}

// textoSaldos é a resposta do /fincer saldo.
func textoSaldos(lista []lancamentos.Saldo) string {
	var sb strings.Builder
	sb.WriteString("*Saldo das contas*\n")
	semDirecao := 0
	for _, s := range lista {
		fmt.Fprintf(&sb, "%s: *%s*", s.Conta, reais(s.Valor))
		if s.Pendentes > 0 {
			fmt.Fprintf(&sb, " · inclui %s", plural(s.Pendentes, "pendente", "pendentes"))
		}
		sb.WriteString("\n")
		semDirecao += s.SemDirecao
	}
	if semDirecao > 0 {
		fmt.Fprintf(&sb, ":warning: Fora do saldo: %s sem direção. Veja com `/fincer pendentes`.\n",
			plural(semDirecao, "lançamento pendente", "lançamentos pendentes"))
	}
	sb.WriteString("Para corrigir um saldo: `/fincer saldo Nubank 1.234,56`.")
	return sb.String()
}

// plural escreve n com a forma certa: plural(1, "pendente", "pendentes") = "1 pendente".
func plural(n int, um, varios string) string {
	if n == 1 {
		return "1 " + um
	}
	return strconv.Itoa(n) + " " + varios
}
