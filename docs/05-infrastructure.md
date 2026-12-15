# Infrastructure, Observability & Testing

## Docker

### Multi-Stage Build

The Dockerfile uses two stages to produce a minimal, secure runtime image.

```
Stage 1: builder
  Base:    golang:1.27.5-alpine (pinned by digest; matches the go.mod toolchain)
  Purpose: generate the CSS with Tailwind, then compile the Go binary
  Steps:
    - Copy go.mod / go.sum; download modules (layer cache)
    - Download the Tailwind standalone CLI; build web/static/css/dist/app.css
    - Copy source; run `go build -ldflags="-s -w" -o /build/bin/app ./cmd/app`
    - Strip debug symbols (-s -w) to reduce binary size

Stage 2: runtime
  Base:    gcr.io/distroless/static-debian13:nonroot (pinned by digest)
  Purpose: minimal attack surface — no shell, no package manager
  Steps:
    - WORKDIR /app
    - Run as 65532:65532 (the distroless nonroot user)
    - Copy compiled binary from builder stage (`/build/bin/app` → `/app/app`)
    - Copy web/templates and web/static
    - Copy the empty photo storage dir (data/photos)
    - EXPOSE 8080
    - ENTRYPOINT ["./app"]
```

- **Builder:** `Dockerfile` pins the Alpine Go image by tag and digest. Its
  Go patch matches the `toolchain` directive in `go.mod`, which CI also uses.
  The builder generates CSS with Tailwind and then compiles the Go binary.
- **Runtime:** `Dockerfile` pins a Debian-versioned Distroless nonroot image by
  digest. It ships the compiled binary and web assets and runs as `65532:65532`.

`make daisyui-install` checks both standalone bundles against the release and
SHA-256 hashes in the Makefile before replacing either installed bundle.
`make prod`, `make docker-build`, `make dev` and `make dev-up` first verify both
local bundles and fetch them again if either is missing or stale, so an image
built through `make` never copies an unverified bundle. A raw `docker build`
skips this check; run `make daisyui-install` first.
These targets require `curl` for downloads and GNU `sha256sum` for verification.

`compose.dev.yaml` owns the Postgres image reference; CI uses the same tag and
digest. Compose also pins smtp4dev. CI jobs request the Ubuntu 24.04 runner
family, not a specific revision of GitHub's hosted image. The Alpine base
digest does not pin packages fetched by `apk add`.

**Security properties:**
- No secrets baked into layers — all config comes from env vars at runtime
- Non-root execution (UID 65532)
- Distroless base has no shell or package manager
- The Go toolchain and build tools stay in the builder stage

### `.dockerignore`

The ignore list lives in [`.dockerignore`](../.dockerignore); it keeps `.env` files, `.git/`, build output and local tooling files out of the build context.

---

## Makefile

All development and deployment workflows are driven by `make`. No `bash` scripts; no undocumented commands.

| Target | Command / Behavior |
|---|---|
| `make dev` | `docker compose -f compose.dev.yaml up --build` — postgres + smtp4dev + app container (migrate up → Tailwind watch + air hot reload) |
| `make dev-up` / `dev-down` / `dev-logs` / `dev-shell` / `dev-reset` | Detached start / stop / follow logs / shell in app container / stop and delete dev volumes |
| `make run` | `go run ./cmd/app` — run without live-reload |
| `make build` | `go build -ldflags="-s -w" -o ./bin/light-party ./cmd/app` |
| `make test` | `go test ./...` |
| `make test-integration` | `go test -tags integration ./...` |
| `make test-cover` | `go test -coverprofile=coverage.out ./...`, then `go tool cover -html=coverage.out` |
| `make fmt` | `gofmt -w .` |
| `make lint` | `golangci-lint run` |
| `make daisyui-install` | Download `daisyui.mjs` and `daisyui-theme.mjs` into `web/static/css/`, publishing them only after both pass their SHA-256 check |
| `make daisyui-ensure` | Verify the installed DaisyUI bundles against the pinned hashes and install them again when either is missing or stale; the dev, dev-up, docker-build and prod targets run it first |
| `make tailwind` | One-shot Tailwind CSS build (minified) |
| `make migrate-up` | `migrate … up`, run inside the dev app container |
| `make migrate-down` | `migrate … down 1`, run inside the dev app container |
| `make migrate-create NAME=x` | `migrate create -ext sql -dir db/migrations -seq x`, in a throwaway dev container |
| `make migrate-status` | `migrate … version`, run inside the dev app container |
| `make sqlc-generate` | `sqlc generate -f db/sqlc.yaml` |
| `make docker-build` | `docker build -t light-party:dev .` |
| `make docker-run` | Run `light-party:dev` detached with `--env-file .env`, publishing the port (default 8080) and mounting the volume `light-party-photos:/app/data/photos` for photo storage |
| `make prod` | `docker build -t light-party:prod --build-arg APP_ENV=production .` |
| `make clean` | `rm -rf ./bin tmp/` |

`.air.toml` is configured to rebuild the development binary on Go, HTML, and CSS changes. With `make dev`, this includes the generated Tailwind stylesheet, so the rebuild picks up the new embedded CSS without a separate Go or template edit.

