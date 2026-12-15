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
[BodyLimit]        — cap request body at 1 MiB via http.MaxBytesReader (POST /photos: photo cap + 1 MiB)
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
[RequireEmailVerified] (route-specific) — 403 / redirect to /verify-email until the email is verified
  │
  ▼
Handler
```

There is no global CSRF middleware — CSRF is mitigated by `SameSite=Lax` cookies plus same-origin posts. `RateLimit` and `Auth` are applied per-route (not globally): rate limits wrap only the specific endpoints that need them (the auth POSTs and `POST /photos`), and auth wraps only protected routes so public routes (login, register, health) are never blocked by missing tokens.

---

## Router Layout (`internal/http/router.go`)

```
Public routes (no auth middleware):
  GET  /                          → redirect to /login or /dashboard
  GET  /login                     → render login page
  POST /auth/login [rate 5/15min per IP]                → process login
  GET  /register                  → render registration page
  POST /auth/register [rate 3/hour per IP]              → process registration
  GET  /forgot-password           → render forgot-password form
  POST /auth/forgot-password [rate 10/hour per IP]      → request reset email
  GET  /reset-password            → render reset-password form (token in query param)
  POST /auth/reset-password [rate 5/hour per IP]        → complete password reset
  GET  /verify-email              → render "check your email" / verification status page
  GET  /auth/verify-email         → consume verification link token; auto-login; redirect
  POST /auth/refresh [rate 10/minute per refresh token] → issue new access token, reuse refresh token

  GET  /health                    → liveness check (always 200)
  GET  /ready                     → readiness check (200 if DB reachable, else 503)

  GET  /static/                   → serve embedded static assets (CSS, JS) under this prefix

Authenticated routes (authMW: valid JWT, any email state):
  POST /auth/logout               → revoke refresh token; clear cookies; redirect /login
  POST /auth/resend-verification  → email a fresh verification link

Verified routes (verifiedMW: valid JWT plus RequireEmailVerified):
  GET  /auth/sessions             → list active sessions for current user
  DELETE /auth/sessions/{id}      → revoke a specific session

  GET  /profile                   → render profile page
  POST /profile/change-password   → change password
  POST /profile/delete            → delete account and its photos; clear cookies; HX-Redirect /login

  GET  /catalog                   → built-in light catalog page (reads internal/catalog)
  GET  /dashboard                 → photo dashboard: upload form and the user's photo gallery
  POST /photos [rate 30/hour per IP]                    → upload one photo; the limiter runs before authMW, see Photo upload
  GET  /photos/{id}               → stream the owner's photo bytes; 404 for anyone else's
  DELETE /photos/{id}             → delete the owner's photo and its designs; re-render the gallery
  GET  /photos/{id}/designs       → list designs for an owned photo
  POST /photos/{id}/designs       → create a named design; 303 to its editor
  GET  /designs/{id}              → reopen an owned design with its saved layout, reference and estimates
  PUT  /designs/{id}              → save an owned design's placements and optional reference change
  POST /designs/{id}/preview      → estimate run lengths and strand counts without saving
  POST /designs/{id}/shopping-list → render the shopping list fragment for a draft, without saving
