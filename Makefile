VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: build linux test lint fmt check
build:
	go build -ldflags "$(LDFLAGS)" -o bin/loom ./cmd/loom

# The binary `loom modal` uploads to Modal.
linux:
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -ldflags "$(LDFLAGS)" -o bin/loom-linux-amd64 ./cmd/loom

test:
	go test -race ./...

lint:
	golangci-lint run ./...

fmt:
	golangci-lint fmt ./...

check: lint test
