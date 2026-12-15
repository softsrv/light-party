package handlers_test

import (
	"context"
	"encoding/json"
	"html"
	"math"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/design"
	"github.com/softsrv/light-party/internal/http/handlers"
)

type unusedDesignMethods interface {
	List(context.Context, uuid.UUID, uuid.UUID) ([]app.Design, error)
	Create(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, string) (app.Design, error)
	Get(context.Context, uuid.UUID, uuid.UUID) (app.EditorDesign, error)
	Preview(context.Context, uuid.UUID, uuid.UUID, app.DesignDraft) ([]design.Measurement, error)
	PreviewShopping(context.Context, uuid.UUID, uuid.UUID, app.DesignDraft) (app.ShoppingSummary, error)
}

type editorStub struct {
	unusedDesignMethods
	design app.EditorDesign
}

func (s editorStub) Get(context.Context, uuid.UUID, uuid.UUID) (app.EditorDesign, error) {
	return s.design, nil
}

func (s editorStub) SavePlacements(context.Context, uuid.UUID, uuid.UUID, app.DesignDraft) error {
	return nil
}

// renderProductionEditor serves GET /designs/{id} through the real handler and
// the production templates, so the markup the script hooks into is the markup
// users get.
func renderProductionEditor(t *testing.T, layout []app.Placement) string {
	t.Helper()
	return renderEditorWith(t, app.EditorDesign{Layout: layout}, "")
}

