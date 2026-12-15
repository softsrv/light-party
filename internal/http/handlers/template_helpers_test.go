package handlers_test

import (
	"bytes"
	"fmt"
	"html"
	"html/template"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/softsrv/light-party/internal/http/handlers"
	"github.com/softsrv/light-party/web"
)

// authMinLen is deliberately not the default (8), so a literal 8 left in a
// template fails the tests that render with it.
const authMinLen = 12

func productionRenderer(t *testing.T) *handlers.TemplateRenderer {
	t.Helper()
	base, err := template.ParseFS(web.FS, "templates/base.html", "templates/partials/*.html")
	if err != nil {
		t.Fatalf("parse production templates: %v", err)
	}
	return handlers.NewTemplateRenderer(base, web.FS, "templates")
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
