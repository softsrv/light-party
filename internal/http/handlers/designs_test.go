package handlers_test

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"html/template"
	"io"
	"io/fs"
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

// renderedGeometry is the page's data-mark-geometry: the sizes the script
// draws and hit-tests with.
type renderedGeometry struct {
	DotR         float64 `json:"dot_r"`
	RunStroke    float64 `json:"run_stroke"`
	RingR        float64 `json:"ring_r"`
	RingStroke   float64 `json:"ring_stroke"`
	ControlR     float64 `json:"control_r"`
	DeleteOffset float64 `json:"delete_offset"`
	DeleteTieX   float64 `json:"delete_tie_x"`
	DeleteTieY   float64 `json:"delete_tie_y"`
}

var geometryAttr = regexp.MustCompile(` data-mark-geometry="([^"]*)"`)

func pageGeometry(t *testing.T, body string) (renderedGeometry, map[string]any) {
	t.Helper()
	m := geometryAttr.FindStringSubmatch(body)
	if m == nil {
		t.Fatal("the editor carries no data-mark-geometry for the script")
	}
	raw := html.UnescapeString(m[1])
	var g renderedGeometry
	var keys map[string]any
	if err := json.Unmarshal([]byte(raw), &g); err != nil {
		t.Fatalf("data-mark-geometry %q: %v", raw, err)
	}
	if err := json.Unmarshal([]byte(raw), &keys); err != nil {
		t.Fatalf("data-mark-geometry %q: %v", raw, err)
	}
	return g, keys
}

// attrNum reads a numeric attribute of a tag; a trailing % is reported.
func attrNum(t *testing.T, tag, name string) (v float64, percent bool) {
	t.Helper()
	m := regexp.MustCompile(` ` + name + `="([^"]*)"`).FindStringSubmatch(tag)
	if m == nil {
		t.Fatalf("no %s in %s", name, tag)
	}
	text := strings.TrimSuffix(m[1], "%")
	v, err := strconv.ParseFloat(text, 64)
	if err != nil {
		t.Fatalf("%s=%q in %s: %v", name, m[1], tag, err)
	}
	return v, text != m[1]
}

// pctPx turns a rendered percent coordinate into pixels on a photo side.
func pctPx(t *testing.T, tag, name string, side float64) float64 {
	t.Helper()
	v, percent := attrNum(t, tag, name)
	if !percent {
		t.Fatalf("%s in %s is not a percent of the photo", name, tag)
	}
	return v / 100 * side
}

var deleteGroup = regexp.MustCompile(`(?s)<g[^>]* data-delete[^>]*>.*?</g>`)
var circleTag = regexp.MustCompile(`<circle[^>]*>`)

// One owner of mark geometry (claim 2.4): the sizes the server drew every
// mark with are exactly the page's data-mark-geometry, and design-editor.js
// draws from that attribute, reading every one of its keys and holding no
// size of its own.
func TestDesignEditorMarkGeometryOneOwner(t *testing.T) {
	layout := make([]app.Placement, len(editShapes))
	for i, s := range editShapes {
		layout[i] = s.p
	}
	body := renderProductionEditor(t, layout)
	g, keys := pageGeometry(t, body)

	for _, tag := range markTag.FindAllString(body, -1) {
		if strings.HasPrefix(tag, "<circle") {
			if r, _ := attrNum(t, tag, "r"); r != g.DotR {
				t.Errorf("dot r=%v, page geometry dot_r=%v", r, g.DotR)
			}
		} else if sw, _ := attrNum(t, tag, "stroke-width"); sw != g.RunStroke {
			t.Errorf("run stroke-width=%v, page geometry run_stroke=%v", sw, g.RunStroke)
		}
	}
	for _, tag := range handleTag.FindAllString(body, -1) {
		r, _ := attrNum(t, tag, "r")
		sw, _ := attrNum(t, tag, "stroke-width")
		if r != g.RingR || sw != g.RingStroke {
			t.Errorf("ring r=%v stroke=%v, page geometry %v/%v", r, sw, g.RingR, g.RingStroke)
		}
	}
	groups := deleteGroup.FindAllString(body, -1)
	if len(groups) != len(editShapes) {
		t.Fatalf("delete groups=%d, want %d", len(groups), len(editShapes))
	}
	for i, grp := range groups {
		p := editShapes[i].p
		m := translateRe.FindStringSubmatch(grp)
		if m == nil {
			t.Fatalf("%s: no translate", editShapes[i].name)
		}
		dx, _ := strconv.ParseFloat(m[1], 64)
		dy, _ := strconv.ParseFloat(m[2], 64)
		wantDX, wantDY := g.DeleteOffset*side(p.X1, p.X2, g.DeleteTieX), g.DeleteOffset*side(p.Y1, p.Y2, g.DeleteTieY)
		if dx != wantDX || dy != wantDY {
			t.Errorf("%s: server translate (%v,%v), page geometry gives (%v,%v)", editShapes[i].name, dx, dy, wantDX, wantDY)
		}
		if r, _ := attrNum(t, circleTag.FindString(grp), "r"); r != g.ControlR {
			t.Errorf("%s: control r=%v, page geometry control_r=%v", editShapes[i].name, r, g.ControlR)
		}
	}
	// The single point's control sits right and up (claim 2.4).
	if g.DeleteTieX != 1 || g.DeleteTieY != -1 || g.DeleteOffset != 18 {
		t.Errorf("delete offset rule = %v px, tie (%v,%v); claim 2.4 says 18px, right and up", g.DeleteOffset, g.DeleteTieX, g.DeleteTieY)
	}

	script, err := fs.ReadFile(web.FS, "static/js/design-editor.js")
	if err != nil {
		t.Fatalf("read design-editor.js: %v", err)
	}
	js := string(script)
	if !strings.Contains(js, "getAttribute('data-mark-geometry')") {
		t.Error("design-editor.js must read its mark geometry from data-mark-geometry")
	}
	for key := range keys {
		if !strings.Contains(js, "geom."+key) {
			t.Errorf("design-editor.js never uses geom.%s from the page's geometry", key)
		}
	}
	// No size of its own: every r, stroke-width and translate the script
	// sets comes from geom.
	for _, re := range []*regexp.Regexp{
		regexp.MustCompile(`\b(?:r|'stroke-width')\s*:\s*'\d`),
		regexp.MustCompile(`translate\(\s*-?\d`),
		regexp.MustCompile(`(?i)\bvar\s+\w*(?:offset|radius)\w*\s*=\s*\d`),
	} {
		if loc := re.FindString(js); loc != "" {
			t.Errorf("design-editor.js holds its own mark size: %q", loc)
		}
	}
}

