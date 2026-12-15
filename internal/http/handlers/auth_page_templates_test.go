package handlers_test

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const authResetToken = "fixture-reset-token"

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
