package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"golang.org/x/crypto/bcrypt"

	"github.com/odanielbarbosa/modul-api/internal/comum/arquivostest"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamotest"
)

// Dados de duas empresas, como o Java os deixa no Postgres.
const (
	empresaA = "11111111-1111-4111-8111-111111111111"
	empresaB = "22222222-2222-4222-8222-222222222222"

	operador = "a0000000-0000-4000-8000-000000000001"
	ana      = "a0000000-0000-4000-8000-000000000002" // gestora da empresa A
	bruno    = "a0000000-0000-4000-8000-000000000003" // membro da empresa B

	material    = "c0000000-0000-4000-8000-000000000001"
	vendas      = "c0000000-0000-4000-8000-000000000002"
	materialB   = "c0000000-0000-4000-8000-000000000003"
	fornecedor  = "d0000000-0000-4000-8000-000000000001"
	obraA       = "e0000000-0000-4000-8000-000000000001"
	obraB       = "e0000000-0000-4000-8000-000000000002"
	parcelasP1  = "f0000000-0000-4000-8000-000000000001"
	recorrente  = "f0000000-0000-4000-8000-000000000002"
	contratoK1  = "b0000000-0000-4000-8000-000000000001"
	comprovante = "b0000000-0000-4000-8000-000000000002"
	anexoK1     = "b0000000-0000-4000-8000-000000000003"
	leadA       = "b0000000-0000-4000-8000-000000000004"

	senhaOriginal   = "Senha-Original-1"
	tokenDoConvite  = "token-do-convite-da-alfa"
	conteudoRecibo  = "recibo do cimento (PNG de mentira)"
	conteudoDoPDF   = "%PDF-1.4 contrato de locação"
	cnpjA, cnpjB    = "11222333000181", "44555666000199"
	planoBasico     = "90000000-0000-4000-8000-000000000001"
	contratoLicenca = "90000000-0000-4000-8000-000000000002"
)

func lanc(n int) string { return fmt.Sprintf("10000000-0000-4000-8000-%012d", n) }

