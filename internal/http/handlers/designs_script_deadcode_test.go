package handlers_test

import (
	"fmt"
	"io/fs"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/dop251/goja/ast"
	"github.com/dop251/goja/parser"

	"github.com/softsrv/light-party/web"
)

// namespaceName is the object the editor scripts publish to each other on.
const namespaceName = "LightPartyEditor"

type scriptFile struct{ Path, Src string }

// scriptFacts is what one script's syntax tree says about names: the
// functions it declares, how often code (never a comment or string) refers to
// each name, and what it publishes on, and reads from, window.LightPartyEditor.
type scriptFacts struct {
	path      string
	declared  []string
	refs      map[string]int
	published []string
	members   map[string]bool // members of the namespace this script reads
}

type dotUse struct {
	left ast.Expression
	name string
	node *ast.DotExpression
}

// astWalk collects a script's facts over goja's syntax tree. goja has no
// walker, so it follows every exported field of every node by reflection: a
// node type this walk has never heard of is still reached.
type astWalk struct {
	declared []string
	refs     map[string]int
	stack    []string // names of the function declarations being read
	seen     map[any]bool
	aliases  map[string]bool // vars bound to window.LightPartyEditor
	dots     []dotUse
	targets  map[*ast.DotExpression]bool // dots that are assigned to
}

// skipFields hold hoisted copies of declarations, source text or file data,
// never code to read.
var skipFields = map[string]bool{"DeclarationList": true, "File": true, "Source": true}

func (w *astWalk) ref(name string) {
	if !slices.Contains(w.stack, name) { // a function calling itself is not a use
		w.refs[name]++
	}
}

func isNamespaceDot(e ast.Expression) bool {
	d, ok := e.(*ast.DotExpression)
	if !ok || d.Identifier.Name.String() != namespaceName {
		return false
	}
	left, ok := d.Left.(*ast.Identifier)
	return ok && left.Name.String() == "window"
}

// node handles the node types that name things; it reports whether it
// walked the node's children itself.
func (w *astWalk) node(p any) bool {
	switch n := p.(type) {
	case *ast.Identifier:
		w.ref(n.Name.String())
	case *ast.DotExpression:
		// The property after the dot is a member name, never a variable.
		w.dots = append(w.dots, dotUse{n.Left, n.Identifier.Name.String(), n})
		w.visit(reflect.ValueOf(n.Left))
	case *ast.AssignExpression:
		if d, ok := n.Left.(*ast.DotExpression); ok {
			w.targets[d] = true
		}
		return false
	case *ast.FunctionDeclaration:
		name := n.Function.Name.Name.String()
		w.declared = append(w.declared, name)
		w.stack = append(w.stack, name)
		w.visit(reflect.ValueOf(n.Function.ParameterList))
		w.visit(reflect.ValueOf(n.Function.Body))
		w.stack = w.stack[:len(w.stack)-1]
	case *ast.FunctionLiteral: // a function expression's own name is a declaration, not a use
		w.visit(reflect.ValueOf(n.ParameterList))
		w.visit(reflect.ValueOf(n.Body))
	case *ast.Binding: // a bound name is a declaration, not a use
		if id, ok := n.Target.(*ast.Identifier); ok {
			if isNamespaceDot(n.Initializer) {
				w.aliases[id.Name.String()] = true
			}
		} else {
			w.visit(reflect.ValueOf(n.Target))
		}
		w.visit(reflect.ValueOf(n.Initializer))
	case *ast.CatchStatement:
		if _, ok := n.Parameter.(*ast.Identifier); !ok {
			w.visit(reflect.ValueOf(n.Parameter))
		}
		w.visit(reflect.ValueOf(n.Body))
	case *ast.PropertyKeyed: // `{key: value}`: the key is a name, not a variable
		if _, bare := n.Key.(*ast.Identifier); !bare || n.Computed {
			w.visit(reflect.ValueOf(n.Key))
		}
		w.visit(reflect.ValueOf(n.Value))
	case *ast.LabelledStatement:
		w.visit(reflect.ValueOf(n.Statement))
	case *ast.BranchStatement, *ast.MetaProperty:
	default:
		return false
	}
	return true
}

func (w *astWalk) visit(v reflect.Value) {
	switch v.Kind() {
	case reflect.Interface:
		if !v.IsNil() {
			w.visit(v.Elem())
		}
	case reflect.Pointer:
		if v.IsNil() || w.seen[v.Interface()] {
			return
		}
		w.seen[v.Interface()] = true
		if !w.node(v.Interface()) {
			w.visit(v.Elem())
		}
	case reflect.Struct:
		if id, ok := v.Interface().(ast.Identifier); ok { // a shorthand property `{name}`
			w.ref(id.Name.String())
			return
		}
		for i := range v.NumField() {
			if f := v.Type().Field(i); f.IsExported() && !skipFields[f.Name] {
				w.visit(v.Field(i))
			}
		}
	case reflect.Slice:
		for i := range v.Len() {
			w.visit(v.Index(i))
		}
	}
}

// analyzeScript parses one script and reads its facts.
func analyzeScript(f scriptFile) (scriptFacts, error) {
	prog, err := parser.ParseFile(nil, f.Path, f.Src, 0)
	if err != nil {
		return scriptFacts{}, fmt.Errorf("%s does not parse: %w", f.Path, err)
	}
	w := &astWalk{refs: map[string]int{}, seen: map[any]bool{}, aliases: map[string]bool{}, targets: map[*ast.DotExpression]bool{}}
	w.visit(reflect.ValueOf(prog))
	facts := scriptFacts{path: f.Path, declared: w.declared, refs: w.refs, members: map[string]bool{}}
	for _, d := range w.dots {
		id, isAlias := d.left.(*ast.Identifier)
		if !isNamespaceDot(d.left) && !(isAlias && w.aliases[id.Name.String()]) {
			continue
		}
		if w.targets[d.node] {
			facts.published = append(facts.published, d.name)
		} else {
			facts.members[d.name] = true
		}
	}
	return facts, nil
}

// deadScriptCode returns one message per piece of dead code in the scripts: a
// function its own file never refers to in code, or a member published on
// window.LightPartyEditor that no other script reads. Names in comments and
// strings are not in the syntax tree, so they never count.
func deadScriptCode(scripts []scriptFile) []string {
	var out []string
	var all []scriptFacts
	for _, s := range scripts {
		facts, err := analyzeScript(s)
		if err != nil {
			out = append(out, err.Error())
			continue
		}
		all = append(all, facts)
	}
	for _, f := range all {
		for _, name := range f.declared {
			if f.refs[name] == 0 {
				out = append(out, fmt.Sprintf("%s: function %s is never referenced in code", f.path, name))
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
		facts, err := analyzeScript(s)
		if err != nil {
			t.Fatal(err)
		}
		declared += len(facts.declared)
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
