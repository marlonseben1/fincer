-- +goose Up
CREATE TABLE contas (
    id            INTEGER PRIMARY KEY,
    nome          TEXT NOT NULL UNIQUE,
    tipo          TEXT NOT NULL CHECK (tipo IN ('corrente', 'cartao_credito', 'dinheiro', 'investimento')),
    saldo_inicial INTEGER NOT NULL DEFAULT 0,      -- centavos; o saldo atual é sempre calculado
    arquivada_em  TEXT,                            -- NULL = ativa
    criado_em     TEXT NOT NULL,
    atualizado_em TEXT NOT NULL
) STRICT;

CREATE TABLE categorias (
    id            INTEGER PRIMARY KEY,
    nome          TEXT NOT NULL,
    tipo          TEXT NOT NULL CHECK (tipo IN ('receita', 'despesa')),
    emoji         TEXT NOT NULL UNIQUE             -- shortname do Slack sem os dois-pontos (ex.: hamburger)
                  CHECK (emoji <> '' AND emoji NOT GLOB '*[^a-z0-9_+-]*'),
    arquivada_em  TEXT,
    criado_em     TEXT NOT NULL,
    atualizado_em TEXT NOT NULL,
    UNIQUE (tipo, nome)
) STRICT;

CREATE TABLE favorecidos (
    id                  INTEGER PRIMARY KEY,
    nome                TEXT NOT NULL,                     -- como apareceu no primeiro comprovante
    nome_normalizado    TEXT NOT NULL UNIQUE,              -- minúsculas, sem acentos, espaços colapsados
    documento           TEXT NOT NULL DEFAULT '',          -- CPF/CNPJ só com dígitos; '' = desconhecido
    categoria_padrao_id INTEGER REFERENCES categorias (id) ON DELETE SET NULL,
    criado_em           TEXT NOT NULL,
    atualizado_em       TEXT NOT NULL
) STRICT;

CREATE TABLE lancamentos (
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
    -- Direção desconhecida só enquanto pendente: confirmar exige dizer se é receita ou despesa.
    CHECK (tipo IS NOT NULL OR status = 'pendente'),
    CHECK ((tipo IS 'transferencia') = (conta_destino_id IS NOT NULL)),
    CHECK (conta_destino_id IS NOT conta_id),
    CHECK ((status = 'confirmado') = (confirmado_em IS NOT NULL))
) STRICT;

-- O ID do banco nunca é chave primária, mas a mesma transação não entra duas vezes pela mesma origem.
CREATE UNIQUE INDEX lancamentos_id_externo ON lancamentos (origem, id_externo) WHERE id_externo <> '';
CREATE INDEX lancamentos_data ON lancamentos (data);
CREATE INDEX lancamentos_slack_msg ON lancamentos (slack_canal, slack_ts) WHERE slack_ts <> '';

ALTER TABLE comprovantes ADD COLUMN tipo_detectado TEXT NOT NULL DEFAULT ''
    CHECK (tipo_detectado IN ('', 'pix_transferencia', 'pix_pagamento', 'debito', 'desconhecido'));
ALTER TABLE comprovantes ADD COLUMN dados TEXT NOT NULL DEFAULT ''                 -- JSON rótulo → valor; '' = não interpretado
    CHECK (dados = '' OR json_valid(dados));
ALTER TABLE comprovantes ADD COLUMN id_transacao TEXT NOT NULL DEFAULT '';

INSERT INTO contas (nome, tipo, criado_em, atualizado_em)
SELECT 'Nubank', 'corrente', agora, agora
FROM (SELECT strftime('%Y-%m-%dT%H:%M:%S', 'now') || '.000000000Z' AS agora);

INSERT INTO categorias (nome, tipo, emoji, criado_em, atualizado_em)
SELECT v.column1, v.column2, v.column3, a.agora, a.agora
FROM (VALUES
    ('Alimentação',    'despesa', 'hamburger'),
    ('Mercado',        'despesa', 'shopping_trolley'),
    ('Transporte',     'despesa', 'car'),
    ('Casa',           'despesa', 'house'),
    ('Saúde',          'despesa', 'pill'),
    ('Lazer',          'despesa', 'tada'),
    ('Educação',       'despesa', 'books'),
    ('Impostos',       'despesa', 'receipt'),
    ('Compras',        'despesa', 'shirt'),
    ('Assinaturas',    'despesa', 'iphone'),
    ('Salário',        'receita', 'moneybag'),
    ('Outras receitas','receita', 'dollar')
) AS v, (SELECT strftime('%Y-%m-%dT%H:%M:%S', 'now') || '.000000000Z' AS agora) AS a;

-- +goose Down
ALTER TABLE comprovantes DROP COLUMN id_transacao;
ALTER TABLE comprovantes DROP COLUMN dados;
ALTER TABLE comprovantes DROP COLUMN tipo_detectado;
DROP TABLE lancamentos;
DROP TABLE favorecidos;
DROP TABLE categorias;
DROP TABLE contas;