func hashHex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func popular(t *testing.T, url, pasta string) {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(senhaOriginal), 10)
	if err != nil {
		t.Fatal(err)
	}
	acessosA := "MINHA_EMPRESA_VISUALIZAR,MINHA_EMPRESA_EDITAR,USUARIOS_VISUALIZAR,USUARIOS_EDITAR," +
		"GESTAO_FINANCEIRA_VISUALIZAR,GESTAO_FINANCEIRA_EDITAR,CONTRATOS_VISUALIZAR,CONTRATOS_EDITAR,LEADS_VISUALIZAR,LEADS_EDITAR"
	sql := strings.NewReplacer(
		"{A}", empresaA, "{B}", empresaB, "{OP}", operador, "{ANA}", ana, "{BRUNO}", bruno, "{HASH}", string(hash),
		"{ACESSOS_A}", acessosA, "{MAT}", material, "{VENDAS}", vendas, "{MATB}", materialB, "{FORN}", fornecedor,
		"{OBRA}", obraA, "{OBRAB}", obraB, "{P1}", parcelasP1, "{REC}", recorrente, "{K1}", contratoK1, "{LEAD}", leadA,
		"{AX}", comprovante, "{KX}", anexoK1, "{CONVITE}", hashHex(tokenDoConvite),
		"{SHA_RECIBO}", hashHex(conteudoRecibo), "{SHA_PDF}", hashHex(conteudoDoPDF),
		"{TAM_RECIBO}", fmt.Sprint(len(conteudoRecibo)), "{TAM_PDF}", fmt.Sprint(len(conteudoDoPDF)),
		"{CNPJA}", cnpjA, "{CNPJB}", cnpjB, "{PLANO}", planoBasico, "{CL}", contratoLicenca,
		"{L1}", lanc(1), "{L2}", lanc(2), "{L3}", lanc(3), "{L4}", lanc(4), "{L5}", lanc(5), "{L6}", lanc(6), "{LB}", lanc(7),
	).Replace(`
INSERT INTO empresa.empresa (id, razao_social, nome_fantasia, cnpj, situacao, criada_em, dominio, versao, termos_versao, termos_aceitos_em)
VALUES ('{A}', 'Construtora Alfa Ltda', 'Alfa', '{CNPJA}', 'ATIVA', '2026-11-21 10:00:00.123456-03', 'alfa.com.br', 3, '2026-11', '2026-11-21 10:00:00-03'),
       ('{B}', 'Beta Reformas ME', NULL, '{CNPJB}', 'ATIVA', '2026-11-25 09:00:00-03', 'beta.com.br', 0, NULL, NULL);

INSERT INTO identidadeacesso.usuario (id, empresa_id, tipo, nome, email, senha_hash, acessos, situacao, criado_em, versao, email_confirmado_em)
VALUES ('{OP}', NULL, 'OPERADOR', 'Operador', 'operador@modul.com.br', '{HASH}',
        'EMPRESAS_VISUALIZAR,EMPRESAS_EDITAR,LICENCAS_VISUALIZAR,LICENCAS_EDITAR,USUARIOS_VISUALIZAR,USUARIOS_EDITAR', 'ATIVO', '2026-11-21 10:00:00-03', 2, '2026-11-21 10:00:00-03'),
       ('{ANA}', '{A}', 'MEMBRO', 'Ana Souza', 'ana@alfa.com.br', '{HASH}', '{ACESSOS_A}', 'ATIVO', '2026-11-21 11:00:00-03', 5, '2026-11-21 11:00:00-03'),
       ('{BRUNO}', '{B}', 'MEMBRO', 'Bruno Lima', 'bruno@beta.com.br', '{HASH}', '{ACESSOS_A}', 'ATIVO', '2026-11-25 10:00:00-03', 0, NULL);

INSERT INTO identidadeacesso.convite (id, empresa_id, token_hash, criado_por, criado_em, ativo)
VALUES (gen_random_uuid(), '{A}', '{CONVITE}', '{ANA}', '2026-12-01 08:00:00-03', true),
       (gen_random_uuid(), '{A}', repeat('0', 64), '{ANA}', '2026-11-30 08:00:00-03', false);
INSERT INTO identidadeacesso.pedido_de_acesso (id, empresa_id, nome, email, via_google, situacao, criado_em, decidido_por, decidido_em)
VALUES (gen_random_uuid(), '{A}', 'Carla', 'carla@gmail.com', false, 'PENDENTE', '2026-12-02 08:00:00-03', NULL, NULL),
       (gen_random_uuid(), '{B}', 'Davi', 'davi@gmail.com', true, 'RECUSADO', '2026-01-01 08:00:00-03', '{BRUNO}', '2026-01-02 08:00:00-03');
INSERT INTO identidadeacesso.sessao (id, familia, usuario_id, empresa_id, token_hash, criada_em, expira_em)
VALUES (gen_random_uuid(), gen_random_uuid(), '{ANA}', '{A}', repeat('a', 64), now(), now() + interval '1 hour');

INSERT INTO contratolicenca.plano (id, codigo, nome, modulos, ativo, padrao, criado_em, limite_usuarios, pedidos_lia_mes)
VALUES ('{PLANO}', 'BASICO', 'Básico', 'GESTAO_FINANCEIRA,CONTRATOS', true, false, '2026-11-21 10:00:00-03', 5, 100);
INSERT INTO contratolicenca.plano_empresa (empresa_id, plano_id, atribuido_em) VALUES ('{B}', '{PLANO}', '2026-11-25 09:00:00-03');
INSERT INTO contratolicenca.contrato (id, empresa_id, status, inicio_vigencia, fim_vigencia, criado_em)
VALUES ('{CL}', '{A}', 'ATIVO', '2026-11-21', NULL, '2026-11-21 10:00:00-03');
INSERT INTO contratolicenca.licenca (id, empresa_id, contrato_id, modulo, status, validade, criada_em)
VALUES (gen_random_uuid(), '{A}', '{CL}', 'GESTAO_FINANCEIRA', 'ATIVA', NULL, '2026-11-21 10:00:00-03'),
       (gen_random_uuid(), '{A}', NULL, 'GESTAO_FINANCEIRA', 'ATIVA', '2026-01-31', '2026-11-30 10:00:00-03'),
       (gen_random_uuid(), '{A}', '{CL}', 'CONTRATOS', 'ATIVA', NULL, '2026-11-21 10:00:00-03'),
       (gen_random_uuid(), '{A}', '{CL}', 'LEADS', 'ATIVA', NULL, '2026-11-21 10:00:00-03');
INSERT INTO contratolicenca.modulo_desligado (codigo, desligado_em, desligado_por) VALUES ('MERCADO_SOLIDARIO', '2026-11-23 10:00:00-03', '{OP}');

INSERT INTO gestaofinanceira.categoria (id, empresa_id, nome, tipo, criado_em, versao)
VALUES ('{MAT}', '{A}', 'Material', 'DESPESA', '2026-11-29 12:00:00-03', 1),
       ('{VENDAS}', '{A}', 'Vendas', 'RECEITA', '2026-11-29 12:00:00-03', 0),
       ('{MATB}', '{B}', 'Material', 'DESPESA', '2026-11-29 12:00:00-03', 0);
INSERT INTO gestaofinanceira.contraparte (id, empresa_id, nome, tipo, documento, email, criado_em)
VALUES ('{FORN}', '{A}', 'Pedreira Boa Vista', 'FORNECEDOR', '12345678000195', 'vendas@pedreira.com.br', '2026-11-29 12:00:00-03');
INSERT INTO gestaofinanceira.obra (id, empresa_id, nome, cliente, situacao, valor_contratado, tipo, criado_em, data_inicio)
VALUES ('{OBRA}', '{A}', 'Obra Centro', 'Prefeitura', 'EM_ANDAMENTO', 100000.00, 'OBRA', '2026-11-26 14:00:00-03', '2026-11-01'),
       ('{OBRAB}', '{B}', 'Obra Beta', NULL, 'EM_ANDAMENTO', NULL, 'OBRA', '2026-11-26 14:00:00-03', NULL);
INSERT INTO gestaofinanceira.orcamento_item (id, empresa_id, obra_id, categoria, valor, criado_em, atualizado_em)
VALUES (gen_random_uuid(), '{A}', '{OBRA}', 'Material', 50000.00, '2026-11-27 10:00:00-03', '2026-11-28 10:00:00-03');
INSERT INTO gestaofinanceira.lancamento_recorrente (id, empresa_id, tipo, valor, descricao, categoria, periodicidade, data_base, vigencia_inicio, ativo, criado_em)
VALUES ('{REC}', '{A}', 'DESPESA', 800.00, 'Aluguel do escritório', 'Material', 'MENSAL', '2026-12-05', '2026-12-05', true, '2026-12-01 10:00:00-03');
INSERT INTO gestaofinanceira.lancamento (id, empresa_id, numero, tipo, valor, descricao, categoria, situacao, data_vencimento, data_pagamento, criado_em, obra_id, contraparte_id, parcelamento_id, parcela, parcelas, contrato_id, versao)
VALUES ('{L1}', '{A}', 1, 'DESPESA', 1500.50, 'Cimento', 'material', 'PAGO', '2026-11-10', '2026-11-10', '2026-11-10 09:00:00-03', '{OBRA}', '{FORN}', NULL, NULL, NULL, NULL, 2),
       ('{L2}', '{A}', 2, 'DESPESA', 1000.00, 'Areia (1/2)', 'Material', 'PENDENTE', '2026-12-20', NULL, '2026-11-11 09:00:00-03', '{OBRA}', NULL, '{P1}', 1, 2, NULL, 0),
       ('{L3}', '{A}', 3, 'DESPESA', 1000.00, 'Areia (2/2)', 'Material', 'PENDENTE', '2027-01-20', NULL, '2026-11-11 09:00:00-03', '{OBRA}', NULL, '{P1}', 2, 2, NULL, 0),
       ('{L4}', '{A}', 4, 'RECEITA', 5000.00, 'Medição 1', 'Vendas', 'PAGO', '2026-11-30', '2026-11-30', '2026-11-12 09:00:00-03', '{OBRA}', NULL, NULL, NULL, NULL, NULL, 1),
       ('{L5}', '{A}', 5, 'DESPESA', 300.00, 'Brita cancelada', 'Material', 'CANCELADO', '2026-11-15', NULL, '2026-11-13 09:00:00-03', '{OBRA}', '{FORN}', NULL, NULL, NULL, NULL, 1),
       ('{L6}', '{A}', 6, 'DESPESA', 1200.00, 'Locação de andaimes', 'Ferramentas', 'PENDENTE', '2026-12-10', NULL, '2026-11-29 13:00:00-03', NULL, '{FORN}', NULL, NULL, NULL, '{K1}', 0),
       ('{LB}', '{B}', 1, 'DESPESA', 999.99, 'Tinta', 'Material', 'PENDENTE', '2026-12-15', NULL, '2026-11-26 15:00:00-03', '{OBRAB}', NULL, NULL, NULL, NULL, NULL, 0);
INSERT INTO gestaofinanceira.anexo (id, empresa_id, lancamento_id, nome_arquivo, tipo_conteudo, tamanho, sha256, criado_em)
VALUES ('{AX}', '{A}', '{L1}', 'recibo.png', 'image/png', {TAM_RECIBO}, '{SHA_RECIBO}', '2026-11-10 10:00:00-03');
INSERT INTO gestaofinanceira.aviso_de_vencimento (id, empresa_id, usuario_id, receber_por_email, dias_de_antecedencia, criado_em)
VALUES (gen_random_uuid(), '{A}', '{ANA}', true, 5, '2026-11-29 12:00:00-03');
INSERT INTO shared.sequencia (empresa_id, nome, valor) VALUES ('{A}', 'gestaofinanceira.lancamento', 6), ('{B}', 'gestaofinanceira.lancamento', 1),
       ('{A}', 'contratos.contrato', 1)
ON CONFLICT (empresa_id, nome) DO UPDATE SET valor = EXCLUDED.valor;

INSERT INTO contratos.contrato (id, empresa_id, numero, tipo, titulo, parte_nome, parte_documento, valor, periodicidade, data_inicio, data_fim, indice_de_reajuste, dias_de_aviso, obra_id, criado_em, versao, ultimo_reajuste_em)
VALUES ('{K1}', '{A}', 1, 'FORNECEDOR', 'Locação de andaimes', 'Andaimes SA', '98765432000198', 1200.00, 'MENSAL', '2026-10-01', '2027-09-30', 'IPCA', 30, '{OBRA}', '2026-10-01 09:00:00-03', 3, '2026-11-01');
INSERT INTO contratos.alteracao (id, empresa_id, contrato_id, tipo, data, descricao, valor_anterior, valor_novo, percentual, usuario_id, usuario_nome, criado_em)
VALUES (gen_random_uuid(), '{A}', '{K1}', 'REAJUSTE', '2026-11-01', 'Reajuste de 4,91% (IPCA)', 1143.85, 1200.00, 4.9100, '{ANA}', 'Ana Souza', '2026-11-01 09:30:00.987654-03');
INSERT INTO contratos.anexo (id, empresa_id, contrato_id, nome_arquivo, tamanho, sha256, criado_em)
VALUES ('{KX}', '{A}', '{K1}', 'contrato.pdf', {TAM_PDF}, '{SHA_PDF}', '2026-10-01 09:10:00-03');

INSERT INTO cognitivo.uso (empresa_id, dia, pedidos, tokens, tokens_entrada, tokens_saida)
VALUES ('{A}', '2026-12-01', 3, 1000, 600, 400), ('{A}', '2026-11-20', 1, 500, 0, 0);
INSERT INTO cognitivo.franquia_mes (empresa_id, mes, usados) VALUES ('{A}', '2026-12-01', 3);
INSERT INTO cognitivo.pacote (id, empresa_id, quantidade, restante, valido_ate, valor, cortesia, observacao, lancado_por, criado_em)
VALUES (gen_random_uuid(), '{A}', 100, 90, '2027-06-30', 49.90, false, 'Pacote de dezembro', 'Operador', '2026-12-01 10:00:00-03');

INSERT INTO leads.lead (id, empresa_id, cnpj, razao_social, nome_fantasia, cnae_codigo, cnae_descricao, municipio, municipio_ibge, uf, telefone, email, porte, data_abertura, ativa, etapa, anotacoes, proximo_contato, criado_em, versao, instagram, whatsapp)
VALUES ('{LEAD}', '{A}', '11444777000161', 'PADARIA BOM PAO LTDA', 'Bom Pão', '1091102', 'Padaria e confeitaria', 'BLUMENAU', 4202404, 'SC', '(47) 3333-4444', 'contato@bompao.com.br', 'MICRO EMPRESA', '2015-03-10', true, 'INTERESSADO', 'Ligar de manhã', '2026-12-05', '2026-11-26 10:00:00-03', 2, 'bompao', '5547999998888'),
       (gen_random_uuid(), '{B}', '11444777000161', 'PADARIA BOM PAO LTDA', NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, false, 'NOVO', NULL, NULL, '2026-11-27 10:00:00-03', 0, NULL, NULL);
INSERT INTO leads.interacao (id, empresa_id, lead_id, tipo, data_hora, texto, autor_id, autor_nome, criado_em)
VALUES (gen_random_uuid(), '{A}', '{LEAD}', 'LIGACAO', '2026-11-28 14:30:00.123456-03', 'Pediu proposta', '{ANA}', 'Ana Souza', '2026-11-28 14:31:00-03');
INSERT INTO leads.uso_da_busca (empresa_id, dia, buscas) VALUES ('{A}', '2026-11-28', 4);
`)
	executarSQL(t, url, sql)
	gravarNoDisco(t, filepath.Join(pasta, empresaA, "gestaofinanceira", comprovante), conteudoRecibo)
	gravarNoDisco(t, filepath.Join(pasta, empresaA, "contratos", anexoK1), conteudoDoPDF)
}

