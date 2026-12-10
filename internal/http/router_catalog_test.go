package http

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
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/auth"
	"github.com/softsrv/light-party/internal/catalog"
	"github.com/softsrv/light-party/internal/db"
	"github.com/softsrv/light-party/internal/http/handlers"
	"github.com/softsrv/light-party/web"
)

const catalogTestSecret = "router-catalog-test-secret-at-least-32-bytes!!"

// userDB is a db.DBTX whose only query, GetUserByID, answers with one user.
// Anything else is a test bug and fails loudly.
type userDB struct{ user db.User }

func (d userDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, fmt.Errorf("unexpected Exec")
}

func (d userDB) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, fmt.Errorf("unexpected Query")
}

func (d userDB) QueryRow(context.Context, string, ...any) pgx.Row { return userRow(d) }

type userRow struct{ user db.User }

// Scan fills the eight columns of db.GetUserByID in their declared order.
func (r userRow) Scan(dest ...any) error {
	if len(dest) != 8 {
		return fmt.Errorf("scan into %d columns, want the 8 of users", len(dest))
	}
	*dest[0].(*uuid.UUID) = r.user.ID
	*dest[1].(*string) = r.user.Email
	*dest[2].(*string) = r.user.PasswordHash
	*dest[3].(*bool) = r.user.EmailVerified
	*dest[4].(*int32) = r.user.FailedLoginAttempts
	*dest[5].(*pgtype.Timestamptz) = r.user.LockedUntil
	*dest[6].(*pgtype.Timestamptz) = r.user.CreatedAt
	*dest[7].(*pgtype.Timestamptz) = r.user.UpdatedAt
	return nil
}

// catalogRouter builds the real router over the real embedded templates and a
// fake database holding user, the way main.go wires it.
func catalogRouter(t *testing.T, user db.User) http.Handler {
	t.Helper()
	base, err := template.ParseFS(web.FS, "templates/base.html")
	if err != nil {
		t.Fatalf("parse base template: %v", err)
	}
	if _, err := base.ParseFS(web.FS, "templates/partials/*.html"); err != nil {
		t.Fatalf("parse partials: %v", err)
	}
	return NewRouter(t.Context(), RouterConfig{
		Queries:   db.New(userDB{user: user}),
		PhotoSvc:  app.NewPhotoService(nil, nil, app.PhotoServiceConfig{MaxBytes: 1 << 20, MaxPerUser: 1}),
		Renderer:  handlers.NewTemplateRenderer(base, web.FS, "templates"),
		JWTSecret: catalogTestSecret,
	})
}

func getCatalog(t *testing.T, h http.Handler, user *db.User, hx bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/catalog", nil)
	if user != nil {
		tp, err := auth.IssueAccessToken(user.ID, user.Email, catalogTestSecret, 15*time.Minute)
		if err != nil {
			t.Fatalf("issue token: %v", err)
		}
		req.AddCookie(&http.Cookie{Name: "access_token", Value: tp.AccessToken})
	}
	if hx {
		req.Header.Set("HX-Request", "true")
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func newUser(verified bool) db.User {
	return db.User{ID: uuid.New(), Email: "grace@example.com", EmailVerified: verified}
}

// assertNoCatalog fails if body shows any catalog light.
func assertNoCatalog(t *testing.T, body string) {
	t.Helper()
	for _, l := range catalog.All() {
		if strings.Contains(body, l.Name) {
			t.Fatalf("response shows catalog light %q", l.Name)
		}
	}
	if strings.Contains(body, "light-catalog") {
		t.Fatal("response holds the catalog partial")
	}
}

// 1.6: signed-out and unverified visitors are redirected and see nothing.
func TestCatalogRoute_RedirectsUnauthenticatedAndUnverified(t *testing.T) {
	unverified := newUser(false)
	verified := newUser(true)
	cases := []struct {
		name     string
		user     *db.User
		hx       bool
		wantCode int
		wantLoc  string // Location header
		wantHX   string // HX-Redirect header
	}{
		{"no cookie", nil, false, http.StatusSeeOther, "/login", ""},
		{"no cookie, htmx", nil, true, http.StatusUnauthorized, "", "/login"},
		// These two fail when verifiedMW is dropped from the route: only the
		// verified-email middleware sends an unverified user to /verify-email.
		{"unverified user", &unverified, false, http.StatusSeeOther, "/verify-email", ""},
		{"unverified user, htmx", &unverified, true, http.StatusForbidden, "", "/verify-email"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// The router's user is the one whose token is presented; for the
			// no-cookie case any user will do.
			u := verified
			if tc.user != nil {
				u = *tc.user
			}
			rr := getCatalog(t, catalogRouter(t, u), tc.user, tc.hx)
			if rr.Code != tc.wantCode {
				t.Fatalf("status = %d, want %d", rr.Code, tc.wantCode)
			}
			if got := rr.Header().Get("Location"); got != tc.wantLoc {
				t.Errorf("Location = %q, want %q", got, tc.wantLoc)
			}
			if got := rr.Header().Get("HX-Redirect"); got != tc.wantHX {
				t.Errorf("HX-Redirect = %q, want %q", got, tc.wantHX)
			}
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

// 1.7: a verified user sees every light, with every field and a swatch.
func TestCatalogRoute_VerifiedUserSeesEveryLight(t *testing.T) {
	user := newUser(true)
	rr := getCatalog(t, catalogRouter(t, user), &user, false)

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

// 1.8: the partial alone, executed from its own parse of the embedded
// templates (never the renderer's shared set, which must stay unexecuted so
// the renderer can still clone it), has no inline script and no hx-on.
func TestCatalogPartial_NoInlineScriptNoHxOn(t *testing.T) {
	base, err := template.ParseFS(web.FS, "templates/base.html")
	if err != nil {
		t.Fatalf("parse base template: %v", err)
	}
	if _, err := base.ParseFS(web.FS, "templates/partials/*.html"); err != nil {
		t.Fatalf("parse partials: %v", err)
	}
	all := catalog.All()
	var out strings.Builder
	if err := base.ExecuteTemplate(&out, "partials/light-catalog.html", map[string]any{"Lights": all}); err != nil {
		t.Fatalf("execute partial: %v", err)
	}
	got := out.String()
	if !strings.Contains(got, all[0].Name) {
		t.Fatalf("partial output holds no light name: %q", got)
	}
	for _, banned := range []string{"<script", "hx-on"} {
		if strings.Contains(strings.ToLower(got), banned) {
			t.Errorf("partial output contains %q", banned)
		}
	}
}
