# Backend do ModulAI em Go. Imagem final sem shell nem pacotes (distroless), usuário sem privilégio, ~25 MB.
# Três binários: /api (o servidor; "/api saude" é o healthcheck), /migrar (a cópia do Postgres do Java na virada:
# deploy/virada/migrar.sh) e /exportar (exportação das tabelas em JSON, usada
# pelo backup da VPS: deploy/backup/backup.sh).
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/api ./cmd/api \
	&& CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/exportar ./cmd/exportar \
	&& CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/migrar ./cmd/migrar

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/api /api
COPY --from=build /out/exportar /exportar
COPY --from=build /out/migrar /migrar
ARG VERSAO=dev
ENV TZ=America/Sao_Paulo MODUL_VERSAO=${VERSAO}
EXPOSE 8081 8082
USER nonroot:nonroot
ENTRYPOINT ["/api"]
