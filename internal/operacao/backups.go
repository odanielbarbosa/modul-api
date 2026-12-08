package operacao

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Backups (Backup, BackupController, PortaoDeBackupsFilter do Java) e deploys (Deploy, DeployNaSubida).

const (
	maximoDoCorpoDoBackup = 4096
	retencaoDeBackups     = 365
	// diasParaORestoreAtrasar: o teste de restore é semanal; mais que isto sem um com sucesso = atrasado.
	diasParaORestoreAtrasar = 8
)

type backup struct {
	PK           string `dynamodbav:"PK"`
	SK           string `dynamodbav:"SK"`
	GSI1PK       string `dynamodbav:"GSI1PK"`
	GSI1SK       string `dynamodbav:"GSI1SK"`
	ID           string `dynamodbav:"id"`
	Situacao     string `dynamodbav:"situacao"`
	Tipo         string `dynamodbav:"tipo"`
	Inicio       int64  `dynamodbav:"inicio"`
	Fim          int64  `dynamodbav:"fim"`
	TamanhoBytes int64  `dynamodbav:"tamanhoBytes"`
	Arquivo      string `dynamodbav:"arquivo,omitempty"`
	Destino      string `dynamodbav:"destino,omitempty"`
	Host         string `dynamodbav:"host,omitempty"`
	RecebidoEm   int64  `dynamodbav:"recebidoEm"`
	ExpiraEm     int64  `dynamodbav:"expiraEm"`
}

type respostaDeBackup struct {
	ID              string    `json:"id"`
	Situacao        string    `json:"situacao"`
	Inicio          *Instante `json:"inicio"`
	Fim             *Instante `json:"fim"`
	DuracaoSegundos int64     `json:"duracaoSegundos"`
	TamanhoBytes    int64     `json:"tamanhoBytes"`
	Arquivo         *string   `json:"arquivo"`
	Destino         *string   `json:"destino"`
	Host            *string   `json:"host"`
	RecebidoEm      *Instante `json:"recebidoEm"`
	Tipo            string    `json:"tipo"`
}

func nuloSeVazio(texto string) *string {
	if texto == "" {
		return nil
	}
	return &texto
}

func (b backup) resposta() respostaDeBackup {
	return respostaDeBackup{ID: b.ID, Situacao: b.Situacao, Inicio: instante(deMs(b.Inicio)), Fim: instante(deMs(b.Fim)),
		DuracaoSegundos: (b.Fim - b.Inicio) / 1000, TamanhoBytes: b.TamanhoBytes, Arquivo: nuloSeVazio(b.Arquivo),
		Destino: nuloSeVazio(b.Destino), Host: nuloSeVazio(b.Host), RecebidoEm: instante(deMs(b.RecebidoEm)),
		Tipo: b.Tipo}
}

// tipoDeBackup é o TipoDeBackup.de do Java: vazio = BACKUP.
func tipoDeBackup(texto string) (string, error) {
	switch strings.ToUpper(strings.TrimSpace(texto)) {
	case "", "BACKUP":
		return "BACKUP", nil
	case "RESTORE":
		return "RESTORE", nil
	}
	return "", dadosInvalidos("tipo deve ser backup ou restore")
}

// tokenDeBackupConfere compara em tempo constante (pelos hashes, para não vazar o tamanho).
func (m *Modulo) tokenDeBackupConfere(token string) bool {
	esperado := sha256.Sum256([]byte(m.cfg.TokenDeBackup))
	recebido := sha256.Sum256([]byte(token))
	return token != "" && subtle.ConstantTimeCompare(esperado[:], recebido[:]) == 1
}

func recusarBackup(w http.ResponseWriter, status int, titulo, detalhe, codigo string) {
	p := erros.PorStatus(status, titulo, detalhe, rotaBackups)
	p.Codigo = codigo
	web.Problema(w, p)
}

