# Light Party

Upload a photo of the front of your house. Light Party will help you find holiday light displays that fit it, show the lights on your real photo, and link to matching Amazon products of the right colour, length and size. Today you can upload exterior photos, browse the built-in light catalog, create named designs, place lights from the catalog on a photo by drag and drop, move, stretch and delete them, and save and reopen the layout. A shopping list beside the design totals the strands and links to matching Amazon products. Everything covers the outside of the house only (see [Goals](#goals) and [Non-goals](#non-goals)).

This README is the single source for what Light Party is for. [CLAUDE.md](CLAUDE.md) and [docs/01-system-overview.md](docs/01-system-overview.md) link here instead of repeating it.

## Goals

**Today (built):**

- Sign up, log in and manage your account (email verification, password reset, sessions).
- Upload a photo of your house (JPEG, PNG or WebP; the size and per-user count limits are set by `PHOTO_MAX_MB` and `PHOTO_MAX_PER_USER`, read in `cmd/app/main.go`), view it and delete it. Routes: `POST /photos`, `GET /photos/{id}`, `DELETE /photos/{id}` (`internal/http/router.go`).
- Browse the built-in light catalog: every style (C9, mini, icicle, net), colour, bulb size and strand length, with a colour swatch. Route: `GET /catalog` (verified users only). The data lives in the `internal/catalog` package, compiled into the app.
- Create and reopen several named designs per exterior photo from the gallery. In the editor you drag a catalog light onto the photo (or select it and click the photo), then move it, drag its end rings to stretch it, or delete it with its × control, and press Save. Routes: `GET /photos/{id}/designs`, `POST /photos/{id}/designs`, `GET /designs/{id}`, `PUT /designs/{id}` (replace the layout with JSON; the server refuses a light that is not in the catalog or a point outside the photo, and keeps coordinates to four decimals). Only the photo owner can access its designs; deleting the photo deletes its designs.
- Draw a reference line on the photo and enter its real length in feet or metres. The editor previews each run’s estimated length and whole-strand count (`POST /designs/{id}/preview`); saving the design keeps its reference for reopening.

- See a shopping list beside the design: each light type with its total length and whole-strand count, and a "Find on Amazon" search link for the matching colour, style, bulb size and length. Route: `POST /designs/{id}/shopping-list` (renders the list for the draft on screen, so it also covers unsaved edits). Setting the optional `AMAZON_ASSOCIATE_TAG` adds your Amazon Associates tag to every link.

## Non-goals

- Decorating rooms inside the house is out of scope for now. It may come later as an enhancement.
- Anything else: Not decided yet.

## More

- Architecture: [docs/01-system-overview.md](docs/01-system-overview.md)
- Agent guidance: [CLAUDE.md](CLAUDE.md)
