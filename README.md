# Light Party

Upload a photo of the front of your house. Light Party will help you find holiday light displays that fit it, show the lights on your real photo, and link to matching Amazon products of the right colour, length and size. Today you can upload exterior photos, create named designs, and reopen their saved layouts. Drag-and-drop placement and the other tools below are still planned, and they cover the outside of the house only (see [Goals](#goals) and [Non-goals](#non-goals)).

This README is the single source for what Light Party is for. [CLAUDE.md](CLAUDE.md) and [docs/01-system-overview.md](docs/01-system-overview.md) link here instead of repeating it.

## Goals

**Today (built):**

- Sign up, log in and manage your account (email verification, password reset, sessions).
- Upload a photo of your house (JPEG, PNG or WebP; the size and per-user count limits are set by `PHOTO_MAX_MB` and `PHOTO_MAX_PER_USER`, read in `cmd/app/main.go`), view it and delete it. Routes: `POST /photos`, `GET /photos/{id}`, `DELETE /photos/{id}` (`internal/http/router.go`).
- Create and reopen several named designs per exterior photo from the gallery. The editor displays saved placements as read-only marks. Routes: `GET /photos/{id}/designs`, `POST /photos/{id}/designs`, `GET /designs/{id}`, `PUT /designs/{id}` (replace the layout with JSON). Only the photo owner can access its designs; deleting the photo deletes its designs.

**Planned (light design tools):**

- Place lights on a real photo of the exterior of your house by drag and drop.
- Choose from many built-in light sizes, lengths, colours and styles.
- Work out the dimensions from one measurement you give.
- Get links to matching Amazon products.

## Non-goals

- Decorating rooms inside the house is out of scope for now. It may come later as an enhancement.
- Anything else: Not decided yet.

## More

- Architecture: [docs/01-system-overview.md](docs/01-system-overview.md)
- Agent guidance: [CLAUDE.md](CLAUDE.md)
