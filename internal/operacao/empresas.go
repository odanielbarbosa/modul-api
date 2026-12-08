package operacao

import (
	"encoding/json"
	"math/big"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/catalogo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tarefas"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Empresas e uso, exclusões em andamento, gasto do assistente e tarefas (ListarUsoDasEmpresasUseCase,
// ListarExclusoesDeEmpresasUseCase, ConsultarGastoDoAssistenteUseCase, TarefaController do Java). Os dados vêm dos
// outros módulos pelas interfaces (Plataforma, Licencas, Assistente); nada de ler tabela alheia.

const (
	situacaoExcluindo = "EXCLUINDO"
	acessoDeAdmin     = "USUARIOS_EDITAR"
)

type respostaDeUsoDaEmpresa struct {
	ID                 string    `json:"id"`
	RazaoSocial        string    `json:"razaoSocial"`
	Situacao           string    `json:"situacao"`
	UsuariosAtivos     int64     `json:"usuariosAtivos"`
	Usuarios           int64     `json:"usuarios"`
	ModulosLicenciados []string  `json:"modulosLicenciados"`
	UltimoAcessoEm     *Instante `json:"ultimoAcessoEm"`
	SemAdministrador   bool      `json:"semAdministrador"`
}

func soDigitos(texto string) string {
	var b strings.Builder
	for _, c := range texto {
		if c >= '0' && c <= '9' {
			b.WriteRune(c)
		}
	}
	return b.String()
}

// casaComABusca: razão social, nome fantasia (sem diferenciar maiúsculas) ou os dígitos do CNPJ.
func casaComABusca(e Empresa, busca string) bool {
	termo := strings.ToLower(strings.TrimSpace(busca))
	if termo == "" {
		return true
	}
	if strings.Contains(strings.ToLower(e.RazaoSocial), termo) || strings.Contains(strings.ToLower(e.NomeFantasia), termo) {
		return true
	}
	digitos := soDigitos(termo)
	return digitos != "" && strings.Contains(soDigitos(e.Cnpj), digitos)
}

func (m *Modulo) listarEmpresas(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	q := r.URL.Query()
	situacao := strings.ToUpper(strings.TrimSpace(q.Get("situacao")))
	switch situacao {
	case "", "ATIVA", "INATIVA", "SUSPENSA", situacaoExcluindo:
	default:
		return erros.Novo(erros.RegraDeNegocio, "EMPRESA.DADOS_INVALIDOS",
			"Situação inválida. Use ATIVA, INATIVA, SUSPENSA ou EXCLUINDO.")
	}
	p, err := lerPaginacao(q, "razaoSocial,asc", "razaoSocial", "situacao", "criadaEm")
	if err != nil {
		return err
	}
	todas, err := m.plataforma.Empresas(ctx)
	if err != nil {
		return err
	}
	var lista []Empresa
	for _, e := range todas {
		if e.Situacao == situacaoExcluindo || (situacao != "" && e.Situacao != situacao) || !casaComABusca(e, q.Get("busca")) {
			continue
		}
		lista = append(lista, e)
	}
	pagina := paginar(lista, p, func(a, b Empresa, campo string) int {
		switch campo {
		case "situacao":
			return strings.Compare(a.Situacao, b.Situacao)
		case "criadaEm":
			return compararInt(ms(a.CriadaEm), ms(b.CriadaEm))
		}
		return strings.Compare(strings.ToLower(a.RazaoSocial), strings.ToLower(b.RazaoSocial))
	}, func(a, b Empresa) int { return strings.Compare(a.ID, b.ID) }, func(e Empresa) Empresa { return e })
	resposta := Pagina[respostaDeUsoDaEmpresa]{Itens: []respostaDeUsoDaEmpresa{}, Pagina: pagina.Pagina,
		Tamanho: pagina.Tamanho, TotalItens: pagina.TotalItens, TotalPaginas: pagina.TotalPaginas}
	for _, e := range pagina.Itens {
		id, err := uuid.Parse(e.ID)
		if err != nil {
			return err
		}
		empresa := tenant.ParaOperador(id)
		usuarios, err := m.plataforma.Usuarios(ctx, empresa)
		if err != nil {
			return err
		}
		uso := respostaDeUsoDaEmpresa{ID: e.ID, RazaoSocial: e.RazaoSocial, Situacao: e.Situacao,
			ModulosLicenciados: []string{}, SemAdministrador: true}
		var ultimo time.Time
		for _, u := range usuarios {
			uso.Usuarios++
			if u.UltimoAcessoEm.After(ultimo) {
				ultimo = u.UltimoAcessoEm
			}
			if !u.Ativo {
				continue
			}
			uso.UsuariosAtivos++
			for _, a := range u.Acessos {
				if a == acessoDeAdmin {
					uso.SemAdministrador = false
				}
			}
		}
		uso.UltimoAcessoEm = instanteNulo(ultimo)
		for _, modulo := range catalogo.Licenciaveis() {
			tem, err := m.licencas.EmpresaTemAcessoAoModulo(ctx, empresa, modulo)
			if err != nil {
				return err
			}
			if tem {
				uso.ModulosLicenciados = append(uso.ModulosLicenciados, modulo)
			}
		}
		resposta.Itens = append(resposta.Itens, uso)
	}
	return web.JSON(w, http.StatusOK, resposta)
}

// listarExclusoes: as empresas EXCLUINDO. A exclusão do Go não guarda etapa nem contagem de linhas: etapa nula e 0.
func (m *Modulo) listarExclusoes(w http.ResponseWriter, r *http.Request) error {
	todas, err := m.plataforma.Empresas(r.Context())
	if err != nil {
		return err
	}
	type exclusao struct {
		EmpresaID      string    `json:"empresaId"`
		RazaoSocial    string    `json:"razaoSocial"`
		SolicitadaEm   *Instante `json:"solicitadaEm"`
		Etapa          *string   `json:"etapa"`
		LinhasApagadas int64     `json:"linhasApagadas"`
	}
	var emExclusao []Empresa
	for _, e := range todas {
		if e.Situacao == situacaoExcluindo {
			emExclusao = append(emExclusao, e)
		}
	}
	sort.SliceStable(emExclusao, func(i, j int) bool { return emExclusao[i].ExclusaoPedidaEm.Before(emExclusao[j].ExclusaoPedidaEm) })
	lista := []exclusao{}
	for _, e := range emExclusao {
		lista = append(lista, exclusao{EmpresaID: e.ID, RazaoSocial: e.RazaoSocial,
			SolicitadaEm: instanteNulo(e.ExclusaoPedidaEm)})
	}
	return web.JSON(w, http.StatusOK, lista)
}

// ---------------------------------------------------------------------------------------------------------------
// GET /operacao/assistente?dias=7|30|90

// decimal é um número com escala fixa, escrito no JSON como o BigDecimal do Jackson (número, sem aspas).
type decimal string

func (d decimal) MarshalJSON() ([]byte, error) {
	if d == "" {
		return []byte("null"), nil
	}
	return []byte(d), nil
}

// lerDecimal lê o texto do preço (como o BigDecimal: o que não for número vale zero).
func lerDecimal(texto string) *big.Rat {
	r, ok := new(big.Rat).SetString(strings.TrimSpace(texto))
	if !ok {
		return new(big.Rat)
	}
	return r
}

// arredondar com HALF_UP em casas decimais (o setScale do BigDecimal).
func arredondar(r *big.Rat, casas int) decimal {
	escala := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(casas)), nil)
	v := new(big.Rat).Mul(r, new(big.Rat).SetInt(escala))
	negativo := v.Sign() < 0
	v.Abs(v)
	v.Add(v, big.NewRat(1, 2))
	inteiro := new(big.Int).Quo(v.Num(), v.Denom())
	texto := inteiro.String()
	for len(texto) <= casas {
		texto = "0" + texto
	}
	if casas > 0 {
		texto = texto[:len(texto)-casas] + "." + texto[len(texto)-casas:]
	}
	if negativo && inteiro.Sign() != 0 {
		texto = "-" + texto
	}
	return decimal(texto)
}