// renderEditorWith serves GET /designs/{id} for d through the real handler and
// the production templates, with the Amazon tag configured.
func renderEditorWith(t *testing.T, d app.EditorDesign, tag string) string {
	t.Helper()
	userID, designID := uuid.New(), uuid.New()
	d.Design = app.Design{ID: designID, Name: "Roof"}
	h := handlers.NewDesignHandler(editorStub{design: d}, productionRenderer(t)).WithAmazonTag(tag)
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
	clipClassRe  = regexp.MustCompile(`(?:^|:)!?overflow-(?:[xy]-)?(?:hidden|clip|auto|scroll)!?$`)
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

func TestDesignEditorReferenceLine(t *testing.T) {
	ref := &design.Reference{Segment: design.Segment{X1: 0.125, Y1: 0.25, X2: 0.625, Y2: 0.5}, Length: 25, Unit: design.Feet}
	for _, tc := range []struct {
		name string
		ref  *design.Reference
		want map[string]string
	}{
		{"unset", nil, map[string]string{"style": "display:none"}},
		{"saved", ref, map[string]string{"x1": "12.5%", "y1": "25%", "x2": "62.5%", "y2": "50%", "style": ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := editorMarkup(t, renderEditorWith(t, app.EditorDesign{Reference: tc.ref}, ""))
			overlay := page.require(t, "svg", "data-reference-overlay", "")
			line := overlay.require(t, "line", "data-reference-line", "")
			for attr, want := range tc.want {
				if got := line.attrs[attr]; got != want {
					t.Errorf("reference line %s = %q, want %q", attr, got, want)
				}
			}
			if line.attrs["stroke-dasharray"] != "6 4" || overlay.attrs["aria-hidden"] != "true" {
				t.Error("reference guide must remain dashed and decorative")
			}
		})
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

// inlineStyles splits the editor's simple declaration lists. The last
// occurrence of a property wins, so a later override cannot hide in the list.
func inlineStyles(element *editorElement) map[string]string {
	styles := make(map[string]string)
	for _, declaration := range strings.Split(element.attrs["style"], ";") {
		property, value, ok := strings.Cut(declaration, ":")
		if ok {
			styles[strings.ToLower(strings.TrimSpace(property))] = strings.TrimSpace(value)
		}
	}
	return styles
}

// Pin the shared frame in the production response, independent of Tailwind.
func TestDesignEditorOverlayPhotoFrame(t *testing.T) {
	page := editorMarkup(t, renderProductionEditor(t, nil))
	photo := page.require(t, "div", "data-photo", "")
	img := photo.require(t, "img", "", "")
	light := photo.require(t, "svg", "data-overlay", "")
	measure := photo.require(t, "svg", "data-reference-overlay", "")
	for _, node := range []*editorElement{img, light, measure} {
		if node.parent != photo {
			t.Errorf("%s %v must be a direct child of [data-photo]", node.name, node.attrs)
		}
	}

	svgStyles := map[string]string{"position": "absolute", "inset": "0", "width": "100%", "height": "100%"}
	for _, tc := range []struct {
		name string
		node *editorElement
		want map[string]string
	}{
		{"photo wrapper", photo, map[string]string{"position": "relative", "width": "100%"}},
		{"photo image", img, map[string]string{"display": "block", "width": "100%", "height": "auto"}},
		{"light overlay", light, svgStyles},
		{"measure overlay", measure, svgStyles},
	} {
		styles := inlineStyles(tc.node)
		for property, want := range tc.want {
			if got := styles[property]; got != want {
				t.Errorf("%s inline %s = %q, want %q", tc.name, property, got, want)
			}
		}
	}
}

// The delete control extends past the photo for a run ending at an edge, so
// the photo's figure must not clip it and no ancestor of the overlay may.
func TestDesignEditorDoesNotClipOverlay(t *testing.T) {
	body := renderProductionEditor(t, []app.Placement{editShapes[6].p})
	page := editorMarkup(t, body)
	workspace := page.require(t, "div", "id", "design-editor")
	card := workspace.parent
	for card != nil && !slices.Contains(strings.Fields(card.attrs["class"]), "card") {
		card = card.parent
	}
	if card == nil {
		t.Fatal("no card enclosing #design-editor")
	}
	figure := workspace.require(t, "figure", "", "")
	figure.checkClasses(t, "overflow-visible")
	photo := figure.require(t, "div", "data-photo", "")
	photo.checkClasses(t, "relative", "w-full")
	img := photo.require(t, "img", "", "")
	if img.parent != photo || img.attrs["class"] != "block h-auto w-full" || img.attrs["draggable"] != "false" {
		t.Errorf("photo image must keep its sizing and not be draggable: %+v", img.attrs)
	}
	for _, hook := range []string{"data-overlay", "data-reference-overlay"} {
		svg := photo.require(t, "svg", hook, "")
		if svg.parent != photo || !strings.HasPrefix(svg.attrs["class"], "pointer-events-none absolute inset-0 h-full w-full") {
			t.Errorf("%s must keep its positioning: %+v", hook, svg.attrs)
		}
	}
	light := photo.require(t, "svg", "data-overlay", "")
	light.require(t, "g", "data-delete", "")
	if got := inlineStyles(light)["overflow"]; got != "visible" {
		t.Errorf("light overlay inline overflow = %q, want visible", got)
	}
	for node := light; ; node = node.parent {
		for _, class := range strings.Fields(node.attrs["class"]) {
			if clipClassRe.MatchString(class) {
				t.Errorf("%s on the light overlay chain clips with %q", node.name, class)
			}
		}
		styles := inlineStyles(node)
		for _, property := range []string{"overflow", "overflow-x", "overflow-y"} {
			for _, value := range strings.Fields(strings.ToLower(styles[property])) {
				switch strings.TrimSuffix(value, "!important") {
				case "hidden", "clip", "auto", "scroll":
					t.Errorf("%s on the light overlay chain clips with inline %s: %s", node.name, property, styles[property])
				}
			}
		}
		if node == card {
			break
		}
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

func pageGeometry(t *testing.T, body string) renderedGeometry {
	t.Helper()
	m := geometryAttr.FindStringSubmatch(body)
	if m == nil {
		t.Fatal("the editor carries no data-mark-geometry for the script")
	}
	raw := html.UnescapeString(m[1])
	var g renderedGeometry
	if err := json.Unmarshal([]byte(raw), &g); err != nil {
		t.Fatalf("data-mark-geometry %q: %v", raw, err)
	}
	return g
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
// mark with are exactly the page's data-mark-geometry. That the browser
// builds the same marks from it is TestDesignEditorScriptMarksMatchServer.
func TestDesignEditorMarkGeometryOneOwner(t *testing.T) {
	layout := make([]app.Placement, len(editShapes))
	for i, s := range editShapes {
		layout[i] = s.p
	}
	body := renderProductionEditor(t, layout)
	g := pageGeometry(t, body)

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
		ring1Outer, ring2Outer := ringOuterR(t, h1), ringOuterR(t, h2)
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
			// The control clears each rendered ring, by that ring's own
			// radius and stroke, for every shape and run length.
			if d := math.Hypot(cx-hx1, cy-hy1); d < ring1Outer+controlR {
				t.Errorf("%s on %vx%v: delete overlaps handle 1 (%.1f < %v)", s.name, w, h, d, ring1Outer+controlR)
			}
			if d := math.Hypot(cx-hx2, cy-hy2); d < ring2Outer+controlR {
				t.Errorf("%s on %vx%v: delete overlaps handle 2 (%.1f < %v)", s.name, w, h, d, ring2Outer+controlR)
			}
			if d := distToSegment(cx, cy, rx1, ry1, rx2, ry2); d < runHalf+controlR {
				t.Errorf("%s on %vx%v: delete overlaps the run (%.1f < %v)", s.name, w, h, d, runHalf+controlR)
			}
		}
	}
}

// ringOuterR is a rendered handle ring's outer radius: its r plus half its
// stroke.
func ringOuterR(t *testing.T, ring string) float64 {
	t.Helper()
	r, _ := attrNum(t, ring, "r")
	sw, _ := attrNum(t, ring, "stroke-width")
	return r + sw/2
}

func distToSegment(px, py, x1, y1, x2, y2 float64) float64 {
	dx, dy := x2-x1, y2-y1
	if dx == 0 && dy == 0 {
		return math.Hypot(px-x1, py-y1)
	}
	t := math.Max(0, math.Min(1, ((px-x1)*dx+(py-y1)*dy)/(dx*dx+dy*dy)))
	return math.Hypot(px-(x1+t*dx), py-(y1+t*dy))
}
