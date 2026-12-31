// Package nubank interpreta o texto (OCR) dos comprovantes do Nubank: Pix enviado ou recebido,
// pagamento via Pix e compra no débito.
//
// No texto do OCR, rótulo e valor ficam na mesma linha ("Valor R$ 16,00"); por isso o parser
// conhece os rótulos possíveis e separa pelo mais longo que casar com o início da linha.
package nubank

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // fuso embutido: não depende do tzdata do sistema
)

type Tipo string

const (
	TipoPixTransferencia Tipo = "pix_transferencia"
	TipoPixPagamento     Tipo = "pix_pagamento"
	TipoDebito           Tipo = "debito"
	TipoDesconhecido     Tipo = "desconhecido"
)

type Direcao string

const (
	Entrada      Direcao = "entrada" // dinheiro que chegou ao titular
	Saida        Direcao = "saida"   // dinheiro que saiu do titular
	Desconhecida Direcao = "desconhecida"
)

var (
	// ErrDesconhecido: o texto não é de um comprovante que o parser conhece.
	ErrDesconhecido = errors.New("comprovante de tipo desconhecido")
	// ErrIncompleto: o tipo foi reconhecido, mas faltou valor ou data.
	ErrIncompleto = errors.New("comprovante incompleto")
)

// Parte é um dos lados da transação.
type Parte struct {
	Nome      string
	Documento string // CPF (11) ou CNPJ (14) só com dígitos; "" se ausente ou mascarado
}

// Leitura é o que foi entendido de um comprovante.
type Leitura struct {
	Tipo        Tipo
	Valor       int64     // centavos
	Quando      time.Time // no fuso America/Sao_Paulo
	Meio        string    // "pix" ou "debito" (mesmos valores de lancamentos.Meio)
	Direcao     Direcao
	Contraparte Parte  // quem pagou (entrada) ou recebeu (saída); vazia se a direção é desconhecida
	Origem      Parte  // só Pix
	Destino     Parte  // só Pix
	Descricao   string // campo "descricao" das informações adicionais do Pix, quando existe
	IDTransacao string
	Campos      map[string]string // rótulo → valor, como lidos; nunca nil
}

const (
	secaoDestino    = "Destino"
	secaoOrigem     = "Origem"
	secaoAdicionais = "Informações adicionais"
	secaoTransacao  = "Dados da transação"
	secaoTitular    = "Dados do titular do cartão"

	cnpjNubank = "18236120000158" // aparece no rodapé; nunca é contraparte
)

var secoes = []string{secaoDestino, secaoOrigem, secaoAdicionais, secaoTransacao, secaoTitular}

// rotulos conhecidos; em "Informações adicionais" um rótulo desconhecido é a primeira palavra da linha.
var rotulos = []string{
	"Valor", "Tipo de transferência", "Tipo de transação", "Descrição",
	"Nome", "CPF", "CNPJ", "Instituição", "Agência", "Conta", "Tipo de conta", "Chave Pix",
	"Identificador", "Vencimento", "Expiração", "Valor original",
	"Nome do devedor", "CPF do devedor", "CNPJ do devedor",
	"Nome do recebedor", "CPF do recebedor", "CNPJ do recebedor",
	"Cidade do recebedor", "UF do recebedor", "CEP do recebedor",
	"Data e hora", "Estabelecimento", "NSU", "Número do cartão",
}

// rotulosNorm: rótulos normalizados, do mais longo para o mais curto (o mais longo vence).
var rotulosNorm = func() [][2]string {
	r := make([][2]string, len(rotulos))
	for i, rot := range rotulos {
		r[i] = [2]string{Normalizar(rot), rot}
	}
	sort.SliceStable(r, func(i, j int) bool { return len(r[i][0]) > len(r[j][0]) })
	return r
}()

