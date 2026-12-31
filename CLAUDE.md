# CLAUDE.md

Este arquivo fornece orientações ao Claude Code (claude.ai/code) ao trabalhar neste repositório.

## O que é este projeto

Bot em Go que recebe imagens de comprovantes bancários por um canal do Slack, extrai o texto com OCR
e prepara lançamentos financeiros. Roda como um único processo em Docker (bot e worker juntos), com
SQLite como banco. Testes com `go test`, em `_test.go` ao lado do arquivo testado.

## Principais funcionalidades

- Recebimento de comprovantes pelo Slack (Socket Mode)
- Fila de processamento baseada em pastas, com retomada após desligamento
- OCR das imagens com `tesseract`
- Interpretação dos comprovantes do Nubank e lançamento pendente com resumo na thread
- Detecção de duplicidade pelo hash do arquivo e pelo ID da transação
- Categoria, confirmação, inversão, transferência e descarte do lançamento por reação com emoji; o resumo na thread é editado para mostrar o estado atual

Planejado: resumo do mês por comando.

## Comandos essenciais

```bash
gofmt -l .                       # não deve listar nada
go vet ./...
go test -race -count=1 ./...
docker build -t fincer:dev .     # ao mexer em Dockerfile, dependências ou pacotes de sistema
docker run --rm -v "$PWD/amostras:/amostras:ro" fincer:dev extrair /amostras/x.png   # testa o OCR sem Slack
```

## Arquitetura

```
cmd/fincer/            liga tudo: config → banco → fila → worker + bot
internal/slackbot/     porta de entrada: recebe arquivos e reações e responde na thread
internal/fila/         grava em entrada/ e processa entrada/ → processando/ → processados/ | erro/
internal/extracao/     imagem → texto (amplia em Go, OCR com tesseract)
internal/nubank/       texto do OCR → tipo, valor, data, direção e contraparte (fixtures em testdata/)
internal/lancamentos/  lançamentos, favorecidos e categorias no SQLite; regras das reações
internal/comprovantes/ registro de cada comprovante no SQLite
internal/db/           abertura do SQLite e migrations goose embutidas
internal/config/       variáveis de ambiente
internal/erros/        erros conhecidos, Wrap e a frase de cada um para o usuário
```

- `fila` não conhece o Slack: fala com ele pelas interfaces `Extrator` e `Notificador`.
  Uma nova porta de entrada (outro app, outra pasta) só precisa chamar `Fila.Receber`.
- Dados ficam em `data/fila/` (pastas da fila) e `data/banco/` (SQLite).

## Padrões técnicos

### Dinheiro e datas

- Valores monetários em **centavos inteiros** (`int64`), nunca `float`. Saldos e totais são
  calculados a partir dos lançamentos, nunca gravados.
- Datas no banco em UTC com largura fixa (`layoutData` em `comprovantes`), para que ordenar o texto
  equivalha a ordenar no tempo. A data do lançamento é `AAAA-MM-DD` no fuso America/Sao_Paulo.
- O ID da transação do banco nunca é chave primária: fica em `lancamentos.id_externo`, único por origem.

### Arquivos da fila

- Nunca apagar o original de um comprovante: ele termina em `processados/` ou `erro/`.
- Arquivo novo é gravado em `.tmp/` e só então movido para `entrada/` com `os.Rename`, para nunca
  ser lido pela metade.
- Banco e pastas precisam continuar consistentes se o processo cair em qualquer ponto. Ao mudar a
  ordem de um rename e de uma escrita no banco, pense no que acontece se cair entre os dois.

### Contexto e desligamento

- O contexto é cancelado no SIGTERM. Trabalho que não pode ficar pela metade (mover o arquivo
  final, gravar o status, avisar o Slack) usa `context.WithoutCancel` com timeout próprio.
- Chamadas externas (processos, HTTP) sempre com tempo limite.

### Reações

