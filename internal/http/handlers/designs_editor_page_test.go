package handlers_test

import (
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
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
	"github.com/softsrv/light-party/web"
)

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
