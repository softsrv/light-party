package handlers_test

import (
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"sort"
	"testing"

	"github.com/softsrv/light-party/web"
)

// deadScriptCode returns one message per piece of dead code in the scripts and
// one per form the walk cannot resolve. Dead code here is a declared function
// its own file never refers to in code, or a member published on
// window.LightPartyEditor that no other script reads; unused vars, unused
// function expressions and functions only another dead function calls are out
// of its scope. Names in comments and strings are not in the syntax tree, so
// they never count.
func deadScriptCode(scripts []scriptFile) []string {
	var out []string
	var all []scriptFacts
	firstTop := map[string]string{} // a top-level name to the script that bound it first
	for _, s := range scripts {
		facts, errs := analyzeScript(s)
		out = append(out, errs...)
		all = append(all, facts)
		// Classic scripts share one top level: a name a later script binds
		// again is the earlier script's binding (a bare `var x;` keeps its
		// value), which a walk of each file alone cannot follow.
		for _, name := range slices.Sorted(maps.Keys(facts.top)) {
			if first, ok := firstTop[name]; ok {
				out = append(out, fmt.Sprintf("%s: top-level %s is also bound by %s at %s", s.Path, name, first, facts.top[name].declared))
				continue
			}
			firstTop[name] = s.Path
		}
	}
	for _, f := range all {
		for _, fn := range f.funcs {
			if fn.uses == 0 {
				out = append(out, fmt.Sprintf("%s: function %s is never referenced in code (declared at %s)", f.path, fn.name, fn.declared))
			}
		}
		for _, m := range f.published {
			if !slices.ContainsFunc(all, func(g scriptFacts) bool { return g.path != f.path && g.members[m.name] }) {
				out = append(out, publishedMsg(f.path, m))
			}
		}
	}
	sort.Strings(out)
	return out
}

// Finding editor-split (promise 1.6): the editor scripts hold no dead code the
// check can resolve, and use no form it cannot. Every function a script
// declares is referred to in code elsewhere in that script, and everything it
// publishes on window.LightPartyEditor is read by a different script. Scope:
// the scripts editor.html loads, read from it. golangci-lint's unused covers Go
// only; nothing else checks JavaScript.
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
	// declarations, the real published members and the real reads of them.
	published, read := map[string]bool{}, map[string]bool{}
	var declared int
	for _, s := range scripts {
		facts, errs := analyzeScript(s)
		if len(errs) > 0 {
			t.Fatal(errs)
		}
		declared += len(facts.funcs)
		for _, m := range facts.published {
			published[m.name] = true
		}
		for name := range facts.members {
			read[name] = true
		}
	}
	for _, name := range []string{"session", "createSync"} {
		if !published[name] || !read[name] {
			t.Errorf("the walk saw %s published=%v read=%v; want both", name, published[name], read[name])
		}
	}
	if declared < 20 {
		t.Errorf("the walk found %d declared functions; want at least 20", declared)
	}
}
