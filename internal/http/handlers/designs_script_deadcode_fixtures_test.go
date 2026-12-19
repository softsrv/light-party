package handlers_test

import (
	"strings"
	"testing"
)

// checkDeadScriptCode runs deadScriptCode and requires exactly the wanted
// messages, in order, each by its prefix.
func checkDeadScriptCode(t *testing.T, scripts []scriptFile, want []string) {
	t.Helper()
	got := deadScriptCode(scripts)
	if len(got) != len(want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	for i := range got {
		if !strings.HasPrefix(got[i], want[i]) {
			t.Errorf("got %q, want %q", got[i], want[i])
		}
	}
}

// The check fails on each way dead code hides, and passes live code.
func TestDeadScriptCodeBadFixtures(t *testing.T) {
	const user = "var ns = window.LightPartyEditor; ns.used(); ns.viaPath; window.LightPartyEditor.other();"
	for _, tc := range []struct {
		name    string
		scripts []scriptFile
		want    []string
	}{
		{"live code passes", []scriptFile{
			{"a.js", "window.LightPartyEditor = window.LightPartyEditor || {}; window.LightPartyEditor.used = function () { return helper(); }; function helper() { return 1; } window.LightPartyEditor.other = {}; window.LightPartyEditor.viaPath = 1;"},
			{"b.js", user},
		}, nil},
		{"function nothing calls", []scriptFile{{"a.js", "function dead() {} function live() {} live();"}},
			[]string{"a.js: function dead is never referenced in code (declared at a.js:1:10)"}},
		{"name only in a comment", []scriptFile{{"a.js", "// dead() is mentioned here\n/* dead */ function dead() {}"}},
			[]string{"a.js: function dead is never referenced in code (declared at a.js:2:21)"}},
		{"name only in a string", []scriptFile{{"a.js", "var s = 'dead'; function dead() {} var t = `dead`;"}},
			[]string{"a.js: function dead is never referenced in code"}},
		{"name only as a property", []scriptFile{{"a.js", "function dead() {} var o = { dead: 1 }; o.dead;"}},
			[]string{"a.js: function dead is never referenced in code"}},
		{"only its own body calls it", []scriptFile{{"a.js", "function dead() { dead(); }"}},
			[]string{"a.js: function dead is never referenced in code"}},
		{"same name declared and used in another file", []scriptFile{
			{"a.js", "function twin() {}"},
			{"b.js", "function twin() {} twin();"},
		}, []string{"a.js: function twin is never referenced in code", "b.js: top-level twin is also bound by a.js at b.js:1:10"}},
		{"published but used only in its own file", []scriptFile{
			{"a.js", "window.LightPartyEditor.mine = function () {}; window.LightPartyEditor.mine();"},
			{"b.js", "var x = 1;"},
		}, []string{"a.js: LightPartyEditor.mine is published but no other script uses it (published at a.js:1:1)"}},
		{"published, other file names it only in a comment or string", []scriptFile{
			{"a.js", "window.LightPartyEditor.mine = 1;"},
			{"b.js", "// window.LightPartyEditor.mine\nvar s = 'window.LightPartyEditor.mine';"},
		}, []string{"a.js: LightPartyEditor.mine is published but no other script uses it"}},
		{"another namespace's member does not count", []scriptFile{
			{"a.js", "window.LightPartyEditor.mine = 1;"},
			{"b.js", "var other = {}; other.mine; window.LightPartyMarks.mine;"},
		}, []string{"a.js: LightPartyEditor.mine is published but no other script uses it"}},
		{"a parameter of the same name does not use the function", []scriptFile{{"a.js", "function lull() {} [1].map(function (lull) { return lull; });"}},
			[]string{"a.js: function lull is never referenced in code"}},
		{"a var, catch or let of the same name does not use the function", []scriptFile{{"a.js",
			"function idle() {} function f() { var idle = 1; return idle; } try {} catch (idle) { idle; } { let idle = 2; idle; } f();"}},
			[]string{"a.js: function idle is never referenced in code"}},
		{"a call from an inner scope reaches the hoisted declaration", []scriptFile{{"a.js",
			"function f() { if (true) { for (var i = 0; i < 1; i++) { g(); } } } function g() {} f();"}}, nil},
		{"a read through a shadow of the alias is not a use", []scriptFile{
			{"a.js", "window.LightPartyEditor.dormant = 1;"},
			{"b.js", "var ns = window.LightPartyEditor; function f(ns) { return ns.dormant; } f({});"},
		}, []string{"a.js: LightPartyEditor.dormant is published but no other script uses it"}},
		{"an alias of another object is not the namespace", []scriptFile{
			{"a.js", "window.LightPartyEditor.idle = 1;"},
			{"b.js", "var ns = window.LightPartyMarks; ns.idle;"},
		}, []string{"a.js: LightPartyEditor.idle is published but no other script uses it"}},
		{"a key of an object assigned to the namespace is published", []scriptFile{
			{"a.js", "window.LightPartyEditor = { idle: 1, used: 2 };"},
			{"b.js", "window.LightPartyEditor.used;"},
		}, []string{"a.js: LightPartyEditor.idle is published but no other script uses it (published at a.js:1:29)"}},
		{"a key of a || default assigned to the namespace is published", []scriptFile{
			{"a.js", "window.LightPartyEditor = window.LightPartyEditor || { idle: 1 };"},
		}, []string{"a.js: LightPartyEditor.idle is published but no other script uses it"}},
		{"unsupported syntax is rejected, not skipped", []scriptFile{{"a.js", "var f = (x) => x; f(1);"}},
			[]string{"a.js: unsupported syntax *ast.ArrowFunctionLiteral at a.js:1:9"}},
		{"a shorthand property is rejected", []scriptFile{{"a.js", "var idle = 1; var o = { idle }; o;"}},
			[]string{"a.js: unsupported syntax *ast.PropertyShort"}},
		{"a script that does not parse", []scriptFile{{"a.js", "function (("}},
			[]string{"a.js does not parse: "}},
	} {
		t.Run(tc.name, func(t *testing.T) { checkDeadScriptCode(t, tc.scripts, tc.want) })
	}
}
