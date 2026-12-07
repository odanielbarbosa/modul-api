package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/arquivos"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/plataforma"
)

// paralelas é quantas gravações vão ao mesmo tempo (o DynamoDB Local é um processo só: mais não ajuda).
const paralelas = 8

// conferirMarca recusa copiar por cima de um sistema que já foi inicializado no Go (/setup): os dados novos dele
// se misturariam com os copiados. A marca gravada por uma cópia anterior (origem "postgres") não impede.
func conferirMarca(ctx context.Context, c *dynamo.Cliente) error {
	out, err := c.API.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(c.Tabela(plataforma.Tabela.Nome)), Key: plataforma.ChaveDaMarcaDoSistema(),
		ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return err
	}
	if out.Item != nil && atributo(out.Item, "origem") != plataforma.OrigemDaMarcaMigrada {
		return errors.New("o DynamoDB já foi inicializado pelo /setup do Go (marca SISTEMA / META sem origem " +
			"\"postgres\"): a cópia só roda em tabelas vazias ou já copiadas")
	}
	return nil
}

// gravar grava os itens com Put (sem condição): o mesmo item de novo fica igual.
func gravar(ctx context.Context, c *dynamo.Cliente, itens []itemPlanejado) error {
	ctx, cancelar := context.WithCancel(ctx)
	defer cancelar()
	fila := make(chan itemPlanejado)
	var (
		mu       sync.Mutex
		primeiro error
		wg       sync.WaitGroup
	)
	for range paralelas {
		wg.Go(func() {
			for i := range fila {
				if err := gravarUm(ctx, c, i); err != nil {
					mu.Lock()
					if primeiro == nil {
						primeiro = err
						cancelar()
					}
					mu.Unlock()
				}
			}
		})
	}
	for _, i := range itens {
		if ctx.Err() != nil {
			break
		}
		fila <- i
	}
	close(fila)
	wg.Wait()
	if primeiro != nil {
		return primeiro
	}
	return ctx.Err()
}

