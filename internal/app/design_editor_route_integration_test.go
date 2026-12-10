//go:build integration

package app_test

import (
	"encoding/json"
	"html"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/catalog"
)

var (
	layoutAttr = regexp.MustCompile(`data-layout="([^"]*)"`)
	scriptTag  = regexp.MustCompile(`<script\b[^>]*>`)
)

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
		if got := strings.Count(body, "data-picker-item"); got != len(all) {
			t.Fatalf("picker items = %d, want %d catalog lights", got, len(all))
		}
		for _, l := range []catalog.Light{first, last} {
			if !strings.Contains(body, `data-picker-item data-light-id="`+l.ID+`"`) || !strings.Contains(body, `draggable="true"`) {
				t.Fatalf("picker is missing draggable light %s", l.ID)
			}
		}
		for _, hook := range []string{`data-save-url="` + path + `"`, "data-save>", `<script src="/static/js/design-editor.js" defer></script>`, "data-overlay"} {
			if !strings.Contains(body, hook) {
				t.Errorf("editor is missing %q", hook)
			}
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
		if got := strings.Count(body, "data-picker-item"); got != len(all) {
			t.Fatalf("saved marks changed the picker: %d items, want %d", got, len(all))
		}
	})
}
