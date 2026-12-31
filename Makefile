.PHONY: run test build docker-build docker-up docker-logs

# Lê o .env e roda localmente (precisa de: brew install tesseract tesseract-lang).
run:
	set -a && . ./.env && set +a && go run ./cmd/fincer

test:
	go vet ./... && go test ./...

build:
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/fincer ./cmd/fincer

docker-build:
	docker compose build

docker-up:
	docker compose up -d --build

docker-logs:
	docker compose logs -f fincer
