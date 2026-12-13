VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

# Integration tests use the compose Postgres and Redis.
TEST_DB    ?= postgres://scanhub:scanhub@localhost:5432/scanhub?sslmode=disable
TEST_REDIS ?= redis://localhost:6379/15
TEST_ENV   := SCANHUB_TEST_DATABASE_URL="$(TEST_DB)" SCANHUB_TEST_REDIS_URL="$(TEST_REDIS)"

.PHONY: build test test-integration lint lint-api cover up down

build:
	go build -trimpath -ldflags "$(LDFLAGS)" -o bin/scanhub ./cmd/scanhub

# Unit tests only; no services needed.
test:
	go test -race ./...

# Also runs the Postgres and Redis tests against the compose services.
test-integration:
	docker compose up -d --wait postgres redis
	$(TEST_ENV) go test -race ./...

lint:
	@test -z "$$(gofmt -l .)" || (gofmt -l . && exit 1)
	go vet ./...
	golangci-lint run ./...

lint-api:
	npx --yes @redocly/cli@2 lint api/openapi.yaml

cover:
	$(TEST_ENV) go test -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out | tail -1

up:
	docker compose up --build -d

down:
	docker compose down
