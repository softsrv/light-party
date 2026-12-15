//go:build integration

package app_test

import (
	"encoding/json"
	"html"
	"net/http"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/catalog"
)

var (
	layoutAttr = regexp.MustCompile(`data-layout="([^"]*)"`)
	scriptTag  = regexp.MustCompile(`<script\b[^>]*>`)
	anyTag     = regexp.MustCompile(`<[a-zA-Z][^>]*>`)
)

// attrPattern matches one attribute by its whole name, in any position in a
// tag, so data-save never matches data-save-url or data-save-status.
func attrPattern(name string) *regexp.Regexp {
	return regexp.MustCompile(`\s` + regexp.QuoteMeta(name) + `(?:=("[^"]*"|\S+))?(?:[\s/>])`)
}

// tagsWithAttr returns every start tag in body carrying the named attribute.
func tagsWithAttr(body, name string) []string {
	re := attrPattern(name)
	var out []string
	for _, tag := range anyTag.FindAllString(body, -1) {
		if re.MatchString(tag) {
			out = append(out, tag)
		}
	}
	return out
}

// attrValue returns the unquoted value of the named attribute in tag.
func attrValue(tag, name string) (string, bool) {
	m := attrPattern(name).FindStringSubmatch(tag)
	if m == nil {
		return "", false
	}
	return strings.Trim(m[1], `"`), true
}

func TestAttrPatternMatchesWholeNameInAnyOrder(t *testing.T) {
	cases := []struct {
		tag  string
		want bool
	}{
		{`<button data-save>`, true},
		{`<button type="button" data-save class="btn">`, true},
		{`<button class="btn" data-save/>`, true},
		{`<button data-save="">`, true},
		{`<div data-save-url="/designs/x">`, false},
		{`<p data-save-status role="status">`, false},
		{`<button class="data-save">`, false},
	}
	for _, c := range cases {
		if got := attrPattern("data-save").MatchString(c.tag); got != c.want {
			t.Errorf("data-save in %q = %v, want %v", c.tag, got, c.want)
		}
	}
}

// Claims 1.7 and 1.8: the editor page carries the hooks design-editor.js
// needs, and a layout saved over PUT is drawn and handed to the script again
// when the editor is reopened. The browser half runs in no automated check.
func TestIntegration_DesignEditorPage(t *testing.T) {
	e := newDesignRouteEnv(t)
	router := e.router(t)
	owner, token := e.user(t, true)
	photo := e.photo(t, owner)
	design := createTestDesign(t, t.Context(), app.NewDesignService(e.queries), photo)
	path := "/designs/" + design.ID.String()
	all := catalog.All()
	first, last := all[0], all[len(all)-1]
	layout := []wirePlacement{
		{first.ID, 0.1, 0.2, 0.6, 0.2},
		{last.ID, 0.5, 0.5, 0.5, 0.5},
	}

	editor := func(t *testing.T) string {
		t.Helper()
		return requireDesignResponse(t, designRequest(router, http.MethodGet, path, token, ""), http.StatusOK)
	}
	savedLayout := func(t *testing.T, body string) []wirePlacement {
		t.Helper()
		m := layoutAttr.FindStringSubmatch(body)
		if m == nil {
			t.Fatal("editor is missing data-layout")
		}
		// html/template writes the JSON quotes as &#34;; the browser unescapes
		// the attribute itself, so only this test must.
		var got []wirePlacement
		if err := json.Unmarshal([]byte(html.UnescapeString(m[1])), &got); err != nil || got == nil {
			t.Fatalf("data-layout is not a JSON array: %q (%v)", m[1], err)
		}
		return got
	}

	t.Run("hooks", func(t *testing.T) {
		body := editor(t)
		items := tagsWithAttr(body, "data-picker-item")
		if len(items) != len(all) {
			t.Fatalf("picker items = %d, want %d catalog lights", len(items), len(all))
		}
		draggable := map[string]bool{}
		for _, tag := range items {
			id, _ := attrValue(tag, "data-light-id")
			d, _ := attrValue(tag, "draggable")
			draggable[id] = d == "true"
		}
		for _, l := range []catalog.Light{first, last} {
			if !draggable[l.ID] {
				t.Fatalf("picker is missing draggable light %s", l.ID)
			}
		}
		roots := tagsWithAttr(body, "data-save-url")
		if len(roots) != 1 {
			t.Fatalf("editor roots with data-save-url = %d, want 1", len(roots))
		}
		if got, _ := attrValue(roots[0], "data-save-url"); got != path {
			t.Errorf("data-save-url = %q, want %q", got, path)
		}
		if got, _ := attrValue(roots[0], "data-max-placements"); got != strconv.Itoa(app.MaxDesignPlacements) {
			t.Errorf("data-max-placements = %q, want %d", got, app.MaxDesignPlacements)
		}
		if _, ok := attrValue(roots[0], "data-layout"); !ok {
			t.Error("editor root is missing data-layout")
		}
		saves := tagsWithAttr(body, "data-save")
		if len(saves) != 1 || !strings.HasPrefix(saves[0], "<button") {
			t.Errorf("Save buttons with data-save = %q, want one button", saves)
		}
		for _, hook := range []string{"data-save-status", "data-overlay", "data-photo"} {
			if len(tagsWithAttr(body, hook)) != 1 {
				t.Errorf("editor has %d elements with %s, want 1", len(tagsWithAttr(body, hook)), hook)
			}
		}
		// Each script reads what the one before it published: marks, session,
		// sync, then the editor, all deferred.
		last := -1
		for _, name := range []string{"design-marks.js", "design-session.js", "design-sync.js", "design-editor.js"} {
			at := strings.Index(body, `<script src="/static/js/`+name+`" defer></script>`)
			if at < 0 {
				t.Errorf("editor is missing the %s script tag", name)
			} else if at < last {
				t.Errorf("%s is loaded before the script it depends on", name)
			}
			last = max(last, at)
		}
		for _, tag := range scriptTag.FindAllString(body, -1) {
			if !strings.Contains(tag, ` src="`) {
				t.Errorf("inline script tag %q breaks the CSP", tag)
			}
		}
		if got := savedLayout(t, body); !reflect.DeepEqual(got, []wirePlacement{}) {
			t.Fatalf("empty design layout = %+v, want []", got)
		}
		if strings.Contains(body, "data-placement") {
			t.Fatal("empty design rendered a mark")
		}
	})

	t.Run("reopen", func(t *testing.T) {
		requireDesignResponse(t, putLayout(router, path, token, "application/json", placementBody(t, layout)), http.StatusNoContent)
		body := editor(t)
		if got := savedLayout(t, body); !reflect.DeepEqual(got, layout) {
			t.Fatalf("data-layout = %+v, want %+v", got, layout)
		}
		if lines, dots := strings.Count(body, "<line data-placement"), strings.Count(body, "<circle data-placement"); lines != 1 || dots != 1 {
			t.Fatalf("marks = %d lines, %d dots; want one of each", lines, dots)
		}
		for _, want := range []string{
			`x1="10%" y1="20%" x2="60%" y2="20%"`, `data-light="` + first.ID + `"`,
			`cx="50%" cy="50%"`, `data-light="` + last.ID + `"`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("reopened editor is missing %q", want)
			}
		}
		if got := len(tagsWithAttr(body, "data-picker-item")); got != len(all) {
			t.Fatalf("saved marks changed the picker: %d items, want %d", got, len(all))
		}
	})
}