func gravarNoDisco(t *testing.T, caminho, conteudo string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(caminho), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(caminho, []byte(conteudo), 0o600); err != nil {
		t.Fatal(err)
	}
}

// contarItens conta os itens de cada tabela, menos as sessões que os logins pela API criam (SESSAO#, FAMILIA#).
func contarItens(t *testing.T, c *dynamo.Cliente) map[string]int {
	t.Helper()
	contas := map[string]int{}
	for _, d := range Tabelas {
		p := dynamodb.NewScanPaginator(c.API, &dynamodb.ScanInput{
			TableName:                aws.String(c.Tabela(d.Nome)),
			Select:                   "COUNT",
			FilterExpression:         aws.String("NOT begins_with(#pk, :sessao) AND NOT begins_with(#pk, :familia) AND NOT begins_with(#pk, :mfa)"),
			ExpressionAttributeNames: map[string]string{"#pk": dynamo.PK},
			ExpressionAttributeValues: map[string]types.AttributeValue{
				":sessao": &types.AttributeValueMemberS{Value: "SESSAO#"}, ":familia": &types.AttributeValueMemberS{Value: "FAMILIA#"},
				// o MFA que o login do operador pela API cadastra
				":mfa": &types.AttributeValueMemberS{Value: "MFA"},
			},
		})
		for p.HasMorePages() {
			out, err := p.NextPage(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			contas[d.Nome] += int(out.Count)
		}
	}
	return contas
}

func TestCopiaDuasEmpresasEConfereNaAPI(t *testing.T) {
	dono, leitura := bancoDoJava(t)
	pasta := t.TempDir()
	popular(t, dono, pasta)
	c := dynamotest.Cliente(t, Tabelas...)
	arqs := arquivostest.Cliente(t)
	ctx := context.Background()
	o := Opcoes{URLDoPostgres: leitura, PastaDosArquivos: pasta}

	// Seco: lê, monta e confere, sem gravar nada.
	seco := o
	seco.Seco = true
	r, err := Migrar(ctx, seco, Destino{})
	if err != nil {
		t.Fatal(err)
	}
	if !r.OK() {
		t.Fatalf("seco com divergências:\n%s", imprimir(r))
	}
	for tabela, n := range contarItens(t, c) {
		if n != 0 {
			t.Fatalf("o modo seco gravou %d itens em %s", n, tabela)
		}
	}

	// A cópia de verdade.
	r, err = Migrar(ctx, o, Destino{Dynamo: c, Arquivos: arqs})
	if err != nil {
		t.Fatal(err)
	}
	relatorio := imprimir(r)
	t.Log("\n" + relatorio)
	if !r.OK() {
		t.Fatalf("cópia com divergências:\n%s", relatorio)
	}
	for _, aviso := range []string{`categoria "Ferramentas"`, "1 licença(s) a mais", "1 pedido(s) de acesso decididos",
		"1 dia(s) de uso só com o total"} {
		if !strings.Contains(relatorio, aviso) {
			t.Errorf("faltou o aviso %q no relatório", aviso)
		}
	}
	antes := contarItens(t, c)

	api := novaAPI(t, c, arqs)
	conferirPelaAPI(t, api)

	// De novo: nada duplica (Put dos mesmos itens) e a conferência continua limpa.
	r, err = Migrar(ctx, o, Destino{Dynamo: c, Arquivos: arqs})
	if err != nil {
		t.Fatal(err)
	}
	if !r.OK() {
		t.Fatalf("segunda cópia com divergências:\n%s", imprimir(r))
	}
	depois := contarItens(t, c)
	for _, d := range Tabelas {
		if d.Nome == "comum" {
			continue // a fila e a idempotência das chamadas à API acima
		}
		if antes[d.Nome] != depois[d.Nome] {
			t.Errorf("tabela %s: %d itens depois da primeira cópia, %d depois da segunda", d.Nome, antes[d.Nome], depois[d.Nome])
		}
	}
	conferirPelaAPI(t, api)

	// Só uma empresa e só um módulo: mesma conferência, restrita.
	soB := o
	soB.Empresa, soB.Modulos = empresaB, []string{moduloFinanceiro}
	if r, err = Migrar(ctx, soB, Destino{Dynamo: c, Arquivos: arqs}); err != nil || !r.OK() {
		t.Fatalf("cópia da empresa B (%v):\n%s", err, imprimir(r))
	}
	continuarNumeracao(t, api)
}

func conferirPelaAPI(t *testing.T, api *apiDoGo) {
	t.Helper()
	tokenA := api.entrar("ana@alfa.com.br", senhaOriginal)
	tokenB := api.entrar("bruno@beta.com.br", senhaOriginal)
	api.entrar("operador@modul.com.br", senhaOriginal)
	if r := api.chamar(http.MethodPost, "/auth/login", "", map[string]string{"email": "ana@alfa.com.br", "senha": "outra"}); r.status != http.StatusUnauthorized {
		t.Fatalf("senha errada: %d %s", r.status, r.corpo)
	}

	// O /setup não roda de novo: a marca SISTEMA / META foi gravada.
	r := api.chamar(http.MethodPost, "/setup", "", map[string]any{
		"empresa": map[string]string{"razaoSocial": "Nova", "cnpj": "11444777000161"},
		"admin":   map[string]string{"nome": "X", "email": "x@x.com.br", "senha": "12345678"},
	}, "X-Setup-Token", tokenDeSetup)
	api.esperar(r, http.StatusConflict, "setup depois da cópia")

	// O link de convite já enviado continua valendo.
	api.esperar(api.chamar(http.MethodGet, "/convites/"+tokenDoConvite, "", nil), http.StatusOK, "convite")

	// Lançamentos da obra como o Java mostraria (o cancelado também aparece na lista).
	r = api.chamar(http.MethodGet, "/gestao-financeira/lancamentos?obraId="+obraA+"&ordenar=numero,asc", tokenA, nil)
	api.esperar(r, http.StatusOK, "lançamentos da obra")
	pagina := r.json(t)
	if pagina["totalItens"] != float64(5) {
		t.Fatalf("lançamentos da obra: %s", r.corpo)
	}
	primeiro := pagina["itens"].([]any)[0].(map[string]any)
	for campo, esperado := range map[string]any{
		"id": lanc(1), "numero": float64(1), "valor": 1500.5, "categoria": "material", "situacao": "PAGO",
		"dataVencimento": "2026-11-10", "dataPagamento": "2026-11-10", "obraNome": "Obra Centro",
		"contraparteNome": "Pedreira Boa Vista", "quantidadeDeAnexos": float64(1), "versao": float64(2),
		"criadoEm": "2026-11-10T12:00:00Z",
	} {
		if primeiro[campo] != esperado {
			t.Errorf("lançamento 1: %s = %v, esperado %v", campo, primeiro[campo], esperado)
		}
	}
	if !strings.Contains(string(r.corpo), `"valor":1500.50`) {
		t.Errorf("valor sem as 2 casas do BigDecimal: %s", r.corpo)
	}

	// Resumo da obra pelos itens de resumo recalculados.
	r = api.chamar(http.MethodGet, "/gestao-financeira/obras/"+obraA+"/resumo", tokenA, nil)
	api.esperar(r, http.StatusOK, "resumo da obra")
	for _, trecho := range []string{`"receitasRecebidas":5000.00`, `"receitasPendentes":0.00`, `"despesasPagas":1500.50`,
		`"despesasPendentes":2000.00`, `"quantidadeDeLancamentos":4`, `"valorContratado":100000.00`} {
		if !strings.Contains(string(r.corpo), trecho) {
			t.Errorf("resumo da obra sem %s: %s", trecho, r.corpo)
		}
	}
	r = api.chamar(http.MethodGet, "/gestao-financeira/obras/"+obraA+"/orcamento", tokenA, nil)
	api.esperar(r, http.StatusOK, "orçamento")
	if !strings.Contains(string(r.corpo), `50000.00`) {
		t.Errorf("orçamento: %s", r.corpo)
	}
	r = api.chamar(http.MethodGet, "/gestao-financeira/contrapartes/"+fornecedor, tokenA, nil)
	api.esperar(r, http.StatusOK, "fornecedor")
	if !strings.Contains(string(r.corpo), `"despesasPagas":1500.50`) {
		t.Errorf("resumo do fornecedor: %s", r.corpo)
	}

	// Comprovante e anexo baixáveis, com o conteúdo do disco do Java.
	r = api.chamar(http.MethodGet, "/gestao-financeira/lancamentos/"+lanc(1)+"/comprovantes/"+comprovante, tokenA, nil)
	api.esperar(r, http.StatusOK, "comprovante")
	if !bytes.Equal(r.corpo, []byte(conteudoRecibo)) {
		t.Errorf("comprovante: %q", r.corpo)
	}
	r = api.chamar(http.MethodGet, "/gestao-contratos/contratos/"+contratoK1+"/anexos/"+anexoK1, tokenA, nil)
	api.esperar(r, http.StatusOK, "anexo do contrato")
	if !bytes.Equal(r.corpo, []byte(conteudoDoPDF)) {
		t.Errorf("anexo do contrato: %q", r.corpo)
	}

	// Contrato, histórico e as contas dele no financeiro.
	r = api.chamar(http.MethodGet, "/gestao-contratos/contratos/"+contratoK1, tokenA, nil)
	api.esperar(r, http.StatusOK, "contrato")
	for _, trecho := range []string{`"numero":1`, `"titulo":"Locação de andaimes"`, `"valor":1200.00`, `"indiceDeReajuste":"IPCA"`} {
		if !strings.Contains(string(r.corpo), trecho) {
			t.Errorf("contrato sem %s: %s", trecho, r.corpo)
		}
	}
	r = api.chamar(http.MethodGet, "/gestao-contratos/contratos/"+contratoK1+"/alteracoes", tokenA, nil)
	api.esperar(r, http.StatusOK, "alterações")
	for _, trecho := range []string{`"tipo":"REAJUSTE"`, `"percentual":4.9100`, `"valorAnterior":1143.85`,
		`"usuarioNome":"Ana Souza"`, `"criadoEm":"2026-11-01T12:30:00.987Z"`} {
		if !strings.Contains(string(r.corpo), trecho) {
			t.Errorf("alterações sem %s: %s", trecho, r.corpo)
		}
	}
	r = api.chamar(http.MethodGet, "/gestao-contratos/contratos/"+contratoK1+"/lancamentos", tokenA, nil)
	api.esperar(r, http.StatusOK, "contas do contrato")

	// Gestão de Clientes: o lead com o acompanhamento, a interação e o funil.
	r = api.chamar(http.MethodGet, "/rastreador-clientes/empresas/"+leadA, tokenA, nil)
	api.esperar(r, http.StatusOK, "lead")
	for _, trecho := range []string{`"cnpj":"11444777000161"`, `"etapa":"INTERESSADO"`, `"versao":2`, `"municipioIbge":4202404`,
		`"proximoContato":"2026-12-05"`, `"whatsapp":"5547999998888"`, `"dataAbertura":"2015-03-10"`} {
		if !strings.Contains(string(r.corpo), trecho) {
			t.Errorf("lead sem %s: %s", trecho, r.corpo)
		}
	}
	r = api.chamar(http.MethodGet, "/rastreador-clientes/empresas/"+leadA+"/interacoes", tokenA, nil)
	api.esperar(r, http.StatusOK, "interações")
	if !strings.Contains(string(r.corpo), `"dataHora":"2026-11-28T17:30:00.123Z"`) {
		t.Errorf("interações: %s", r.corpo)
	}
	r = api.chamar(http.MethodGet, "/rastreador-clientes/funil", tokenA, nil)
	api.esperar(r, http.StatusOK, "funil")
	if !strings.Contains(string(r.corpo), `"INTERESSADO":1`) {
		t.Errorf("funil: %s", r.corpo)
	}

	// Isolamento: a empresa B não vê nada da A (e a A não vê a B).
	for _, caminho := range []string{
		"/gestao-financeira/obras/" + obraA,
		"/gestao-financeira/lancamentos/" + lanc(1) + "/comprovantes/" + comprovante,
		"/gestao-contratos/contratos/" + contratoK1,
		"/gestao-contratos/contratos/" + contratoK1 + "/anexos/" + anexoK1,
	} {
		api.esperar(api.chamar(http.MethodGet, caminho, tokenB, nil), http.StatusNotFound, "B pedindo "+caminho)
	}
	api.esperar(api.chamar(http.MethodGet, "/gestao-financeira/obras/"+obraB, tokenA, nil), http.StatusNotFound, "A pedindo a obra de B")
	r = api.chamar(http.MethodGet, "/gestao-financeira/lancamentos", tokenB, nil)
	api.esperar(r, http.StatusOK, "lançamentos de B")
	if p := r.json(t); p["totalItens"] != float64(1) || !strings.Contains(string(r.corpo), `"valor":999.99`) {
		t.Errorf("lançamentos de B: %s", r.corpo)
	}
}

// continuarNumeracao cria um lançamento novo em B pela API: o número segue de onde o Java parou. Fica para o fim do
// teste porque grava itens novos na partição de B (que a conferência da cópia acusaria como itens a mais).
func continuarNumeracao(t *testing.T, api *apiDoGo) {
	t.Helper()
	tokenB := api.entrar("bruno@beta.com.br", senhaOriginal)
	r := api.chamar(http.MethodPost, "/gestao-financeira/lancamentos", tokenB, map[string]any{
		"tipo": "DESPESA", "valor": 10, "descricao": "Pincel", "categoria": "Material", "dataVencimento": "2026-12-20",
	})
	api.esperar(r, http.StatusCreated, "lançamento novo em B")
	if n := r.json(t)["numero"]; n != float64(2) && n != nil {
		// o número só existe se o Java também o devolve; se veio, tem de seguir a sequência
		t.Errorf("número do lançamento novo: %v", n)
	}
}

func imprimir(r *Relatorio) string {
	if r == nil {
		return "(sem relatório)"
	}
	var b bytes.Buffer
	r.Imprimir(&b)
	return b.String()
}

// Divergência faz o comando sair com código 1: aqui, o arquivo que falta no disco do Java.
func TestArquivoQueFaltaEhDivergencia(t *testing.T) {
	dono, leitura := bancoDoJava(t)
	pasta := t.TempDir()
	popular(t, dono, pasta)
	if err := os.Remove(filepath.Join(pasta, empresaA, "contratos", anexoK1)); err != nil {
		t.Fatal(err)
	}
	var saida, erros bytes.Buffer
	t.Setenv("DATABASE_URL", leitura)
	t.Setenv("MODUL_ARQUIVOS_DIR", pasta)
	if codigo := executar([]string{"--seco", "--modulo", "contratos"}, &saida, &erros); codigo != saidaDivergencia {
		t.Fatalf("código %d, esperado %d\n%s\n%s", codigo, saidaDivergencia, saida.String(), erros.String())
	}
	if !strings.Contains(saida.String(), anexoK1) || !strings.Contains(saida.String(), "Resultado: DIVERGENTE") {
		t.Fatalf("relatório:\n%s", saida.String())
	}
}
