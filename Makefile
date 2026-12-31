.PHONY: build build-matrix print-version test test-e2e test-quick test-adapter test-load race lint lint-docs lint-private vet fmt fuzz bench demo clean coverage test-live schema-bundle

# The source file is authoritative. Override VERSION only for a local build.
VERSION ?= $(shell tr -d '[:space:]' < internal/version/version.txt)
BINARY ?= bin/homelab-evidence-mcp
DIST ?= dist
TARGETS ?= linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64
LINT_GOTOOLCHAIN ?= go1.26.12
LDFLAGS := -s -w -X github.com/ThomasCrouzet/homelab-evidence-mcp/internal/version.Version=$(VERSION)

build:
	mkdir -p bin
	go build -trimpath -ldflags="$(LDFLAGS)" -o $(BINARY) ./cmd/homelab-evidence-mcp

print-version:
	@printf '%s\n' '$(VERSION)'

# Regenerate the versioned schema bundle in schemas/v<SchemaVersion>/ from
# the current code.
schema-bundle:
	go run ./cmd/schema-bundle

# Build every release target from the same version and flags.
# The recipe uses POSIX sh because GNU Make defaults to /bin/sh.
build-matrix:
	mkdir -p $(DIST)
	set -eu; \
	for pair in $(TARGETS); do \
		os="$${pair%/*}"; \
		arch="$${pair#*/}"; \
		ext=""; \
		if [ "$$os" = "windows" ]; then ext=".exe"; fi; \
		out="$(DIST)/homelab-evidence-mcp_$${os}_$${arch}$${ext}"; \
		echo "Build output: $$out"; \
		GOOS="$$os" GOARCH="$$arch" CGO_ENABLED=0 go build -trimpath \
			-ldflags="$(LDFLAGS)" -o "$$out" ./cmd/homelab-evidence-mcp; \
	done
	ls -la $(DIST)

# Run isolated tests with race detection. Then run executable E2E tests.
test: race test-e2e

race:
	go test ./... -race -count=1 -skip '^TestStdio'

test-e2e:
	./scripts/test-e2e.sh

# Run fast tests without race detection. Only the stdio E2E suite stays out,
# because it builds and runs the executable. The load tests run in this
# target too.
test-quick:
	go test ./... -count=1 -skip '^TestStdio'

# Run the tests of one adapter kind. Set KIND to a registered source kind,
# for example: make test-adapter KIND=gatus
test-adapter:
	./scripts/test-adapter.sh "$(KIND)"

# Run the offline memory load tests with race detection. Set
# HEM_LOAD_REPORT_DIR to an external directory to write one JSON report per
# scenario. The default directory stays outside the repository. The test
# creates the report directory and refuses a path inside the repository
# before it writes. The refusal compares file identity with the repository
# root. The tests assert deterministic correctness and no memory threshold.
test-load:
	@dir="$${HEM_LOAD_REPORT_DIR:-/var/tmp/hem-load}"; \
	HEM_LOAD_REPORT_DIR="$$dir" go test ./internal/mcpserver -race -count=1 -run 'TestLoad' -v

coverage:
	go test ./... -coverprofile=coverage.out -count=1 -skip '^TestStdio'
	go tool cover -func=coverage.out | tail -5

vet:
	go vet ./...

fmt:
	gofmt -w .

lint: vet
	@unformatted="$$(gofmt -l .)"; \
	if [ -n "$$unformatted" ]; then \
		echo "Files to format:"; echo "$$unformatted"; exit 1; \
	fi
	@if ! command -v golangci-lint >/dev/null 2>&1; then \
		echo "Install golangci-lint 2.15.0 before you run make lint." >&2; \
		exit 1; \
	fi
	GOTOOLCHAIN=$(LINT_GOTOOLCHAIN) golangci-lint run --timeout=5m ./...

lint-docs:
	npx --yes markdownlint-cli2@0.23.2 '**/*.md'

lint-private:
	./scripts/check-private-addresses.sh --self-test
	./scripts/check-private-addresses.sh

