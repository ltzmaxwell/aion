GO := $(shell command -v go 2>/dev/null || echo /usr/local/go/bin/go)

.PHONY: build clean

build:
	@mkdir -p ../bin
	@GOCACHE=/tmp/aion-gocache CGO_ENABLED=0 $(GO) build -o ../bin/aionc .

clean:
	@rm -f ../bin/aionc
