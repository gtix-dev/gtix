.PHONY: build test vet fmt install clean

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -X main.version=$(VERSION)

build:
	go build -ldflags "$(LDFLAGS)" -o bin/gtix.dev .

test:
	go test -race ./...

vet:
	go vet ./...
	@test -z "$$(gofmt -l .)" || { gofmt -l .; echo "gofmt needed"; exit 1; }

install:
	go install -ldflags "$(LDFLAGS)" .

clean:
	rm -rf bin/
