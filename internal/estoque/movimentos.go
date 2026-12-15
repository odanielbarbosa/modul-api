package estoque

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Tipos de movimento: ENTRADA soma no destino; SAIDA tira da origem; TRANSFERENCIA tira da origem e soma no destino;
// AJUSTE leva o saldo de um local ao que foi contado (a diferença entra pelo destino ou sai pela origem).
const (
	TipoEntrada       = "ENTRADA"
	TipoSaida         = "SAIDA"
	TipoTransferencia = "TRANSFERENCIA"
	TipoAjuste        = "AJUSTE"
)

// Movimento é o item SK = MOVIMENTO#<id>, imutável depois de gravado (só ganha o canceladoEm). Quantidades em
// milésimos, custo em centavos; vazio/nil = nulo.
type Movimento struct {
	ID             string `dynamodbav:"id"`
	Tipo           string `dynamodbav:"tipo"`
	MaterialID     string `dynamodbav:"materialId"`
	LocalOrigemID  string `dynamodbav:"localOrigemId,omitempty"`
	LocalDestinoID string `dynamodbav:"localDestinoId,omitempty"`
	Quantidade     int64  `dynamodbav:"quantidade"`
	CustoUnitario  *int64 `dynamodbav:"custoUnitario,omitempty"`
	SaldoContado   *int64 `dynamodbav:"saldoContado,omitempty"`
	Data           string `dynamodbav:"data"`
	Observacao     string `dynamodbav:"observacao,omitempty"`
	CanceladoEm    int64  `dynamodbav:"canceladoEm,omitempty"`
	CriadoEm       int64  `dynamodbav:"criadoEm"`
	// CustoEfetivo é o custo de uma unidade com o frete, as outras despesas e o desconto da nota rateados (o que entra
	// no custo médio); nil = sem custo.
	CustoEfetivo *int64 `dynamodbav:"custoEfetivo,omitempty"`
	// EntradaID, NumeroNota e FornecedorNome: a entrada com nota que gerou o movimento (cópia para a lista).
	EntradaID      string `dynamodbav:"entradaId,omitempty"`
	NumeroNota     string `dynamodbav:"numeroNota,omitempty"`
	FornecedorNome string `dynamodbav:"fornecedorNome,omitempty"`
	// RequisicaoID é a requisição da obra atendida por esta transferência.
	RequisicaoID string `dynamodbav:"requisicaoId,omitempty"`
	// CentroDeCustoID e CentroDeCustoNome (cópia): a obra (centro de custo do Financeiro) que consumiu a saída.
	CentroDeCustoID   string `dynamodbav:"centroDeCustoId,omitempty"`
	CentroDeCustoNome string `dynamodbav:"centroDeCustoNome,omitempty"`
	// Valor da saída, congelado na gravação: quantidade × custo médio do material naquele momento, em centavos (nil =
	// o material ainda não tinha custo médio).
	Valor *int64 `dynamodbav:"valor,omitempty"`
	// InventarioID é o inventário que gerou este ajuste.
	InventarioID string `dynamodbav:"inventarioId,omitempty"`
}

func skMovimento(id string) string { return "MOVIMENTO#" + id }

const prefixoDosMovimentos = "MOVIMENTO#"

func (mv Movimento) cancelado() bool { return mv.CanceladoEm != 0 }

// ---------------------------------------------------------------------------------------------------------------
// Respostas

type respostaDoMovimento struct {
	ID                string      `json:"id"`
	Tipo              string      `json:"tipo"`
	MaterialID        string      `json:"materialId"`
	MaterialNome      string      `json:"materialNome"`
	Unidade           string      `json:"unidade"`
	LocalOrigemID     *string     `json:"localOrigemId"`
	LocalOrigemNome   *string     `json:"localOrigemNome"`
	LocalDestinoID    *string     `json:"localDestinoId"`
	LocalDestinoNome  *string     `json:"localDestinoNome"`
	Quantidade        Quantidade  `json:"quantidade"`
	CustoUnitario     *Dinheiro   `json:"custoUnitario"`
	SaldoContado      *Quantidade `json:"saldoContado"`
	Data              Data        `json:"data"`
	Observacao        *string     `json:"observacao"`
	Cancelado         bool        `json:"cancelado"`
	CanceladoEm       *Instante   `json:"canceladoEm"`
	CriadoEm          Instante    `json:"criadoEm"`
	EntradaID         *string     `json:"entradaId"`
	NumeroNota        *string     `json:"numeroNota"`
	FornecedorNome    *string     `json:"fornecedorNome"`
	RequisicaoID      *string     `json:"requisicaoId"`
	CentroDeCustoID   *string     `json:"centroDeCustoId"`
	CentroDeCustoNome *string     `json:"centroDeCustoNome"`
	Valor             *Dinheiro   `json:"valor"`
	InventarioID      *string     `json:"inventarioId"`
}

