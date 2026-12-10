package handlers_test

import (
	"bytes"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/dop251/goja"
	"github.com/google/uuid"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/http/handlers"
	"github.com/softsrv/light-party/internal/http/middleware"
	"github.com/softsrv/light-party/web"
)

func TestDomainModelTemplates(t *testing.T) {
	base, err := template.ParseFS(web.FS, "templates/base.html", "templates/partials/*.html")
	if err != nil {
		t.Fatalf("parse production base and partial templates: %v", err)
	}
	renderer := handlers.NewTemplateRenderer(base, web.FS, "templates")
	created := time.Date(2024, time.January, 2, 15, 4, 0, 0, time.UTC)
	user := app.User{ID: uuid.New(), Email: "member@example.com", EmailVerified: true, CreatedAt: created}

	t.Run("profile", func(t *testing.T) {
		output := renderPage(t, renderer, "profile.html", map[string]any{"User": user})
		assertContains(t, output, "member@example.com", "Member since January 2, 2024", "Sign Out", "</html>")
	})
	t.Run("dashboard", func(t *testing.T) {
		output := renderPage(t, renderer, "dashboard.html", map[string]any{"User": user, "MaxMB": int64(17), "Photos": []app.Photo{}})
		main := shellElement(t, output, "main")
		assertContains(t, shellElement(t, main, "h1"), `>Welcome back</h1>`)
		assertContains(t, main, `>member@example.com</p>`)
		photos := shellElement(t, main, "section")
		assertContains(t, shellElement(t, photos, "h2"), `>Your house photos</h2>`)
		assertContains(t, photos, "JPEG, PNG, or WebP up to 17 MB.", "No photos yet. Upload one to get started.")
		form := shellElement(t, photos, "form")
		assertBrowseAttrs(t, form, "form", map[string]string{
			"action": "/photos", "method": "post", "enctype": "multipart/form-data", "data-reset-on-success": "",
			"hx-post": "/photos", "hx-encoding": "multipart/form-data", "hx-target": "#photo-gallery", "hx-swap": "outerHTML",
		})
		assertBrowseAttrs(t, form, "input", map[string]string{
			"id": "house-photo", "name": "photo", "type": "file", "accept": "image/jpeg,image/png,image/webp", "required": "",
		})
		assertBrowseClasses(t, form, "input", "file-input", "file-input-bordered")
		label := shellElement(t, form, "label")
		assertBrowseAttrs(t, label, "label", map[string]string{"for": "house-photo"})
		assertContains(t, label, `>House photo</label>`)
		button := shellElement(t, form, "button")
		assertBrowseAttrs(t, button, "button", map[string]string{"type": "submit"})
		indicator := shellElement(t, button, "span")
		assertBrowseClasses(t, indicator, "span", "htmx-indicator", "")
		_, afterIndicator, _ := strings.Cut(button, indicator)
		if label := strings.TrimSpace(strings.TrimSuffix(afterIndicator, "</button>")); label != "Upload" {
			t.Errorf("submit button label = %q, want Upload", label)
		}
		if strings.Index(photos, form) >= strings.Index(photos, `id="photo-gallery"`) {
			t.Error("upload form should precede the gallery")
		}
	})
	t.Run("populated and empty session list", func(t *testing.T) {
		ip := netip.MustParseAddr("192.0.2.4")
		deviceName := "Laptop"
		session := app.Session{ID: uuid.New(), DeviceName: &deviceName, IpAddress: &ip, LastUsedAt: created, CreatedAt: created}
		output := renderPartial(t, renderer, "partials/session-list.html", map[string]any{"Sessions": []app.Session{session}})
		assertContains(t, output, "Laptop", "192.0.2.4", "Last used Jan 2, 2024 15:04", "Created Jan 2, 2024", "/auth/sessions/"+session.ID.String())
		unknown := app.Session{ID: uuid.New(), LastUsedAt: created, CreatedAt: created}
		output = renderPartial(t, renderer, "partials/session-list.html", map[string]any{"Sessions": []app.Session{unknown}})
		assertContains(t, output, "Unknown device", "/auth/sessions/"+unknown.ID.String())
		if strings.Contains(output, "&lt;nil&gt;") {
			t.Error("absent session IP should not render a nil value")
		}
		output = renderPartial(t, renderer, "partials/session-list.html", map[string]any{"Sessions": []app.Session{}})
		assertContains(t, output, "No active sessions.")
	})
	t.Run("populated and empty photo gallery", func(t *testing.T) {
		photo := app.Photo{ID: uuid.New(), ContentType: "image/png", SizeBytes: 12, CreatedAt: created}
		for _, tc := range []struct {
			name   string
			photos []app.Photo
			err    string
		}{
			{name: "populated", photos: []app.Photo{photo}},
			{name: "empty"},
			{name: "inline error", photos: []app.Photo{photo}, err: "Failed to delete photo. Please try again."},
		} {
			t.Run(tc.name, func(t *testing.T) {
				output := strings.TrimSpace(renderPartial(t, renderer, "partials/photo-gallery.html", map[string]any{
					"Photos": tc.photos, "Error": tc.err,
				}))
				assertPhotoGalleryRoot(t, output)
				if tc.err != "" {
					assertContains(t, output, `role="alert"`, `<span>`+tc.err+`</span>`)
				}
				if len(tc.photos) == 0 {
					assertContains(t, shellElement(t, output, "p"), "No photos yet. Upload one to get started.")
					return
				}
				card := shellElement(t, output, "li")
				assertBrowseClasses(t, card, "li", "card-sm", "card-compact")
				photoPath := "/photos/" + photo.ID.String()
				assertBrowseAttrs(t, card, "img", map[string]string{"src": photoPath, "alt": "House photo uploaded Jan 2, 2024"})
				assertContains(t, shellElement(t, card, "time"), `>Jan 2, 2024</time>`)
				link := shellElement(t, card, "a")
				assertBrowseAttrs(t, link, "a", map[string]string{"href": photoPath + "/designs"})
				assertContains(t, link, `>Manage designs</a>`)
				button := shellElement(t, card, "button")
				assertBrowseAttrs(t, button, "button", map[string]string{
					"type": "button", "hx-delete": photoPath, "hx-target": "#photo-gallery", "hx-swap": "outerHTML",
					"hx-confirm": "Delete this photo? Its designs will be deleted too.",
				})
				if label := strings.TrimSpace(button[strings.Index(button, ">")+1 : len(button)-len("</button>")]); label != "Delete" {
					t.Errorf("photo action label = %q, want Delete", label)
				}
			})
		}
	})
}

