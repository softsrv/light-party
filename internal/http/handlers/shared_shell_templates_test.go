package handlers_test

import (
	"html/template"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/dop251/goja"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/http/handlers"
	"github.com/softsrv/light-party/internal/http/middleware"
	"github.com/softsrv/light-party/web"
)

func TestSharedShell(t *testing.T) {
	renderer := productionRenderer(t)
	t.Run("signed in", func(t *testing.T) {
		output := renderPage(t, renderer, "dashboard.html", map[string]any{
			"User": app.User{Email: "member@example.com"}, "MaxMB": int64(10),
			"PhotoAccept": stubPhotoAccept, "PhotoTypes": stubPhotoTypes,
		})
		nav := assertSharedShell(t, output, "Dashboard", "max-w-5xl", "member@example.com")
		for _, link := range []struct{ path, label string }{{"/dashboard", "Dashboard"}, {"/catalog", "Catalog"}} {
			if !regexp.MustCompile(`<a\s[^>]*\bhref="` + link.path + `"[^>]*>` + link.label + `</a>`).MatchString(nav) {
				t.Errorf("missing %s navigation link to %s", link.label, link.path)
			}
		}
		account := shellElement(t, nav, "details")
		assertContains(t, account, `>Account</summary>`, `<a href="/profile">Profile</a>`)
		logout := shellElement(t, account, "form")
		assertContains(t, logout, `method="post"`, `action="/auth/logout"`, `type="submit"`, `>Sign Out</button>`)
	})
	t.Run("signed out", func(t *testing.T) {
		output := renderPage(t, renderer, "auth/login.html", map[string]any{})
		assertSharedShell(t, output, "Sign In", "max-w-md", `hx-post="/auth/login"`)
	})
	t.Run("page action slot and title default", func(t *testing.T) {
		// Use the actual base with a fixture page; no production page overrides nav-actions.
		base := template.Must(template.ParseFS(web.FS, "templates/base.html"))
		fixture := fstest.MapFS{
			"templates/fixture.html": {Data: []byte(`{{define "nav-actions"}}<a href="/login">Page action</a>{{end}}{{define "content"}}Fixture content{{end}}`)},
		}
		renderer := handlers.NewTemplateRenderer(base, fixture, "templates")
		output := renderPage(t, renderer, "fixture.html", map[string]any{})
		nav := assertSharedShell(t, output, "Light Party", "max-w-md", "Fixture content")
		assertContains(t, nav, `<a href="/login">Page action</a>`)
		assertContains(t, shellElement(t, nav, "select"), `id="site-theme"`)
	})
}

func TestSharedShellSignedOutNavigation(t *testing.T) {
	output := renderPage(t, productionRenderer(t), "auth/login.html", map[string]any{})
	nav := shellElement(t, shellElement(t, output, "header"), "nav")
	privateAction := regexp.MustCompile(`(?i)\s(?:href\s*=\s*(?:"/(?:dashboard|catalog|profile)"|'/(?:dashboard|catalog|profile)'|/(?:dashboard|catalog|profile)(?:\s|>))|action\s*=\s*(?:"/auth/logout"|'/auth/logout'|/auth/logout(?:\s|>)))`)
	if match := privateAction.FindString(nav); match != "" {
		t.Errorf("signed-out navbar exposes a signed-in action: %s", match)
	}
}

func TestSharedFeedbackAlerts(t *testing.T) {
	renderer := productionRenderer(t)
	for _, tc := range []struct{ partial, field, style, message string }{
		{"error", "Error", "alert-error", "Could not save changes."},
		{"flash", "Message", "alert-success", "Your password has been changed."},
	} {
		t.Run(tc.partial, func(t *testing.T) {
			output := strings.TrimSpace(renderPartial(t, renderer, "partials/"+tc.partial+".html", map[string]any{tc.field: tc.message}))
			assertContains(t, output, `<div role="alert" class="alert `+tc.style+` alert-soft">`, `<span>`+tc.message+`</span>`, `<svg aria-hidden="true"`)
		})
	}
}