type pedidoDeBackup struct {
	Status       string  `json:"status" validate:"naovazio,max=10" msg:"naovazio:status é obrigatório (ok ou falha)|max:status: no máximo 10 caracteres"`
	Inicio       *string `json:"inicio" validate:"required" msg:"required:inicio é obrigatório"`
	Fim          *string `json:"fim" validate:"required" msg:"required:fim é obrigatório"`
	TamanhoBytes *int64  `json:"tamanho_bytes" validate:"required,gte=0" msg:"required:tamanho_bytes é obrigatório|gte:tamanho_bytes não pode ser negativo"`
	Arquivo      string  `json:"arquivo" validate:"max=500" msg:"max:arquivo: no máximo 500 caracteres"`
	Destino      string  `json:"destino" validate:"max=300" msg:"max:destino: no máximo 300 caracteres"`
	Host         string  `json:"host" validate:"max=255" msg:"max:host: no máximo 255 caracteres"`
	Tipo         string  `json:"tipo" validate:"max=10" msg:"max:tipo: no máximo 10 caracteres"`
}

// registrarBackup é o POST /operacao/backups do backup.sh: o portão (limite por IP, token, tamanho) antes de ler.
func (m *Modulo) registrarBackup(w http.ResponseWriter, r *http.Request) error {
	if err := m.limites.Consumir(r.Context(), "publico:"+web.IPDoCliente(r), 10, 10*time.Minute); err != nil {
		return err
	}
	if m.cfg.TokenDeBackup == "" {
		recusarBackup(w, http.StatusNotFound, "Não encontrado", "Endpoint de backups desligado.",
			"OPERACAO.BACKUPS_DESLIGADO")
		return nil
	}
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") || !m.tokenDeBackupConfere(token) {
		recusarBackup(w, http.StatusUnauthorized, "Não autenticado", "Token de backup ausente ou inválido.",
			"OPERACAO.TOKEN_INVALIDO")
		return nil
	}
	if r.ContentLength < 0 {
		recusarBackup(w, http.StatusLengthRequired, "Tamanho obrigatório", "Envie o Content-Length.",
			"COMUM.DADOS_INVALIDOS")
		return nil
	}
	if r.ContentLength > maximoDoCorpoDoBackup {
		recusarBackup(w, http.StatusRequestEntityTooLarge, "Corpo grande demais",
			"Corpo acima de "+itoa(maximoDoCorpoDoBackup)+" bytes.", "COMUM.CORPO_GRANDE_DEMAIS")
		return nil
	}
	corpo, ok := lerCorpoLimitado(w, r, maximoDoCorpoDoBackup)
	if !ok {
		return nil
	}
	var pedido pedidoDeBackup
	if err := lerJSONDe(corpo, &pedido); err != nil {
		return err
	}
	inicio, errInicio := time.Parse(time.RFC3339Nano, strings.TrimSpace(*pedido.Inicio))
	fim, errFim := time.Parse(time.RFC3339Nano, strings.TrimSpace(*pedido.Fim))
	if errInicio != nil || errFim != nil {
		return erros.Novo(erros.RequisicaoInvalida, "COMUM.REQUISICAO_INVALIDA",
			"O corpo da requisição não é um JSON válido.")
	}
	tipo, err := tipoDeBackup(pedido.Tipo)
	if err != nil {
		return err
	}
	situacao := strings.ToUpper(strings.TrimSpace(pedido.Status))
	if situacao != "OK" && situacao != "FALHA" {
		return dadosInvalidos("status do backup deve ser ok ou falha")
	}
	if fim.Before(inicio) {
		return dadosInvalidos("fim do backup antes do início")
	}
	agora := m.relogio.Agora()
	id := uuid.NewString()
	b := backup{PK: dynamo.Global("BACKUP", id), SK: "BACKUP", GSI1PK: dynamo.Global("BACKUPS"),
		GSI1SK: chaveDeInstante(fim) + "#" + id, ID: id, Situacao: situacao, Tipo: tipo, Inicio: ms(inicio),
		Fim: ms(fim), TamanhoBytes: *pedido.TamanhoBytes, Arquivo: strings.TrimSpace(pedido.Arquivo),
		Destino: strings.TrimSpace(pedido.Destino), Host: strings.TrimSpace(pedido.Host), RecebidoEm: ms(agora),
		ExpiraEm: expira(agora, retencaoDeBackups)}
	item, err := attributevalue.MarshalMap(b)
	if err != nil {
		return err
	}
	if _, err := m.c.Gravar(r.Context(), &dynamodb.PutItemInput{TableName: aws.String(m.tabela), Item: item}); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// backups lê todos (o histórico é pequeno: um por dia, um ano), do mais recente ao mais antigo pelo fim.
