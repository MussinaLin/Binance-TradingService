.PHONY: test test-live test-integration test-testnet test-all lint build run sqlc db-apply

test:
	go test ./...

test-live:
	go test -tags=live -count=1 -v ./internal/binance/...

test-integration:
	go test -tags=integration -count=1 ./internal/store/...

test-testnet:
	go test -tags=testnet -count=1 -v ./internal/binance/...

test-all: test test-integration test-testnet test-live

lint:
	go vet ./...

build:
	go build -o bin/server ./cmd/server

run:
	go run ./cmd/server

sqlc:
	sqlc generate

db-apply:
	psql "$(DATABASE_URL)" -v ON_ERROR_STOP=1 -f db/schema.sql
