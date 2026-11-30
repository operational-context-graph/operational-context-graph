# syntax=docker/dockerfile:1@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183

# Build context must be the repository root.
# Example: docker buildx build --build-arg VERSION=1.0.0 -t ghcr.io/operational-context-graph/inventory-store:1.0.0 -f services/inventory-store/Dockerfile .
# Via Bake:  docker buildx bake inventory-store
#
# Port:
#   8080 — HTTP API

ARG GO_IMAGE="golang:1.27.4@sha256:5f1b98fa02fe396ebce2a0227a0e08309e11792915b9dd2e1f71053d7e7e6666"
ARG DISTROLESS_IMAGE="gcr.io/distroless/static-debian12@sha256:d75cdd72874d4790092fcb1b058493ecf6bb5bf2b2b897045b00ff01d91843f2"
ARG VERSION=dev

FROM ${GO_IMAGE} AS build
ARG VERSION
WORKDIR /src

COPY services/inventory-store/go.mod services/inventory-store/go.sum services/inventory-store/
RUN cd services/inventory-store && go mod download

COPY services/inventory-store/ services/inventory-store/
RUN cd services/inventory-store && CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags="-s -w -X main.version=${VERSION}" \
    -o /out/inventory-store \
    ./cmd/inventory-store

# Goose stage — build the migration CLI independently so it does not affect go.mod.
FROM golang:1.27.4@sha256:5f1b98fa02fe396ebce2a0227a0e08309e11792915b9dd2e1f71053d7e7e6666 AS goose
RUN CGO_ENABLED=0 go install github.com/pressly/goose/v3/cmd/goose@v3.29.0

FROM ${DISTROLESS_IMAGE}
LABEL org.opencontainers.image.source=https://github.com/operational-context-graph/operational-context-graph
COPY --from=build /out/inventory-store /inventory-store
COPY --from=goose /go/bin/goose /usr/local/bin/goose
COPY services/inventory-store/internal/migrations/*.sql /migrations/
USER 1000:1000
EXPOSE 8080
ENTRYPOINT ["/inventory-store"]
