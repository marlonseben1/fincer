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
- Interpretação dos comprovantes do Nubank (Pix e débito) em lançamentos pendentes
- Categoria e decisão de cada lançamento por reação com emoji, com o resumo da thread sempre atualizado
- Detecção de duplicidade pelo hash do arquivo e pelo ID da transação
- Consulta pelo comando `/fincer`: resumo do mês, pendentes, saldo das contas e cola das reações

## Reações

Na resposta do bot ou na mensagem com a imagem (se ela tiver uma imagem só). A categoria define o
lançamento, confirma e passa a ser sugerida para o mesmo favorecido.

### Categorias

| Emoji | Código no Slack | Categoria | Tipo |
|---|---|---|---|
| 🏋️ | `:weight_lifter:` | Academia | despesa |
| 🍔 | `:hamburger:` | Alimentação | despesa |
| 📺 | `:tv:` | Assinaturas | despesa |
| 🏠 | `:house:` | Casa | despesa |
| 🛍️ | `:shopping_bags:` | Compras | despesa |
| ⚡ | `:zap:` | Contas da casa | despesa |
| 💈 | `:barber:` | Cuidados pessoais | despesa |
| 📚 | `:books:` | Educação | despesa |
| 🧾 | `:receipt:` | Impostos | despesa |
| 🎉 | `:tada:` | Lazer | despesa |
| 🔧 | `:wrench:` | Mecânico | despesa |
| 🛒 | `:shopping_trolley:` | Mercado | despesa |
| 🐾 | `:feet:` | Pets | despesa |
| 🎁 | `:gift:` | Presentes | despesa |
| 💊 | `:pill:` | Saúde | despesa |
| 🛡️ | `:shield:` | Seguros | despesa |
| 🚗 | `:car:` | Transporte | despesa |
| 👕 | `:shirt:` | Vestuário | despesa |
| ✈️ | `:airplane:` | Viagem | despesa |
| 💵 | `:dollar:` | Outras receitas | receita |
| 📈 | `:chart_with_upwards_trend:` | Rendimentos | receita |
| 💰 | `:moneybag:` | Salário | receita |
| 💼 | `:briefcase:` | Trabalho extra | receita |

### Ações

| Emoji | Código no Slack | Efeito |
|---|---|---|
| 🔁 | `:repeat:` | Inverte receita e despesa, ou o sentido da transferência |
| ↔️ | `:left_right_arrow:` | Transferência entre a conta e Investimentos; confirma |
| 🚫 | `:no_entry_sign:` | Ignora o lançamento |

A última reação vence. Tirar uma reação desfaz o efeito dela, se ele ainda valer.

## Comando /fincer

Só no canal do bot; a resposta aparece só para quem pediu.

| Comando | Resposta |
|---|---|
| `/fincer resumo [mês]` | Entradas, saídas e saldo do mês, por categoria, e quantos pendentes ficaram de fora. Mês: `12`, `dezembro`, `12/2026` ou `2026-12`; sem mês, o atual |
| `/fincer pendentes` | Os 20 pendentes mais antigos, com link para o resumo de cada um |
| `/fincer saldo` | Saldo calculado de cada conta |
| `/fincer saldo <conta> <valor>` | Corrige o saldo com um lançamento de ajuste, ex.: `/fincer saldo Nubank 1.234,56` |
| `/fincer categorias` | Emojis das categorias e das ações |
| `/fincer` ou `/fincer ajuda` | Lista os comandos |

O resumo do mês soma só o que foi confirmado. O saldo das contas soma também os pendentes que já
têm direção, porque o dinheiro já se moveu. Transferências e ajustes mexem no saldo, mas não são
receita nem despesa. Ignorados nunca contam.

## Arquitetura

```
Slack ──▶ slackbot ──▶ fila (entrada/) ──▶ worker ──▶ extracao (OCR) ──▶ nubank ──▶ lancamentos (pendente)
                                              └──▶ processados/ | erro/ ──▶ resumo na thread do Slack
Reação ──▶ slackbot ──▶ lancamentos (categoria, tipo, status) ──▶ resumo editado na thread
/fincer ──▶ slackbot ──▶ lancamentos (totais, pendentes, saldos, ajuste) ──▶ resposta só para quem pediu
```

```
cmd/fincer/            liga tudo: config → banco → fila → worker + bot
internal/slackbot/     porta de entrada: recebe arquivos, reações e o /fincer e responde
internal/fila/         pastas da fila e worker
internal/extracao/     imagem → texto (amplia a imagem e faz OCR)
internal/nubank/       texto → dados do comprovante (tipo, valor, data, direção, contraparte)
internal/lancamentos/  lançamentos, favorecidos, categorias, regras das reações, totais e saldos no SQLite
internal/comprovantes/ registro de cada comprovante no SQLite
internal/db/           SQLite e migrations
internal/config/       variáveis de ambiente
internal/erros/        erros conhecidos e a frase que o usuário vê para cada um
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