func TestDomainModelTemplatesDetectLateExecutionError(t *testing.T) {
	base := template.Must(template.New("base.html").Parse(`{{template "content" .}}`))
	fsys := fstest.MapFS{
		"templates/broken.html": {Data: []byte(`{{define "content"}}already written{{.MissingField}}{{end}}`)},
	}
	renderer := handlers.NewTemplateRenderer(base, fsys, "templates")
	response, err := recordTemplate(renderer.Page, "broken.html", app.User{})
	if response.Code != http.StatusOK || response.Body.String() != "already written" {
		t.Fatalf("fixture did not fail after committing 200 and writing HTML: %d %q", response.Code, response.Body.String())
	}
	if err == nil || !strings.Contains(err.Error(), "MissingField") {
		t.Fatalf("late execution error was not detected: %v", err)
	}
}

func TestSharedShell(t *testing.T) {
	renderer := productionRenderer(t)
	t.Run("signed in", func(t *testing.T) {
		output := renderPage(t, renderer, "dashboard.html", map[string]any{
			"User": app.User{Email: "member@example.com"}, "MaxMB": int64(10),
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
		{"signed in", "dashboard.html", map[string]any{"User": app.User{Email: "member@example.com"}, "MaxMB": int64(10)}},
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

func assertSharedShell(t *testing.T, output, title, width, content string) string {
	t.Helper()
	body := shellElement(t, output, "body")
	nav := shellElement(t, shellElement(t, body, "header"), "nav")
	assertContains(t, nav, `aria-label="Primary"`, `href="/"`, `>Light Party</a>`)
	main := shellElement(t, body, "main")
	classes := strings.Fields(strings.SplitN(strings.TrimPrefix(main, `<main class="`), `"`, 2)[0])
	for _, class := range []string{"container", "mx-auto", width} {
		if !slices.Contains(classes, class) {
			t.Errorf("main is missing class %q: %v", class, classes)
		}
	}
	assertContains(t, main, content)
	assertContains(t, shellElement(t, body, "footer"), "Light Party")
	assertContains(t, shellElement(t, output, "head"), "<title>"+title+"</title>")
	return nav
}

// shellElement scopes checks to a non-nested landmark or control in a known template render.
func shellElement(t *testing.T, output, tag string) string {
	t.Helper()
	start := regexp.MustCompile(`<` + tag + `(?:\s|>)`).FindStringIndex(output)
	if start != nil {
		closeTag := "</" + tag + ">"
		if end := strings.Index(output[start[1]:], closeTag); end >= 0 {
			return output[start[0] : start[1]+end+len(closeTag)]
		}
	}
	t.Fatalf("no complete <%s> element in %s", tag, output)
	return ""
}

// assertPhotoGalleryRoot checks the boundary of the gallery's div, accounting
// for nested divs in the alert and card bodies.
func assertPhotoGalleryRoot(t *testing.T, output string) {
	t.Helper()
	divs := regexp.MustCompile(`</?div(?:\s[^>]*|)>`).FindAllStringIndex(output, -1)
	if len(divs) == 0 || divs[0][0] != 0 {
		t.Fatalf("gallery fragment does not start with its root div: %s", output)
	}
	assertBrowseAttrs(t, output, "div", map[string]string{"id": "photo-gallery"})
	depth, ids := 0, 0
	for _, loc := range divs {
		tag := output[loc[0]:loc[1]]
		if tag == "</div>" {
			depth--
		} else {
			depth++
			if browseAttrs(t, tag, "div")["id"] == "photo-gallery" {
				ids++
			}
		}
		if depth == 0 {
			if loc[1] != len(output) || ids != 1 {
				t.Fatalf("expected one complete #photo-gallery root: %s", output)
			}
			return
		}
	}
	t.Fatalf("gallery root is not closed: %s", output)
}

// browseAttrs reads the first opening tag of this kind in a scoped template fragment.
// The templates use double-quoted values and bare boolean attributes.
func browseAttrs(t *testing.T, fragment, tag string) map[string]string {
	t.Helper()
	open := regexp.MustCompile(`<` + tag + `(?:\s[^>]*|/?)>`).FindString(fragment)
	if open == "" {
		t.Fatalf("no <%s> tag in %s", tag, fragment)
	}
	attrs := make(map[string]string)
	pattern := regexp.MustCompile(`\s+([\w-]+)(?:="([^"]*)")?`)
	for _, match := range pattern.FindAllStringSubmatch(open, -1) {
		attrs[match[1]] = match[2]
	}
	return attrs
}

func assertBrowseAttrs(t *testing.T, fragment, tag string, want map[string]string) {
	t.Helper()
	attrs := browseAttrs(t, fragment, tag)
	for name, value := range want {
		if got, ok := attrs[name]; !ok || got != value {
			t.Errorf("<%s> %s = %q (present: %v), want %q", tag, name, got, ok, value)
		}
	}
}

func assertBrowseClasses(t *testing.T, fragment, tag, want, obsolete string) {
	t.Helper()
	classes := strings.Fields(browseAttrs(t, fragment, tag)["class"])
	if !slices.Contains(classes, want) {
		t.Errorf("<%s> classes %v missing %q", tag, classes, want)
	}
	if obsolete != "" && slices.Contains(classes, obsolete) {
		t.Errorf("<%s> classes %v contain obsolete %q", tag, classes, obsolete)
	}
}

func renderPage(t *testing.T, renderer *handlers.TemplateRenderer, page string, data any) string {
	t.Helper()
	return renderTemplate(t, renderer.Page, page, data)
}

func renderPartial(t *testing.T, renderer *handlers.TemplateRenderer, name string, data any) string {
	t.Helper()
	return renderTemplate(t, renderer.Partial, name, data)
}

func renderTemplate(t *testing.T, render func(http.ResponseWriter, int, string, any), name string, data any) string {
	t.Helper()
	response, err := recordTemplate(render, name, data)
	if err != nil {
		t.Fatalf("render %s: %v", name, err)
	}
	return response.Body.String()
}

// The renderer reports execution errors through slog after committing the status.
// Keep callers serial while temporarily capturing the process-wide default logger.
func recordTemplate(render func(http.ResponseWriter, int, string, any), name string, data any) (*httptest.ResponseRecorder, error) {
	var logs bytes.Buffer
	logger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelError})))
	defer slog.SetDefault(logger)

	response := httptest.NewRecorder()
	render(response, http.StatusOK, name, data)
	if response.Code != http.StatusOK || logs.Len() != 0 {
		return response, fmt.Errorf("status %d; renderer errors: %s", response.Code, &logs)
	}
	return response, nil
}

func assertContains(t *testing.T, output string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(output, want) {
			t.Errorf("rendered output does not contain %q: %s", want, output)
		}
	}
}
