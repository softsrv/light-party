package handlers_test

import (
	"encoding/json"
	"html"
	"io/fs"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/dop251/goja"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/catalog"
	"github.com/softsrv/light-party/web"
)

// markNode is one SVG element of the overlay: what the server's template
// drew, or what design-marks.js builds for the browser's live render.
type markNode struct {
	Name     string            `json:"name"`
	Attrs    map[string]string `json:"attrs"`
	Style    map[string]string `json:"style"`
	Children []markNode        `json:"children"`
	Text     string            `json:"text"`
}

var (
	overlayBody = regexp.MustCompile(`(?s)<svg[^>]* data-overlay[^>]*>(.*?)</svg>`)
	svgToken    = regexp.MustCompile(`(?s)<(/?)([a-z]+)((?:\s+[a-z][a-z0-9:-]*(?:="[^"]*")?)*)\s*(/?)>|([^<]+)`)
	svgAttr     = regexp.MustCompile(`([a-z][a-z0-9:-]*)(?:="([^"]*)")?`)
	pickerHex   = regexp.MustCompile(`data-light-id="([^"]*)" data-hex="([^"]*)"`)
	layoutData  = regexp.MustCompile(` data-layout="([^"]*)"`)
)

// serverMarks parses the overlay the server rendered into nodes. A style
// attribute becomes its declarations, as the script sets them one by one.
func serverMarks(t *testing.T, body string) []markNode {
	t.Helper()
	m := overlayBody.FindStringSubmatch(body)
	if m == nil {
		t.Fatal("no overlay svg in the editor")
	}
	root := &markNode{}
	stack := []*markNode{root}
	for _, tok := range svgToken.FindAllStringSubmatch(m[1], -1) {
		top := stack[len(stack)-1]
		switch {
		case tok[5] != "":
			if text := strings.TrimSpace(html.UnescapeString(tok[5])); text != "" {
				top.Text += text
			}
		case tok[1] == "/":
			if len(stack) == 1 || top.Name != tok[2] {
				t.Fatalf("unbalanced </%s> in the overlay", tok[2])
			}
			stack = stack[:len(stack)-1]
		default:
			n := markNode{Name: tok[2], Attrs: map[string]string{}, Style: map[string]string{}, Children: []markNode{}}
			for _, a := range svgAttr.FindAllStringSubmatch(tok[3], -1) {
				v := html.UnescapeString(a[2])
				if a[1] != "style" {
					n.Attrs[a[1]] = v
					continue
				}
				for decl := range strings.SplitSeq(v, ";") {
					if k, val, ok := strings.Cut(decl, ":"); ok {
						n.Style[strings.TrimSpace(k)] = strings.TrimSpace(val)
					}
				}
			}
			top.Children = append(top.Children, n)
			if tok[4] != "/" {
				stack = append(stack, &top.Children[len(top.Children)-1])
			}
		}
	}
	if len(stack) != 1 {
		t.Fatalf("unclosed <%s> in the overlay", stack[len(stack)-1].Name)
	}
	return root.Children
}

// scriptMarks runs the browser's mark builder (web/static/js/design-marks.js,
// the code design-editor.js draws every live mark with) over the page's own
// data-layout, data-mark-geometry and picker colours, as the browser does.
func scriptMarks(t *testing.T, body string) []markNode {
	t.Helper()
	src, err := fs.ReadFile(web.FS, "static/js/design-marks.js")
	if err != nil {
		t.Fatalf("read design-marks.js: %v", err)
	}
	geometry := geometryAttr.FindStringSubmatch(body)
	layout := layoutData.FindStringSubmatch(body)
	if geometry == nil || layout == nil {
		t.Fatal("the editor carries no data-mark-geometry or data-layout")
	}
	hex := map[string]string{}
	for _, m := range pickerHex.FindAllStringSubmatch(body, -1) {
		hex[html.UnescapeString(m[1])] = html.UnescapeString(m[2])
	}
	vm := goja.New()
	if _, err := vm.RunString(string(src)); err != nil {
		t.Fatalf("run design-marks.js: %v", err)
	}
	for name, v := range map[string]any{"geometryText": html.UnescapeString(geometry[1]), "layoutText": html.UnescapeString(layout[1]), "hexByLight": hex} {
		if err := vm.Set(name, v); err != nil {
			t.Fatalf("set %s: %v", name, err)
		}
	}
	out, err := vm.RunString(`(function () {
		var geom = LightPartyMarks.readGeometry(geometryText);
		if (!geom) throw new Error('design-marks.js refused the page geometry');
		var hex = {};
		Object.keys(hexByLight).forEach(function (k) { hex[k] = hexByLight[k]; });
		return JSON.stringify(LightPartyMarks.layout(JSON.parse(layoutText), geom, hex));
	})()`)
	if err != nil {
		t.Fatalf("design-marks.js layout: %v", err)
	}
	var nodes []markNode
	if err := json.Unmarshal([]byte(out.String()), &nodes); err != nil {
		t.Fatalf("design-marks.js output %s: %v", out.String(), err)
	}
	return nodes
}

