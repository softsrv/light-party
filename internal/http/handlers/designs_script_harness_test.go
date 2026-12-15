package handlers_test

import (
	"encoding/json"
	"io/fs"
	"slices"
	"testing"

	"github.com/dop251/goja"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/web"
)

// editorScript runs the real editor scripts, exactly the ones editor.html loads
// and in its order, over a fake DOM carrying the attribute values the
// production editor page rendered for d.
func editorScript(t *testing.T, d app.EditorDesign) (*goja.Runtime, string) {
	t.Helper()
	return editorScriptFrom(t, d, editorScriptPaths(t))
}

// editorScriptFrom runs the fake DOM, then the given embedded scripts in the
// given order, over the page rendered for d.
func editorScriptFrom(t *testing.T, d app.EditorDesign, scripts []string) (*goja.Runtime, string) {
	t.Helper()
	body := editorMarkup(t, renderEditorWith(t, d, ""))
	editor := body.require(t, "div", "id", "design-editor")
	attr := func(name string) string {
		value, ok := editor.attrs[name]
		if !ok {
			t.Fatalf("editor carries no %s", name)
		}
		return value
	}
	length := editor.require(t, "input", "data-reference-length", "")
	selectUnit := editor.require(t, "select", "data-reference-unit", "")
	unit := selectUnit.require(t, "option", "", "").attrs["value"]
	if selected := selectUnit.find("option", "selected", ""); selected != nil {
		unit = selected.attrs["value"]
	}
	page := map[string]any{
		"saveUrl": attr("data-save-url"), "previewUrl": attr("data-preview-url"), "shoppingUrl": attr("data-shopping-url"),
		"max": attr("data-max-placements"), "layout": attr("data-layout"), "reference": attr("data-reference"),
		"geometry": attr("data-mark-geometry"), "lightId": c9Warm25ID, "length": length.attrs["value"], "unit": unit,
	}
	vm := goja.New()
	if err := vm.Set("page", page); err != nil {
		t.Fatal(err)
	}
	for _, file := range append([]string{""}, scripts...) {
		src := fakeEditorDOM
		if file != "" {
			raw, err := fs.ReadFile(web.FS, file)
			if err != nil {
				t.Fatal(err)
			}
			src = string(raw)
		}
		if _, err := vm.RunString(src); err != nil {
			t.Fatalf("run %q: %v", file, err)
		}
	}
	return vm, attr("data-reference")
}

const (
	scriptsMissingMessage = "Could not load the editor scripts. Reload the page."
	sessionScript         = "static/js/design-session.js"
	syncScript            = "static/js/design-sync.js"
)

// editorSaveState reads the Save button's disabled flag and the status text.
func editorSaveState(t *testing.T, vm *goja.Runtime) (disabled bool, status string) {
	t.Helper()
	v, err := vm.RunString(`JSON.stringify({ d: saveButton.disabled, s: root.sel['[data-save-status]'].textContent })`)
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		D bool
		S string
	}
	if err := json.Unmarshal([]byte(v.String()), &s); err != nil {
		t.Fatal(err)
	}
	return s.D, s.S
}

// Finding editor-split: a page that did not load the session or the sync
// script (a blocked or failed request) must not start an editor whose Save
// path is broken. It fails closed, like the bad-geometry case: Save stays off
// and the user is told to reload. Runs the real scripts minus the missing one;
// the complete set is the control that the same page starts with Save on and
// no message.
func TestDesignEditorMissingScriptLeavesSaveOff(t *testing.T) {
	all := editorScriptPaths(t)
	for _, name := range []string{sessionScript, syncScript} {
		if !slices.Contains(all, name) {
			t.Fatalf("editor.html does not load %s: %v", name, all)
		}
	}
	d := app.EditorDesign{Layout: []app.Placement{{LightID: c9Warm25ID, X1: 0.1, Y1: 0.1, X2: 0.5, Y2: 0.1}}}

	vm, _ := editorScriptFrom(t, d, all)
	if disabled, status := editorSaveState(t, vm); disabled || status == scriptsMissingMessage {
		t.Fatalf("control: all scripts loaded, yet Save disabled=%v status %q", disabled, status)
	}

	for _, tc := range []struct {
		name    string
		without []string
	}{
		{"no session script", []string{sessionScript}},
		{"no sync script", []string{syncScript}},
		{"neither", []string{sessionScript, syncScript}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scripts := slices.DeleteFunc(slices.Clone(all), func(p string) bool { return slices.Contains(tc.without, p) })
			vm, _ := editorScriptFrom(t, d, scripts)
			disabled, status := editorSaveState(t, vm)
			if !disabled || status != scriptsMissingMessage {
				t.Fatalf("Save disabled=%v status %q; want disabled and %q", disabled, status, scriptsMissingMessage)
			}
			if sent := takeCalls(t, vm, `fire(saveButton, 'click');`); len(sent) != 0 {
				t.Errorf("a click on the off Save sent %+v", sent)
			}
		})
	}
}
