# Fincer

Bot que lê comprovantes bancários enviados a um canal do Slack e prepara lançamentos financeiros.

## O que é

Um bot em Go que recebe imagens de comprovantes por um canal do Slack, extrai o texto com OCR e
prepara os lançamentos. Roda como um único processo em Docker, com o bot e o worker juntos, e usa
SQLite como banco.

## Principais funcionalidades

- Recebimento de comprovantes pelo Slack (Socket Mode, sem porta aberta)
- Fila de processamento baseada em pastas, com retomada após desligamento
- OCR das imagens com `tesseract`
- Detecção de duplicidade pelo hash do arquivo

## Estado atual

- [x] Recebe a imagem do comprovante pelo Slack e coloca na fila
- [x] Lê a imagem com OCR (`tesseract`)
- [x] Responde na thread com o resultado
- [ ] Parsers dos comprovantes
- [ ] Lançamentos, categorias por emoji e resumo do mês

## Arquitetura

```
Slack ──▶ slackbot ──▶ fila (entrada/) ──▶ worker ──▶ extracao (OCR) ──▶ processados/ | erro/
                                              └──▶ responde na thread do Slack
```

```
cmd/fincer/            liga tudo: config → banco → fila → worker + bot
internal/slackbot/     porta de entrada: recebe arquivos e responde na thread
internal/fila/         pastas da fila e worker
internal/extracao/     imagem → texto (amplia a imagem e faz OCR)
internal/comprovantes/ registro de cada comprovante no SQLite
internal/db/           SQLite e migrations
internal/config/       variáveis de ambiente
```

A fila não conhece o Slack: outra porta de entrada só precisa colocar o arquivo na fila.

## Pastas de dados

| Pasta | Conteúdo |
|---|---|
| `data/fila/entrada/` | Aguardando processamento |
| `data/fila/processando/` | Sendo lido agora |
| `data/fila/processados/` | Lidos com sucesso |
| `data/fila/erro/` | Não foi possível ler (mova de volta para `entrada/` para reprocessar) |
| `data/banco/` | SQLite |