// One owner of mark geometry (claims 2.4 and 2.9): the browser's live render
// (drops and drags this session) builds every node exactly as the server's
// first render drew it, for every edit shape, including tied axes (a single
// point, a horizontal and a vertical run) and directional ones on every
// quadrant, so a reversed offset side, size, attribute, layer order or colour
// in either renderer fails here.
func TestDesignEditorScriptMarksMatchServer(t *testing.T) {
	coloured := catalog.All()[0]
	layout := make([]app.Placement, 0, len(editShapes)+1)
	for _, s := range editShapes {
		layout = append(layout, s.p)
	}
	// A real catalog light, so the colour style is compared too; a 45° run.
	layout = append(layout, app.Placement{LightID: coloured.ID, X1: 0.25, Y1: 0.75, X2: 0.75, Y2: 0.25})
	body := renderProductionEditor(t, layout)

	server, script := serverMarks(t, body), scriptMarks(t, body)
	if want := 4 * len(layout); len(server) != want {
		t.Fatalf("server drew %d overlay nodes, want %d (run, two rings, delete per mark)", len(server), want)
	}
	if len(script) != len(server) {
		t.Fatalf("script builds %d overlay nodes, server drew %d", len(script), len(server))
	}
	for i := range server {
		if !reflect.DeepEqual(script[i], server[i]) {
			t.Errorf("overlay node %d differs:\n server %+v\n script %+v", i, server[i], script[i])
		}
	}
	if coloured.Hex == "" || server[len(layout)-1].Style["color"] != coloured.Hex {
		t.Errorf("the catalog light's run is not coloured %q: %+v", coloured.Hex, server[len(layout)-1])
	}
}

// funcBody returns the source of `function name(...) {...}` in the script, found
// by matching braces from its opening one.
func funcBody(t *testing.T, src, name string) string {
	t.Helper()
	re := regexp.MustCompile(`(?:async )?function ` + name + `\([^)]*\) \{`)
	loc := re.FindStringIndex(src)
	if loc == nil {
		t.Fatalf("no editor script has function %s", name)
	}
	depth := 0
	for i := loc[1] - 1; i < len(src); i++ {
		switch src[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return src[loc[0] : i+1]
			}
		}
	}
	t.Fatalf("function %s is not closed", name)
	return ""
}

// scriptSrc matches the src of a script tag in editor.html.
var scriptSrc = regexp.MustCompile(`<script\b[^>]*\bsrc="/(static/js/[^"]+)"`)

// editorScriptPaths returns the embedded scripts editor.html loads, in the
// order it loads them, so no test keeps its own copy of the list. It fails
// when a script tag has no src: an inline script breaks the CSP.
func editorScriptPaths(t *testing.T) []string {
	t.Helper()
	page, err := fs.ReadFile(web.FS, "templates/designs/editor.html")
	if err != nil {
		t.Fatalf("read editor.html: %v", err)
	}
	var paths []string
	for _, m := range scriptSrc.FindAllStringSubmatch(string(page), -1) {
		paths = append(paths, m[1])
	}
	if tags := regexp.MustCompile(`<script\b`).FindAllString(string(page), -1); len(tags) != len(paths) || len(paths) == 0 {
		t.Fatalf("editor.html has %d script tags and %d with a /static/js src", len(tags), len(paths))
	}
	return paths
}