func side(a, b, tie float64) float64 {
	switch {
	case b > a:
		return 1
	case b < a:
		return -1
	default:
		return tie
	}
}

// Claim 2.10: for every mark shape the rendered delete control (its circle's
// own centre and radius, moved by its group's translate) lies at least 18px,
// on one axis, from end 1 and clear of both rendered handle rings and the
// rendered run, on photos of several sizes (the offset is in pixels, the run
// is not).
func TestDesignEditorDeleteControlClear(t *testing.T) {
	layout := make([]app.Placement, len(editShapes))
	for i, s := range editShapes {
		layout[i] = s.p
	}
	body := renderProductionEditor(t, layout)
	groups := deleteGroup.FindAllString(body, -1)
	marks := markTag.FindAllString(body, -1)
	handles := handleTag.FindAllString(body, -1)
	if len(groups) != len(editShapes) || len(marks) != len(editShapes) || len(handles) != 2*len(editShapes) {
		t.Fatalf("deletes=%d marks=%d handles=%d, want %d, %d, %d", len(groups), len(marks), len(handles), len(editShapes), len(editShapes), 2*len(editShapes))
	}
	for i, s := range editShapes {
		grp, run := groups[i], marks[i]
		h1, h2 := handles[2*i], handles[2*i+1]
		m := translateRe.FindStringSubmatch(grp)
		if m == nil {
			t.Fatalf("%s: delete control has no translate: %s", s.name, grp)
		}
		dx, _ := strconv.ParseFloat(m[1], 64)
		dy, _ := strconv.ParseFloat(m[2], 64)
		circle := circleTag.FindString(grp)
		controlR, _ := attrNum(t, circle, "r")
		ringR, _ := attrNum(t, h1, "r")
		ringStroke, _ := attrNum(t, h1, "stroke-width")
		ringOuter := ringR + ringStroke/2
		for _, size := range [][2]float64{{1000, 700}, {320, 240}, {40, 30}} {
			w, h := size[0], size[1]
			// Every position is read from the rendered markup.
			cx, cy := pctPx(t, circle, "cx", w)+dx, pctPx(t, circle, "cy", h)+dy
			hx1, hy1 := pctPx(t, h1, "cx", w), pctPx(t, h1, "cy", h)
			hx2, hy2 := pctPx(t, h2, "cx", w), pctPx(t, h2, "cy", h)
			var rx1, ry1, rx2, ry2, runHalf float64
			if strings.HasPrefix(run, "<circle") {
				rx1, ry1 = pctPx(t, run, "cx", w), pctPx(t, run, "cy", h)
				rx2, ry2 = rx1, ry1
				runHalf, _ = attrNum(t, run, "r")
			} else {
				rx1, ry1, rx2, ry2 = pctPx(t, run, "x1", w), pctPx(t, run, "y1", h), pctPx(t, run, "x2", w), pctPx(t, run, "y2", h)
				sw, _ := attrNum(t, run, "stroke-width")
				runHalf = sw / 2
			}
			if math.Abs(cx-hx1) < 18 && math.Abs(cy-hy1) < 18 {
				t.Errorf("%s on %vx%v: delete (%.1f,%.1f) is within 18px of end 1 on both axes", s.name, w, h, cx, cy)
			}
			// Handle 1 lies under handle 2 or overlaps it for a run shorter
			// than 18px; there the claim is reach, not clearance, of handle 1.
			if d := math.Hypot(cx-hx1, cy-hy1); d < ringOuter+controlR && math.Hypot(hx2-hx1, hy2-hy1) >= 18 {
				t.Errorf("%s on %vx%v: delete overlaps handle 1 (%.1f < %v)", s.name, w, h, d, ringOuter+controlR)
			}
			if d := math.Hypot(cx-hx2, cy-hy2); d < ringOuter+controlR {
				t.Errorf("%s on %vx%v: delete overlaps handle 2 (%.1f < %v)", s.name, w, h, d, ringOuter+controlR)
			}
			if d := distToSegment(cx, cy, rx1, ry1, rx2, ry2); d < runHalf+controlR {
				t.Errorf("%s on %vx%v: delete overlaps the run (%.1f < %v)", s.name, w, h, d, runHalf+controlR)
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