```

An unverified user on a verified route gets `403` plus `HX-Redirect: /verify-email` for an HTMX request, and a `303` to `/verify-email` otherwise.

---

## Handler Responsibilities (`internal/http/handlers/`)

Handlers are intentionally thin. Each handler:

1. Parses and validates HTTP input (form values, path params, cookies)
2. Calls the service method (or methods) that do the work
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

### `handlers/profile.go`

Method names are the real ones in code.

| Handler | Method | Path | Description |
|---|---|---|---|
| `ProfilePage` | GET | `/profile` | Render the profile page |
| `ChangePassword` | POST | `/profile/change-password` | Call `AuthService.ChangePassword`; success flash fragment |
| `DeleteAccount` | POST | `/profile/delete` | Call `UserService.DeleteAccount`; clear cookies; `HX-Redirect: /login` |

### `handlers/photos.go`

Method names are the real ones in code.

| Handler | Method | Path | Description |
|---|---|---|---|
| `Dashboard` | GET | `/dashboard` | Call `PhotoService.List`; render the dashboard with the gallery |
| `Upload` | POST | `/photos` | Stream the first `photo` file part to `PhotoService.Upload`; re-render the gallery (see Photo upload) |
| `Serve` | GET | `/photos/{id}` | Call `PhotoService.Open`; stream bytes with the stored content type; 404 for a malformed or foreign ID |
| `Delete` | DELETE | `/photos/{id}` | Call `PhotoService.Delete`; the photo's designs cascade away; re-render the gallery |

### `handlers/designs.go`

| Handler | Method | Path | Description |
|---|---|---|---|
| `List` | GET | `/photos/{id}/designs` | List this photo's designs and render a create form with a fresh submission key; sent with `Cache-Control: no-store` so Back reloads a fresh form |
| `Create` | POST | `/photos/{id}/designs` | Accept URL-encoded `name` and `submission_key`; redirect with 303 to the new design, or to the original on a replay of the same key and name. A spent key with a different name gets 409 and the list re-rendered with an "already used" message and a fresh form |
| `Editor` | GET | `/designs/{id}` | Render the design name, the uncropped photo with its saved placements as an SVG overlay, the catalog light picker (`partials/light-picker.html`), and a Save button. `design-editor.js` (with `design-session.js` and `design-sync.js`, which hold the session-renewing fetch and the Save, preview and shopping-list calls) places a light dropped on the photo (or selected and clicked), moves a run, stretches it by its end rings, deletes it with its × control (each mark is a run, two ring handles and a delete control, drawn in that order, hooked by `data-placement`, `data-handle` and `data-delete`), and sends the whole layout with a `PUT`; the saved layout reaches the script in `data-layout`, and the mark sizes and delete offset rule (`markGeometry` in `designs.go`, the one owner the template also draws with) in `data-mark-geometry`; every live mark is built by `design-marks.js`, which `TestDesignEditorScriptMarksMatchServer` runs and compares node for node with the server's markup; a press is resolved by position (an end's centre moves, a ring stretches, the run moves; a delete control deletes when pressed and released on it, and passes a drag past 4px to a run or ring beneath, if any) |
| `SavePlacements` | PUT | `/designs/{id}` | Replace the full layout and optionally change or clear calibration atomically; return 204 on success |
| `Preview` | POST | `/designs/{id}/preview` | Return ordered estimates for a draft without writing it |
| `ShoppingList` | POST | `/designs/{id}/shopping-list` | Read the same draft body as preview and render `partials/shopping-list.html` for it without saving: one row per light with its whole-strand count, total length and a "Find on Amazon" search link (the optional `AMAZON_ASSOCIATE_TAG` adds `tag=`); 404 for a malformed, missing or foreign ID. The editor page includes the same partial, and `design-sync.js` swaps in the fragment after each edit and after Save |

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
| `Page` | GET | `/catalog` | Render every built-in light; redirect to `/login` when no user is in context |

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
  ├── ChangePassword(ctx, userID, currentPassword, newPassword) → error
  ├── ResendVerification(ctx, userID) → error
  └── Shutdown()                                                         // wait for in-flight email goroutines
```

### `UserService`

```
UserService
  ├── GetByID(ctx, id) → (User, error)
  ├── ListSessions(ctx, userID) → ([]Session, error)
  ├── RevokeSession(ctx, userID, tokenID, rawRefreshToken) → (Session, bool, error)
  └── DeleteAccount(ctx, userID) → error                                  // rows cascade; photo blobs removed afterwards
```

### `PhotoService`