---

## Environment Variables

All configuration is read from environment variables at startup into a typed `Config` struct. Missing required variables cause an immediate startup failure with a clear error message.

| Variable | Required | Default | Notes |
|---|---|---|---|
| `APP_ENV` | No | `development` | `production` enables JSON logs, Secure cookies, hides error details |
| `DATABASE_URL` | Yes | — | Full PostgreSQL connection string |
| `DB_MAX_CONNS` | No | `25` | Max connections in pgxpool |
| `PORT` | No | `8080` | HTTP listen port |
| `JWT_SECRET` | Yes | — | Min 32 bytes; used for HS256 signing |
| `JWT_ACCESS_EXPIRY` | No | `15m` | Go duration string |
| `REFRESH_TOKEN_EXPIRY` | No | `720h` | 30 days |
| `BCRYPT_COST` | No | `12` | Integer 10–14 |
| `PASSWORD_MIN_LENGTH` | No | `8` | Integer |
| `APP_BASE_URL` | Yes | — | e.g. `https://app.example.com` — used in password reset links |
| `SMTP_HOST` | Yes | — | SMTP server hostname |
| `SMTP_PORT` | Yes | — | SMTP port (usually 587 or 465) |
| `SMTP_USERNAME` | Yes | — | SMTP auth username |
| `SMTP_PASSWORD` | Yes | — | SMTP auth password |
| `SMTP_FROM_EMAIL` | Yes | — | From address for all outbound email |
| `SMTP_FROM_NAME` | No | App name | Display name in From header |

`.env.example` ships with every variable listed, values as `<PLACEHOLDER>`, and a comment explaining each one.

---

## Observability

### Structured Logging (`log/slog`)

All logging goes through `log/slog`. The handler is configured at startup:

- `APP_ENV=production` → JSON handler (machine-parseable)
- `APP_ENV=development` → Text handler (human-readable)

**Log levels in use:**

| Level | When used |
|---|---|
| DEBUG | Detailed flow tracing (disabled in production by default) |
| INFO | Request completed, server started, shutdown events |
| WARN | Rate limit violations, recoverable errors, deprecated usage |
| ERROR | 5xx errors, DB failures, unexpected panics |

**Request ID middleware** generates a UUID per request, attaches it to `context.Context`, and logs it with every log line originating from that request's goroutine. The value is also returned as the `X-Request-ID` response header for correlation with client-side logs.

**Log fields included on every request log line:**

```
request_id, method, path, status, latency_ms, remote_addr, user_agent
```

**5xx errors** are logged at ERROR level with a full stack trace (using `runtime/debug.Stack()`).

### Health Endpoints

| Endpoint | Purpose | Response |
|---|---|---|
| `GET /health` | Liveness — is the process alive? | Always `200 OK` + `{"status":"ok"}` |
| `GET /ready` | Readiness — can it serve traffic? | `200 OK` if `pgxpool.Ping()` succeeds; `503` otherwise |

The `/ready` endpoint is used by Kubernetes/Docker health checks to gate traffic. The process can be live (healthy) but not ready (DB unreachable) — these are intentionally separate.

### Error Tracking

5xx errors are logged locally with stack traces. Sentry or a similar external error tracker is not required by default but the codebase should be structured so one can be added by wrapping the error logger — no structural changes needed.

---

## Testing Strategy

### Unit Tests

Unit tests live alongside the code they test (e.g., `internal/auth/jwt_test.go`). They use `testing` stdlib only. Table-driven tests are the default pattern.

**Minimum required coverage areas:**

| Area | Test file | Coverage target |
|---|---|---|
| JWT issue + validation | `internal/auth/jwt_test.go` | ≥80% |
| Token generation + hashing | `internal/auth/tokens_test.go` | ≥80% |
| Password validation | `internal/users/validate_test.go` | ≥80% |
| Auth middleware (mock DB) | `internal/http/middleware/auth_test.go` | ≥70% |
| Body-size limit | `internal/http/middleware/bodylimit_test.go` | ≥70% |
| Rate limiter logic | `internal/http/middleware/ratelimit_test.go` | ≥70% |
| Auth + session handlers | `internal/http/handlers/auth_test.go`, `sessions_test.go` | ≥70% |

### Integration Tests

Integration tests run against a real, migrated PostgreSQL instance named by the `TEST_DATABASE_URL` environment variable. When it is unset, the tests skip. CI provides a Postgres service and applies the migrations before the tests run.

Integration test files use the `//go:build integration` build tag so `make test` (unit-only) doesn't need a database. A separate `make test-integration` target runs them.

**Required integration test scenarios:**

| Scenario | Test |
|---|---|
| Migration up/down | Verify schema is applied and reversed cleanly |
| User repository: create, get by email, update | Full round-trip via real DB |
| Login flow | Correct credentials → tokens issued; wrong password → 401; locked account → 423 |
| Token refresh | Valid token → new access token, same refresh token; revoked/expired → 401 |
| Session revocation | `DELETE /auth/sessions/{id}` revokes only the target token; other user's token → 404 |
| Password reset | Request → email sent (mock SMTP); complete → old sessions revoked |
| Email verification | Link token → email verified + auto-login; expired/used token → rejected |
| Rate limiting | Exceed limit → 429; wait → 200 again |

