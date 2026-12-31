# syntax=docker/dockerfile:1

# ---------- estágio 1: compilar ----------
FROM golang:1.27-alpine AS build
WORKDIR /src

# Dependências primeiro: camada em cache enquanto go.mod/go.sum não mudarem.
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download

COPY . .
# CGO_ENABLED=0 funciona porque o driver SQLite (modernc.org/sqlite) é Go puro.
# O cache de build evita recompilar o SQLite a cada mudança de código (lento no NAS).
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/fincer ./cmd/fincer

# ---------- estágio 2: só o que roda ----------
FROM alpine:3.24

# tesseract + dados em português: OCR dos comprovantes
RUN apk add --no-cache tesseract-ocr tesseract-ocr-data-por ca-certificates tzdata \
 && adduser -D -H -u 10001 fincer \
 && mkdir -p /data && chown fincer:fincer /data

COPY --from=build /out/fincer /usr/local/bin/fincer

ENV FINCER_DATA_DIR=/data \
    LOG_FORMAT=json \
    TZ=America/Sao_Paulo \
    OMP_THREAD_LIMIT=1

USER fincer
VOLUME /data
ENTRYPOINT ["fincer"]
