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

// holdSaves makes the fake server keep every PUT open until the test settles
// it: respond hands fetch a pending promise (fetch adopts it), and
// settleSave(status) answers the oldest open PUT. Other requests are answered
// as before, at once.
const holdSaves = `
var openSaves = [], answerAtOnce = respond;
respond = function (url, opts) {
  if (opts.method !== 'PUT') return answerAtOnce(url, opts);
  return new Promise(function (resolve) { openSaves.push(resolve); });
};
function settleSave(status) { openSaves.shift()(reply(status)); }
`

// Finding editor-pending-save-proof (promise 1.2): a 204 acknowledges the
// revision the PUT carried, not the one on screen when it lands. An edit made
// while the PUT is open stays unsaved: the status says so and leaving the page
// stays guarded; only a second Save, once acknowledged, shows Saved and lifts
// the guard. Each step runs in its own RunString, so goja settles the
// promises between them, as a browser would between events.
func TestDesignEditorScriptEditDuringPendingSave(t *testing.T) {
	d := app.EditorDesign{Layout: []app.Placement{{LightID: c9Warm25ID, X1: 0.1, Y1: 0.1, X2: 0.5, Y2: 0.1}}}
	vm, _ := editorScript(t, d)
	if _, err := vm.RunString(holdSaves); err != nil {
		t.Fatal(err)
	}
	saveURL := vm.Get("page").ToObject(vm).Get("saveUrl").String()
	const edit = `fire(photo, 'click', { clientX: 300, clientY: 100 });`
	view := func() (string, bool, int) {
		t.Helper()
		v, err := vm.RunString(`JSON.stringify({ s: root.sel['[data-save-status]'].textContent, g: leaveGuarded(), o: openSaves.length })`)
		if err != nil {
			t.Fatal(err)
		}
		var s struct {
			S string
			G bool
			O int
		}
		if err := json.Unmarshal([]byte(v.String()), &s); err != nil {
			t.Fatal(err)
		}
		return s.S, s.G, s.O
	}
	putLights := func(sent []sentRequest) int {
		t.Helper()
		put := requestTo(t, sent, saveURL)
		var placements []json.RawMessage
		if put.Method != "PUT" || json.Unmarshal(put.Draft["placements"], &placements) != nil {
			t.Fatalf("save sent %+v", put)
		}
		return len(placements)
	}

	// Pre-state: the fresh editor holds nothing unsaved.
	if status, guarded, open := view(); guarded || open != 0 || status == "Saved." {
		t.Fatalf("start: status %q guarded %v open %d; want unguarded, nothing open", status, guarded, open)
	}
	// First edit, then Save: the PUT carries one more light and stays open.
	takeCalls(t, vm, `fire(picker, 'click'); `+edit)
	if n := putLights(takeCalls(t, vm, `fire(saveButton, 'click');`)); n != 2 {
		t.Fatalf("first save sent %d lights, want 2", n)
	}
	if status, guarded, open := view(); status != "Saving\u2026" || !guarded || open != 1 {
		t.Fatalf("while saving: status %q guarded %v open %d; want Saving…, guarded, one open PUT", status, guarded, open)
	}
	// Another light while that PUT is in flight (the light stays selected),
	// then the 204 for the older revision lands.
	takeCalls(t, vm, edit)
	if v, err := vm.RunString(`root.sel['[data-overlay]'].children.length`); err != nil || v.ToInteger() != 12 {
		t.Fatalf("overlay after the edit during the save holds %v marks (err %v), want 12 (3 lights)", v, err)
	}
	takeCalls(t, vm, `settleSave(204);`)
	const unsaved = "Changes made while saving are not saved yet. Press Save again."
	if status, guarded, _ := view(); status != unsaved || !guarded {
		t.Fatalf("after the 204 for the older revision: status %q guarded %v; want %q and guarded", status, guarded, unsaved)
	}
	// Save again: it carries the newer edit; its 204 is the one that saves.
	if n := putLights(takeCalls(t, vm, `fire(saveButton, 'click');`)); n != 3 {
		t.Fatalf("second save sent %d lights, want 3", n)
	}
	takeCalls(t, vm, `settleSave(204);`)
	if status, guarded, open := view(); status != "Saved." || guarded || open != 0 {
		t.Fatalf("after the second 204: status %q guarded %v open %d; want Saved., unguarded, none open", status, guarded, open)
	}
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
