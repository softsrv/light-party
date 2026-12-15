# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Product scope

What Light Party is for, what is built, what is planned and the non-goals are in [README.md](README.md). Read it first and keep it true when scope changes. Do not build features that are not listed there as goals.

## Operations

Where production runs, where logs go, how a release is made and rolled back, and where specs live are in the Operations section of [docs/05-infrastructure.md](docs/05-infrastructure.md#operations). Items marked "Not decided yet" there are open: ask before assuming.

## Commands

```bash
make dev              # Full dev stack in containers, logs in foreground (Ctrl-C stops it); see below
make dev-up           # Same, detached;  make dev-down to stop, make dev-logs to follow logs
make dev-shell        # Shell inside the app container
make dev-reset        # Stop and DELETE dev volumes (database contents, Go caches)
make run              # Run bare on the host without hot-reload (needs your own Postgres/SMTP)
make build            # Compile to ./bin/light-party
make test             # Run unit tests
make test-integration # Run integration tests (needs TEST_DATABASE_URL pointing at a migrated Postgres; tests skip without it)
make test-cover       # Run tests with HTML coverage report
make fmt              # gofmt the repo
make lint             # golangci-lint run

# Database (run inside the dev app container; migrate-up also runs automatically on `make dev`)
make migrate-up                   # Apply pending migrations
make migrate-down                 # Roll back last migration
make migrate-create NAME=<name>   # Create new migration pair (no running stack needed)
make migrate-status               # Show current migration version
make sqlc-generate                # Regenerate internal/db/ from db/queries/

# CSS
make daisyui-install  # Fetch and verify the pinned DaisyUI bundles (requires curl and GNU sha256sum)
make tailwind         # One-shot CSS build on the host

# Docker
make docker-build     # Build dev image
make prod             # Build production image (multi-stage, distroless, non-root)
```

To run a single test:
```bash
go test ./internal/auth/... -run TestJWTRoundTrip
go test -tags integration ./internal/app/... -run TestAuthServiceIntegration
```

### Dev stack (`make dev`)

`compose.dev.yaml` runs three containers: `light-party-postgres` (data in volume `light-party-pgdata`), `light-party-smtp4dev` (SMTP :2525, inbox UI http://localhost:5000), and `light-party-dev` (built from `Dockerfile.dev`: Go + air + Tailwind CLI + migrate). Compose records the pinned Postgres and smtp4dev images; the Go patch is set by the `toolchain` directive in `go.mod`. The repo is bind-mounted at `/src`; the app container waits for Postgres to be healthy, runs `migrate up`, starts `tailwindcss --watch=always` in the background, then `exec air`. Go/template edits rebuild in ~5s.

Inside the stack, `DATABASE_URL`/`SMTP_*` are fixed to the container network and ignore `.env`. Other values (`JWT_SECRET`, `PHOTO_*`, `PORT`, and `DEV_POSTGRES_PORT`/`DEV_SMTP_PORT`/`DEV_SMTP_WEB_PORT` for host port mappings) can be overridden from `.env` or the shell, e.g. `PORT=8081 make dev`. No `.env` is required.

## Architecture

`cmd/app/main.go` is bootstrap-only: config parsing, DB pool construction, dependency wiring, HTTP server start, and graceful shutdown (SIGINT/SIGTERM → 30s drain → pool close). No business logic lives here.

### Layer flow

```mermaid
graph TD
  H[HTTP handlers / middleware / router] --> S[Service layer internal/app/]
  S --> D[DB layer internal/db/ - sqlc-generated, pgx/v5]
  H -. forbidden, guarded by layering test .-> D
```

The HTTP layer depends on app-owned domain types; database row types stay in the service and repository layers.

A validation rule (a bound, an enum or an allow-list) is defined once, in Go. Templates, JS, tests and other layers read it from there or are checked against it by a test; they never repeat it by hand. For example, the password minimum is `PASSWORD_MIN_LENGTH`, read by `AuthService.PasswordMinLen()`, and the register, reset-password and profile forms take their `minlength` from it.

### Key packages

| Package | Purpose |
|---|---|
| `internal/app/` | `AuthService`, `UserService`, `PhotoService`, `DesignService` — account flows, photos and owner-scoped designs |
| `internal/auth/` | JWT issue/validate, token hashing (SHA-256), refresh/reset/verification token generation |
| `internal/catalog/` | Built-in light catalog: styles, colours, bulb sizes and strand lengths compiled into the app; read directly by the `/catalog` handler (no service, no DB) |
| `internal/db/` | sqlc-generated repository code; never edit by hand — regenerate with `make sqlc-generate` |
| `internal/email/` | `Mailer` interface + `SMTPMailer` impl + `NoopMailer` for tests; email templates |
| `internal/http/` | Router wiring in `router.go`; handlers and middleware in sub-packages |
| `internal/storage/` | `BlobStore` interface for photo bytes + `LocalDisk` impl (uses `os.Root`, so keys can't escape the dir) |
| `internal/users/` | Email normalization and validation, password validation |

### Auth design

- **Access tokens**: JWT (HS256), 15-minute lifetime, delivered as `access_token` httpOnly cookie and in response body.
- **Refresh tokens**: 32-byte random, SHA-256 hashed before DB storage, 30-day lifetime, `refresh_token` httpOnly cookie. **No rotation** — `Refresh` issues a new access token and reuses the same refresh token, updating `last_used_at` and device metadata in place.
- **Cookies**: `SameSite=Lax`, httpOnly, `Secure` in production. No CSRF tokens — CSRF is mitigated by SameSite=Lax plus same-origin form posts.
- **Email verification**: link-based. A 32-byte token (SHA-256 hashed in DB, 24h lifetime) is emailed; the public `GET /auth/verify-email?token=` endpoint marks the email verified and auto-logs the user in.
- **Login timing**: when the email is unknown, `Login` still runs a bcrypt comparison against a precomputed dummy hash so response latency doesn't reveal which emails are registered.
- **Account locking**: 10 failed login attempts → `locked_until = NOW() + 1h`.
- **Token cleanup**: background goroutine fires daily at 03:00; purges expired/revoked tokens per retention policy.

### Template rendering

`main.go` parses `base.html` once at startup into a base `*template.Template`. `handlers.TemplateRenderer` clones this base and parses the page-specific `.html` file on each request. This avoids the `{{define "content"}}` global-overwrite problem in Go's template engine when multiple page templates share a name.

### Middleware chain (outermost → innermost)

```
RequestID → Logging → SecurityHeaders → BodyLimit → mux
```

`BodyLimitWithOverrides` caps request bodies at 1 MiB (`DefaultMaxBodyBytes`) via `http.MaxBytesReader`, with per-route exceptions keyed by `"METHOD /path"` (photo upload). Auth middleware (`middleware.Authenticate`) is applied per-route, not globally.

### Photos

Users upload house photos on the dashboard (`POST /photos`, multipart field `photo`; `GET /photos/{id}`; `DELETE /photos/{id}`).

- **Split storage**: metadata row in the `photos` table (owner, storage key, sniffed content type, size); bytes in a `storage.BlobStore` at key `users/<userID>/<photoID>.<ext>`. Never store image bytes in Postgres.
- **Backend**: `LocalDisk` at `PHOTO_STORAGE_DIR` (default `./data/photos`, gitignored). Production should get an object-storage `BlobStore` (S3/R2/GCS); only `main.go` wiring changes.
- **Validation**: type is sniffed from the first 512 bytes (`http.DetectContentType`) — JPEG/PNG/WebP only; client Content-Type and filenames are ignored. Size capped by `PHOTO_MAX_MB` (default 15), count by `PHOTO_MAX_PER_USER` (default 20).
- **Ownership**: every query is scoped by `user_id`; another user's photo returns 404, not 403. Responses are `Cache-Control: private`.
- **Uploads stream** via `r.MultipartReader()` (no memory/temp-file buffering). `POST /photos` gets a larger body limit through `BodyLimitWithOverrides`, and the handler extends its read deadline past the server's 10s `ReadTimeout`.
- **Account deletion** removes blobs after the cascade deletes rows; blob delete failures are logged, not fatal (orphaned blobs are harmless).
- **CSP**: `hx-on` attributes and inline scripts are blocked; put JS behaviour in deferred `web/static/js/app.js` (e.g. `data-reset-on-success`), or in a per-page static file loaded with `<script src defer>` (e.g. `design-editor.js`). The theme initializer, `web/static/js/theme.js`, is the only site-wide application script that blocks parsing in the head: it must run before the stylesheet.

### Designs

From the gallery, a verified owner can list and create named designs at `GET` and `POST /photos/{id}/designs`, and open one on its photo at `GET /designs/{id}`, where `web/static/js/design-editor.js` lets them drag or click catalog lights onto the photo, move, stretch (by the end rings) and delete them, and Save (`PUT /designs/{id}`, 204). The server refuses an unknown catalog light or a coordinate outside 0..1 and stores coordinates rounded to four decimals. Foreign IDs return 404. Replaying the same create form opens the original design; a fresh form can create another. Deleting the photo or account cascades to its designs.

Owners can draw one reference line and specify its real length in feet or metres. `POST /designs/{id}/preview` uses the same draft JSON as Save but writes nothing. Go calculates the run estimates. PUT saves calibration and placements atomically, with omitted calibration kept and explicit `null` clearing it.

### Rate limiting

In-memory (`sync.Map`), not shared across instances. Key functions: `IPKeyFunc`, `CookieRefreshTokenKeyFunc`. Limits: login 5/15min, register 3/hr, refresh 10/min, forgot-password 10/hr per IP (the 3/hr per-address cap lives in `AuthService.RequestPasswordReset`), reset-password 5/hr, photo upload 30/hr.

## Database

Migrations in `db/migrations/` (golang-migrate, run manually via `make migrate-up` — never on startup). SQL queries in `db/queries/` — edit these, then run `make sqlc-generate` to regenerate `internal/db/`.

pgxpool config: max 25 conns (`DB_MAX_CONNS`), min 5, max lifetime 1h, idle timeout 10min, health check 1min.

## Environment

`make dev` needs no `.env` (see Dev stack above). For `make run`, prod, or host tooling, copy `.env.example` to `.env`. Required vars: `DATABASE_URL`, `JWT_SECRET` (≥32 bytes), `APP_BASE_URL`, and all `SMTP_*` vars. `APP_ENV=production` gates JSON logging, secure cookies, and suppresses debug error detail.

Optional: `AMAZON_ASSOCIATE_TAG` (an Amazon Associates tag) is added as `tag=` to every "Find on Amazon" link in the design shopping list; unset, the links carry no tag. It is read with `os.Getenv`, so startup never fails on it.

## Tech constraints

- Go stdlib first; propose libraries with rationale before adding.
- `html/template` only (not `text/template`) — auto-escaping prevents XSS.
- No frontend frameworks; HTMX for dynamics.
- Parameterized SQL only (sqlc enforces this).
- bcrypt cost factor 12; passwords capped at 72 bytes (bcrypt's input limit) in `users.ValidatePassword`.
- UUIDv7 via `github.com/google/uuid`.
