//go:build integration

package app_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/catalog"
)

// Use a test-owned wire shape to compare the saved JSON independently of the service.
type wirePlacement struct {
	LightID string  `json:"light_id"`
	X1      float64 `json:"x1"`
	Y1      float64 `json:"y1"`
	X2      float64 `json:"x2"`
	Y2      float64 `json:"y2"`
}

func placementBody(t *testing.T, layout []wirePlacement) string {
	t.Helper()
	body, err := json.Marshal(layout)
	if err != nil {
		t.Fatal(err)
	}
	return `{"placements":` + string(body) + `}`
}

func putLayout(router http.Handler, path, token, mediaType, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPut, path, strings.NewReader(body))
	r.Header.Set("Content-Type", mediaType)
	if token != "" {
		r.AddCookie(&http.Cookie{Name: "access_token", Value: token})
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	return w
}

func TestIntegration_DesignPlacements(t *testing.T) {
	e := newDesignRouteEnv(t)
	router := e.router(t)
	owner, token := e.user(t, true)
	photo := e.photo(t, owner)
	lights := catalog.All()
	initial := []wirePlacement{{lights[0].ID, 0.25, 0.25, 0.75, 0.75}}
	layout := []wirePlacement{{lights[1].ID, 0, 0.25, 1, 0.75}, {lights[2].ID, 0.5, 0.25, 0.5, 0.25}, {lights[3].ID, 0.75, 0.5, 0.25, 1}}
	const mediaType = "application/json"

	fixture := func(t *testing.T) (uuid.UUID, string) {
		t.Helper()
		design := createTestDesign(t, t.Context(), app.NewDesignService(e.queries), photo)
		if _, err := e.pool.Exec(t.Context(), `UPDATE designs SET placements = $1::jsonb WHERE id = $2`, fmt.Sprintf(`[ {"light_id":%q,"x1":0.25,"y1":0.25,"x2":0.75,"y2":0.75} ]`, lights[0].ID), design.ID); err != nil {
			t.Fatal(err)
		}
		return design.ID, "/designs/" + design.ID.String()
	}
	stored := func(t *testing.T, id uuid.UUID) []wirePlacement {
		t.Helper()
		var raw []byte
		if err := e.pool.QueryRow(t.Context(), `SELECT placements FROM designs WHERE id = $1 AND user_id = $2`, id, owner).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var got []wirePlacement
		if err := json.Unmarshal(raw, &got); err != nil || got == nil {
			t.Fatalf("stored layout must be a JSON array: %s (%v)", raw, err)
		}
		return got
	}
	requireStored := func(t *testing.T, id uuid.UUID, want []wirePlacement) {
		t.Helper()
		if got := stored(t, id); !reflect.DeepEqual(got, want) {
			t.Fatalf("stored layout = %+v, want %+v", got, want)
		}
	}
	reopen := func(t *testing.T, path string, marks int) string {
		t.Helper()
		body := requireDesignResponse(t, designRequest(router, http.MethodGet, path, token, ""), http.StatusOK,
			`<img src="/photos/`+photo.ID.String()+`"`, `class="block h-auto w-full"`)
		if got := strings.Count(body, "data-placement"); got != marks {
			t.Fatalf("rendered %d marks, want %d", got, marks)
		}
		return body
	}

	t.Run("readback", func(t *testing.T) {
		id, path := fixture(t)
		requireDesignResponse(t, putLayout(router, path, token, mediaType+"; charset=utf-8", placementBody(t, layout)), http.StatusNoContent)
		requireStored(t, id, layout)
		html := reopen(t, path, 3)
		_, overlay, ok := strings.Cut(html, `<svg class="pointer-events-none absolute inset-0 h-full w-full"`)
		if !ok {
			t.Fatal("editor is missing its photo overlay")
		}
		html, _, ok = strings.Cut(overlay, "</svg>")
		if !ok {
			t.Fatal("editor overlay is not closed")
		}
		for _, mark := range []string{
			`<line data-placement x1="0%" y1="25%" x2="100%" y2="75%"`,
			`<circle data-placement cx="50%" cy="25%" r="3"`,
			`<line data-placement x1="75%" y1="50%" x2="25%" y2="100%"`,
		} {
			_, after, ok := strings.Cut(html, mark)
			if !ok {
				t.Fatalf("missing or out-of-order mark %s", mark)
			}
			html = after
		}
	})

	t.Run("clear", func(t *testing.T) {
		id, path := fixture(t)
		reopen(t, path, 1)
		// Grow the stored layout to several lights, then clear it.
		requireDesignResponse(t, putLayout(router, path, token, mediaType, placementBody(t, layout)), http.StatusNoContent)
		reopen(t, path, 3)
		requireDesignResponse(t, putLayout(router, path, token, mediaType, `{"placements":[]}`), http.StatusNoContent)
		requireStored(t, id, []wirePlacement{})
		reopen(t, path, 0)
	})

	t.Run("invalid", func(t *testing.T) {
		id, path := fixture(t)
		valid := lights[0].ID
		for _, tc := range []struct {
			name, media, body, reason string
			status                    int
		}{
			{"envelope", mediaType, `{}`, "must be an array", 400},
			{"null array", mediaType, `{"placements":null}`, "must be an array", 400},
			{"malformed", mediaType, `{"placements":[`, "invalid JSON layout", 400},
			{"trailing value", mediaType, `{"placements":[]} {}`, "invalid JSON layout", 400},
			{"unknown field", mediaType, `{"placements":[],"extra":true}`, "invalid JSON layout", 400},
			{"missing coordinate", mediaType, `{"placements":[{"light_id":"x","x1":0,"x2":1,"y2":1}]}`, "requires light_id", 400},
			{"null coordinate", mediaType, `{"placements":[{"light_id":"x","x1":null,"y1":0,"x2":1,"y2":1}]}`, "requires light_id", 400},
			{"coordinate type", mediaType, `{"placements":[{"light_id":"x","x1":"0","y1":0,"x2":1,"y2":1}]}`, "numeric", 400},
			{"out of range", mediaType, `{"placements":[{"light_id":"` + valid + `","x1":1.01,"y1":0,"x2":1,"y2":1}]}`, "between 0 and 1", 400},
			{"negative", mediaType, `{"placements":[{"light_id":"` + valid + `","x1":0,"y1":0,"x2":1,"y2":-0.0001}]}`, "between 0 and 1", 400},
			{"just over after rounding", mediaType, `{"placements":[{"light_id":"` + valid + `","x1":0,"y1":0,"x2":1.00004,"y2":1}]}`, "between 0 and 1", 400},
			{"valid then out of range", mediaType, `{"placements":[{"light_id":"` + valid + `","x1":0,"y1":0,"x2":1,"y2":1},{"light_id":"` + valid + `","x1":0,"y1":2,"x2":1,"y2":1}]}`, "placement 2", 400},
			{"several runs then rounding overflow", mediaType, `{"placements":[{"light_id":"` + valid + `","x1":0,"y1":0,"x2":1,"y2":1},{"light_id":"` + valid + `","x1":0,"y1":0,"x2":0.5,"y2":0.5},{"light_id":"` + valid + `","x1":0,"y1":0,"x2":1.00004,"y2":1}]}`, "placement 3", 400},
			{"unknown light", mediaType, `{"placements":[{"light_id":"not-in-catalog","x1":0,"y1":0,"x2":1,"y2":1}]}`, "not in the light catalog", 400},
			{"valid then unknown light", mediaType, `{"placements":[{"light_id":"` + valid + `","x1":0,"y1":0,"x2":1,"y2":1},{"light_id":"legacy","x1":0,"y1":0,"x2":1,"y2":1}]}`, "placement 2", 400},
			{"bad light", mediaType, `{"placements":[{"light_id":" ","x1":0,"y1":0,"x2":1,"y2":1}]}`, "light_id must be nonblank", 400},
			{"media", "text/plain", `{"placements":[]}`, "Content-Type application/json", 415},
		} {
			t.Run(tc.name, func(t *testing.T) {
				requireDesignResponse(t, putLayout(router, path, token, tc.media, tc.body), tc.status, tc.reason)
				requireStored(t, id, initial)
			})
		}
	})

	t.Run("rounding", func(t *testing.T) {
		id, path := fixture(t)
		body := placementBody(t, []wirePlacement{{lights[1].ID, 0.123449, 0.66666666, 0.99996, 0.00004}})
		requireDesignResponse(t, putLayout(router, path, token, mediaType, body), http.StatusNoContent)
		requireStored(t, id, []wirePlacement{{lights[1].ID, 0.1234, 0.6667, 1, 0}})
	})

	t.Run("limits", func(t *testing.T) {
		id, path := fixture(t)
		const maxBytes = 1 << 20
		full := make([]wirePlacement, 256)
		for i := range full {
			// Thousandths are already at four decimals, so they are stored unchanged.
			full[i] = wirePlacement{lights[i%len(lights)].ID, float64(i) / 1000, 0, 1, 1}
		}
		body := placementBody(t, full)
		body += strings.Repeat(" ", maxBytes-len(body))
		requireDesignResponse(t, putLayout(router, path, token, mediaType, body), http.StatusNoContent)
		requireStored(t, id, full)
		reopen(t, path, 256)
		requireDesignResponse(t, putLayout(router, path, token, mediaType, placementBody(t, append(full, layout[0]))), http.StatusBadRequest, "at most 256")
		requireStored(t, id, full)
		// A different valid layout with the extra byte in trailing whitespace.
		small := placementBody(t, layout)
		oversize := small + strings.Repeat(" ", maxBytes+1-len(small))
		requireDesignResponse(t, putLayout(router, path, token, mediaType, oversize), http.StatusRequestEntityTooLarge, "too large")
		requireStored(t, id, full)
	})

	t.Run("access", func(t *testing.T) {
		id, path := fixture(t)
		_, stranger := e.user(t, true)
		body := placementBody(t, layout)
		foreign := putLayout(router, path, stranger, mediaType, body)
		missing := putLayout(router, "/designs/"+uuid.NewString(), stranger, mediaType, body)
		if requireDesignResponse(t, foreign, http.StatusNotFound) != requireDesignResponse(t, missing, http.StatusNotFound) ||
			foreign.Header().Get("Content-Type") != missing.Header().Get("Content-Type") ||
			foreign.Header().Get("Location") != missing.Header().Get("Location") {
			t.Fatal("foreign and absent designs returned different not-found responses")
		}
		requireStored(t, id, initial)
		// Use the actual owner for the unverified case, so the SQL predicate alone
		// cannot prevent a write if the verified-route guard is bypassed.
		if _, err := e.pool.Exec(t.Context(), `UPDATE users SET email_verified = false WHERE id = $1`, owner); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := e.queries.SetEmailVerified(context.Background(), owner); err != nil {
				t.Error(err)
			}
		})
		for _, visitor := range []struct{ token, redirect string }{{"", "/login"}, {token, "/verify-email"}} {
			w := putLayout(router, path, visitor.token, mediaType, body)
			requireDesignResponse(t, w, http.StatusSeeOther)
			if loc := w.Header().Get("Location"); loc != visitor.redirect {
				t.Errorf("redirect = %q, want %q", loc, visitor.redirect)
			}
			requireStored(t, id, initial)
		}
	})

	t.Run("replay", func(t *testing.T) {
		id, path := fixture(t)
		body := placementBody(t, layout)
		requireDesignResponse(t, putLayout(router, path, token, mediaType, body), http.StatusNoContent)
		requireStored(t, id, layout)
		requireDesignResponse(t, putLayout(router, path, token, mediaType, body), http.StatusNoContent)
		requireStored(t, id, layout)
	})

	t.Run("concurrent", func(t *testing.T) {
		id, path := fixture(t)
		lock, pid := lockDesign(t, e, id)
		a, b := layout, []wirePlacement{{lights[4].ID, 1, 0, 1, 1}, {lights[5].ID, 0, 0, 0, 1}}
		responses := make(chan *httptest.ResponseRecorder, 2)
		for _, body := range []string{referenceBody(t, a, refFeet), referenceBody(t, b, refMetres)} {
			go func() { responses <- putLayout(router, path, token, mediaType, body) }()
		}
		awaitDesignWaiters(t, e, pid, 2)
		if err := lock.Rollback(t.Context()); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			requireDesignResponse(t, awaitSaveResponse(t, responses), http.StatusNoContent)
		}
		page := requireDesignResponse(t, designRequest(router, http.MethodGet, path, token, ""), http.StatusOK)
		got := stored(t, id)
		switch {
		case reflect.DeepEqual(got, a):
			requireJSONValue(t, editorValue(t, page, "reference"), refFeet)
		case reflect.DeepEqual(got, b):
			requireJSONValue(t, editorValue(t, page, "reference"), refMetres)
		default:
			t.Fatalf("concurrent saves left neither submitted layout: %+v", got)
		}
	})

	t.Run("blocked_update", func(t *testing.T) {
		id, path := fixture(t)
		lock, pid := lockDesign(t, e, id)
		body := placementBody(t, layout)
		responses := make(chan *httptest.ResponseRecorder, 1)
		go func() { responses <- putLayout(router, path, token, mediaType, body) }()
		awaitDesignWaiters(t, e, pid, 1)
		// Keep the lock held until the service's deadline terminates the save.
		if got := requireDesignResponse(t, awaitSaveResponse(t, responses), http.StatusInternalServerError); got != "Internal Server Error\n" {
			t.Fatalf("server response leaked details: %q", got)
		}
		// Confirm PostgreSQL is no longer waiting to apply the write before releasing the lock.
		awaitDesignWaiters(t, e, pid, 0)
		if err := lock.Rollback(t.Context()); err != nil {
			t.Fatal(err)
		}
		requireStored(t, id, initial)
	})
}

