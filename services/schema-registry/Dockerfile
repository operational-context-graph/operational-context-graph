# syntax=docker/dockerfile:1@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183

# Build context must be the repository root.
# Example: docker buildx build --build-arg VERSION=1.0.0 -f services/schema-registry/Dockerfile .
# Via Bake: docker buildx bake schema-registry

ARG GO_IMAGE="golang:1.27.4@sha256:5f1b98fa02fe396ebce2a0227a0e08309e11792915b9dd2e1f71053d7e7e6666"
ARG DISTROLESS_IMAGE="gcr.io/distroless/static-debian12@sha256:d75cdd72874d4790092fcb1b058493ecf6bb5bf2b2b897045b00ff01d91843f2"

FROM ${GO_IMAGE} AS build
WORKDIR /src
ENV GOWORK=off

COPY services/schema-registry/go.mod services/schema-registry/go.sum ./
RUN go mod download

COPY services/schema-registry/cmd/ cmd/
COPY services/schema-registry/internal/ internal/
COPY services/schema-registry/pkg/ pkg/
RUN CGO_ENABLED=0 GOOS=linux go build -mod=readonly -trimpath \
    -ldflags="-s -w" -o /out/ ./cmd/...

# Read the Goose version from this module; install its CLI with its own dependency graph.
# Include only the PostgreSQL driver required by the Schema Registry migrations.
FROM build AS goose
RUN CGO_ENABLED=0 go install -trimpath -ldflags="-s -w" \
    -tags='no_clickhouse no_libsql no_mssql no_mysql no_sqlite3 no_vertica no_ydb' \
    github.com/pressly/goose/v3/cmd/goose@"$(go list -m -f '{{.Version}}' github.com/pressly/goose/v3)"

FROM ${DISTROLESS_IMAGE}
LABEL org.opencontainers.image.source=https://github.com/operational-context-graph/operational-context-graph

ENV GOOSE_DRIVER=postgres
ENV GOOSE_MIGRATION_DIR=/migrations

COPY --from=build --chown=0:0 --chmod=0555 /out/ /usr/local/bin/
COPY --from=goose --chown=0:0 --chmod=0555 /go/bin/goose /usr/local/bin/goose
COPY --chown=0:0 services/schema-registry/migrations/*.sql /migrations/

USER 1000:1000
EXPOSE 8081
ENTRYPOINT ["/usr/local/bin/schema-introspection-api"]
