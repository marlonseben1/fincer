-- +goose Up
-- Ajuste de saldo (/fincer saldo <conta> <valor>): lançamento do tipo 'ajuste', já confirmado,
-- sem meio e sem categoria. É o único com valor negativo: o sinal diz se o saldo subiu ou desceu.
-- O SQLite não altera o CHECK de uma tabela: lancamentos é recriada, como na 00003.
CREATE TABLE lancamentos_nova (
    id               INTEGER PRIMARY KEY,
    tipo             TEXT CHECK (tipo IN ('receita', 'despesa', 'transferencia', 'ajuste')), -- NULL = direção desconhecida
    status           TEXT NOT NULL CHECK (status IN ('pendente', 'confirmado', 'ignorado')),
    valor            INTEGER NOT NULL CHECK (valor > 0 OR (tipo IS 'ajuste' AND valor <> 0)), -- centavos
    data             TEXT NOT NULL CHECK (data GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]'
                                          AND date(data) IS data),             -- AAAA-MM-DD, America/Sao_Paulo
    descricao        TEXT NOT NULL DEFAULT '',
    meio             TEXT NOT NULL CHECK (meio IN ('', 'pix', 'debito', 'credito', 'boleto', 'ted', 'dinheiro')), -- '' só no ajuste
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
    CHECK (tipo IS NULL OR tipo NOT IN ('transferencia', 'ajuste') OR categoria_id IS NULL), -- sem categoria
    CHECK ((meio = '') = (tipo IS 'ajuste')),
    CHECK (tipo IS NOT 'ajuste' OR (status = 'confirmado' AND origem = 'manual')),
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
-- Os ajustes não cabem nas regras da 00003: são apagados antes de voltar a elas.
DELETE FROM lancamentos WHERE tipo = 'ajuste';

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
    CHECK (tipo IS NOT NULL OR status <> 'confirmado'),
    CHECK ((tipo IS 'transferencia') = (conta_destino_id IS NOT NULL)),
    CHECK (tipo IS NOT 'transferencia' OR categoria_id IS NULL),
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
