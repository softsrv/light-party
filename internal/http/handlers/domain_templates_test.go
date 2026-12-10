package handlers_test

import (
	"html/template"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/http/handlers"
	"github.com/softsrv/light-party/web"
)

func TestDomainModelTemplates(t *testing.T) {
	base, err := template.ParseFS(web.FS, "templates/base.html", "templates/partials/*.html", "templates/profile.html", "templates/dashboard.html")
	if err != nil {
		t.Fatalf("parse production base and partial templates: %v", err)
	}
	renderer := handlers.NewTemplateRenderer(base, web.FS, "templates")
	created := time.Date(2024, time.January, 2, 15, 4, 0, 0, time.UTC)
	user := app.User{ID: uuid.New(), Email: "member@example.com", EmailVerified: true, CreatedAt: created}

	t.Run("profile", func(t *testing.T) {
		output := renderPage(t, renderer, "profile.html", map[string]any{"User": user})
		assertContains(t, output, "member@example.com", "Member since January 2, 2024")
	})
	t.Run("dashboard", func(t *testing.T) {
		output := renderPage(t, renderer, "dashboard.html", map[string]any{"User": user, "MaxMB": int64(10), "Photos": []app.Photo{}})
		assertContains(t, output, "member@example.com", "No photos yet. Upload one to get started.")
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
		output = renderPartial(t, renderer, "partials/session-list.html", map[string]any{"Sessions": []app.Session{}})
		assertContains(t, output, "No active sessions.")
	})
	t.Run("populated and empty photo gallery", func(t *testing.T) {
		photo := app.Photo{ID: uuid.New(), ContentType: "image/png", SizeBytes: 12, CreatedAt: created}
		output := renderPartial(t, renderer, "partials/photo-gallery.html", map[string]any{"Photos": []app.Photo{photo}})
		assertContains(t, output, "/photos/"+photo.ID.String(), "House photo uploaded Jan 2, 2024", "Jan 2, 2024")
		output = renderPartial(t, renderer, "partials/photo-gallery.html", map[string]any{"Photos": []app.Photo{}})
		assertContains(t, output, "No photos yet. Upload one to get started.")
	})
}

func renderPage(t *testing.T, renderer *handlers.TemplateRenderer, page string, data any) string {
	t.Helper()
	recorder := httptest.NewRecorder()
	watcher := &renderErrorWatcher{ResponseRecorder: recorder}
	renderer.Page(watcher, 200, page, data)
	watcher.check(t, page)
	return recorder.Body.String()
}

func renderPartial(t *testing.T, renderer *handlers.TemplateRenderer, name string, data any) string {
	t.Helper()
	recorder := httptest.NewRecorder()
	watcher := &renderErrorWatcher{ResponseRecorder: recorder}
	renderer.Partial(watcher, 200, name, data)
	watcher.check(t, name)
	return recorder.Body.String()
}

type renderErrorWatcher struct {
	*httptest.ResponseRecorder
	executionErr error
}

func (w *renderErrorWatcher) Write(p []byte) (int, error) {
	if strings.Contains(string(p), "Internal Server Error") {
		w.executionErr = templateExecutionError("renderer returned an internal server error")
	}
	return w.ResponseRecorder.Write(p)
}

func (w *renderErrorWatcher) WriteString(s string) (int, error) {
	if strings.Contains(s, "Internal Server Error") {
		w.executionErr = templateExecutionError("renderer returned an internal server error")
	}
	return w.ResponseRecorder.WriteString(s)
}

func (w *renderErrorWatcher) check(t *testing.T, name string) {
	t.Helper()
	if w.executionErr != nil {
		t.Fatalf("render %s: %v", name, w.executionErr)
	}
	if w.Code != 200 {
		t.Fatalf("render %s status = %d, want 200", name, w.Code)
	}
}

type templateExecutionError string

func (e templateExecutionError) Error() string { return string(e) }

func assertContains(t *testing.T, output string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(output, want) {
			t.Errorf("rendered output does not contain %q: %s", want, output)
		}
	}
}
