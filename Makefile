.PHONY: build aionc test test-go test-quick test-stdlib conformance fmt-check fuzz bench-smoke case-study showcase showcase-sandbox showcase-custody core-verify llm-verify train-llm train-shakespeare nn-demo lsp-test vscode-vsix vscode-install run examples playground docs verify clean

AIONC := ./bin/aionc
CERT_DIR := ./bin/.certs
PORT ?= 8080

# --- Core Targets (zero dependency on experimental packages/llm, packages/nn, GPU, or Docker) ---

build: aionc

aionc:
	@$(MAKE) -C src build

core-verify: build fmt-check conformance test-go test-stdlib case-study bench-smoke examples
	@echo "=== ALL CORE CHECKS PASSED ==="

test: test-go test-stdlib

test-go:
	@GO=$$(command -v go 2>/dev/null || echo /usr/local/go/bin/go); \
	GOCACHE=/tmp/aion-gocache $$GO test -C src -timeout 30m -count=1 ./...

# For everyday work: no real Viper runs, fewer random programs. CI and releases use test-go.
test-quick:
	@GO=$$(command -v go 2>/dev/null || echo /usr/local/go/bin/go); \
	GOCACHE=/tmp/aion-gocache $$GO test -C src -short -timeout 20m -count=1 ./...

conformance:
	@GO=$$(command -v go 2>/dev/null || echo /usr/local/go/bin/go); \
	GOCACHE=/tmp/aion-gocache $$GO test -C src -count=1 -v -run TestSpec .

fmt-check: aionc
	@$(AIONC) fmt --check eval/conformance/s01_pass_*.ao eval/conformance/s0[2-9]_*.ao eval/conformance/pkg_demo/ benchmarks/ case-studies/clearing-engine/v0_spec_boundary.ao case-studies/clearing-engine/v2_proven_core case-studies/custody-vault/v2_proven_core case-studies/custody-vault/v1_attacks

fuzz:
	@GO=$$(command -v go 2>/dev/null || echo /usr/local/go/bin/go); \
	GOCACHE=/tmp/aion-gocache $$GO test -C src -run='^$$' -fuzz=FuzzProofOptSoundness -fuzztime=5s .; \
	GOCACHE=/tmp/aion-gocache $$GO test -C src -run='^$$' -fuzz=FuzzCertAndGnoSightTamper -fuzztime=5s .; \
	GOCACHE=/tmp/aion-gocache $$GO test -C src -run='^$$' -fuzz=FuzzMCPSandboxProtocolAndValidation -fuzztime=5s .; \
	GOCACHE=/tmp/aion-gocache $$GO test -C src -run='^$$' -fuzz=FuzzParserAndFormatterRoundtrip -fuzztime=5s .

bench-smoke: aionc
	@python3 scripts/bench_compare.py --smoke

case-study: aionc
	@bash case-studies/clearing-engine/verify.sh
	@bash case-studies/custody-vault/verify.sh

showcase: aionc
	@bash scripts/showcase_clearing.sh

showcase-sandbox: aionc
	@bash scripts/showcase_sandbox.sh

showcase-custody: aionc
	@bash scripts/showcase_custody.sh

test-stdlib: aionc
	@$(AIONC) test src/stdlib/...

run: aionc
	@if [ -z "$(FILE)" ]; then \
		echo "usage: make run FILE=examples/01_hello.ao"; \
		exit 1; \
	fi
	@$(AIONC) run $(FILE)

examples: aionc
	@python3 scripts/build_by_example.py --check

playground: build
	@python3 scripts/playground.py --port $(PORT)

docs: aionc
	@python3 scripts/build_by_example.py

verify:
	@bash eval/verify.sh

# --- Experimental Targets (unaudited ML/LLM/NN research demos; decoupled from the core) ---

llm-verify: aionc
	@bash eval/verify_llm_evolution.sh

