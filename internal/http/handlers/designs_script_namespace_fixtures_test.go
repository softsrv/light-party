package handlers_test

import (
	"fmt"
	"strings"
	"testing"
)

// nsWant is one message a case must produce: its prefix and the text in the
// case's own source whose start is the reported position. Both are formats
// over the case's names: %[1]s the binding kind, %[2]s the alias, %[3]s the
// member.
type nsWant struct {
	file, msg, at string
}

// Finding bare-global-namespace and editor-split (promise 1.6): every form that
// touches the namespace, an alias of it or a guarded global is either resolved
// or fails naming file:line:col; none is skipped. Each case is built from its
// own names and run with two name sets and each alias kind, so its result
// follows its input, and each asserts the exact count of messages.
func TestNamespaceFormsFailClosed(t *testing.T) {
	const pub = "window.LightPartyEditor.%[3]s = 1;"
	for _, tc := range []struct {
		name    string
		a, b    string // a.js and b.js sources
		varOnly bool   // the form is only valid JavaScript with var
		want    []nsWant
	}{
		// Allowed forms pass, so the allowlist is not "everything fails".
		{name: "the idiom without ||", a: "window.LightPartyEditor = { %[3]s: 1 };", b: "window.LightPartyEditor.%[3]s;"},
		{name: "the idiom with ||", a: "window.LightPartyEditor = window.LightPartyEditor || {}; " + pub, b: "window.LightPartyEditor.%[3]s;"},
		{name: "an alias read dotted and guarded", a: pub, b: "%[1]s %[2]s = window.LightPartyEditor; if (!%[2]s || !%[2]s.%[3]s) { throw 1; } %[2]s.%[3]s;"},
		{name: "a parameter shadowing the alias is a value", a: pub, b: "%[1]s %[2]s = window.LightPartyEditor; %[2]s.%[3]s; function f(%[2]s) { return %[2]s; } f(1);"},
		{name: "the alias's name bound to another object", a: pub, b: "window.LightPartyEditor.%[3]s; function f() { %[1]s %[2]s = {}; %[2]s = 2; return %[2]s; } f();"},

		// The bare global is the namespace in a browser.
		{name: "bare global dotted write", b: "LightPartyEditor.%[3]s = 1;",
			want: []nsWant{{"b", "guarded global LightPartyEditor", "LightPartyEditor"}}},
		{name: "bare global bracket read", b: "LightPartyEditor['%[3]s'];",
			want: []nsWant{{"b", "guarded global LightPartyEditor", "LightPartyEditor"}}},
		{name: "bare global alias bind", b: "%[1]s %[2]s = LightPartyEditor; %[2]s.%[3]s;",
			want: []nsWant{{"b", "guarded global LightPartyEditor", "LightPartyEditor"}}},

		// Brackets on the namespace or an alias.
		{name: "bracket export beside a dotted one", a: "window.LightPartyEditor['%[3]s'] = 1; window.LightPartyEditor.%[3]sToo = 1;",
			want: []nsWant{{"a", "namespace used as a value", "window.LightPartyEditor["}, {"a", "LightPartyEditor.%[3]sToo is published but", "window.LightPartyEditor.%[3]sToo"}}},
		{name: "alias bracket read", a: pub, b: "window.LightPartyEditor.%[3]s; %[1]s %[2]s = window.LightPartyEditor; %[2]s['%[3]s'];",
			want: []nsWant{{"b", "alias %[2]s used as a value", "%[2]s["}}},
		{name: "alias bracket write", a: pub, b: "window.LightPartyEditor.%[3]s; %[1]s %[2]s = window.LightPartyEditor; %[2]s['%[3]s'] = 2;",
			want: []nsWant{{"b", "alias %[2]s used as a value", "%[2]s["}}},

		// An alias written anywhere keeps no export alive.
		{name: "alias reassigned", a: pub, b: "%[1]s %[2]s = window.LightPartyEditor; %[2]s = {}; %[2]s.%[3]s;", varOnly: false,
			want: []nsWant{{"b", "write to alias %[2]s", "%[2]s = {}"}, {"a", "LightPartyEditor.%[3]s is published but", "window"}}},
		{name: "alias incremented", a: pub, b: "%[1]s %[2]s = window.LightPartyEditor; %[2]s++; %[2]s.%[3]s;",
			want: []nsWant{{"b", "write to alias %[2]s", "%[2]s++"}, {"a", "LightPartyEditor.%[3]s is published but", "window"}}},
		{name: "alias decremented", a: pub, b: "%[1]s %[2]s = window.LightPartyEditor; --%[2]s; %[2]s.%[3]s;",
			want: []nsWant{{"b", "write to alias %[2]s", "%[2]s;"}, {"a", "LightPartyEditor.%[3]s is published but", "window"}}},
		{name: "alias redeclared", a: pub, b: "var %[2]s = window.LightPartyEditor; var %[2]s = {}; %[2]s.%[3]s;", varOnly: true,
			want: []nsWant{{"b", "redeclared %[2]s", "%[2]s = {}"}}},
		{name: "function redeclared", b: "function %[2]s() {} var %[2]s = 1; %[2]s;", varOnly: true,
			want: []nsWant{{"b", "redeclared %[2]s", "%[2]s = 1"}}},

		// The namespace or an alias as a value, or written other than by `=`.
		{name: "namespace passed", b: "f(window.LightPartyEditor); function f() {}",
			want: []nsWant{{"b", "namespace used as a value", "window"}}},
		{name: "alias passed", b: "%[1]s %[2]s = window.LightPartyEditor; f(%[2]s); function f() {}",
			want: []nsWant{{"b", "alias %[2]s used as a value", "%[2]s)"}}},
		{name: "alias returned", b: "%[1]s %[2]s = window.LightPartyEditor; function f() { return %[2]s; } f();",
			want: []nsWant{{"b", "alias %[2]s used as a value", "%[2]s; }"}}},
		{name: "alias copied", b: "%[1]s %[2]s = window.LightPartyEditor; var other = %[2]s; other.%[3]s;",
			want: []nsWant{{"b", "alias %[2]s used as a value", "%[2]s; other"}}},
		{name: "alias in an array and an object", b: "%[1]s %[2]s = window.LightPartyEditor; [%[2]s]; ({ k: %[2]s });",
			want: []nsWant{{"b", "alias %[2]s used as a value", "%[2]s]"}, {"b", "alias %[2]s used as a value", "%[2]s })"}}},
		{name: "namespace destructured", b: "%[1]s { %[3]s } = window.LightPartyEditor;",
			want: []nsWant{{"b", "unsupported syntax *ast.ObjectPattern", "{ %[3]s }"}, {"b", "namespace used as a value", "window"}}},
		{name: "|| outside the idiom", b: "%[1]s %[2]s = window.LightPartyEditor || {}; %[2]s.%[3]s;",
			want: []nsWant{{"b", "namespace used as a value", "window"}}},
		{name: "namespace assigned a call", b: "window.LightPartyEditor = Object.create(null);",
			want: []nsWant{{"b", "unresolved write to the namespace", "window"}}},
		{name: "member compound-assigned", b: "window.LightPartyEditor.%[3]s += 1;",
			want: []nsWant{{"b", "compound write to namespace member %[3]s", "window"}}},
		{name: "member incremented", b: "window.LightPartyEditor.%[3]s++;",
			want: []nsWant{{"b", "compound write to namespace member %[3]s", "window"}}},
		{name: "member decremented through the alias", b: "%[1]s %[2]s = window.LightPartyEditor; %[2]s.%[3]s--;",
			want: []nsWant{{"b", "compound write to namespace member %[3]s", "%[2]s.%[3]s--"}}},
		{name: "member deleted", b: "delete window.LightPartyEditor.%[3]s;",
			want: []nsWant{{"b", "unsupported syntax *ast.UnaryExpression", "delete"}}},

		// Escape routes to window or to code the walk cannot see.
		{name: "eval", b: "eval('%[3]s');", want: []nsWant{{"b", "guarded global eval", "eval"}}},
		{name: "window bracket", b: "window['LightPartyEditor'].%[3]s;",
			want: []nsWant{{"b", "bracket key LightPartyEditor", "'"}, {"b", "global window used outside", "window"}}},
		{name: "window copied", b: "%[1]s %[2]s = window; %[2]s.LightPartyEditor;",
			want: []nsWant{{"b", "LightPartyEditor reached through something other than window", "%[2]s.L"}, {"b", "global window used outside", "window"}}},
		{name: "window.self", b: "window.self.LightPartyEditor.%[3]s;",
			want: []nsWant{{"b", "LightPartyEditor reached through something other than window", "window"}, {"b", "global window used outside", "window"}}},
		{name: "this", b: "this.LightPartyEditor.%[3]s;",
			want: []nsWant{{"b", "LightPartyEditor reached through something other than window", "this"}, {"b", "unsupported syntax *ast.ThisExpression", "this"}}},
		{name: "defaultView", b: "document.defaultView.LightPartyEditor.%[3]s;",
			want: []nsWant{{"b", "LightPartyEditor reached through something other than window", "document"}, {"b", "escape route .defaultView", "document"}}},
		{name: "another object's LightPartyEditor", b: "%[1]s %[2]s = {}; %[2]s.LightPartyEditor;",
			want: []nsWant{{"b", "LightPartyEditor reached through something other than window", "%[2]s.L"}}},
		{name: "a local window", b: "%[1]s window = {}; window.%[3]s;",
			want: []nsWant{{"b", "binding named window", "window"}}},

		// Classic scripts share one top level; each file is walked alone, so a
		// name bound in another script fails instead of resolving silently.
		{name: "alias shared across scripts, bracket write", a: "%[1]s %[2]s = window.LightPartyEditor;", b: "%[2]s['%[3]s'] = 1;",
			want: []nsWant{{"b", "unresolved name %[2]s", "%[2]s["}}},
		{name: "alias shared across scripts, dotted write", a: "%[1]s %[2]s = window.LightPartyEditor;", b: "%[2]s.%[3]s = 1;",
			want: []nsWant{{"b", "unresolved name %[2]s", "%[2]s."}}},
		{name: "top-level name bound again by a later script", a: "%[1]s %[2]s = window.LightPartyEditor;", b: "var %[2]s; %[2]s.%[3]s = 1;",
			want: []nsWant{{"b", "top-level %[2]s is also bound by a.js", "%[2]s;"}}},
		{name: "top-level binding of an allowed global", b: "%[1]s fetch = %[2]s; function %[2]s() {}",
			want: []nsWant{{"b", "top-level binding of the global fetch", "fetch"}}},

		// A var's initializer writes the nearest binding of its name, not the
		// hoisted var: redeclaring a catch or block-bound name fails.
		{name: "var redeclaring a catch parameter", b: "try { throw 0; } catch (%[2]s) { var %[2]s = window.LightPartyEditor; %[2]s['%[3]s'] = 1; }", varOnly: true,
			want: []nsWant{{"b", "var %[2]s redeclares a block-bound name", "%[2]s = window"}}},
		{name: "var redeclaring a parameter", b: "function f(%[2]s) { var %[2]s = window.LightPartyEditor; %[2]s.%[3]s = 1; } f();", varOnly: true,
			want: []nsWant{{"b", "redeclared %[2]s", "%[2]s = window"}}},

		// A bracket key that is not a literal fails unless its object is a
		// local binding that is not an alias; a key of literals fails anywhere.
		{name: "computed guarded keys on document", b: "document['default' + 'View']['LightParty' + 'Editor'].%[3]s = 1;",
			want: []nsWant{{"b", "computed key built only of literals", "'default'"}, {"b", "computed key built only of literals", "'LightParty'"},
				{"b", "global document used outside a dotted access", "document"}}},
		{name: "computed template key", b: "document[`default${'View'}`];",
			want: []nsWant{{"b", "computed key built only of literals", "`"}, {"b", "global document used outside a dotted access", "document"}}},
		{name: "computed key on window", b: "%[1]s %[2]s = 'x'; window[%[2]s];",
			want: []nsWant{{"b", "computed key on something other than a local binding", "%[2]s]"}, {"b", "global window used outside", "window["}}},
		{name: "computed key on an alias", b: "function f() { var %[2]s = window.LightPartyEditor; var k = '%[3]s'; return %[2]s[k]; } f();",
			want: []nsWant{{"b", "alias %[2]s used as a value", "%[2]s[k"}, {"b", "computed key on something other than a local binding", "k]"}}},
		{name: "computed key on a call's result", b: "%[1]s %[2]s = '%[3]s'; f()[%[2]s]; function f() { return {}; }",
			want: []nsWant{{"b", "computed key on something other than a local binding", "%[2]s]"}}},
		{name: "computed key on a local object passes", b: "%[1]s %[2]s = {}; %[1]s k = '%[3]s'; %[2]s[k] = 1; %[2]s.x[k];"},

		// Node kinds the walker lacks.
		{name: "switch", b: "switch (%[3]s) { default: }", want: []nsWant{{"b", "unsupported syntax *ast.SwitchStatement", "switch"}}},
		{name: "do while", b: "do { %[3]s(); } while (false);", want: []nsWant{{"b", "unsupported syntax *ast.DoWhileStatement", "do"}}},
		{name: "for in", b: "for (%[1]s %[2]s in {}) {}", want: []nsWant{{"b", "unsupported syntax *ast.ForInStatement", "for"}}},
		{name: "class", b: "class %[2]s {}", want: []nsWant{{"b", "unsupported syntax *ast.ClassDeclaration", "class"}}},
		{name: "optional chain", b: "%[1]s %[2]s = {}; %[2]s?.%[3]s;", want: []nsWant{{"b", "unsupported syntax *ast.OptionalChain", "%[2]s?"}}},
		{name: "spread", b: "%[1]s %[2]s = []; [...%[2]s];", want: []nsWant{{"b", "unsupported syntax *ast.SpreadElement", "%[2]s]"}}},
		{name: "labelled statement", b: "%[3]s: while (false) {}", want: []nsWant{{"b", "unsupported syntax *ast.LabelledStatement", "%[3]s:"}}},
		{name: "with", b: "with ({}) { %[3]s; }", want: []nsWant{{"b", "unsupported syntax *ast.WithStatement", "with"}}},
		{name: "arrow function", b: "%[1]s %[2]s = () => 1; %[2]s();", want: []nsWant{{"b", "unsupported syntax *ast.ArrowFunctionLiteral", "()"}}},
		{name: "shorthand property", b: "%[1]s %[3]s = 1; ({ %[3]s });", want: []nsWant{{"b", "unsupported syntax *ast.PropertyShort", "%[3]s })"}}},
	} {
		for _, names := range [][2]string{{"shared", "spare"}, {"holder", "extra"}} {
			for _, kind := range []string{"var", "let", "const"} {
				if tc.varOnly && kind != "var" {
					continue
				}
				t.Run(fmt.Sprintf("%s/%s/%s", tc.name, kind, names[0]), func(t *testing.T) {
					f := strings.NewReplacer("%[1]s", kind, "%[2]s", names[0], "%[3]s", names[1]).Replace
					src := map[string]string{"a": f(tc.a), "b": f(tc.b)}
					got := deadScriptCode([]scriptFile{{"a.js", src["a"]}, {"b.js", src["b"]}})
					if len(got) != len(tc.want) {
						t.Fatalf("got %d messages %q, want %d", len(got), got, len(tc.want))
					}
					for _, w := range tc.want {
						at := strings.Index(src[w.file], f(w.at))
						if at < 0 {
							t.Fatalf("marker %q not in %s.js source %q", f(w.at), w.file, src[w.file])
						}
						prefix := fmt.Sprintf("%s.js: %s", w.file, f(w.msg))
						pos := fmt.Sprintf("%s.js:1:%d", w.file, at+1)
						if !containsMsg(got, prefix, pos) {
							t.Errorf("no message %q ... %s in %q", prefix, pos, got)
						}
					}
				})
			}
		}
	}
}

// containsMsg reports a message starting with prefix and ending at pos, a
// position being the last thing every message names.
func containsMsg(got []string, prefix, pos string) bool {
	for _, m := range got {
		if strings.HasPrefix(m, prefix) && (strings.HasSuffix(m, " "+pos) || strings.HasSuffix(m, " "+pos+")")) {
			return true
		}
	}
	return false
}
