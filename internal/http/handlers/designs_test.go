package handlers_test

import (
	"context"
	"errors"
	"html"
	"html/template"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/catalog"
	"github.com/softsrv/light-party/internal/http/handlers"
	"github.com/softsrv/light-party/internal/http/middleware"
	"github.com/softsrv/light-party/web"
)

type placementSaveStub struct {
	// Only SavePlacements should be used by the save handler.
	unusedDesignMethods
	save func(context.Context, uuid.UUID, uuid.UUID, []app.Placement) error
}

type unusedDesignMethods interface {
	List(context.Context, uuid.UUID, uuid.UUID) ([]app.Design, error)
	Create(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, string) (app.Design, error)
	Get(context.Context, uuid.UUID, uuid.UUID) (app.EditorDesign, error)
}

func (s placementSaveStub) SavePlacements(ctx context.Context, userID, designID uuid.UUID, layout []app.Placement) error {
	return s.save(ctx, userID, designID, layout)
}

type createListStub struct {
	unusedDesignMethods
	createErr error
}

func (s createListStub) List(context.Context, uuid.UUID, uuid.UUID) ([]app.Design, error) {
	return []app.Design{{ID: uuid.New(), Name: "Roof line"}}, nil
}

func (s createListStub) Create(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, string) (app.Design, error) {
	return app.Design{}, s.createErr
}

func (s createListStub) SavePlacements(context.Context, uuid.UUID, uuid.UUID, []app.Placement) error {
	return nil
}

func TestDesignListNoStore(t *testing.T) {
	userID, photoID := uuid.New(), uuid.New()
	h := handlers.NewDesignHandler(createListStub{}, newTestRenderer(t))
	protected, req := authedRequest(t, h.List, userID, http.MethodGet, "/photos/"+photoID.String()+"/designs")
	req.SetPathValue("id", photoID.String())
	w := httptest.NewRecorder()
	protected.ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), "designs:1") {
		t.Fatalf("got %d Cache-Control=%q body %q", w.Code, w.Header().Get("Cache-Control"), w.Body)
	}
}

func TestDesignCreateReusedSubmission(t *testing.T) {
	userID, photoID := uuid.New(), uuid.New()
	spent := uuid.New()
	h := handlers.NewDesignHandler(createListStub{createErr: app.ErrDesignSubmissionReused}, newTestRenderer(t))
	protected, req := authedRequest(t, h.Create, userID, http.MethodPost, "/photos/"+photoID.String()+"/designs")
	req.SetPathValue("id", photoID.String())
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Body = io.NopCloser(strings.NewReader("name=Porch&submission_key=" + spent.String()))
	w := httptest.NewRecorder()
	protected.ServeHTTP(w, req)
	body := w.Body.String()
	if w.Code != http.StatusConflict || w.Header().Get("Location") != "" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("got %d Location=%q Cache-Control=%q", w.Code, w.Header().Get("Location"), w.Header().Get("Cache-Control"))
	}
	if !strings.Contains(body, "already used") || !strings.Contains(body, "designs:1") || strings.Contains(body, "key:"+spent.String()) {
		t.Fatalf("conflict page must re-render the list with a fresh key and a visible message; body %q", body)
	}
}

