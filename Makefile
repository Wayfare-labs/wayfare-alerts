.PHONY: build test lint evidence

build:
	go build ./...

test:
	go test -race -count=1 ./...
	./scripts/test-publish-feed.sh

lint:
	@test -z "$$(gofmt -l .)" || { gofmt -l .; exit 1; }
	go vet ./...

# Replays the core's real history and checks docs/replay.md against it.
# UPDATE_EVIDENCE=1 writes the page instead.
evidence:
	go test -count=1 -run RealHistory ./cmd/wfalerts