```
PhotoService
  Upload(ctx, userID, reader) → (Photo, error)
  List(ctx, userID) → ([]Photo, error)
  Open(ctx, userID, photoID) → (Photo, reader, error)
  Delete(ctx, userID, photoID) → error
  MaxBytes() → int64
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
| Validation failure | 422 | HTML fragment with error messages; swapped into form (the JSON layout PUT is not an HTMX form) |
| Auth failure (expired token) | 401 | `HX-Trigger: token-expired` and `HX-Redirect: /login` (HTMX request); `303` to `/login` otherwise |
| Auth failure (no or invalid token) | 401 | `HX-Redirect: /login` (HTMX request); `303` to `/login` otherwise |
| Email not verified | 403 | `HX-Redirect: /verify-email` (HTMX request); `303` to `/verify-email` otherwise |
| Rate limited | 429 | `Retry-After` header + error fragment |
| Server error | 500 | Error fragment or `HX-Reswap: innerHTML` |

### Token Expiry Handling (Client-Side)

The listener lives in `web/static/js/app.js`, which `web/templates/base.html` loads. It is not inline in the template:

```js
// When the server fires the token-expired event, attempt a silent refresh.
// If the refresh succeeds, replay the original request.
// If it fails, redirect to login.
document.body.addEventListener('token-expired', async function () {
  try {
    var res = await fetch('/auth/refresh', { method: 'POST' });
    if (res.ok) {
      // Replay by re-triggering HTMX on the active element.
      var active = document.querySelector('[hx-trigger]');
      if (active) htmx.trigger(active, 'retry');
    } else {
      window.location.href = '/login';
    }
  } catch (_) {
    window.location.href = '/login';
  }
});
```

What happens today, traced through the code. The expired-token path in `internal/http/middleware/auth.go` sets `HX-Trigger: token-expired` and then answers like any other 401, which for an HTMX request also carries `HX-Redirect: /login`:

```
HTMX request, access token expired
  │
  ▼
Authenticate: ValidateAccessToken → ErrTokenExpired
  │  sets HX-Trigger: token-expired
  ▼
respondUnauthorized (HTMX request)
  │  sets HX-Redirect: /login; status 401
  ▼
htmx handles the response headers, in this order
  ├─ HX-Trigger  → fires `token-expired`; the app.js listener starts fetch POST /auth/refresh
  └─ HX-Redirect → location.href = /login, at once
        │
        ▼
   the browser leaves for /login while the refresh fetch is still in flight
        │
        ▼
   if the fetch resolves first (res.ok):
     htmx.trigger(document.querySelector('[hx-trigger]'), 'retry')
       → the only element with an hx-trigger attribute is the sessions div
         (hx-trigger="load") in web/templates/profile.html, which does not
         listen for `retry`, so no request is replayed
   if it fails or throws: location.href = /login (already there)

Non-HTMX request: 303 to /login; the HX-Trigger header is ignored (no htmx).
```

So an expired access token sends the user to `/login`; the refresh and retry the listener attempts do not rescue the original request. This is a known defect, out of scope for this docs change: the listener describes the intended flow, and the code does not deliver it yet.

---

## Photo upload

`POST /photos` stores one photo per request. Code: `internal/http/handlers/photos.go` (HTTP side) and `internal/app/photo_service.go` (`PhotoService.Upload`). The sentinel errors are declared in `internal/app/errors.go`.

Before the handler runs, the request passes `uploadRL` (30 per hour per client IP), then `authMW` and `RequireEmailVerified`. The body limit for this one route is the photo cap plus 1 MiB of multipart framing, set in `internal/http/router.go`. The handler asks for a 2-minute read deadline (`uploadReadTimeout`) through `http.NewResponseController` and ignores the error. The router's `middleware.Logging` writer exposes neither `SetReadDeadline` nor `Unwrap`, so through the real router the call fails and the upload stays under the server's 10-second `ReadTimeout` set in `cmd/app/main.go`. The handler then reads the multipart body as a stream (never buffered in memory or on disk) and hands the first file part named `photo` to the service.

```
Handler: no multipart body, or no `photo` file part → 400 "Choose a photo to upload."
Handler: reading the next multipart part fails ───→ that error, mapped below
         (a body-limit error is 413, any other is 500)
  │
  ▼