func TestSavePlacementsRequest(t *testing.T) {
	const valid = `{"placements":[{"light_id":"test","x1":0,"y1":0,"x2":1,"y2":1}]}`
	for _, tc := range []struct {
		name, media, body, reason string
		status                    int
		saveErr                   error
	}{
		{"success", "application/json; charset=utf-8", valid, "", 204, nil},
		{"unexpected error", "application/json", valid, "Internal Server Error\n", 500, errors.New("private database detail")},
		{"unsupported media", "text/plain", valid, "Content-Type application/json", 415, nil},
		{"missing media", "", valid, "Content-Type application/json", 415, nil},
		{"missing array", "application/json", `{}`, "must be an array", 400, nil},
		{"null document", "application/json", `null`, "must be an array", 400, nil},
		{"wrong array type", "application/json", `{"placements":{}}`, "invalid JSON layout", 400, nil},
		{"null placement", "application/json", `{"placements":[null]}`, "requires light_id", 400, nil},
		{"unknown member", "application/json", `{"placements":[{"z":0}]}`, "invalid JSON layout", 400, nil},
		{"duplicate member", "application/json", `{"placements":[],"placements":[]}`, "invalid JSON layout", 400, nil},
		{"invalid Unicode", "application/json", strings.Replace(valid, "test", `\ud800`, 1), "invalid JSON layout", 400, nil},
		{"oversize", "application/json", valid + strings.Repeat(" ", 128), "too large", 413, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			userID, designID := uuid.New(), uuid.New()
			calls := 0
			svc := placementSaveStub{save: func(_ context.Context, user, design uuid.UUID, layout []app.Placement) error {
				calls++
				if user != userID || design != designID || len(layout) != 1 || layout[0] != (app.Placement{LightID: "test", X2: 1, Y2: 1}) {
					t.Fatalf("unexpected decoded save: %s %s %+v", user, design, layout)
				}
				return tc.saveErr
			}}
			h := handlers.NewDesignHandler(svc, nil)
			protected, req := authedRequest(t, h.SavePlacements, userID, http.MethodPut, "/designs/"+designID.String())
			req.SetPathValue("id", designID.String())
			req.Header.Set("Content-Type", tc.media)
			req.Body = io.NopCloser(strings.NewReader(tc.body))
			w := httptest.NewRecorder()
			middleware.BodyLimit(128)(protected).ServeHTTP(w, req)
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.reason) || strings.Contains(w.Body.String(), "private database detail") {
				t.Fatalf("got %d %q, want %d with %q", w.Code, w.Body, tc.status, tc.reason)
			}
			if tc.status == http.StatusNoContent && w.Body.Len() != 0 {
				t.Errorf("204 body = %q, want empty", w.Body)
			}
			wantCalls := 0
			if tc.status == http.StatusNoContent || tc.status == http.StatusInternalServerError {
				wantCalls = 1
			}
			if calls != wantCalls {
				t.Errorf("save calls = %d, want %d", calls, wantCalls)
			}
		})
	}
}

// A user who deleted the last light sends an empty array; it must reach the
// service as a non-nil empty layout, or the service refuses it as invalid.
func TestSavePlacementsEmptyLayout(t *testing.T) {
	userID, designID := uuid.New(), uuid.New()
	calls := 0
	svc := placementSaveStub{save: func(_ context.Context, user, design uuid.UUID, layout []app.Placement) error {
		calls++
		if user != userID || design != designID || layout == nil || len(layout) != 0 {
			t.Fatalf("empty save reached service as %#v, want non-nil empty layout", layout)
		}
		return nil
	}}
	h := handlers.NewDesignHandler(svc, nil)
	protected, req := authedRequest(t, h.SavePlacements, userID, http.MethodPut, "/designs/"+designID.String())
	req.SetPathValue("id", designID.String())
	req.Header.Set("Content-Type", "application/json")
	req.Body = io.NopCloser(strings.NewReader(`{"placements":[]}`))
	w := httptest.NewRecorder()
	protected.ServeHTTP(w, req)
	if w.Code != http.StatusNoContent || w.Body.Len() != 0 || calls != 1 {
		t.Fatalf("got %d %q with %d service calls, want 204 empty body and 1 call", w.Code, w.Body, calls)
	}
}

type editorStub struct {
	unusedDesignMethods
	design app.EditorDesign
}

func (s editorStub) Get(context.Context, uuid.UUID, uuid.UUID) (app.EditorDesign, error) {
	return s.design, nil
}

func (s editorStub) SavePlacements(context.Context, uuid.UUID, uuid.UUID, []app.Placement) error {
	return nil
}

// The editor hands the script every catalog light and the saved layout in the
// shape the save route accepts; a design stored with no layout reads as [].
func TestDesignEditorPageData(t *testing.T) {
	for _, tc := range []struct {
		name   string
		layout []app.Placement
		want   string
	}{
		{"nil layout", nil, "layout:[] marks:0"},
		{"one light", []app.Placement{{LightID: "x", X1: 0.1, Y1: 0.2, X2: 0.3, Y2: 0.4}}, `layout:[{"light_id":"x","x1":0.1,"y1":0.2,"x2":0.3,"y2":0.4}] marks:1`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			userID, designID := uuid.New(), uuid.New()
			stub := editorStub{design: app.EditorDesign{Design: app.Design{ID: designID, Name: "Roof"}, Layout: tc.layout}}
			h := handlers.NewDesignHandler(stub, newTestRenderer(t))
			protected, req := authedRequest(t, h.Editor, userID, http.MethodGet, "/designs/"+designID.String())
			req.SetPathValue("id", designID.String())
			w := httptest.NewRecorder()
			protected.ServeHTTP(w, req)
			body := html.UnescapeString(w.Body.String())
			if w.Code != http.StatusOK || !strings.Contains(body, tc.want) || !strings.Contains(body, "lights:"+strconv.Itoa(len(catalog.All()))) {
				t.Fatalf("got %d %q, want %q and every catalog light", w.Code, body, tc.want)
			}
		})
	}
}

