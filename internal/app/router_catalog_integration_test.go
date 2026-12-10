//go:build integration

package app_test

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/auth"
	"github.com/softsrv/light-party/internal/catalog"
	"github.com/softsrv/light-party/internal/db"
	internalhttp "github.com/softsrv/light-party/internal/http"
	"github.com/softsrv/light-party/internal/http/handlers"
	"github.com/softsrv/light-party/web"
)

// These route proofs live in internal/app, not internal/http, because they
// persist real users through internal/db, which internal/http may not import
// (internal/http/layering_test.go).

const catalogRouteSecret = "router-catalog-integration-secret-32-bytes!!"

// catalogRouteRouter builds the real router over the real embedded templates
// and the app's real UserService on the migrated database, the way main.go
// wires it.
func catalogRouteRouter(t *testing.T, queries *db.Queries) http.Handler {
	t.Helper()
	base, err := template.ParseFS(web.FS, "templates/base.html", "templates/partials/*.html")
	if err != nil {
		t.Fatalf("parse templates: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return internalhttp.NewRouter(ctx, internalhttp.RouterConfig{
		UserSvc:   app.NewUserService(queries, nil),
		PhotoSvc:  app.NewPhotoService(nil, nil, app.PhotoServiceConfig{MaxBytes: 1 << 20, MaxPerUser: 1}),
		Renderer:  handlers.NewTemplateRenderer(base, web.FS, "templates"),
		JWTSecret: catalogRouteSecret,
	})
}

// persistCatalogUser stores a real user row, verified or not, and deletes it
// when the test ends.
func persistCatalogUser(t *testing.T, q *db.Queries, verified bool) db.User {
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

func getCatalogAs(t *testing.T, h http.Handler, user db.User, hx bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/catalog", nil)
	tp, err := auth.IssueAccessToken(user.ID, user.Email, catalogRouteSecret, 15*time.Minute)
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	req.AddCookie(&http.Cookie{Name: "access_token", Value: tp.AccessToken})
	if hx {
		req.Header.Set("HX-Request", "true")
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

// 1.6 (real-database half): a persisted unverified user is sent to
// /verify-email and sees no catalog content. Fails when verifiedMW is dropped
// from the route: only that middleware redirects to /verify-email. The
// no-session half is TestCatalogRoute_RedirectsWithoutSession in internal/http.
func TestIntegration_CatalogRoute_UnverifiedUserRedirected(t *testing.T) {
	q := db.New(testDB(t))
	user := persistCatalogUser(t, q, false)
	h := catalogRouteRouter(t, q)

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
			rr := getCatalogAs(t, h, user, tc.hx)
			if rr.Code != tc.wantCode {
				t.Fatalf("status = %d, want %d", rr.Code, tc.wantCode)
			}
			if got := rr.Header().Get("Location"); got != tc.wantLoc {
				t.Errorf("Location = %q, want %q", got, tc.wantLoc)
			}
			if got := rr.Header().Get("HX-Redirect"); got != tc.wantHX {
				t.Errorf("HX-Redirect = %q, want %q", got, tc.wantHX)
			}
			body := rr.Body.String()
			for _, l := range catalog.All() {
				if strings.Contains(body, l.Name) {
					t.Fatalf("response shows catalog light %q", l.Name)
				}
			}
			if strings.Contains(body, "light-catalog") {
				t.Fatal("response holds the catalog partial")
			}
		})
	}
}

// catalogRowFor returns the table row of the light with the given id.
func catalogRowFor(t *testing.T, body, id string) string {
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
	q := db.New(testDB(t))
	user := persistCatalogUser(t, q, true)
	rr := getCatalogAs(t, catalogRouteRouter(t, q), user, false)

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
		row := catalogRowFor(t, body, l.ID)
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
