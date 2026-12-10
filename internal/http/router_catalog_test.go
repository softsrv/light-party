package http

import (
	"html/template"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/auth"
	"github.com/softsrv/light-party/internal/catalog"
	"github.com/softsrv/light-party/internal/db"
	"github.com/softsrv/light-party/internal/http/handlers"
	"github.com/softsrv/light-party/web"
)

const catalogTestSecret = "router-catalog-test-secret-at-least-32-bytes!!"

// catalogRouter builds the real router over the real embedded templates and
// the given queries, the way main.go wires it.
func catalogRouter(t *testing.T, queries *db.Queries) http.Handler {
	t.Helper()
	base, err := template.ParseFS(web.FS, "templates/base.html")
	if err != nil {
		t.Fatalf("parse base template: %v", err)
	}
	if _, err := base.ParseFS(web.FS, "templates/partials/*.html"); err != nil {
		t.Fatalf("parse partials: %v", err)
	}
	return NewRouter(t.Context(), RouterConfig{
		UserSvc:   app.NewUserService(queries, nil),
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

// assertRedirect fails unless rr is the expected redirect.
func assertRedirect(t *testing.T, rr *httptest.ResponseRecorder, code int, loc, hx string) {
	t.Helper()
	if rr.Code != code {
		t.Fatalf("status = %d, want %d", rr.Code, code)
	}
	if got := rr.Header().Get("Location"); got != loc {
		t.Errorf("Location = %q, want %q", got, loc)
	}
	if got := rr.Header().Get("HX-Redirect"); got != hx {
		t.Errorf("HX-Redirect = %q, want %q", got, hx)
	}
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

// 1.6 (DB-free half): a visitor with no session is redirected to /login and
// sees nothing. Authenticate returns before any user lookup when no token is
// presented, so the router needs no database here. The unverified-user half
// runs on the real database in router_catalog_integration_test.go.
func TestCatalogRoute_RedirectsWithoutSession(t *testing.T) {
	cases := []struct {
		name     string
		hx       bool
		wantCode int
		wantLoc  string // Location header
		wantHX   string // HX-Redirect header
	}{
		{"no cookie", false, http.StatusSeeOther, "/login", ""},
		{"no cookie, htmx", true, http.StatusUnauthorized, "", "/login"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rr := getCatalog(t, catalogRouter(t, db.New(nil)), nil, tc.hx)
			assertRedirect(t, rr, tc.wantCode, tc.wantLoc, tc.wantHX)
			assertNoCatalog(t, rr.Body.String())
		})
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
