.PHONY: run build test lint docker-up docker-down

run:
	go run ./cmd/persend

build:
	go build -o bin/persend ./cmd/persend

test:
	go test ./...

lint:
	golangci-lint run

docker-up:
	docker compose up -d

docker-down:
	docker compose down
