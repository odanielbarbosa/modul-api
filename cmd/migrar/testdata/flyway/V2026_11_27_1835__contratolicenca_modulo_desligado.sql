-- Módulos de negócio que o OPERADOR da plataforma desligou para todas as empresas, em tempo de execução (a tela
-- Módulos do operador, PUT /plataforma/modulos/{codigo}). Uma linha = desligado; ligar de novo apaga a linha. Mesmo
-- efeito do desligado por ambiente (modul.modulos.desligados): o catálogo (shared) junta os dois pela porta
-- ModulosDesligadosPeloOperador. Nada gravado é perdido: licenças e acessos ficam onde estão.
--
-- Configuração GLOBAL da plataforma (como contratolicenca.plano): sem empresa_id e sem RLS, só o grant da aplicação.
-- codigo = código do módulo no catálogo (como contratolicenca.licenca.modulo); código que saiu do build é ignorado.
SELECT public.conceder_ao_app('contratolicenca');

CREATE TABLE contratolicenca.modulo_desligado (
    codigo         VARCHAR(40)  PRIMARY KEY,
    desligado_em   TIMESTAMPTZ  NOT NULL,
    desligado_por  UUID
);