func TestSharedThemeMarkup(t *testing.T) {
	if _, err := fs.Stat(web.FS, "static/js/theme.js"); err != nil {
		t.Fatalf("theme initializer is not embedded: %v", err)
	}
	css, err := fs.ReadFile(web.FS, "static/css/app.css")
	if err != nil {
		t.Fatal(err)
	}
	declaration := regexp.MustCompile(`(?m)^\s*themes:\s*([^;]+);`).FindSubmatch(css)
	if declaration == nil {
		t.Fatal("no daisyUI themes declared")
	}
	var compiled []string
	for _, entry := range strings.Split(string(declaration[1]), ",") {
		fields := strings.Fields(entry)
		if len(fields) == 0 {
			t.Fatal("empty daisyUI theme declaration")
		}
		compiled = append(compiled, fields[0])
	}
	if !slices.Equal(compiled, []string{"light", "dark", "dracula"}) {
		t.Fatalf("compiled themes = %v, want light, dark, dracula", compiled)
	}

	renderer := productionRenderer(t)
	for _, tc := range []struct {
		name, page string
		data       map[string]any
	}{
		{"signed out", "auth/login.html", map[string]any{}},
		{"signed in", "dashboard.html", map[string]any{"User": app.User{Email: "member@example.com"}, "MaxMB": int64(10), "PhotoAccept": stubPhotoAccept, "PhotoTypes": stubPhotoTypes}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			middleware.SecurityHeaders(true, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				renderer.Page(w, http.StatusOK, tc.page, tc.data)
			})).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
			if !slices.Contains(strings.Split(response.Header().Get("Content-Security-Policy"), "; "), "script-src 'self'") {
				t.Error("the theme initializer must work under the existing same-origin-only script policy")
			}
			output := response.Body.String()
			assertContains(t, output, `<html lang="en" data-theme="dracula">`)
			header := shellElement(t, output, "header")
			nav := shellElement(t, header, "nav")
			assertContains(t, shellElement(t, nav, "label"), `for="site-theme"`, `>Theme</label>`)
			selectHTML := shellElement(t, nav, "select")
			assertContains(t, selectHTML, `id="site-theme"`)
			assertContains(t, shellElement(t, header, "p"), `id="site-theme-status"`, `role="status"`)
			options := regexp.MustCompile(`<option\b[^>]*>[^<]*</option>`).FindAllString(selectHTML, -1)
			want := []string{`<option value="light">Light</option>`, `<option value="dark">Dark</option>`, `<option value="dracula" selected>Dracula</option>`}
			if !slices.Equal(options, want) {
				t.Errorf("theme options = %v, want %v", options, want)
			}
			head := shellElement(t, output, "head")
			init := strings.Index(head, `<script src="/static/js/theme.js"></script>`)
			stylesheet := strings.Index(head, `<link rel="stylesheet"`)
			if init < 0 || stylesheet < init || strings.Index(output, head)+init >= strings.Index(output, "<body") {
				t.Errorf("expected a blocking same-origin theme script before CSS and body: %s", head)
			}
			if strings.Count(output, `<script src="/static/js/theme.js"`) != 1 {
				t.Error("expected exactly one theme script include")
			}
			assertContains(t, head, `<script src="/static/js/app.js" defer></script>`)
		})
	}
}

func TestSharedThemePersistence(t *testing.T) {
	for _, tc := range []struct{ saved, next string }{
		{"light", "dark"}, {"dark", "dracula"}, {"dracula", "light"},
	} {
		t.Run(tc.saved, func(t *testing.T) {
			store := map[string]string{themeStorageKey: tc.saved}
			page := loadThemeScript(t, store, "")
			assertThemeJS(t, page, "document.documentElement.dataset.theme", tc.saved)
			runThemeJS(t, page, `ready()`)
			assertThemeJS(t, page, "select.value", tc.saved)
			runThemeJS(t, page, `choose("`+tc.next+`")`)
			assertThemeJS(t, page, "document.documentElement.dataset.theme", tc.next)
			assertThemeJS(t, page, "select.value", tc.next)
			if stored := store[themeStorageKey]; stored != tc.next {
				t.Fatalf("stored preference = %q, want %q", stored, tc.next)
			}
			reload := loadThemeScript(t, store, "")
			assertThemeJS(t, reload, "document.documentElement.dataset.theme", tc.next)
			runThemeJS(t, reload, `ready()`)
			assertThemeJS(t, reload, "select.value", tc.next)

			runThemeJS(t, reload, `choose("stale-theme")`)
			assertThemeJS(t, reload, "document.documentElement.dataset.theme", tc.next)
			assertThemeJS(t, reload, "select.value", tc.next)
			if stored := store[themeStorageKey]; stored != tc.next {
				t.Errorf("unsupported choice changed stored preference to %q", stored)
			}
		})
	}
}

