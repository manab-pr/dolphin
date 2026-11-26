COMPOSE := docker compose -f deploy/docker-compose.yml --env-file .env

.PHONY: build test lint check up down logs bootstrap

## build: compile the hub and the CLI into bin/
build:
	go build -o bin/hub ./cmd/hub
	go build -o bin/dolphin ./cmd/dolphin

## test: run every test; database tests need DOLPHIN_TEST_DATABASE_URL
test:
	go test -race -count=1 ./...

## lint: run the linters
lint:
	golangci-lint run ./...

## check: what CI runs
check: lint test

## up: build and start the hub and PostgreSQL
up:
	$(COMPOSE) up -d --build

## down: stop the stack, keeping the data volume
down:
	$(COMPOSE) down

## logs: follow the hub's logs
logs:
	$(COMPOSE) logs -f hub

## bootstrap: create the first org and admin, e.g.
##   make bootstrap ORG=acme ORG_NAME="Acme" EMAIL=you@acme.com NAME="You"
bootstrap:
	$(COMPOSE) run --rm hub bootstrap --org-slug "$(ORG)" --org-name "$(ORG_NAME)" --email "$(EMAIL)" --name "$(NAME)"
