-- +goose Up
-- Conta do outro lado das transferências marcadas com reação (aplicação e resgate).
INSERT INTO contas (nome, tipo, criado_em, atualizado_em)
SELECT 'Investimentos', 'investimento', agora, agora
FROM (SELECT strftime('%Y-%m-%dT%H:%M:%S', 'now') || '.000000000Z' AS agora);

-- O SQLite não altera o CHECK de uma tabela: lancamentos é recriada com as regras novas.
-- Nenhuma outra tabela referencia lancamentos, então DROP + RENAME basta.
CREATE TABLE lancamentos_nova (
    id               INTEGER PRIMARY KEY,
    tipo             TEXT CHECK (tipo IN ('receita', 'despesa', 'transferencia')), -- NULL = direção desconhecida
    status           TEXT NOT NULL CHECK (status IN ('pendente', 'confirmado', 'ignorado')),
    valor            INTEGER NOT NULL CHECK (valor > 0),                          -- centavos
    data             TEXT NOT NULL CHECK (data GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]'
                                          AND date(data) IS data),             -- AAAA-MM-DD, America/Sao_Paulo
    descricao        TEXT NOT NULL DEFAULT '',
    meio             TEXT NOT NULL CHECK (meio IN ('pix', 'debito', 'credito', 'boleto', 'ted', 'dinheiro')),
    conta_id         INTEGER NOT NULL REFERENCES contas (id),
    conta_destino_id INTEGER REFERENCES contas (id),                              -- só em transferência
    categoria_id     INTEGER REFERENCES categorias (id),
    favorecido_id    INTEGER REFERENCES favorecidos (id),
    origem           TEXT NOT NULL CHECK (origem IN ('comprovante', 'manual', 'extrato')),
    id_externo       TEXT NOT NULL DEFAULT '',                                    -- ID da transação no banco; '' = sem ID
    comprovante_id   INTEGER UNIQUE REFERENCES comprovantes (id),
    slack_canal      TEXT NOT NULL DEFAULT '',
    slack_ts         TEXT NOT NULL DEFAULT '',                                    -- mensagem do bot com o resumo
    criado_em        TEXT NOT NULL,
    atualizado_em    TEXT NOT NULL,
    confirmado_em    TEXT,
    -- Direção desconhecida pode ser ignorada, mas confirmar exige saber a direção.
    CHECK (tipo IS NOT NULL OR status <> 'confirmado'),
    CHECK ((tipo IS 'transferencia') = (conta_destino_id IS NOT NULL)),
    CHECK (tipo IS NOT 'transferencia' OR categoria_id IS NULL),                 -- transferência não tem categoria
    CHECK (conta_destino_id IS NOT conta_id),
    CHECK ((status = 'confirmado') = (confirmado_em IS NOT NULL))
) STRICT;

INSERT INTO lancamentos_nova (id, tipo, status, valor, data, descricao, meio, conta_id, conta_destino_id,
    categoria_id, favorecido_id, origem, id_externo, comprovante_id, slack_canal, slack_ts,
    criado_em, atualizado_em, confirmado_em)
SELECT id, tipo, status, valor, data, descricao, meio, conta_id, conta_destino_id,
    categoria_id, favorecido_id, origem, id_externo, comprovante_id, slack_canal, slack_ts,
    criado_em, atualizado_em, confirmado_em
FROM lancamentos;

DROP TABLE lancamentos;
ALTER TABLE lancamentos_nova RENAME TO lancamentos;

CREATE UNIQUE INDEX lancamentos_id_externo ON lancamentos (origem, id_externo) WHERE id_externo <> '';
CREATE INDEX lancamentos_data ON lancamentos (data);
CREATE INDEX lancamentos_slack_msg ON lancamentos (slack_canal, slack_ts) WHERE slack_ts <> '';

-- +goose Down
-- Desfaz o que só esta migration permite, antes de voltar às regras da 00002.
UPDATE lancamentos SET status = 'pendente' WHERE tipo IS NULL AND status = 'ignorado';
UPDATE lancamentos
SET tipo             = CASE WHEN conta_id = inv.id THEN 'receita' ELSE 'despesa' END,
    conta_id         = CASE WHEN conta_id = inv.id THEN conta_destino_id ELSE conta_id END,
    conta_destino_id = NULL
FROM (SELECT id FROM contas WHERE nome = 'Investimentos') AS inv
WHERE lancamentos.tipo = 'transferencia'
  AND inv.id IN (lancamentos.conta_id, lancamentos.conta_destino_id);

CREATE TABLE lancamentos_antiga (
    id               INTEGER PRIMARY KEY,
    tipo             TEXT CHECK (tipo IN ('receita', 'despesa', 'transferencia')),
    status           TEXT NOT NULL CHECK (status IN ('pendente', 'confirmado', 'ignorado')),
    valor            INTEGER NOT NULL CHECK (valor > 0),
    data             TEXT NOT NULL CHECK (data GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]'
                                          AND date(data) IS data),
    descricao        TEXT NOT NULL DEFAULT '',
    meio             TEXT NOT NULL CHECK (meio IN ('pix', 'debito', 'credito', 'boleto', 'ted', 'dinheiro')),
    conta_id         INTEGER NOT NULL REFERENCES contas (id),
    conta_destino_id INTEGER REFERENCES contas (id),
    categoria_id     INTEGER REFERENCES categorias (id),
    favorecido_id    INTEGER REFERENCES favorecidos (id),
    origem           TEXT NOT NULL CHECK (origem IN ('comprovante', 'manual', 'extrato')),
    id_externo       TEXT NOT NULL DEFAULT '',
    comprovante_id   INTEGER UNIQUE REFERENCES comprovantes (id),
    slack_canal      TEXT NOT NULL DEFAULT '',
    slack_ts         TEXT NOT NULL DEFAULT '',
    criado_em        TEXT NOT NULL,
    atualizado_em    TEXT NOT NULL,
    confirmado_em    TEXT,
    CHECK (tipo IS NOT NULL OR status = 'pendente'),
    CHECK ((tipo IS 'transferencia') = (conta_destino_id IS NOT NULL)),
    CHECK (conta_destino_id IS NOT conta_id),
    CHECK ((status = 'confirmado') = (confirmado_em IS NOT NULL))
) STRICT;

INSERT INTO lancamentos_antiga (id, tipo, status, valor, data, descricao, meio, conta_id, conta_destino_id,
    categoria_id, favorecido_id, origem, id_externo, comprovante_id, slack_canal, slack_ts,
    criado_em, atualizado_em, confirmado_em)
SELECT id, tipo, status, valor, data, descricao, meio, conta_id, conta_destino_id,
    categoria_id, favorecido_id, origem, id_externo, comprovante_id, slack_canal, slack_ts,
    criado_em, atualizado_em, confirmado_em
FROM lancamentos;

DROP TABLE lancamentos;
ALTER TABLE lancamentos_antiga RENAME TO lancamentos;

CREATE UNIQUE INDEX lancamentos_id_externo ON lancamentos (origem, id_externo) WHERE id_externo <> '';
CREATE INDEX lancamentos_data ON lancamentos (data);
CREATE INDEX lancamentos_slack_msg ON lancamentos (slack_canal, slack_ts) WHERE slack_ts <> '';

DELETE FROM contas WHERE nome = 'Investimentos';
