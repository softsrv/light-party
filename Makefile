APP_NAME         := light-party
BIN_DIR          := ./bin
MODULE           := github.com/softsrv/light-party

# Dev stack (postgres + smtp4dev + hot-reloading app), see compose.dev.yaml
DEV_COMPOSE      := docker compose -f compose.dev.yaml
DEV_EXEC         := $(DEV_COMPOSE) exec app
DAISYUI          := web/static/css/daisyui.mjs

# Load .env if present (for local dev convenience)
-include .env
export

.PHONY: dev dev-up dev-down dev-logs dev-shell dev-reset run build test fmt lint \
        daisyui-install tailwind \
        migrate-up migrate-down migrate-create migrate-status \
        sqlc-generate \
        docker-build docker-run prod clean

## ── Development ─────────────────────────────────────────────────────────────

# Start everything in containers and follow the logs (Ctrl-C stops the stack):
# postgres, smtp4dev, and the app (migrate up → Tailwind watch + air hot reload).
dev: $(DAISYUI)
	$(DEV_COMPOSE) up --build

# Same as dev, but detached.
dev-up: $(DAISYUI)
	$(DEV_COMPOSE) up --build -d
	@echo "App: http://localhost:$(or $(PORT),8080)   Mail UI: http://localhost:$(or $(DEV_SMTP_WEB_PORT),5000)"

dev-down:
	$(DEV_COMPOSE) down

dev-logs:
	$(DEV_COMPOSE) logs -f

dev-shell:
	$(DEV_EXEC) sh

# Stop the stack and delete its volumes (database contents and Go caches).
dev-reset:
	$(DEV_COMPOSE) down -v

$(DAISYUI):
	$(MAKE) daisyui-install

run:
	go run ./cmd/app

build:
	go build -ldflags="-s -w" -o $(BIN_DIR)/$(APP_NAME) ./cmd/app

## ── Quality ──────────────────────────────────────────────────────────────────

test:
	go test ./...

test-integration:
	go test -tags integration ./...

test-cover:
	go test -coverprofile=coverage.out ./...
	go tool cover -html=coverage.out

fmt:
	gofmt -w .

lint:
	golangci-lint run

## ── CSS ──────────────────────────────────────────────────────────────────────

# Download DaisyUI .mjs bundles next to app.css so the @plugin directive
# can resolve them. Re-run this whenever you upgrade DaisyUI.
daisyui-install:
	curl -sLo web/static/css/daisyui.mjs \
	  https://github.com/saadeghi/daisyui/releases/latest/download/daisyui.mjs
	curl -sLo web/static/css/daisyui-theme.mjs \
	  https://github.com/saadeghi/daisyui/releases/latest/download/daisyui-theme.mjs
	@echo "DaisyUI bundles downloaded to web/static/css/"

tailwind:
	tailwindcss -i ./web/static/css/app.css -o ./web/static/css/dist/app.css --minify

## ── Database ─────────────────────────────────────────────────────────────────
# Run inside the dev app container (requires `make dev` / `make dev-up`), so
# migrate needn't be installed on the host. `make dev` already runs migrate-up.

migrate-up:
	$(DEV_EXEC) sh -c 'migrate -path db/migrations -database "$$DATABASE_URL" up'

migrate-down:
	$(DEV_EXEC) sh -c 'migrate -path db/migrations -database "$$DATABASE_URL" down 1'

migrate-create:
	@test -n "$(NAME)" || (echo "Usage: make migrate-create NAME=<name>" && exit 1)
	$(DEV_COMPOSE) run --rm --no-deps app migrate create -ext sql -dir db/migrations -seq $(NAME)

migrate-status:
	$(DEV_EXEC) sh -c 'migrate -path db/migrations -database "$$DATABASE_URL" version'

sqlc-generate:
	sqlc generate -f db/sqlc.yaml

## ── Docker ───────────────────────────────────────────────────────────────────

docker-build:
	docker build -t $(APP_NAME):dev .

docker-run:
	docker run --rm -d \
	  --env-file .env \
	  -p $(or $(PORT),8080):$(or $(PORT),8080) \
	  -e PHOTO_STORAGE_DIR=/app/data/photos \
	  -v $(APP_NAME)-photos:/app/data/photos \
	  $(APP_NAME):dev

prod:
	docker build -t $(APP_NAME):prod --build-arg APP_ENV=production .

## ── Clean ────────────────────────────────────────────────────────────────────

clean:
	rm -rf $(BIN_DIR) tmp/
