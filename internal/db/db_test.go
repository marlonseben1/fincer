package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestMigrationsSobemEDescem(t *testing.T) {
	ctx := context.Background()
	conn, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "teste.db")+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	dir, _ := fs.Sub(migrations, "migrations")
	p, err := goose.NewProvider(goose.DialectSQLite3, conn, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatal("up:", err)
	}
	if _, err := p.DownTo(ctx, 0); err != nil {
		t.Fatal("down:", err)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatal("up de novo:", err)
	}
}

func TestSementesERegrasDosLancamentos(t *testing.T) {
	conn, err := Abrir(context.Background(), filepath.Join(t.TempDir(), "teste.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	var categorias, contas int
	conn.QueryRow(`SELECT count(*) FROM categorias`).Scan(&categorias)
	conn.QueryRow(`SELECT count(*) FROM contas WHERE nome = 'Nubank' AND tipo = 'corrente'`).Scan(&contas)
	if categorias != 12 || contas != 1 {
		t.Fatalf("sementes: %d categorias, %d contas Nubank", categorias, contas)
	}

	inserir := func(tipo any, status string, confirmado any, data string) error {
		const agora = "2026-12-31T00:00:00.000000000Z"
		_, err := conn.Exec(`INSERT INTO lancamentos (tipo, status, valor, data, meio, conta_id, origem,
			criado_em, atualizado_em, confirmado_em) VALUES (?, ?, 100, ?, 'pix', 1, 'comprovante', ?, ?, ?)`,
			tipo, status, data, agora, agora, confirmado)
		return err
	}
	casos := []struct {
		nome string
		err  error
		ok   bool
	}{
		{"direção desconhecida pendente", inserir(nil, "pendente", nil, "2026-12-30"), true},
		{"direção desconhecida confirmada", inserir(nil, "confirmado", "2026-12-31T00:00:00.000000000Z", "2026-12-30"), false},
		{"confirmado sem confirmado_em", inserir("despesa", "confirmado", nil, "2026-12-30"), false},
		{"data inexistente", inserir("despesa", "pendente", nil, "2026-02-30"), false},
		{"data fora do formato", inserir("despesa", "pendente", nil, "30/12/2026"), false},
	}
	for _, c := range casos {
		if (c.err == nil) != c.ok {
			t.Errorf("%s: err = %v", c.nome, c.err)
		}
	}
}
