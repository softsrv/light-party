# Light Party

Upload a photo of the front of your house. Light Party will help you find holiday light displays that fit it, show the lights on your real photo, and link to matching Amazon products of the right colour, length and size. Today you can upload your photos; light design is planned and not built yet, and it covers the outside of the house only (see [Goals](#goals) and [Non-goals](#non-goals)).

This README is the single source for what Light Party is for. [CLAUDE.md](CLAUDE.md) and [docs/01-system-overview.md](docs/01-system-overview.md) link here instead of repeating it.

## Goals

**Today (built):**

- Sign up, log in and manage your account (email verification, password reset, sessions).
- Upload a photo of your house (JPEG, PNG or WebP; the size and per-user count limits are set by `PHOTO_MAX_MB` and `PHOTO_MAX_PER_USER`, read in `cmd/app/main.go`), view it and delete it. Routes: `POST /photos`, `GET /photos/{id}`, `DELETE /photos/{id}` (`internal/http/router.go`).

**Planned (light design, not built yet):**

- Place lights on a real photo of the exterior of your house by drag and drop.
- Choose from many built-in light sizes, lengths, colours and styles.
- Work out the dimensions from one measurement you give.
- Get links to matching Amazon products.

Nothing in this planned list exists in the code yet. Anything beyond it is "Not decided yet".

## Non-goals

- Decorating rooms inside the house is out of scope for now. It may come later as an enhancement.
- Anything else: Not decided yet.

## More

- Architecture: [docs/01-system-overview.md](docs/01-system-overview.md)
- Agent guidance: [CLAUDE.md](CLAUDE.md)
