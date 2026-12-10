package handlers_test

import (
	"encoding/json"
	"html"
	"io/fs"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/dop251/goja"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/design"
	"github.com/softsrv/light-party/web"
)

// fakeEditorDOM is the smallest DOM design-editor.js touches, built over the
// attribute values the production editor page rendered. fetch records every
// request and answers from respond(url, opts); timers run only when the test
// says so, so each debounce is driven explicitly.
const fakeEditorDOM = `
var calls = [], timers = [], respond = null;
function el(attrs, sel) {
  var e = {
    attrs: attrs || {}, sel: sel || {}, style: {}, children: [], listeners: {}, textContent: '', disabled: false, value: '',
    getAttribute: function (k) { return Object.prototype.hasOwnProperty.call(this.attrs, k) ? this.attrs[k] : null; },
    setAttribute: function (k, v) { this.attrs[k] = String(v); },
    addEventListener: function (t, f) { (this.listeners[t] = this.listeners[t] || []).push(f); },
    classList: { toggle: function () {} },
    focus: function () {},
    appendChild: function (c) { this.children.push(c); return c; },
    removeChild: function (c) { this.children.splice(this.children.indexOf(c), 1); },
    replaceChildren: function () { this.children = []; },
    remove: function () { this.removed = true; },
    getBoundingClientRect: function () { return { left: 0, top: 0, width: 1000, height: 500 }; },
    setPointerCapture: function () {},
    querySelector: function (s) { var v = this.sel[s]; return v && !v.removed ? v : null; },
    querySelectorAll: function () { return []; }
  };
  Object.defineProperty(e, 'firstChild', { get: function () { return e.children[0] || null; } });
  return e;
}
function fire(target, type, evt) {
  var out = [];
  (target.listeners[type] || []).forEach(function (f) { out.push(f(evt || {})); });
  return out;
}
function runTimers() {
  var due = timers.filter(function (t) { return !t.cancelled && t.ms <= 250; });
  due.forEach(function (t) { t.cancelled = true; t.fn(); });
}
function setTimeout(fn, ms) { timers.push({ fn: fn, ms: ms }); return timers.length; }
function clearTimeout(id) { if (id && timers[id - 1]) timers[id - 1].cancelled = true; }
function AbortController() { this.signal = {}; this.abort = function () { this.signal.aborted = true; }; }
function fetch(url, opts) {
  calls.push({ url: url, method: opts.method, body: opts.body });
  return Promise.resolve(respond(url, opts));
}
function reply(status, text) {
  return { type: 'basic', status: status, ok: status >= 200 && status < 300,
    text: function () { return Promise.resolve(text || ''); }, json: function () { return Promise.resolve([]); } };
}
respond = function (url, opts) {
  if (opts.method === 'PUT') return reply(204);
  if (url === page.shoppingUrl) return reply(200, '<section data-shopping-list><ul data-shopping-rows></ul></section>');
  return reply(200, '[]');
};

var lengthInput = el({}); lengthInput.value = page.length;
Object.defineProperty(lengthInput, 'valueAsNumber', { get: function () { return lengthInput.value === '' ? NaN : parseFloat(lengthInput.value); } });
var unitInput = el({}); unitInput.value = page.unit;
var picker = el({ 'data-picker-item': '', 'data-light-id': page.lightId, 'data-hex': '#fff' });
var photo = el({}, { img: { naturalWidth: 1200, naturalHeight: 600 } });
var shopping = el({ 'data-shopping-list': '' }, { '[data-shopping-rows]': el({}) });
var saveButton = el({}), clearButton = el({});
var shoppingStatus = function () { var s = root.sel['[data-shopping-list]']; var n = s.querySelector('[data-shopping-status]'); return n ? n.textContent : ''; };
var root = el({
  'data-save-url': page.saveUrl, 'data-preview-url': page.previewUrl, 'data-shopping-url': page.shoppingUrl,
  'data-max-placements': page.max, 'data-layout': page.layout, 'data-reference': page.reference, 'data-mark-geometry': page.geometry
}, {
  '[data-photo]': photo, '[data-overlay]': el({}), '[data-save]': saveButton,
  '[data-save-status]': el({ 'data-class-ok': 'ok', 'data-class-error': 'err' }),
  '[data-reference-line]': el({}), '[data-draw-reference]': el({}), '[data-clear-reference]': clearButton,
  '[data-reference-length]': lengthInput, '[data-reference-unit]': unitInput, '[data-reference-status]': el({}),
  '[data-estimates-status]': el({}), '[data-run-estimates]': el({}), '[data-shopping-list]': shopping
});
root.querySelectorAll = function () { return [picker]; };
shopping.replaceWith = function (n) { root.sel['[data-shopping-list]'] = n; };
shopping.appendChild = function (c) { this.children.push(c); if (c.getAttribute('data-shopping-status') !== null) this.sel['[data-shopping-status]'] = c; return c; };
var document = {
  getElementById: function () { return root; },
  createElementNS: function () { return el({}); },
  createElement: function (tag) {
    var e = el({});
    if (tag === 'template') e.content = { querySelector: function () {
      if (e.innerHTML.indexOf('data-shopping-list') < 0) return null;
      var fresh = el({ 'data-shopping-list': '' });
      fresh.replaceWith = shopping.replaceWith; fresh.appendChild = shopping.appendChild;
      return fresh;
    } };
    return e;
  }
};
var window = this;
var windowListeners = {};
function addEventListener(t, f) { (windowListeners[t] = windowListeners[t] || []).push(f); }
`