fuzz:
	go test ./internal/config -fuzz=FuzzParse -fuzztime=10s
	go test ./internal/redaction -fuzz=FuzzApply -fuzztime=10s
	go test ./internal/adapters/loki -fuzz=FuzzParseNanoAndResponse -fuzztime=5s
	go test ./internal/adapters/ntfy -fuzz=FuzzDecodeMessages -fuzztime=5s
	go test ./internal/adapters/healthchecks -fuzz=FuzzDecodeFlips -fuzztime=5s
	go test ./internal/adapters/beszel -fuzz=FuzzDecodeSystemPage -fuzztime=5s
	go test ./internal/adapters/gatus -fuzz=FuzzDecodeEndpointStatuses -fuzztime=5s
	go test ./internal/adapters/docker -fuzz=FuzzDecodeContainers -fuzztime=5s
	go test ./internal/mcpserver -run='^FuzzHostileAdguardHome$$' -fuzz='^FuzzHostileAdguardHome$$' -fuzztime=5s
	go test ./internal/mcpserver -run='^FuzzHostileAlertmanager$$' -fuzz='^FuzzHostileAlertmanager$$' -fuzztime=5s
	go test ./internal/mcpserver -run='^FuzzHostileGotify$$' -fuzz='^FuzzHostileGotify$$' -fuzztime=5s
	go test ./internal/mcpserver -run='^FuzzHostileGrafana$$' -fuzz='^FuzzHostileGrafana$$' -fuzztime=5s
	go test ./internal/mcpserver -run='^FuzzHostileHomeAssistant$$' -fuzz='^FuzzHostileHomeAssistant$$' -fuzztime=5s
	go test ./internal/mcpserver -run='^FuzzHostileKubernetes$$' -fuzz='^FuzzHostileKubernetes$$' -fuzztime=5s
	go test ./internal/mcpserver -run='^FuzzHostileOpenSearch$$' -fuzz='^FuzzHostileOpenSearch$$' -fuzztime=5s
	go test ./internal/mcpserver -run='^FuzzHostileOpnsense$$' -fuzz='^FuzzHostileOpnsense$$' -fuzztime=5s
	go test ./internal/mcpserver -run='^FuzzHostilePrometheus$$' -fuzz='^FuzzHostilePrometheus$$' -fuzztime=5s
	go test ./internal/mcpserver -run='^FuzzHostileProxmox$$' -fuzz='^FuzzHostileProxmox$$' -fuzztime=5s
	go test ./internal/mcpserver -run='^FuzzHostileProxmoxBackup$$' -fuzz='^FuzzHostileProxmoxBackup$$' -fuzztime=5s
	go test ./internal/mcpserver -run='^FuzzHostileScrutiny$$' -fuzz='^FuzzHostileScrutiny$$' -fuzztime=5s
	go test ./internal/mcpserver -run='^FuzzHostileTailscale$$' -fuzz='^FuzzHostileTailscale$$' -fuzztime=5s
	go test ./internal/mcpserver -run='^FuzzHostileUnifi$$' -fuzz='^FuzzHostileUnifi$$' -fuzztime=5s
	go test ./internal/mcpserver -run='^FuzzHostileUptimeKuma$$' -fuzz='^FuzzHostileUptimeKuma$$' -fuzztime=5s

bench:
	go test ./internal/evidence ./internal/mcpserver ./internal/adapters/ntfy ./internal/adapters/loki ./internal/redaction -run '^$$' -bench . -benchtime=100x -count=1

test-live:
	./scripts/check-live-upstreams.sh

demo:
	go run ./demo

clean:
	rm -f $(BINARY) coverage.out coverage.html
	rm -f dist/homelab-evidence-mcp_linux_amd64
	rm -f dist/homelab-evidence-mcp_linux_arm64
	rm -f dist/homelab-evidence-mcp_darwin_amd64
	rm -f dist/homelab-evidence-mcp_darwin_arm64
	rm -f dist/homelab-evidence-mcp_windows_amd64.exe
	rm -f dist/SHA256SUMS dist/LICENSE.txt dist/THIRD_PARTY_LICENSES.txt dist/sbom.spdx.json
	rmdir bin dist 2>/dev/null || true