// renderProductionEditor serves GET /designs/{id} through the real handler and
// the production templates, so the markup the script hooks into is the markup
// users get.
func renderProductionEditor(t *testing.T, layout []app.Placement) string {
	t.Helper()
	base, err := template.ParseFS(web.FS, "templates/base.html", "templates/partials/*.html")
	if err != nil {
		t.Fatalf("parse production templates: %v", err)
	}
	renderer := handlers.NewTemplateRenderer(base, web.FS, "templates")
	userID, designID := uuid.New(), uuid.New()
	stub := editorStub{design: app.EditorDesign{Design: app.Design{ID: designID, Name: "Roof"}, Layout: layout}}
	h := handlers.NewDesignHandler(stub, renderer)
	protected, req := authedRequest(t, h.Editor, userID, http.MethodGet, "/designs/"+designID.String())
	req.SetPathValue("id", designID.String())
	w := httptest.NewRecorder()
	protected.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("editor status = %d: %s", w.Code, w.Body)
	}
	return w.Body.String()
}

// editShapes are the mark shapes the editor must keep editable, including end 2
// on the right and top edges and in a corner, where the delete control extends
// past the photo.
var editShapes = []struct {
	name string
	p    app.Placement
}{
	{"single point", app.Placement{LightID: "a", X1: 0.5, Y1: 0.5, X2: 0.5, Y2: 0.5}},
	{"single point at top edge", app.Placement{LightID: "a", X1: 0.4, Y1: 0, X2: 0.4, Y2: 0}},
	{"short run", app.Placement{LightID: "a", X1: 0.5, Y1: 0.5, X2: 0.505, Y2: 0.502}},
	{"long run", app.Placement{LightID: "a", X1: 0.1, Y1: 0.2, X2: 0.9, Y2: 0.7}},
	{"end 2 on right edge", app.Placement{LightID: "a", X1: 0.2, Y1: 0.5, X2: 1, Y2: 0.6}},
	{"end 2 on top edge", app.Placement{LightID: "a", X1: 0.2, Y1: 0.5, X2: 0.3, Y2: 0}},
	{"end 2 in top-right corner", app.Placement{LightID: "a", X1: 0.5, Y1: 0.5, X2: 1, Y2: 0}},
	{"right to left", app.Placement{LightID: "a", X1: 0.8, Y1: 0.3, X2: 0.2, Y2: 0.3}},
	{"bottom to top", app.Placement{LightID: "a", X1: 0.3, Y1: 0.8, X2: 0.3, Y2: 0.2}},
	{"horizontal rightwards", app.Placement{LightID: "a", X1: 0.2, Y1: 0.3, X2: 0.8, Y2: 0.3}},
	{"vertical downwards", app.Placement{LightID: "a", X1: 0.3, Y1: 0.2, X2: 0.3, Y2: 0.8}},
	{"diagonal up-left", app.Placement{LightID: "a", X1: 0.9, Y1: 0.9, X2: 0.1, Y2: 0.1}},
}

var (
	markTag      = regexp.MustCompile(`<(?:line|circle)[^>]* data-placement[^>]*>`)
	handleTag    = regexp.MustCompile(`<circle[^>]* data-handle[^>]*>`)
	deleteTag    = regexp.MustCompile(`<g[^>]* data-delete[^>]*>`)
	translateRe  = regexp.MustCompile(`translate\((-?\d+)px, (-?\d+)px\)`)
	inlineEvent  = regexp.MustCompile(`(?i)<[^>]*\s(?:on[a-z]+|hx-on[^=\s]*)\s*=`)
	clipClassRe  = regexp.MustCompile(`overflow-(?:hidden|clip|auto|scroll)`)
	dataFraction = func(tag, name string) float64 {
		m := regexp.MustCompile(` ` + name + `="([^"]*)"`).FindStringSubmatch(tag)
		if m == nil {
			return math.NaN()
		}
		v, err := strconv.ParseFloat(m[1], 64)
		if err != nil {
			return math.NaN()
		}
		return v
	}
)

