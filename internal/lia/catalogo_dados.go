package lia

// Código gerado a partir dos @Bean AjudaCognitiva e AcaoCognitiva do Java (origin/main do modul-backend): os mesmos
// códigos, títulos, caminhos, acessos e textos. Ao mudar um texto no módulo dono, mude aqui também.

// ajudas são os tópicos de ajuda de todos os módulos, como os módulos do Java declaram.
var ajudas = []Ajuda{
	{
		Modulo: "ATIVIDADE", Codigo: "ATIVIDADE.ATIVIDADE",
		Titulo:  "Atividade da empresa",
		Caminho: "/atividade/auditoria", Acesso: "ATIVIDADE_VISUALIZAR",
		Texto: "Configurações › Atividade da empresa (tela do administrador), em quatro abas:\n- Auditoria: quem criou, alterou ou excluiu o quê, e quando; abra uma linha para ver a mudança. Senhas e outros dados sensíveis nunca aparecem.\n- Acessos: o último acesso de cada usuário e as tentativas de login que falharam.\n- Uso e plano: plano, módulos liberados, usuários ativos e licenças com os vencimentos.\n- Erros: instabilidades do sistema que afetaram a empresa, por dia e módulo (o suporte do ModuLIA já é avisado de cada uma).",
	},
	{
		Modulo: "CONTRATO_LICENCA", Codigo: "CONTRATO_LICENCA.MINHAS_LICENCAS",
		Titulo:  "Minhas licenças",
		Caminho: "/minhas-licencas", Acesso: "",
		Texto: "Configurações › Minhas licenças (todo usuário da empresa vê).\n- Cada módulo comercial aparece como Disponível ou Bloqueado, com o plano da empresa (Incluído ou Fora do plano), a licença avulsa e a validade.\n- Para contratar um módulo bloqueado (inclusive a LIA) ou mudar de plano, o gestor da empresa fala com a equipe do ModuLIA.\n- O plano pode limitar quantos usuários ativos a empresa tem.\n- Com o módulo disponível, cada pessoa ainda precisa do acesso à tela, que o administrador concede em Configurações › Usuários.",
	},
	{
		Modulo: "COMPRAS", Codigo: "COMPRAS.PEDIDOS",
		Titulo:  "Compras › Pedidos",
		Caminho: "/compras/pedidos", Acesso: "COMPRAS_VISUALIZAR",
		Texto: "Compras › Pedidos: os pedidos de compra aos fornecedores, do rascunho ao recebimento.\n- Novo: botão \"Novo pedido\" → Fornecedor (com o Financeiro, sugere os fornecedores cadastrados), itens (com o Estoque, escolha o material; o total sai sozinho), frete, desconto, previsão de entrega, obra (centro de custo), local de entrega e condições de pagamento.\n- Situações: Rascunho (dá para editar e excluir) → Aprovado (\"Aprovar\": pronto para mandar ao fornecedor) → Recebido; Cancelado a partir do rascunho ou do aprovado.\n- Imprimir: no pedido, \"Imprimir pedido\" abre a folha com o logo e os dados da empresa para mandar ao fornecedor (ou salvar em PDF).\n- Receber: no pedido aprovado, \"Receber\" → data em que chegou e nº da nota. Com o Estoque, \"Dar entrada no Estoque\" grava a entrada com nota no local escolhido (todos os itens precisam estar ligados a um material) e, com o Financeiro, \"Gerar conta a pagar\" cria as parcelas. Sem isso, o pedido só fica como recebido.\n- Atrasado: o aprovado com a previsão de entrega vencida aparece em destaque; o filtro \"Só os atrasados\" mostra só eles.\n- Duplicar copia um pedido para fazer outro parecido.\n- A LIA não cria pedido de compra: é nesta tela.",
	},
	{
		Modulo: "COMPRAS", Codigo: "COMPRAS.COTACOES",
		Titulo:  "Compras › Cotações",
		Caminho: "/compras/cotacoes", Acesso: "COMPRAS_VISUALIZAR",
		Texto: "Compras › Cotações: pedir preço a vários fornecedores (até 6) e comparar.\n- Nova: botão \"Nova cotação\" → o que está sendo cotado, os itens com a quantidade, os fornecedores e, se quiser, até quando eles respondem.\n- Preços: na cotação, digite o preço de cada item que cada fornecedor mandou, o frete e o prazo de entrega. O comparativo marca o menor preço de cada item e o fornecedor mais barato no total (só conta quem cotou todos os itens).\n- Gerar pedido: escolha o fornecedor e clique em \"Gerar pedido\": vira um pedido em rascunho com os preços dele, e a cotação fecha.\n- O ModuLIA não manda a cotação ao fornecedor: peça o preço por e-mail ou WhatsApp e digite a resposta aqui.",
	},
	{
		Modulo: "CONTRATOS", Codigo: "CONTRATOS.CONTRATOS",
		Titulo:  "Contratos › Contratos",
		Caminho: "/contratos/contratos", Acesso: "CONTRATOS_VISUALIZAR",
		Texto: "Contratos: contratos com clientes, fornecedores e parceiros.\n- Lista: Buscar e filtros Tipo (Cliente, Fornecedor, Parceiro, Outro) e Situação (A iniciar, Vigente, A vencer, Vencido, Encerrado). Clique no contrato para abrir o detalhe.\n- Novo: botão \"Novo contrato\" → Tipo, Do que se trata, Com quem (nome ou razão social; com o Financeiro, sugere os fornecedores e clientes cadastrados), Começa em e Termina em (vazio = sem data para terminar), Valor e Periodicidade do valor → Salvar. Em \"Mais detalhes\": CPF ou CNPJ e e-mail, Índice de reajuste, Renovação automática (Renovar por meses), aviso de vencimento (Avisar quantos dias antes do fim, E-mail extra para o aviso) e Observações.\n- No detalhe: Editar, Renovar (nova data de fim e, se quiser, novo valor), Registrar aditivo, Aplicar reajuste, Encerrar (data do encerramento e motivo) e a aba Histórico.\n- Anexos, no detalhe: \"Anexar PDF\" (contrato assinado e outros documentos, até 10 MB cada).\n- Avisos por e-mail: nos dias antes do fim (vencimento) e antes da data-base do reajuste, para quem edita contratos e para o e-mail extra do contrato.",
	},
	{
		Modulo: "CONTRATOS", Codigo: "CONTRATOS.REAJUSTE_E_ADITIVOS",
		Titulo:  "Contratos › Reajuste, aditivos e histórico",
		Caminho: "/contratos/contratos", Acesso: "CONTRATOS_VISUALIZAR",
		Texto: "Contratos › Reajuste, aditivos e histórico (no detalhe do contrato).\n- Reajuste anual: contrato com valor e Índice de reajuste (IPCA, IGP-M, INPC ou Outro) mostra \"Próximo reajuste em\" (aniversário do início), na lista e no detalhe. \"Aplicar reajuste\" abre o percentual sugerido (IPCA, IGP-M ou INPC acumulado em 12 meses, da série do Banco Central) já preenchido e editável, com o valor atual → o novo. Com índice Outro, ou se o índice não puder ser consultado agora, digite o percentual. O ModuLIA nunca aplica o reajuste sozinho: nos dias de aviso antes da data-base chega um e-mail com o percentual e o valor sugeridos.\n- Registrar aditivo: data de assinatura, descrição do que o termo aditivo muda (obrigatória) e, se mudar, nova data de fim e/ou novo valor; aditivo só de texto também vale. É o caminho recomendado para mudar prazo ou valor (Editar não guarda o antes e o depois).\n- Histórico: aditivos, reajustes e renovações (à mão ou automáticas), do mais recente ao mais antigo, com data, valor e fim antes e depois, percentual do reajuste e quem fez (Sistema = renovação automática).",
	},
	{
		Modulo: "CONTRATOS", Codigo: "CONTRATOS.CENTRO_DE_CUSTO_E_FINANCEIRO",
		Titulo:  "Contratos › Obra e contas no financeiro",
		Caminho: "/contratos/contratos", Acesso: "CONTRATOS_VISUALIZAR",
		Texto: "Com o Financeiro também contratado:\n- Obra: no cadastro do contrato, escolha a Obra (centro de custo); na lista de contratos dá para filtrar por obra. As contas lançadas do contrato entram no resultado e no orçado × realizado da obra.\n- \"Lançar no financeiro\": no contrato aberto e com valor, cria as contas de uma vez — uma por período (mensal, trimestral, semestral, anual) até o fim do contrato (prazo indeterminado: um ano; valor único: dividido no número de parcelas escolhido), a receber de cliente ou a pagar a fornecedor, com a parte como fornecedor ou cliente e a categoria escolhida (padrão \"Contratos\"). Dá para mudar o 1º vencimento e o número de parcelas.\n- O contrato mostra quantas contas tem no financeiro, o pago e o pendente e o próximo vencimento. Depois de renovar ou fazer um aditivo de prazo, \"Lançar no financeiro\" continua da parcela seguinte à última já lançada, até o fim do contrato, sem repetir vencimento. No contrato de prazo indeterminado, pague ou cancele antes as contas em aberto.\n- Lançar exige o acesso de edição dos Contratos.",
	},
	{
		Modulo: "EMPRESA", Codigo: "EMPRESA.MINHA_EMPRESA",
		Titulo:  "Minha empresa",
		Caminho: "/minha-empresa", Acesso: "MINHA_EMPRESA_VISUALIZAR",
		Texto: "Configurações › Minha empresa (tela do administrador).\n- Dados da empresa: Razão social, Nome fantasia, Telefone e Endereço (digite o CEP e o resto vem preenchido); clique em \"Salvar alterações\".\n- CNPJ: quem começou pelo teste grátis informa o CNPJ aqui, e ele é obrigatório para assinar um plano. Depois de salvo, o CNPJ não muda.\n- Logo: o logo da empresa sai nas propostas, nos boletins e nos recibos.",
	},
	{
		Modulo: "ESTOQUE", Codigo: "ESTOQUE.MATERIAIS",
		Titulo:  "Estoque › Materiais",
		Caminho: "/estoque/materiais", Acesso: "ESTOQUE_VISUALIZAR",
		Texto: "Estoque › Materiais: o que a empresa guarda, com o saldo somado em todos os locais.\n- Cadastrar: \"Adicionar material\" → Nome, Unidade (saco, metro, litro, peça...), Código \t\t\t\t\t\t(opcional) e Estoque mínimo (opcional: abaixo dele o material ganha o selo \"Abaixo do \t\t\t\t\t\tmínimo\") → Salvar.\n- Filtros: Buscar (nome ou código), Situação (Ativos, Inativos, Todos) e Estoque (Todos, Com \t\t\t\t\t\tsaldo, Abaixo do mínimo). Clicar no nome abre os Saldos daquele material.\n- Editar e Excluir na linha. Material com movimentações não se exclui: desative (Ativo \t\t\t\t\t\tdesligado) para ele não aparecer em movimentações novas.",
	},
	{
		Modulo: "ESTOQUE", Codigo: "ESTOQUE.MOVIMENTACOES",
		Titulo:  "Estoque › Movimentações",
		Caminho: "/estoque/movimentacoes", Acesso: "ESTOQUE_VISUALIZAR",
		Texto: "Estoque › Movimentações: tudo que entrou, saiu ou mudou de lugar, do mais recente \t\t\t\t\t\tpara o mais antigo.\n- Registrar: \"Nova movimentação\" → escolha Entrada (chegou material), Saída (usado, vendido, \t\t\t\t\t\tperdido), Transferência (de um local para outro: De e Para) ou Ajuste (contagem: informe o \t\t\t\t\t\tSaldo contado e o sistema grava a diferença) → Material, Local, Quantidade, Data e, se quiser, \t\t\t\t\t\tCusto unitário (na entrada) e Observação → Salvar.\n- Saída maior que o saldo do local não é aceita: o aviso mostra quanto há.\n- Filtros: Tipo, Material e Local.\n- Movimentação não se edita: \"Cancelar\" na linha desfaz no saldo (a linha fica marcada) e depois registre de novo. Se o material veio de uma entrada com nota, ele pergunta: só este material (a conta a pagar da nota não muda; acerte em Financeiro › Contas) ou a entrada inteira, que cancela todos os materiais e as contas a pagar em aberto da nota. Nota com conta já paga não é cancelada inteira.",
	},
	{
		Modulo: "ESTOQUE", Codigo: "ESTOQUE.SALDOS",
		Titulo:  "Estoque › Saldos",
		Caminho: "/estoque/saldos", Acesso: "ESTOQUE_VISUALIZAR",
		Texto: "Estoque › Saldos: quanto há de cada material em cada local (só consulta).\n- Abre em \"Com saldo\". Filtros: Local e, em \"Mais filtros\", Material.\n- O saldo só muda pelas Movimentações (entrada, saída, transferência, ajuste).",
	},
	{
		Modulo: "ESTOQUE", Codigo: "ESTOQUE.LOCAIS",
		Titulo:  "Estoque › Locais",
		Caminho: "/estoque/locais", Acesso: "ESTOQUE_VISUALIZAR",
		Texto: "Estoque › Locais: onde o material fica (depósito, obra, loja, veículo).\n- Cadastrar: \"Adicionar local\" → Nome e Descrição (opcional) → Salvar.\n- Editar e Excluir na linha. Local com movimentações não se exclui: desative (Ativo desligado).",
	},
	{
		Modulo: "FINANCEIRO", Codigo: "FINANCEIRO.RESUMO",
		Titulo:  "Financeiro › Resumo",
		Caminho: "/financeiro/resumo", Acesso: "FINANCEIRO_VISUALIZAR",
		Texto: "Financeiro › Resumo: a visão geral do dinheiro da empresa, em gráficos.\n- No alto, o Centro de custo (todos ou um) e o Período: botão com Mês atual, 3 meses, 6 meses, Ano ou \"Escolher as datas\" (De e Até).\n- Totais do período: Receitas, Despesas e Saldo.\n- Gráficos: Receitas × despesas (barras) e o Saldo ao longo do período (linha).\n- \"Por categoria\": para onde foi o dinheiro no período (despesas e receitas somadas por categoria, o pago e o pendente), da maior para a menor.\n- Sem lançamentos no período, \"Ir para as contas\" leva à tela de Contas.",
	},
	{
		Modulo: "FINANCEIRO", Codigo: "FINANCEIRO.CONTAS",
		Titulo:  "Financeiro › Contas",
		Caminho: "/financeiro/contas", Acesso: "FINANCEIRO_VISUALIZAR",
		Texto: "Financeiro › Contas: o que a empresa tem a receber e a pagar, numa lista só, por vencimento. É a tela de entrada do Financeiro.\n- Filtros no alto: Período (botão com Mês atual, 3 meses, 6 meses, Ano ou \"Escolher as datas\"; no mês, as setas trocam de mês), Tipo (Todos, A receber ou A pagar), Situação (Pendentes, o padrão, Pagos ou Todos) e Centro de custo (todos, Geral da empresa ou um). Pendente vencido aparece como Atrasado. \"Limpar filtros\" volta ao padrão.\n- \"Calendário\": o que entra e o que sai em cada dia do mês. Embaixo dos filtros, o que sobra no período.\n- Novo: botão \"Novo lançamento\" → Tipo (Receita ou Despesa), Valor, Descrição, Categoria (escolha uma do cadastro ou digite uma nova), Vencimento, Fornecedor ou cliente e o Centro de custo (se for de um) → salvar. Em \"Mais detalhes\" (opcionais): Competência (o mês a que a conta se refere; vazio = o mês do vencimento), Forma de pagamento (Pix, Boleto, Dinheiro, Cartão...), Desconto, Acréscimo (juros, multa) e Etiquetas (palavras livres, até 10, para achar e separar contas; sugere as já usadas). Em \"Repetir?\": Recorrente (Mensal ou Anual, a partir do 1º vencimento que você escolher; as próximas aparecem sozinhas na lista, e a que vencer sem pagar fica como Atrasado até ser paga ou dispensada) ou Parcelado (número de parcelas e se o valor é o total ou o de cada parcela; vira uma conta por mês, \"Descrição (1/3)\", \"(2/3)\"...).\n- Dar baixa: botão \"Recebi\" (receita) ou \"Paguei\" (despesa) na linha; ali dá para informar o desconto, os juros ou multa, a forma de pagamento e o caixa ou banco. Os totais usam o valor pago.\n- Na linha também: Editar (só pendente), Cancelar e, na paga, Desfazer pagamento ou Desfazer recebimento (volta a ficar em aberto, o valor sai do saldo e dos totais pagos, e os comprovantes ficam; na compra no cartão, desfaça o da fatura). Num recorrente: Dispensar só esta data (as outras continuam) ou Desativar recorrência (saem todas as não pagas, também as atrasadas). Numa parcela: Cancelar parcelas restantes (as pagas ficam).\n- Criar, editar e dar baixa exigem o acesso de edição do Financeiro.",
	},
	{
		Modulo: "FINANCEIRO", Codigo: "FINANCEIRO.CONTAS_MAIS",
		Titulo:  "Financeiro › Contas: comprovantes, planilha e aviso",
		Caminho: "/financeiro/contas", Acesso: "FINANCEIRO_VISUALIZAR",
		Texto: "Mais da tela Financeiro › Contas:\n- Comprovantes: o clipe na linha anexa a nota, o boleto ou a foto do recibo (PDF, JPG, PNG ou WebP, até 10 MB, até 10 por conta), também depois de paga; dali dá para baixar e excluir.\n- \"Exportar\": baixa uma planilha (CSV, abre no Excel) com as contas dos filtros da tela, para o contador.\n- \"Aviso por e-mail\": cada pessoa escolhe se quer receber, uma vez por dia, as contas atrasadas e as que vencem nos próximos dias (de 0 a 30; padrão 3). Começa desligado; quem só visualiza também pode ligar o seu.\n- Filtros também por Fornecedor ou cliente, Categoria, Forma de pagamento e Etiqueta, e o período pode valer pelo vencimento ou pela competência (\"Datas por\").",
	},
	{
		Modulo: "FINANCEIRO", Codigo: "FINANCEIRO.CENTROS_DE_CUSTO",
		Titulo:  "Financeiro › Centros de custo",
		Caminho: "/financeiro/centros-de-custo", Acesso: "FINANCEIRO_VISUALIZAR",
		Texto: "Financeiro › Centros de custo: separe as contas por obra, pelo escritório, por veículo ou equipamento (ou outro grupo) e veja quanto cada um recebeu, gastou e deu de resultado.\n- Novo: botão \"Novo centro de custo\" → Tipo (Obra, Escritório, Veículo ou equipamento, Outro) e Nome (obrigatório e sem repetir); numa Obra também Cliente, Endereço, Início, Fim e Valor contratado → salvar.\n- Ligar dinheiro ao centro de custo: ao registrar uma conta (receita ou despesa), escolha o Centro de custo. Deixe \"Geral da empresa\" para o que não é de nenhum. Num lançamento recorrente, o centro escolhido vale para todas as ocorrências.\n- Resultado: abra o centro de custo para ver o que já foi recebido e o que falta receber, o que já foi gasto e o que falta pagar, e o Resultado (receitas − despesas: lucro ou prejuízo). Lançamentos cancelados não entram.\n- Em Contas, dá para filtrar por centro de custo ou só os gerais da empresa.\n- Orçamento (orçado × realizado): no centro de custo, \"Editar orçamento\" → uma linha por categoria com o valor previsto. A tabela mostra, por categoria, o orçado, o pago, o que falta pagar e o saldo (em vermelho quando estourou); gasto numa categoria sem orçamento aparece como \"Fora do orçamento\".\n- Terminou (uma obra entregue): edite e marque a Situação como Concluído (ou Cancelado). Só dá para excluir um centro de custo sem lançamentos.\n- Criar, editar e excluir exigem o acesso de edição do Financeiro.",
	},
	{
		Modulo: "FINANCEIRO", Codigo: "FINANCEIRO.FORNECEDORES_E_CLIENTES",
		Titulo:  "Financeiro › Fornecedores e clientes",
		Caminho: "/financeiro/fornecedores-e-clientes", Acesso: "FINANCEIRO_VISUALIZAR",
		Texto: "Financeiro › Fornecedores e clientes: com quem a empresa compra e para quem vende (o depósito, o empreiteiro, a construtora que paga as medições).\n- Novo: botão \"Novo fornecedor ou cliente\" → Nome (obrigatório e sem repetir), Tipo (Fornecedor, Cliente ou Os dois), CPF ou CNPJ, Telefone, E-mail e Observações (ex.: chave Pix).\n- Abrir um deles mostra quanto já foi pago e recebido e quanto falta pagar (\"quanto devo ao depósito?\") e receber, e leva às contas dele.\n- Na conta (Novo lançamento), escolha o Fornecedor ou cliente; em Contas, filtre por ele.\n- Só dá para excluir quem não tem contas; para tirar das sugestões, desative.\n- Criar, editar e excluir exigem o acesso de edição do Financeiro.",
	},
	{
		Modulo: "FINANCEIRO", Codigo: "FINANCEIRO.CATEGORIAS",
		Titulo:  "Financeiro › Categorias",
		Caminho: "/financeiro/categorias", Acesso: "FINANCEIRO_VISUALIZAR",
		Texto: "Financeiro › Categorias: a lista das categorias das contas (Material, Mão de obra, Medição...). Uma categoria nova digitada numa conta entra aqui sozinha, e \"material\" vira a \"Material\" que já existe, para o relatório por categoria não se dividir.\n- Renomear vale também para as contas antigas. Desativar tira das sugestões. Excluir só a que nenhuma conta usa.\n- Tipo: Despesa, Receita ou as duas (onde ela aparece como sugestão).\n- Criar, editar e excluir exigem o acesso de edição do Financeiro.",
	},
	{
		Modulo: "IDENTIDADE_ACESSO", Codigo: "IDENTIDADE_ACESSO.USUARIOS",
		Titulo:  "Usuários",
		Caminho: "/configuracoes/usuarios", Acesso: "USUARIOS_VISUALIZAR",
		Texto: "Configurações › Usuários (menu Configurações, embaixo no menu lateral; tela do administrador).\n- Criar: botão \"Novo usuário\" → Nome completo, E-mail (é com ele que a pessoa entra) e Senha inicial; escolha o perfil (Administrador, Financeiro ou Só consulta) ou \"Personalizado\" para marcar Ver ou Editar em cada tela (\"Editar\" já marca \"Ver\") → salvar. Repasse o e-mail e a senha à pessoa.\n- Na lista, cada pessoa aparece com o perfil (ou \"Personalizado\" e quantas telas).\n- Mudar acessos, nome ou e-mail: botão Editar na linha da pessoa → altere → salvar. Se trocar o e-mail, a pessoa passa a entrar com o novo. Os acessos novos valem em até 15 minutos (ou no próximo login).\n- Inativar: botão Inativar na linha (a pessoa perde o acesso em até 1 minuto); \"Ativar\" devolve. O plano pode limitar quantos usuários ativos a empresa tem.\n- Resetar senha: botão Resetar senha na linha → aparece uma senha provisória uma única vez (\"Copiar senha\"); repasse à pessoa, que define a dela no próximo login.\n- Buscar por nome ou e-mail e filtrar pela Situação.\n- Ninguém inativa a si mesmo, e a empresa precisa ter sempre alguém ativo que edite Usuários. Quem veio de outra empresa da conta só muda o e-mail e a senha na empresa dela; aqui dá para mudar os acessos ou \"Remover desta empresa\".",
	},
	{
		Modulo: "IDENTIDADE_ACESSO", Codigo: "IDENTIDADE_ACESSO.PERFIL",
		Titulo:  "Meu perfil",
		Caminho: "/perfil", Acesso: "",
		Texto: "Meu perfil: clique no seu nome, no pé do menu lateral.\n- Seus dados: nome, e-mail com que você entra (dá para trocar; o novo precisa ser confirmado pelo link que chega nele) e perfil.\n- Aparência: escolha entre claro e escuro (fica guardado neste navegador).\n- Sessões: \"Sair de todos os dispositivos\" encerra todas as suas sessões, inclusive esta (use se deixou o sistema aberto em outro aparelho ou suspeita de acesso indevido); depois, entre de novo em cada aparelho.\n- Para sair só deste navegador, use o botão \"Sair\", ao lado do seu nome.\n- A sessão termina depois de 1 hora sem uso ou 8 horas depois de entrar, o que vier primeiro; aí é preciso entrar de novo.",
	},
	{
		Modulo: "IDENTIDADE_ACESSO", Codigo: "IDENTIDADE_ACESSO.SENHA",
		Titulo:  "Esqueci ou quero trocar a senha",
		Caminho: "", Acesso: "",
		Texto: "- Esqueceu: na tela de entrada, clique em \"Esqueceu a senha?\", informe o e-mail com que você entra e abra o link que chega nele (vale 30 minutos e uma vez só; o e-mail precisa estar confirmado em Meu perfil) para definir a nova senha. Não chegou? Confira o spam.\n- Trocar estando logado: saia e use \"Esqueceu a senha?\" na tela de entrada.\n- Sem acesso ao e-mail: o administrador da empresa usa \"Resetar senha\" em Configurações › Usuários e passa uma senha provisória; no próximo login você define a sua.",
	},
	{
		Modulo: "ORCAMENTOS", Codigo: "ORCAMENTOS.FUNIL",
		Titulo:  "Orçamentos › Funil",
		Caminho: "/orcamentos/funil", Acesso: "ORCAMENTOS_VISUALIZAR",
		Texto: "Orçamentos: os orçamentos que a empresa manda aos clientes, do rascunho ao ganho ou à perda.\n- Novo: botão \"Novo orçamento\" → Cliente, título ou obra, itens (descrição, unidade, quantidade e valor unitário; o total sai sozinho), desconto em reais, validade, condições e observações.\n- Quadro: as etapas Rascunho, Enviado, Em negociação, Ganho e Perdido. Arraste o cartão ou use \"Mover\". Em Perdido, informe o motivo. \"Lista\" mostra os mesmos orçamentos em tabela.\n- Próximo contato: marque a data para retornar ao cliente; o filtro Contato mostra os de hoje e os atrasados.\n- Duplicar: copia um orçamento para fazer outro parecido.\n- Proposta: abra o orçamento e clique em \"Proposta\" para imprimir ou salvar em PDF, com o logo e os dados da empresa.\n- Ganhou: no orçamento, \"Criar contrato\" cria o contrato com os dados dele e, com o Financeiro, pode abrir também a obra.\n- A LIA não cria orçamento: é nesta tela.\n- O orçamento que já virou contrato ou abriu a obra não é excluído nem muda de etapa ou de valor.",
	},
	{
		Modulo: "ORCAMENTOS", Codigo: "ORCAMENTOS.RESULTADOS",
		Titulo:  "Orçamentos › Ganhos e perdas",
		Caminho: "/orcamentos/resultados", Acesso: "ORCAMENTOS_VISUALIZAR",
		Texto: "Orçamentos › Ganhos e perdas: quantos orçamentos a empresa ganhou e perdeu no período, a taxa de conversão, por que perdeu e para quais concorrentes.",
	},
	{
		Modulo: "ORCAMENTOS", Codigo: "ORCAMENTOS.MODELO",
		Titulo:  "Orçamentos › Modelo",
		Caminho: "/orcamentos/modelo", Acesso: "ORCAMENTOS_VISUALIZAR",
		Texto: "Orçamentos › Modelo: os textos que já vêm em todo orçamento novo (condições, observações e os dias de validade) e o rodapé da proposta.",
	},
	{
		Modulo: "LIA", Codigo: "LIA.ASSISTENTE",
		Titulo:  "LIA, a assistente",
		Caminho: "", Acesso: "",
		Texto: "A LIA é a assistente do ModuLIA: o botão flutuante no canto da tela abre a conversa com ela.\n- Sem licença: qualquer pessoa da empresa pergunta como usar o sistema (telas, configurações, passo a passo), com um limite diário de pedidos por empresa.\n- Com a licença, cada pedido gasta 1 do saldo da LIA: o plano dá um saldo de pedidos por mês, que renova todo dia 1º e não acumula. Quem gastar tudo compra um pacote extra de pedidos, que soma no saldo e vale 12 meses. O saldo aparece na conversa com a LIA.\n- Com a licença da LIA, quem tem o acesso \"LIA\" também pede ações em texto (ex.: \"lançar uma despesa de R$ 130 para fevereiro\", \"cadastrar um contrato com a ACME\"): conta, movimentação de estoque e material ela lança na hora e mostra o que gravou, com o botão \"Desfazer\"; no contrato, ela abre o formulário preenchido para a pessoa revisar e salvar. Confira sempre o que ela lançou.\n- A licença é contratada pelo gestor da empresa; o administrador concede o acesso em Configurações › Usuários (Editar a pessoa). Sem a licença vale o limite diário da ajuda.\n- O texto dos pedidos não é guardado.",
	},
}

