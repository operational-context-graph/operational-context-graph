SHELL        := /usr/bin/env bash -o pipefail
NAME         := $(notdir $(CURDIR))
COVERAGE_DIR ?= $(CURDIR)/coverage
SCRIPTS_DIR  := $(abspath $(dir $(lastword $(MAKEFILE_LIST)))../../../scripts)

LOCALBIN ?= $(CURDIR)/bin
$(LOCALBIN):
	mkdir -p "$(LOCALBIN)"

ENVTEST         ?= $(LOCALBIN)/setup-envtest
GOLANGCI_LINT   ?= $(LOCALBIN)/golangci-lint

GOLANGCI_LINT_VERSION ?= v2.13.1

#ENVTEST_VERSION is derived from the controller-runtime version in go.mod
ENVTEST_VERSION ?= $(shell go list -m -f '{{if .Replace}}{{.Replace.Version}}{{else}}{{.Version}}{{end}}' sigs.k8s.io/controller-runtime 2>/dev/null)

#ENVTEST_K8S_VERSION is derived from the k8s.io/api version in go.mod
ENVTEST_K8S_VERSION ?= $(shell go list -m -f '{{if .Replace}}{{.Replace.Version}}{{else}}{{.Version}}{{end}}' k8s.io/api 2>/dev/null | sed -E 's/^v?[0-9]+\.([0-9]+).*/1.\1/')

.PHONY: all
all: build

.PHONY: build
build:
	go build ./...

.PHONY: run
run:
	go run ./cmd/main.go

.PHONY: fmt
fmt:
	go fmt ./...

.PHONY: vet
vet:
	go vet ./...

.PHONY: test
test: setup-envtest
	mkdir -p $(COVERAGE_DIR)
	KUBEBUILDER_ASSETS="$$($(ENVTEST) use $(ENVTEST_K8S_VERSION) --bin-dir $(LOCALBIN) -p path)" \
		go test ./... -race -coverprofile=$(COVERAGE_DIR)/$(NAME).out

.PHONY: test-coverage
test-coverage:
	$(SCRIPTS_DIR)/check-coverage.sh $(COVERAGE_DIR)/$(NAME).out

.PHONY: lint
lint: $(GOLANGCI_LINT)
	"$(GOLANGCI_LINT)" run

.PHONY: lint-fix
lint-fix: $(GOLANGCI_LINT)
	"$(GOLANGCI_LINT)" run --fix

.PHONY: tidy
tidy:
	go mod tidy

.PHONY: setup-envtest
setup-envtest: $(ENVTEST)
	@"$(ENVTEST)" use $(ENVTEST_K8S_VERSION) --bin-dir $(LOCALBIN) -p path

$(ENVTEST): $(LOCALBIN)
	$(call go-install-tool,$(ENVTEST),sigs.k8s.io/controller-runtime/tools/setup-envtest,$(ENVTEST_VERSION))

$(GOLANGCI_LINT): $(LOCALBIN)
	$(call go-install-tool,$(GOLANGCI_LINT),github.com/golangci/golangci-lint/v2/cmd/golangci-lint,$(GOLANGCI_LINT_VERSION))

# go-install-tool installs a versioned binary into LOCALBIN, using a symlink to avoid re-downloading.
define go-install-tool
@[ -f "$(1)-$(3)" ] && [ "$$(readlink -- "$(1)" 2>/dev/null)" = "$(1)-$(3)" ] || { \
set -e; \
package=$(2)@$(3); \
echo "Downloading $${package}"; \
rm -f "$(1)"; \
GOBIN="$(LOCALBIN)" go install "$${package}"; \
mv "$(LOCALBIN)/$$(basename "$(1)")" "$(1)-$(3)"; \
} ; \
ln -sf "$$(realpath "$(1)-$(3)")" "$(1)"
endef
