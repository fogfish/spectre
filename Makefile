.PHONY: build run setup setup-birds test

build:
	go build -o bin/spectre ./cmd/spectre

run: build
	./bin/spectre

# Installs yt-dlp (verified official release) for YouTube import.
setup: build
	./bin/spectre setup

# Installs the BirdNET model and ONNX Runtime, about 500 MB, to find birds.
setup-birds: build
	./bin/spectre setup birds

test:
	go vet ./...
	go test ./...
	go test -race -short ./...
	node --test web/test/
