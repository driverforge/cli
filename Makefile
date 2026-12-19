# driverforge/cli Makefile

BINARY      := driverforge
MODULE      := github.com/driverforge/cli
BUILDINFO   := $(MODULE)/internal/buildinfo
DIST        := dist

# Version metadata stamped into the binary via -ldflags.
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)

LDFLAGS := -s -w \
	-X $(BUILDINFO).Version=$(VERSION) \
	-X $(BUILDINFO).Commit=$(COMMIT) \
	-X $(BUILDINFO).Date=$(DATE)

# Dev-stack endpoint overrides for `make build-dev` — point a locally built CLI
# at the dev stack (*.driverforge.test) so you don't have to set env vars each
# run. Override on the command line if your local URLs differ.
#
# `driverforge run` hands the broker address to the stub it deploys, so the
# broker must be one the controller can reach: this machine's LAN address, not
# localhost. DEV_HOST defaults to the address of the default-route interface.
# The dev agent (anvil-agent-dev.c4z) serves deploys on 9444 so it can run
# alongside a production agent, which keeps 9443. It keeps its settings and
# caches in driverforge-dev, so selecting a dev-stack organization or device
# doesn't change an installed release's.
AUTH_PKG     := $(MODULE)/internal/auth
USERCONFIG_PKG := $(MODULE)/internal/userconfig
ERRREPORT_PKG := $(MODULE)/internal/errreport
DRIVERFORGEAPI_PKG := $(MODULE)/internal/driverforgeapi
TELEMETRY_PKG := $(MODULE)/internal/telemetry
REMOTE4_PKG  := $(MODULE)/internal/remote4
CLI_PKG      := $(MODULE)/internal/cli
DEV_IFACE     ?= $(shell route -n get default 2>/dev/null | awk '/interface:/{print $$2}')
DEV_HOST      ?= $(shell ipconfig getifaddr $(DEV_IFACE) 2>/dev/null)
DEV_AUTH_URL  ?= https://auth.driverforge.test
DEV_GRAPH_URL ?= https://graph.driverforge.test/graphql
DEV_APP_URL   ?= https://dev.driverforge.test
DEV_CENTRIFUGO_URL ?= ws://localhost:8086/connection/websocket
DEV_MQTT_URL  ?= tcp://$(DEV_HOST):1883
DEV_AGENT_PORT ?= 9444
# Error reports from a dev build go to Sentry only when you give it a DSN
# (SENTRY_DSN, or DEV_SENTRY_DSN on the command line), tagged "development".
DEV_SENTRY_DSN ?= $(SENTRY_DSN)

DEV_LDFLAGS := $(LDFLAGS) \
	-X $(AUTH_PKG).AuthURL=$(DEV_AUTH_URL) \
	-X $(DRIVERFORGEAPI_PKG).GraphURL=$(DEV_GRAPH_URL) \
	-X $(TELEMETRY_PKG).AppURL=$(DEV_APP_URL) \
	-X $(TELEMETRY_PKG).CentrifugoURL=$(DEV_CENTRIFUGO_URL) \
	-X $(REMOTE4_PKG).BrokerURL=$(DEV_MQTT_URL) \
	-X $(CLI_PKG).agentPort=$(DEV_AGENT_PORT) \
	-X $(USERCONFIG_PKG).AppDir=driverforge-dev \
	-X $(ERRREPORT_PKG).SentryDSN=$(DEV_SENTRY_DSN) \
	-X $(ERRREPORT_PKG).Environment=development

# Platforms for `make release` (GOOS/GOARCH pairs).
PLATFORMS := darwin/arm64 darwin/amd64 linux/arm64 linux/amd64

# Install prefix for `make install-bin` (the end-user layout, like the curl installer).
PREFIX ?= /usr/local

# Where `make install-dev` places the dev binary — Go's bin dir, so it sits next
# to a `make install`-ed prod `driverforge` and is already on PATH.
GOBINDIR ?= $(shell go env GOBIN)
ifeq ($(strip $(GOBINDIR)),)
GOBINDIR := $(shell go env GOPATH)/bin
endif

