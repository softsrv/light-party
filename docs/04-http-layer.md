# HTTP Layer Design

## Overview

The HTTP layer is built on Go's `net/http` stdlib. There is no third-party router. Route matching uses Go 1.22+ enhanced pattern matching (method + path patterns). All middleware is composed as `http.Handler` wrappers. HTMX drives all partial-page updates from the server.

---

## Middleware Stack

Middleware is applied in the following order (outermost first). Every request passes through all global middleware before hitting route-specific middleware.

```
Request
  │
  ▼
[RequestID]        — attach unique ID to context; add X-Request-ID response header
  │
  ▼
[StructuredLogging] — log method, path, status, latency, request ID at INFO
  │
  ▼
[SecurityHeaders]  — security headers / CSP
  │
  ▼
[BodyLimit]        — cap request body at 1 MiB via http.MaxBytesReader
  │
  ▼
[Router]           — dispatch to handler
  │
  ▼
[RateLimit] (route-specific) — per-endpoint limits (see auth doc); 429 + Retry-After on breach
  │
  ▼
[Auth] (route-specific) — validate JWT; attach user to context; 401 on failure
  │
  ▼
Handler
```

There is no global CSRF middleware — CSRF is mitigated by `SameSite=Lax` cookies plus same-origin posts. `RateLimit` and `Auth` are applied per-route (not globally): rate limits wrap only the specific auth endpoints, and auth wraps only protected routes so public routes (login, register, health) are never blocked by missing tokens.

---

## Router Layout (`internal/http/router.go`)

```
Public routes (no auth middleware):
  GET  /                          → redirect to /login or /dashboard
  GET  /login                     → render login page
  POST /auth/login                → process login (rate limited)
  GET  /register                  → render registration page
  POST /auth/register             → process registration (rate limited)
  GET  /forgot-password           → render forgot-password form
  POST /auth/forgot-password      → request reset email (rate limited)
  GET  /reset-password            → render reset-password form (token in query param)
  POST /auth/reset-password       → complete password reset (rate limited)
  GET  /verify-email              → render "check your email" / verification status page
  GET  /auth/verify-email         → consume verification link token; auto-login; redirect
  POST /auth/refresh              → issue new access token, reuse refresh token (rate limited)

  GET  /health                    → liveness check (always 200)
  GET  /ready                     → readiness check (200 if DB reachable, else 503)

  GET  /static/...                → serve embedded static assets (CSS, JS)

Protected routes (auth middleware applied):
  POST /auth/logout               → revoke refresh token; clear cookies; redirect /login

  GET  /auth/sessions             → list active sessions for current user
  DELETE /auth/sessions/{id}      → revoke a specific session

Verified account required:
  GET  /dashboard                 → house photo gallery
  GET  /catalog                   → built-in light catalog page (reads internal/catalog)
  POST /photos                    → upload a photo
  GET  /photos/{id}               → serve an owned photo
  DELETE /photos/{id}             → delete an owned photo and its designs
  GET  /photos/{id}/designs       → list designs for an owned photo
  POST /photos/{id}/designs       → create a named design; 303 to its editor
  GET  /designs/{id}              → reopen an owned design with its saved layout, reference and estimates
  PUT  /designs/{id}              → save an owned design's placements and optional reference change
  POST /designs/{id}/preview      → estimate run lengths and strand counts without saving
```

---

## Handler Responsibilities (`internal/http/handlers/`)

Handlers are intentionally thin. Each handler:

1. Parses and validates HTTP input (form values, path params, cookies)
2. Calls exactly one service method
3. Renders a response (HTML template, HTMX fragment, or redirect)

**What handlers must not do:**
- Contain business logic
- Call the database directly
- Make decisions about password policy, token lifetimes, lockout thresholds

### `handlers/auth.go`

