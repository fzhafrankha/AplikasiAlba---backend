.PHONY: deps-up deps-down run migrate bucket test test-unit lint build docker

GOFLAGS ?= -p 2

deps-up:
	docker compose up -d mysql redis s3

deps-down:
	docker compose down

run:
	set -a; . ./.env; set +a; go run ./cmd/api

migrate:
	set -a; . ./.env; set +a; go run ./cmd/migrate up

test-unit:
	go test $(GOFLAGS) -short ./...

# Integration tests need MySQL and Redis (make deps-up) and the trevora_test database.
TEST_DATABASE_URL ?= mysql://trevora:trevora@localhost:3306/trevora_test
TEST_REDIS_URL ?= redis://localhost:6379/1
test:
	TEST_DATABASE_URL=$(TEST_DATABASE_URL) TEST_REDIS_URL=$(TEST_REDIS_URL) go test $(GOFLAGS) -race -count=1 ./...

lint:
	go vet $(GOFLAGS) ./...
	golangci-lint run

build:
	CGO_ENABLED=0 go build -o bin/api ./cmd/api && CGO_ENABLED=0 go build -o bin/migrate ./cmd/migrate

docker:
	docker build -t trevora-backend .

bucket:
	curl -s -X PUT http://localhost:9000/trevora >/dev/null && echo "bucket trevora ready"