PhotoService.Upload(ctx, userID, part)
  │
  ├─ CountPhotosByUserID
  │    query fails ─────────────────────────────────→ "count photos" error (500)
  │    count ≥ MaxPerUser ─────────────────────────→ ErrPhotoLimitReached
  │
  ├─ sniff the first 512 bytes (http.DetectContentType)
  │    reading them fails (not EOF) ───────────────→ "read photo" error
  │         (a wrapped body-limit error is 413, any other is 500)
  │    not image/jpeg, image/png or image/webp ────→ ErrPhotoUnsupported
  │
  ├─ key = users/<uid>/<uuidv7><ext>      (.jpg .png .webp from the sniffed type, never the client's)
  │    uuid.NewV7 fails ───────────────────────────→ "generate photo id" error (500)
  │
  ├─ blobs.Put(key, LimitReader(MaxBytes+1))
  │    body-limit error (*http.MaxBytesError) ─────→ ErrPhotoTooLarge
  │    any other store error ──────────────────────→ "store photo" error (500)
  │
  ├─ bytes read > MaxBytes
  │    deleteBlob(key) ────────────────────────────→ ErrPhotoTooLarge
  │
  ├─ CreatePhoto row (id, user, key, content type, size)
  │    insert fails: deleteBlob(key) ──────────────→ "record photo" error (500)
  │
  └─ success ──────────────────────────────────────→ app.Photo

deleteBlob logs a warning when the delete fails and never fails the upload;
an orphaned blob is harmless, the row is the source of truth.

ErrPhotoNotFound is not an Upload outcome: PhotoService.Open and Delete return it.
```

The handler maps the outcome to a response:

| Outcome | Status | Message |
|---|---|---|
| No `photo` file in the request | 400 | Choose a photo to upload. |
| `ErrPhotoTooLarge`, or any error wrapping `*http.MaxBytesError` (a multipart or sniff read past the body limit) | 413 | That photo is too large. The limit is N MB. |
| `ErrPhotoUnsupported` | 415 | Photos must be JPEG, PNG, or WebP images. |
| `ErrPhotoLimitReached` | 409 | You've reached the photo limit. Delete a photo to upload another. |
| Any other error (`count photos`, `read photo`, `generate photo id`, `store photo`, `record photo`, a failed multipart read) | 500 (logged) | Upload failed. Please try again. |
| Success | 200 gallery fragment (HTMX) or `303` to `/dashboard` | |

Each outcome except the redirect then lists the user's photos and renders the `partials/photo-gallery.html` fragment with the message inline. For an HTMX request the status of that fragment is sent as 200, so the browser sees a normal swap and the inline message, not an error response. If listing the photos fails, the handler logs it and answers a plain-text `500 Internal Server Error` instead, with no fragment, before that rewrite, so an HTMX request gets the 500 too. The vendored `web/static/js/htmx.min.js` fires `htmx:response:error` on any 4xx or 5xx and skips the swap only for 204 and 304 (`noSwap`), so it may still swap that plain-text body.

---

## Template Organization (`web/templates/`)

All templates use Go's `html/template`. Auto-escaping is always active. Templates never use `template.HTML` casts unless the source is guaranteed safe (e.g., rendering a pre-validated integer).

```
web/templates/
  base.html                   — shared header, primary navigation, theme selector, main and footer
  catalog.html                — built-in light catalog page
  dashboard.html              — photo dashboard: upload form and the user's photo gallery
  profile.html                — profile: change password, active sessions, delete account
  auth/
    login.html                — login form (email + password)
    register.html             — registration form
    forgot-password.html      — forgot-password form
    reset-password.html       — reset form + token hidden field
    verify-email.html         — "check your email" / verification status page
  designs/
    list.html                 — designs for one photo and the create form
    editor.html               — design name, photo with its editable placement overlay (runs, end rings, delete controls), light picker, separate dashed reference overlay and length/unit controls, ordered run estimates, and Save button; loads `static/js/design-marks.js`, `static/js/design-session.js`, `static/js/design-sync.js` and `static/js/design-editor.js`, in that order
  partials/
    error.html                — inline error message fragment (for HTMX swaps)
    flash.html                — success/info flash message fragment
    photo-gallery.html        — photo gallery with delete buttons (for initial load + HTMX swaps)
    session-list.html         — full session list (for initial load + HTMX swaps)
    light-picker.html         — catalog lights the editor drags or selects, one button per light
    light-catalog.html        — catalog table of every built-in light; reusable, no scripts
    shopping-list.html        — shopping list for a design: strands, length and a Find on Amazon link per light (editor page and the shopping-list route)
```

### Shared shell and theme

The shared shell centers each page's content at its own width and provides the Light Party brand and footer. Signed-in visitors have Dashboard and Catalog links and an Account menu with Profile and Sign Out. Signed-out pages may supply their own `nav-actions`; the theme selector is present either way. Shared HTMX feedback uses distinct error and success alerts.

Dracula is the default. The selector offers the three daisyUI themes compiled into the site: Light, Dark and Dracula. The choice is saved in this browser's local storage, not to the account. The same-origin `web/static/js/theme.js` runs in the head before the stylesheet so a valid saved choice is applied before rendering. `app.js` remains deferred. If storage cannot be read or written, the selector reports the problem and can still change the current page's theme.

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
