package http

import (
	"fmt"
	"html/template"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/catalog"
	"github.com/softsrv/light-party/internal/http/handlers"
	"github.com/softsrv/light-party/web"
)

const catalogTestSecret = "router-catalog-test-secret-at-least-32-bytes!!"

// catalogRouter builds the real router over the real embedded templates, the
// way main.go wires it, with a UserService that has no database: it serves
// only requests that carry no session, which Authenticate rejects before any
// user lookup. The routes that need a persisted user are proven on the real
// database in internal/app/router_catalog_integration_test.go, because
// internal/http may not import internal/db (layering_test.go).
func catalogRouter(t *testing.T) http.Handler {
	t.Helper()
	base, err := template.ParseFS(web.FS, "templates/base.html")
	if err != nil {
		t.Fatalf("parse base template: %v", err)
	}
	if _, err := base.ParseFS(web.FS, "templates/partials/*.html"); err != nil {
		t.Fatalf("parse partials: %v", err)
	}
	return NewRouter(t.Context(), RouterConfig{
		UserSvc:   app.NewUserService(nil, nil),
		PhotoSvc:  app.NewPhotoService(nil, nil, app.PhotoServiceConfig{MaxBytes: 1 << 20, MaxPerUser: 1}),
		Renderer:  handlers.NewTemplateRenderer(base, web.FS, "templates"),
		JWTSecret: catalogTestSecret,
	})
}

func getCatalog(t *testing.T, h http.Handler, hx bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/catalog", nil)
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
// runs on the real database in
// internal/app/router_catalog_integration_test.go.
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
			rr := getCatalog(t, catalogRouter(t), tc.hx)
			assertRedirect(t, rr, tc.wantCode, tc.wantLoc, tc.wantHX)
			assertNoCatalog(t, rr.Body.String())
		})
	}
}

func loadCatalogRenderer(t *testing.T) *handlers.TemplateRenderer {
	t.Helper()
	renderer, baseErr, partialErr := handlers.LoadTemplateRenderer(web.FS)
	if baseErr != nil || partialErr != nil {
		t.Fatalf("load embedded templates: base error = %v, partial error = %v", baseErr, partialErr)
	}
	return renderer
}

func TestCatalogPage_RendersHeadingAndZebraTable(t *testing.T) {
	rr := httptest.NewRecorder()
	loadCatalogRenderer(t).Page(rr, http.StatusOK, "catalog.html", map[string]any{
		"User":   app.User{EmailVerified: true},
		"Lights": catalog.All(),
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rr.Code, http.StatusOK)
	}
	main := regexp.MustCompile(`(?s)<main\b[^>]*>(.*?)</main>`).FindStringSubmatch(rr.Body.String())
	if main == nil {
		t.Fatal("missing main content")
	}
	intro, rest, found := strings.Cut(main[1], `<div id="light-catalog"`)
	if !found {
		t.Fatal("missing catalog wrapper after the introduction")
	}
	heading := regexp.MustCompile(`<h1\b[^>]*>Light catalog</h1>`).FindStringIndex(intro)
	description := regexp.MustCompile(`\s*<p\b[^>]*>\s*Every built-in light you can use in a design: style, colour, bulb size and strand length\.\s*</p>`)
	if heading == nil || !description.MatchString(intro[heading[1]:]) {
		t.Fatalf("expected the heading followed by the existing description; introduction = %q", intro)
	}
	wrappedTable := regexp.MustCompile(`(?s)^ class="([^"]*)">\s*<table class="([^"]*)">(.*?)</table>\s*</div>`).FindStringSubmatch(rest)
	if wrappedTable == nil {
		t.Fatal("catalog wrapper does not enclose the table")
	}
	if !slices.Contains(strings.Fields(wrappedTable[1]), "overflow-x-auto") {
		t.Errorf("wrapper classes = %q, want overflow-x-auto", wrappedTable[1])
	}
	for _, class := range []string{"table", "table-zebra"} {
		if !slices.Contains(strings.Fields(wrappedTable[2]), class) {
			t.Errorf("table classes = %q, want %q", wrappedTable[2], class)
		}
	}
	thead := regexp.MustCompile(`(?s)<thead>(.*?)</thead>`).FindStringSubmatch(wrappedTable[3])
	if thead == nil {
		t.Fatal("missing table header")
	}
	var headings []string
	for _, match := range regexp.MustCompile(`(?s)<th\b[^>]*>(.*?)</th>`).FindAllStringSubmatch(thead[1], -1) {
		headings = append(headings, match[1])
	}
	wantHeadings := []string{"Swatch", "Light", "Style", "Colour", "Bulb size", "Strand length"}
	if !slices.Equal(headings, wantHeadings) {
		t.Errorf("column headings = %q, want %q", headings, wantHeadings)
	}
	rows := regexp.MustCompile(`(?s)<tr data-light-id="[^"]+">(.*?)</tr>`).FindAllStringSubmatch(wrappedTable[3], -1)
	if len(rows) == 0 {
		t.Fatal("missing catalog rows")
	}
	badge := regexp.MustCompile(`^\s*<td><span class="([^"]*)" style="background-color: #[[:xdigit:]]{6}" title="[^"]+"></span></td>`)
	for _, row := range rows {
		match := badge.FindStringSubmatch(row[1])
		if match == nil || !slices.Contains(strings.Fields(match[1]), "badge") {
			t.Errorf("row has no colored badge in its first cell: %s", row[0])
		}
	}
}