var (
	lengthValue  = regexp.MustCompile(`data-reference-length[^>]*value="([^"]*)"`)
	unitSelected = regexp.MustCompile(`<option value="([a-z]+)" selected>`)
)

// editorScript runs the real design-marks.js and design-editor.js over a fake
// DOM carrying the attribute values the production editor page rendered for d.
func editorScript(t *testing.T, d app.EditorDesign) (*goja.Runtime, string) {
	t.Helper()
	body := renderEditorWith(t, d, "")
	attr := func(name string) string {
		m := regexp.MustCompile(` ` + name + `="([^"]*)"`).FindStringSubmatch(body)
		if m == nil {
			t.Fatalf("editor carries no %s", name)
		}
		return html.UnescapeString(m[1])
	}
	page := map[string]any{
		"saveUrl": attr("data-save-url"), "previewUrl": attr("data-preview-url"), "shoppingUrl": attr("data-shopping-url"),
		"max": attr("data-max-placements"), "layout": attr("data-layout"), "reference": attr("data-reference"),
		"geometry": attr("data-mark-geometry"), "lightId": c9Warm25ID, "length": "", "unit": "ft",
	}
	if m := lengthValue.FindStringSubmatch(body); m != nil {
		page["length"] = html.UnescapeString(m[1])
	}
	if m := unitSelected.FindStringSubmatch(body); m != nil {
		page["unit"] = m[1]
	}
	vm := goja.New()
	if err := vm.Set("page", page); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"", "static/js/design-marks.js", "static/js/design-editor.js"} {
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

const c9Warm25ID = "c9-warm-white-c9-25ft"

type sentRequest struct {
	URL, Method string
	Draft       map[string]json.RawMessage
}

// takeCalls runs js, then returns and forgets every request it made.
func takeCalls(t *testing.T, vm *goja.Runtime, js string) []sentRequest {
	t.Helper()
	if _, err := vm.RunString(js); err != nil {
		t.Fatalf("%s: %v", js, err)
	}
	out, err := vm.RunString(`(function () { var c = JSON.stringify(calls); calls = []; return c; })()`)
	if err != nil {
		t.Fatal(err)
	}
	var raw []struct{ URL, Method, Body string }
	if err := json.Unmarshal([]byte(out.String()), &raw); err != nil {
		t.Fatal(err)
	}
	sent := make([]sentRequest, len(raw))
	for i, r := range raw {
		sent[i] = sentRequest{URL: r.URL, Method: r.Method}
		if r.Body == "" {
			continue // a request with no draft, such as POST /auth/refresh
		}
		if err := json.Unmarshal([]byte(r.Body), &sent[i].Draft); err != nil {
			t.Fatalf("request body %q: %v", r.Body, err)
		}
	}
	return sent
}

func requestTo(t *testing.T, sent []sentRequest, url string) sentRequest {
	t.Helper()
	for _, s := range sent {
		if s.URL == url {
			return s
		}
	}
	t.Fatalf("no request to %s in %+v", url, sent)
	return sentRequest{}
}

func sameJSON(t *testing.T, got json.RawMessage, want string) bool {
	t.Helper()
	var a, b any
	if json.Unmarshal(got, &a) != nil || json.Unmarshal([]byte(want), &b) != nil {
		return false
	}
	return reflect.DeepEqual(a, b)
}

// Claim 1.10: every request that measures the draft (the shopping list and run
// estimates) carries the reference the editor shows, even when the user never
// touched it, and an explicit null once it is cleared, so a reference saved
// from another tab is never measured in its place. Save keeps omitting an
// untouched reference. Runs the real script over the rendered page's data.
func TestDesignEditorScriptSendsReferenceOnScreen(t *testing.T) {
	ref := &design.Reference{Segment: design.Segment{X1: 0.125, Y1: 0.25, X2: 0.625, Y2: 0.25}, Length: 25, Unit: design.Feet, PhotoW: 1200, PhotoH: 600}
	layout := []app.Placement{{LightID: c9Warm25ID, X1: 0.1, Y1: 0.1, X2: 0.5, Y2: 0.1}}
	vm, pageRef := editorScript(t, app.EditorDesign{Layout: layout, Reference: ref, Shopping: shoppingFixture()})
	shoppingURL, previewURL := vm.Get("page").ToObject(vm).Get("shoppingUrl").String(), vm.Get("page").ToObject(vm).Get("previewUrl").String()
	if !sameJSON(t, json.RawMessage(pageRef), `{"x1":0.125,"y1":0.25,"x2":0.625,"y2":0.25,"length":25,"unit":"ft","photo_w":1200,"photo_h":600}`) {
		t.Fatalf("page reference = %s", pageRef)
	}

	// An edit that leaves the reference untouched: place a second light.
	sent := takeCalls(t, vm, `fire(picker, 'click'); fire(photo, 'click', { clientX: 300, clientY: 100 }); runTimers();`)
	for _, url := range []string{shoppingURL, previewURL} {
		got := requestTo(t, sent, url)
		if !sameJSON(t, got.Draft["reference"], pageRef) {
			t.Errorf("after an edit %s sent reference %s, want the one on screen %s", url, got.Draft["reference"], pageRef)
		}
		if !sameJSON(t, got.Draft["placements"], `[{"light_id":"`+c9Warm25ID+`","x1":0.1,"y1":0.1,"x2":0.5,"y2":0.1},{"light_id":"`+c9Warm25ID+`","x1":0.3,"y1":0.2,"x2":0.3,"y2":0.2}]`) {
			t.Errorf("after an edit %s sent placements %s", url, got.Draft["placements"])
		}
	}

	// A placement-only Save keeps omitting the reference (omit preserves the
	// stored one); the shopping refresh after its 204 still sends the screen's.
	sent = takeCalls(t, vm, `fire(saveButton, 'click');`)
	put := requestTo(t, sent, vm.Get("page").ToObject(vm).Get("saveUrl").String())
	if put.Method != "PUT" {
		t.Fatalf("save sent %+v", put)
	}
	if _, ok := put.Draft["reference"]; ok {
		t.Errorf("a save with an untouched reference sent one: %s", put.Draft["reference"])
	}
	if got := requestTo(t, sent, shoppingURL); !sameJSON(t, got.Draft["reference"], pageRef) {
		t.Errorf("after a 204 save the shopping list sent reference %s, want %s", got.Draft["reference"], pageRef)
	}

	// A changed unit on screen is what is measured.
	sent = takeCalls(t, vm, `unitInput.value = 'm'; fire(unitInput, 'input'); runTimers();`)
	want := `{"x1":0.125,"y1":0.25,"x2":0.625,"y2":0.25,"length":25,"unit":"m","photo_w":1200,"photo_h":600}`
	if got := requestTo(t, sent, shoppingURL); !sameJSON(t, got.Draft["reference"], want) {
		t.Errorf("after a unit change the shopping list sent %s, want %s", got.Draft["reference"], want)
	}

	// Cleared on screen: an explicit null, never omitted, after the edit and
	// after the 204 save.
	sent = takeCalls(t, vm, `fire(clearButton, 'click'); runTimers();`)
	if got, ok := requestTo(t, sent, shoppingURL).Draft["reference"]; !ok || string(got) != "null" {
		t.Errorf("after a clear the shopping list sent reference %q (present %v), want explicit null", got, ok)
	}
	sent = takeCalls(t, vm, `fire(saveButton, 'click');`)
	if got, ok := requestTo(t, sent, shoppingURL).Draft["reference"]; !ok || string(got) != "null" {
		t.Errorf("after a 204 save of a cleared reference the shopping list sent %q (present %v), want explicit null", got, ok)
	}
}

// shoppingState reads what the user sees in the shopping section now: its
// out-of-date note (empty when none) and whether product rows are shown.
func shoppingState(t *testing.T, vm *goja.Runtime) (status string, rows bool) {
	t.Helper()
	v, err := vm.RunString(`JSON.stringify({ status: shoppingStatus(), rows: root.sel['[data-shopping-list]'].querySelector('[data-shopping-rows]') !== null })`)
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Status string
		Rows   bool
	}
	if err := json.Unmarshal([]byte(v.String()), &s); err != nil {
		t.Fatal(err)
	}
	return s.Status, s.Rows
}

