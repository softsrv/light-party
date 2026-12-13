package handlers_test

import (
	"bytes"
	"fmt"
	"html"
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

const authResetToken = "fixture-reset-token"

// authMinLen is deliberately not the default (8), so a literal 8 left in a
// template fails the tests that render with it.
const authMinLen = 12

func TestAuthPageTemplates(t *testing.T) {
	renderer := productionRenderer(t)
	for _, tc := range []struct {
		page, title, heading string
		data                 any
		fields               []string
	}{
		{"login", "Sign In", "Sign In", nil, []string{"Email", "Password"}},
		{"register", "Create Account", "Create Account", map[string]any{"PasswordMinLen": authMinLen}, []string{"Email", "Password"}},
		{"forgot-password", "Reset Password", "Reset Password", nil, []string{"Email"}},
		{"reset-password", "Set New Password", "Set New Password", map[string]any{"Token": authResetToken, "PasswordMinLen": authMinLen}, []string{"New Password"}},
		{"verify-email", "Verify Email", "Check your inbox", map[string]any{"Resent": false}, nil},
	} {
		t.Run(tc.page, func(t *testing.T) {
			output := renderPage(t, renderer, "auth/"+tc.page+".html", tc.data)
			assertSharedShell(t, output, tc.title, "max-w-md", tc.heading)
			main := shellElement(t, output, "main")
			divs := authTags(main, "div")
			if len(divs) < 2 {
				t.Fatalf("expected a card and card body in main: %s", main)
			}
			assertAuthClasses(t, divs[0], "card", "mx-auto", "w-full", "max-w-sm")
			assertAuthClasses(t, divs[1], "card-body")
			wrapped := regexp.MustCompile(`(?s)^<main[^>]*>\s*` + regexp.QuoteMeta(divs[0]) + `\s*` + regexp.QuoteMeta(divs[1]) + `.*</div>\s*</div>\s*</main>$`)
			if !wrapped.MatchString(main) {
				t.Fatal("expected the auth card and card body to wrap the main content")
			}
			assertAuthHeading(t, output, main, tc.heading)

			if len(tc.fields) == 0 {
				return
			}
			form := shellElement(t, main, "form")
			groups := regexp.MustCompile(`(?s)<fieldset\b[^>]*>.*?</fieldset>`).FindAllString(form, -1)
			if len(groups) != len(tc.fields) {
				t.Fatalf("expected %d fieldsets, got %d", len(tc.fields), len(groups))
			}
			for i, group := range groups {
				assertAuthClasses(t, authTag(t, group, "fieldset"), "fieldset")
				label := shellElement(t, group, "label")
				labelTag := authTag(t, label, "label")
				assertAuthClasses(t, labelTag, "label")
				assertAuthNotHidden(t, labelTag)
				assertContains(t, label, ">"+tc.fields[i]+"</label>")
				input := authTag(t, group, "input")
				assertAuthClasses(t, input, "input")
				id := authAttrs(input)["id"]
				if id == "" || authAttrs(labelTag)["for"] != id {
					t.Errorf("label %q does not identify input %s", label, input)
				}
				if tc.page == "register" && tc.fields[i] == "Password" {
					hint := shellElement(t, group, "p")
					assertContains(t, hint, fmt.Sprintf(">Minimum %d characters</p>", authMinLen))
					hintID := authAttrs(authTag(t, hint, "p"))["id"]
					if hintID == "" || !slices.Contains(strings.Fields(authAttrs(input)["aria-describedby"]), hintID) {
						t.Errorf("password input %s does not reference its hint %s", input, hint)
					}
				}
			}
		})
	}
}

func TestAuthPageTemplatesFormContract(t *testing.T) {
	type field struct{ name, kind, autocomplete, min, value string }
	type link struct{ path, text string }
	email := field{name: "email", kind: "email", autocomplete: "email"}
	newPassword := field{name: "password", kind: "password", autocomplete: "new-password", min: fmt.Sprint(authMinLen)}
	renderer := productionRenderer(t)
	for _, tc := range []struct {
		page, target, submit, copy string
		data                       any
		fields                     []field
		links                      []link
	}{
		{"login", "form-error", "Sign In", "Don't have an account?", nil,
			[]field{email, {name: "password", kind: "password", autocomplete: "current-password"}},
			[]link{{"/forgot-password", "Forgot password?"}, {"/register", "Sign up"}}},
		{"register", "form-error", "Create Account", "Already have an account?", map[string]any{"PasswordMinLen": authMinLen},
			[]field{email, newPassword}, []link{{"/login", "Sign in"}}},
		{"forgot-password", "form-result", "Send Reset Link", "Enter your email address and we'll send you a reset link if an account exists.", nil,
			[]field{email}, []link{{"/login", "Back to sign in"}}},
		{"reset-password", "form-error", "Set Password", "", map[string]any{"Token": authResetToken, "PasswordMinLen": authMinLen},
			[]field{{name: "token", kind: "hidden", value: authResetToken}, newPassword}, nil},
	} {
		t.Run(tc.page, func(t *testing.T) {
			output := renderPage(t, renderer, "auth/"+tc.page+".html", tc.data)
			main := shellElement(t, output, "main")
			form := shellElement(t, main, "form")
			assertAuthAttrs(t, authTag(t, main, "form"), map[string]string{
				"hx-post": "/auth/" + tc.page, "hx-target": "#" + tc.target, "hx-swap": "innerHTML",
			}, "action", "method", "novalidate", "hx-get")
			assertContains(t, main, `<div id="`+tc.target+`"></div>`)
			assertAuthAttrs(t, authTag(t, form, "button"), map[string]string{"type": "submit"}, "formaction", "formmethod", "formnovalidate", "disabled")
			assertContains(t, shellElement(t, form, "button"), ">"+tc.submit+"</button>")
			inputs := authTags(form, "input")
			if len(inputs) != len(tc.fields) {
				t.Fatalf("inputs = %v, want %d", inputs, len(tc.fields))
			}
			for i, field := range tc.fields {
				want := map[string]string{"type": field.kind, "name": field.name}
				absent := []string{"disabled", "readonly", "form"}
				if field.kind == "hidden" {
					want["value"] = field.value
				} else {
					want["required"] = ""
					want["autocomplete"] = field.autocomplete
				}
				if field.min != "" {
					want["minlength"] = field.min
				} else {
					absent = append(absent, "minlength")
				}
				assertAuthAttrs(t, inputs[i], want, absent...)
			}
			if tc.copy != "" {
				assertContains(t, main, tc.copy)
			}
			links := regexp.MustCompile(`<a\s[^>]*>[^<]*</a>`).FindAllString(main, -1)
			if len(links) != len(tc.links) {
				t.Fatalf("links = %v, want %v", links, tc.links)
			}
			for i, link := range tc.links {
				assertAuthAttrs(t, authTag(t, links[i], "a"), map[string]string{"href": link.path})
				assertContains(t, links[i], ">"+link.text+"</a>")
			}
		})
	}
}

var verificationStates = []struct {
	name, heading, message, action string
	data                           map[string]any
}{
	{"default", "Check your inbox", "We sent a verification link to your email address. Click the link to activate your account. It expires in 24 hours.", "resend", map[string]any{"Resent": false}},
	{"resent", "Check your inbox", "A new verification link has been sent to your email address.", "", map[string]any{"Resent": true}},
	{"invalid", "Link invalid or already used", "This verification link is not valid. Log in to request a new one.", "login", map[string]any{"Error": true}},
	{"expired", "Link expired", "Your verification link has expired. Log in to request a new one.", "login", map[string]any{"Expired": true}},
	{"retry singular", "Too many requests", "You can request a new link in 1 minute.", "", map[string]any{"RetryAfter": 1, "Resent": false}},
	{"retry before resent", "Too many requests", "You can request a new link in 2 minutes.", "", map[string]any{"RetryAfter": 2, "Resent": true}},
}

func TestAuthPageTemplatesVerification(t *testing.T) {
	renderer := productionRenderer(t)
	for _, tc := range verificationStates {
		t.Run(tc.name, func(t *testing.T) {
			output := renderPage(t, renderer, "auth/verify-email.html", tc.data)
			main := shellElement(t, output, "main")
			assertAuthHeading(t, output, main, tc.heading)
			paragraph := shellElement(t, main, "p")
			text := regexp.MustCompile(`<[^>]+>`).ReplaceAllString(paragraph, "")
			if got := strings.Join(strings.Fields(text), " "); got != tc.message {
				t.Errorf("verification message = %q, want %q", got, tc.message)
			}
			assertAuthAttrs(t, authTag(t, main, "svg"), map[string]string{"aria-hidden": "true", "focusable": "false"}, "tabindex")
			if strings.ContainsAny(main, "⏳⏰⚠✉") {
				t.Error("verification state still displays an emoji")
			}

			switch tc.action {
			case "login":
				assertAuthAttrs(t, authTag(t, main, "a"), map[string]string{"href": "/login"})
				assertContains(t, shellElement(t, main, "a"), ">Log in</a>")
				assertNoVerificationControls(t, main, "form|button|input")
			case "resend":
				form := shellElement(t, main, "form")
				assertAuthAttrs(t, authTag(t, main, "form"), map[string]string{"method": "post", "action": "/auth/resend-verification"})
				assertAuthAttrs(t, authTag(t, main, "button"), map[string]string{"type": "submit"}, "formaction", "formmethod", "disabled")
				assertContains(t, form, ">Resend link</button>")
				assertNoVerificationControls(t, main, "a|input")
				for _, tag := range authTags(main, `[a-z][a-z0-9-]*`) {
					for name := range authAttrs(tag) {
						if strings.HasPrefix(name, "hx-") || strings.HasPrefix(name, "data-hx-") {
							t.Errorf("the plain resend action must not have an HTMX attribute: %s", tag)
						}
					}
				}
			default:
				assertNoVerificationControls(t, main, "a|form|button|input")
			}
		})
	}
}

func TestAuthPageTemplatesNoRetiredMarkup(t *testing.T) {
	renderer := productionRenderer(t)
	check := func(name, page string, data any) {
		t.Run(name, func(t *testing.T) {
			output := renderPage(t, renderer, "auth/"+page+".html", data)
			for _, tag := range authTags(output, `[a-z][a-z0-9-]*`) {
				attrs := authAttrs(tag)
				for _, class := range strings.Fields(attrs["class"]) {
					switch class {
					case "form-control", "label-text", "label-text-alt", "input-bordered":
						t.Errorf("retired daisyUI class %q in %s", class, tag)
					}
				}
				assertAuthAttrs(t, tag, nil, "hx-trigger", "data-hx-trigger")
			}
		})
	}
	for _, page := range []string{"login", "forgot-password"} {
		check(page, page, nil)
	}
	check("register", "register", map[string]any{"PasswordMinLen": authMinLen})
	check("reset-password", "reset-password", map[string]any{"Token": authResetToken, "PasswordMinLen": authMinLen})
	for _, tc := range verificationStates {
		check("verify-email/"+tc.name, "verify-email", tc.data)
	}
}

func assertNoVerificationControls(t *testing.T, main, names string) {
	t.Helper()
	if tags := authTags(main, names); len(tags) > 0 {
		t.Errorf("unexpected verification controls: %v", tags)
	}
}

func assertAuthAttrs(t *testing.T, tag string, want map[string]string, absent ...string) {
	t.Helper()
	attrs := authAttrs(tag)
	for name, value := range want {
		if got, ok := attrs[name]; !ok || got != value {
			t.Errorf("%s must have %s=%q", tag, name, value)
		}
	}
	for _, name := range absent {
		if _, ok := attrs[name]; ok {
			t.Errorf("%s must not have attribute %q", tag, name)
		}
	}
}

func assertAuthHeading(t *testing.T, output, main, heading string) {
	t.Helper()
	headings := authTags(output, `h[1-6]`)
	if len(headings) != 1 || !strings.HasPrefix(headings[0], "<h1 ") {
		t.Fatalf("expected one h1 in the auth page, got %v", headings)
	}
	assertAuthClasses(t, headings[0], "card-title")
	assertAuthNotHidden(t, headings[0])
	assertContains(t, shellElement(t, main, "h1"), ">"+heading+"</h1>")
}

func assertAuthNotHidden(t *testing.T, tag string) {
	t.Helper()
	attrs := authAttrs(tag)
	assertAuthAttrs(t, tag, nil, "hidden")
	classes := strings.Fields(attrs["class"])
	if attrs["aria-hidden"] == "true" || slices.Contains(classes, "hidden") || slices.Contains(classes, "sr-only") {
		t.Errorf("expected visible auth text, got %s", tag)
	}
}

func authTag(t *testing.T, output, name string) string {
	t.Helper()
	tags := authTags(output, name)
	if len(tags) != 1 {
		t.Fatalf("expected one <%s> tag, got %v", name, tags)
	}
	return tags[0]
}

// Scan the simple opening tags used by the auth templates without adding a dependency.
func authTags(output, name string) []string {
	return regexp.MustCompile(`(?i)<(?:`+name+`)(?:\s(?:[^'">]|"[^"]*"|'[^']*')*|/?)>`).FindAllString(output, -1)
}

var authAttrPattern = regexp.MustCompile("([^\\s=<>/'\"`]+)(?:\\s*=\\s*(?:\"([^\"]*)\"|'([^']*)'|([^\\s>]+)))?")

func authAttrs(tag string) map[string]string {
	attrs := make(map[string]string)
	for _, match := range authAttrPattern.FindAllStringSubmatch(strings.TrimPrefix(tag, "<"), -1)[1:] {
		attrs[strings.ToLower(match[1])] = html.UnescapeString(match[2] + match[3] + match[4])
	}
	return attrs
}

func assertAuthClasses(t *testing.T, tag string, classes ...string) {
	t.Helper()
	for _, class := range classes {
		if !slices.Contains(strings.Fields(authAttrs(tag)["class"]), class) {
			t.Errorf("%s is missing class %q", tag, class)
		}
	}
}

func TestSharedShell(t *testing.T) {
	renderer := productionRenderer(t)
	t.Run("signed in", func(t *testing.T) {
		output := renderPage(t, renderer, "dashboard.html", map[string]any{
			"User": app.User{Email: "member@example.com"}, "MaxMB": int64(10),
			"PhotoAccept": app.PhotoAccept(), "PhotoTypes": app.PhotoTypesLabel(),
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
		{"signed in", "dashboard.html", map[string]any{"User": app.User{Email: "member@example.com"}, "MaxMB": int64(10), "PhotoAccept": app.PhotoAccept(), "PhotoTypes": app.PhotoTypesLabel()}},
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

// assertSwapRoot checks that an outerHTML response has one replaceable div,
// accounting for nested divs in the fragment.
func assertSwapRoot(t *testing.T, output, id string) {
	t.Helper()
	divs := regexp.MustCompile(`</?div(?:\s[^>]*|)>`).FindAllStringIndex(output, -1)
	if len(divs) == 0 || divs[0][0] != 0 {
		t.Fatalf("fragment does not start with #%s root div: %s", id, output)
	}
	assertBrowseAttrs(t, output, "div", map[string]string{"id": id})
	depth, ids := 0, 0
	for _, loc := range divs {
		tag := output[loc[0]:loc[1]]
		if tag == "</div>" {
			depth--
		} else {
			depth++
			if browseAttrs(t, tag, "div")["id"] == id {
				ids++
			}
		}
		if depth == 0 {
			if loc[1] != len(output) || ids != 1 {
				t.Fatalf("expected one complete #%s root: %s", id, output)
			}
			return
		}
	}
	t.Fatalf("#%s root is not closed: %s", id, output)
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
