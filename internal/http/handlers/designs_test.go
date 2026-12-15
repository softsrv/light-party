package handlers_test

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"html/template"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/catalog"
	"github.com/softsrv/light-party/internal/design"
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
	Preview(context.Context, uuid.UUID, uuid.UUID, app.DesignDraft) ([]design.Measurement, error)
	PreviewShopping(context.Context, uuid.UUID, uuid.UUID, app.DesignDraft) (app.ShoppingSummary, error)
}

func (s placementSaveStub) SavePlacements(ctx context.Context, userID, designID uuid.UUID, draft app.DesignDraft) error {
	return s.save(ctx, userID, designID, draft.Layout)
}

type createListStub struct {
	unusedDesignMethods
	designs   []app.Design
	createErr error
}

func (s createListStub) List(context.Context, uuid.UUID, uuid.UUID) ([]app.Design, error) {
	return s.designs, nil
}

func (s createListStub) Create(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, string) (app.Design, error) {
	return app.Design{}, s.createErr
}

func (s createListStub) SavePlacements(context.Context, uuid.UUID, uuid.UUID, app.DesignDraft) error {
	return nil
}

func TestDesignListNoStore(t *testing.T) {
	userID, photoID := uuid.New(), uuid.New()
	photoDesigns := "/photos/" + photoID.String() + "/designs"
	design := app.Design{ID: uuid.New(), Name: "Roof line"}
	renderer := productionRenderer(t)
	for _, tc := range []struct {
		name    string
		designs []app.Design
	}{
		{name: "populated", designs: []app.Design{design}},
		{name: "empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := handlers.NewDesignHandler(createListStub{designs: tc.designs}, renderer)
			protected, req := authedRequest(t, h.List, userID, http.MethodGet, photoDesigns)
			req.SetPathValue("id", photoID.String())
			w := httptest.NewRecorder()
			protected.ServeHTTP(w, req)
			if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("got %d Cache-Control=%q body %q", w.Code, w.Header().Get("Cache-Control"), w.Body)
			}
			main := shellElement(t, w.Body.String(), "main")
			assertContains(t, shellElement(t, main, "h1"), `>Designs for this photo</h1>`)
			back := shellElement(t, shellElement(t, main, "header"), "a")
			assertBrowseAttrs(t, back, "a", map[string]string{"href": "/dashboard"})
			assertContains(t, back, "Back to gallery")
			assertDesignCreateForm(t, main, photoDesigns)
			if len(tc.designs) == 0 {
				assertContains(t, shellElement(t, main, "p"), `>No designs yet.</p>`)
			} else {
				assertDesignListCard(t, main, design)
			}
		})
	}
	t.Run("renders the supplied key", func(t *testing.T) {
		key := uuid.New()
		body := renderPage(t, renderer, "designs/list.html", map[string]any{
			"PhotoID": photoID, "SubmissionKey": key,
		})
		if got := assertDesignCreateForm(t, shellElement(t, body, "main"), photoDesigns); got != key {
			t.Error("create form did not render the supplied submission key")
		}
	})
}

func TestDesignCreateReusedSubmission(t *testing.T) {
	userID, photoID := uuid.New(), uuid.New()
	spent := uuid.New()
	photoDesigns := "/photos/" + photoID.String() + "/designs"
	design := app.Design{ID: uuid.New(), Name: "Roof line"}
	h := handlers.NewDesignHandler(createListStub{designs: []app.Design{design}, createErr: app.ErrDesignSubmissionReused}, productionRenderer(t))
	protected, req := authedRequest(t, h.Create, userID, http.MethodPost, photoDesigns)
	req.SetPathValue("id", photoID.String())
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Body = io.NopCloser(strings.NewReader("name=Porch&submission_key=" + spent.String()))
	w := httptest.NewRecorder()
	protected.ServeHTTP(w, req)
	body := w.Body.String()
	if w.Code != http.StatusConflict || w.Header().Get("Location") != "" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("got %d Location=%q Cache-Control=%q", w.Code, w.Header().Get("Location"), w.Header().Get("Cache-Control"))
	}
	main := shellElement(t, body, "main")
	assertContains(t, main, `role="alert"`, `<span>That form was already used to create a design.`)
	assertDesignListCard(t, main, design)
	if key := assertDesignCreateForm(t, main, photoDesigns); key == spent {
		t.Fatal("conflict form rendered the spent submission key instead of a fresh one")
	}
}

func assertDesignListCard(t *testing.T, main string, design app.Design) {
	t.Helper()
	card := shellElement(t, main, "li")
	assertContains(t, card, ">"+design.Name+"</span>")
	link := shellElement(t, card, "a")
	assertBrowseAttrs(t, link, "a", map[string]string{"href": "/designs/" + design.ID.String(), "aria-label": "Open " + design.Name})
	assertContains(t, link, `>Open</a>`)
}

