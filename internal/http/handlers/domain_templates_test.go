package handlers_test

import (
	"fmt"
	"html/template"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/http/handlers"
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
		output := renderPage(t, renderer, "profile.html", map[string]any{"User": user, "PasswordMinLen": authMinLen})
		assertContains(t, output, "member@example.com", "Member since January 2, 2024", "Sign Out", "</html>")
		main := shellElement(t, output, "main")
		t.Run("sections and labels", func(t *testing.T) {
			assertContains(t, shellElement(t, main, "h1"), `>Profile</h1>`)
			assertContains(t, main, `>Account</h2>`, `>Change Password</h2>`, `>Active Sessions</h2>`, `>Danger Zone</h2>`,
				`>`+user.Email+`</p>`, `>Member since January 2, 2024</p>`,
				`>Permanently delete your account and all associated data. This cannot be undone.</p>`)
			fields := regexp.MustCompile(`(?s)<fieldset\b[^>]*>.*?</fieldset>`).FindAllString(main, -1)
			labels := []string{"Current Password", "New Password", "Confirm New Password"}
			if len(fields) != len(labels) {
				t.Fatalf("got %d password fieldsets, want %d", len(fields), len(labels))
			}
			for i, field := range fields {
				assertBrowseClasses(t, field, "fieldset", "fieldset", "")
				label := shellElement(t, field, "label")
				assertBrowseClasses(t, label, "label", "label", "")
				assertContains(t, label, ">"+labels[i]+"</label>")
				assertBrowseClasses(t, field, "input", "input", "")
			}
		})
		t.Run("password form", func(t *testing.T) {
			form := shellElement(t, main, "form")
			assertBrowseAttrs(t, form, "form", map[string]string{
				"hx-post": "/profile/change-password", "hx-target": "#password-result", "hx-swap": "innerHTML",
			})
			assertContains(t, main, `<div id="password-result"`)
			fields := regexp.MustCompile(`(?s)<fieldset\b[^>]*>.*?</fieldset>`).FindAllString(form, -1)
			want := []struct{ id, autocomplete string }{
				{"current_password", "current-password"}, {"new_password", "new-password"}, {"confirm_password", "new-password"},
			}
			if len(fields) != len(want) {
				t.Fatalf("got %d password fieldsets, want %d", len(fields), len(want))
			}
			for i, field := range fields {
				id := want[i].id
				assertBrowseAttrs(t, field, "label", map[string]string{"for": id})
				assertBrowseAttrs(t, field, "input", map[string]string{
					"id": id, "name": id, "type": "password", "required": "", "autocomplete": want[i].autocomplete,
				})
				// Only new_password carries the configured minimum; the
				// current and confirm inputs carry none.
				attrs := authAttrs(authTag(t, field, "input"))
				if minlen, ok := attrs["minlength"]; id == "new_password" {
					if !ok || minlen != fmt.Sprint(authMinLen) {
						t.Errorf("new_password minlength = %q (present: %v), want %d", minlen, ok, authMinLen)
					}
				} else if ok {
					t.Errorf("%s must not carry minlength, got %q", id, minlen)
				}
				button := shellElement(t, field, "button")
				assertBrowseAttrs(t, button, "button", map[string]string{"type": "button", "data-toggle-pwd": id})
				icons := authTags(button, "svg")
				if len(icons) != 2 {
					t.Errorf("%s visibility button has %d icons, want 2", id, len(icons))
					continue
				}
				assertAuthClasses(t, icons[0], "eye")
				if slices.Contains(strings.Fields(authAttrs(icons[0])["class"]), "hidden") {
					t.Errorf("%s eye icon is initially hidden", id)
				}
				assertAuthClasses(t, icons[1], "eye-off", "hidden")
			}
		})
		t.Run("no retired classes", func(t *testing.T) {
			for _, tag := range authTags(shellElement(t, output, "body"), `[a-z][a-z0-9-]*`) {
				for _, class := range strings.Fields(authAttrs(tag)["class"]) {
					switch class {
					case "form-control", "label-text", "input-bordered":
						t.Errorf("retired daisyUI class %q in %s", class, tag)
					}
				}
			}
		})
		t.Run("sessions and account deletion", func(t *testing.T) {
			var loaders []string
			for _, tag := range authTags(main, "div") {
				if authAttrs(tag)["hx-get"] == "/auth/sessions" {
					loaders = append(loaders, tag)
				}
			}
			if len(loaders) != 1 {
				t.Fatalf("got %d sessions loaders, want 1", len(loaders))
			}
			assertBrowseAttrs(t, loaders[0], "div", map[string]string{
				"hx-get": "/auth/sessions", "hx-trigger": "load", "hx-target": "this", "hx-swap": "innerHTML",
			})
			forms := regexp.MustCompile(`(?s)<form\b[^>]*>.*?</form>`).FindAllString(main, -1)
			if len(forms) != 2 {
				t.Fatalf("got %d profile forms, want 2", len(forms))
			}
			assertBrowseAttrs(t, forms[1], "form", map[string]string{
				"hx-post": "/profile/delete", "hx-target": "#delete-result", "hx-swap": "innerHTML",
				"hx-confirm": "Are you sure you want to permanently delete your account? This cannot be undone.",
			})
			button := shellElement(t, forms[1], "button")
			assertBrowseAttrs(t, button, "button", map[string]string{"type": "submit"})
			assertContains(t, button, `>Delete Account</button>`)
			assertContains(t, main, `<div id="delete-result"`)
		})
	})
	t.Run("dashboard", func(t *testing.T) {
		output := renderPage(t, renderer, "dashboard.html", map[string]any{
			"User": user, "MaxMB": int64(17), "Photos": []app.Photo{},
			// Non-default values: a literal left in the template would fail below.
			"PhotoAccept": "image/x-one,image/x-two", "PhotoTypes": "One or Two",
		})
		main := shellElement(t, output, "main")
		assertContains(t, shellElement(t, main, "h1"), `>Welcome back</h1>`)
		assertContains(t, main, `>member@example.com</p>`)
		photos := shellElement(t, main, "section")
		assertContains(t, shellElement(t, photos, "h2"), `>Your house photos</h2>`)
		assertContains(t, photos, "One or Two up to 17 MB.", "No photos yet. Upload one to get started.")
		form := shellElement(t, photos, "form")
		assertBrowseAttrs(t, form, "form", map[string]string{
			"action": "/photos", "method": "post", "enctype": "multipart/form-data", "data-reset-on-success": "",
			"hx-post": "/photos", "hx-encoding": "multipart/form-data", "hx-target": "#photo-gallery", "hx-swap": "outerHTML",
		})
		assertBrowseAttrs(t, form, "input", map[string]string{
			"id": "house-photo", "name": "photo", "type": "file", "accept": "image/x-one,image/x-two", "required": "",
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
		for _, tc := range []struct {
			name, device, ipPrefix string
			sessions               []app.Session
		}{
			{
				name: "device and IP", device: deviceName, ipPrefix: ip.String() + " &bull; ",
				sessions: []app.Session{{ID: uuid.New(), DeviceName: &deviceName, IpAddress: &ip, LastUsedAt: created, CreatedAt: created}},
			},
			{
				name: "missing device and IP", device: "Unknown device",
				sessions: []app.Session{{ID: uuid.New(), LastUsedAt: created, CreatedAt: created}},
			},
			{name: "empty", sessions: []app.Session{}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				output := strings.TrimSpace(renderPartial(t, renderer, "partials/session-list.html", map[string]any{"Sessions": tc.sessions}))
				assertSwapRoot(t, output, "session-list")
				if len(tc.sessions) == 0 {
					assertContains(t, shellElement(t, output, "p"), `>No active sessions.</p>`)
					if len(authTags(output, "button")) != 0 || strings.Contains(output, "Revoke") || strings.Contains(output, "hx-delete") {
						t.Error("empty session list renders a revoke action")
					}
					return
				}
				row := shellElement(t, output, "li")
				assertContains(t, row, `>`+tc.device+`</p>`, `>`+tc.ipPrefix+`Last used Jan 2, 2024 15:04</p>`, `>Created Jan 2, 2024</p>`)
				button := shellElement(t, row, "button")
				assertContains(t, button, `>Revoke</button>`)
				assertBrowseAttrs(t, button, "button", map[string]string{
					"type": "button", "hx-confirm": "Revoke this session?", "hx-delete": "/auth/sessions/" + tc.sessions[0].ID.String(),
					"hx-target": "#session-list", "hx-swap": "outerHTML",
				})
			})
		}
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
				assertSwapRoot(t, output, "photo-gallery")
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