// Claim 2.4: every saved run reopens as an editable mark hooked by data
// attributes, drawn in three layers (runs, handle rings, delete controls).
func TestDesignEditorMarkMarkup(t *testing.T) {
	layout := []app.Placement{
		{LightID: "a", X1: 0.1234, Y1: 0.2, X2: 0.6, Y2: 0.3},
		{LightID: "b", X1: 0.5, Y1: 0.5, X2: 0.5, Y2: 0.5},
		{LightID: "c", X1: 0.9, Y1: 0.8, X2: 0.2, Y2: 0.1},
	}
	body := renderProductionEditor(t, layout)

	marks, handles, deletes := markTag.FindAllString(body, -1), handleTag.FindAllString(body, -1), deleteTag.FindAllString(body, -1)
	if len(marks) != 3 || len(handles) != 6 || len(deletes) != 3 {
		t.Fatalf("marks=%d handles=%d deletes=%d, want 3, 6, 3", len(marks), len(handles), len(deletes))
	}
	if strings.Count(body, "<circle data-placement")+strings.Count(body, "<line data-placement") != 3 {
		t.Error("only runs carry data-placement")
	}
	for i, tag := range marks {
		want := layout[i]
		for name, v := range map[string]float64{"data-x1": want.X1, "data-y1": want.Y1, "data-x2": want.X2, "data-y2": want.Y2} {
			if got := dataFraction(tag, name); got != v {
				t.Errorf("mark %d %s = %v, want the stored fraction %v", i, name, got, v)
			}
		}
		if !strings.Contains(tag, `data-light="`+want.LightID+`"`) || !strings.Contains(tag, `data-index="`+strconv.Itoa(i)+`"`) {
			t.Errorf("mark %d lacks its light id or index: %s", i, tag)
		}
	}
	// Layers: every run, then every handle, then every delete control.
	lastRun := strings.LastIndex(body, "data-placement")
	firstHandle, lastHandle := strings.Index(body, "data-handle"), strings.LastIndex(body, "data-handle")
	firstDelete := strings.Index(body, "data-delete")
	if lastRun >= firstHandle || lastHandle >= firstDelete {
		t.Errorf("draw order wrong: last run %d, handles %d..%d, first delete %d", lastRun, firstHandle, lastHandle, firstDelete)
	}
	// A handle is a ring: no fill, hit on the stroke only, so its centre lets a press through.
	for _, tag := range handles {
		if !strings.Contains(tag, `fill="none"`) || !strings.Contains(tag, `pointer-events="stroke"`) || !strings.Contains(tag, `r="6"`) || !strings.Contains(tag, `stroke-width="6"`) {
			t.Errorf("handle is not a stroke-only ring: %s", tag)
		}
	}
	// CSP script-src 'self': hooks are data attributes alone.
	if inlineEvent.MatchString(body) {
		t.Errorf("inline event attribute in the editor: %s", inlineEvent.FindString(body))
	}
	for _, tag := range regexp.MustCompile(`<script\b[^>]*>`).FindAllString(body, -1) {
		if !strings.Contains(tag, ` src="`) {
			t.Errorf("inline script %q", tag)
		}
	}
}

// An empty layout still draws the overlay the script draws into.
func TestDesignEditorEmptyOverlay(t *testing.T) {
	for _, layout := range [][]app.Placement{nil, {}} {
		body := renderProductionEditor(t, layout)
		if !strings.Contains(body, "data-overlay") || strings.Contains(body, "data-placement") || strings.Contains(body, "data-delete") {
			t.Errorf("empty layout: want the overlay and no marks")
		}
	}
}

