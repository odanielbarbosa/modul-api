# Backend do ModulAI em Go. Imagem final sem shell nem pacotes (distroless), usuário sem privilégio, ~20 MB.
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/api ./cmd/api

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/api /api
ARG VERSAO=dev
ENV TZ=America/Sao_Paulo MODUL_VERSAO=${VERSAO}
EXPOSE 8081 8082
USER nonroot:nonroot
ENTRYPOINT ["/api"]
