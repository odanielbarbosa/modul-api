package cognitivo

// Código gerado a partir dos @Bean AjudaCognitiva e AcaoCognitiva do Java (origin/main do modul-backend): os mesmos
// códigos, títulos, caminhos, acessos e textos. Ao mudar um texto no módulo dono, mude aqui também.

// ajudas são os tópicos de ajuda de todos os módulos, como os módulos do Java declaram.
var ajudas = []Ajuda{
	{
		Modulo: "ATIVIDADE", Codigo: "ATIVIDADE.ATIVIDADE",
		Titulo:  "Atividade da empresa",
		Caminho: "/atividade/auditoria", Acesso: "ATIVIDADE_VISUALIZAR",
		Texto: "Configurações › Atividade da empresa (tela do administrador), em quatro abas:\n- Auditoria: quem criou, alterou ou excluiu o quê, e quando; abra uma linha para ver a mudança. Senhas e outros dados sensíveis nunca aparecem.\n- Acessos: o último acesso de cada usuário e as tentativas de login que falharam.\n- Uso e plano: plano, módulos liberados, usuários ativos e licenças com os vencimentos.\n- Erros: instabilidades do sistema que afetaram a empresa, por dia e módulo (o suporte do ModulAI já é avisado de cada uma).",
	},
	{
		Modulo: "CONTRATO_LICENCA", Codigo: "CONTRATO_LICENCA.MINHAS_LICENCAS",
		Titulo:  "Minhas licenças",
		Caminho: "/minhas-licencas", Acesso: "",
		Texto: "Configurações › Minhas licenças (todo usuário da empresa vê).\n- Cada módulo comercial aparece como Disponível ou Bloqueado, com o plano da empresa (Incluído ou Fora do plano), a licença avulsa e a validade.\n- Para contratar um módulo bloqueado (inclusive o ModulAI Cognitivo) ou mudar de plano, o gestor da empresa fala com a equipe do ModulAI.\n- O plano pode limitar quantos usuários ativos a empresa tem.\n- Com o módulo disponível, cada pessoa ainda precisa do acesso à tela, que o administrador concede em Configurações › Usuários.",
	},
	{
		Modulo: "CONTRATOS", Codigo: "CONTRATOS.CONTRATOS",
		Titulo:  "Gestão de Contratos › Contratos",
		Caminho: "/gestao-contratos/contratos", Acesso: "CONTRATOS_VISUALIZAR",
		Texto: "Gestão de Contratos › Contratos: contratos com clientes, fornecedores e parceiros.\n- Lista: Buscar e filtros Tipo (Cliente, Fornecedor, Parceiro, Outro) e Situação (A iniciar, Vigente, A vencer, Vencido, Encerrado). Clique no contrato para abrir o detalhe.\n- Novo: botão \"Novo contrato\" → Tipo, Do que se trata, Com quem (nome ou razão social; com a Gestão Financeira, sugere os fornecedores e clientes cadastrados), Começa em e Termina em (vazio = sem data para terminar), Valor e Periodicidade do valor → Salvar. Em \"Mais detalhes\": CPF ou CNPJ e e-mail, Índice de reajuste, Renovação automática (Renovar por meses), aviso de vencimento (Avisar quantos dias antes do fim, E-mail extra para o aviso) e Observações.\n- No detalhe: Editar, Renovar (nova data de fim e, se quiser, novo valor), Registrar aditivo, Aplicar reajuste, Encerrar (data do encerramento e motivo) e a aba Histórico.\n- Anexos, no detalhe: \"Anexar PDF\" (contrato assinado e outros documentos, até 10 MB cada).\n- Avisos por e-mail: nos dias antes do fim (vencimento) e antes da data-base do reajuste, para quem edita contratos e para o e-mail extra do contrato.",
	},
	{
		Modulo: "CONTRATOS", Codigo: "CONTRATOS.REAJUSTE_E_ADITIVOS",
		Titulo:  "Gestão de Contratos › Reajuste, aditivos e histórico",
		Caminho: "/gestao-contratos/contratos", Acesso: "CONTRATOS_VISUALIZAR",
		Texto: "Gestão de Contratos › Reajuste, aditivos e histórico (no detalhe do contrato).\n- Reajuste anual: contrato com valor e Índice de reajuste (IPCA, IGP-M, INPC ou Outro) mostra \"Próximo reajuste em\" (aniversário do início), na lista e no detalhe. \"Aplicar reajuste\" abre o percentual sugerido (IPCA, IGP-M ou INPC acumulado em 12 meses, da série do Banco Central) já preenchido e editável, com o valor atual → o novo. Com índice Outro, ou se o índice não puder ser consultado agora, digite o percentual. O Modul nunca aplica o reajuste sozinho: nos dias de aviso antes da data-base chega um e-mail com o percentual e o valor sugeridos.\n- Registrar aditivo: data de assinatura, descrição do que o termo aditivo muda (obrigatória) e, se mudar, nova data de fim e/ou novo valor; aditivo só de texto também vale. É o caminho recomendado para mudar prazo ou valor (Editar não guarda o antes e o depois).\n- Histórico: aditivos, reajustes e renovações (à mão ou automáticas), do mais recente ao mais antigo, com data, valor e fim antes e depois, percentual do reajuste e quem fez (Sistema = renovação automática).",
	},
	{
		Modulo: "CONTRATOS", Codigo: "CONTRATOS.OBRA_E_FINANCEIRO",
		Titulo:  "Gestão de Contratos › Obra e contas no financeiro",
		Caminho: "/gestao-contratos/contratos", Acesso: "CONTRATOS_VISUALIZAR",
		Texto: "Com a Gestão Financeira também contratada:\n- Obra: no cadastro do contrato, escolha a Obra (centro de custo); na lista de contratos dá para filtrar por obra. As contas lançadas do contrato entram no resultado e no orçado × realizado da obra.\n- \"Lançar no financeiro\": no contrato aberto e com valor, cria as contas de uma vez — uma por período (mensal, trimestral, semestral, anual) até o fim do contrato (prazo indeterminado: um ano; valor único: dividido no número de parcelas escolhido), a receber de cliente ou a pagar a fornecedor, com a parte como fornecedor ou cliente e a categoria escolhida (padrão \"Contratos\"). Dá para mudar o 1º vencimento e o número de parcelas.\n- O contrato mostra quantas contas tem no financeiro, o pago e o pendente e o próximo vencimento. Enquanto houver conta pendente, não lança de novo: para refazer, cancele as pendentes na Gestão Financeira (Contas › Cancelar parcelas restantes).\n- Lançar exige o acesso de edição da Gestão de Contratos.",
	},
	{
		Modulo: "EMPRESA", Codigo: "EMPRESA.MINHA_EMPRESA",
		Titulo:  "Minha empresa",
		Caminho: "/minha-empresa", Acesso: "MINHA_EMPRESA_VISUALIZAR",
		Texto: "Configurações › Minha empresa (tela do administrador).\n- Dados da empresa: altere Razão social e Nome fantasia e clique em \"Salvar alterações\". O CNPJ não pode ser alterado.\n- Domínio de e-mail da equipe: os e-mails de login de todos os usuários usam este domínio. \"Alterar domínio\" → Novo domínio (ex.: suaempresa.com.br) → \"Salvar domínio\": o e-mail de login de TODOS os usuários, o seu também, passa para o novo domínio.",
	},
	{
		Modulo: "ESTOQUE", Codigo: "ESTOQUE.MATERIAIS",
		Titulo:  "Gestão de Estoque › Materiais",
		Caminho: "/gestao-estoque/materiais", Acesso: "ESTOQUE_VISUALIZAR",
		Texto: "Gestão de Estoque › Materiais: o que a empresa guarda, com o saldo somado em todos os locais.\n- Cadastrar: \"Adicionar material\" → Nome, Unidade (saco, metro, litro, peça...), Código \t\t\t\t\t\t(opcional) e Estoque mínimo (opcional: abaixo dele o material ganha o selo \"Abaixo do \t\t\t\t\t\tmínimo\") → Salvar.\n- Filtros: Buscar (nome ou código), Situação (Ativos, Inativos, Todos) e Estoque (Todos, Com \t\t\t\t\t\tsaldo, Abaixo do mínimo). Clicar no nome abre os Saldos daquele material.\n- Editar e Excluir na linha. Material com movimentações não se exclui: desative (Ativo \t\t\t\t\t\tdesligado) para ele não aparecer em movimentações novas.",
	},
	{
		Modulo: "ESTOQUE", Codigo: "ESTOQUE.MOVIMENTACOES",
		Titulo:  "Gestão de Estoque › Movimentações",
		Caminho: "/gestao-estoque/movimentacoes", Acesso: "ESTOQUE_VISUALIZAR",
		Texto: "Gestão de Estoque › Movimentações: tudo que entrou, saiu ou mudou de lugar, do mais recente \t\t\t\t\t\tpara o mais antigo.\n- Registrar: \"Nova movimentação\" → escolha Entrada (chegou material), Saída (usado, vendido, \t\t\t\t\t\tperdido), Transferência (de um local para outro: De e Para) ou Ajuste (contagem: informe o \t\t\t\t\t\tSaldo contado e o sistema grava a diferença) → Material, Local, Quantidade, Data e, se quiser, \t\t\t\t\t\tCusto unitário (na entrada) e Observação → Salvar.\n- Saída maior que o saldo do local não é aceita: o aviso mostra quanto há.\n- Filtros: Tipo, Material e Local.\n- Movimentação não se edita: \"Cancelar\" na linha desfaz no saldo (a linha fica marcada) e \t\t\t\t\t\tdepois registre de novo.",
	},
	{
		Modulo: "ESTOQUE", Codigo: "ESTOQUE.SALDOS",
		Titulo:  "Gestão de Estoque › Saldos",
		Caminho: "/gestao-estoque/saldos", Acesso: "ESTOQUE_VISUALIZAR",
		Texto: "Gestão de Estoque › Saldos: quanto há de cada material em cada local (só consulta).\n- Abre em \"Com saldo\". Filtros: Local e, em \"Mais filtros\", Material.\n- O saldo só muda pelas Movimentações (entrada, saída, transferência, ajuste).",
	},
	{
		Modulo: "ESTOQUE", Codigo: "ESTOQUE.LOCAIS",
		Titulo:  "Gestão de Estoque › Locais",
		Caminho: "/gestao-estoque/locais", Acesso: "ESTOQUE_VISUALIZAR",
		Texto: "Gestão de Estoque › Locais: onde o material fica (depósito, obra, loja, veículo).\n- Cadastrar: \"Adicionar local\" → Nome e Descrição (opcional) → Salvar.\n- Editar e Excluir na linha. Local com movimentações não se exclui: desative (Ativo desligado).",
	},
	{
		Modulo: "GESTAO_FINANCEIRA", Codigo: "GESTAO_FINANCEIRA.PAINEL",
		Titulo:  "Gestão Financeira › Resumo",
		Caminho: "/gestao-financeira/resumo", Acesso: "GESTAO_FINANCEIRA_VISUALIZAR",
		Texto: "Gestão Financeira › Resumo: a visão geral do dinheiro da empresa, em gráficos.\n- No alto, o Centro de custo (todos ou um) e o Período: botão com Mês atual, 3 meses, 6 meses, Ano ou \"Escolher as datas\" (De e Até).\n- Totais do período: Receitas, Despesas e Saldo.\n- Gráficos: Receitas × despesas (barras) e o Saldo ao longo do período (linha).\n- \"Por categoria\": para onde foi o dinheiro no período (despesas e receitas somadas por categoria, o pago e o pendente), da maior para a menor.\n- Sem lançamentos no período, \"Ir para as contas\" leva à tela de Contas.",
	},
	{
		Modulo: "GESTAO_FINANCEIRA", Codigo: "GESTAO_FINANCEIRA.LANCAMENTOS",
		Titulo:  "Gestão Financeira › Contas",
		Caminho: "/gestao-financeira/contas", Acesso: "GESTAO_FINANCEIRA_VISUALIZAR",
		Texto: "Gestão Financeira › Contas: o que a empresa tem a receber e a pagar, numa lista só, por vencimento. É a tela de entrada da Gestão Financeira.\n- Filtros no alto: Período (botão com Mês atual, 3 meses, 6 meses, Ano ou \"Escolher as datas\"; no mês, as setas trocam de mês), Tipo (Todos, A receber ou A pagar), Situação (Pendentes, o padrão, Pagos ou Todos) e Centro de custo (todos, Geral da empresa ou um). Pendente vencido aparece como Atrasado. \"Limpar filtros\" volta ao padrão.\n- \"Calendário\": o que entra e o que sai em cada dia do mês. Embaixo dos filtros, o que sobra no período.\n- Novo: botão \"Novo lançamento\" → Tipo (Receita ou Despesa), Valor, Descrição, Categoria (escolha uma do cadastro ou digite uma nova), Vencimento, Fornecedor ou cliente e o Centro de custo (se for de um) → salvar. Em \"Repetir?\": Recorrente (Mensal ou Anual; os próximos aparecem como projeções) ou Parcelado (número de parcelas e se o valor é o total ou o de cada parcela; vira uma conta por mês, \"Descrição (1/3)\", \"(2/3)\"...).\n- Dar baixa: botão \"Recebi\" (receita) ou \"Paguei\" (despesa) na linha.\n- Na linha também: Editar (só pendente), Cancelar, num recorrente Desativar recorrência e, numa parcela, Cancelar parcelas restantes (as pagas ficam).\n- Criar, editar e dar baixa exigem o acesso de edição da Gestão Financeira.",
	},
	{
		Modulo: "GESTAO_FINANCEIRA", Codigo: "GESTAO_FINANCEIRA.CONTAS_MAIS",
		Titulo:  "Gestão Financeira › Contas: comprovantes, planilha e aviso",
		Caminho: "/gestao-financeira/contas", Acesso: "GESTAO_FINANCEIRA_VISUALIZAR",
		Texto: "Mais da tela Gestão Financeira › Contas:\n- Comprovantes: o clipe na linha anexa a nota, o boleto ou a foto do recibo (PDF, JPG, PNG ou WebP, até 10 MB, até 10 por conta), também depois de paga; dali dá para baixar e excluir.\n- \"Exportar\": baixa uma planilha (CSV, abre no Excel) com as contas dos filtros da tela, para o contador.\n- \"Aviso por e-mail\": cada pessoa escolhe se quer receber, uma vez por dia, as contas atrasadas e as que vencem nos próximos dias (de 0 a 30; padrão 3). Começa desligado; quem só visualiza também pode ligar o seu.\n- Filtros também por Fornecedor ou cliente e por Categoria.",
	},
	{
		Modulo: "GESTAO_FINANCEIRA", Codigo: "GESTAO_FINANCEIRA.OBRAS",
		Titulo:  "Gestão Financeira › Centros de custo",
		Caminho: "/gestao-financeira/centros-de-custo", Acesso: "GESTAO_FINANCEIRA_VISUALIZAR",
		Texto: "Gestão Financeira › Centros de custo: separe as contas por obra, pelo escritório, por veículo ou equipamento (ou outro grupo) e veja quanto cada um recebeu, gastou e deu de resultado.\n- Novo: botão \"Novo centro de custo\" → Tipo (Obra, Escritório, Veículo ou equipamento, Outro) e Nome (obrigatório e sem repetir); numa Obra também Cliente, Endereço, Início, Fim e Valor contratado → salvar.\n- Ligar dinheiro ao centro de custo: ao registrar uma conta (receita ou despesa), escolha o Centro de custo. Deixe \"Geral da empresa\" para o que não é de nenhum. Num lançamento recorrente, o centro escolhido vale para todas as ocorrências.\n- Resultado: abra o centro de custo para ver o que já foi recebido e o que falta receber, o que já foi gasto e o que falta pagar, e o Resultado (receitas − despesas: lucro ou prejuízo). Lançamentos cancelados não entram.\n- Em Contas, dá para filtrar por centro de custo ou só os gerais da empresa.\n- Orçamento (orçado × realizado): no centro de custo, \"Editar orçamento\" → uma linha por categoria com o valor previsto. A tabela mostra, por categoria, o orçado, o pago, o que falta pagar e o saldo (em vermelho quando estourou); gasto numa categoria sem orçamento aparece como \"Fora do orçamento\".\n- Terminou (uma obra entregue): edite e marque a Situação como Concluído (ou Cancelado). Só dá para excluir um centro de custo sem lançamentos.\n- Criar, editar e excluir exigem o acesso de edição da Gestão Financeira.",
	},
	{
		Modulo: "GESTAO_FINANCEIRA", Codigo: "GESTAO_FINANCEIRA.CONTRAPARTES",
		Titulo:  "Gestão Financeira › Fornecedores e clientes",
		Caminho: "/gestao-financeira/fornecedores-e-clientes", Acesso: "GESTAO_FINANCEIRA_VISUALIZAR",
		Texto: "Gestão Financeira › Fornecedores e clientes: com quem a empresa compra e para quem vende (o depósito, o empreiteiro, a construtora que paga as medições).\n- Novo: botão \"Novo fornecedor ou cliente\" → Nome (obrigatório e sem repetir), Tipo (Fornecedor, Cliente ou Os dois), CPF ou CNPJ, Telefone, E-mail e Observações (ex.: chave Pix).\n- Abrir um deles mostra quanto já foi pago e recebido e quanto falta pagar (\"quanto devo ao depósito?\") e receber, e leva às contas dele.\n- Na conta (Novo lançamento), escolha o Fornecedor ou cliente; em Contas, filtre por ele.\n- Só dá para excluir quem não tem contas; para tirar das sugestões, desative.\n- Criar, editar e excluir exigem o acesso de edição da Gestão Financeira.",
	},
	{
		Modulo: "GESTAO_FINANCEIRA", Codigo: "GESTAO_FINANCEIRA.CATEGORIAS",
		Titulo:  "Gestão Financeira › Categorias",
		Caminho: "/gestao-financeira/categorias", Acesso: "GESTAO_FINANCEIRA_VISUALIZAR",
		Texto: "Gestão Financeira › Categorias: a lista das categorias das contas (Material, Mão de obra, Medição...). Uma categoria nova digitada numa conta entra aqui sozinha, e \"material\" vira a \"Material\" que já existe, para o relatório por categoria não se dividir.\n- Renomear vale também para as contas antigas. Desativar tira das sugestões. Excluir só a que nenhuma conta usa.\n- Tipo: Despesa, Receita ou as duas (onde ela aparece como sugestão).\n- Criar, editar e excluir exigem o acesso de edição da Gestão Financeira.",
	},
	{
		Modulo: "IDENTIDADE_ACESSO", Codigo: "IDENTIDADE_ACESSO.USUARIOS",
		Titulo:  "Usuários",
		Caminho: "/configuracoes/usuarios", Acesso: "USUARIOS_VISUALIZAR",
		Texto: "Configurações › Usuários (menu Configurações, embaixo no menu lateral; tela do administrador).\n- Criar: botão \"Convidar pessoa\" → Nome completo, E-mail de login (o e-mail da própria pessoa) e Senha inicial; escolha o perfil (Administrador, Financeiro ou Só consulta) ou \"Personalizado\" para marcar Ver ou Editar em cada tela (\"Editar\" já marca \"Ver\") → salvar. Repasse o e-mail e a senha à pessoa.\n- Na lista, cada pessoa aparece com o perfil (ou \"Personalizado\" e quantas telas).\n- Mudar acessos ou nome: botão Editar na linha da pessoa → troque o perfil ou ajuste tela a tela → salvar. O e-mail não muda. Os acessos novos valem em até 15 minutos (ou no próximo login).\n- Inativar: botão Inativar na linha (a pessoa perde o acesso em até 1 minuto); \"Ativar\" devolve. O plano pode limitar quantos usuários ativos a empresa tem.\n- Resetar senha: botão Resetar senha na linha → aparece uma senha provisória uma única vez (\"Copiar senha\"); repasse à pessoa, que define a dela no próximo login.\n- Buscar por nome ou e-mail e filtrar pela Situação.\n- Para a pessoa criar a própria senha por um link, veja \"Convite por link\".",
	},
	{
		Modulo: "IDENTIDADE_ACESSO", Codigo: "IDENTIDADE_ACESSO.CONVITE",
		Titulo:  "Convite por link",
		Caminho: "/configuracoes/usuarios", Acesso: "USUARIOS_EDITAR",
		Texto: "Configurações › Usuários, cartão \"Convite por link\" (para quem pode editar usuários).\n1. No cartão \"Convite por link\", clique em \"Gerar link\".\n2. Copie o link e envie às pessoas (e-mail, WhatsApp...).\n3. Quem abre o link se identifica com a conta Google ou com nome e e-mail.\n4. O pedido aparece em \"Pedidos de acesso\", na tela Usuários: o administrador aprova ou recusa.\n- Gerar um novo link invalida o anterior (use se o link foi parar onde não devia).\n- Para criar a conta você mesmo, com e-mail e senha, use \"Convidar pessoa\".",
	},
	{
		Modulo: "IDENTIDADE_ACESSO", Codigo: "IDENTIDADE_ACESSO.PERFIL",
		Titulo:  "Meu perfil",
		Caminho: "/perfil", Acesso: "",
		Texto: "Meu perfil: clique no seu nome, no alto da tela.\n- Seus dados: nome, e-mail de login e perfil.\n- Aparência: escolha a paleta de cores (fica guardada neste navegador).\n- Sessões: \"Sair de todos os dispositivos\" encerra todas as suas sessões, inclusive esta (use se deixou o sistema aberto em outro aparelho ou suspeita de acesso indevido); depois, entre de novo em cada aparelho.\n- Para sair só deste navegador, use o botão \"Sair\", no alto da tela.\n- A sessão termina depois de 1 hora sem uso ou 8 horas depois de entrar, o que vier primeiro; aí é preciso entrar de novo.",
	},
	{
		Modulo: "IDENTIDADE_ACESSO", Codigo: "IDENTIDADE_ACESSO.SENHA",
		Titulo:  "Esqueci ou quero trocar a senha",
		Caminho: "", Acesso: "",
		Texto: "- Esqueceu: na tela de entrada, clique em \"Esqueceu a senha?\", informe o e-mail de login e abra o link que chega por e-mail (vale 30 minutos e uma vez só) para definir a nova senha. Não chegou? Confira o spam.\n- Trocar estando logado: saia e use \"Esqueceu a senha?\" na tela de entrada.\n- Sem acesso ao e-mail: o administrador da empresa usa \"Resetar senha\" em Configurações › Usuários e passa uma senha provisória; no próximo login você define a sua.",
	},
	{
		Modulo: "LEADS", Codigo: "LEADS.BUSCA",
		Titulo:  "Gestão de Clientes › Buscar empresas",
		Caminho: "/rastreador-clientes/busca", Acesso: "LEADS_VISUALIZAR",
		Texto: "Gestão de Clientes › Buscar empresas: empresas ATIVAS da base pública do CNPJ da Receita Federal.\n1. Escolha o Estado e o Ramo de atividade (CNAE); o Município é opcional (vazio = todos).\n2. Opcional: o Tempo de mercado (até 1 ano, 1 a 3, 3 a 10 ou mais de 10 anos), pela data de abertura.\n3. Clique em \"Buscar\": vêm CNPJ, cidade, porte, há quanto tempo está aberta, telefone e e-mail públicos.\n4. Nas que interessam, clique em \"Salvar no funil\": ela entra na coluna Novo do funil; as que já estão aparecem como \"Já está no funil\".\n- Nada encontrado: tente outro município, o estado todo, outro tempo de mercado ou um ramo parecido.\n- Há um limite diário de buscas por empresa.",
	},
	{
		Modulo: "LEADS", Codigo: "LEADS.FUNIL",
		Titulo:  "Gestão de Clientes › Funil",
		Caminho: "/rastreador-clientes/empresas", Acesso: "LEADS_VISUALIZAR",
		Texto: "Gestão de Clientes › Funil: as empresas salvas da busca, num quadro (Kanban) com uma coluna por etapa: Novo, Contatado, Interessado, Cliente e Descartado. \"Lista\" troca o quadro pela tabela.\n- Arraste o cartão para a coluna da etapa nova (ou use a seta \"Avançar\" do cartão): salva na hora.\n- Clicar no cartão abre o acompanhamento: Etapa, Próximo contato, WhatsApp, Instagram e Anotações.\n- Buscar por razão social, fantasia ou CNPJ.\n- \"Para contatar hoje\": o filtro rápido no alto mostra os contatos marcados para hoje e os atrasados (em destaque); o número também aparece no Início.\n- Histórico (ícone do documento no cartão ou na linha): registre cada contato (ligação, WhatsApp, e-mail, reunião, visita ou nota) com o que foi dito; dá para já mudar a etapa e marcar o próximo contato no mesmo passo. A lixeira da interação apaga um registro errado.\n- \"Exportar\" baixa a lista (com os filtros da tela) numa planilha CSV que abre no Excel.\n- \"Tirar do funil\" (lixeira na linha da Lista) tira a empresa e apaga o histórico dela.\n- Para adicionar empresas, use Gestão de Clientes › Buscar empresas.",
	},
	{
		Modulo: "COGNITIVO", Codigo: "COGNITIVO.ASSISTENTE",
		Titulo:  "Lia, a assistente (ModulAI Cognitivo)",
		Caminho: "", Acesso: "",
		Texto: "A Lia é a assistente do ModulAI: o botão flutuante no canto da tela abre a conversa com ela.\n- Sem licença: qualquer pessoa da empresa pergunta como usar o sistema (telas, configurações, passo a passo), com um limite diário de pedidos por empresa.\n- Com a licença, cada pedido gasta 1 do saldo da Lia: o plano dá um saldo de pedidos por mês, que renova todo dia 1º e não acumula. Quem gastar tudo compra um pacote extra de pedidos, que soma no saldo e vale 12 meses. O saldo aparece na conversa com a Lia.\n- Com a licença do ModulAI Cognitivo, quem tem o acesso \"ModulAI Cognitivo\" também pede ações em texto (ex.: \"lançar uma despesa de R$ 130 para fevereiro\", \"cadastrar um contrato com a ACME\"): a Lia abre o formulário do módulo já preenchido; a pessoa revisa, completa e salva. Ela nunca grava nada sozinha.\n- A licença é contratada pelo gestor da empresa; o administrador concede o acesso em Configurações › Usuários (Editar a pessoa). Sem a licença vale o limite diário da ajuda.\n- O texto dos pedidos não é guardado.",
	},
}

