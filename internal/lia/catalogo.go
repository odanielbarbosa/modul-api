package lia

import (
	"context"
	"encoding/json"
	"sort"

	"github.com/odanielbarbosa/modul-api/internal/comum/catalogo"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// Ajuda é um tópico de ajuda que um módulo declara (no Java, o @Bean AjudaCognitiva). Caminho vazio = tópico sem
// tela; Acesso vazio = de todo membro.
type Ajuda struct {
	Modulo  string
	Codigo  string
	Titulo  string
	Caminho string
	Acesso  string
	Texto   string
}

// Acao é uma ação que a Lia pode propor (no Java, o @Bean AcaoCognitiva com o esquema do Command já resolvido).
type Acao struct {
	Codigo     string
	Modulo     string
	Acesso     string
	Descricao  string
	Instrucoes string
	// Esquema JSON dos campos (objeto com properties e required), como vai para o modelo.
	Esquema json.RawMessage
}

// campos são os campos de primeiro nível que a ação aceita.
func (a Acao) campos() map[string]bool {
	var e struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	_ = json.Unmarshal(a.Esquema, &e)
	campos := make(map[string]bool, len(e.Properties))
	for c := range e.Properties {
		campos[c] = true
	}
	return campos
}

// obrigatorios são os campos de primeiro nível obrigatórios (os que faltarem viram "faltando").
func (a Acao) obrigatorios() []string {
	var e struct {
		Required []string `json:"required"`
	}
	_ = json.Unmarshal(a.Esquema, &e)
	return e.Required
}

// ajudasOrdenadas: na ordem do código, para o prompt ficar estável (como o CatalogoDeAjuda do Java).
var ajudasOrdenadas = func() []Ajuda {
	lista := append([]Ajuda(nil), ajudas...)
	sort.SliceStable(lista, func(i, j int) bool { return lista[i].Codigo < lista[j].Codigo })
	return lista
}()

// Topico é um tópico de ajuda como vai para o modelo. Restrito: o usuário não tem o acesso da tela (o modelo só
// recebe o título e orienta a pedir ao administrador).
type Topico struct {
	Codigo   string
	Titulo   string
	Caminho  string
	Texto    string
	Restrito bool
}

// ehTela: só tópico com caminho e que o usuário pode abrir vira tela que o modelo pode apontar.
func (t Topico) ehTela() bool { return t.Caminho != "" && !t.Restrito }

// Tela do front que a resposta pode apontar (rótulo = título do tópico, caminho = rota).
type Tela struct {
	Codigo  string
	Rotulo  string
	Caminho string
}

// Contratavel é um módulo licenciável que a empresa ainda não tem: o modelo só sabe que existe.
type Contratavel struct {
	Codigo    string
	Nome      string
	Descricao string
}

// Repertorio é o que o modelo pode usar para responder a este usuário desta empresa: no modo ação (licença do
// LIA e LIA_VISUALIZAR), ajuda + as ações que ele pode propor; no modo ajuda, só ajuda, com as ações que
// ele poderia pedir em AcoesDaLicenca (para o modelo reconhecer o pedido e responder que é da licença).
type Repertorio struct {
	Licenciado     bool
	ModoAcao       bool
	Acoes          []Acao
	AcoesDaLicenca []Acao
	Topicos        []Topico
	Contrataveis   []Contratavel
	// Categorias ativas da empresa, para a Lia usar as que já existem; só quando ela pode lançar conta.
	Categorias []Categoria
	// Contexto é a conversa até aqui (conversa.go); vazio = pedido solto.
	Contexto Contexto
}

// Categoria do cadastro do Financeiro, como vai para o modelo. Tipo vazio = serve para receita e despesa.
type Categoria struct {
	Nome string `json:"nome"`
	Tipo string `json:"tipo,omitempty"`
}

// acaoRegistrarConta é a ação que usa as categorias da empresa.
const acaoRegistrarConta = "FINANCEIRO.REGISTRAR_CONTA"

// maximoDeCategorias no prompt (são poucas; o teto segura o tamanho do pedido).
const maximoDeCategorias = 150

func (r Repertorio) usaCategorias() bool {
	for _, a := range r.Acoes {
		if a.Codigo == acaoRegistrarConta {
			return true
		}
	}
	return false
}

// telas que o modelo pode apontar.
func (r Repertorio) telas() []Tela {
	var telas []Tela
	for _, t := range r.Topicos {
		if t.ehTela() {
			telas = append(telas, Tela{Codigo: t.Codigo, Rotulo: t.Titulo, Caminho: t.Caminho})
		}
	}
	return telas
}

func (r Repertorio) tela(codigo string) *Tela {
	if codigo == "" {
		return nil
	}
	for _, t := range r.telas() {
		if t.Codigo == codigo {
			return &t
		}
	}
	return nil
}

// AcessoDoModoAcao libera as ações do assistente (o admin da empresa recebe e concede).
const AcessoDoModoAcao = Codigo + "_VISUALIZAR"

func modoAcao(licenciado bool, acessos map[string]bool) bool {
	return licenciado && acessos[AcessoDoModoAcao]
}

// consulta guarda, durante uma requisição, o que já se perguntou às licenças (módulo ligado, empresa com acesso).
type consulta struct {
	ctx      context.Context
	l        Licencas
	empresa  tenant.EmpresaID
	ligado   map[string]bool
	liberado map[string]bool
}

func (m *Modulo) consulta(ctx context.Context, e tenant.EmpresaID) *consulta {
	return &consulta{ctx: ctx, l: m.licencas, empresa: e, ligado: map[string]bool{}, liberado: map[string]bool{}}
}

func (c *consulta) moduloLigado(codigo string) (bool, error) {
	if v, ok := c.ligado[codigo]; ok {
		return v, nil
	}
	v, err := c.l.ModuloLigado(c.ctx, codigo)
	if err != nil {
		return false, err
	}
	c.ligado[codigo] = v
	return v, nil
}

func (c *consulta) temLicenca(codigo string) (bool, error) {
	if v, ok := c.liberado[codigo]; ok {
		return v, nil
	}
	v, err := c.l.EmpresaTemAcessoAoModulo(c.ctx, c.empresa, codigo)
	if err != nil {
		return false, err
	}
	c.liberado[codigo] = v
	return v, nil
}

// existeELigado: o módulo está no catálogo e não está desligado.
func (c *consulta) existeELigado(codigo string) (catalogo.Modulo, bool, error) {
	modulo, ok := catalogo.Buscar(codigo)
	if !ok {
		return catalogo.Modulo{}, false, nil
	}
	ligado, err := c.moduloLigado(modulo.Codigo)
	return modulo, ligado, err
}

// licenciado: a empresa tem a licença da Lia (plano ou licença vigente).
func (c *consulta) licenciado() (bool, error) { return c.temLicenca(Codigo) }

// permitidas são as ações que este usuário desta empresa pode usar agora: o acesso da ação e o módulo disponível
// (no catálogo, ligado e, se licenciável, com acesso da empresa).
func (c *consulta) permitidas(acessos map[string]bool) ([]Acao, error) {
	lista := []Acao{}
	for _, a := range acoes {
		if !acessos[a.Acesso] {
			continue
		}
		modulo, ligado, err := c.existeELigado(a.Modulo)
		if err != nil {
			return nil, err
		}
		if !ligado {
			continue
		}
		if modulo.Licenciavel {
			ok, err := c.temLicenca(modulo.Codigo)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
		}
		lista = append(lista, a)
	}
	return lista, nil
}

// acoesDoStatus: as que o usuário pode pedir (só no modo ação; vazia no modo ajuda).
func (c *consulta) acoesDoStatus(acessos map[string]bool, licenciado bool) ([]Acao, error) {
	if !modoAcao(licenciado, acessos) {
		return []Acao{}, nil
	}
	return c.permitidas(acessos)
}

// topicos: ajuda dos módulos ligados e, se licenciáveis, com licença da empresa (os do próprio assistente sempre
// entram: ele se explica). Tópico cujo acesso o usuário não tem vai restrito (só o título).
func (c *consulta) topicos(acessos map[string]bool) ([]Topico, error) {
	lista := []Topico{}
	for _, a := range ajudasOrdenadas {
		modulo, ligado, err := c.existeELigado(a.Modulo)
		if err != nil {
			return nil, err
		}
		if !ligado {
			continue
		}
		if modulo.Licenciavel && modulo.Codigo != Codigo {
			ok, err := c.temLicenca(modulo.Codigo)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
		}
		restrito := a.Acesso != "" && !acessos[a.Acesso]
		texto := a.Texto
		if restrito {
			texto = ""
		}
		lista = append(lista, Topico{Codigo: a.Codigo, Titulo: a.Titulo, Caminho: a.Caminho, Texto: texto, Restrito: restrito})
	}
	return lista, nil
}

// contrataveis: os módulos de negócio ligados e licenciáveis que a empresa não tem, na ordem do código.
func (c *consulta) contrataveis() ([]Contratavel, error) {
	lista := []Contratavel{}
	for _, m := range catalogo.Modulos() {
		if m.Tipo != catalogo.Negocio || !m.Licenciavel {
			continue
		}
		ligado, err := c.moduloLigado(m.Codigo)
		if err != nil {
			return nil, err
		}
		if !ligado {
			continue
		}
		tem, err := c.temLicenca(m.Codigo)
		if err != nil {
			return nil, err
		}
		if !tem {
			lista = append(lista, Contratavel{Codigo: m.Codigo, Nome: m.Nome, Descricao: m.Descricao})
		}
	}
	return lista, nil
}

// repertorio decide o modo para quem pede e junta o que o modelo pode usar.
func (c *consulta) repertorio(acessos map[string]bool) (Repertorio, error) {
	licenciado, err := c.licenciado()
	if err != nil {
		return Repertorio{}, err
	}
	permitidas, err := c.permitidas(acessos)
	if err != nil {
		return Repertorio{}, err
	}
	topicos, err := c.topicos(acessos)
	if err != nil {
		return Repertorio{}, err
	}
	contrataveis, err := c.contrataveis()
	if err != nil {
		return Repertorio{}, err
	}
	r := Repertorio{Licenciado: licenciado, ModoAcao: modoAcao(licenciado, acessos), Topicos: topicos,
		Contrataveis: contrataveis, Acoes: []Acao{}, AcoesDaLicenca: []Acao{}}
	if r.ModoAcao {
		r.Acoes = permitidas
	} else {
		r.AcoesDaLicenca = permitidas
	}
	return r, nil
}
