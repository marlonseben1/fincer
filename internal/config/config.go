// Package config lê e valida a configuração do Fincer a partir de variáveis de ambiente.
package config

import (
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/marlonseben1/fincer/internal/erros"
)

type Slack struct {
	BotToken string   // xoxb-…
	AppToken string   // xapp-… (Socket Mode)
	CanalID  string   // obrigatório: o bot só aceita arquivos deste canal
	Usuarios []string // opcional: IDs de usuário do Slack que podem enviar (vazio = qualquer membro do canal)
}

type Config struct {
	Slack     Slack
	Titular   string        // nome completo do dono da conta, como nos comprovantes: decide receita × despesa
	DataDir   string        // contém fila/ (pastas) e banco/ (SQLite)
	Intervalo time.Duration // varredura de entrada/ para arquivos colocados à mão
	LogFormat string        // "text" ou "json"
	LogLevel  slog.Level
}

// Carregar lê a configuração do ambiente e devolve todos os problemas de uma vez.
func Carregar() (Config, error) {
	return carregar(os.Getenv)
}

func carregar(getenv func(string) string) (Config, error) {
	var problemas []error

	cfg := Config{
		Slack: Slack{
			BotToken: strings.TrimSpace(getenv("SLACK_BOT_TOKEN")),
			AppToken: strings.TrimSpace(getenv("SLACK_APP_TOKEN")),
			CanalID:  strings.TrimSpace(getenv("SLACK_CANAL_ID")),
			Usuarios: lista(getenv("SLACK_USUARIOS")),
		},
		Titular:   strings.Join(strings.Fields(getenv("FINCER_TITULAR")), " "),
		DataDir:   padrao(getenv("FINCER_DATA_DIR"), "./data"),
		LogFormat: padrao(getenv("LOG_FORMAT"), "text"),
	}

	if !strings.HasPrefix(cfg.Slack.BotToken, "xoxb-") {
		problemas = append(problemas, erros.New("SLACK_BOT_TOKEN ausente ou inválido (deve começar com xoxb-)"))
	}
	if !strings.HasPrefix(cfg.Slack.AppToken, "xapp-") {
		problemas = append(problemas, erros.New("SLACK_APP_TOKEN ausente ou inválido (deve começar com xapp-)"))
	}
	if c := cfg.Slack.CanalID; c == "" || (c[0] != 'C' && c[0] != 'G') {
		problemas = append(problemas, erros.New("SLACK_CANAL_ID ausente ou inválido (ID do #comprovantes, começa com C; veja em detalhes do canal)"))
	}

	if len(strings.Fields(cfg.Titular)) < 2 {
		problemas = append(problemas, erros.New("FINCER_TITULAR ausente ou incompleto (nome completo do titular, como aparece nos comprovantes)"))
	}

	intervalo, err := time.ParseDuration(padrao(getenv("FINCER_INTERVALO"), "15s"))
	if err == nil && intervalo <= 0 {
		err = erros.New("deve ser positivo")
	}
	if err != nil {
		problemas = append(problemas, erros.Wrap(err, "FINCER_INTERVALO inválido (use algo como 15s ou 1m)"))
	}
	cfg.Intervalo = intervalo

	if cfg.LogFormat != "text" && cfg.LogFormat != "json" {
		problemas = append(problemas, erros.Newf("LOG_FORMAT inválido: %q (use text ou json)", cfg.LogFormat))
	}
	if err := cfg.LogLevel.UnmarshalText([]byte(padrao(getenv("LOG_LEVEL"), "info"))); err != nil {
		problemas = append(problemas, erros.Wrap(err, "LOG_LEVEL inválido (use debug, info, warn ou error)"))
	}

	return cfg, erros.Join(problemas...)
}

func padrao(valor, alternativa string) string {
	if v := strings.TrimSpace(valor); v != "" {
		return v
	}
	return alternativa
}

func lista(valor string) []string {
	var itens []string
	for _, v := range strings.Split(valor, ",") {
		if v = strings.TrimSpace(v); v != "" {
			itens = append(itens, v)
		}
	}
	return itens
}
