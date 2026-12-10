//go:build integration

package http

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/softsrv/light-party/internal/catalog"
	"github.com/softsrv/light-party/internal/db"
)

// testQueries connects to the migrated database pointed to by TEST_DATABASE_URL.
// Run with: TEST_DATABASE_URL=... go test -tags integration ./internal/http/...
func testQueries(t *testing.T) *db.Queries {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping integration test")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	return db.New(pool)
}

// persistUser stores a real user row, verified or not, and deletes it when the
// test ends.
func persistUser(t *testing.T, q *db.Queries, verified bool) db.User {
	t.Helper()
	ctx := context.Background()
	id := uuid.New()
	user, err := q.CreateUser(ctx, db.CreateUserParams{
		ID:           id,
		Email:        fmt.Sprintf("catalog-route-%s@example.com", id),
		PasswordHash: "not-a-real-hash",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	t.Cleanup(func() { _ = q.DeleteUserByID(context.Background(), user.ID) })
	if verified {
		if err := q.SetEmailVerified(ctx, user.ID); err != nil {
			t.Fatalf("SetEmailVerified: %v", err)
		}
		user.EmailVerified = true
	}
	return user
}

// 1.6 (real-database half): a persisted unverified user is sent to
// /verify-email and sees no catalog content. Fails when verifiedMW is dropped
// from the route: only that middleware redirects to /verify-email.
func TestIntegration_CatalogRoute_UnverifiedUserRedirected(t *testing.T) {
	q := testQueries(t)
	user := persistUser(t, q, false)
	h := catalogRouter(t, q)

	cases := []struct {
		name     string
		hx       bool
		wantCode int
		wantLoc  string
		wantHX   string
	}{
		{"unverified user", false, http.StatusSeeOther, "/verify-email", ""},
		{"unverified user, htmx", true, http.StatusForbidden, "", "/verify-email"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rr := getCatalog(t, h, &user, tc.hx)
			assertRedirect(t, rr, tc.wantCode, tc.wantLoc, tc.wantHX)
			assertNoCatalog(t, rr.Body.String())
		})
	}
}

// rowFor returns the table row of the light with the given id.
func rowFor(t *testing.T, body, id string) string {
	t.Helper()
	marker := fmt.Sprintf(`data-light-id=%q`, id)
	start := strings.Index(body, marker)
	if start < 0 {
		t.Fatalf("no row for light %q", id)
	}
	end := strings.Index(body[start:], "</tr>")
	if end < 0 {
		t.Fatalf("row for light %q is not closed", id)
	}
	return body[start : start+end]
}

// 1.5 and 1.7: a persisted verified user, resolved by the app's real user
// lookup, gets 200 and every light with every field and a swatch, rendered by
// the handler through the real embedded templates.
func TestIntegration_CatalogRoute_VerifiedUserSeesEveryLight(t *testing.T) {
	q := testQueries(t)
	user := persistUser(t, q, true)
	rr := getCatalog(t, catalogRouter(t, q), &user, false)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	body := rr.Body.String()
	all := catalog.All()
	if len(all) == 0 {
		t.Fatal("catalog is empty")
	}
	if got := strings.Count(body, "data-light-id="); got != len(all) {
		t.Errorf("page lists %d lights, want %d", got, len(all))
	}
	for _, l := range all {
		row := rowFor(t, body, l.ID)
		for _, want := range []string{
			l.Name,
			">" + l.Style + "<",
			">" + l.Colour + "<",
			">" + l.BulbSize + "<",
			fmt.Sprintf(">%d ft<", l.LengthFt),
			"background-color: " + l.Hex,
		} {
			if !strings.Contains(row, want) {
				t.Errorf("row of %s lacks %q: %s", l.ID, want, row)
			}
		}
	}
	if !strings.Contains(body, `href="/catalog"`) {
		t.Error("layout has no link to /catalog")
	}
}
