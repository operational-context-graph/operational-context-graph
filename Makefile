SHELL       := /usr/bin/env bash
BIN_DIR     := bin
COVERAGE_DIR := $(CURDIR)/coverage
COVERAGE_THRESHOLD := 20

# Go modules discovery. Connectors carry the subdirectory prefix.
# TARGET_DIR = services/$(TARGET) resolves correctly for every target.
SERVICES   := $(patsubst services/%/go.mod,%,$(wildcard services/*/go.mod))
CONNECTORS := $(patsubst services/connectors/%/go.mod,connectors/%,$(wildcard services/connectors/*/go.mod))
TARGETS    := $(SERVICES) $(CONNECTORS)

# Resolved path for a single target. Used when TARGET is set.
TARGET_DIR = services/$(TARGET)

.PHONY: init build build-all run \
        vet vet-all test test-all test-coverage test-coverage-all lint lint-all tidy tidy-all tidy-check-all mocks \
        go-modules-json \
        proto-lint proto-format proto-generate \
        lint-sh \
        docker-build docker-build-all \
        require-target require-targets

# =============================================================================
# Workspace
# =============================================================================

# Set up the local Go workspace file. Not committed; run once after checkout.
# go.work is ignored by .gitignore so the workspace is local only.
# Always re-runs go work use to handle partial or outdated workspace files.
init:
	@if [ ! -f go.work ]; then \
		go work init; \
	fi
	go work use gen/go $(addprefix services/,$(TARGETS))

# =============================================================================
# Development
# =============================================================================

# Build one service. Requires TARGET=<name>, e.g. make build TARGET=data-ingestion
build: require-target
	$(MAKE) -C $(TARGET_DIR) build

# Build every service and connector.
build-all: require-targets
	@failed=0; \
	for s in $(TARGETS); do \
		echo "==> build $$s"; \
		$(MAKE) --no-print-directory build TARGET=$$s || failed=1; \
	done; \
	exit $$failed

# Run one service locally. Requires TARGET=<name>.
run: require-target
	$(MAKE) -C $(TARGET_DIR) run

# Vet one service. Requires TARGET=<name>.
vet: require-target
	$(MAKE) -C $(TARGET_DIR) vet

# Vet every service and connector.
vet-all: require-targets
	@failed=0; \
	for s in $(TARGETS); do \
		echo "==> vet $$s"; \
		$(MAKE) --no-print-directory vet TARGET=$$s || failed=1; \
	done; \
	exit $$failed

# Test one service. Requires TARGET=<name>.
test: require-target
	$(MAKE) -C $(TARGET_DIR) COVERAGE_DIR=$(COVERAGE_DIR) test

# Test every service and connector. Coverage profiles land in $(COVERAGE_DIR).
test-all: require-targets
	@failed=0; \
	for s in $(TARGETS); do \
		echo "==> test $$s"; \
		$(MAKE) --no-print-directory test TARGET=$$s || failed=1; \
	done; \
	exit $$failed

# Check coverage threshold for one service. Requires TARGET=<name>.
test-coverage: require-target
	$(MAKE) -C $(TARGET_DIR) COVERAGE_DIR=$(COVERAGE_DIR) COVERAGE_THRESHOLD=$(COVERAGE_THRESHOLD) test-coverage

# Check coverage threshold for every service and connector.
test-coverage-all: require-targets
	@failed=0; \
	for s in $(TARGETS); do \
		echo "==> test-coverage $$s"; \
		$(MAKE) --no-print-directory test-coverage TARGET=$$s || failed=1; \
	done; \
	exit $$failed

# Lint one service. Requires TARGET=<name>.
lint: require-target
	$(MAKE) -C $(TARGET_DIR) lint

# Lint every service and connector.
lint-all: require-targets
	@failed=0; \
	for s in $(TARGETS); do \
		echo "==> lint $$s"; \
		$(MAKE) --no-print-directory lint TARGET=$$s || failed=1; \
	done; \
	exit $$failed

# Tidy go.mod for one service. Requires TARGET=<name>.
tidy: require-target
	$(MAKE) -C $(TARGET_DIR) tidy