func lockDesign(t *testing.T, e designRouteEnv, id uuid.UUID) (pgx.Tx, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := tx.Rollback(ctx); err != nil && err != pgx.ErrTxClosed {
			t.Error(err)
		}
	})
	var pid int
	if err := tx.QueryRow(ctx, `SELECT pg_backend_pid() FROM designs WHERE id = $1 FOR UPDATE`, id).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	return tx, pid
}

func awaitDesignWaiters(t *testing.T, e designRouteEnv, lockerPID, want int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		var got int
		// A second UPDATE can queue behind the first, so follow the lock chain.
		err := e.pool.QueryRow(ctx, `WITH RECURSIVE waiting(pid) AS (
			SELECT $1::int UNION
			SELECT a.pid FROM pg_stat_activity a JOIN waiting w ON w.pid = ANY(pg_blocking_pids(a.pid))
		) SELECT count(*) FROM waiting WHERE pid <> $1`, lockerPID).Scan(&got)
		if err != nil {
			t.Fatal(err)
		}
		if got == want {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("design lock has %d waiting requests, want %d", got, want)
		case <-tick.C:
		}
	}
}

func awaitSaveResponse(t *testing.T, responses <-chan *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	select {
	case w := <-responses:
		return w
	case <-time.After(5 * time.Second):
		t.Fatal("save did not return within its database deadline and test headroom")
		return nil
	}
}
