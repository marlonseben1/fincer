-- +goose Up
CREATE TABLE comprovantes (
    id              INTEGER PRIMARY KEY,
    hash            TEXT NOT NULL UNIQUE,          -- sha256 do arquivo: evita duplicidade
    arquivo         TEXT NOT NULL UNIQUE,          -- nome do arquivo dentro das pastas da fila
    nome_original   TEXT NOT NULL,
    origem          TEXT NOT NULL CHECK (origem IN ('slack', 'pasta')),
    status          TEXT NOT NULL CHECK (status IN ('recebido', 'processando', 'processado', 'erro')),
    tentativas      INTEGER NOT NULL DEFAULT 0,    -- quantas vezes entrou em processando/ (protege contra arquivo que derruba o serviço)
    slack_canal     TEXT NOT NULL DEFAULT '',
    slack_ts        TEXT NOT NULL DEFAULT '',      -- mensagem com o arquivo (onde ficam as reações)
    slack_thread_ts TEXT NOT NULL DEFAULT '',      -- thread onde o bot responde
    texto           TEXT NOT NULL DEFAULT '',      -- texto extraído (PDF/OCR)
    erro            TEXT NOT NULL DEFAULT '',
    criado_em       TEXT NOT NULL,                 -- RFC 3339, UTC, largura fixa
    atualizado_em   TEXT NOT NULL
) STRICT;

CREATE INDEX comprovantes_slack_msg ON comprovantes (slack_canal, slack_ts);

-- +goose Down
DROP TABLE comprovantes;