// The delete control extends past the photo for a run ending at an edge, so
// the photo's figure must not clip it and no ancestor of the overlay may.
func TestDesignEditorDoesNotClipOverlay(t *testing.T) {
	body := renderProductionEditor(t, []app.Placement{editShapes[6].p})
	svgAt := strings.Index(body, "data-overlay")
	if svgAt < 0 {
		t.Fatal("no overlay")
	}
	editorAt := strings.Index(body, `id="design-editor"`)
	if editorAt < 0 || editorAt > svgAt {
		t.Fatal("overlay is not inside #design-editor")
	}
	// Everything from the page's card to the overlay is its ancestors' markup.
	cardAt := strings.Index(body, `class="card `)
	if cardAt < 0 || cardAt > svgAt {
		t.Fatal("overlay is not inside the card")
	}
	ancestors := body[cardAt:svgAt]
	if clipClassRe.MatchString(ancestors) {
		t.Errorf("an ancestor of the overlay clips: %s", clipClassRe.FindString(ancestors))
	}
	figure := regexp.MustCompile(`<figure[^>]*>`).FindString(ancestors)
	if !strings.Contains(figure, "overflow-visible") {
		t.Errorf("the photo's figure must carry overflow-visible, got %q", figure)
	}
	if !strings.Contains(body[svgAt:svgAt+120], "overflow: visible") {
		t.Error("overlay svg must be overflow visible")
	}
}

// Claim 2.10: for every mark shape the delete control lies at least 18px, on
// one axis, from end 1 and clear of both handle rings (outer radius 9) and the
// run body, on photos of several sizes (the offset is in pixels, the run is not).
func TestDesignEditorDeleteControlClear(t *testing.T) {
	const ringOuter, controlR = 9.0, 9.0
	layout := make([]app.Placement, len(editShapes))
	for i, s := range editShapes {
		layout[i] = s.p
	}
	body := renderProductionEditor(t, layout)
	deletes := deleteTag.FindAllString(body, -1)
	marks := markTag.FindAllString(body, -1)
	if len(deletes) != len(editShapes) || len(marks) != len(editShapes) {
		t.Fatalf("deletes=%d marks=%d, want %d", len(deletes), len(marks), len(editShapes))
	}
	for i, s := range editShapes {
		m := translateRe.FindStringSubmatch(deletes[i])
		if m == nil {
			t.Fatalf("%s: delete control has no translate: %s", s.name, deletes[i])
		}
		dx, _ := strconv.ParseFloat(m[1], 64)
		dy, _ := strconv.ParseFloat(m[2], 64)
		wantDX, wantDY := 18.0, 18.0
		if s.p.X2 < s.p.X1 {
			wantDX = -18
		}
		if s.p.Y2 <= s.p.Y1 {
			wantDY = -18
		}
		if dx != wantDX || dy != wantDY {
			t.Errorf("%s: translate(%v, %v), want (%v, %v)", s.name, dx, dy, wantDX, wantDY)
		}
		for _, size := range [][2]float64{{1000, 700}, {320, 240}, {40, 30}} {
			w, h := size[0], size[1]
			x1, y1, x2, y2 := s.p.X1*w, s.p.Y1*h, s.p.X2*w, s.p.Y2*h
			cx, cy := x2+dx, y2+dy
			if math.Abs(cx-x1) < 18 && math.Abs(cy-y1) < 18 {
				t.Errorf("%s on %vx%v: delete (%.1f,%.1f) is within 18px of end 1 on both axes", s.name, w, h, cx, cy)
			}
			need := ringOuter + controlR
			if d := math.Hypot(cx-x1, cy-y1); d < need && !(x1 == x2 && y1 == y2) && math.Hypot(x2-x1, y2-y1) >= 18 {
				t.Errorf("%s on %vx%v: delete overlaps handle 1 (%.1f < %v)", s.name, w, h, d, need)
			}
			if d := math.Hypot(cx-x2, cy-y2); d < need {
				t.Errorf("%s on %vx%v: delete overlaps handle 2 (%.1f < %v)", s.name, w, h, d, need)
			}
			if d := distToSegment(cx, cy, x1, y1, x2, y2); d < need {
				t.Errorf("%s on %vx%v: delete overlaps the run (%.1f < %v)", s.name, w, h, d, need)
			}
		}
	}
}

func distToSegment(px, py, x1, y1, x2, y2 float64) float64 {
	dx, dy := x2-x1, y2-y1
	if dx == 0 && dy == 0 {
		return math.Hypot(px-x1, py-y1)
	}
	t := math.Max(0, math.Min(1, ((px-x1)*dx+(py-y1)*dy)/(dx*dx+dy*dy)))
	return math.Hypot(px-(x1+t*dx), py-(y1+t*dy))
}