// acoes são as ações que a Lia pode propor, com o esquema do Command da rota que grava (ver esquemas.go).
var acoes = []Acao{
	{
		Codigo: "CONTRATOS.CRIAR_CONTRATO", Modulo: "CONTRATOS", Acesso: "CONTRATOS_EDITAR",
		Descricao:  "Cadastrar um contrato da empresa com um cliente, fornecedor ou parceiro (vigência, valor, renovação).",
		Instrucoes: "tipo: CLIENTE quando a empresa presta o serviço ou vende (recebe); FORNECEDOR quando contrata ou compra (paga). titulo: o objeto do contrato. parte.nome: a outra parte. Prazo em meses a partir do início → dataFim. Sem data de início dita, deixe faltando. Não preencha centroDeCustoId.",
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
		Codigo: "FINANCEIRO.REGISTRAR_CONTA", Modulo: "FINANCEIRO", Acesso: "FINANCEIRO_EDITAR",
		Descricao:  "Registrar um lançamento financeiro: uma despesa (conta a pagar) ou uma receita (valor a receber).",
		Instrucoes: "Leia o pedido inteiro e preencha TODOS os campos que ele disser, não só os obrigatórios. tipo: DESPESA para gasto, compra, conta, pagamento; RECEITA para venda, recebimento. descricao: o título curto da conta, com a 1ª letra maiúscula: o lugar, a pessoa ou a coisa (\"despesa de R$ 125 da padaria\" → Padaria; \"paguei 80 de gasolina no posto\" → Gasolina; \"despesa de financiamento do carro\" → Financiamento do carro); se disse o serviço ou o produto E o nome do cliente ou fornecedor, é o serviço ou produto (\"do cliente Maria, pintura\" → Pintura); nunca a frase inteira, nem o valor, nem \"recorrente\" ou o número de parcelas. valor: só o número (R$ 125 → 125; \"1.500\" → 1500; \"2 mil\" → 2000). repeticao: RECORRENTE quando disser recorrente, fixa, mensal, todo mês, todo dia 10, por mês, assinatura, toda semana, anual ou todo ano; PARCELADO quando disser o número de parcelas (\"em 10x\", \"48 parcelas de 1.500\", \"dividido em 3\"); senão NAO. Assunto que costuma repetir (aluguel, financiamento), sem a pessoa dizer que repete, é NAO. periodicidade: ANUAL só para todo ano, anual, por ano; MENSAL para mensal ou se não disser; outro intervalo NUNCA vira MENSAL: escreva o que a pessoa disse (toda semana → SEMANAL; a cada 15 dias → QUINZENAL; a cada 3 meses → TRIMESTRAL). Se ela corrigir no fim do pedido (\"toda semana. todo mês\"), vale o último. repeteAte: \"até dezembro\" → o último dia desse mês. parcelas: o número dito. valorEhDaParcela: true em \"10x de 200\", \"parcelas de 200\"; false em \"2.000 em 10x\". dataVencimento: a data dita (vence, pago, comprado); \"todo dia 10\" → o próximo dia 10 a partir de hoje, e diaDoMes: 10 (também no parcelado); sem data dita, use HOJE e não coloque em faltando. jaPago: true quando o dinheiro JÁ saiu ou JÁ entrou (\"paguei\", \"já paguei\", \"está pago\", \"paga ontem\", \"gastei\", \"fiz um pix\", \"passei no crédito\", \"recebi\", \"o cliente me pagou\"), e dataVencimento é o dia em que pagou ou recebeu; não preencha quando ainda vai pagar ou receber (\"tenho que pagar\", \"vence dia 10\", \"amanhã eu pago\", \"gastei 60, amanhã eu pago\"), nem quando não disse que pagou (\"despesa de 75 da padaria\", \"comprei\", \"vendi\"), nem no recorrente ou no parcelado. categoria: se a pessoa disse a categoria e ela está em \"Categorias da empresa\", use o nome EXATO da lista, mesmo que ela tenha falado com outra grafia, no singular ou no plural; se disse uma que não está lá, use a que ela disse, com a 1ª letra maiúscula. Se não disse, escolha da lista a que melhor serve ao assunto e ao tipo; só se nenhuma servir, deduza uma curta (padaria, mercado → Alimentação; posto, gasolina → Combustível; luz, água, internet → Contas de consumo; cimento, areia → Material; venda → Vendas). Não coloque em faltando, salvo se não der para deduzir. centroDeCusto: só se disse a obra, o veículo ou o centro (\"na obra do João\" → João; \"no centro Escritório\" → Escritório). fornecedorOuCliente: só se disse quem recebe ou quem paga (\"para o fornecedor Casa do Cimento\", \"do cliente Maria\"); em salário, diária ou vale de alguém, é essa pessoa (\"salário da Ana\" → Ana). formaDePagamento: \"no pix\" → PIX, \"no boleto\" → BOLETO, \"no crédito\" → CARTAO_CREDITO, \"no débito\" → CARTAO_DEBITO. competencia, desconto, acrescimo (juros, multa) e etiquetas: só se disse. Campo opcional que a pessoa não disse: não preencha e não coloque em faltando.",
		Esquema:    esquemaRegistrarConta,
	},
}
