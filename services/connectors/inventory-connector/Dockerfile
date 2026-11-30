# syntax=docker/dockerfile:1@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183

# Build context must be the repository root so go.work resolves gen/go.
# Example: docker buildx build --platform linux/amd64 -t ghcr.io/operational-context-graph/inventory-connector:latest -f services/connectors/inventory-connector/Dockerfile .
# Via Bake:  docker buildx bake inventory-connector

ARG GO_IMAGE="golang:1.27.4@sha256:5f1b98fa02fe396ebce2a0227a0e08309e11792915b9dd2e1f71053d7e7e6666"
ARG DISTROLESS_IMAGE="gcr.io/distroless/static-debian12@sha256:d75cdd72874d4790092fcb1b058493ecf6bb5bf2b2b897045b00ff01d91843f2"

FROM ${GO_IMAGE} AS build
WORKDIR /src

COPY gen/go/go.mod gen/go/go.sum gen/go/
COPY services/connectors/inventory-connector/go.mod services/connectors/inventory-connector/go.sum services/connectors/inventory-connector/
RUN go work init gen/go services/connectors/inventory-connector && go mod download 2>/dev/null

COPY gen/go/ gen/go/
COPY services/connectors/inventory-connector/ services/connectors/inventory-connector/
RUN CGO_ENABLED=0 go build -trimpath -o /out/inventory-connector \
    github.com/operational-context-graph/operational-context-graph/services/connectors/inventory-connector/cmd/connector

FROM ${DISTROLESS_IMAGE}
LABEL org.opencontainers.image.source=https://github.com/operational-context-graph/operational-context-graph
COPY --from=build /out/inventory-connector /usr/local/bin/inventory-connector
USER 1000:1000
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/inventory-connector"]