func TestSharedThemeStorageFailures(t *testing.T) {
	for _, tc := range []struct {
		name, saved, failure, initial, readStatus, writeStatus, stored string
	}{
		{name: "missing", initial: "dracula", stored: "light"},
		{name: "empty", initial: "dracula", stored: "light"},
		{name: "unrecognized", saved: "retired-theme", initial: "dracula", stored: "light"},
		{name: "storage getter throws", saved: "dark", failure: "access", initial: "dracula", stored: "dark",
			readStatus: "Could not read your saved theme.", writeStatus: "Could not save your theme preference. This change applies to this page only."},
		{name: "read throws", saved: "dark", failure: "read", initial: "dracula", stored: "light",
			readStatus: "Could not read your saved theme."},
		{name: "write throws", saved: "dark", failure: "write", initial: "dark", stored: "dark",
			writeStatus: "Could not save your theme preference. This change applies to this page only."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := map[string]string{}
			if tc.name != "missing" {
				store[themeStorageKey] = tc.saved
			}
			page := loadThemeScript(t, store, tc.failure)
			assertThemeJS(t, page, "document.documentElement.dataset.theme", tc.initial)
			runThemeJS(t, page, `ready()`)
			assertThemeJS(t, page, "select.value", tc.initial)
			assertThemeJS(t, page, "status.textContent", tc.readStatus)
			if got, present := store[themeStorageKey]; got != tc.saved || present != (tc.name != "missing") {
				t.Fatalf("initialization modified storage: present=%t, value=%q", present, got)
			}

			runThemeJS(t, page, `choose("light")`)
			assertThemeJS(t, page, "document.documentElement.dataset.theme", "light")
			assertThemeJS(t, page, "select.value", "light")
			assertThemeJS(t, page, "status.textContent", tc.writeStatus)
			if got := store[themeStorageKey]; got != tc.stored {
				t.Errorf("stored preference = %q, want %q", got, tc.stored)
			}
		})
	}
}

const themeStorageKey = "light-party-theme"

// Model only the browser-owned boundaries. Each load starts with the HTML default
// and has no controls until the fixture dispatches DOMContentLoaded.
func loadThemeScript(t *testing.T, store map[string]string, failure string) *goja.Runtime {
	t.Helper()
	script, err := fs.ReadFile(web.FS, "static/js/theme.js")
	if err != nil {
		t.Fatal(err)
	}
	vm := goja.New()
	if err := vm.Set("storageFailure", failure); err != nil {
		t.Fatal(err)
	}
	if err := vm.Set("readPreference", func(key string) any {
		if value, ok := store[key]; ok {
			return value
		}
		return goja.Null()
	}); err != nil {
		t.Fatal(err)
	}
	if err := vm.Set("writePreference", func(key, value string) { store[key] = value }); err != nil {
		t.Fatal(err)
	}
	runThemeJS(t, vm, `
		let isReady = false;
		let onReady, onChange;
		const select = {
			value: 'dracula',
			addEventListener(type, callback) { if (type === 'change') onChange = callback; }
		};
		const status = { textContent: '' };
		const document = {
			documentElement: { dataset: { theme: 'dracula' } },
			addEventListener(type, callback) { if (type === 'DOMContentLoaded') onReady = callback; },
			getElementById(id) {
				if (!isReady) return null;
				return { 'site-theme': select, 'site-theme-status': status }[id] || null;
			}
		};
		const store = {
			getItem(key) {
				if (storageFailure === 'read') throw new Error('read unavailable');
				return readPreference(key);
			},
			setItem(key, value) {
				if (storageFailure === 'write') throw new Error('write unavailable');
				writePreference(key, value);
			}
		};
		Object.defineProperty(globalThis, 'localStorage', {
			get() {
				if (storageFailure === 'access') throw new Error('storage unavailable');
				return store;
			}
		});
		function ready() { isReady = true; onReady(); }
		function choose(value) { select.value = value; onChange({ target: select }); }
	`)
	runThemeJS(t, vm, string(script))
	return vm
}

func runThemeJS(t *testing.T, vm *goja.Runtime, code string) goja.Value {
	t.Helper()
	value, err := vm.RunString(code)
	if err != nil {
		t.Fatalf("execute theme script or fixture: %v", err)
	}
	return value
}

func assertThemeJS(t *testing.T, vm *goja.Runtime, expression, want string) {
	t.Helper()
	if got := runThemeJS(t, vm, expression).String(); got != want {
		t.Errorf("%s = %q, want %q", expression, got, want)
	}
}
