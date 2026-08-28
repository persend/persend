-include .env
export

GOBIN := $(shell go env GOPATH)/bin
DATABASE_URL ?= postgres://persend:persend@localhost:5432/persend?sslmode=disable
TEST_DATABASE_URL ?= postgres://persend:persend@localhost:5432/persend_test?sslmode=disable

.PHONY: run build test test-integration lint docker-up docker-down migrate-up migrate-down migrate-status seed receiver

run:
	go run ./cmd/persend serve

build:
	go build -o bin/persend ./cmd/persend
	go build -o bin/receiver ./cmd/receiver

test:
	go test ./...

test-integration:
	go test -tags integration -count=1 -timeout 300s ./internal/integration/

lint:
	golangci-lint run

docker-up:
	docker compose up -d

docker-down:
	docker compose down

# App schema via goose, then River's own job-queue tables.
# CLIs: go install github.com/pressly/goose/v3/cmd/goose@latest
#       go install github.com/riverqueue/river/cmd/river@latest
migrate-up:
	GOOSE_DRIVER=postgres GOOSE_DBSTRING="$(DATABASE_URL)" $(GOBIN)/goose -dir migrations up
	$(GOBIN)/river migrate-up --database-url "$(DATABASE_URL)"

migrate-down:
	GOOSE_DRIVER=postgres GOOSE_DBSTRING="$(DATABASE_URL)" $(GOBIN)/goose -dir migrations down

migrate-status:
	GOOSE_DRIVER=postgres GOOSE_DBSTRING="$(DATABASE_URL)" $(GOBIN)/goose -dir migrations status

seed:
	go run ./cmd/persend seed

receiver:
	go run ./cmd/receiver
