# Light Party

Upload a photo of the front of your house. Light Party will help you find holiday light displays that fit it, show the lights on your real photo, and link to matching Amazon products of the right colour, length and size. Today you can upload your photos and browse the built-in light catalog. The rest of light design is planned and not built yet, and it covers the outside of the house only (see [Goals](#goals) and [Non-goals](#non-goals)).

This README is the single source for what Light Party is for. [CLAUDE.md](CLAUDE.md) and [docs/01-system-overview.md](docs/01-system-overview.md) link here instead of repeating it.

## Goals

**Today (built):**

- Sign up, log in and manage your account (email verification, password reset, sessions).
- Upload a photo of your house (JPEG, PNG or WebP; the size and per-user count limits are set by `PHOTO_MAX_MB` and `PHOTO_MAX_PER_USER`, read in `cmd/app/main.go`), view it and delete it. Routes: `POST /photos`, `GET /photos/{id}`, `DELETE /photos/{id}` (`internal/http/router.go`).
- Browse the built-in light catalog: every style (C9, mini, icicle, net), colour, bulb size and strand length, with a colour swatch. Route: `GET /catalog` (verified users only). The data lives in the `internal/catalog` package, compiled into the app.

**Planned (light design, not built yet):**

- Place lights on a real photo of the exterior of your house by drag and drop.
- Work out the dimensions from one measurement you give.
- Get links to matching Amazon products.

The three planned items above do not exist in the code yet. Anything beyond the list is "Not decided yet".

## Non-goals

- Decorating rooms inside the house is out of scope for now. It may come later as an enhancement.
- Anything else: Not decided yet.

## More

- Architecture: [docs/01-system-overview.md](docs/01-system-overview.md)
- Agent guidance: [CLAUDE.md](CLAUDE.md)
