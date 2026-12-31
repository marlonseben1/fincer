// Package db abre o SQLite do Fincer e aplica as migrations embutidas no binário.
package db

import (
	"context"
	"database/sql"
	"embed"
	"io/fs"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite" // driver Go puro: permite build com CGO_ENABLED=0

	"github.com/marlonseben1/fincer/internal/erros"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Abrir abre (ou cria) o banco em caminho e aplica as migrations pendentes.
func Abrir(ctx context.Context, caminho string) (*sql.DB, error) {
	dsn := "file:" + caminho +
		"?_pragma=journal_mode(WAL)" +
		"&_pragma=busy_timeout(5000)" +
		"&_pragma=foreign_keys(1)"

	conn, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, erros.Wrap(err, "abrir sqlite")
	}
	// Um único processo escreve; uma conexão evita "database is locked".
	conn.SetMaxOpenConns(1)

	if err := migrar(ctx, conn); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

func migrar(ctx context.Context, conn *sql.DB) error {
	dir, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return err
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, dir)
	if err != nil {
		return erros.Wrap(err, "preparar migrations")
	}
	if _, err := provider.Up(ctx); err != nil {
		return erros.Wrap(err, "aplicar migrations")
	}
	return nil
}