// cadastrosLidos são os materiais e locais da empresa por id, para pôr os nomes nas listas (a junção do Java).
type cadastrosLidos struct {
	materiais map[string]Material
	locais    map[string]Local
}

func (c cadastrosLidos) nomeDoLocal(id string) *string {
	if id == "" {
		return nil
	}
	l, ok := c.locais[id]
	if !ok {
		return nil
	}
	return &l.Nome
}

func (c cadastrosLidos) movimento(mv Movimento) respostaDoMovimento {
	mat := c.materiais[mv.MaterialID]
	r := respostaDoMovimento{ID: mv.ID, Tipo: mv.Tipo, MaterialID: mv.MaterialID, MaterialNome: mat.Nome,
		Unidade: mat.Unidade, LocalOrigemID: nulo(mv.LocalOrigemID), LocalOrigemNome: c.nomeDoLocal(mv.LocalOrigemID),
		LocalDestinoID: nulo(mv.LocalDestinoID), LocalDestinoNome: c.nomeDoLocal(mv.LocalDestinoID),
		Quantidade: Quantidade(mv.Quantidade), Data: dataGravada(mv.Data), Observacao: nulo(mv.Observacao),
		Cancelado: mv.cancelado(), CanceladoEm: instanteOuNulo(mv.CanceladoEm), CriadoEm: Instante(mv.CriadoEm),
		EntradaID: nulo(mv.EntradaID), NumeroNota: nulo(mv.NumeroNota), FornecedorNome: nulo(mv.FornecedorNome),
		RequisicaoID: nulo(mv.RequisicaoID), CentroDeCustoID: nulo(mv.CentroDeCustoID),
		CentroDeCustoNome: nulo(mv.CentroDeCustoNome), Valor: dinheiroOuNulo(mv.Valor), InventarioID: nulo(mv.InventarioID)}
	if mv.CustoUnitario != nil {
		d := Dinheiro(*mv.CustoUnitario)
		r.CustoUnitario = &d
	}
	if mv.SaldoContado != nil {
		q := Quantidade(*mv.SaldoContado)
		r.SaldoContado = &q
	}
	return r
}

func (m *Modulo) lerCadastros(ctx context.Context, e tenant.EmpresaID) (cadastrosLidos, error) {
	materiais, err := doTipo[Material](ctx, m, e, prefixoDosMateriais)
	if err != nil {
		return cadastrosLidos{}, err
	}
	locais, err := doTipo[Local](ctx, m, e, prefixoDosLocais)
	if err != nil {
		return cadastrosLidos{}, err
	}
	c := cadastrosLidos{materiais: map[string]Material{}, locais: map[string]Local{}}
	for _, mat := range materiais {
		c.materiais[mat.ID] = mat
	}
	for _, l := range locais {
		c.locais[l.ID] = l
	}
	return c, nil
}

// ---------------------------------------------------------------------------------------------------------------
// Regras

// materialAtivo é o material da empresa, ativo (inexistente ou de outra empresa = 404; inativo = 422).
func (m *Modulo) materialAtivo(ctx context.Context, e tenant.EmpresaID, id string) (Material, error) {
	mat, err := m.materialExistente(ctx, e, id)
	if err == nil && !mat.Ativo {
		err = regra("MATERIAL_INATIVO", "O material \""+mat.Nome+"\" está desativado: ative-o para movimentar.")
	}
	return mat, err
}

// localAtivo é o local da empresa, ativo.
func (m *Modulo) localAtivo(ctx context.Context, e tenant.EmpresaID, id string) (Local, error) {
	l, err := m.localExistente(ctx, e, id)
	if err == nil && !l.Ativo {
		err = regra("LOCAL_INATIVO", "O local \""+l.Nome+"\" está desativado: ative-o para movimentar.")
	}
	return l, err
}

