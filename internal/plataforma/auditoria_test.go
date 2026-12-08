package plataforma

import (
	"context"
	"strconv"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	auditoriaapi "github.com/odanielbarbosa/modul-api/internal/auditoria/api"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
)

// trilhaFalsa guarda os registros (com as regras da trilha real: sem empresa ou alteração vazia, nada) e devolve, para
// cada um, um Put na tabela da plataforma: o registro só vale se a transação da mudança gravou.
type trilhaFalsa struct {
	mu        sync.Mutex
	tabela    string
	registros []auditoriaapi.Registro
	gravados  []string // PK do Put de cada registro, na mesma ordem
}

func (f *trilhaFalsa) Itens(registros ...auditoriaapi.Registro) ([]types.TransactWriteItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var itens []types.TransactWriteItem
	for _, r := range registros {
		if !r.Empresa.Valida() || r.Vazio() {
			continue
		}
		pk := dynamo.Global("TESTE_AUDITORIA", strconv.Itoa(len(f.registros)))
		f.registros = append(f.registros, r)
		f.gravados = append(f.gravados, pk)
		itens = append(itens, types.TransactWriteItem{Put: &types.Put{TableName: aws.String(f.tabela),
			Item: chave(pk, "META"), ConditionExpression: aws.String("attribute_not_exists(PK)")}})
	}
	return itens, nil
}

// gravadosDe são os registros da entidade cuja transação gravou, na ordem.
func (f *trilhaFalsa) gravadosDe(t *testing.T, a *ambiente, entidade string) []auditoriaapi.Registro {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	var lista []auditoriaapi.Registro
	for i, r := range f.registros {
		if r.Entidade != entidade {
			continue
		}
		out, err := a.m.c.API.GetItem(context.Background(), &dynamodb.GetItemInput{
			TableName: aws.String(f.tabela), Key: chave(f.gravados[i], "META"), ConsistentRead: aws.Bool(true),
		})
		if err != nil {
			t.Fatal(err)
		}
		if out.Item != nil {
			lista = append(lista, r)
		}
	}
	return lista
}

func comTrilha(a *ambiente) *trilhaFalsa {
	f := &trilhaFalsa{tabela: a.m.tabela}
	a.m.trilha = f
	return f
}

func conferirAlteracoes(t *testing.T, onde string, r auditoriaapi.Registro, esperado map[string]auditoriaapi.Alteracao) {
	t.Helper()
	if len(r.Alteracoes) != len(esperado) {
		t.Fatalf("%s: alterações %v, esperado %v", onde, r.Alteracoes, esperado)
	}
	for campo, e := range esperado {
		if a, ok := r.Alteracoes[campo]; !ok || a != e {
			t.Fatalf("%s: %s = %+v, esperado %+v (todas: %v)", onde, campo, a, e, r.Alteracoes)
		}
	}
}