type consumo struct {
	Pedidos       int64   `json:"pedidos"`
	TokensEntrada int64   `json:"tokensEntrada"`
	TokensSaida   int64   `json:"tokensSaida"`
	CustoUsd      decimal `json:"custoUsd"`
	CustoBrl      decimal `json:"custoBrl"`
	usd           *big.Rat
}

func somarConsumo(linhas []UsoDoAssistente, precos PrecosDoAssistente) consumo {
	var c consumo
	for _, u := range linhas {
		c.Pedidos += u.Pedidos
		c.TokensEntrada += u.TokensEntrada
		c.TokensSaida += u.TokensSaida
	}
	usd := new(big.Rat).Mul(new(big.Rat).SetInt64(c.TokensEntrada), lerDecimal(precos.EntradaPorMilhaoUSD))
	usd.Add(usd, new(big.Rat).Mul(new(big.Rat).SetInt64(c.TokensSaida), lerDecimal(precos.SaidaPorMilhaoUSD)))
	usd.Quo(usd, big.NewRat(1_000_000, 1))
	c.CustoUsd = arredondar(usd, 4)
	usdArredondado := lerDecimal(string(c.CustoUsd))
	c.usd = usdArredondado
	c.CustoBrl = arredondar(new(big.Rat).Mul(usdArredondado, lerDecimal(precos.CotacaoDolar)), 2)
	return c
}

// textoDecimal devolve o preço como veio (o BigDecimal mantém a escala); inválido vira 0.
func textoDecimal(texto string) decimal {
	t := strings.TrimSpace(texto)
	if _, ok := new(big.Rat).SetString(t); !ok || t == "" {
		return "0"
	}
	n := json.Number(t)
	if _, err := n.Float64(); err != nil {
		return "0"
	}
	return decimal(t)
}