// comum é o Movimento.Comum do Java: data ausente = hoje, entre 1900 e hoje; observação aparada.
func (m *Modulo) comum(mv *Movimento, data Data, observacao *string) error {
	hoje := m.hoje()
	if data.Zero() {
		data = hoje
	}
	if err := dataAceita(data); err != nil {
		return err
	}
	if data.Depois(hoje) {
		return regra("DATA_FUTURA", "A data do movimento não pode ser depois de hoje.")
	}
	obs, err := textoOpcional(observacao, "Observação", tamanhoMaximoObservacao)
	if err != nil {
		return err
	}
	mv.Data, mv.Observacao, mv.CriadoEm = data.String(), obs, m.agora().UnixMilli()
	return nil
}

func novoMovimento(tipo, material string) Movimento {
	return Movimento{ID: uuid.NewString(), Tipo: tipo, MaterialID: material}
}

func erroSaldoInsuficiente(material, local string, saldo, pedido Quantidade) error {
	return regra("SALDO_INSUFICIENTE", "Saldo insuficiente de "+material+" em "+local+": há "+saldo.texto()+
		" e o movimento tira "+pedido.texto()+".")
}

// saldoNoLocal é o saldo do material no local (zero sem item) e se o item existe.
func (m *Modulo) saldoNoLocal(ctx context.Context, e tenant.EmpresaID, material, local string) (Quantidade, bool, error) {
	var sl Saldo
	ok, err := m.obter(ctx, e, skSaldo(material, local), &sl)
	return Quantidade(sl.Quantidade), ok, err
}

// ---------------------------------------------------------------------------------------------------------------
// Gravação

// mudancaDoSaldo é o que a transação faz no saldo de um local.
type mudancaDoSaldo struct {
	local      string
	quantidade Quantidade
	retirar    bool
	// condicao do ajuste: o saldo ainda é o lido (vazio = a regra comum: a retirada só se couber).
	condicao string
	valores  map[string]types.AttributeValue
}

// posicoes guarda onde ficou cada item da transação, para dizer qual condição a recusou.
type posicoes struct {
	material int
	locais   map[int]string // posição → local
	saldos   map[int]mudancaDoSaldo
}

// porSaldo põe a mudança do saldo na transação.
func (m *Modulo) porSaldo(t *transacao, e tenant.EmpresaID, material string, mud mudancaDoSaldo, p *posicoes) {
	valores := map[string]types.AttributeValue{":q": n(int64(mud.quantidade))}
	for k, v := range mud.valores {
		valores[k] = v
	}
	p.saldos[t.proximo()] = mud
	chave := m.chave(e, skSaldo(material, mud.local))
	if mud.retirar {
		cond := "quantidade >= :q"
		if mud.condicao != "" {
			cond = mud.condicao
		}
		t.atualizar(chave, "SET quantidade = quantidade - :q", cond, valores)
		return
	}
	valores[":m"], valores[":l"] = s(material), s(mud.local)
	t.atualizar(chave, "ADD quantidade :q SET materialId = :m, localId = :l", mud.condicao, valores)
}

// registrar grava o movimento novo e aplica no saldo, numa transação: confere que o material e os locais continuam
// existindo e ativos, marca o uso e muda o saldo (a retirada só se couber). Devolve a resposta com os nomes.
// Com custo (a entrada com custo unitário), grava também o custo novo do material.
func (m *Modulo) registrar(ctx context.Context, e tenant.EmpresaID, mv Movimento, mat Material, locais map[string]Local,
	condicaoDoAjuste string, valoresDoAjuste map[string]types.AttributeValue, custo *mudancaDoCusto) (respostaDoMovimento, error) {
	t := m.novaTransacao()
	p := posicoes{locais: map[int]string{}, saldos: map[int]mudancaDoSaldo{}}
	ativo := map[string]types.AttributeValue{":ativo": verdadeiro()}
	p.material = t.proximo()
	m.porMaterial(t, e, mat.ID, custo)
	for _, id := range []string{mv.LocalOrigemID, mv.LocalDestinoID} {
		if id != "" {
			p.locais[t.proximo()] = id
			t.conferir(m.chave(e, skLocal(id)), existe+" AND ativo = :ativo", ativo)
		}
	}
	t.gravar(m.chave(e, skUsoMaterial(mat.ID)), "", nil)
	for _, id := range []string{mv.LocalOrigemID, mv.LocalDestinoID} {
		if id != "" {
			t.gravar(m.chave(e, skUsoLocal(id)), "", nil)
		}
	}
	q := Quantidade(mv.Quantidade)
	if mv.LocalOrigemID != "" {
		m.porSaldo(t, e, mat.ID, mudancaDoSaldo{local: mv.LocalOrigemID, quantidade: q, retirar: true,
			condicao: condicaoDoAjuste, valores: valoresDoAjuste}, &p)
	}
	if mv.LocalDestinoID != "" {
		m.porSaldo(t, e, mat.ID, mudancaDoSaldo{local: mv.LocalDestinoID, quantidade: q,
			condicao: condicaoDoAjuste, valores: valoresDoAjuste}, &p)
	}
	item, err := m.item(e, skMovimento(mv.ID), mv)
	if err != nil {
		return respostaDoMovimento{}, err
	}
	t.gravar(item, naoExiste, nil)
	if err := m.porObra(t, e, mv, false); err != nil {
		return respostaDoMovimento{}, err
	}
	if err := m.executar(ctx, t); err != nil {
		return respostaDoMovimento{}, m.explicar(ctx, e, err, p, mat.ID, condicaoDoAjuste != "")
	}
	return cadastrosLidos{materiais: map[string]Material{mat.ID: mat}, locais: locais}.movimento(mv), nil
}

