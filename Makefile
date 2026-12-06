.PHONY: build aionc gnovm gnovm-test run examples playground docs verify clean

AIONC := ./bin/aionc
GNOVM := ./bin/gnovm
CERT_DIR := ./bin/.certs
PORT ?= 8080
FILTER ?=

build: aionc gnovm

aionc:
	@$(MAKE) -C src build

gnovm: aionc
	@mkdir -p $(CERT_DIR)
	@$(AIONC) check --emit-cert $(CERT_DIR)/avl.cert.json src/stdlib/avl
	@$(AIONC) check --dep-cert $(CERT_DIR)/avl.cert.json --emit-cert $(CERT_DIR)/gnovm.cert.json packages/gnovm
	@$(AIONC) build --dep-cert $(CERT_DIR)/avl.cert.json --dep-cert $(CERT_DIR)/gnovm.cert.json apps/gnovm-runner/main.ao -o $(GNOVM)
	@echo "Built $(GNOVM) (certified packages/gnovm)"

gnovm-test: gnovm
	@python3 scripts/gnovm_test.py $(if $(VERBOSE),-v,) $(if $(SHOW),--show,) $(FILTER)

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

clean:
	@rm -rf bin/