func (m *Modulo) consultarAssistente(w http.ResponseWriter, r *http.Request) error {
	dias := 30
	if v := r.URL.Query().Get("dias"); v != "" {
		d, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return requisicaoInvalida("Valor inválido para o parâmetro 'dias': " + v)
		}
		dias = d
	}
	if dias != 7 && dias != 30 && dias != 90 {
		return dadosInvalidos("dias inválido: use 7, 30 ou 90")
	}
	hoje := m.relogio.Agora().In(fuso)
	ate := time.Date(hoje.Year(), hoje.Month(), hoje.Day(), 0, 0, 0, 0, time.UTC)
	de := ate.AddDate(0, 0, -(dias - 1))
	uso, err := m.assistente.UsoEntre(r.Context(), de.Format(formatoDeDia), ate.Format(formatoDeDia))
	if err != nil {
		return err
	}
	precos := m.assistente.Precos()
	var ordem []string
	porEmpresa := map[string][]UsoDoAssistente{}
	porDia := map[string][]UsoDoAssistente{}
	for _, u := range uso {
		if _, ok := porEmpresa[u.EmpresaID]; !ok {
			ordem = append(ordem, u.EmpresaID)
		}
		porEmpresa[u.EmpresaID] = append(porEmpresa[u.EmpresaID], u)
		porDia[u.Dia] = append(porDia[u.Dia], u)
	}
	nomes := map[string]string{}
	if len(ordem) > 0 {
		empresas, err := m.plataforma.Empresas(r.Context())
		if err != nil {
			return err
		}
		for _, e := range empresas {
			nomes[e.ID] = e.RazaoSocial
		}
	}
	type daEmpresa struct {
		EmpresaID   string  `json:"empresaId"`
		RazaoSocial string  `json:"razaoSocial"`
		Consumo     consumo `json:"consumo"`
	}
	type doDia struct {
		Dia     string  `json:"dia"`
		Consumo consumo `json:"consumo"`
	}
	empresas := []daEmpresa{}
	for _, id := range ordem {
		nome, ok := nomes[id]
		if !ok {
			nome = "Empresa excluída"
		}
		empresas = append(empresas, daEmpresa{EmpresaID: id, RazaoSocial: nome,
			Consumo: somarConsumo(porEmpresa[id], precos)})
	}
	sort.SliceStable(empresas, func(i, j int) bool { return empresas[i].Consumo.usd.Cmp(empresas[j].Consumo.usd) > 0 })
	porDiaJSON := []doDia{}
	for dia := de; !dia.After(ate); dia = dia.AddDate(0, 0, 1) {
		chave := dia.Format(formatoDeDia)
		porDiaJSON = append(porDiaJSON, doDia{Dia: chave, Consumo: somarConsumo(porDia[chave], precos)})
	}
	return web.JSON(w, http.StatusOK, struct {
		De                  string      `json:"de"`
		Ate                 string      `json:"ate"`
		Modelo              string      `json:"modelo"`
		EntradaPorMilhaoUsd decimal     `json:"entradaPorMilhaoUsd"`
		SaidaPorMilhaoUsd   decimal     `json:"saidaPorMilhaoUsd"`
		CotacaoDolar        decimal     `json:"cotacaoDolar"`
		Total               consumo     `json:"total"`
		PorEmpresa          []daEmpresa `json:"porEmpresa"`
		PorDia              []doDia     `json:"porDia"`
	}{de.Format(formatoDeDia), ate.Format(formatoDeDia), precos.Modelo, textoDecimal(precos.EntradaPorMilhaoUSD),
		textoDecimal(precos.SaidaPorMilhaoUSD), textoDecimal(precos.CotacaoDolar), somarConsumo(uso, precos), empresas,
		porDiaJSON})
}

// ---------------------------------------------------------------------------------------------------------------
// GET /operacao/tarefas

type respostaDeTarefa struct {
	Nome             string    `json:"nome"`
	UltimaExecucaoEm *Instante `json:"ultimaExecucaoEm"`
	DuracaoMs        int64     `json:"duracaoMs"`
	Sucesso          bool      `json:"sucesso"`
	Itens            int64     `json:"itens"`
	Falhas           int64     `json:"falhas"`
	Detalhe          *string   `json:"detalhe"`
	UltimoSucessoEm  *Instante `json:"ultimoSucessoEm"`
}

func (m *Modulo) listarTarefas(w http.ResponseWriter, _ *http.Request) error {
	lista := []respostaDeTarefa{}
	for _, e := range tarefas.Todas() {
		lista = append(lista, respostaDeTarefa{Nome: e.Nome, UltimaExecucaoEm: instanteNulo(e.Inicio),
			DuracaoMs: e.Duracao.Milliseconds(), Sucesso: e.Sucesso, Itens: e.Itens, Falhas: e.Falhas,
			Detalhe: nuloSeVazio(e.Detalhe), UltimoSucessoEm: instanteNulo(e.SucessoEm)})
	}
	return web.JSON(w, http.StatusOK, lista)
}