// errSaldoMudou: o saldo do ajuste mudou entre a leitura e a gravação (tenta de novo).
type errSaldoMudou struct{}

func (errSaldoMudou) Error() string { return "o saldo mudou durante o ajuste" }

// explicar traduz a recusa da transação no erro do Java, relendo o que mudou no meio do caminho.
func (m *Modulo) explicar(ctx context.Context, e tenant.EmpresaID, err error, p posicoes, material string, ajuste bool) error {
	rec := recusados(err)
	if len(rec) == 0 {
		return err
	}
	if rec[p.material] {
		_, err := m.materialAtivo(ctx, e, material)
		return ouOriginal(err)
	}
	for i, local := range p.locais {
		if rec[i] {
			_, err := m.localAtivo(ctx, e, local)
			return ouOriginal(err)
		}
	}
	for i, mud := range p.saldos {
		if !rec[i] {
			continue
		}
		if ajuste {
			return errSaldoMudou{}
		}
		mat, err := m.materialExistente(ctx, e, material)
		if err != nil {
			return err
		}
		l, err := m.localExistente(ctx, e, mud.local)
		if err != nil {
			return err
		}
		saldo, _, err := m.saldoNoLocal(ctx, e, material, mud.local)
		if err != nil {
			return err
		}
		return erroSaldoInsuficiente(mat.Nome, l.Nome, saldo, mud.quantidade)
	}
	return err
}

// ouOriginal: a releitura achou o motivo (404, inativo) ou, se o cadastro voltou ao normal, pede para tentar de novo.
func ouOriginal(err error) error {
	if err == nil {
		return errSaldoMudou{}
	}
	return err
}

// responderCriado devolve o 201 com Location, como o criado(...) do controller do Java.
func responderCriado(w http.ResponseWriter, r respostaDoMovimento) error {
	w.Header().Set("Location", raiz+"/movimentos/"+r.ID)
	return web.JSON(w, http.StatusCreated, r)
}

// comTentativas repete a operação quando o saldo mudou no meio (ajuste concorrente ou cadastro reativado).
func comTentativas(f func() (respostaDoMovimento, error)) (respostaDoMovimento, error) {
	var (
		r   respostaDoMovimento
		err error
	)
	for range 5 {
		r, err = f()
		if !errors.As(err, new(errSaldoMudou)) {
			return r, err
		}
	}
	return r, err
}

// ---------------------------------------------------------------------------------------------------------------
// Rotas dos movimentos

type corpoDaEntrada struct {
	MaterialID    *idJSON  `json:"materialId" validate:"required" msg:"required:materialId é obrigatório"`
	LocalID       *idJSON  `json:"localId" validate:"required" msg:"required:localId é obrigatório"`
	Quantidade    *decimal `json:"quantidade" validate:"required" msg:"required:quantidade é obrigatória"`
	CustoUnitario *decimal `json:"custoUnitario"`
	Data          Data     `json:"data"`
	Observacao    *string  `json:"observacao" validate:"omitempty,max=500" msg:"max:observação deve ter no máximo 500 caracteres"`
}

