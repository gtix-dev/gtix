.PHONY: build test random vet fmt install clean cover

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -X main.version=$(VERSION)

build:
	go build -ldflags "$(LDFLAGS)" -o bin/gtix ./gtix

# the tests run git a lot: on a macOS CI machine a package takes over go's 10 minutes
test:
	go test -race -timeout 30m ./...

# random runs the tests that make up their commands (internal/cli/random_test.go) many times:
# make random RUNS=1000 SEED=1
RUNS ?= 200
SEED ?= 1
random:
	GTIX_RANDOM=$(RUNS) GTIX_SEED=$(SEED) go test -count=1 -timeout 60m ./internal/cli -run TestRandom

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
	GTIX_COVERDIR=$(COVER)/data go test -count=1 -timeout 30m -cover -covermode=atomic -coverpkg=./... ./... -args -test.gocoverdir=$(COVER)/data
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

# sign-release rebuilds a published release, and signs it with the maintainer's key when every
# archive matches (release/sign.sh); check-release only rebuilds and compares.
.PHONY: sign-release check-release
sign-release:
	@test -n "$(V)" || { echo "usage: make sign-release V=v1.2.3 [KEY=...]"; exit 1; }
	release/sign.sh $(V) $(KEY)
check-release:
	@test -n "$(V)" || { echo "usage: make check-release V=v1.2.3"; exit 1; }
	CHECK_ONLY=1 release/sign.sh $(V)