train-llm: aionc
	@mkdir -p $(CERT_DIR) models
	@$(AIONC) check --strict-caps --emit-cert $(CERT_DIR)/nn.cert.json packages/nn
	@$(AIONC) check --strict-caps --emit-cert $(CERT_DIR)/errors.cert.json src/stdlib/errors
	@$(AIONC) check --strict-caps --emit-cert $(CERT_DIR)/utf8.cert.json src/stdlib/utf8
	@$(AIONC) check --strict-caps --dep-cert $(CERT_DIR)/errors.cert.json --dep-cert $(CERT_DIR)/utf8.cert.json --emit-cert $(CERT_DIR)/json.cert.json src/stdlib/encoding/json
	@$(AIONC) check --strict-caps --dep-cert $(CERT_DIR)/nn.cert.json --dep-cert $(CERT_DIR)/errors.cert.json --dep-cert $(CERT_DIR)/utf8.cert.json --dep-cert $(CERT_DIR)/json.cert.json --emit-cert $(CERT_DIR)/llm.cert.json packages/llm
	@$(AIONC) build --strict-caps --dep-cert $(CERT_DIR)/nn.cert.json --dep-cert $(CERT_DIR)/errors.cert.json --dep-cert $(CERT_DIR)/utf8.cert.json --dep-cert $(CERT_DIR)/json.cert.json --dep-cert $(CERT_DIR)/llm.cert.json -o bin/aion-train apps/aion-train/main.ao
	@./bin/aion-train --steps 400

train-shakespeare: aionc
	@mkdir -p $(CERT_DIR) models
	@$(AIONC) check --strict-caps --emit-cert $(CERT_DIR)/nn.cert.json packages/nn
	@$(AIONC) check --strict-caps --emit-cert $(CERT_DIR)/errors.cert.json src/stdlib/errors
	@$(AIONC) check --strict-caps --emit-cert $(CERT_DIR)/utf8.cert.json src/stdlib/utf8
	@$(AIONC) check --strict-caps --dep-cert $(CERT_DIR)/errors.cert.json --dep-cert $(CERT_DIR)/utf8.cert.json --emit-cert $(CERT_DIR)/json.cert.json src/stdlib/encoding/json
	@$(AIONC) check --strict-caps --dep-cert $(CERT_DIR)/nn.cert.json --dep-cert $(CERT_DIR)/errors.cert.json --dep-cert $(CERT_DIR)/utf8.cert.json --dep-cert $(CERT_DIR)/json.cert.json --emit-cert $(CERT_DIR)/llm.cert.json packages/llm
	@$(AIONC) build --strict-caps --dep-cert $(CERT_DIR)/nn.cert.json --dep-cert $(CERT_DIR)/errors.cert.json --dep-cert $(CERT_DIR)/utf8.cert.json --dep-cert $(CERT_DIR)/json.cert.json --dep-cert $(CERT_DIR)/llm.cert.json -o bin/aion-train apps/aion-train/main.ao
	@./bin/aion-train --shakespeare

nn-demo: aionc
	@mkdir -p $(CERT_DIR)
	@$(AIONC) check --strict-caps --emit-cert $(CERT_DIR)/nn.cert.json packages/nn
	@$(AIONC) test --strict-caps packages/nn
	@$(AIONC) build --strict-caps --dep-cert $(CERT_DIR)/nn.cert.json -o bin/aion-nn-demo apps/aion-nn-demo/main.ao
	@./bin/aion-nn-demo

lsp-test: aionc
	@GO=$$(command -v go 2>/dev/null || echo /usr/local/go/bin/go); \
	GOCACHE=/tmp/aion-gocache $$GO test -C src -v -run TestLSP .

vscode-vsix: aionc
	@python3 scripts/package_vsix.py

vscode-install: vscode-vsix
	@CODE_BIN=$$(command -v code 2>/dev/null || echo "/Applications/Visual Studio Code.app/Contents/Resources/app/bin/code"); \
	if [ -x "$$CODE_BIN" ]; then \
		"$$CODE_BIN" --install-extension bin/aion-0.1.0.vsix --force; \
	else \
		mkdir -p "$(HOME)/.vscode/extensions"; \
		rm -rf "$(HOME)/.vscode/extensions/aion-lang.aion-0.1.0"; \
		cp -R editors/vscode "$(HOME)/.vscode/extensions/aion-lang.aion-0.1.0"; \
	fi
	@echo "Installed Aion VS Code extension. Reload VS Code (Cmd+Shift+P -> Developer: Reload Window) to activate."

clean:
	@rm -rf bin/
