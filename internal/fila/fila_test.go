package fila

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/marlonseben1/fincer/internal/comprovantes"
	"github.com/marlonseben1/fincer/internal/db"
	"github.com/marlonseben1/fincer/internal/erros"
	"github.com/marlonseben1/fincer/internal/lancamentos"
)

type extratorFalso struct {
	texto string
	err   error
}

func (e extratorFalso) Extrair(context.Context, string) (string, error) { return e.texto, e.err }

type notificadorFalso struct {
	processados, falhas []comprovantes.Comprovante
	resultados          []Resultado
	restantes           []int
}

// Processado devolve um ts diferente a cada resposta: "ts-1", "ts-2"…
func (n *notificadorFalso) Processado(_ context.Context, c comprovantes.Comprovante, res Resultado, r int) string {
	n.processados = append(n.processados, c)
	n.resultados = append(n.resultados, res)
	n.restantes = append(n.restantes, r)
	return fmt.Sprintf("ts-%d", len(n.processados))
}
func (n *notificadorFalso) Falhou(_ context.Context, c comprovantes.Comprovante, _ error, r int) {
	n.falhas = append(n.falhas, c)
	n.restantes = append(n.restantes, r)
}

type ambiente struct {
	pastas Pastas
	conn   *sql.DB
	repo   *comprovantes.Repo
	lanc   *lancamentos.Repo
	fila   *Fila
	notif  *notificadorFalso
	avisos []string
}

