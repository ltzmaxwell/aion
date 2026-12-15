GO := $(shell command -v go 2>/dev/null || echo /usr/local/go/bin/go)
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo v0.8.0-dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo dev)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -X main.aionVersion=$(VERSION) -X main.aionGitCommit=$(COMMIT) -X main.aionBuildDate=$(DATE)

.PHONY: build clean

build:
	@mkdir -p ../bin
	@GOCACHE=/tmp/aion-gocache CGO_ENABLED=0 $(GO) build -ldflags "$(LDFLAGS)" -o ../bin/aionc .

clean:
	@rm -f ../bin/aionc