// freshOutOfDateEditor runs the real script over a calibrated design whose
// shopping section shows product rows and no note, and checks that start state,
// so each scenario observes only what its own action changed.
func freshOutOfDateEditor(t *testing.T) (*goja.Runtime, string) {
	t.Helper()
	ref := &design.Reference{Segment: design.Segment{X1: 0.125, Y1: 0.25, X2: 0.625, Y2: 0.25}, Length: 25, Unit: design.Feet, PhotoW: 1200, PhotoH: 600}
	layout := []app.Placement{{LightID: c9Warm25ID, X1: 0.1, Y1: 0.1, X2: 0.5, Y2: 0.1}}
	vm, _ := editorScript(t, app.EditorDesign{Layout: layout, Reference: ref, Shopping: shoppingFixture()})
	if status, rows := shoppingState(t, vm); status != "" || !rows {
		t.Fatalf("start state: status %q, rows %v; want no note and rows shown", status, rows)
	}
	return vm, vm.Get("page").ToObject(vm).Get("shoppingUrl").String()
}

// Claim 1.10: a blank reference length says the list is out of date and sends
// no draft measured against anything else.
func TestDesignEditorScriptShoppingOutOfDateBlankLength(t *testing.T) {
	vm, shoppingURL := freshOutOfDateEditor(t)
	sent := takeCalls(t, vm, `lengthInput.value = ''; fire(lengthInput, 'input'); runTimers();`)
	for _, s := range sent {
		if s.URL == shoppingURL {
			t.Errorf("a blank length still requested the list: %+v", s)
		}
	}
	want := "The shopping list is out of date. Enter the real length of the reference line."
	if status, rows := shoppingState(t, vm); status != want || rows {
		t.Fatalf("blank length: status %q, rows %v; want %q and no rows", status, rows, want)
	}
}