func assertDesignCreateForm(t *testing.T, main, action string) uuid.UUID {
	t.Helper()
	form := shellElement(t, main, "form")
	assertBrowseAttrs(t, form, "form", map[string]string{"action": action, "method": "post"})
	keyField, nameField := designFormInputs(t, form)
	assertBrowseAttrs(t, keyField, "input", map[string]string{"type": "hidden", "name": "submission_key"})
	value := browseAttrs(t, keyField, "input")["value"]
	key, err := uuid.Parse(value)
	if err != nil || key == uuid.Nil {
		t.Fatalf("create form needs a nonzero submission key, got %q", value)
	}
	assertBrowseAttrs(t, nameField, "input", map[string]string{"id": "design-name", "type": "text", "name": "name", "required": ""})
	assertBrowseClasses(t, nameField, "input", "input", "input-bordered")
	label := shellElement(t, form, "label")
	assertBrowseAttrs(t, label, "label", map[string]string{"for": "design-name"})
	assertContains(t, label, `>Design name</label>`)
	button := shellElement(t, form, "button")
	assertBrowseAttrs(t, button, "button", map[string]string{"type": "submit"})
	assertContains(t, button, `>Create design</button>`)
	return key
}

func designFormInputs(t *testing.T, form string) (key, name string) {
	t.Helper()
	for _, input := range regexp.MustCompile(`<input\s[^>]*>`).FindAllString(form, -1) {
		attrs := browseAttrs(t, input, "input")
		if attrs["name"] == "submission_key" {
			key = input
		}
		if attrs["id"] == "design-name" {
			name = input
		}
	}
	if key == "" || name == "" {
		t.Fatalf("missing create form inputs: %s", form)
	}
	return key, name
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

func (s editorStub) SavePlacements(context.Context, uuid.UUID, uuid.UUID, app.DesignDraft) error {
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
	return renderEditorWith(t, app.EditorDesign{Layout: layout}, "")
}

func productionRenderer(t *testing.T) *handlers.TemplateRenderer {
	t.Helper()
	base, err := template.ParseFS(web.FS, "templates/base.html", "templates/partials/*.html")
	if err != nil {
		t.Fatalf("parse production templates: %v", err)
	}
	return handlers.NewTemplateRenderer(base, web.FS, "templates")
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

// editorElement records the explicit tag nesting in our rendered templates.
// This is a markup check, not a browser's HTML parser or layout engine.
type editorElement struct {
	name     string
	attrs    map[string]string
	parent   *editorElement
	children []*editorElement
	text     string
}

var (
	editorTags  = regexp.MustCompile(`(?s)<!--.*?-->|<(/?)([a-zA-Z][\w-]*)((?:[^>"']|"[^"]*"|'[^']*')*)>`)
	editorAttrs = regexp.MustCompile(`\s+([\w:-]+)(?:="([^"]*)"|='([^']*)'|=([^\s>]+))?`)
)

func editorMarkup(t *testing.T, body string) *editorElement {
	t.Helper()
	root := &editorElement{}
	parent := root
	last := 0
	for _, loc := range editorTags.FindAllStringSubmatchIndex(body, -1) {
		parent.text += body[last:loc[0]]
		last = loc[1]
		if loc[2] < 0 { // comment
			continue
		}
		name := body[loc[4]:loc[5]]
		if loc[2] != loc[3] {
			if parent.name != name {
				t.Fatalf("unexpected closing %s inside %s", name, parent.name)
			}
			parent = parent.parent
			continue
		}
		raw := body[loc[6]:loc[7]]
		e := &editorElement{name: name, attrs: map[string]string{}, parent: parent}
		for _, a := range editorAttrs.FindAllStringSubmatch(raw, -1) {
			e.attrs[a[1]] = html.UnescapeString(a[2] + a[3] + a[4])
		}
		parent.children = append(parent.children, e)
		switch name {
		case "meta", "link", "img", "input", "br", "hr", "source", "wbr":
			continue
		}
		if !strings.HasSuffix(raw, "/") {
			parent = e
		}
	}
	if parent != root {
		t.Fatalf("unclosed %s", parent.name)
	}
	return root
}

func (e *editorElement) find(name, attr, value string) *editorElement {
	got, present := e.attrs[attr]
	if (name == "" || e.name == name) && (attr == "" || present && (value == "" || got == value)) {
		return e
	}
	for _, child := range e.children {
		if found := child.find(name, attr, value); found != nil {
			return found
		}
	}
	return nil
}

func (e *editorElement) require(t *testing.T, name, attr, value string) *editorElement {
	t.Helper()
	found := e.find(name, attr, value)
	if found == nil {
		t.Fatalf("no %q with %s=%q in %s", name, attr, value, e.name)
	}
	return found
}

func (e *editorElement) checkClasses(t *testing.T, classes ...string) {
	t.Helper()
	for _, class := range classes {
		if !slices.Contains(strings.Fields(e.attrs["class"]), class) {
			t.Errorf("%s class=%q lacks %q", e.name, e.attrs["class"], class)
		}
	}
}

func TestDesignEditorWorkspace(t *testing.T) {
	page := editorMarkup(t, renderProductionEditor(t, nil))
	main := page.require(t, "main", "", "")
	main.checkClasses(t, "max-w-7xl")
	workspace := main.require(t, "div", "id", "design-editor")
	workspace.checkClasses(t, "grid", "grid-cols-1", "lg:grid-cols-[minmax(0,2fr)_minmax(0,1fr)]")
	if len(workspace.children) != 2 {
		t.Fatalf("workspace has %d regions, want photo and controls", len(workspace.children))
	}
	photo, controls := workspace.children[0], workspace.children[1]
	if photo.name != "figure" || photo.find("div", "data-photo", "") == nil ||
		controls.attrs["role"] != "region" || controls.attrs["aria-label"] != "Design controls" {
		t.Fatal("workspace must present the photo first, then the controls region")
	}
	for id, title := range map[string]string{
		"reference-heading": "Reference measurement", "estimates-heading": "Run estimates",
		"shopping-heading": "Shopping list", "lights-heading": "Lights",
	} {
		panel := controls.require(t, "section", "aria-labelledby", id)
		if heading := panel.require(t, "h2", "id", id); strings.TrimSpace(heading.text) != title {
			t.Errorf("%s heading = %q, want %q", id, heading.text, title)
		}
	}
	controls.require(t, "ul", "id", "light-picker")
	ref := controls.require(t, "section", "aria-labelledby", "reference-heading")
	for _, field := range []struct{ id, title, control string }{
		{"reference-length", "Length", "input"}, {"reference-unit", "Unit", "select"},
	} {
		label := ref.require(t, "label", "for", field.id)
		input := ref.require(t, field.control, "id", field.id)
		label.checkClasses(t, "label")
		input.checkClasses(t, field.control)
		if strings.TrimSpace(label.text) != field.title || label.parent != input.parent {
			t.Errorf("%s must have a visible %q label beside it", field.id, field.title)
		}
		input.parent.checkClasses(t, "fieldset")
	}
	save := controls.require(t, "button", "data-save", "")
	save.checkClasses(t, "btn", "btn-primary")
	if strings.TrimSpace(save.text) != "Save" {
		t.Errorf("save button text = %q", save.text)
	}

	t.Run("script interface", func(t *testing.T) {
		saveURL := workspace.attrs["data-save-url"]
		if _, err := uuid.Parse(strings.TrimPrefix(saveURL, "/designs/")); !strings.HasPrefix(saveURL, "/designs/") || err != nil {
			t.Fatalf("invalid save URL %q", saveURL)
		}
		for attr, want := range map[string]string{
			"data-preview-url": saveURL + "/preview", "data-shopping-url": saveURL + "/shopping-list",
			"data-layout": "[]", "data-reference": "null", "data-estimates": "[]",
		} {
			if got := workspace.attrs[attr]; got != want {
				t.Errorf("%s = %q, want %q", attr, got, want)
			}
		}
		if limit, err := strconv.Atoi(workspace.attrs["data-max-placements"]); err != nil || limit < 1 {
			t.Error("workspace must supply a positive placement limit")
		}
		if geometry := workspace.attrs["data-mark-geometry"]; !strings.HasPrefix(geometry, "{") || !json.Valid([]byte(geometry)) {
			t.Errorf("invalid mark geometry %q", geometry)
		}
		for hook, tag := range map[string]string{
			"data-draw-reference": "button", "data-clear-reference": "button", "data-reference-length": "input",
			"data-reference-unit": "select", "data-reference-status": "p", "data-estimates-status": "p",
			"data-run-estimates": "ol", "data-save-status": "p", "data-shopping-list": "section",
		} {
			controls.require(t, tag, hook, "")
		}
		draw := ref.require(t, "button", "data-draw-reference", "")
		clear := ref.require(t, "button", "data-clear-reference", "")
		length := ref.require(t, "input", "data-reference-length", "")
		unit := ref.require(t, "select", "data-reference-unit", "")
		_, disabled := clear.attrs["disabled"]
		if draw.attrs["aria-pressed"] != "false" || !disabled || length.attrs["type"] != "number" ||
			length.attrs["step"] != "any" || length.attrs["value"] != "" || unit.find("option", "selected", "") != nil {
			t.Error("initial reference controls must allow drawing and entering an unset length with no unit preselected")
		}
		var offered []string
		for _, option := range unit.children {
			if option.name != "option" || option.text != option.attrs["value"] {
				t.Errorf("unit option %+v must be an option whose label is its value", option.attrs)
			}
			offered = append(offered, option.attrs["value"])
		}
		if !slices.Equal(offered, design.Units()) {
			t.Errorf("unit select offers %v, want design.Units() %v", offered, design.Units())
		}
		picker := controls.require(t, "ul", "id", "light-picker")
		if len(picker.children) != len(catalog.All()) {
			t.Errorf("picker has %d entries for %d catalog lights", len(picker.children), len(catalog.All()))
		}
		for _, light := range catalog.All() {
			item := picker.require(t, "button", "data-light-id", light.ID)
			if _, ok := item.attrs["data-picker-item"]; !ok || item.attrs["data-hex"] != light.Hex ||
				item.attrs["draggable"] != "true" || item.attrs["aria-pressed"] != "false" || item.attrs["type"] != "button" {
				t.Errorf("picker item %s lost its script interface: %+v", light.ID, item.attrs)
			}
		}
		marks := page.require(t, "script", "src", "/static/js/design-marks.js")
		editor := page.require(t, "script", "src", "/static/js/design-editor.js")
		_, marksDeferred := marks.attrs["defer"]
		_, editorDeferred := editor.attrs["defer"]
		if !marksDeferred || !editorDeferred || marks.parent != editor.parent ||
			slices.Index(marks.parent.children, marks) >= slices.Index(editor.parent.children, editor) {
			t.Error("marks script must be deferred and precede the deferred editor script")
		}
	})

	t.Run("template scan tokens", func(t *testing.T) {
		// Production Tailwind sees these embedded templates, not the editor scripts.
		// Check the source so estimate and mark classes still count with an empty layout.
		classAttr := regexp.MustCompile(`\b(?:class|data-class-ok|data-class-error)="([^"]*)"`)
		for name, want := range map[string][]string{
			"designs/editor.html": {
				"list-decimal", "list-inside", "text-sm", "text-success", "text-error",
				"text-primary", "cursor-move", "touch-none", "cursor-pointer", "fill-base-100", "select-none",
			},
			"partials/light-picker.html": {"rounded-field", "aria-pressed:border-primary", "aria-pressed:bg-primary/20"},
		} {
			source, err := web.FS.ReadFile("templates/" + name)
			if err != nil {
				t.Fatal(err)
			}
			tokens := make(map[string]bool)
			for _, attr := range classAttr.FindAllStringSubmatch(string(source), -1) {
				for _, token := range strings.Fields(attr[1]) {
					tokens[token] = true
				}
			}
			for _, token := range want {
				if !tokens[token] {
					t.Errorf("%s does not expose %q to the template scan", name, token)
				}
			}
			if tokens["rounded-btn"] {
				t.Errorf("%s uses retired rounded-btn", name)
			}
		}
		status := controls.require(t, "p", "data-save-status", "")
		if status.attrs["data-class-ok"] != "text-success" || status.attrs["data-class-error"] != "text-error" {
			t.Error("Save status must map success and failure to their respective theme roles")
		}
		item := controls.require(t, "button", "data-picker-item", "")
		item.checkClasses(t, "rounded-field", "aria-pressed:border-primary", "aria-pressed:bg-primary/20")
	})

	t.Run("empty picker", func(t *testing.T) {
		w := httptest.NewRecorder()
		productionRenderer(t).Partial(w, http.StatusOK, "partials/light-picker.html", struct{ Lights []catalog.Light }{})
		picker := editorMarkup(t, w.Body.String()).require(t, "ul", "id", "light-picker")
		if w.Code != http.StatusOK || picker.find("button", "", "") != nil || len(picker.children) != 1 ||
			strings.TrimSpace(picker.children[0].text) != "No lights in the catalog." {
			t.Errorf("empty picker status=%d, body=%q", w.Code, w.Body)
		}
	})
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

// A saved reference's unit is the one option selected, for every unit the
// design package lists; a hand-written ft/m option list cannot satisfy it.
func TestDesignEditorSelectedUnit(t *testing.T) {
	for _, unit := range design.Units() {
		t.Run(unit, func(t *testing.T) {
			ref := &design.Reference{Segment: design.Segment{X2: 0.5}, Length: 25, Unit: unit}
			page := editorMarkup(t, renderEditorWith(t, app.EditorDesign{Reference: ref}, ""))
			sel := page.require(t, "select", "data-reference-unit", "")
			var selected []string
			for _, option := range sel.children {
				if _, ok := option.attrs["selected"]; ok {
					selected = append(selected, option.attrs["value"])
				}
			}
			if !slices.Equal(selected, []string{unit}) {
				t.Errorf("selected options = %v, want only %q", selected, unit)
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