// registrarEntrada: o material chega ao local (soma no saldo). Material ou local inativo → 422.
func (m *Modulo) registrarEntrada(w http.ResponseWriter, r *http.Request) error {
	var corpo corpoDaEntrada
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	res, err := comTentativas(func() (respostaDoMovimento, error) {
		mat, err := m.materialAtivo(ctx, e, string(*corpo.MaterialID))
		if err != nil {
			return respostaDoMovimento{}, err
		}
		l, err := m.localAtivo(ctx, e, string(*corpo.LocalID))
		if err != nil {
			return respostaDoMovimento{}, err
		}
		mv := novoMovimento(TipoEntrada, mat.ID)
		mv.LocalDestinoID = l.ID
		if corpo.CustoUnitario != nil {
			custo, err := corpo.CustoUnitario.dinheiroExato()
			if err != nil {
				return respostaDoMovimento{}, err
			}
			v := int64(custo)
			mv.CustoUnitario = &v
		}
		q, err := quantidadePositiva(corpo.Quantidade, "Quantidade")
		if err != nil {
			return respostaDoMovimento{}, err
		}
		mv.Quantidade = int64(q)
		if err := m.comum(&mv, corpo.Data, corpo.Observacao); err != nil {
			return respostaDoMovimento{}, err
		}
		if mv.CustoUnitario != nil && *mv.CustoUnitario < 0 {
			return respostaDoMovimento{}, dadosInvalidos("Custo unitário não pode ser negativo.")
		}
		var custo *mudancaDoCusto
		if mv.CustoUnitario != nil {
			antes, err := m.saldoTotal(ctx, e, mat.ID)
			if err != nil {
				return respostaDoMovimento{}, err
			}
			c := calcularCusto(mat, antes, q, *mv.CustoUnitario)
			custo, mv.CustoEfetivo = &c, mv.CustoUnitario
		}
		return m.registrar(ctx, e, mv, mat, map[string]Local{l.ID: l}, "", nil, custo)
	})
	if err != nil {
		return err
	}
	return responderCriado(w, res)
}

type corpoDaSaida struct {
	MaterialID *idJSON  `json:"materialId" validate:"required" msg:"required:materialId é obrigatório"`
	LocalID    *idJSON  `json:"localId" validate:"required" msg:"required:localId é obrigatório"`
	Quantidade *decimal `json:"quantidade" validate:"required" msg:"required:quantidade é obrigatória"`
	Data       Data     `json:"data"`
	Observacao *string  `json:"observacao" validate:"omitempty,max=500" msg:"max:observação deve ter no máximo 500 caracteres"`
	// CentroDeCustoID é a obra que consome o material (opcional; exige o Financeiro).
	CentroDeCustoID *idJSON `json:"centroDeCustoId"`
}

// registrarSaida: o material sai do local (sem saldo suficiente → 422 ESTOQUE.SALDO_INSUFICIENTE). O valor da saída
// fica congelado (quantidade × custo médio de agora); com a obra (centro de custo), a saída entra no consumo dela
// (obra.go).
func (m *Modulo) registrarSaida(w http.ResponseWriter, r *http.Request) error {
	var corpo corpoDaSaida
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	centroNome := ""
	res, err := comTentativas(func() (respostaDoMovimento, error) {
		mat, err := m.materialAtivo(ctx, e, string(*corpo.MaterialID))
		if err != nil {
			return respostaDoMovimento{}, err
		}
		l, err := m.localAtivo(ctx, e, string(*corpo.LocalID))
		if err != nil {
			return respostaDoMovimento{}, err
		}
		mv := novoMovimento(TipoSaida, mat.ID)
		mv.LocalOrigemID = l.ID
		q, err := quantidadePositiva(corpo.Quantidade, "Quantidade")
		if err != nil {
			return respostaDoMovimento{}, err
		}
		mv.Quantidade = int64(q)
		if err := m.comum(&mv, corpo.Data, corpo.Observacao); err != nil {
			return respostaDoMovimento{}, err
		}
		if corpo.CentroDeCustoID != nil {
			if centroNome == "" {
				if centroNome, err = m.obraDoFinanceiro(ctx, e, string(*corpo.CentroDeCustoID)); err != nil {
					return respostaDoMovimento{}, err
				}
			}
			mv.CentroDeCustoID, mv.CentroDeCustoNome = string(*corpo.CentroDeCustoID), centroNome
		}
		mv.Valor = valorDaSaida(q, mat.CustoMedio)
		return m.registrar(ctx, e, mv, mat, map[string]Local{l.ID: l}, "", nil, nil)
	})
	if err != nil {
		return err
	}
	return responderCriado(w, res)
}