func TestCatalogPartial_RendersRowsAndEmptyState(t *testing.T) {
	renderer := loadCatalogRenderer(t)
	all := catalog.All()
	if len(all) == 0 {
		t.Fatal("built-in catalog is empty")
	}
	for _, tc := range []struct {
		name   string
		lights []catalog.Light
	}{
		{name: "built-in lights", lights: all},
		{name: "empty", lights: []catalog.Light{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rr := httptest.NewRecorder()
			renderer.Partial(rr, http.StatusOK, "partials/light-catalog.html", map[string]any{"Lights": tc.lights})
			if rr.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d", rr.Code, http.StatusOK)
			}
			body := rr.Body.String()
			tbody := regexp.MustCompile(`(?s)<tbody\b[^>]*>(.*?)</tbody>`).FindStringSubmatch(body)
			if tbody == nil {
				t.Fatal("missing table body")
			}
			rows := regexp.MustCompile(`(?s)<tr\b([^>]*)>(.*?)</tr>`).FindAllStringSubmatch(tbody[1], -1)
			if len(tc.lights) == 0 {
				emptyCell := regexp.MustCompile(`^\s*<td colspan="6"[^>]*>No lights in the catalog\.</td>\s*$`)
				if len(rows) != 1 || strings.Contains(body, "data-light-id=") || !emptyCell.MatchString(rows[0][2]) {
					t.Errorf("want a single six-column empty row, got %q", tbody[1])
				}
				return
			}
			if len(rows) != len(tc.lights) {
				t.Fatalf("table has %d rows, want %d", len(rows), len(tc.lights))
			}
			byID := make(map[string]catalog.Light, len(tc.lights))
			for _, light := range tc.lights {
				byID[light.ID] = light
			}
			idAttr := regexp.MustCompile(`\sdata-light-id="([^"]+)"`)
			cell := regexp.MustCompile(`(?s)<td\b[^>]*>(.*?)</td>`)
			swatch := regexp.MustCompile(`^<span\b[^>]* style="background-color: ([^"]+)" title="([^"]+)"></span>$`)
			for _, row := range rows {
				id := idAttr.FindStringSubmatch(row[1])
				if id == nil {
					t.Errorf("row is missing its light ID: %s", row[0])
					continue
				}
				light, ok := byID[id[1]]
				if !ok {
					t.Errorf("unexpected or duplicate light ID %q", id[1])
					continue
				}
				delete(byID, light.ID)
				cells := cell.FindAllStringSubmatch(row[2], -1)
				if len(cells) != 6 {
					t.Errorf("row %q has %d cells, want 6", light.ID, len(cells))
					continue
				}
				if match := swatch.FindStringSubmatch(cells[0][1]); match == nil || match[1] != light.Hex || match[2] != light.Hex {
					t.Errorf("row %q swatch = %q, want background and title %q", light.ID, cells[0][1], light.Hex)
				}
				wantText := []string{light.Name, light.Style, light.Colour, light.BulbSize, fmt.Sprintf("%d ft", light.LengthFt)}
				for i, want := range wantText {
					if got := cells[i+1][1]; got != template.HTMLEscapeString(want) {
						t.Errorf("row %q column %d = %q, want direct text %q", light.ID, i+2, got, want)
					}
				}
			}
			for id := range byID {
				t.Errorf("missing row for light %q", id)
			}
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
