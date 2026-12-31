package nubank

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/marlonseben1/fincer/internal/erros"
)

const titular = "Fulano de Tal Silva"

func fixture(t *testing.T, nome string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + nome)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func quando(t *testing.T, s string) time.Time {
	t.Helper()
	loc, _ := time.LoadLocation("America/Sao_Paulo")
	q, err := time.ParseInLocation("2006-01-02 15:04:05", s, loc)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func TestPixTransferenciaRecebida(t *testing.T) {
	l, err := Interpretar(fixture(t, "pix_transferencia.txt"), titular)
	if err != nil {
		t.Fatal(err)
	}
	if l.Tipo != TipoPixTransferencia || l.Meio != "pix" || l.Valor != 1600 {
		t.Fatalf("tipo/meio/valor: %+v", l)
	}
	if !l.Quando.Equal(quando(t, "2026-12-30 14:44:05")) || l.Quando.Location().String() != "America/Sao_Paulo" {
		t.Fatalf("quando = %v", l.Quando)
	}
	if l.Direcao != Entrada || l.Contraparte != (Parte{Nome: "Beltrana Souza Lima"}) {
		t.Fatalf("direção/contraparte: %v %+v", l.Direcao, l.Contraparte)
	}
	if l.IDTransacao != "E00000000202612301743s000aa000001" {
		t.Fatalf("id = %q", l.IDTransacao)
	}
	if _, ok := l.Campos["Origem/CNPJ"]; ok {
		t.Fatal("o CNPJ do rodapé do Nubank não pode entrar na Origem")
	}
	if l.Campos["Destino/Nome"] != "Fulano" || l.Campos["Tipo de transferência"] != "Pix" {
		t.Fatalf("campos: %v", l.Campos)
	}
}

func TestPixPagamentoEnviado(t *testing.T) {
	l, err := Interpretar(fixture(t, "pix_pagamento.txt"), titular)
	if err != nil {
		t.Fatal(err)
	}
	if l.Tipo != TipoPixPagamento || l.Meio != "pix" || l.Valor != 94478 {
		t.Fatalf("tipo/meio/valor (R$ sem espaço): %+v", l)
	}
	if !l.Quando.Equal(quando(t, "2026-12-30 10:08:52")) {
		t.Fatalf("quando = %v", l.Quando)
	}
	if l.Direcao != Saida || l.Contraparte != (Parte{Nome: "SEFAZ", Documento: "00000000000100"}) {
		t.Fatalf("direção/contraparte: %v %+v", l.Direcao, l.Contraparte)
	}
	if l.Origem.Documento != "" {
		t.Fatalf("CPF mascarado não é documento: %q", l.Origem.Documento)
	}
	if l.Descricao != "IPVA" || l.IDTransacao != "E00000000202612301308s000bb000002" {
		t.Fatalf("descrição/id: %q %q", l.Descricao, l.IDTransacao)
	}
	for chave, esperado := range map[string]string{
		"Valor":                 "R$944,78",
		"Destino/Tipo de conta": "Conta corrente",
		"Origem/Instituição":    "NU PAGAMENTOS - IP",
		"Informações adicionais/Valor original":   "R$ 944,78",
		"Informações adicionais/Nome do devedor":  "FULANO DE TAL SILVA",
		"Informações adicionais/codigo_de_barras": "858000000094478000000000000000000000000000000000",
		"Informações adicionais/placa":            "ABC1D23",
		"Informações adicionais/CEP do recebedor": "00000000",
	} {
		if l.Campos[chave] != esperado {
			t.Errorf("Campos[%q] = %q, esperava %q", chave, l.Campos[chave], esperado)
		}
	}
	if _, ok := l.Campos["Informações adicionais/CNPJ"]; ok {
		t.Error("o CNPJ do rodapé do Nubank não pode entrar nas informações adicionais")
	}
}

func TestDebito(t *testing.T) {
	l, err := Interpretar(fixture(t, "debito.txt"), titular)
	if err != nil {
		t.Fatal(err)
	}
	if l.Tipo != TipoDebito || l.Meio != "debito" || l.Valor != 1400 || l.Direcao != Saida {
		t.Fatalf("leitura: %+v", l)
	}
	if !l.Quando.Equal(quando(t, "2026-12-29 14:24:00")) {
		t.Fatalf("data sem segundos: %v", l.Quando)
	}
	if l.Contraparte != (Parte{Nome: "MP *LOJAEXEMPLO"}) {
		t.Fatalf("contraparte: %+v", l.Contraparte)
	}
	if l.IDTransacao != "0a0a0aaa-0000-4a00-aaaa-a00a00aaaaa0" {
		t.Fatalf("ID quebrado em duas linhas: %q", l.IDTransacao)
	}
	if l.Campos["Dados do titular do cartão/Número do cartão"] != "0000--.....0000" {
		t.Fatalf("campos: %v", l.Campos)
	}
}

func TestDirecaoDoPix(t *testing.T) {
	transf := fixture(t, "pix_transferencia.txt")
	casos := []struct {
		nome, texto, titular string
		direcao              Direcao
		contraparte          string
	}{
		{"titular no destino só com o primeiro nome", transf, titular, Entrada, "Beltrana Souza Lima"},
		{"titular na origem", transf, "Beltrana Souza Lima", Saida, "Fulano"},
		{"titular em nenhum lado", transf, "Ciclano Pereira", Desconhecida, ""},
		{"titular nos dois lados", strings.Replace(transf, "Nome Beltrana Souza Lima", "Nome FULANO DE TAL", 1), titular, Desconhecida, ""},
	}
	for _, c := range casos {
		l, err := Interpretar(c.texto, c.titular)
		if err != nil {
			t.Fatalf("%s: %v", c.nome, err)
		}
		if l.Direcao != c.direcao || l.Contraparte.Nome != c.contraparte {
			t.Errorf("%s: direção %v contraparte %q", c.nome, l.Direcao, l.Contraparte.Nome)
		}
	}
}

func TestTipoDesconhecido(t *testing.T) {
	casos := map[string]string{
		"texto qualquer":    "Nota fiscal\nTotal R$ 10,00\n30 DEZ 2026 10:00",
		"transferência TED": strings.Replace(fixture(t, "pix_transferencia.txt"), "transferência Pix", "transferência TED", 1),
		"vazio":             "",
	}
	for nome, texto := range casos {
		l, err := Interpretar(texto, titular)
		if !erros.Is(err, erros.ErrComprovanteDesconhecido) || l.Tipo != TipoDesconhecido || l.Campos == nil {
			t.Errorf("%s: tipo %q err %v campos %v", nome, l.Tipo, err, l.Campos)
		}
	}
}

func TestIncompleto(t *testing.T) {
	semValor := strings.Replace(fixture(t, "debito.txt"), "Valor R$ 14,00", "Valor R$ ??", 1)
	if l, err := Interpretar(semValor, titular); !erros.Is(err, erros.ErrComprovanteIncompleto) || l.Tipo != TipoDebito {
		t.Errorf("sem valor: tipo %q err %v", l.Tipo, err)
	}
	semData := strings.NewReplacer("29 DEZ 2026 14:24", "").Replace(fixture(t, "debito.txt"))
	if _, err := Interpretar(semData, titular); !erros.Is(err, erros.ErrComprovanteIncompleto) {
		t.Errorf("sem data: %v", err)
	}
}

func TestRotuloQuebradoEmDuasLinhas(t *testing.T) {
	texto := strings.NewReplacer(
		"Tipo de transferência Pix", "Tipo de\ntransferência Pix",
		"Valor R$ 16,00", "Valor\nR$ 16,00",
	).Replace(fixture(t, "pix_transferencia.txt"))
	l, err := Interpretar(texto, titular)
	if err != nil || l.Tipo != TipoPixTransferencia || l.Valor != 1600 {
		t.Fatalf("tipo %q valor %d err %v", l.Tipo, l.Valor, err)
	}
}

func TestDataComTodosOsMeses(t *testing.T) {
	meses := []string{"JAN", "FEV", "MAR", "ABR", "MAI", "JUN", "JUL", "AGO", "SET", "OUT", "NOV", "DEZ"}
	for i, m := range meses {
		q, ok := data("Comprovante\n05 " + m + " 2026 - 08:09:10\n")
		if !ok || q.Month() != time.Month(i+1) || q.Day() != 5 || q.Hour() != 8 || q.Second() != 10 {
			t.Errorf("%s: %v %v", m, q, ok)
		}
	}
	if _, ok := data("31 FEV 2026 10:00"); ok {
		t.Error("31 FEV não existe")
	}
	if _, ok := data("Vencimento 30/12/2026"); ok {
		t.Error("data numérica não é a data do comprovante")
	}
}

func TestValor(t *testing.T) {
	casos := map[string]int64{"R$ 16,00": 1600, "R$944,78": 94478, "R$ 1.234,56": 123456, "R$ 0,05": 5}
	for s, esperado := range casos {
		if v, ok := valor(s); !ok || v != esperado {
			t.Errorf("valor(%q) = %d %v", s, v, ok)
		}
	}
	for _, s := range []string{"", "R$ 0,00", "16,00", "R$ 16", "R$ 1.23,00"} {
		if v, ok := valor(s); ok {
			t.Errorf("valor(%q) deveria falhar, deu %d", s, v)
		}
	}
}

func TestNormalizarEBate(t *testing.T) {
	if got := Normalizar("  FULANO   de Tál\tSílva  Ação "); got != "fulano de tal silva acao" {
		t.Errorf("Normalizar = %q", got)
	}
	casos := map[string]bool{
		"Fulano":                   true,
		"FULANO DE TAL SILVA":      true,
		"Fulano de Tal":            true,
		"Fulâno":                   true,
		"Fulano Silva":             false,
		"Fulano de Tal Silva Neto": false,
		"Beltrana":                 false,
		"":                         false,
	}
	for nome, esperado := range casos {
		if got := bate(nome, titular); got != esperado {
			t.Errorf("bate(%q) = %v", nome, got)
		}
	}
}