type corpoDaTransferencia struct {
	MaterialID     *idJSON  `json:"materialId" validate:"required" msg:"required:materialId é obrigatório"`
	LocalOrigemID  *idJSON  `json:"localOrigemId" validate:"required" msg:"required:localOrigemId é obrigatório"`
	LocalDestinoID *idJSON  `json:"localDestinoId" validate:"required" msg:"required:localDestinoId é obrigatório"`
	Quantidade     *decimal `json:"quantidade" validate:"required" msg:"required:quantidade é obrigatória"`
	Data           Data     `json:"data"`
	Observacao     *string  `json:"observacao" validate:"omitempty,max=500" msg:"max:observação deve ter no máximo 500 caracteres"`
}

// registrarTransferencia: tira da origem (se couber) e põe no destino, na mesma transação. Locais iguais → 422
// ESTOQUE.LOCAIS_IGUAIS.
func (m *Modulo) registrarTransferencia(w http.ResponseWriter, r *http.Request) error {
	var corpo corpoDaTransferencia
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	res, err := comTentativas(func() (respostaDoMovimento, error) {
		mat, err := m.materialAtivo(ctx, e, string(*corpo.MaterialID))
		if err != nil {
			return respostaDoMovimento{}, err
		}
		origem, err := m.localAtivo(ctx, e, string(*corpo.LocalOrigemID))
		if err != nil {
			return respostaDoMovimento{}, err
		}
		destino, err := m.localAtivo(ctx, e, string(*corpo.LocalDestinoID))
		if err != nil {
			return respostaDoMovimento{}, err
		}
		mv := novoMovimento(TipoTransferencia, mat.ID)
		q, err := quantidadePositiva(corpo.Quantidade, "Quantidade")
		if err != nil {
			return respostaDoMovimento{}, err
		}
		mv.Quantidade = int64(q)
		if err := m.comum(&mv, corpo.Data, corpo.Observacao); err != nil {
			return respostaDoMovimento{}, err
		}
		if origem.ID == destino.ID {
			return respostaDoMovimento{}, regra("LOCAIS_IGUAIS", "Escolha locais de origem e de destino diferentes.")
		}
		mv.LocalOrigemID, mv.LocalDestinoID = origem.ID, destino.ID
		return m.registrar(ctx, e, mv, mat, map[string]Local{origem.ID: origem, destino.ID: destino}, "", nil, nil)
	})
	if err != nil {
		return err
	}
	return responderCriado(w, res)
}

type corpoDoAjuste struct {
	MaterialID   *idJSON  `json:"materialId" validate:"required" msg:"required:materialId é obrigatório"`
	LocalID      *idJSON  `json:"localId" validate:"required" msg:"required:localId é obrigatório"`
	SaldoContado *decimal `json:"saldoContado" validate:"required" msg:"required:saldoContado é obrigatório"`
	Data         Data     `json:"data"`
	Observacao   *string  `json:"observacao" validate:"omitempty,max=500" msg:"max:observação deve ter no máximo 500 caracteres"`
}

// registrarAjuste: a contagem física do material no local. Grava a diferença para o saldo atual, como acréscimo
// (sobrou) ou retirada (faltou); igual → 422 ESTOQUE.AJUSTE_SEM_DIFERENCA. O saldo lido vai na condição da gravação
// (no lugar do FOR UPDATE do Java): se outro movimento mudou o saldo no meio, lê e calcula de novo.
func (m *Modulo) registrarAjuste(w http.ResponseWriter, r *http.Request) error {
	var corpo corpoDoAjuste
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	res, err := comTentativas(func() (respostaDoMovimento, error) {
		mat, err := m.materialAtivo(ctx, e, string(*corpo.MaterialID))
		if err != nil {
			return respostaDoMovimento{}, err
		}
		l, err := m.localAtivo(ctx, e, string(*corpo.LocalID))
		if err != nil {
			return respostaDoMovimento{}, err
		}
		contado, err := quantidadeNaoNegativa(corpo.SaldoContado, "Saldo contado")
		if err != nil {
			return respostaDoMovimento{}, err
		}
		mv := novoMovimento(TipoAjuste, mat.ID)
		if err := m.comum(&mv, corpo.Data, corpo.Observacao); err != nil {
			return respostaDoMovimento{}, err
		}
		atual, existeSaldo, err := m.saldoNoLocal(ctx, e, mat.ID, l.ID)
		if err != nil {
			return respostaDoMovimento{}, err
		}
		diferenca := contado - atual
		if diferenca == 0 {
			return respostaDoMovimento{}, regra("AJUSTE_SEM_DIFERENCA",
				"O saldo contado é igual ao saldo atual: não há o que ajustar.")
		}
		v := int64(contado)
		mv.SaldoContado = &v
		if diferenca > 0 {
			mv.LocalDestinoID, mv.Quantidade = l.ID, int64(diferenca)
		} else {
			mv.LocalOrigemID, mv.Quantidade = l.ID, int64(-diferenca)
		}
		condicao, valores := naoExiste, map[string]types.AttributeValue(nil)
		if existeSaldo {
			condicao, valores = "quantidade = :lida", map[string]types.AttributeValue{":lida": n(int64(atual))}
		}
		return m.registrar(ctx, e, mv, mat, map[string]Local{l.ID: l}, condicao, valores, nil)
	})
	if err != nil {
		return err
	}
	return responderCriado(w, res)
}

