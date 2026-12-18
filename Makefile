.PHONY: build test vet install clean

build:
	go build -o bin/rrplan ./cmd/rrplan

test:
	go test ./...

vet:
	go vet ./...

install:
	go install ./cmd/rrplan

clean:
	rm -rf bin/
