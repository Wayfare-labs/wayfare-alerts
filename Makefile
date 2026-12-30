.PHONY: build test lint

build:
	go build ./...

test:
	go test -race -count=1 ./...

lint:
	@test -z "$$(gofmt -l .)" || { gofmt -l .; exit 1; }
	go vet ./...
