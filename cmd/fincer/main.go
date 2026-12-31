// Comando fincer: bot do Slack + worker da fila de comprovantes, num único processo.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/marlonseben1/fincer/internal/comprovantes"
	"github.com/marlonseben1/fincer/internal/config"
	"github.com/marlonseben1/fincer/internal/db"
	"github.com/marlonseben1/fincer/internal/erros"
	"github.com/marlonseben1/fincer/internal/extracao"
	"github.com/marlonseben1/fincer/internal/fila"
	"github.com/marlonseben1/fincer/internal/lancamentos"
	"github.com/marlonseben1/fincer/internal/slackbot"
)

func main() {
	// fincer extrair <arquivo>...  → mostra o texto lido (útil para testar OCR no NAS, sem Slack)
	if len(os.Args) > 2 && os.Args[1] == "extrair" {
		os.Exit(extrair(os.Args[2:]))
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "fincer:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Carregar()
	if err != nil {
		return erros.Newf("configuração inválida:\n%w", err)
	}
	log := novoLogger(cfg)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		stop() // devolve o sinal ao padrão: um segundo Ctrl+C encerra na hora
	}()

	// data/fila   → pastas que podem ser compartilhadas via SMB
	// data/banco  → SQLite; NÃO compartilhe (WAL por rede corrompe o banco)
	pastas := fila.Pastas{Raiz: filepath.Join(cfg.DataDir, "fila")}
	if err := pastas.Criar(); err != nil {
		return err
	}
	if err := pastas.LimparTmp(); err != nil {
		return erros.Wrap(err, "limpar downloads interrompidos")
	}
	dirBanco := filepath.Join(cfg.DataDir, "banco")
	if err := os.MkdirAll(dirBanco, 0o700); err != nil {
		return erros.Wrap(err, "criar pasta do banco")
	}

	conn, err := db.Abrir(ctx, filepath.Join(dirBanco, "fincer.db"))
	if err != nil {
		return err
	}
	defer conn.Close()

	repo := comprovantes.NovoRepo(conn)
	lanc := lancamentos.NovoRepo(conn)
	worker := fila.NovoWorker(pastas, repo, lanc, extracao.Padrao{}, cfg.Titular, log.With("componente", "worker"))
	worker.Intervalo = cfg.Intervalo
	bot := slackbot.Novo(cfg.Slack, fila.Nova(pastas, repo, worker.Avisar), lanc, log)
	worker.Notificador = bot

	log.Info("fincer iniciado", "data_dir", cfg.DataDir, "intervalo", cfg.Intervalo)

	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error { return bot.Rodar(ctx) })
	g.Go(func() error { return worker.Rodar(ctx) })
	err = g.Wait()

	log.Info("fincer encerrado")
	return err
}

func extrair(caminhos []string) int {
	status := 0
	for _, c := range caminhos {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		inicio := time.Now()
		texto, err := extracao.Padrao{}.Extrair(ctx, c)
		cancel()
		fmt.Printf("===== %s (%s)\n", c, time.Since(inicio).Round(time.Millisecond))
		if err != nil {
			fmt.Println("ERRO:", err)
			status = 1
			continue
		}
		fmt.Println(texto)
	}
	return status
}

func novoLogger(cfg config.Config) *slog.Logger {
	opts := &slog.HandlerOptions{Level: cfg.LogLevel}
	if cfg.LogFormat == "json" {
		return slog.New(slog.NewJSONHandler(os.Stdout, opts))
	}
	return slog.New(slog.NewTextHandler(os.Stdout, opts))
}