func (m *Modulo) backups(ctx context.Context) ([]backup, error) {
	itens, err := m.indice(ctx, dynamo.Global("BACKUPS"))
	if err != nil {
		return nil, err
	}
	var lista []backup
	if err := attributevalue.UnmarshalListOfMaps(itens, &lista); err != nil {
		return nil, err
	}
	for i, j := 0, len(lista)-1; i < j; i, j = i+1, j-1 {
		lista[i], lista[j] = lista[j], lista[i]
	}
	return lista, nil
}

func (m *Modulo) listarBackups(w http.ResponseWriter, r *http.Request) error {
	tipo, err := tipoDeBackup(r.URL.Query().Get("tipo"))
	if err != nil {
		return err
	}
	p, err := lerPaginacao(r.URL.Query(), "fim,desc", "fim", "inicio", "tamanhoBytes", "situacao")
	if err != nil {
		return err
	}
	todos, err := m.backups(r.Context())
	if err != nil {
		return err
	}
	var doTipo []backup
	for _, b := range todos {
		if b.Tipo == tipo {
			doTipo = append(doTipo, b)
		}
	}
	return web.JSON(w, http.StatusOK, paginar(doTipo, p, func(a, b backup, campo string) int {
		switch campo {
		case "inicio":
			return compararInt(a.Inicio, b.Inicio)
		case "tamanhoBytes":
			return compararInt(a.TamanhoBytes, b.TamanhoBytes)
		case "situacao":
			return strings.Compare(a.Situacao, b.Situacao)
		}
		return compararInt(a.Fim, b.Fim)
	}, func(a, b backup) int { return strings.Compare(a.ID, b.ID) }, backup.resposta))
}

// situacaoDosBackups resume para a visão geral e os alertas: o último backup, o último com sucesso, o último
// teste de restore e o último restore com sucesso.
type situacaoDosBackups struct {
	ultimo, ultimoOk, ultimoRestore, ultimoRestoreOk *backup
}

func (m *Modulo) situacaoDosBackups(ctx context.Context) (situacaoDosBackups, error) {
	todos, err := m.backups(ctx)
	if err != nil {
		return situacaoDosBackups{}, err
	}
	var sb situacaoDosBackups
	for i := range todos {
		b := &todos[i]
		if b.Tipo == "RESTORE" {
			if sb.ultimoRestore == nil {
				sb.ultimoRestore = b
			}
			if sb.ultimoRestoreOk == nil && b.Situacao == "OK" {
				sb.ultimoRestoreOk = b
			}
			continue
		}
		if sb.ultimo == nil {
			sb.ultimo = b
		}
		if sb.ultimoOk == nil && b.Situacao == "OK" {
			sb.ultimoOk = b
		}
	}
	return sb, nil
}

// backupAtrasado: mais de horas desde a referência (o fim do último backup com sucesso; sem nenhum, o primeiro
// deploy). Sem referência, não está atrasado.
func backupAtrasado(referencia, agora time.Time, horas int) bool {
	return !referencia.IsZero() && agora.After(referencia.Add(time.Duration(horas)*time.Hour))
}

// restoreAtrasado: só depois que algum teste foi relatado, e sem sucesso há mais de 8 dias (ou nunca).
func (sb situacaoDosBackups) restoreAtrasado(agora time.Time) bool {
	return sb.ultimoRestore != nil && (sb.ultimoRestoreOk == nil ||
		agora.After(deMs(sb.ultimoRestoreOk.Fim).Add(diasParaORestoreAtrasar*24*time.Hour)))
}

