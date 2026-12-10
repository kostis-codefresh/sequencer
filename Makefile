DIST_DIR=dist

# Get version from git tag or hash, default to "dev"
VERSION := $(shell git describe --tags --exact-match HEAD 2>/dev/null || git rev-parse --short HEAD 2>/dev/null || echo "dev")

.PHONY: build
build: build-sequencer build-web

.PHONY: build-sequencer
build-sequencer:
	CGO_ENABLED=0 go build -v -o ${DIST_DIR}/sequencer ./cmd/sequencer

.PHONY: build-web
build-web:
	CGO_ENABLED=0 go build -v -ldflags "-X main.version=$(VERSION)" -o ${DIST_DIR}/sequencer-web ./cmd/sequencer-web

.PHONY: lint
lint:
	golangci-lint run --fix

.PHONY: test
test:
	go test -v ./...

.PHONY: test-coverage
test-coverage:
	go test -v -coverprofile=coverage.out -covermode=atomic ./...
	go tool cover -func=coverage.out

.PHONY: coverage-html
coverage-html: test-coverage
	go tool cover -html=coverage.out -o coverage.html
	@echo "Coverage report generated: coverage.html"

.PHONY: coverage
coverage:
	go test -cover ./...

.PHONY: clean
clean:
	rm -rf $(DIST_DIR)
	rm -rf coverage.out coverage.html

# Database. DATABASE_URL defaults to the compose Postgres; override it for a
# remote one, e.g. make db-migrate-up DATABASE_URL='postgres://...?sslmode=require'
DATABASE_URL ?= postgres://sequencer:sequencer@localhost:5432/sequencer?sslmode=disable
# Keep the version in sync with the goose image in compose.yaml.
GOOSE := go run github.com/pressly/goose/v3/cmd/goose@v3.30.2

.PHONY: db-up
db-up:
	docker compose up -d --wait postgres

.PHONY: db-down
db-down:
	docker compose --profile app down

.PHONY: dev-up
dev-up:
	docker compose --profile app up --build

.PHONY: dev-down
dev-down:
	docker compose --profile app down

# The commands are not echoed because DATABASE_URL holds the password.
.PHONY: db-migrate-up
db-migrate-up:
	@$(GOOSE) -dir migrations postgres "$(DATABASE_URL)" up

.PHONY: db-migrate-down
db-migrate-down:
	@$(GOOSE) -dir migrations postgres "$(DATABASE_URL)" down

.PHONY: db-migrate-status
db-migrate-status:
	@$(GOOSE) -dir migrations postgres "$(DATABASE_URL)" status

# Development and test data from seed/, never deployed. -no-versioning keeps
# it out of goose_db_version; the SQL skips rows that exist, so it can rerun.
.PHONY: db-seed
db-seed:
	@$(GOOSE) -dir seed -no-versioning postgres "$(DATABASE_URL)" up

.PHONY: db-migrate-create
db-migrate-create:
	@test -n "$(MIGRATION)" || (echo "usage: make db-migrate-create MIGRATION=add_something" && exit 1)
	$(GOOSE) -dir migrations -s create $(MIGRATION) sql