# Tidy go.mod for every module, including the shared gen/go stubs.
tidy-all: require-targets
	cd gen/go && go mod tidy
	@for s in $(TARGETS); do \
		echo "==> tidy $$s"; \
		$(MAKE) --no-print-directory tidy TARGET=$$s; \
	done

# Regenerate mocks for data-ingestion (requires mockery).
mocks:
	$(MAKE) -C services/data-ingestion mocks

# Build one service image. Requires TARGET=<bake-target>, e.g. make docker-build TARGET=data-ingestion
docker-build: require-target
	docker buildx bake --progress=plain $(TARGET)

# Build all service images.
docker-build-all:
	docker buildx bake --progress=plain

# =============================================================================
# CI
# =============================================================================

# Emit discovered Go module paths as a JSON array. Used by CI to drive matrix jobs.
# Output example: ["services/data-ingestion","services/connectors/inventory"]
go-modules-json: require-targets
	@echo $(addprefix services/,$(TARGETS)) | tr ' ' '\n' | jq -R . | jq -cs .

# Check that go.mod and go.sum are tidy (no changes after running go mod tidy).
# Fails if any module is out of sync; run make tidy-all to fix.
tidy-check-all: require-targets
	cd gen/go && go mod tidy && git diff --exit-code go.mod go.sum
	@failed=0; \
	for s in $(TARGETS); do \
		echo "==> tidy-check $$s"; \
		( cd $(CURDIR)/services/$$s && go mod tidy && git diff --exit-code go.mod go.sum ) || failed=1; \
	done; \
	exit $$failed

# =============================================================================
# Protobuf
# =============================================================================

proto-lint:
	buf lint

proto-format:
	buf format -w

# Regenerate Go stubs under gen/go from proto sources.
proto-generate:
	buf generate

# =============================================================================
# Shell scripts
# =============================================================================

# Lint every shell script under scripts/ with shellcheck.
lint-sh:
	@command -v shellcheck >/dev/null || { \
		echo "ERROR: shellcheck not found. Install it (apt-get install shellcheck) or see https://github.com/koalaman/shellcheck#installing"; \
		exit 1; \
	}
	shellcheck scripts/*.sh

# =============================================================================
# Guards
# =============================================================================

require-target:
	@test -n "$(TARGET)" || { \
		echo "ERROR: TARGET is required. Example: make $(MAKECMDGOALS) TARGET=telemetry-store"; \
		echo "       Available targets: $(TARGETS)"; \
		exit 1; \
	}

require-targets:
	@test -n "$(TARGETS)" || { \
		echo "ERROR: no targets found under services/*/go.mod"; \
		echo "       Run make from the repo root and ensure each service has a go.mod"; \
		exit 1; \
	}

# =============================================================================
# OCM Bundle Pipeline
# =============================================================================
# Entry points sharing scripts/ocm-bundle.sh (build → package → inspect → sign → verify):
#
#   make ocm-build              — build and sign from pre-pulled OCI tarballs in
#                                 bin/images/; VERSION must be supplied. Used by
#                                 the dev CI job (untagged HEAD, dev version).
#   make ocm-release-preflight  — release guard: verifies HEAD is tagged vVERSION
#                                 and working tree is clean. Run before ocm-reversion
#                                 in the release workflow.
#   make ocm-dev                — local path: builds images via docker buildx bake
#                                 first, then runs the same pipeline script.
#   make ocm-test               — tests the OCM scripts end to end with synthetic images
#                                 and a local registry. Needs ocm at the version ci.yml pins,
#                                 helm, yq, jq and python3. See scripts/ocm-test.sh.
#
# For the release workflow, scripts/ocm-reversion.sh re-versions the dev CTF from
# GHCR rather than rebuilding from source.
#
# Required env:
#   SIGN_KEY     - path to RSA private key PEM (default: /tmp/ocg-signing-key.pem)
#
# Usage:
#   CI (dev):     VERSION=0.0.0-dev.DATE-SHA SIGN_KEY=/run/secrets/ocg.key make ocm-build
#   CI (release): scripts/ocm-reversion.sh <dev-version> <release-version> <registry>
#   Local (dev):  SKIP_SIGN=1 make ocm-dev                # unsigned; no key needed
#   Local (dev):  SIGN_KEY=.ocm/ocg.key make ocm-dev     # signed with local key

.NOTPARALLEL:

SIGN_KEY     ?= /tmp/ocg-signing-key.pem
# Every ociImage resource of .ocm/component-constructor.yaml. Recursive, so only
# the targets that use it run scripts/ocm-services.sh.
OCM_SERVICES  = $(shell scripts/ocm-services.sh)
DEV_VERSION  ?= 0.0.0

.PHONY: ocm-build ocm-release-preflight ocm-dev ocm-dev-images ocm-test

# ---------------------------------------------------------------------------
# ocm-release-preflight: release guard — run before ocm-build in release CI.
# Checks that HEAD is tagged with a matching vX.Y.Z tag and the working tree
# is clean. Keeps these constraints out of ocm-build so the same target works
# for both the dev CI job (untagged HEAD) and the release workflow.
# ---------------------------------------------------------------------------

ocm-release-preflight:
	@test -n "$(VERSION)" || { \
	  echo "ERROR: VERSION is required. Example: make ocm-release-preflight VERSION=1.2.3"; exit 1; \
	}
	@git describe --tags --exact-match HEAD 2>/dev/null | grep -qxF "v$(VERSION)" || { \
	  echo "ERROR: HEAD is not tagged v$(VERSION)"; \
	  echo "       current tags at HEAD: $$(git tag --points-at HEAD | tr '\n' ' ')"; \
	  exit 1; \
	}
	@test -z "$$(git status --porcelain)" || { \
	  echo "ERROR: working tree is dirty:"; git status --porcelain; exit 1; \
	}
	@echo "ocm-release-preflight: OK (VERSION=$(VERSION), HEAD tagged v$(VERSION), tree clean)"

# ---------------------------------------------------------------------------
# ocm-build: build and sign the OCM bundle.
# OCI tarballs must already be in bin/images/ (pulled by pull-images in CI).
# VERSION must be supplied by the caller; no git-tag or clean-tree guard here
# so this target works for both dev CI builds (untagged HEAD) and releases.
# Run make ocm-release-preflight first when building a release.
# ---------------------------------------------------------------------------

ocm-build:
	@test -n "$(VERSION)" || { \
	  echo "ERROR: VERSION is required. Example: make ocm-build VERSION=1.2.3"; exit 1; \
	}
	SIGN_KEY="$(SIGN_KEY)" scripts/ocm-bundle.sh "$(VERSION)"

# ---------------------------------------------------------------------------
# ocm-dev-images: build all service images locally and export as OCI layout tars
# ---------------------------------------------------------------------------

ocm-dev-images:
	@test -n "$(OCM_SERVICES)" || { echo "ERROR: no services found in .ocm/component-constructor.yaml"; exit 1; }
	@command -v docker >/dev/null 2>&1 || { echo "ERROR: docker: not found"; exit 1; }
	@# Ensure a docker-container builder exists; the default docker driver does
	@# not support OCI layout output.
	@docker buildx inspect ocm-builder >/dev/null 2>&1 || \
	  docker buildx create --name ocm-builder --driver docker-container >/dev/null
	@mkdir -p bin/images
	@echo "dev-images: building and exporting OCI layout tars via docker buildx bake..."
	@for svc in $(OCM_SERVICES); do \
	  echo "  building $$svc → bin/images/$$svc.oci.tar"; \
	  BUILDX_BAKE_ENTITLEMENTS_FS=0 VERSION=$(DEV_VERSION) docker buildx bake "$$svc" \
	    --builder ocm-builder \
	    --set "$$svc.output=type=oci,dest=bin/images/$$svc.oci.tar" \
	    --progress=plain; \
	  test -s "bin/images/$$svc.oci.tar" || { echo "ERROR: $$svc: output tar is empty"; exit 1; }; \
	done
	@echo "dev-images: OK"

# ---------------------------------------------------------------------------
# ocm-dev: local entry point — builds images then runs the pipeline script
# ---------------------------------------------------------------------------

ocm-dev: ocm-dev-images
	$(MAKE) ocm-build VERSION="$(DEV_VERSION)"

# ---------------------------------------------------------------------------
# ocm-test: hermetic test of the OCM scripts (no Docker, no GHCR, no secrets)
# ---------------------------------------------------------------------------

ocm-test:
	scripts/ocm-test.sh
