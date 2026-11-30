.PHONY: gen sync-proto build test lint run migrate fmt

# Sync shared protos from Interview-proto (using proto/shared/SOURCE or PROTO_SHA) and generate Go stubs.
sync-proto:
	./scripts/sync-proto.sh $(PROTO_SHA)

gen: sync-proto
	buf generate proto/shared

build:
	go build -o bin/interview ./cmd/interview

test:
	go test -race ./...

fmt:
	gofmt -w cmd internal migrations

lint:
	go vet ./...
	@test -z "$$(gofmt -l . | grep -v '^gen/')" || (echo "gofmt: unformatted files:"; gofmt -l . | grep -v '^gen/'; exit 1)

run:
	go run ./cmd/interview

# Requires DATABASE_URL. Example: make migrate ARGS=status
migrate:
	go run ./cmd/interview migrate $(or $(ARGS),up)