| Handler | Method | Path | Description |
|---|---|---|---|
| `HandleLoginPage` | GET | `/login` | Render login form |
| `HandleLogin` | POST | `/auth/login` | Call `AuthService.Login`; set cookies on success |
| `HandleRegisterPage` | GET | `/register` | Render registration form |
| `HandleRegister` | POST | `/auth/register` | Call `AuthService.Register`; send verification email |
| `HandleLogout` | POST | `/auth/logout` | Call `AuthService.Logout`; clear cookies |
| `HandleRefresh` | POST | `/auth/refresh` | Call `AuthService.Refresh`; new access token, same refresh token |
| `HandleForgotPasswordPage` | GET | `/forgot-password` | Render forgot-password form |
| `HandleForgotPassword` | POST | `/auth/forgot-password` | Call `AuthService.RequestPasswordReset` |
| `HandleResetPasswordPage` | GET | `/reset-password` | Render reset form with token from query |
| `HandleResetPassword` | POST | `/auth/reset-password` | Call `AuthService.CompletePasswordReset` |
| `HandleVerifyEmailPage` | GET | `/verify-email` | Render "check your email" / status page |
| `HandleVerifyEmail` | GET | `/auth/verify-email` | Consume link token via `AuthService.VerifyEmail`; auto-login |
| `HandleResendVerification` | POST | `/auth/resend-verification` | Call `AuthService.ResendVerification` (authenticated) |

> Handler methods are named without the `Handle` prefix in code (e.g. `Login`, `Refresh`, `VerifyEmail` on `*AuthHandler`); the table uses the descriptive form.

### `handlers/sessions.go`

| Handler | Method | Path | Description |
|---|---|---|---|
| `HandleListSessions` | GET | `/auth/sessions` | Render session list for current user |
| `HandleRevokeSession` | DELETE | `/auth/sessions/{id}` | Revoke session; return updated list fragment |

### `handlers/photos.go`

| Handler | Method | Path | Description |
|---|---|---|---|
| `Dashboard` | GET | `/dashboard` | Render the current user's photo gallery |
| `Upload` | POST | `/photos` | Upload a photo and update the gallery |
| `Serve` | GET | `/photos/{id}` | Stream one of the current user's photos |
| `Delete` | DELETE | `/photos/{id}` | Delete the photo and cascade to its designs |

### `handlers/designs.go`

| Handler | Method | Path | Description |
|---|---|---|---|
| `List` | GET | `/photos/{id}/designs` | List this photo's designs and render a create form with a fresh submission key; sent with `Cache-Control: no-store` so Back reloads a fresh form |
| `Create` | POST | `/photos/{id}/designs` | Accept URL-encoded `name` and `submission_key`; redirect with 303 to the new design, or to the original on a replay of the same key and name. A spent key with a different name gets 409 and the list re-rendered with an "already used" message and a fresh form |
| `Editor` | GET | `/designs/{id}` | Render the design name, the uncropped photo with its saved placements as an SVG overlay, the catalog light picker (`partials/light-picker.html`), and a Save button. `design-editor.js` places a light dropped on the photo (or selected and clicked), moves a run, stretches it by its end rings, deletes it with its × control (each mark is a run, two ring handles and a delete control, drawn in that order, hooked by `data-placement`, `data-handle` and `data-delete`), and sends the whole layout with a `PUT`; the saved layout reaches the script in `data-layout`, and the mark sizes and delete offset rule (`markGeometry` in `designs.go`, the one owner the template also draws with) in `data-mark-geometry`; every live mark is built by `design-marks.js`, which `TestDesignEditorScriptMarksMatchServer` runs and compares node for node with the server's markup; a press is resolved by position (an end's centre moves, a ring stretches, the run moves; a delete control deletes when pressed and released on it, and passes a drag past 4px to a run or ring beneath, if any) |
| `SavePlacements` | PUT | `/designs/{id}` | Replace the full layout and optionally change or clear calibration atomically; return 204 on success |
| `Preview` | POST | `/designs/{id}/preview` | Return ordered estimates for a draft without writing it |

The editor draws the reference on a separate, non-interactive SVG overlay so redrawing the light marks does not erase it. The editor requests a preview when the draft changes and discards responses for older drafts.

Malformed route UUIDs and missing or foreign resources return 404. A rejected create form returns an explicit 400 (invalid input) or 413 (body exceeds 1 MiB).

For the layout PUT, send `Content-Type: application/json` and a single JSON object:

```json
{"placements":[{"light_id":"c9-warm-white-c9-25ft","x1":0,"y1":0.25,"x2":1,"y2":0.25}]}
```

The `placements` array and all five fields of each placement are required. `light_id` must be the ID of a light in the built-in catalog (`internal/catalog`); an unknown ID is refused with 400. Coordinates are finite numbers between 0 and 1 inclusive, measured from the top-left of the full photo; a value outside that range is refused. Accepted coordinates are rounded to four decimals before they are stored. Coincident endpoints render as a dot. The array is ordered and may contain up to 256 placements; `{"placements":[]}` clears it. The request cap is 1 MiB inclusive.

The optional top-level `reference` field accepts a single object with all eight fields: `x1`, `y1`, `x2`, `y2`, `length`, `unit`, `photo_w` and `photo_h`. Endpoints are finite fractions in `[0, 1]` and must span at least one natural photo pixel. Length is `0.000001` to `1e9` inclusive in `ft` or `m`, and dimensions are integers in `[1, 1000000]`. Omit `reference` to keep saved calibration or send `null` to clear only calibration (the required placements array still determines the layout).

Preview accepts the same body as PUT and never saves. It returns a JSON array of `{ "length": 7.62, "unit": "m", "strands": 1 }` entries in placement order, or `[]` without calibration or runs. The editor reopens with the same estimates for the persisted draft; Go measures the normalized placements and converts catalog lengths as needed.

Both JSON routes return explanatory plain-text errors, not HTMX fragments: 400 for malformed JSON or invalid placements or reference, 413 for an oversized JSON body, 415 for a non-JSON media type, and a generic 500 for an unexpected error. Non-HTMX requests without a signed-in, verified account receive the usual 303 redirects to `/login` or `/verify-email`.

### `handlers/health.go`

| Handler | Method | Path | Description |
|---|---|---|---|
| `HandleLiveness` | GET | `/health` | Always 200 OK |
| `HandleReadiness` | GET | `/ready` | 200 if DB ping succeeds; 503 otherwise |

### `handlers/catalog.go`

The catalog is fixed data compiled into the app, so this handler reads `internal/catalog` directly (no service layer).

| Handler | Method | Path | Description |
|---|---|---|---|
| `CatalogHandler.Page` | GET | `/catalog` | Render every built-in light; redirect to `/login` when no user is in context |

---

## Service Layer (`internal/app/`)

The service layer sits between handlers and the DB. It owns all business logic.

### `AuthService`

```
AuthService
  ├── Login(ctx, email, password, deviceMeta) → (TokenResult, error)
  ├── Register(ctx, email, password) → (User, error)
  ├── Logout(ctx, rawRefreshToken) → error
  ├── Refresh(ctx, rawRefreshToken, deviceMeta) → (TokenResult, error)  // same refresh token reused
  ├── RequestPasswordReset(ctx, email) → error
  ├── CompletePasswordReset(ctx, rawToken, newPassword) → error
  ├── VerifyEmail(ctx, rawToken, deviceMeta) → (TokenResult, error)     // link token; auto-login
  └── ResendVerification(ctx, userID) → error
```

### `UserService`

```
UserService
  ├── GetByID(ctx, id) → (User, error)
  ├── ListSessions(ctx, userID) → ([]Session, error)
  ├── RevokeSession(ctx, userID, tokenID, rawRefreshToken) → (Session, bool, error)
  └── DeleteAccount(ctx, userID) → error
```

### `PhotoService`

```
PhotoService
  Upload(ctx, userID, reader) → (Photo, error)
  List(ctx, userID) → ([]Photo, error)
  Open(ctx, userID, photoID) → (Photo, reader, error)
```

### `DesignService`

`List(ctx, userID, photoID)`, `Create(ctx, userID, photoID, submissionKey, name)`, `Get(ctx, userID, designID)`, `SavePlacements(ctx, userID, designID, draft)`, and `Preview(ctx, userID, designID, draft)` scope each operation to the current user. Create trims and validates the name (at most 100 Unicode code points) and returns the original design on a replay of the same form (same key and name); a spent key with a different name returns `ErrDesignSubmissionReused` and creates nothing. Save validates the complete layout (every `light_id` is in the catalog, every coordinate is within 0..1) and rounds coordinates to four decimals before issuing a single owner-scoped update with a database deadline; it does not retry on failure.