.DEFAULT_GOAL := build

.PHONY: build
build: ## Build the driverforge binary for the host platform
	go build -trimpath -ldflags '$(LDFLAGS)' -o $(BINARY) ./cmd/driverforge

.PHONY: build-dev
build-dev: ## Build driverforge-dev pointed at the local dev stack (*.driverforge.test)
	@test -n "$(DEV_HOST)" || { echo "build-dev: no LAN address found; pass DEV_HOST=<this machine's address>" >&2; exit 1; }
	go build -trimpath -ldflags '$(DEV_LDFLAGS)' -o $(BINARY)-dev ./cmd/driverforge
	@echo "built $(BINARY)-dev → auth=$(DEV_AUTH_URL) graph=$(DEV_GRAPH_URL) mqtt=$(DEV_MQTT_URL) agent port=$(DEV_AGENT_PORT)"

.PHONY: install
install: ## Install driverforge into $GOBIN (or ~/go/bin) via go install
	go install -trimpath -ldflags '$(LDFLAGS)' ./cmd/driverforge

.PHONY: install-bin
install-bin: build ## Install the built binary to $(PREFIX)/bin (end-user layout; may need sudo)
	install -d "$(PREFIX)/bin"
	install -m 0755 "$(BINARY)" "$(PREFIX)/bin/$(BINARY)"

.PHONY: install-dev
install-dev: build-dev ## Install driverforge-dev (dev-stack build) into Go's bin dir, alongside the prod driverforge
	install -d "$(GOBINDIR)"
	install -m 0755 "$(BINARY)-dev" "$(GOBINDIR)/$(BINARY)-dev"
	@echo "installed $(GOBINDIR)/$(BINARY)-dev → auth=$(DEV_AUTH_URL) graph=$(DEV_GRAPH_URL) mqtt=$(DEV_MQTT_URL) agent port=$(DEV_AGENT_PORT)"
	@echo "run it as: $(BINARY)-dev   (your prod '$(BINARY)' is untouched)"

.PHONY: run
run: ## Build and run (use ARGS="build -e dev")
	go run -ldflags '$(LDFLAGS)' ./cmd/driverforge $(ARGS)

.PHONY: test
test: ## Run all tests
	go test ./...

.PHONY: cover
cover: ## Run tests with a coverage summary
	go test -cover ./...

.PHONY: vet
vet: ## Run go vet
	go vet ./...

.PHONY: vuln
vuln: ## Report reachable known vulnerabilities (govulncheck)
	go run golang.org/x/vuln/cmd/govulncheck@v1.8.0 ./...

.PHONY: fmt
fmt: ## Format all Go sources
	gofmt -w .

.PHONY: fmt-check
fmt-check: ## Fail if any Go source is not gofmt-clean
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "not gofmt-clean:"; echo "$$out"; exit 1; fi

.PHONY: tidy
tidy: ## Tidy go.mod/go.sum
	go mod tidy

.PHONY: qlty
qlty: ## Run the maintainability gate over files changed since main
	node scripts/qlty-gate.js

.PHONY: check
check: fmt-check vet test ## Run fmt-check, vet, and tests

.PHONY: release
release: ## Cross-compile binaries into $(DIST)/ for all PLATFORMS
	@mkdir -p $(DIST)
	@for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; \
		out=$(DIST)/$(BINARY)-$$os-$$arch; \
		echo "building $$out"; \
		GOOS=$$os GOARCH=$$arch CGO_ENABLED=0 \
			go build -trimpath -ldflags '$(LDFLAGS)' -o $$out ./cmd/driverforge || exit 1; \
	done

.PHONY: clean
clean: ## Remove build artifacts
	rm -rf $(BINARY) $(BINARY)-dev $(DIST)

.PHONY: help
help: ## Show this help
	@grep -hE '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) \
		| awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-12s\033[0m %s\n", $$1, $$2}'
