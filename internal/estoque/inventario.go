package estoque

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Inventário: a contagem de vários materiais num local de uma vez. Cada material contado com diferença para o saldo
// vira um AJUSTE (as mesmas regras do ajuste avulso: a diferença entra pelo destino ou sai pela origem, com a condição
// de que o saldo ainda é o lido), com a observação "Inventário de dd/mm/aaaa" e o id do inventário. O registro
// (SK = INVENTARIO#<data>#<criadoEm>#<id>: local, quem, quando e as contagens, dentro do item) é gravado na última
// transação, quando todos os ajustes já foram.
//
// Uma transação leva até 100 itens: os materiais vão em grupos de itensDoInventarioPorTransacao (cada ajuste ocupa 4:
// material, uso, saldo, movimento; mais o local e o uso dele). Cada grupo é atômico; saldo que mudou no meio (outro
// movimento) faz ler e calcular aquele grupo de novo. O pedido inteiro é idempotente pela Idempotency-Key (o
// middleware devolve a resposta guardada) e, além disso, o id do inventário e o de cada ajuste derivam da chave: se o
// mesmo pedido rodar de novo depois de uma falha no meio, os ajustes já gravados não se repetem (o saldo já bate).

const (
	itensDoInventarioPorTransacao = 20
	maximoDeItensNoInventario     = 1000
	maximoDeInventariosNaLista    = 20
)

// Inventario é o item INVENTARIO#. Quantidades em milésimos.
type Inventario struct {
	ID          string             `dynamodbav:"id"`
	LocalID     string             `dynamodbav:"localId"`
	LocalNome   string             `dynamodbav:"localNome"`
	Data        string             `dynamodbav:"data"`
	UsuarioID   string             `dynamodbav:"usuarioId,omitempty"`
	UsuarioNome string             `dynamodbav:"usuarioNome,omitempty"`
	CriadoEm    int64              `dynamodbav:"criadoEm"`
	Contados    int                `dynamodbav:"contados"`
	Ajustes     int                `dynamodbav:"ajustes"`
	Itens       []ItemDoInventario `dynamodbav:"itens,omitempty"`
}

// ItemDoInventario é um material contado: o saldo no sistema na hora da gravação, o contado e o ajuste gerado.
type ItemDoInventario struct {
	MaterialID     string `dynamodbav:"materialId"`
	MaterialNome   string `dynamodbav:"materialNome"`
	Unidade        string `dynamodbav:"unidade"`
	SaldoNoSistema int64  `dynamodbav:"saldoNoSistema"`
	Contado        int64  `dynamodbav:"contado"`
	MovimentoID    string `dynamodbav:"movimentoId,omitempty"`
}

func skInventario(data string, criadoEm int64, id string) string {
	return fmt.Sprintf("%s%s#%013d#%s", prefixoDosInventarios, data, criadoEm, id)
}

const prefixoDosInventarios = "INVENTARIO#"

// ---------------------------------------------------------------------------------------------------------------
// Corpo e resposta

type corpoDoItemDoInventario struct {
	MaterialID *idJSON  `json:"materialId"`
	Contado    *decimal `json:"contado"`
}

type corpoDoInventario struct {
	LocalID *idJSON                   `json:"localId" validate:"required" msg:"required:localId é obrigatório"`
	Data    Data                      `json:"data"`
	Itens   []corpoDoItemDoInventario `json:"itens"`
}

type respostaDoItemDoInventario struct {
	MaterialID     string     `json:"materialId"`
	MaterialNome   string     `json:"materialNome"`
	Unidade        string     `json:"unidade"`
	SaldoNoSistema Quantidade `json:"saldoNoSistema"`
	Contado        Quantidade `json:"contado"`
	Diferenca      Quantidade `json:"diferenca"`
	MovimentoID    *string    `json:"movimentoId"`
}

type respostaDoInventario struct {
	ID          string                       `json:"id"`
	LocalID     string                       `json:"localId"`
	LocalNome   string                       `json:"localNome"`
	Data        Data                         `json:"data"`
	UsuarioNome *string                      `json:"usuarioNome"`
	CriadoEm    Instante                     `json:"criadoEm"`
	Contados    int                          `json:"contados"`
	Ajustes     int                          `json:"ajustes"`
	Itens       []respostaDoItemDoInventario `json:"itens,omitempty"`
}

func deInventario(iv Inventario) respostaDoInventario {
	r := respostaDoInventario{ID: iv.ID, LocalID: iv.LocalID, LocalNome: iv.LocalNome, Data: dataGravada(iv.Data),
		UsuarioNome: nulo(iv.UsuarioNome), CriadoEm: Instante(iv.CriadoEm), Contados: iv.Contados, Ajustes: iv.Ajustes}
	for _, it := range iv.Itens {
		r.Itens = append(r.Itens, respostaDoItemDoInventario{MaterialID: it.MaterialID, MaterialNome: it.MaterialNome,
			Unidade: it.Unidade, SaldoNoSistema: Quantidade(it.SaldoNoSistema), Contado: Quantidade(it.Contado),
			Diferenca: Quantidade(it.Contado - it.SaldoNoSistema), MovimentoID: nulo(it.MovimentoID)})
	}
	return r
}