// cancelarMovimento marca o movimento (fica na lista) e desfaz o efeito no saldo: tira do destino, se ainda couber, e
// devolve à origem; a saída de uma obra sai também do consumo dela. Já cancelado → 409 ESTOQUE.MOVIMENTO_JA_CANCELADO; o que entrou já saiu → 422 SALDO_INSUFICIENTE.
func (m *Modulo) cancelarMovimento(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	var mv Movimento
	ok, err := m.obter(ctx, e, skMovimento(id), &mv)
	if err != nil {
		return err
	}
	if !ok {
		return erroMovimentoNaoEncontrado(id)
	}
	if mv.cancelado() {
		return conflito("MOVIMENTO_JA_CANCELADO", "Este movimento já foi cancelado.")
	}
	mv.CanceladoEm = m.agora().UnixMilli()
	t := m.novaTransacao()
	p := posicoes{material: -1, locais: map[int]string{}, saldos: map[int]mudancaDoSaldo{}}
	t.atualizar(m.chave(e, skMovimento(id)), "SET canceladoEm = :c", existe+" AND attribute_not_exists(canceladoEm)",
		map[string]types.AttributeValue{":c": n(mv.CanceladoEm)})
	q := Quantidade(mv.Quantidade)
	if mv.LocalDestinoID != "" {
		m.porSaldo(t, e, mv.MaterialID, mudancaDoSaldo{local: mv.LocalDestinoID, quantidade: q, retirar: true}, &p)
	}
	if mv.LocalOrigemID != "" {
		m.porSaldo(t, e, mv.MaterialID, mudancaDoSaldo{local: mv.LocalOrigemID, quantidade: q}, &p)
	}
	if err := m.porObra(t, e, mv, true); err != nil {
		return err
	}
	if err := m.executar(ctx, t); err != nil {
		if recusados(err)[0] {
			return conflito("MOVIMENTO_JA_CANCELADO", "Este movimento já foi cancelado.")
		}
		return m.explicar(ctx, e, err, p, mv.MaterialID, false)
	}
	c, err := m.lerCadastros(ctx, e)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, c.movimento(mv))
}

// listarMovimentos: dos mais recentes para os mais antigos (cancelados inclusive). Filtros opcionais: materialId,
// localId (como origem ou destino), tipo, centroDeCustoId (a obra da saída) e o período inicio–fim da data do movimento.
func (m *Modulo) listarMovimentos(w http.ResponseWriter, r *http.Request) error {
	c := lerConsulta(r)
	material, local, centro := c.uuid("materialId"), c.uuid("localId"), c.uuid("centroDeCustoId")
	tipoPedido := c.texto("tipo")
	inicio, fim := c.data("inicio"), c.data("fim")
	p := c.paginacao([]string{"data"}, "data,desc")
	if c.err != nil {
		return c.err
	}
	if err := dataAceita(inicio); err != nil {
		return err
	}
	if err := dataAceita(fim); err != nil {
		return err
	}
	if !inicio.Zero() && !fim.Zero() && fim.Antes(inicio) {
		return regra("PERIODO_INVALIDO", "O fim do período não pode ser antes do início.")
	}
	tipo := ""
	if tipoPedido != "" {
		var err error
		if tipo, err = enumDe(tipoPedido, "tipo", tipos); err != nil {
			return err
		}
	}
	ctx, e := r.Context(), empresa(r)
	movimentos, err := doTipo[Movimento](ctx, m, e, prefixoDosMovimentos)
	if err != nil {
		return err
	}
	cad, err := m.lerCadastros(ctx, e)
	if err != nil {
		return err
	}
	lista := movimentos[:0]
	for _, mv := range movimentos {
		data := dataGravada(mv.Data)
		switch {
		case material != "" && mv.MaterialID != material,
			local != "" && mv.LocalOrigemID != local && mv.LocalDestinoID != local,
			tipo != "" && mv.Tipo != tipo,
			centro != "" && mv.CentroDeCustoID != centro,
			!inicio.Zero() && data.Antes(inicio),
			!fim.Zero() && data.Depois(fim):
			continue
		}
		if _, ok := cad.materiais[mv.MaterialID]; ok {
			lista = append(lista, mv)
		}
	}
	sort.SliceStable(lista, func(i, j int) bool {
		a, b := lista[i], lista[j]
		cmp := strings.Compare(a.Data, b.Data)
		if cmp == 0 {
			cmp = comparar(a.CriadoEm, b.CriadoEm)
		}
		if cmp != 0 {
			if p.Decrescente {
				return cmp > 0
			}
			return cmp < 0
		}
		return a.ID < b.ID
	})
	return web.JSON(w, http.StatusOK, paginar(lista, p, cad.movimento))
}