func gravarUm(ctx context.Context, c *dynamo.Cliente, i itemPlanejado) error {
	for espera := 100 * time.Millisecond; ; espera *= 2 {
		_, err := c.Gravar(ctx, &dynamodb.PutItemInput{TableName: aws.String(c.Tabela(i.tabela)), Item: i.item})
		if err == nil {
			return nil
		}
		if !dynamo.Temporaria(err) || espera > 10*time.Second {
			return fmt.Errorf("gravar %s / %s na tabela %s: %w", atributo(i.item, dynamo.PK), atributo(i.item, dynamo.SK), i.tabela, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(espera):
		}
	}
}

// lerDeVolta lê do DynamoDB o que a conferência compara: a partição inteira de cada empresa nas tabelas dos módulos
// copiados (o que estiver lá a mais também aparece) e, pela chave, os itens globais planejados.
func lerDeVolta(ctx context.Context, c *dynamo.Cliente, p *plano) ([]itemPlanejado, error) {
	var lidos []itemPlanejado
	for _, tabela := range p.o.Modulos {
		for _, e := range p.empresas {
			in := &dynamodb.QueryInput{
				TableName:                 aws.String(c.Tabela(tabela)),
				KeyConditionExpression:    aws.String("PK = :pk"),
				ExpressionAttributeValues: map[string]types.AttributeValue{":pk": &types.AttributeValueMemberS{Value: dynamo.DaEmpresa(tenantDe(e))}},
				ConsistentRead:            aws.Bool(true),
			}
			for {
				out, err := c.API.Query(ctx, in)
				if err != nil {
					return nil, err
				}
				for _, item := range out.Items {
					lidos = append(lidos, itemPlanejado{tabela: tabela, empresa: e, item: item})
				}
				if len(out.LastEvaluatedKey) == 0 {
					break
				}
				in.ExclusiveStartKey = out.LastEvaluatedKey
			}
		}
	}
	// Globais: pela chave (BatchGetItem, até 100 por vez), guardando a empresa dona de cada uma.
	type dono struct {
		tabela, empresa string
	}
	donos := map[string]dono{}
	chaves := map[string][]map[string]types.AttributeValue{}
	for _, i := range p.itens {
		if !i.global {
			continue
		}
		k := i.tabela + "|" + atributo(i.item, dynamo.PK) + "|" + atributo(i.item, dynamo.SK)
		if _, visto := donos[k]; visto {
			continue
		}
		donos[k] = dono{i.tabela, i.empresa}
		chaves[i.tabela] = append(chaves[i.tabela], map[string]types.AttributeValue{
			dynamo.PK: i.item[dynamo.PK], dynamo.SK: i.item[dynamo.SK],
		})
	}
	for tabela, todas := range chaves {
		nome := c.Tabela(tabela)
		for de := 0; de < len(todas); de += 100 {
			pedido := map[string]types.KeysAndAttributes{nome: {Keys: todas[de:min(de+100, len(todas))], ConsistentRead: aws.Bool(true)}}
			for tentativa := 0; len(pedido) > 0; tentativa++ {
				if tentativa > 10 {
					return nil, errors.New("leitura dos itens globais não terminou (UnprocessedKeys)")
				}
				out, err := c.API.BatchGetItem(ctx, &dynamodb.BatchGetItemInput{RequestItems: pedido})
				if err != nil {
					return nil, err
				}
				for _, item := range out.Responses[nome] {
					d := donos[tabela+"|"+atributo(item, dynamo.PK)+"|"+atributo(item, dynamo.SK)]
					lidos = append(lidos, itemPlanejado{tabela: d.tabela, empresa: d.empresa, global: true, item: item})
				}
				pedido = out.UnprocessedKeys
				if len(pedido) > 0 {
					time.Sleep(time.Duration(tentativa+1) * 100 * time.Millisecond)
				}
			}
		}
	}
	return lidos, nil
}

// ---------------------------------------------------------------------------------------------------------------
// Arquivos

// lerDoDisco lê o arquivo do Java (<pasta>/<empresa>/<modulo>/<id>) e confere o tamanho e o SHA-256 guardados no
// banco.
func lerDoDisco(pasta string, a arquivoPlanejado) ([]byte, error) {
	conteudo, err := os.ReadFile(filepath.Join(pasta, a.empresa, a.pasta, a.id)) //nolint:gosec // G304: a pasta é a do Java e os ids vêm do banco
	if err != nil {
		return nil, err
	}
	if int64(len(conteudo)) != a.tamanho {
		return nil, fmt.Errorf("tamanho %d, o banco diz %d", len(conteudo), a.tamanho)
	}
	if hash := sha256Hex(conteudo); !strings.EqualFold(hash, a.sha256) {
		return nil, fmt.Errorf("SHA-256 %s, o banco diz %s", hash, a.sha256)
	}
	return conteudo, nil
}

func sha256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// copiarArquivos lê cada arquivo do disco, confere e (fora do modo seco) grava no S3 no mesmo caminho. Devolve,
// por módulo e empresa, quantos ficaram conferidos (no seco, no disco; senão, relidos do S3 com o mesmo SHA-256).
func copiarArquivos(ctx context.Context, p *plano, s3 arquivos.Arquivos) map[[2]string]int64 {
	ok := map[[2]string]int64{}
	if len(p.arquivos) == 0 {
		return ok
	}
	if p.o.PastaDosArquivos == "" {
		p.divergencia("arquivos: %d comprovante(s)/anexo(s) no banco e a pasta do Java não foi informada (--arquivos ou MODUL_ARQUIVOS_DIR)", len(p.arquivos))
		return ok
	}
	for _, a := range p.arquivos {
		conteudo, err := lerDoDisco(p.o.PastaDosArquivos, a)
		if err != nil {
			p.divergencia("arquivos: %s/%s/%s: %v", a.empresa, a.pasta, a.id, err)
			continue
		}
		if s3 != nil {
			if err := conferirNoS3(ctx, s3, a, conteudo); err != nil {
				p.divergencia("arquivos: %s/%s/%s no S3: %v", a.empresa, a.pasta, a.id, err)
				continue
			}
		}
		ok[[2]string{a.modulo, a.empresa}]++
	}
	return ok
}

func conferirNoS3(ctx context.Context, s3 arquivos.Arquivos, a arquivoPlanejado, conteudo []byte) error {
	e := tenantDe(a.empresa)
	if err := s3.Gravar(ctx, e, a.pasta, a.id, conteudo, a.tipo); err != nil {
		return err
	}
	r, err := s3.Abrir(ctx, e, a.pasta, a.id)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	lido, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	if sha256Hex(lido) != sha256Hex(conteudo) {
		return errors.New("o conteúdo relido não bate")
	}
	return nil
}