// Claim 1.10: each way a refresh after a normal, valid edit can fail leaves the
// user its own out-of-date note and drops the stale rows. Every case starts
// from a fresh editor showing rows and no note, so the note can only come from
// that failed refresh.
func TestDesignEditorScriptShoppingOutOfDateRefreshFails(t *testing.T) {
	cases := []struct {
		name, respond, want string
	}{
		{"HTTP 500", `reply(500, 'boom')`, "The shopping list is out of date. It could not be refreshed."},
		{"HTTP 404", `reply(404, '')`, "The shopping list is out of date. It could not be refreshed."},
		{"session ended (redirect, refresh refused too)", `(function () { var r = reply(0); r.type = 'opaqueredirect'; r.ok = false; return r; })()`, "The shopping list is out of date. Your session ended; sign in again in another tab."},
		{"network error", `Promise.reject(new Error('offline'))`, "The shopping list is out of date. Check your connection and try again."},
		{"200 without a section", `reply(200, '<p>nope</p>')`, "The shopping list is out of date. It could not be refreshed."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			vm, shoppingURL := freshOutOfDateEditor(t)
			// A normal valid edit: place a second light with the reference set.
			sent := takeCalls(t, vm, `respond = function () { return `+tc.respond+`; }; fire(picker, 'click'); fire(photo, 'click', { clientX: 300, clientY: 100 }); runTimers();`)
			requestTo(t, sent, shoppingURL)
			if status, rows := shoppingState(t, vm); status != tc.want || rows {
				t.Fatalf("after a failed refresh: status %q, rows %v; want %q and no rows", status, rows, tc.want)
			}
		})
	}
}