- A regra fica em `lancamentos.AplicarReacao`, numa transação. O slackbot só filtra o evento
  (canal, usuário, próprio bot, reenvio) e mostra o resultado: aviso na thread e `chat.update` do resumo.
- A última reação vence; tirar uma reação só desfaz o efeito dela se ele ainda vale.
- 🔁 inverte ao pôr e ao tirar. É a única ação não idempotente: o slackbot descarta eventos
  reenviados pela chave com `event_ts`.
- Transferência é sempre entre a conta do comprovante e a conta `Investimentos`, e não tem categoria.
- O resumo da thread é montado do banco (`resumoLancamento`). Só o lançamento sem favorecido usa a leitura
  do OCR: os nomes de origem e destino gravados em `comprovantes.dados`.

### Erros

- Use `internal/erros` no lugar do `errors` da biblioteca padrão e do `fmt.Errorf`.
- Mensagens em português, com contexto: `erros.Wrap(err, "mover para %s", destino)`.
  `erros.Newf` só quando a causa não vai no fim.
- Erro que alguém precisa distinguir com `erros.Is` é um `Err...` em `internal/erros`, não no
  pacote que o devolve.
- O usuário vê `erros.Mensagem(err)`: frase completa, sem detalhe interno. Erro novo que chega ao
  Slack ganha a sua frase em `frases`; o detalhe fica no log e em `comprovantes.erro`.

### Banco

- Mudança de schema é sempre uma migration nova em `internal/db/migrations/`, nunca edição de uma
  que já foi aplicada.
- Tabelas `STRICT`.

### Testes

- Testes da fila usam SQLite real em `t.TempDir()` e fakes de `Extrator`/`Notificador`.
- Regras das reações testadas em `lancamentos` com SQLite real; o slackbot testa só a tradução
  do evento e o texto do resumo, sem rede.
- Comprovantes em testes são texto **anonimizado** (nomes, CPF, placa, cartão, IDs trocados).
  O repositório é público: comprovantes reais, `.env`, `data/` e `amostras/` nunca são versionados.

## Docker

- Dockerfile **multi-stage**: um estágio compila e o final leva só o binário e os pacotes de runtime.
- O container roda com sistema de arquivos só de leitura, sem capabilities e com limite de memória.
  Mudança que precise relaxar isso tem de ser justificada.

## Sem abstração especulativa

### 1. Função ou arquivo para um chamador só

Antes de criar função, tipo, arquivo ou pacote: **contar os call sites**. Um só → inline no chamador.

### 2. Interface sem segunda implementação

Interface só entra quando há mais de uma implementação real ou um fake usado em teste
(como `Extrator` e `Notificador`). Uma implementação só → use o tipo concreto.

### 3. Flexibilidade para um caso que não chegou

- **Parâmetro ou campo de configuração que ninguém usa com outro valor.** Fixe o valor.
- **Suporte a formato que não acontece.** Os comprovantes são sempre imagem; não reintroduzir leitura
  de PDF ou de outros formatos sem pedido.

## Git

Commit e push só quando o usuário pedir.

Formato da mensagem: `tipo(escopo-opcional): descrição em imperativo`

- Tipos: `feat`, `fix`, `refactor`, `chore`, `docs`
- Sem emoji (nem `:sparkles:`/`:bug:` etc.)
- Português, verbo no imperativo, primeira letra minúscula
- Prefira uma linha. Em commits maiores, lista com `-`, um item por linha, após uma linha em branco
- Cada `-` traz algo que o título não diz; não repita nem parafraseie o título
- Com issue no GitHub, termine o título com `(#número)`

```
feat(fila): lê comprovantes em imagem com OCR

- amplia imagens pequenas antes do tesseract para evitar erros de leitura
- limita cada leitura a 2 minutos e a saída a 2 MB
```

Commit e pull request **sem** `Co-Authored-By`, `Generated with Claude Code` ou qualquer assinatura
de IA, mesmo que a ferramenta peça.