// acoes são as ações que a Lia pode propor, com o esquema do Command da rota que grava (ver esquemas.go).
var acoes = []Acao{
	{
		Codigo: "CONTRATOS.CRIAR_CONTRATO", Modulo: "CONTRATOS", Acesso: "CONTRATOS_EDITAR",
		Descricao:  "Cadastrar um contrato da empresa com um cliente, fornecedor ou parceiro (vigência, valor, renovação).",
		Instrucoes: "tipo: CLIENTE quando a empresa presta o serviço ou vende (recebe); FORNECEDOR quando contrata ou compra (paga). titulo: o objeto do contrato. parte.nome: a outra parte. Prazo em meses a partir do início → dataFim. Sem data de início dita, deixe faltando. Não preencha obraId.",
		Esquema:    esquemaCriarContrato,
	},
	{
		Codigo: "ESTOQUE.REGISTRAR_MOVIMENTO", Modulo: "ESTOQUE", Acesso: "ESTOQUE_EDITAR",
		Descricao:  "Registrar uma movimentação de estoque: entrada (material que chegou), saída (usado, vendido, perdido), transferência entre locais ou ajuste de contagem.",
		Instrucoes: "tipo: ENTRADA para chegou, comprei, recebi; SAIDA para usei, saiu, vendi, perdi; TRANSFERENCIA para levei/mandei de um local para outro (localOrigem e localDestino); AJUSTE para contei, tem X no local (saldoContado). material e local: os nomes como a pessoa disse, com a 1ª letra maiúscula (\"20 sacos de cimento no depósito\" → material Cimento, local Depósito, quantidade 20). data: a dita; sem data dita, use HOJE e não coloque em faltando. custoUnitario só na entrada, se dito (\"a 38,90 cada\" → 38.90).",
		Esquema:    esquemaMovimentoPeloAssistente,
	},
	{
		Codigo: "ESTOQUE.CADASTRAR_MATERIAL", Modulo: "ESTOQUE", Acesso: "ESTOQUE_EDITAR",
		Descricao:  "Cadastrar um material novo no estoque (nome, unidade, código e estoque mínimo).",
		Instrucoes: "nome: o material com a 1ª letra maiúscula (ex.: Cimento CP II 50 kg). unidade: deduza do pedido (saco → SACO, metro → METRO, litro → LITRO, peça → PECA, caixa → CAIXA, kg → QUILO); sem pista, deixe faltando. estoqueMinimo: \"avisar quando tiver menos de 10\" → 10.",
		Esquema:    esquemaCriarMaterial,
	},
	{
		Codigo: "GESTAO_FINANCEIRA.REGISTRAR_LANCAMENTO", Modulo: "GESTAO_FINANCEIRA", Acesso: "GESTAO_FINANCEIRA_EDITAR",
		Descricao:  "Registrar um lançamento financeiro: uma despesa (conta a pagar) ou uma receita (valor a receber).",
		Instrucoes: "tipo: DESPESA para gasto, compra, conta, pagamento; RECEITA para venda, recebimento. descricao: o título curto da conta, com a 1ª letra maiúscula: o lugar, a pessoa ou a coisa (\"despesa de R$ 125 da padaria\" → Padaria; \"paguei 80 de gasolina no posto\" → Gasolina), nunca a frase inteira nem o valor. valor: só o número (R$ 125 → 125). dataVencimento: a data dita (vence, pago, comprado); sem data dita, use HOJE e não coloque em faltando. categoria: deduza uma curta pelo assunto e não coloque em faltando (padaria, mercado, restaurante → Alimentação; posto, gasolina → Combustível; aluguel → Aluguel; luz, água, internet → Contas de consumo; cimento, areia → Material; venda → Vendas); só fica faltando se não der para deduzir. Não preencha recorrenteId, obraId nem contraparteId.",
		Esquema:    esquemaRegistrarLancamento,
	},
}