// ---------------------------------------------------------------------------------------------------------------
// Saldos

type respostaDoSaldo struct {
	MaterialID     string     `json:"materialId"`
	MaterialNome   string     `json:"materialNome"`
	MaterialCodigo *string    `json:"materialCodigo"`
	Unidade        string     `json:"unidade"`
	LocalID        string     `json:"localId"`
	LocalNome      string     `json:"localNome"`
	Quantidade     Quantidade `json:"quantidade"`
	CustoMedio     *Dinheiro  `json:"custoMedio"`
	ValorEmEstoque *Dinheiro  `json:"valorEmEstoque"`
}

// listarSaldos: o saldo de cada material em cada local, ordenado pelo nome do material e depois do local. Filtros
// opcionais: materialId, localId, busca (nome ou código do material) e comSaldo=true (só maiores que zero).
func (m *Modulo) listarSaldos(w http.ResponseWriter, r *http.Request) error {
	c := lerConsulta(r)
	material, local := c.uuid("materialId"), c.uuid("localId")
	busca := strings.ToLower(c.texto("busca"))
	comSaldo := c.booleano("comSaldo")
	p := c.paginacao([]string{"material"}, "material,asc")
	if c.err != nil {
		return c.err
	}
	ctx, e := r.Context(), empresa(r)
	saldos, err := doTipo[Saldo](ctx, m, e, prefixoDosSaldos)
	if err != nil {
		return err
	}
	cad, err := m.lerCadastros(ctx, e)
	if err != nil {
		return err
	}
	var lista []respostaDoSaldo
	for _, sl := range saldos {
		mat, okM := cad.materiais[sl.MaterialID]
		l, okL := cad.locais[sl.LocalID]
		switch {
		case !okM || !okL,
			material != "" && sl.MaterialID != material,
			local != "" && sl.LocalID != local,
			busca != "" && !contem(mat.Nome, busca) && !contem(mat.Codigo, busca),
			comSaldo != nil && *comSaldo && sl.Quantidade <= 0:
			continue
		}
		lista = append(lista, respostaDoSaldo{MaterialID: mat.ID, MaterialNome: mat.Nome, MaterialCodigo: nulo(mat.Codigo),
			Unidade: mat.Unidade, LocalID: l.ID, LocalNome: l.Nome, Quantidade: Quantidade(sl.Quantidade),
			CustoMedio: dinheiroOuNulo(mat.CustoMedio), ValorEmEstoque: valorEmEstoque(Quantidade(sl.Quantidade), mat.CustoMedio)})
	}
	sort.SliceStable(lista, func(i, j int) bool {
		a, b := lista[i], lista[j]
		if cmp := compararTexto(a.MaterialNome, b.MaterialNome); cmp != 0 {
			return cmp < 0
		}
		if cmp := compararTexto(a.LocalNome, b.LocalNome); cmp != 0 {
			return cmp < 0
		}
		if a.MaterialID != b.MaterialID {
			return a.MaterialID < b.MaterialID
		}
		return a.LocalID < b.LocalID
	})
	return web.JSON(w, http.StatusOK, paginar(lista, p, func(s respostaDoSaldo) respostaDoSaldo { return s }))
}