// expiredSession makes the fake server answer as the real one does once the
// 15-minute access cookie has expired: every editor route answers 303 to
// /login (an opaqueredirect under redirect: 'manual') until POST /auth/refresh
// succeeds, which it does only while the refresh token is valid.
const expiredSession = `
var session = { access: false, refreshValid: REFRESH_VALID };
var ordinary = respond;
respond = function (url, opts) {
  if (url === '/auth/refresh') {
    if (opts.method !== 'POST' || !session.refreshValid) return reply(401, 'Unauthorized');
    session.access = true;
    return reply(200);
  }
  if (!session.access) { var r = reply(0); r.type = 'opaqueredirect'; r.ok = false; return r; }
  return ordinary(url, opts);
};
function leaveGuarded() {
  var evt = { prevented: false, preventDefault: function () { this.prevented = true; } };
  (windowListeners.beforeunload || []).forEach(function (f) { f(evt); });
  return evt.prevented;
}
`

type editorView struct {
	Save, Estimates string
	Marks           int
	Guarded         bool
}

// viewEditor reads what the user sees: the save status, the estimates note,
// the overlay marks drawn (four per light) and whether leaving is guarded.
func viewEditor(t *testing.T, vm *goja.Runtime) editorView {
	t.Helper()
	v, err := vm.RunString(`JSON.stringify({ Save: root.sel['[data-save-status]'].textContent, Estimates: root.sel['[data-estimates-status]'].textContent,
		Marks: root.sel['[data-overlay]'].children.length, Guarded: leaveGuarded() })`)
	if err != nil {
		t.Fatal(err)
	}
	var e editorView
	if err := json.Unmarshal([]byte(v.String()), &e); err != nil {
		t.Fatal(err)
	}
	return e
}

