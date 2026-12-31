package lancamentos

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"time"

	"github.com/marlonseben1/fincer/internal/erros"
)

// Regras das contas, usadas pelo /fincer:
//   - ignorado nunca conta;
//   - o resumo do mês soma só os confirmados; os pendentes do mês aparecem à parte, pela contagem;
//   - o saldo das contas soma confirmados e pendentes com direção: o comprovante já prova que o
//     dinheiro se moveu, falta só classificar. Assim confirmar um pendente não muda o saldo e um
//     ajuste feito antes da confirmação continua certo depois dela;
//   - transferência e ajuste não são receita nem despesa: ficam fora das entradas, das saídas e das
//     categorias, mas mexem no saldo das contas.

// LimitePendentes é o máximo de lançamentos que Pendentes devolve: mantém a resposta do Slack
// bem abaixo dos 20 KB que o Socket Mode aceita no ack.
const LimitePendentes = 20

// TotalCategoria é a soma dos confirmados de uma categoria no mês.
type TotalCategoria struct {
	Tipo      Tipo      // Receita ou Despesa
	Categoria Categoria // ID 0 = sem categoria
	Total     int64     // centavos
}

// TotalTransferencia é a soma das transferências confirmadas de uma conta para outra no mês.
type TotalTransferencia struct {
	De, Para string // nomes das contas
	Total    int64  // centavos
}

// ResumoMes reúne os totais de um mês, calculados a partir dos lançamentos.
type ResumoMes struct {
	Ano            int
	Mes            time.Month
	Entradas       int64                // receitas confirmadas
	Saidas         int64                // despesas confirmadas
	Categorias     []TotalCategoria     // receitas primeiro; em cada tipo, do maior total para o menor
	Transferencias []TotalTransferencia // fora das entradas e saídas
	Pendentes      int                  // pendentes com data no mês, fora dos totais
}

// ResumoDoMes soma os lançamentos com data no mês (AAAA-MM-DD em America/Sao_Paulo).
func (r *Repo) ResumoDoMes(ctx context.Context, ano int, mes time.Month) (ResumoMes, error) {
	res := ResumoMes{Ano: ano, Mes: mes}
	de := time.Date(ano, mes, 1, 0, 0, 0, 0, time.UTC)
	inicio, fim := de.Format(time.DateOnly), de.AddDate(0, 1, 0).Format(time.DateOnly)

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return res, erros.Wrap(err, "iniciar transação")
	}
	defer tx.Rollback() // só leitura: as três consultas veem o mesmo estado

	rows, err := tx.QueryContext(ctx, `
		SELECT l.tipo, coalesce(c.id, 0), coalesce(c.nome, ''), coalesce(c.emoji, ''), sum(l.valor) AS total
		FROM lancamentos l LEFT JOIN categorias c ON c.id = l.categoria_id
		WHERE l.status = 'confirmado' AND l.tipo IN ('receita', 'despesa') AND l.data >= ? AND l.data < ?
		GROUP BY l.tipo, l.categoria_id
		ORDER BY l.tipo = 'despesa', total DESC, c.nome`, inicio, fim)
	if err != nil {
		return res, erros.Wrap(err, "somar categorias de %04d-%02d", ano, mes)
	}
	defer rows.Close()
	for rows.Next() {
		var t TotalCategoria
		if err := rows.Scan(&t.Tipo, &t.Categoria.ID, &t.Categoria.Nome, &t.Categoria.Emoji, &t.Total); err != nil {
			return res, erros.Wrap(err, "ler total da categoria")
		}
		if t.Tipo == Receita {
			res.Entradas += t.Total
		} else {
			res.Saidas += t.Total
		}
		res.Categorias = append(res.Categorias, t)
	}
	if err := rows.Err(); err != nil {
		return res, erros.Wrap(err, "somar categorias de %04d-%02d", ano, mes)
	}

	rows, err = tx.QueryContext(ctx, `
		SELECT co.nome, cd.nome, sum(l.valor)
		FROM lancamentos l
		JOIN contas co ON co.id = l.conta_id
		JOIN contas cd ON cd.id = l.conta_destino_id
		WHERE l.status = 'confirmado' AND l.tipo = 'transferencia' AND l.data >= ? AND l.data < ?
		GROUP BY l.conta_id, l.conta_destino_id
		ORDER BY co.nome, cd.nome`, inicio, fim)
	if err != nil {
		return res, erros.Wrap(err, "somar transferências de %04d-%02d", ano, mes)
	}
	defer rows.Close()
	for rows.Next() {
		var t TotalTransferencia
		if err := rows.Scan(&t.De, &t.Para, &t.Total); err != nil {
			return res, erros.Wrap(err, "ler total das transferências")
		}
		res.Transferencias = append(res.Transferencias, t)
	}
	if err := rows.Err(); err != nil {
		return res, erros.Wrap(err, "somar transferências de %04d-%02d", ano, mes)
	}

	err = tx.QueryRowContext(ctx, `
		SELECT count(*) FROM lancamentos WHERE status = 'pendente' AND data >= ? AND data < ?`,
		inicio, fim).Scan(&res.Pendentes)
	if err != nil {
		return res, erros.Wrap(err, "contar pendentes de %04d-%02d", ano, mes)
	}
	return res, nil
}