### Test Conventions

- Table-driven tests for all cases with more than two scenarios
- Use `t.Parallel()` at the top of every test that doesn't share mutable state
- Subtests via `t.Run("description", ...)` for readability
- Test helpers return `testing.TB` errors (not `t.Fatal`) so they compose cleanly
- No `init()` in test files

### File Size Limit

A hand-written file stays under 500 lines, so a person can read it whole. The test in `repofiles/size_test.go` enforces this in CI's `test` job, which already runs every package: it fails when a tracked file has more than 500 lines.

- **What it counts:** every file `git ls-files` lists, so the test needs a git checkout. In a dev container with a host-owned mount, git's ownership check can refuse the checkout and fail the test; mark the directory as safe for git, then run it again.
- **Generated files are exempt.** A Go file whose header reads `Code generated ... DO NOT EDIT.` before the package clause is skipped. This covers the sqlc output in `internal/db/`.
- **Vendored files are exempt, by path.** Only `web/static/js/htmx.min.js` is on the list. A vendored path that no longer exists in the tree fails the test.
- **Exceptions only shrink.** The test lists exceptions for files that were already over the limit when the guard was added. Adding to that list is not how a new file passes: split the file. When an excepted file drops to 500 lines or fewer, or leaves the tree, the test fails until its entry is removed.

### Coverage Target

| Package | Target |
|---|---|
| `internal/auth/` | ≥70% |
| `internal/users/` | ≥70% |
| `internal/app/` | ≥70% (with integration tests) |
| `internal/http/middleware/` | ≥70% |
| `internal/http/handlers/` | ≥60% (handlers are thin; full coverage via integration) |

Run `go test -coverprofile=coverage.out ./...` then `go tool cover -html=coverage.out` to inspect.

---

## Development Workflow

```
# One-time setup
make sqlc-generate      # generate DB code
make tailwind           # initial CSS build

# Day-to-day
make dev                # hot-reload Go + Tailwind watch (concurrent); applies DB migrations on start

# Before committing
make fmt                # format all Go files
make lint               # golangci-lint
make test               # unit tests
make test-integration   # integration tests (needs TEST_DATABASE_URL)

# Deployment
make prod               # build production Docker image
docker run --env-file .env light-party:prod
```

## Production Deployment Checklist

- `APP_ENV=production` is set
- `JWT_SECRET` is ≥32 bytes of random data
- `DATABASE_URL` points to a production Postgres instance
- Migrations are applied to the production database before the new image serves traffic; how this is done is not decided yet (see [Release](#release))
- SMTP credentials are configured and tested
- Container runs as UID 65532 (enforced by Dockerfile)
- No `.env` files are present inside the image
- `/ready` endpoint is wired to the load balancer health check
- Configure the hosting platform to collect both stdout and stderr. App logs are JSON on stdout with `APP_ENV=production` and text on stdout otherwise; early configuration failures are plain text on stderr. No hosting platform or log collector has been selected yet. See [Logs](#logs).

## Operations

What is true today about running Light Party outside a developer's machine. Where the repo cannot say, the text says "Not decided yet"; replace it when the decision is made.

### Production

No production deployment exists yet, and no host or platform is named. Not decided yet: where production runs. The repo has no production compose file, Kubernetes manifests, Terraform, `fly.toml` or Procfile. Photos are stored on local disk (`PHOTO_STORAGE_DIR`), so photos need persistent storage (a mounted volume) whenever the container is removed or replaced, for example when deploying a new image. Restarting the same container keeps its writable layer, so a plain restart does not lose them.

### Logs

The app's structured logs go to stdout through the handler installed by `setupLogger` (`cmd/app/main.go`): with `APP_ENV=production` they are JSON at Info level; otherwise they are text at Debug level. Not everything goes through that handler. Configuration is loaded before the handler is installed, so a startup failure such as a missing required setting (for example `APP_BASE_URL`) or a too-short `JWT_SECRET` is logged by Go's default logger to stderr, in plain text, before the process exits. After the handler is installed, Go's `log` package output is routed into it too, so `net/http` server diagnostics (the server sets no `ErrorLog`), including panics recovered from a request handler, reach stdout through it. A panic that crashes the process prints its stack trace to stderr. A collector must therefore capture both stdout and stderr. Not decided yet: which collector reads them, and where logs are kept.

### Release

There are no git tags, no image registry, no image push and no release or deploy workflow. `make prod` builds the image `light-party:prod` on the local machine only. CI (`.github/workflows/ci.yml`) lints, tests and builds the images but publishes nothing. Not decided yet: image tagging, the registry, and how migrations run in production.

### Rollback

There is no image rollback process, because nothing is published. The schema can be rolled back one step with `make migrate-down`, which runs only inside the dev compose container; each migration has a down file in `db/migrations/`. Not decided yet: how production rolls back an image or a schema.

### Specs

For feature specs, see [docs/specs/README.md](specs/README.md); it is the only place that states their location's status and contents.