func (sb situacaoDosBackups) referencia(primeiroDeploy time.Time) time.Time {
	if sb.ultimoOk != nil {
		return deMs(sb.ultimoOk.Fim)
	}
	return primeiroDeploy
}

// ---------------------------------------------------------------------------------------------------------------
// Deploys

type deploy struct {
	PK         string `dynamodbav:"PK"`
	SK         string `dynamodbav:"SK"`
	GSI1PK     string `dynamodbav:"GSI1PK"`
	GSI1SK     string `dynamodbav:"GSI1SK"`
	ID         string `dynamodbav:"id"`
	Versao     string `dynamodbav:"versao"`
	Sha        string `dynamodbav:"sha"`
	IniciadoEm int64  `dynamodbav:"iniciadoEm"`
}

type respostaDeDeploy struct {
	ID           string    `json:"id"`
	Versao       string    `json:"versao"`
	Sha          string    `json:"sha"`
	ConstruidoEm *Instante `json:"construidoEm"`
	IniciadoEm   *Instante `json:"iniciadoEm"`
}

func (d deploy) resposta() respostaDeDeploy {
	return respostaDeDeploy{ID: d.ID, Versao: d.Versao, Sha: d.Sha, IniciadoEm: instante(deMs(d.IniciadoEm))}
}

// deploys em ordem de subida (o mais antigo primeiro).
func (m *Modulo) deploys(ctx context.Context) ([]deploy, error) {
	itens, err := m.indice(ctx, dynamo.Global("DEPLOYS"))
	if err != nil {
		return nil, err
	}
	var lista []deploy
	return lista, attributevalue.UnmarshalListOfMaps(itens, &lista)
}

// primeiroDeploy: desde quando o Console existe (referência do backup atrasado); zero sem nenhum.
func (m *Modulo) primeiroDeploy(ctx context.Context) (time.Time, error) {
	lista, err := m.deploys(ctx)
	if err != nil || len(lista) == 0 {
		return time.Time{}, err
	}
	return deMs(lista[0].IniciadoEm), nil
}

// registrarDeploy grava a versão que subiu, se diferente da do último deploy (o DeployNaSubida do Java). A versão do
// build e o SHA são os dois o MODUL_VERSAO (a imagem só recebe o SHA); sem hora do build.
func (m *Modulo) registrarDeploy(ctx context.Context) {
	lista, err := m.deploys(ctx)
	if err != nil {
		slog.WarnContext(ctx, "Console de Operação: não registrou o deploy", "erro", err.Error())
		return
	}
	versao := m.cfg.Versao
	if n := len(lista); n > 0 && lista[n-1].Versao == versao && lista[n-1].Sha == versao {
		return
	}
	agora := m.relogio.Agora()
	id := uuid.NewString()
	item, err := attributevalue.MarshalMap(deploy{PK: dynamo.Global("DEPLOY", id), SK: "DEPLOY",
		GSI1PK: dynamo.Global("DEPLOYS"), GSI1SK: chaveDeInstante(agora) + "#" + id, ID: id, Versao: versao, Sha: versao,
		IniciadoEm: ms(agora)})
	if err == nil {
		_, err = m.c.Gravar(ctx, &dynamodb.PutItemInput{TableName: aws.String(m.tabela), Item: item})
	}
	if err != nil {
		slog.WarnContext(ctx, "Console de Operação: não registrou o deploy", "erro", err.Error())
		return
	}
	slog.InfoContext(ctx, "Console de Operação: deploy registrado", "versao", versao, "sha", versao)
}

func (m *Modulo) listarDeploys(w http.ResponseWriter, r *http.Request) error {
	p, err := lerPaginacao(r.URL.Query(), "iniciadoEm,desc", "iniciadoEm", "versao")
	if err != nil {
		return err
	}
	lista, err := m.deploys(r.Context())
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, paginar(lista, p, func(a, b deploy, campo string) int {
		if campo == "versao" {
			return strings.Compare(a.Versao, b.Versao)
		}
		return compararInt(a.IniciadoEm, b.IniciadoEm)
	}, func(a, b deploy) int { return strings.Compare(a.ID, b.ID) }, deploy.resposta))
}
