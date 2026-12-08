package arquivos

import (
	"context"
	"time"

	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
)

// EnviosSimultaneos é quantos uploads (comprovantes, anexos de contrato) a API processa ao mesmo tempo. Cada um fica
// inteiro na memória até ir para o S3 (até 10 MiB, quase o dobro enquanto o buffer cresce); com o container em 384 MiB,
// dezenas de envios juntos derrubariam a API para todas as empresas. Quatro somam uns 80 MiB no pior caso.
const EnviosSimultaneos = 4

// esperaPorVaga é quanto um envio espera uma vaga antes do 503: o bastante para uma fila curta de uso normal andar.
const esperaPorVaga = 10 * time.Second

var vagas = make(chan struct{}, EnviosSimultaneos)

// ErrEnviosOcupados diz que todas as vagas de upload seguiram ocupadas durante a espera (503, tente de novo em
// instantes).
var ErrEnviosOcupados = &erros.Erro{Tipo: erros.Indisponivel, Codigo: "COMUM.ENVIOS_OCUPADOS",
	Mensagem: "Muitos arquivos sendo enviados agora. Tente de novo em instantes.", TentarDeNovoEm: 5}

// ReservarEnvio pega uma vaga de upload antes de ler o arquivo; quem chama devolve com a função retornada (defer)
// depois de gravar. Sem vaga dentro da espera (ou com a requisição cancelada) → ErrEnviosOcupados.
func ReservarEnvio(ctx context.Context) (devolver func(), err error) {
	espera := time.NewTimer(esperaPorVaga)
	defer espera.Stop()
	select {
	case vagas <- struct{}{}:
		return func() { <-vagas }, nil
	case <-espera.C:
		return nil, ErrEnviosOcupados
	case <-ctx.Done():
		return nil, ErrEnviosOcupados
	}
}