// Finding editor-session-expiry: every editor request (save, run-estimate
// preview, shopping-list refresh) that meets an expired access cookie renews
// the session through POST /auth/refresh and retries once, so it lands while
// the refresh token is valid; requests in flight together share one refresh.
// Only when the refresh is refused does each say the session ended, and the
// unsaved layout stays on screen with leaving the page guarded. Runs the real
// script; reverting sessionFetch to a plain fetch fails every valid case.
func TestDesignEditorScriptRenewsExpiredSession(t *testing.T) {
	ref := &design.Reference{Segment: design.Segment{X1: 0.125, Y1: 0.25, X2: 0.625, Y2: 0.25}, Length: 25, Unit: design.Feet, PhotoW: 1200, PhotoH: 600}
	layout := []app.Placement{{LightID: c9Warm25ID, X1: 0.1, Y1: 0.1, X2: 0.5, Y2: 0.1}}
	const edit = `fire(picker, 'click'); fire(photo, 'click', { clientX: 300, clientY: 100 }); runTimers();`
	routes := []struct {
		name, action, urlKey, method string
		lights                       int // lights on screen after the action
	}{
		{"save", `fire(saveButton, 'click');`, "saveUrl", "PUT", 1},
		{"preview", edit, "previewUrl", "POST", 2},
		{"shopping list", edit, "shoppingUrl", "POST", 2},
	}
	for _, rt := range routes {
		for _, refreshValid := range []bool{true, false} {
			name := rt.name + "/refresh token valid"
			if !refreshValid {
				name = rt.name + "/refresh refused"
			}
			t.Run(name, func(t *testing.T) {
				vm, _ := editorScript(t, app.EditorDesign{Layout: layout, Reference: ref, Shopping: shoppingFixture()})
				if _, err := vm.RunString(strings.Replace(expiredSession, "REFRESH_VALID", strconv.FormatBool(refreshValid), 1)); err != nil {
					t.Fatal(err)
				}
				url := vm.Get("page").ToObject(vm).Get(rt.urlKey).String()
				sent := takeCalls(t, vm, rt.action)

				var tries, refreshes int
				for _, s := range sent {
					switch {
					case s.URL == "/auth/refresh" && s.Method == "POST":
						refreshes++
					case s.URL == url && s.Method == rt.method:
						tries++
					}
				}
				if refreshes != 1 {
					t.Errorf("POST /auth/refresh sent %d times, want exactly 1: %+v", refreshes, sent)
				}
				wantTries := 1
				if refreshValid {
					wantTries = 2 // the expired try, then one retry
				}
				if tries != wantTries {
					t.Errorf("%s %s sent %d times, want %d: %+v", rt.method, url, tries, wantTries, sent)
				}

				view := viewEditor(t, vm)
				shop, rows := shoppingState(t, vm)
				switch {
				case rt.name == "save" && refreshValid:
					if view.Save != "Saved." {
						t.Errorf("save status %q, want %q", view.Save, "Saved.")
					}
				case rt.name == "save":
					if !strings.Contains(view.Save, "session ended") || !strings.Contains(view.Save, "another tab") {
						t.Errorf("save status %q, want the session-ended message pointing to another tab", view.Save)
					}
				case rt.name == "preview" && refreshValid:
					if view.Estimates != "Place lights to see run estimates." {
						t.Errorf("estimates note %q, want the server's answer", view.Estimates)
					}
				case rt.name == "preview":
					if !strings.Contains(view.Estimates, "session ended") {
						t.Errorf("estimates note %q, want the session-ended message", view.Estimates)
					}
				case refreshValid:
					swapped, err := vm.RunString(`root.sel['[data-shopping-list]'] !== shopping`)
					if err != nil {
						t.Fatal(err)
					}
					if shop != "" || !swapped.ToBoolean() {
						t.Errorf("shopping list: note %q swapped %v, want the server's fresh list swapped in", shop, swapped.ToBoolean())
					}
				default:
					if !strings.Contains(shop, "session ended") || rows {
						t.Errorf("shopping list: note %q rows %v, want the session-ended note and no rows", shop, rows)
					}
				}

				// The layout on screen is never dropped, and an unsaved edit
				// guards leaving the page.
				if view.Marks != 4*rt.lights {
					t.Errorf("overlay holds %d marks, want %d (%d lights)", view.Marks, 4*rt.lights, rt.lights)
				}
				if want := rt.name != "save"; view.Guarded != want {
					t.Errorf("leaving the page guarded = %v, want %v", view.Guarded, want)
				}
				// Once the session is good again, a Save lands and lifts the guard.
				if rt.name != "save" {
					takeCalls(t, vm, `session.refreshValid = true; fire(saveButton, 'click');`)
					if v := viewEditor(t, vm); v.Save != "Saved." || v.Guarded {
						t.Errorf("after a later save: status %q guarded %v, want Saved. and unguarded", v.Save, v.Guarded)
					}
				}
			})
		}
	}
}
