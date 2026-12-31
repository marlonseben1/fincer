package config

import (
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestCarregarValido(t *testing.T) {
	cfg, err := carregar(env(map[string]string{
		"SLACK_BOT_TOKEN": "xoxb-123",
		"SLACK_APP_TOKEN": "xapp-456",
		"SLACK_CANAL_ID":  "C0123",
		"SLACK_USUARIOS":  " U1, ,U2 ",
		"FINCER_TITULAR":  "  Fulano   de Tal Silva ",
	}))
	if err != nil {
		t.Fatalf("erro inesperado: %v", err)
	}
	if cfg.DataDir != "./data" || cfg.Intervalo != 15*time.Second || cfg.LogFormat != "text" {
		t.Fatalf("padrões incorretos: %+v", cfg)
	}
	if len(cfg.Slack.Usuarios) != 2 || cfg.Slack.Usuarios[1] != "U2" {
		t.Fatalf("usuários: %v", cfg.Slack.Usuarios)
	}
	if cfg.Titular != "Fulano de Tal Silva" {
		t.Fatalf("titular: %q", cfg.Titular)
	}
}

func TestTitularPrecisaDoNomeCompleto(t *testing.T) {
	_, err := carregar(env(map[string]string{
		"SLACK_BOT_TOKEN": "xoxb-123",
		"SLACK_APP_TOKEN": "xapp-456",
		"SLACK_CANAL_ID":  "C0123",
		"FINCER_TITULAR":  "Fulano",
	}))
	if err == nil || !strings.Contains(err.Error(), "FINCER_TITULAR") {
		t.Fatalf("esperava erro de FINCER_TITULAR, veio %v", err)
	}
}

func TestCarregarJuntaTodosOsErros(t *testing.T) {
	_, err := carregar(env(map[string]string{
		"SLACK_BOT_TOKEN":  "abc",
		"SLACK_CANAL_ID":   "comprovantes",
		"FINCER_INTERVALO": "rápido",
		"LOG_FORMAT":       "xml",
	}))
	if err == nil {
		t.Fatal("esperava erro")
	}
	for _, trecho := range []string{"SLACK_BOT_TOKEN", "SLACK_APP_TOKEN", "SLACK_CANAL_ID", "FINCER_TITULAR", "FINCER_INTERVALO", "LOG_FORMAT"} {
		if !strings.Contains(err.Error(), trecho) {
			t.Errorf("mensagem não cita %s: %v", trecho, err)
		}
	}
}
