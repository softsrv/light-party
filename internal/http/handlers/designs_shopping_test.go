package handlers_test

import (
	"context"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/catalog"
	"github.com/softsrv/light-party/internal/http/handlers"
)

// shoppingFixture is a calibrated design with two lights, one of them in two runs.
func shoppingFixture() app.ShoppingSummary {
	c9, _ := catalog.Get("c9-warm-white-c9-25ft")
	mini, _ := catalog.Get("mini-red-m5-50ft")
	return app.ShoppingSummary{Placed: true, Calibrated: true, Lines: []app.ShoppingLine{
		{Light: c9, Strands: 4, Length: 60, Unit: "ft"},
		{Light: mini, Strands: 1, Length: 12.5, Unit: "ft"},
	}}
}

type shoppingStub struct {
	unusedDesignMethods
	summary app.ShoppingSummary
	err     error
	got     *app.DesignDraft
}

func (s *shoppingStub) SavePlacements(context.Context, uuid.UUID, uuid.UUID, app.DesignDraft) error {
	return nil
}

func (s *shoppingStub) PreviewShopping(_ context.Context, _, _ uuid.UUID, draft app.DesignDraft) (app.ShoppingSummary, error) {
	if s.got != nil {
		*s.got = draft
	}
	return s.summary, s.err
}

const (
	placeMsg    = "Place lights to see products."
	setRefMsg   = "Set one reference measurement to see strand counts and products."
	captionText = "Shows the layout and reference on screen, including changes not yet saved."
)

func shoppingSection(t *testing.T, body string) string {
	t.Helper()
	start := strings.Index(body, "<section data-shopping-list")
	end := strings.Index(body[start+1:], "</section>")
	if start < 0 || end < 0 {
		t.Fatalf("no shopping-list section in %q", body)
	}
	return body[start : start+1+end+len("</section>")]
}

// Claims 1.3 and 1.4: the page state is the service's, and a state without
// products shows no row and no link.
func TestDesignEditorShoppingStates(t *testing.T) {
	layout := []app.Placement{{LightID: "c9-warm-white-c9-25ft", X1: 0.1, Y1: 0.1, X2: 0.5, Y2: 0.1}}
	for _, tc := range []struct {
		name    string
		summary app.ShoppingSummary
		want    string
		other   string
	}{
		{"nothing placed, no scale", app.ShoppingSummary{}, placeMsg, setRefMsg},
		{"nothing placed, scale set", app.ShoppingSummary{Calibrated: true}, placeMsg, setRefMsg},
		{"only single points, scale set", app.ShoppingSummary{Calibrated: true, Lines: []app.ShoppingLine{}}, placeMsg, setRefMsg},
		{"placed, no scale", app.ShoppingSummary{Placed: true}, setRefMsg, placeMsg},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := renderEditorWith(t, app.EditorDesign{Layout: layout, Shopping: tc.summary}, "mytag-20")
			section := shoppingSection(t, body)
			if !strings.Contains(section, tc.want) || strings.Contains(section, tc.other) {
				t.Errorf("want only %q in %s", tc.want, section)
			}
			if !strings.Contains(section, captionText) || strings.Contains(strings.ToLower(body), "last saved") {
				t.Errorf("caption must read %q and never say last saved: %s", captionText, section)
			}
			if regexp.MustCompile(`\d+ strands?`).MatchString(section) {
				t.Errorf("section must show no strand count: %s", section)
			}
			for _, bad := range []string{"amazon.com", "<li", "<a ", "mytag-20"} {
				if strings.Contains(section, bad) {
					t.Errorf("section must hold no %q: %s", bad, section)
				}
			}
		})
	}
}

var anchorRe = regexp.MustCompile(`<a href="([^"]*)"([^>]*)>`)

// Claim 1.6: each row links to its own Amazon search with the configured tag as
// exactly one tag parameter, opening safely in a new tab.
func TestDesignEditorShoppingLinksCarryTag(t *testing.T) {
	summary := shoppingFixture()
	for _, tc := range []struct {
		name, tag, wantTag string
	}{
		{"tag", "mytag-20", "mytag-20"},
		{"reserved characters", "a&b=c d", "a&b=c d"},
		{"blank", "  ", ""},
		{"none", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := renderEditorWith(t, app.EditorDesign{Layout: []app.Placement{{LightID: "c9-warm-white-c9-25ft"}}, Shopping: summary}, tc.tag)
			section := shoppingSection(t, body)
			anchors := anchorRe.FindAllStringSubmatch(section, -1)
			if len(anchors) != len(summary.Lines) || strings.Count(section, "<li") != len(summary.Lines) {
				t.Fatalf("got %d links for %d lines: %s", len(anchors), len(summary.Lines), section)
			}
			for i, a := range anchors {
				raw := html.UnescapeString(a[1])
				u, err := url.Parse(raw)
				if err != nil {
					t.Fatalf("parse %q: %v", raw, err)
				}
				q := u.Query()
				if u.Host != "www.amazon.com" || u.Path != "/s" {
					t.Errorf("link %d = %q, want an amazon.com search", i, raw)
				}
				if raw != catalog.SearchURL(summary.Lines[i].Light, tc.tag) {
					t.Errorf("link %d = %q, want catalog.SearchURL's", i, raw)
				}
				if got := q["tag"]; tc.wantTag == "" && len(got) != 0 || tc.wantTag != "" && (len(got) != 1 || got[0] != tc.wantTag) {
					t.Errorf("link %d tag values = %q, want exactly %q", i, got, tc.wantTag)
				}
				if !strings.Contains(a[2], `target="_blank"`) || !strings.Contains(a[2], `rel="noopener noreferrer sponsored"`) {
					t.Errorf("link %d attributes = %q", i, a[2])
				}
			}
			if !strings.Contains(section, "4 strands") || !strings.Contains(section, "1 strand ") {
				t.Errorf("rows must show strand counts: %s", section)
			}
		})
	}
}