// ---------------------------------------------------------------------------------------------------------------
// Rotas

// idDoInventario deriva o id da Idempotency-Key (o mesmo pedido = o mesmo inventário); sem a chave, um novo.
func idDoInventario(r *http.Request, e tenant.EmpresaID) uuid.UUID {
	chave := r.Header.Get("Idempotency-Key")
	if chave == "" {
		return uuid.New()
	}
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte("estoque.inventario#"+e.String()+"#"+chave))
}

// contagem é um material do pedido, já conferido.
type contagem struct {
	material Material
	contado  Quantidade
}

// registrarInventario: POST /estoque/inventarios (201). Ver o começo do arquivo. Material repetido, contagem negativa
// ou com mais de 3 casas → 422; material ou local inativo → 422 MATERIAL_INATIVO/LOCAL_INATIVO; de outra empresa → 404.
func (m *Modulo) registrarInventario(w http.ResponseWriter, r *http.Request) error {
	var corpo corpoDoInventario
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	ctx, e, u := r.Context(), empresa(r), usuarioDaRequisicao(r)
	id := idDoInventario(r, e)
	l, err := m.localAtivo(ctx, e, string(*corpo.LocalID))
	if err != nil {
		return err
	}
	base := Movimento{}
	if err := m.comum(&base, corpo.Data, nil); err != nil {
		return err
	}
	if len(corpo.Itens) == 0 {
		return dadosInvalidos("Informe ao menos um material contado.")
	}
	if len(corpo.Itens) > maximoDeItensNoInventario {
		return dadosInvalidos("Um inventário tem no máximo " + strconv.Itoa(maximoDeItensNoInventario) +
			" materiais. Divida a contagem em dois inventários.")
	}
	cad, err := m.lerCadastros(ctx, e)
	if err != nil {
		return err
	}
	vistos := map[string]bool{}
	contagens := make([]contagem, 0, len(corpo.Itens))
	for i, it := range corpo.Itens {
		rotulo := "Item " + strconv.Itoa(i+1)
		if it.MaterialID == nil {
			return dadosInvalidos(rotulo + ": escolha o material.")
		}
		mat, ok := cad.materiais[string(*it.MaterialID)]
		if !ok {
			return erroMaterialNaoEncontrado(string(*it.MaterialID))
		}
		if !mat.Ativo {
			return regra("MATERIAL_INATIVO", "O material \""+mat.Nome+"\" está desativado: ative-o para movimentar.")
		}
		if vistos[mat.ID] {
			return dadosInvalidos("O material \"" + mat.Nome + "\" aparece mais de uma vez na contagem.")
		}
		vistos[mat.ID] = true
		q, err := quantidadeNaoNegativa(it.Contado, rotulo+": contado")
		if err != nil {
			return err
		}
		contagens = append(contagens, contagem{material: mat, contado: q})
	}
	usuarioNome, err := m.nomeDoUsuario(ctx, u.ID.String())
	if err != nil {
		return err
	}
	iv := Inventario{ID: id.String(), LocalID: l.ID, LocalNome: l.Nome, Data: base.Data, UsuarioID: u.ID.String(),
		UsuarioNome: usuarioNome, CriadoEm: base.CriadoEm, Contados: len(contagens)}
	observacao := "Inventário de " + dataGravada(base.Data).br()
	for de := 0; de < len(contagens); de += itensDoInventarioPorTransacao {
		grupo := contagens[de:min(de+itensDoInventarioPorTransacao, len(contagens))]
		ultimo := de+itensDoInventarioPorTransacao >= len(contagens)
		itens, err := m.gravarGrupoDoInventario(ctx, e, id, l, base, observacao, grupo, &iv, ultimo)
		if err != nil {
			return err
		}
		iv.Itens = append(iv.Itens, itens...)
	}
	w.Header().Set("Location", raiz+"/inventarios/"+iv.ID)
	return web.JSON(w, http.StatusCreated, deInventario(iv))
}