func TestTrilhaDeAuditoriaDeEmpresaEUsuario(t *testing.T) {
	a := montar(t)
	trilha := comTrilha(a)
	a.setup()
	if us := trilha.gravadosDe(t, a, "usuario"); len(us) != 0 {
		t.Fatalf("operador não tem empresa, não entra na trilha: %+v", us)
	}
	if es := trilha.gravadosDe(t, a, "empresa"); len(es) != 1 || es[0].Acao != auditoriaapi.Criou {
		t.Fatalf("empresa do setup: %+v", es)
	}

	ana, _ := a.cadastrar(cadastroDaEmpresaA)
	var me respostaDoUsuario
	lerJSON(a.chamar(pedido{metodo: "GET", caminho: "/auth/me", token: ana.Token}), &me)

	// Cadastro público: a empresa e a gestora, sem usuário (ninguém logado).
	empresas := trilha.gravadosDe(t, a, "empresa")
	criada := empresas[len(empresas)-1]
	if criada.Modulo != "empresa" || criada.EntidadeID != ana.EmpresaID || criada.Empresa.String() != ana.EmpresaID ||
		criada.Acao != auditoriaapi.Criou || criada.Alteracoes["razaoSocial"].Depois != "Alfa Obras Ltda" ||
		criada.Alteracoes["situacao"].Depois != "ATIVA" || criada.Alteracoes["cnpj"].Depois != "114*********61" {
		t.Fatalf("empresa criada: %+v", criada)
	}
	gestora := trilha.gravadosDe(t, a, "usuario")
	if len(gestora) != 1 || gestora[0].Modulo != "identidadeacesso" || gestora[0].EntidadeID != me.ID ||
		gestora[0].Alteracoes["email"].Depois != "a***@gmail.com" || gestora[0].Alteracoes["senhaHash"].Depois != auditoriaapi.Omitido {
		t.Fatalf("gestora criada: %+v", gestora)
	}

	// Criar usuário: senha omitida, e-mail mascarado, sem os campos de controle nem os que não são da entidade do Java.
	bia := a.criarUsuarioPelaAPI(ana.Token, `{"nome":"Bia","email":"bia@alfa.com","senha":"senha-da-bia","acessos":["USUARIOS_EDITAR"]}`)
	usuarios := trilha.gravadosDe(t, a, "usuario")
	criado := usuarios[len(usuarios)-1]
	if criado.Acao != auditoriaapi.Criou || criado.EntidadeID != bia.ID || criado.Empresa.String() != ana.EmpresaID ||
		criado.UsuarioID.String() != me.ID || criado.Operador {
		t.Fatalf("usuário criado: %+v", criado)
	}
	conferirAlteracoes(t, "criar usuário", criado, map[string]auditoriaapi.Alteracao{
		"tipo":                   {Depois: "MEMBRO"},
		"nome":                   {Depois: "Bia"},
		"email":                  {Depois: "b***@alfa.com"},
		"senhaHash":              {Depois: auditoriaapi.Omitido},
		"acessos":                {Depois: "USUARIOS_EDITAR,USUARIOS_VISUALIZAR"},
		"situacao":               {Depois: "ATIVO"},
		"senhaProvisoria":        {Depois: false},
		"primeiroAcessoPendente": {Depois: false},
	})

	// Editar usuário: só o que mudou.
	if rec := a.chamar(pedido{metodo: "PUT", caminho: "/usuarios/" + bia.ID, token: ana.Token,
		corpo: `{"nome":"Bia Souza","acessos":["USUARIOS_EDITAR"],"versao":0}`}); rec.Code != 200 {
		t.Fatalf("editar: %d %s", rec.Code, rec.Body.String())
	}
	usuarios = trilha.gravadosDe(t, a, "usuario")
	editado := usuarios[len(usuarios)-1]
	if editado.Acao != auditoriaapi.Alterou || editado.EntidadeID != bia.ID {
		t.Fatalf("usuário editado: %+v", editado)
	}
	conferirAlteracoes(t, "editar usuário", editado, map[string]auditoriaapi.Alteracao{
		"nome": {Antes: "Bia", Depois: "Bia Souza"},
	})
	// Versão antiga: a transação não grava, e o registro também não.
	if rec := a.chamar(pedido{metodo: "PUT", caminho: "/usuarios/" + bia.ID, token: ana.Token,
		corpo: `{"nome":"Outra","acessos":["USUARIOS_EDITAR"],"versao":0}`}); rec.Code != 409 {
		t.Fatalf("versão antiga: %d %s", rec.Code, rec.Body.String())
	}
	if n := len(trilha.gravadosDe(t, a, "usuario")); n != len(usuarios) {
		t.Fatalf("registro da edição recusada gravado: %d", n)
	}

	// Login (último acesso) não entra na trilha; a troca de senha entra, com a senha omitida.
	tokBia, _ := a.entrar("bia@alfa.com", "senha-da-bia")
	if n := len(trilha.gravadosDe(t, a, "usuario")); n != len(usuarios) {
		t.Fatalf("login gravou na trilha: %d", n)
	}
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/auth/trocar-senha", token: tokBia.Token,
		corpo: `{"senhaAtual":"senha-da-bia","novaSenha":"senha-nova-da-bia"}`}); rec.Code != 200 {
		t.Fatalf("trocar senha: %d %s", rec.Code, rec.Body.String())
	}
	usuarios = trilha.gravadosDe(t, a, "usuario")
	trocou := usuarios[len(usuarios)-1]
	if trocou.UsuarioID.String() != bia.ID {
		t.Fatalf("troca de senha: %+v", trocou)
	}
	conferirAlteracoes(t, "trocar senha", trocou, map[string]auditoriaapi.Alteracao{
		"senhaHash": {Antes: auditoriaapi.Omitido, Depois: auditoriaapi.Omitido},
	})
	a.entrar("bia@alfa.com", "senha-nova-da-bia")

	// Editar empresa: o registro é da própria empresa, módulo empresa.
	if rec := a.chamar(pedido{metodo: "PUT", caminho: "/empresas/" + ana.EmpresaID, token: ana.Token,
		corpo: `{"razaoSocial":"Alfa Obras e Reformas Ltda","versao":0}`}); rec.Code != 200 {
		t.Fatalf("editar empresa: %d %s", rec.Code, rec.Body.String())
	}
	empresas = trilha.gravadosDe(t, a, "empresa")
	alterada := empresas[len(empresas)-1]
	if alterada.Modulo != "empresa" || alterada.Entidade != "empresa" || alterada.Acao != auditoriaapi.Alterou ||
		alterada.Empresa.String() != ana.EmpresaID || alterada.EntidadeID != ana.EmpresaID || alterada.UsuarioID.String() != me.ID {
		t.Fatalf("empresa editada: %+v", alterada)
	}
	conferirAlteracoes(t, "editar empresa", alterada, map[string]auditoriaapi.Alteracao{
		"razaoSocial": {Antes: "Alfa Obras Ltda", Depois: "Alfa Obras e Reformas Ltda"},
	})
}
