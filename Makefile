.PHONY: build test vet fmt install clean cover

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -X main.version=$(VERSION)

build:
	go build -ldflags "$(LDFLAGS)" -o bin/gtix ./gtix

test:
	go test -race ./...

vet:
	go vet ./...
	@test -z "$$(gofmt -l .)" || { gofmt -l .; echo "gofmt needed"; exit 1; }

# cover measures the statements the tests run, across packages, including the runs of the
# program that the terminal tests and the monitor's actions start (GTIX_COVERDIR, see
# internal/cli/main_test.go). It prints per package and in total, and writes
# .cover/profile.out and .cover/index.html.
COVER := $(CURDIR)/.cover
cover:
	rm -rf $(COVER) && mkdir -p $(COVER)/data
	GTIX_COVERDIR=$(COVER)/data go test -count=1 -cover -covermode=atomic -coverpkg=./... ./... -args -test.gocoverdir=$(COVER)/data
	go tool covdata percent -i=$(COVER)/data
	go tool covdata textfmt -i=$(COVER)/data -o $(COVER)/profile.out
	go tool cover -html=$(COVER)/profile.out -o $(COVER)/index.html
	@go tool cover -func=$(COVER)/profile.out | tail -1

install:
	go install -ldflags "$(LDFLAGS)" ./gtix

clean:
	rm -rf bin/ .cover/

# release-snapshot builds the release archives locally into dist/, as the release workflow
# would, without publishing anything.
.PHONY: release-snapshot
release-snapshot:
	go run github.com/goreleaser/goreleaser/v2@latest release --snapshot --clean --skip=publish
