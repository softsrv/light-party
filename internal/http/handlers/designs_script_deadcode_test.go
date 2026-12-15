package handlers_test

import (
	"fmt"
	"io/fs"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/softsrv/light-party/web"
)

// deadScriptCode returns one message per piece of dead code in the scripts: a
// function its own file never refers to in code, or a member published on
// window.LightPartyEditor that no other script reads. Names in comments and
// strings are not in the syntax tree, so they never count.
func deadScriptCode(scripts []scriptFile) []string {
	var out []string
	var all []scriptFacts
	for _, s := range scripts {
		facts, errs := analyzeScript(s)
		out = append(out, errs...)
		all = append(all, facts)
	}
	for _, f := range all {
		for _, fn := range f.funcs {
			if fn.uses == 0 {
				out = append(out, fmt.Sprintf("%s: function %s is never referenced in code (declared at %s)", f.path, fn.name, fn.declared))
			}
		}
		for _, name := range f.published {
			if !slices.ContainsFunc(all, func(g scriptFacts) bool { return g.path != f.path && g.members[name] }) {
				out = append(out, fmt.Sprintf("%s: %s.%s is published but no other script uses it", f.path, namespaceName, name))
			}
		}
	}
	sort.Strings(out)
	return out
}

// Finding editor-split (promise 1.6): the editor scripts hold no dead code.
// Every function a script declares is referred to in code elsewhere in that
// script, and everything it publishes on window.LightPartyEditor is read by a
// different script. Scope: the scripts editor.html loads, read from it.
// golangci-lint's unused covers Go only; nothing else checks JavaScript.
func TestDesignEditorScriptsHaveNoDeadCode(t *testing.T) {
	var scripts []scriptFile
	for _, path := range editorScriptPaths(t) {
		raw, err := fs.ReadFile(web.FS, path)
		if err != nil {
			t.Fatal(err)
		}
		scripts = append(scripts, scriptFile{path, string(raw)})
	}
	for _, msg := range deadScriptCode(scripts) {
		t.Error(msg)
	}

	// A walk that found nothing would pass vacuously: it must see the real
	// declarations and the real published members.
	published := map[string]bool{}
	var declared int
	for _, s := range scripts {
		facts, errs := analyzeScript(s)
		if len(errs) > 0 {
			t.Fatal(errs)
		}
		declared += len(facts.funcs)
		for _, name := range facts.published {
			published[name] = true
		}
	}
	if declared < 20 || !published["session"] || !published["createSync"] {
		t.Errorf("the walk found %d declared functions and published %v; want at least 20, session and createSync", declared, published)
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
			[]string{"a.js: function dead is never referenced in code"}},
		{"name only in a comment", []scriptFile{{"a.js", "// dead() is mentioned here\n/* dead */ function dead() {}"}},
			[]string{"a.js: function dead is never referenced in code"}},
		{"name only in a string", []scriptFile{{"a.js", "var s = 'dead'; function dead() {} var t = `dead`;"}},
			[]string{"a.js: function dead is never referenced in code"}},
		{"name only as a property", []scriptFile{{"a.js", "function dead() {} var o = { dead: 1 }; o.dead;"}},
			[]string{"a.js: function dead is never referenced in code"}},
		{"only its own body calls it", []scriptFile{{"a.js", "function dead() { dead(); }"}},
			[]string{"a.js: function dead is never referenced in code"}},
		{"same name declared and used in another file", []scriptFile{
			{"a.js", "function twin() {}"},
			{"b.js", "function twin() {} twin();"},
		}, []string{"a.js: function twin is never referenced in code"}},
		{"published but used only in its own file", []scriptFile{
			{"a.js", "window.LightPartyEditor.mine = function () {}; window.LightPartyEditor.mine();"},
			{"b.js", "var x = 1;"},
		}, []string{"a.js: LightPartyEditor.mine is published but no other script uses it"}},
		{"published, other file names it only in a comment or string", []scriptFile{
			{"a.js", "window.LightPartyEditor.mine = 1;"},
			{"b.js", "// window.LightPartyEditor.mine\nvar s = 'window.LightPartyEditor.mine';"},
		}, []string{"a.js: LightPartyEditor.mine is published but no other script uses it"}},
		{"another namespace's member does not count", []scriptFile{
			{"a.js", "window.LightPartyEditor.mine = 1;"},
			{"b.js", "var other = {}; other.mine; window.Elsewhere.mine;"},
		}, []string{"a.js: LightPartyEditor.mine is published but no other script uses it"}},
		{"a parameter of the same name does not use the function", []scriptFile{{"a.js", "function idle() {} [1].map(function (idle) { return idle; });"}},
			[]string{"a.js: function idle is never referenced in code"}},
		{"a var, catch or let of the same name does not use the function", []scriptFile{{"a.js",
			"function idle() {} function f() { var idle = 1; return idle; } try {} catch (idle) { idle; } { let idle = 2; idle; } f();"}},
			[]string{"a.js: function idle is never referenced in code"}},
		{"a call from an inner scope reaches the hoisted declaration", []scriptFile{{"a.js",
			"function f() { if (true) { for (var i = 0; i < 1; i++) { g(); } } } function g() {} f();"}}, nil},
		{"a read through a shadow of the alias is not a use", []scriptFile{
			{"a.js", "window.LightPartyEditor.idle = 1;"},
			{"b.js", "var ns = window.LightPartyEditor; function f(ns) { return ns.idle; } f({});"},
		}, []string{"a.js: LightPartyEditor.idle is published but no other script uses it"}},
		{"an alias of another object is not the namespace", []scriptFile{
			{"a.js", "window.LightPartyEditor.idle = 1;"},
			{"b.js", "var ns = window.Elsewhere; ns.idle;"},
		}, []string{"a.js: LightPartyEditor.idle is published but no other script uses it"}},
		{"a key of an object assigned to the namespace is published", []scriptFile{
			{"a.js", "window.LightPartyEditor = { idle: 1, used: 2 };"},
			{"b.js", "window.LightPartyEditor.used;"},
		}, []string{"a.js: LightPartyEditor.idle is published but no other script uses it"}},
		{"a key of a || default assigned to the namespace is published", []scriptFile{
			{"a.js", "window.LightPartyEditor = window.LightPartyEditor || { idle: 1 };"},
		}, []string{"a.js: LightPartyEditor.idle is published but no other script uses it"}},
		{"unsupported syntax is rejected, not skipped", []scriptFile{{"a.js", "var f = (x) => x; f(1);"}},
			[]string{"a.js: unsupported syntax *ast.ArrowFunctionLiteral at a.js:1:9"}},
		{"a shorthand property is rejected", []scriptFile{{"a.js", "var idle = 1; var o = { idle }; o;"}},
			[]string{"a.js: unsupported syntax *ast.PropertyShort"}},
		{"a script that does not parse", []scriptFile{{"a.js", "function ("}},
			[]string{"a.js does not parse: "}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := deadScriptCode(tc.scripts)
			if len(got) != len(tc.want) {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			for i := range got {
				if !strings.HasPrefix(got[i], tc.want[i]) {
					t.Errorf("got %q, want %q", got[i], tc.want[i])
				}
			}
		})
	}
}
