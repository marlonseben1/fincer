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
	conn.QueryRow(`SELECT count(*) FROM contas WHERE (nome, tipo) IN (VALUES ('Nubank', 'corrente'), ('Investimentos', 'investimento'))`).Scan(&contas)
	if categorias != 12 || contas != 2 {
		t.Fatalf("sementes: %d categorias, %d contas", categorias, contas)
	}

	const agora = "2026-12-31T00:00:00.000000000Z"
	inserir := func(tipo any, status string, confirmado any, data string) error {
		_, err := conn.Exec(`INSERT INTO lancamentos (tipo, status, valor, data, meio, conta_id, origem,
			criado_em, atualizado_em, confirmado_em) VALUES (?, ?, 100, ?, 'pix', 1, 'comprovante', ?, ?, ?)`,
			tipo, status, data, agora, agora, confirmado)
		return err
	}
	transferir := func(destino, categoria any) error {
		_, err := conn.Exec(`INSERT INTO lancamentos (tipo, status, valor, data, meio, conta_id, conta_destino_id,
			categoria_id, origem, criado_em, atualizado_em) VALUES ('transferencia', 'pendente', 100, '2026-12-30', 'pix', 1, ?, ?,
			'comprovante', ?, ?)`, destino, categoria, agora, agora)
		return err
	}
	casos := []struct {
		nome string
		err  error
		ok   bool
	}{
		{"direção desconhecida pendente", inserir(nil, "pendente", nil, "2026-12-30"), true},
		{"direção desconhecida confirmada", inserir(nil, "confirmado", "2026-12-31T00:00:00.000000000Z", "2026-12-30"), false},
		{"direção desconhecida ignorada", inserir(nil, "ignorado", nil, "2026-12-30"), true},
		{"transferência para Investimentos", transferir(2, nil), true},
		{"transferência sem conta destino", transferir(nil, nil), false},
		{"transferência com categoria", transferir(2, 1), false},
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

// A 00003 desce mesmo com o que só ela permite (transferência com Investimentos, direção desconhecida ignorada).
func TestMigration3DesceComDados(t *testing.T) {
	ctx := context.Background()
	conn, err := Abrir(ctx, filepath.Join(t.TempDir(), "teste.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	const agora = "2026-12-31T00:00:00.000000000Z"
	for _, q := range []string{
		`INSERT INTO lancamentos (tipo, status, valor, data, meio, conta_id, origem, criado_em, atualizado_em)
		 VALUES (NULL, 'ignorado', 100, '2026-12-30', 'pix', 1, 'manual', '` + agora + `', '` + agora + `')`,
		`INSERT INTO lancamentos (tipo, status, valor, data, meio, conta_id, conta_destino_id, origem, criado_em, atualizado_em, confirmado_em)
		 VALUES ('transferencia', 'confirmado', 100, '2026-12-30', 'pix', 2, 1, 'manual', '` + agora + `', '` + agora + `', '` + agora + `')`,
	} {
		if _, err := conn.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	dir, _ := fs.Sub(migrations, "migrations")
	p, err := goose.NewProvider(goose.DialectSQLite3, conn, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(ctx, 2); err != nil {
		t.Fatal("down:", err)
	}
	var ignorados, transferencias, contas int
	conn.QueryRow(`SELECT count(*) FROM lancamentos WHERE status = 'ignorado'`).Scan(&ignorados)
	conn.QueryRow(`SELECT count(*) FROM lancamentos WHERE tipo = 'transferencia' OR conta_id <> 1`).Scan(&transferencias)
	conn.QueryRow(`SELECT count(*) FROM contas`).Scan(&contas)
	if ignorados != 0 || transferencias != 0 || contas != 1 {
		t.Fatalf("depois do down: %d ignorados, %d transferências, %d contas", ignorados, transferencias, contas)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatal("up de novo:", err)
	}
}
