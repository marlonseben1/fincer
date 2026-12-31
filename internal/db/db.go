// Package db abre o SQLite do Fincer e aplica as migrations embutidas no binário.
package db

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite" // driver Go puro: permite build com CGO_ENABLED=0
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
		return nil, fmt.Errorf("abrir sqlite: %w", err)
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
		return fmt.Errorf("preparar migrations: %w", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("aplicar migrations: %w", err)
	}
	return nil
}
