// Package eventos tem os tipos de mensagem da fila que um módulo publica para outros reagirem (o EmpresaCriadaEvent
// e os ouvintes duráveis do Java). Quem publica põe a mensagem na mesma transação da gravação (fila.ItemDaTransacao);
// quem reage registra o tratador com fila.Tratar e aguenta ser chamado mais de uma vez.
package eventos

// EmpresaCriada avisa que uma empresa nova foi gravada (cadastro do teste grátis, empresa da conta no multiempresa,
// provisionamento pelo operador ou o setup). O Financeiro cadastra as categorias comuns.
const EmpresaCriada = "plataforma.empresa_criada"

// DadosDaEmpresaCriada são os dados da mensagem EmpresaCriada.
type DadosDaEmpresaCriada struct {
	EmpresaID string `json:"empresaId"`
}
