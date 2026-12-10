APP_NAME         := light-party
BIN_DIR          := ./bin
MODULE           := github.com/softsrv/light-party

# Dev stack (postgres + smtp4dev + hot-reloading app), see compose.dev.yaml
DEV_COMPOSE      := docker compose -f compose.dev.yaml
DEV_EXEC         := $(DEV_COMPOSE) exec app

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
dev: daisyui-ensure
	$(DEV_COMPOSE) up --build

# Same as dev, but detached.
dev-up: daisyui-ensure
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

.PHONY: daisyui-ensure
daisyui-ensure:
	@command -v sha256sum >/dev/null || { echo 'DaisyUI requires sha256sum (GNU coreutils).' >&2; exit 1; }
	@(cd web/static/css && $(DAISYUI_CHECKSUMS) | sha256sum -c --strict) >/dev/null 2>&1 || $(MAKE) daisyui-install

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

DAISYUI_VERSION      := v5.8.3
DAISYUI_SHA256       := b1e758e7a719ca213ec51b2ebcc58678dd5b79a845b2853cb8a7426b53680762
DAISYUI_THEME_SHA256 := e3dc6a029c5e98dadb1eb108aa7559dfc6dbe35b0334677093ce044f93e3197c

# Use the same checksum list for cached and staged bundles.
DAISYUI_CHECKSUMS = printf '%s  %s\n' '$(DAISYUI_SHA256)' daisyui.mjs '$(DAISYUI_THEME_SHA256)' daisyui-theme.mjs

# Download next to app.css, but publish only after both bundles verify.
daisyui-install:
	@set -eu; \
	  stage=$$(mktemp -d web/static/css/.daisyui.XXXXXXXX); \
	  trap 'rm -rf "$$stage"' EXIT; \
	  trap 'exit 1' HUP INT TERM; \
	  curl -fsSL --connect-timeout 10 --max-time 120 \
	    -o "$$stage/daisyui.mjs" \
	    "https://github.com/saadeghi/daisyui/releases/download/$(DAISYUI_VERSION)/daisyui.mjs"; \
	  curl -fsSL --connect-timeout 10 --max-time 120 \
	    -o "$$stage/daisyui-theme.mjs" \
	    "https://github.com/saadeghi/daisyui/releases/download/$(DAISYUI_VERSION)/daisyui-theme.mjs"; \
	  (cd "$$stage" && $(DAISYUI_CHECKSUMS) | sha256sum -c --strict); \
	  mv -f "$$stage/daisyui.mjs" "$$stage/daisyui-theme.mjs" web/static/css/; \
	  echo "Verified DaisyUI $(DAISYUI_VERSION) bundles installed in web/static/css/"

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

# Image builds COPY the gitignored DaisyUI bundles, so verify them first.
docker-build: daisyui-ensure
	docker build -t $(APP_NAME):dev .

docker-run:
	docker run --rm -d \
	  --env-file .env \
	  -p $(or $(PORT),8080):$(or $(PORT),8080) \
	  -e PHOTO_STORAGE_DIR=/app/data/photos \
	  -v $(APP_NAME)-photos:/app/data/photos \
	  $(APP_NAME):dev

prod: daisyui-ensure
	docker build -t $(APP_NAME):prod --build-arg APP_ENV=production .

## ── Clean ────────────────────────────────────────────────────────────────────

clean:
	rm -rf $(BIN_DIR) tmp/