Services receive repository dependencies via constructor injection. They map database rows to app-owned types such as `app.User`, `app.Session`, `app.Photo`, and `app.Design` before returning them to the HTTP layer. Middleware uses `UserService.GetByID` for authenticated requests. The `RevokeSession` boolean tells the handler whether to clear the auth cookies; the token hash stays inside the service. Services never accept raw `http.Request` objects.

---

## HTMX Response Patterns

The app is server-rendered first. HTMX is used for partial swaps and form submissions — it doesn't drive navigation (full page loads use normal `HX-Redirect` headers or standard redirects).

### Success Responses

| Scenario | Response |
|---|---|
| Form submission succeeds, redirect needed | `HX-Redirect: /path` header + 200 body |
| Partial content update | HTML fragment + 200; HTMX swaps into `hx-target` |
| Trigger client-side event | `HX-Trigger: eventName` header |
| Dynamically change swap target | `HX-Retarget: #selector` + `HX-Reswap: innerHTML` |

### Error Responses

| Scenario | Status | Response |
|---|---|---|
| HTMX form validation failure | 422 | HTML fragment with error messages; swapped into form (the JSON layout PUT is not an HTMX form) |
| Auth failure (expired token) | 401 | `HX-Trigger: token-expired` header |
| Auth failure (no token) | 401 | `HX-Redirect: /login` |
| Rate limited | 429 | `Retry-After` header + error fragment |
| Server error | 500 | Error fragment or `HX-Reswap: innerHTML` |

### Token Expiry Handling (Client-Side)

The base template includes a small JS block:

```js
document.body.addEventListener('token-expired', async () => {
  const res = await fetch('/auth/refresh', { method: 'POST' });
  if (res.ok) {
    // Retry the original HTMX request
    htmx.trigger(document.body, 'retry-request');
  } else {
    window.location.href = '/login';
  }
});
```

This keeps the retry logic in one place and out of individual handlers.

---

## Template Organization (`web/templates/`)

All templates use Go's `html/template`. Auto-escaping is always active. Templates never use `template.HTML` casts unless the source is guaranteed safe (e.g., rendering a pre-validated integer).

```
web/templates/
  base.html                   — root layout: <html>, nav, theme switcher, script tags
  dashboard.html              — authenticated landing view
  auth/
    login.html                — login form (email + password)
    register.html             — registration form
    forgot-password.html      — forgot-password form
    reset-password.html       — reset form + token hidden field
    verify-email.html         — "check your email" / verification status page
  designs/
    list.html                 — designs for one photo and the create form
    editor.html               — design name, photo with its editable placement overlay (runs, end rings, delete controls), light picker, separate dashed reference overlay and length/unit controls, ordered run estimates, and Save button; loads `static/js/design-marks.js` and `static/js/design-editor.js`
  partials/
    error.html                — inline error message fragment (for HTMX swaps)
    flash.html                — success/info flash message fragment
    session-list.html         — full session list (for initial load + HTMX swaps)
    light-picker.html         — catalog lights the editor drags or selects, one button per light
```

### Template Data Convention

Each handler passes a typed struct to the template renderer, never a `map[string]interface{}`. This catches missing fields at compile time and makes templates self-documenting.

Example:
```go
type LoginPageData struct {
    Error string
    Email string // re-populate on validation failure
}
```

---

## Static Asset Serving

Static files (compiled CSS, JS) are embedded into the binary using Go's `embed` package at build time. This means the deployed binary contains all assets — no separate file server or CDN required for basic deployment.

```go
//go:embed web/static
var staticFiles embed.FS
```

In development, `make dev` runs the app in the `light-party-dev` container, where `air` reloads the binary on source changes and Tailwind runs in watch mode alongside it (see `compose.dev.yaml`).

In production, the same embedded assets are served. Cache headers (`Cache-Control: public, max-age=31536000`) are applied to static paths to allow downstream caches and browsers to cache aggressively. Cache-busting is achieved by hashing the file content into the URL (or using a build timestamp suffix).