// ItemPendente é um lançamento à espera de reação, com o que o Slack precisa para mostrá-lo.
type ItemPendente struct {
	Lancamento
	ThreadTS string // thread do comprovante, onde está o resumo; "" sem mensagem no Slack
	Dados    string // comprovantes.dados, para o resumo de quem não tem favorecido
}

// Pendentes devolve os LimitePendentes pendentes mais antigos e quantos há ao todo.
func (r *Repo) Pendentes(ctx context.Context) (lista []ItemPendente, total int, err error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT `+colunasLancamento+`,
		       coalesce(nullif(cp.slack_thread_ts, ''), cp.slack_ts, ''), coalesce(cp.dados, ''),
		       count(*) OVER ()
		`+deLancamento+`
		LEFT JOIN comprovantes cp ON cp.id = l.comprovante_id
		WHERE l.status = 'pendente'
		ORDER BY l.data, l.id
		LIMIT ?`, LimitePendentes)
	if err != nil {
		return nil, 0, erros.Wrap(err, "listar pendentes")
	}
	defer rows.Close()
	for rows.Next() {
		var p ItemPendente
		if err := rows.Scan(append(camposLancamento(&p.Lancamento), &p.ThreadTS, &p.Dados, &total)...); err != nil {
			return nil, 0, erros.Wrap(err, "ler pendente")
		}
		lista = append(lista, p)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, erros.Wrap(err, "listar pendentes")
	}
	return lista, total, nil
}

// Saldo de uma conta ativa, sempre calculado a partir dos lançamentos.
type Saldo struct {
	ContaID    int64
	Conta      string
	Valor      int64 // centavos: saldo inicial + confirmados + pendentes com direção
	Pendentes  int   // pendentes com direção incluídos em Valor
	SemDirecao int   // pendentes sem direção, fora de Valor
}

// Saldos devolve o saldo de cada conta ativa, na ordem em que as contas foram criadas.
func (r *Repo) Saldos(ctx context.Context) ([]Saldo, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, erros.Wrap(err, "iniciar transação")
	}
	defer tx.Rollback()
	return saldos(ctx, tx)
}

func saldos(ctx context.Context, tx *sql.Tx) ([]Saldo, error) {
	// Cada lançamento vira um movimento por conta: a origem perde (despesa, transferência), o
	// destino da transferência ganha; receita ganha e o ajuste já traz o sinal.
	rows, err := tx.QueryContext(ctx, `
		SELECT c.id, c.nome, c.saldo_inicial + coalesce(sum(m.valor), 0),
		       coalesce(sum(m.pendente), 0), coalesce(sum(m.sem_direcao), 0)
		FROM contas c
		LEFT JOIN (
		    SELECT conta_id AS conta,
		           CASE WHEN tipo IN ('receita', 'ajuste') THEN valor ELSE -valor END AS valor,
		           status = 'pendente' AS pendente, 0 AS sem_direcao
		    FROM lancamentos WHERE status <> 'ignorado' AND tipo IS NOT NULL
		    UNION ALL
		    SELECT conta_destino_id, valor, status = 'pendente', 0
		    FROM lancamentos WHERE status <> 'ignorado' AND tipo = 'transferencia'
		    UNION ALL
		    SELECT conta_id, 0, 0, 1
		    FROM lancamentos WHERE status = 'pendente' AND tipo IS NULL
		) m ON m.conta = c.id
		WHERE c.arquivada_em IS NULL
		GROUP BY c.id
		ORDER BY c.id`)
	if err != nil {
		return nil, erros.Wrap(err, "calcular saldos")
	}
	defer rows.Close()
	var lista []Saldo
	for rows.Next() {
		var s Saldo
		if err := rows.Scan(&s.ContaID, &s.Conta, &s.Valor, &s.Pendentes, &s.SemDirecao); err != nil {
			return nil, erros.Wrap(err, "ler saldo")
		}
		lista = append(lista, s)
	}
	if err := rows.Err(); err != nil {
		return nil, erros.Wrap(err, "calcular saldos")
	}
	return lista, nil
}

// AjusteSaldo é o resultado de AjustarSaldo.
type AjusteSaldo struct {
	Conta     string // nome como está no banco
	Anterior  int64  // saldo calculado antes do ajuste
	Diferenca int64  // valor do lançamento de ajuste; 0 = o saldo já era esse e nada foi gravado
}

// AjustarSaldo faz o saldo calculado da conta (nome sem diferenciar maiúsculas) passar a ser
// saldo, com um lançamento do tipo ajuste datado de hoje pela diferença. Repetir o mesmo valor
// não grava nada.
//
// Erros: erros.ErrContaDesconhecida quando não há conta ativa com esse nome.
func (r *Repo) AjustarSaldo(ctx context.Context, conta string, saldo int64) (AjusteSaldo, error) {
	var a AjusteSaldo
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return a, erros.Wrap(err, "iniciar transação")
	}
	defer tx.Rollback()

	// Com uma conexão só (db.Abrir), tudo aqui dentro precisa usar tx, nunca r.db.
	lista, err := saldos(ctx, tx)
	if err != nil {
		return a, err
	}
	i := slices.IndexFunc(lista, func(s Saldo) bool { return strings.EqualFold(s.Conta, strings.TrimSpace(conta)) })
	if i < 0 {
		return a, erros.Wrap(erros.ErrContaDesconhecida, "ajustar %q", conta)
	}
	atual := lista[i]
	a = AjusteSaldo{Conta: atual.Conta, Anterior: atual.Valor, Diferenca: saldo - atual.Valor}
	if a.Diferenca == 0 {
		return a, nil
	}

	agora := r.agora()
	quando := agora.UTC().Format(layoutData)
	_, err = tx.ExecContext(ctx, `
		INSERT INTO lancamentos (tipo, status, valor, data, meio, conta_id, origem,
			criado_em, atualizado_em, confirmado_em)
		VALUES ('ajuste', 'confirmado', ?, ?, '', ?, 'manual', ?, ?, ?)`,
		a.Diferenca, agora.In(Fuso).Format(time.DateOnly), atual.ContaID, quando, quando, quando)
	if err != nil {
		return a, erros.Wrap(err, "gravar ajuste de saldo de %s", atual.Conta)
	}
	if err := tx.Commit(); err != nil {
		return a, erros.Wrap(err, "gravar ajuste de saldo de %s", atual.Conta)
	}
	return a, nil
}

// Categorias devolve as categorias ativas de cada tipo, na ordem em que foram criadas.
func (r *Repo) Categorias(ctx context.Context) (despesas, receitas []Categoria, err error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, nome, emoji, tipo FROM categorias WHERE arquivada_em IS NULL ORDER BY id`)
	if err != nil {
		return nil, nil, erros.Wrap(err, "listar categorias")
	}
	defer rows.Close()
	for rows.Next() {
		var c Categoria
		var tipo Tipo
		if err := rows.Scan(&c.ID, &c.Nome, &c.Emoji, &tipo); err != nil {
			return nil, nil, erros.Wrap(err, "ler categoria")
		}
		if tipo == Receita {
			receitas = append(receitas, c)
		} else {
			despesas = append(despesas, c)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, erros.Wrap(err, "listar categorias")
	}
	return despesas, receitas, nil
}