func novoAmbiente(t *testing.T) *ambiente {
	t.Helper()
	raiz := t.TempDir()
	p := Pastas{Raiz: filepath.Join(raiz, "fila")}
	if err := p.Criar(); err != nil {
		t.Fatal(err)
	}
	conn, err := db.Abrir(context.Background(), filepath.Join(raiz, "teste.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	a := &ambiente{pastas: p, conn: conn, repo: comprovantes.NovoRepo(conn), lanc: lancamentos.NovoRepo(conn),
		notif: &notificadorFalso{}}
	a.fila = Nova(p, a.repo, func(arq string) { a.avisos = append(a.avisos, arq) })
	return a
}

// worker cria um worker que já confia nos arquivos avisados pela Fila.
func (a *ambiente) worker(ext Extrator) *Worker {
	w := NovoWorker(a.pastas, a.repo, a.lanc, ext, "Fulano de Tal Silva", slog.New(slog.NewTextHandler(io.Discard, nil)))
	w.Notificador = a.notif
	for _, arq := range a.avisos {
		w.Avisar(arq)
	}
	return w
}

func arquivos(t *testing.T, dir string) []string {
	t.Helper()
	itens, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var nomes []string
	for _, e := range itens {
		nomes = append(nomes, e.Name())
	}
	return nomes
}

func escrever(t *testing.T, caminho, conteudo string) {
	t.Helper()
	if err := os.WriteFile(caminho, []byte(conteudo), 0o644); err != nil {
		t.Fatal(err)
	}
}

func buscar(t *testing.T, a *ambiente, hash string) comprovantes.Comprovante {
	t.Helper()
	c, achou, err := a.repo.BuscarPorHash(context.Background(), hash)
	if err != nil || !achou {
		t.Fatalf("comprovante %s: achou=%v err=%v", hash[:8], achou, err)
	}
	return c
}

func slackEntrada() Entrada {
	return Entrada{NomeOriginal: "Comprovante.PNG", Origem: comprovantes.OrigemSlack,
		SlackCanal: "C1", SlackTS: "1.2", SlackThreadTS: "1.2"}
}

func receber(t *testing.T, a *ambiente, conteudo string) comprovantes.Comprovante {
	t.Helper()
	c, dup, err := a.fila.Receber(context.Background(), strings.NewReader(conteudo), slackEntrada())
	if err != nil || dup {
		t.Fatalf("Receber: dup=%v err=%v", dup, err)
	}
	return c
}

// ---------- Recebimento ----------

func TestReceberColocaNaEntradaEDetectaDuplicado(t *testing.T) {
	a := novoAmbiente(t)
	c := receber(t, a, "img-1")

	if !strings.HasSuffix(c.Arquivo, ".png") {
		t.Errorf("extensão deveria ser normalizada: %s", c.Arquivo)
	}
	if got := arquivos(t, a.pastas.Entrada()); len(got) != 1 || got[0] != c.Arquivo {
		t.Fatalf("entrada/ = %v", got)
	}
	if len(a.avisos) != 1 {
		t.Fatalf("o worker deveria ser avisado: %v", a.avisos)
	}
	info, _ := os.Stat(filepath.Join(a.pastas.Entrada(), c.Arquivo))
	if info.Mode().Perm() != permArquivo {
		t.Errorf("permissão %v, esperava %v (acesso pelo grupo via SMB)", info.Mode().Perm(), permArquivo)
	}

	c2, dup, err := a.fila.Receber(context.Background(), strings.NewReader("img-1"), slackEntrada())
	if err != nil || !dup || c2.ID != c.ID {
		t.Fatalf("duplicado não detectado: dup=%v id=%d err=%v", dup, c2.ID, err)
	}
	if got := arquivos(t, a.pastas.Entrada()); len(got) != 1 {
		t.Fatalf("duplicado não deveria criar arquivo: %v", got)
	}
	if got := arquivos(t, a.pastas.tmp()); len(got) != 0 {
		t.Fatalf(".tmp/ deveria estar vazia: %v", got)
	}
}

func TestReceberRecusaVazioEGrande(t *testing.T) {
	a := novoAmbiente(t)
	ctx := context.Background()
	if _, _, err := a.fila.Receber(ctx, strings.NewReader(""), slackEntrada()); !erros.Is(err, erros.ErrArquivoVazio) {
		t.Errorf("vazio: %v", err)
	}
	grande := io.LimitReader(zeros{}, TamanhoMaximo+10)
	if _, _, err := a.fila.Receber(ctx, grande, slackEntrada()); !erros.Is(err, erros.ErrArquivoGrande) {
		t.Errorf("grande: %v", err)
	}
	if got := arquivos(t, a.pastas.Entrada()); len(got) != 0 {
		t.Fatalf("nada deveria entrar na fila: %v", got)
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestReceberAproveitaRegistroOrfao(t *testing.T) {
	// Simula queda de energia entre o INSERT e o rename: registro "recebido" sem arquivo.
	a := novoAmbiente(t)
	c := receber(t, a, "conteudo")
	os.Remove(filepath.Join(a.pastas.Entrada(), c.Arquivo))

	e := slackEntrada()
	e.SlackTS = "9.9"
	c2, dup, err := a.fila.Receber(context.Background(), strings.NewReader("conteudo"), e)
	if err != nil || dup {
		t.Fatalf("reenvio de órfão deveria entrar na fila: dup=%v err=%v", dup, err)
	}
	if got := arquivos(t, a.pastas.Entrada()); len(got) != 1 || got[0] != c.Arquivo {
		t.Fatalf("entrada/ = %v", got)
	}
	if c2.SlackTS != "9.9" || buscar(t, a, c.Hash).SlackTS != "9.9" {
		t.Fatal("deveria responder na mensagem nova")
	}
}

func TestReceberDesfazRegistroSeRenameFalhar(t *testing.T) {
	a := novoAmbiente(t)
	os.RemoveAll(a.pastas.Entrada()) // rename vai falhar

	if _, _, err := a.fila.Receber(context.Background(), strings.NewReader("x"), slackEntrada()); err == nil {
		t.Fatal("esperava erro")
	}
	os.MkdirAll(a.pastas.Entrada(), 0o755)
	if _, dup, err := a.fila.Receber(context.Background(), strings.NewReader("x"), slackEntrada()); err != nil || dup {
		t.Fatalf("o registro deveria ter sido desfeito: dup=%v err=%v", dup, err)
	}
}

func TestExtensaoSanitizada(t *testing.T) {
	casos := map[string]string{
		"a.PNG":                         ".png",
		"x.PNG ":                        ".png",
		"..":                            "",
		"x.\\..\\y":                     "",
		"sem":                           "",
		"x." + strings.Repeat("a", 300): "",
		"../../etc/passwd":              "",
	}
	for nome, esperado := range casos {
		if got := extensao(nome); got != esperado {
			t.Errorf("extensao(%q) = %q, esperava %q", nome, got, esperado)
		}
	}
}

// ---------- Worker ----------

func TestWorkerProcessaComSucesso(t *testing.T) {
	a := novoAmbiente(t)
	c := receber(t, a, "img-ok")

	if err := a.worker(extratorFalso{texto: "Pix R$ 16,00"}).ProcessarPendentes(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := arquivos(t, a.pastas.Processados()); len(got) != 1 || got[0] != c.Arquivo {
		t.Fatalf("processados/ = %v", got)
	}
	salvo := buscar(t, a, c.Hash)
	if salvo.Status != comprovantes.StatusProcessado || salvo.Texto != "Pix R$ 16,00" || salvo.Tentativas != 1 {
		t.Fatalf("registro incorreto: %+v", salvo)
	}
	if len(a.notif.processados) != 1 || a.notif.restantes[0] != 0 {
		t.Fatalf("notificações: %+v", a.notif)
	}
}

func TestWorkerMoveParaErro(t *testing.T) {
	a := novoAmbiente(t)
	c := receber(t, a, "img")
	if err := a.worker(extratorFalso{err: erros.New("ilegível")}).ProcessarPendentes(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := arquivos(t, a.pastas.Erro()); len(got) != 1 {
		t.Fatalf("erro/ = %v", got)
	}
	if salvo := buscar(t, a, c.Hash); salvo.Status != comprovantes.StatusErro || salvo.Erro != "ilegível" {
		t.Fatalf("registro incorreto: %+v", salvo)
	}
	if len(a.notif.falhas) != 1 {
		t.Fatal("esperava 1 falha notificada")
	}
}

type extratorBloqueante struct{ iniciou chan struct{} }

func (e extratorBloqueante) Extrair(ctx context.Context, _ string) (string, error) {
	close(e.iniciou)
	<-ctx.Done()
	return "", erros.New("signal: killed")
}

func TestDesligarDuranteExtracaoMantemEmProcessando(t *testing.T) {
	a := novoAmbiente(t)
	c := receber(t, a, "img")
	ctx, cancel := context.WithCancel(context.Background())
	ext := extratorBloqueante{iniciou: make(chan struct{})}
	go func() { <-ext.iniciou; cancel() }()

	_ = a.worker(ext).ProcessarPendentes(ctx)

	if got := arquivos(t, a.pastas.Processando()); len(got) != 1 {
		t.Fatalf("deveria continuar em processando/: %v (erro/=%v)", got, arquivos(t, a.pastas.Erro()))
	}
	if salvo := buscar(t, a, c.Hash); salvo.Status != comprovantes.StatusProcessando {
		t.Fatalf("status = %s", salvo.Status)
	}
	if len(a.notif.falhas)+len(a.notif.processados) != 0 {
		t.Fatal("não deveria notificar")
	}

	// No próximo boot ele é retomado e lido normalmente.
	w := a.worker(extratorFalso{texto: "ok"})
	if err := w.recuperarInterrompidos(); err != nil {
		t.Fatal(err)
	}
	w.ProcessarPendentes(context.Background())
	if salvo := buscar(t, a, c.Hash); salvo.Status != comprovantes.StatusProcessado || salvo.Tentativas != 2 {
		t.Fatalf("depois de retomar: %+v", salvo)
	}
}

func TestTempoLimiteDaExtracao(t *testing.T) {
	a := novoAmbiente(t)
	receber(t, a, "img")
	w := a.worker(extratorBloqueante{iniciou: make(chan struct{})})
	w.TempoLimite = 50 * time.Millisecond

	w.ProcessarPendentes(context.Background())
	if len(a.notif.falhas) != 1 || !strings.Contains(a.notif.falhas[0].Erro, "limite") {
		t.Fatalf("esperava falha por tempo limite: %+v", a.notif.falhas)
	}
}

func TestDesisteDeArquivoQueDerrubaOServico(t *testing.T) {
	a := novoAmbiente(t)
	c := receber(t, a, "veneno")
	c = buscar(t, a, c.Hash)
	c.Status, c.Tentativas = comprovantes.StatusProcessando, 3 // já derrubou o serviço 3 vezes
	a.repo.Atualizar(context.Background(), &c)

	a.worker(extratorFalso{texto: "não deveria ler"}).ProcessarPendentes(context.Background())
	if len(a.notif.falhas) != 1 || !strings.Contains(a.notif.falhas[0].Erro, "desisti") {
		t.Fatalf("esperava desistência: %+v", a.notif)
	}
}

func TestCopiaDeJaProcessadoEDescartadaSemNotificar(t *testing.T) {
	a := novoAmbiente(t)
	receber(t, a, "mesmo")
	w := a.worker(extratorFalso{texto: "ok"})
	w.ProcessarPendentes(context.Background())

	escrever(t, filepath.Join(a.pastas.Entrada(), "copia.png"), "mesmo")
	w.Avisar("copia.png")
	w.ProcessarPendentes(context.Background())

	if len(a.notif.processados) != 1 {
		t.Fatalf("notificou %d vezes", len(a.notif.processados))
	}
	if got := arquivos(t, a.pastas.Entrada()); len(got) != 0 {
		t.Fatalf("a cópia deveria ter sido descartada: %v", got)
	}
}

func TestReprocessarMovendoDeErroParaEntrada(t *testing.T) {
	a := novoAmbiente(t)
	c := receber(t, a, "img")
	a.worker(extratorFalso{err: erros.New("falhou")}).ProcessarPendentes(context.Background())

	os.Rename(filepath.Join(a.pastas.Erro(), c.Arquivo), filepath.Join(a.pastas.Entrada(), c.Arquivo))
	w := a.worker(extratorFalso{texto: "agora foi"})
	w.Avisar(c.Arquivo)
	w.ProcessarPendentes(context.Background())

	if salvo := buscar(t, a, c.Hash); salvo.Status != comprovantes.StatusProcessado || salvo.Tentativas != 1 {
		t.Fatalf("reprocessamento: %+v", salvo)
	}
}

func TestArquivoColocadoAMaoEsperaFicarEstavel(t *testing.T) {
	a := novoAmbiente(t)
	w := a.worker(extratorFalso{texto: "ok"})
	escrever(t, filepath.Join(a.pastas.Entrada(), "pix-mercado.png"), "parcial")
	escrever(t, filepath.Join(a.pastas.Entrada(), "vazio.png"), "")
	escrever(t, filepath.Join(a.pastas.Entrada(), ".DS_Store"), "x")

	w.ProcessarPendentes(context.Background()) // 1ª varredura: só observa
	if len(a.notif.processados) != 0 {
		t.Fatal("não deveria processar na primeira varredura")
	}

	// A cópia continuou: tamanho mudou, então ainda não está pronto.
	escrever(t, filepath.Join(a.pastas.Entrada(), "pix-mercado.png"), "completo!")
	w.ProcessarPendentes(context.Background())
	if len(a.notif.processados) != 0 {
		t.Fatal("arquivo mudou entre varreduras; não deveria processar")
	}

	w.ProcessarPendentes(context.Background()) // estável: processa
	if len(a.notif.processados) != 1 || a.notif.processados[0].Origem != comprovantes.OrigemPasta {
		t.Fatalf("esperava 1 processado de origem pasta: %+v", a.notif.processados)
	}
	resto := arquivos(t, a.pastas.Entrada())
	if len(resto) != 2 { // .DS_Store e o vazio ficam
		t.Fatalf("entrada/ = %v", resto)
	}
}

func TestRestantesNaMesmaMensagem(t *testing.T) {
	a := novoAmbiente(t)
	receber(t, a, "arquivo-1")
	receber(t, a, "arquivo-2") // mesma mensagem (C1 / 1.2)
	a.worker(extratorFalso{texto: "ok"}).ProcessarPendentes(context.Background())

	if len(a.notif.restantes) != 2 || a.notif.restantes[0] != 1 || a.notif.restantes[1] != 0 {
		t.Fatalf("restantes = %v, esperava [1 0]", a.notif.restantes)
	}
}

func TestPastasComPermissaoDeGrupoELimpezaDoTmp(t *testing.T) {
	a := novoAmbiente(t)
	info, _ := os.Stat(a.pastas.Entrada())
	if info.Mode().Perm() != permPasta.Perm() || info.Mode()&os.ModeSetgid == 0 {
		t.Errorf("permissão da pasta: %v", info.Mode())
	}
	escrever(t, filepath.Join(a.pastas.tmp(), "recebendo-123"), "lixo")
	if err := a.pastas.LimparTmp(); err != nil {
		t.Fatal(err)
	}
	if got := arquivos(t, a.pastas.tmp()); len(got) != 0 {
		t.Fatalf(".tmp/ = %v", got)
	}
}

// ---------- Lançamentos ----------

// textoNubank lê um texto de OCR anonimizado das fixtures do parser.
func textoNubank(t *testing.T, nome string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "nubank", "testdata", nome))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

type lancamentoSalvo struct {
	id                                   int64
	tipo, status, data, canal, ts, idExt string
	valor                                int64
}

func lancamentosSalvos(t *testing.T, a *ambiente) []lancamentoSalvo {
	t.Helper()
	rows, err := a.conn.Query(`SELECT id, coalesce(tipo, ''), status, data, slack_canal, slack_ts, id_externo, valor
		FROM lancamentos ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var ls []lancamentoSalvo
	for rows.Next() {
		var l lancamentoSalvo
		if err := rows.Scan(&l.id, &l.tipo, &l.status, &l.data, &l.canal, &l.ts, &l.idExt, &l.valor); err != nil {
			t.Fatal(err)
		}
		ls = append(ls, l)
	}
	return ls
}

func TestWorkerCriaLancamentoPendente(t *testing.T) {
	a := novoAmbiente(t)
	c := receber(t, a, "img-debito")
	a.worker(extratorFalso{texto: textoNubank(t, "debito.txt")}).ProcessarPendentes(context.Background())

	salvo := buscar(t, a, c.Hash)
	if salvo.Status != comprovantes.StatusProcessado || salvo.TipoDetectado != "debito" ||
		salvo.IDTransacao != "0a0a0aaa-0000-4a00-aaaa-a00a00aaaaa0" ||
		!strings.Contains(salvo.Dados, `"Dados da transação/Estabelecimento":"MP *LOJAEXEMPLO"`) {
		t.Fatalf("comprovante: %+v", salvo)
	}
	ls := lancamentosSalvos(t, a)
	if len(ls) != 1 {
		t.Fatalf("lançamentos: %+v", ls)
	}
	l := ls[0]
	if l.tipo != "despesa" || l.status != "pendente" || l.valor != 1400 || l.data != "2026-12-29" ||
		l.idExt != salvo.IDTransacao || l.canal != "C1" || l.ts != "ts-1" {
		t.Fatalf("lançamento: %+v", l)
	}
	r := a.notif.resultados[0]
	if r.Situacao != Lancado || r.Lancamento.ID != l.id || r.Leitura.Contraparte.Nome != "MP *LOJAEXEMPLO" {
		t.Fatalf("resultado: %+v", r)
	}
}

func TestWorkerNaoDuplicaLancamentoDaMesmaTransacao(t *testing.T) {
	a := novoAmbiente(t)
	receber(t, a, "print-1")
	receber(t, a, "print-2") // outra imagem do mesmo comprovante
	a.worker(extratorFalso{texto: textoNubank(t, "pix_transferencia.txt")}).ProcessarPendentes(context.Background())

	ls := lancamentosSalvos(t, a)
	if len(ls) != 1 || ls[0].tipo != "receita" || ls[0].ts != "ts-1" {
		t.Fatalf("lançamentos: %+v", ls)
	}
	if len(a.notif.resultados) != 2 || a.notif.resultados[1].Situacao != JaLancado ||
		a.notif.resultados[1].Lancamento.ID != ls[0].id {
		t.Fatalf("resultados: %+v", a.notif.resultados)
	}
	if got := arquivos(t, a.pastas.Processados()); len(got) != 2 {
		t.Fatalf("os dois originais ficam em processados/: %v", got)
	}
}

func TestWorkerComprovanteNaoReconhecido(t *testing.T) {
	a := novoAmbiente(t)
	c := receber(t, a, "img")
	a.worker(extratorFalso{texto: "Nota fiscal\nTotal R$ 10,00"}).ProcessarPendentes(context.Background())

	salvo := buscar(t, a, c.Hash)
	if salvo.Status != comprovantes.StatusProcessado || salvo.TipoDetectado != "desconhecido" {
		t.Fatalf("comprovante: %+v", salvo)
	}
	if got := arquivos(t, a.pastas.Processados()); len(got) != 1 {
		t.Fatalf("processados/ = %v", got)
	}
	if ls := lancamentosSalvos(t, a); len(ls) != 0 {
		t.Fatalf("não deveria lançar: %+v", ls)
	}
	if a.notif.resultados[0].Situacao != NaoReconhecido {
		t.Fatalf("resultado: %+v", a.notif.resultados[0])
	}
}

func TestWorkerComprovanteIncompleto(t *testing.T) {
	a := novoAmbiente(t)
	c := receber(t, a, "img")
	texto := strings.Replace(textoNubank(t, "debito.txt"), "Valor R$ 14,00", "Valor R$ ??", 1)
	a.worker(extratorFalso{texto: texto}).ProcessarPendentes(context.Background())

	if salvo := buscar(t, a, c.Hash); salvo.Status != comprovantes.StatusProcessado || salvo.TipoDetectado != "debito" {
		t.Fatalf("comprovante: %+v", salvo)
	}
	if ls := lancamentosSalvos(t, a); len(ls) != 0 || a.notif.resultados[0].Situacao != Incompleto {
		t.Fatalf("lançamentos %+v resultado %+v", ls, a.notif.resultados[0])
	}
}

func TestWorkerRetomaLancamentoCriadoAntesDaQueda(t *testing.T) {
	// Simula queda depois de criar o lançamento e antes de mover o arquivo para processados/.
	a := novoAmbiente(t)
	c := receber(t, a, "img")
	antes, _, err := a.lanc.CriarPendente(context.Background(), lancamentos.Novo{Tipo: lancamentos.Despesa,
		Valor: 1400, Data: "2026-12-29", Meio: lancamentos.Debito, IDExterno: "0a0a0aaa-0000-4a00-aaaa-a00a00aaaaa0",
		ComprovanteID: c.ID})
	if err != nil {
		t.Fatal(err)
	}
	a.worker(extratorFalso{texto: textoNubank(t, "debito.txt")}).ProcessarPendentes(context.Background())

	ls := lancamentosSalvos(t, a)
	if len(ls) != 1 || ls[0].id != antes.ID || ls[0].ts != "ts-1" {
		t.Fatalf("lançamentos: %+v", ls)
	}
	if a.notif.resultados[0].Situacao != Lancado {
		t.Fatalf("retomada deveria avisar como lançamento normal: %+v", a.notif.resultados[0])
	}
}

func TestWorkerFalhaAoRegistrarLancamentoVaiParaErro(t *testing.T) {
	a := novoAmbiente(t)
	c := receber(t, a, "img")
	if _, err := a.conn.Exec(`DELETE FROM contas`); err != nil { // sem a conta Nubank o INSERT falha
		t.Fatal(err)
	}
	a.worker(extratorFalso{texto: textoNubank(t, "debito.txt")}).ProcessarPendentes(context.Background())

	salvo := buscar(t, a, c.Hash)
	if salvo.Status != comprovantes.StatusErro || salvo.TipoDetectado != "" || !strings.Contains(salvo.Erro, "lançamento") {
		t.Fatalf("comprovante: %+v", salvo)
	}
	if got := arquivos(t, a.pastas.Erro()); len(got) != 1 || len(a.notif.falhas) != 1 {
		t.Fatalf("erro/ = %v, falhas = %d", got, len(a.notif.falhas))
	}
}
