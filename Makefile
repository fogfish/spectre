.PHONY: build run setup test

build:
	go build -o bin/spectre ./cmd/spectre

run: build
	./bin/spectre

# Installs yt-dlp (verified official release) for YouTube import.
setup: build
	./bin/spectre setup

test:
	go vet ./...
	go test ./...
	go test -race -short ./...
	node --test web/test/