// editorScriptSource is the source of every editor script, in page order.
func editorScriptSource(t *testing.T) string {
	t.Helper()
	var src strings.Builder
	for _, path := range editorScriptPaths(t) {
		raw, err := fs.ReadFile(web.FS, path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		src.Write(raw)
		src.WriteByte('\n')
	}
	return src.String()
}

// Claim 1.10: after every edit and after a 204 Save the scripts swap in the
// server's shopping-list fragment for the draft on screen, say the list is out
// of date when they cannot, and work out no strand or length themselves. The
// repo has no browser rung, so this reads the embedded scripts editor.html
// loads, as the other script tests do.
func TestDesignEditorScriptRefreshesShoppingList(t *testing.T) {
	src := editorScriptSource(t)

	// No strand or length arithmetic feeds the list or the preview.
	for _, bad := range []string{"Math.ceil", "Math.floor", "Math.round", "unitsPerPx", "UnitsPerPx"} {
		if regexp.MustCompile(bad).MatchString(src) {
			t.Errorf("an editor script does arithmetic (%s) the server owns", bad)
		}
	}

	if !strings.Contains(src, "root.getAttribute('data-shopping-url')") {
		t.Error("the script never reads data-shopping-url")
	}
	editor, err := fs.ReadFile(web.FS, "templates/designs/editor.html")
	if err != nil {
		t.Fatalf("read editor.html: %v", err)
	}
	if !strings.Contains(string(editor), `data-shopping-url="/designs/{{.Design.ID}}/shopping-list"`) {
		t.Error("editor.html does not carry data-shopping-url for the shopping-list route")
	}

	refresh := funcBody(t, src, "refreshShopping")
	for _, want := range []string{
		"sessionFetch(shoppingUrl", "method: 'POST'", // the draft on screen; its body is TestDesignEditorScriptSendsReferenceOnScreen's
		"[data-shopping-list]", "replaceWith(", // the section is swapped for the server's fragment
		"out of date",                                                  // a failure says so
		"revision !== state.revision", "activeShopping !== controller", // a stale reply never lands
	} {
		if !strings.Contains(refresh, want) {
			t.Errorf("refreshShopping lacks %q:\n%s", want, refresh)
		}
	}
	// Every server call goes through sessionFetch, which renews an expired
	// session (finding editor-session-expiry): the only bare fetch calls are
	// sessionFetch's own and refreshSession's, and design-marks.js makes none.
	if n := strings.Count(src, "fetch("); n != 3 {
		t.Errorf("the editor scripts have %d bare fetch( calls, want 3 (sessionFetch's try and retry, refreshSession's)", n)
	}
	for _, name := range []string{"refreshShopping", "preview", "save"} {
		body := funcBody(t, src, name)
		if strings.Count(body, "sessionFetch(") != 1 || strings.Count(body, "fetch(") != 0 {
			t.Errorf("%s does not call the server through sessionFetch alone:\n%s", name, body)
		}
	}
	if marks, err := fs.ReadFile(web.FS, "static/js/design-marks.js"); err != nil || strings.Contains(string(marks), "fetch(") || strings.Contains(string(marks), "XMLHttpRequest") {
		t.Errorf("design-marks.js calls the server (err %v); it must go through sessionFetch", err)
	}
	if n := strings.Count(refresh, "out of date"); n < 3 {
		t.Errorf("refreshShopping names %d out-of-date outcomes (redirect, bad status, network, no fragment), want at least 3", n)
	}
	stale := funcBody(t, src, "markShoppingStale")
	for _, want := range []string{"[data-shopping-list]", "[data-shopping-status]", "textContent = message"} {
		if !strings.Contains(stale, want) {
			t.Errorf("markShoppingStale lacks %q", want)
		}
	}

	// Each path that changes or confirms the draft asks for a fresh list.
	queue := funcBody(t, src, "queuePreview")
	noRef := queue[strings.Index(queue, "if (!state.reference)"):strings.Index(queue, "else if (!Number.isFinite")]
	if !strings.Contains(noRef, "refreshShopping") {
		t.Errorf("the no-reference path never refreshes the list:\n%s", noRef)
	}
	blank := queue[strings.Index(queue, "else if (!Number.isFinite"):strings.Index(queue, "} else {")]
	if !strings.Contains(blank, "markShoppingStale(") || !strings.Contains(blank, "out of date") {
		t.Errorf("a blank reference length does not say the list is out of date:\n%s", blank)
	}
	if !strings.Contains(funcBody(t, src, "preview"), "refreshShopping()") {
		t.Error("the preview path never refreshes the list")
	}
	save := funcBody(t, src, "save")
	ok204 := save[strings.Index(save, "res.status === 204"):strings.Index(save, "} else {\n        var text")]
	if !strings.Contains(ok204, "refreshShopping()") {
		t.Errorf("the 204 save branch never refreshes the list:\n%s", ok204)
	}
}
