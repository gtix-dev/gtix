.PHONY: build test vet install clean

build:
	go build -o bin/gtix ./cmd/gtix

test:
	go test ./...

vet:
	go vet ./...

install:
	go install ./cmd/gtix

clean:
	rm -rf bin/