var (
	fuso = func() *time.Location {
		loc, err := time.LoadLocation("America/Sao_Paulo")
		if err != nil {
			panic(err) // impossível com time/tzdata embutido
		}
		return loc
	}()

	// 30 DEZ 2026 - 14:44:05 | 29 DEZ 2026 14:24
	reData = regexp.MustCompile(`(?i)\b(\d{1,2})\s+(JAN|FEV|MAR|ABR|MAI|JUN|JUL|AGO|SET|OUT|NOV|DEZ)\s+(\d{4})\s*[-–—]?\s*(\d{1,2}):(\d{2})(?::(\d{2}))?\b`)
	// R$ 16,00 | R$944,78 | R$ 1.234,56
	reValor = regexp.MustCompile(`^R\$\s*(\d{1,3}(?:\.\d{3})+|\d{1,12}),(\d{2})\b`)
	reID    = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z-]{9,63}$`)
	// "ID da transação:" no começo da linha (o OCR às vezes erra o acento)
	reRotuloID = regexp.MustCompile(`(?i)^id\s+da\s+[^\s:]+\s*:?`)

	meses = map[string]time.Month{
		"JAN": time.January, "FEV": time.February, "MAR": time.March, "ABR": time.April,
		"MAI": time.May, "JUN": time.June, "JUL": time.July, "AGO": time.August,
		"SET": time.September, "OUT": time.October, "NOV": time.November, "DEZ": time.December,
	}

	semAcento = strings.NewReplacer(
		"á", "a", "à", "a", "â", "a", "ã", "a", "ä", "a",
		"é", "e", "è", "e", "ê", "e", "ë", "e",
		"í", "i", "ì", "i", "î", "i", "ï", "i",
		"ó", "o", "ò", "o", "ô", "o", "õ", "o", "ö", "o",
		"ú", "u", "ù", "u", "û", "u", "ü", "u",
		"ç", "c", "ñ", "n",
	)
)

// Normalizar deixa o texto comparável: minúsculas, sem acentos e com espaços colapsados.
// Também é a chave do favorecido no banco.
func Normalizar(s string) string {
	return strings.Join(strings.Fields(semAcento.Replace(strings.ToLower(s))), " ")
}

// bate diz se um nome do comprovante é o titular: igual a ele, ou só as primeiras palavras dele
// (o comprovante às vezes mostra só o primeiro nome).
func bate(nome, titular string) bool {
	n, t := strings.Fields(Normalizar(nome)), strings.Fields(Normalizar(titular))
	if len(n) == 0 || len(n) > len(t) {
		return false
	}
	for i := range n {
		if n[i] != t[i] {
			return false
		}
	}
	return true
}

// Interpretar lê o texto de um comprovante do Nubank. titular é o nome completo do dono da conta.
//
// Erros: ErrDesconhecido quando o tipo não é reconhecido; ErrIncompleto quando falta valor ou data.
// Nos dois casos a Leitura volta com Tipo e Campos preenchidos até onde foi possível.
func Interpretar(texto, titular string) (Leitura, error) {
	l := Leitura{Campos: campos(texto), Tipo: TipoDesconhecido, Direcao: Desconhecida}
	l.IDTransacao = l.Campos["ID da transação"]

	titulo := Normalizar(texto)
	pix := Normalizar(l.Campos["Tipo de transferência"]) == "pix"
	switch {
	case strings.Contains(titulo, "comprovante de compra no debito"):
		l.Tipo, l.Meio, l.Direcao = TipoDebito, "debito", Saida
		l.Contraparte = Parte{Nome: l.Campos[secaoTransacao+"/Estabelecimento"]}
	case pix && strings.Contains(titulo, "comprovante de transferencia"):
		l.Tipo = TipoPixTransferencia
	case pix && strings.Contains(titulo, "comprovante de pagamento"):
		l.Tipo = TipoPixPagamento
	default:
		return l, ErrDesconhecido
	}

	if l.Tipo != TipoDebito { // Pix: a direção depende de quem é o titular
		l.Meio = "pix"
		l.Origem, l.Destino = parte(l.Campos, secaoOrigem), parte(l.Campos, secaoDestino)
		l.Descricao = l.Campos[secaoAdicionais+"/Descrição"]
		origem, destino := bate(l.Origem.Nome, titular), bate(l.Destino.Nome, titular)
		switch {
		case destino && !origem:
			l.Direcao, l.Contraparte = Entrada, l.Origem
		case origem && !destino:
			l.Direcao, l.Contraparte = Saida, l.Destino
		}
	}

	var ok bool
	if l.Valor, ok = valor(l.Campos["Valor"]); !ok {
		return l, fmt.Errorf("%w: valor ilegível", ErrIncompleto)
	}
	if l.Quando, ok = data(texto); !ok {
		return l, fmt.Errorf("%w: data ilegível", ErrIncompleto)
	}
	return l, nil
}

// campos separa as linhas "rótulo valor". Campos de uma seção (Destino, Origem…) ganham o
// prefixo "Seção/". O rodapé do Nubank é ignorado, menos o ID da transação.
func campos(texto string) map[string]string {
	c := map[string]string{}
	linhas := strings.Split(texto, "\n")
	for i := range linhas {
		linhas[i] = strings.TrimSpace(linhas[i])
	}
	secao, rodape := "", false
	for i := 0; i < len(linhas); i++ {
		linha := linhas[i]
		norm := Normalizar(linha)
		switch {
		case norm == "":
			continue
		case strings.HasPrefix(norm, "id da transacao"):
			if id := idTransacao(linhas[i:]); id != "" {
				c["ID da transação"] = id
			}
			return c // o que vem depois do ID é só rodapé
		case rodape:
			continue
		case strings.HasPrefix(norm, "nu pagamentos"):
			rodape = true // "Nu Pagamentos S.A. - Instituição de Pagamento", CNPJ do Nubank…
			continue
		}
		if s := nomeSecao(norm); s != "" {
			secao = s
			continue
		}

		// Rótulo longo quebrado em duas linhas ("Tipo de" / "transferência Pix"),
		// ou rótulo sozinho com o valor na linha seguinte ("Valor" / "R$ 16,00").
		if j := proxima(linhas, i); j > 0 && inicioDeRotulo(norm) {
			seguinte := Normalizar(linhas[j])
			if rotuloNoInicio(seguinte) == "" && nomeSecao(seguinte) == "" &&
				!strings.HasPrefix(seguinte, "nu pagamentos") && !strings.HasPrefix(seguinte, "id da transacao") {
				linha, i = linha+" "+linhas[j], j
			}
		}

		palavras := strings.Fields(linha)
		rotulo := rotuloNoInicio(Normalizar(linha))
		n := len(strings.Fields(rotulo))
		if rotulo == "" {
			if secao != secaoAdicionais || len(palavras) < 2 {
				continue // título, data do cabeçalho ou ruído
			}
			rotulo, n = palavras[0], 1 // chaves livres do Pix: codigo_de_barras, placa…
		}
		valor := strings.Join(palavras[n:], " ")
		if valor == "" {
			continue
		}
		chave := rotulo
		if secao != "" {
			chave = secao + "/" + rotulo
		}
		if _, existe := c[chave]; !existe {
			c[chave] = valor
		}
	}
	return c
}

// rotuloNoInicio devolve o rótulo conhecido (forma canônica) com que a linha normalizada começa.
func rotuloNoInicio(norm string) string {
	for _, r := range rotulosNorm {
		if norm == r[0] || strings.HasPrefix(norm, r[0]+" ") {
			return r[1]
		}
	}
	return ""
}

// inicioDeRotulo diz se a linha inteira é um rótulo ou o começo de um ("Tipo de", "Nome do").
func inicioDeRotulo(norm string) bool {
	for _, r := range rotulosNorm {
		if r[0] == norm || strings.HasPrefix(r[0], norm+" ") {
			return true
		}
	}
	return false
}

func nomeSecao(norm string) string {
	for _, s := range secoes {
		if Normalizar(s) == norm {
			return s
		}
	}
	return ""
}

// proxima devolve o índice da próxima linha não vazia depois de i, ou 0 se não houver.
func proxima(linhas []string, i int) int {
	for j := i + 1; j < len(linhas); j++ {
		if linhas[j] != "" {
			return j
		}
	}
	return 0
}

// idTransacao junta o ID que vem depois de "ID da transação:", às vezes quebrado em linhas
// e com espaços em volta dos hífens ("0a0a0aaa - 0000-4a00 -" / "aaaa - a00a00aaaaa0").
func idTransacao(linhas []string) string {
	partes := []string{reRotuloID.ReplaceAllString(linhas[0], "")}
	for _, l := range linhas[1:min(len(linhas), 5)] {
		norm := Normalizar(l)
		if norm == "" {
			if strings.TrimSpace(strings.Join(partes, "")) != "" {
				break // linha em branco depois do ID: acabou
			}
			continue
		}
		if strings.HasPrefix(norm, "estamos aqui") || strings.HasPrefix(norm, "me ajuda") || strings.HasPrefix(norm, "ouvidoria") {
			break
		}
		partes = append(partes, l)
	}
	id := strings.NewReplacer("–", "-", "—", "-").Replace(strings.Join(strings.Fields(strings.Join(partes, " ")), ""))
	if !reID.MatchString(id) {
		return ""
	}
	return id
}

// parte monta Origem ou Destino a partir dos campos da seção.
func parte(c map[string]string, secao string) Parte {
	p := Parte{Nome: c[secao+"/Nome"]}
	for _, rot := range []string{"CNPJ", "CPF"} {
		if d := documento(c[secao+"/"+rot]); d != "" {
			p.Documento = d
			break
		}
	}
	return p
}

// documento devolve só os dígitos de um CPF (11) ou CNPJ (14) completo; mascarado ou do Nubank vira "".
func documento(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	d := b.String()
	if (len(d) != 11 && len(d) != 14) || d == cnpjNubank {
		return ""
	}
	return d
}

// valor converte "R$ 1.234,56" em centavos.
func valor(s string) (int64, bool) {
	m := reValor.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0, false
	}
	reais, err := strconv.ParseInt(strings.ReplaceAll(m[1], ".", ""), 10, 64)
	if err != nil {
		return 0, false
	}
	centavos, _ := strconv.ParseInt(m[2], 10, 64)
	v := reais*100 + centavos
	return v, v > 0
}

// data acha a primeira data no formato do Nubank ("30 DEZ 2026 - 14:44:05") e a devolve em São Paulo.
func data(texto string) (time.Time, bool) {
	m := reData.FindStringSubmatch(texto)
	if m == nil {
		return time.Time{}, false
	}
	dia, _ := strconv.Atoi(m[1])
	ano, _ := strconv.Atoi(m[3])
	hora, _ := strconv.Atoi(m[4])
	minuto, _ := strconv.Atoi(m[5])
	seg := 0
	if m[6] != "" {
		seg, _ = strconv.Atoi(m[6])
	}
	if hora > 23 || minuto > 59 || seg > 59 {
		return time.Time{}, false
	}
	mes := meses[strings.ToUpper(m[2])]
	t := time.Date(ano, mes, dia, hora, minuto, seg, 0, fuso)
	if t.Day() != dia || t.Month() != mes { // 31 FEV não existe
		return time.Time{}, false
	}
	return t, true
}