// gravarGrupoDoInventario grava os ajustes de um grupo numa transação (e, no último, o registro do inventário, com os
// itens deste grupo já dentro), relendo os saldos e tentando de novo se algum mudou no meio.
func (m *Modulo) gravarGrupoDoInventario(ctx context.Context, e tenant.EmpresaID, id uuid.UUID, l Local, base Movimento,
	observacao string, grupo []contagem, iv *Inventario, ultimo bool) ([]ItemDoInventario, error) {
	for range 5 {
		t := m.novaTransacao()
		t.conferir(m.chave(e, skLocal(l.ID)), existe+" AND ativo = :ativo",
			map[string]types.AttributeValue{":ativo": verdadeiro()})
		t.gravar(m.chave(e, skUsoLocal(l.ID)), "", nil)
		itens := make([]ItemDoInventario, 0, len(grupo))
		ajustes := 0
		for _, c := range grupo {
			atual, existeSaldo, err := m.saldoNoLocal(ctx, e, c.material.ID, l.ID)
			if err != nil {
				return nil, err
			}
			item := ItemDoInventario{MaterialID: c.material.ID, MaterialNome: c.material.Nome, Unidade: c.material.Unidade,
				SaldoNoSistema: int64(atual), Contado: int64(c.contado)}
			diferenca := c.contado - atual
			if diferenca != 0 {
				mv := Movimento{ID: uuid.NewSHA1(id, []byte(c.material.ID)).String(), Tipo: TipoAjuste,
					MaterialID: c.material.ID, Data: base.Data, Observacao: observacao, CriadoEm: base.CriadoEm,
					InventarioID: id.String()}
				v := int64(c.contado)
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
				m.porMaterial(t, e, c.material.ID, nil)
				t.gravar(m.chave(e, skUsoMaterial(c.material.ID)), "", nil)
				m.porSaldo(t, e, c.material.ID, mudancaDoSaldo{local: l.ID, quantidade: Quantidade(mv.Quantidade),
					retirar: diferenca < 0, condicao: condicao, valores: valores},
					&posicoes{locais: map[int]string{}, saldos: map[int]mudancaDoSaldo{}})
				gravado, err := m.item(e, skMovimento(mv.ID), mv)
				if err != nil {
					return nil, err
				}
				t.gravar(gravado, naoExiste, nil)
				item.MovimentoID = mv.ID
				ajustes++
			}
			itens = append(itens, item)
		}
		if ultimo {
			registro := *iv
			registro.Ajustes += ajustes
			registro.Itens = append(append([]ItemDoInventario(nil), iv.Itens...), itens...)
			gravado, err := m.item(e, skInventario(registro.Data, registro.CriadoEm, registro.ID), registro)
			if err != nil {
				return nil, err
			}
			t.gravar(gravado, naoExiste, nil)
		} else if ajustes == 0 {
			return itens, nil
		}
		err := m.executar(ctx, t)
		if err == nil {
			iv.Ajustes += ajustes
			return itens, nil
		}
		if len(recusados(err)) == 0 {
			return nil, err
		}
		// o local ou um material foi desativado no meio? senão, um saldo mudou: lê e calcula de novo
		if _, err := m.localAtivo(ctx, e, l.ID); err != nil {
			return nil, err
		}
		for _, c := range grupo {
			if _, err := m.materialAtivo(ctx, e, c.material.ID); err != nil {
				return nil, err
			}
		}
	}
	return nil, conflito("INVENTARIO_CONCORRENTE",
		"Os saldos deste local mudaram enquanto o inventário era gravado. Confira e aplique de novo.")
}

// listarInventarios: GET /estoque/inventarios?localId= — os 20 mais recentes (do local, se pedido), sem as contagens.
func (m *Modulo) listarInventarios(w http.ResponseWriter, r *http.Request) error {
	c := lerConsulta(r)
	local := c.uuid("localId")
	if c.err != nil {
		return c.err
	}
	ctx, e := r.Context(), empresa(r)
	in := &dynamodb.QueryInput{
		TableName:              aws.String(m.tabela),
		KeyConditionExpression: aws.String("PK = :pk AND begins_with(SK, :p)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk": s(dynamo.DaEmpresa(e)), ":p": s(prefixoDosInventarios),
		},
		ProjectionExpression:     aws.String("id, localId, localNome, #data, usuarioNome, criadoEm, contados, ajustes"),
		ExpressionAttributeNames: map[string]string{"#data": "data"},
		ScanIndexForward:         aws.Bool(false),
		ConsistentRead:           aws.Bool(true),
	}
	lista := []respostaDoInventario{}
	for len(lista) < maximoDeInventariosNaLista {
		out, err := m.c.API.Query(ctx, in)
		if err != nil {
			return err
		}
		for _, item := range out.Items {
			var iv Inventario
			if err := attributevalue.UnmarshalMap(item, &iv); err != nil {
				return err
			}
			if (local == "" || iv.LocalID == local) && len(lista) < maximoDeInventariosNaLista {
				lista = append(lista, deInventario(iv))
			}
		}
		if len(out.LastEvaluatedKey) == 0 {
			break
		}
		in.ExclusiveStartKey = out.LastEvaluatedKey
	}
	sort.SliceStable(lista, func(i, j int) bool {
		a, b := lista[i], lista[j]
		if a.Data.String() != b.Data.String() {
			return b.Data.Antes(a.Data)
		}
		return a.CriadoEm > b.CriadoEm
	})
	return web.JSON(w, http.StatusOK, lista)
}