func postShoppingList(t *testing.T, svc *shoppingStub, tag, body string) *httptest.ResponseRecorder {
	t.Helper()
	userID, designID := uuid.New(), uuid.New()
	h := handlers.NewDesignHandler(svc, productionRenderer(t)).WithAmazonTag(tag)
	protected, req := authedRequest(t, h.ShoppingList, userID, http.MethodPost, "/designs/"+designID.String()+"/shopping-list")
	req.SetPathValue("id", designID.String())
	req.Header.Set("Content-Type", "application/json")
	req.Body = io.NopCloser(strings.NewReader(body))
	w := httptest.NewRecorder()
	protected.ServeHTTP(w, req)
	return w
}

// Claim 1.9: the route returns the editor's own section for the draft.
func TestShoppingListRoute(t *testing.T) {
	const draft = `{"placements":[{"light_id":"c9-warm-white-c9-25ft","x1":0.1,"y1":0.1,"x2":0.5,"y2":0.1}]}`
	t.Run("rows are the editor's markup", func(t *testing.T) {
		var got app.DesignDraft
		w := postShoppingList(t, &shoppingStub{summary: shoppingFixture(), got: &got}, "mytag-20", draft)
		if w.Code != http.StatusOK || len(got.Layout) != 1 || got.Layout[0].LightID != "c9-warm-white-c9-25ft" {
			t.Fatalf("got %d, draft %+v", w.Code, got)
		}
		editor := renderEditorWith(t, app.EditorDesign{Layout: got.Layout, Shopping: shoppingFixture()}, "mytag-20")
		frag := strings.TrimSpace(w.Body.String())
		if frag != shoppingSection(t, editor) || !strings.Contains(frag, "tag=mytag-20") || strings.Count(frag, "Find on Amazon") != 2 {
			t.Errorf("fragment %q must appear verbatim in the editor page with its links", frag)
		}
		page := editorMarkup(t, frag)
		section := page.require(t, "section", "data-shopping-list", "")
		if len(page.children) != 1 || section.parent != page || section.find("", "data-shopping-status", "") != nil {
			t.Error("calibrated response must consist of the shopping section with rows instead of a status")
		}
		if heading := section.require(t, "h2", "id", "shopping-heading"); strings.TrimSpace(heading.text) != "Shopping list" || !strings.Contains(frag, captionText) {
			t.Error("calibrated response must keep the heading and caption")
		}
		rows := section.require(t, "ul", "data-shopping-rows", "")
		for _, row := range []struct{ id, text string }{
			{"c9-warm-white-c9-25ft", "4 strands · 60 ft"},
			{"mini-red-m5-50ft", "1 strand · 12.5 ft"},
		} {
			item := rows.require(t, "li", "data-light", row.id)
			if _, ok := item.attrs["data-shopping-row"]; !ok || !strings.Contains(frag, `<li data-shopping-row data-light="`+row.id+`"`) {
				t.Errorf("%s lost its shopping-row hook", row.id)
			}
			if !slices.ContainsFunc(item.children, func(e *editorElement) bool { return strings.TrimSpace(e.text) == row.text }) {
				t.Errorf("%s must show %q", row.id, row.text)
			}
		}
	})
	for _, tc := range []struct {
		name, draft, message string
		summary              app.ShoppingSummary
	}{
		{"empty draft", `{"placements":[]}`, placeMsg, app.ShoppingSummary{Calibrated: true}},
		{"no scale", draft, setRefMsg, app.ShoppingSummary{Placed: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := postShoppingList(t, &shoppingStub{summary: tc.summary}, "", tc.draft)
			frag := strings.TrimSpace(w.Body.String())
			editor := renderEditorWith(t, app.EditorDesign{Shopping: tc.summary}, "")
			if w.Code != http.StatusOK || frag != shoppingSection(t, editor) {
				t.Fatalf("got %d %q; want the editor's shopping section", w.Code, frag)
			}
			page := editorMarkup(t, frag)
			section := page.require(t, "section", "data-shopping-list", "")
			status := section.require(t, "p", "data-shopping-status", "")
			if len(page.children) != 1 || section.parent != page || strings.TrimSpace(status.text) != tc.message || status.attrs["role"] != "status" ||
				!strings.Contains(frag, captionText) || section.find("a", "", "") != nil || section.find("li", "", "") != nil ||
				section.find("", "data-shopping-rows", "") != nil {
				t.Errorf("expected caption and status %q without products: %s", tc.message, frag)
			}
		})
	}
	t.Run("not found renders nothing", func(t *testing.T) {
		w := postShoppingList(t, &shoppingStub{err: app.ErrDesignNotFound}, "mytag-20", draft)
		if w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "shopping") || strings.Contains(w.Body.String(), "amazon") {
			t.Errorf("got %d %q", w.Code, w.Body)
		}
	})
	t.Run("bad draft never reaches the service", func(t *testing.T) {
		w := postShoppingList(t, &shoppingStub{summary: shoppingFixture()}, "", `{}`)
		if w.Code != http.StatusBadRequest {
			t.Errorf("got %d", w.Code)
		}
	})
}
