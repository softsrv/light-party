package handlers_test

import (
	"fmt"
	"slices"

	"github.com/dop251/goja/ast"
	"github.com/dop251/goja/token"
)

// namespaceName is the object the editor scripts publish to each other on.
const namespaceName = "LightPartyEditor"

// The namespace is reached only as window.LightPartyEditor or through an alias
// bound from it. Everything below that could reach it another way fails:
//   - a binding named window or LightPartyEditor (a top-level var of a classic
//     script is itself a property of window);
//   - the global window anywhere but the object of one of windowMembers;
//   - the bare global LightPartyEditor, the same object as
//     window.LightPartyEditor in a browser, in any position;
//   - a guarded global, which is window again or runs code the walk cannot see;
//   - escapeProps as a dotted member or a literal key, and any of these names
//     as a literal bracket key.
//
// An arbitrary computed key on another object (document[k]) cannot be
// followed statically; only the named routes are closed.
var (
	windowMembers  = []string{namespaceName, "LightPartyMarks", "addEventListener"}
	guardedGlobals = []string{namespaceName, "eval", "Function", "globalThis", "self", "top", "parent", "frames"}
	escapeProps    = []string{"defaultView", "constructor", "__proto__"}
	reservedNames  = []string{"window", namespaceName}
)

// nsWindow returns the window identifier of `window.LightPartyEditor`, or nil
// when e is not that shape. No binding may be named window, so it is the global.
func nsWindow(e ast.Expression) *ast.Identifier {
	d, ok := e.(*ast.DotExpression)
	if !ok || d.Identifier.Name.String() != namespaceName {
		return nil
	}
	if win, ok := d.Left.(*ast.Identifier); ok && win.Name.String() == "window" {
		return win
	}
	return nil
}

func (w *scopeWalk) guardBinding(id *ast.Identifier) {
	if name := id.Name.String(); slices.Contains(reservedNames, name) {
		w.errorf(id, "binding named %s", name)
	}
}

func (w *scopeWalk) guardProperty(d *ast.DotExpression) {
	name := d.Identifier.Name.String()
	switch {
	case slices.Contains(escapeProps, name):
		w.errorf(d, "escape route .%s", name)
	case name == namespaceName && nsWindow(d) == nil:
		w.errorf(d, "%s reached through something other than window", namespaceName)
	}
}

func (w *scopeWalk) guardKey(key *ast.StringLiteral) {
	if name := key.Value.String(); slices.Contains(escapeProps, name) {
		w.errorf(key, "escape route key %s", name)
	}
}

// guardBracket fails a literal bracket key naming the namespace, window, a
// guarded global or an escape route.
func (w *scopeWalk) guardBracket(m ast.Expression) {
	var name string
	switch k := m.(type) {
	case *ast.StringLiteral:
		name = k.Value.String()
	case *ast.TemplateLiteral:
		if len(k.Expressions) > 0 || len(k.Elements) != 1 {
			return
		}
		name = k.Elements[0].Parsed.String()
	default:
		return
	}
	if slices.Contains(guardedGlobals, name) || slices.Contains(escapeProps, name) || slices.Contains(reservedNames, name) {
		w.errorf(m, "bracket key %s", name)
	}
}

// publishIdiom accepts the only whole-namespace writes: `window.LightPartyEditor
// = {plain literal}` and `window.LightPartyEditor = window.LightPartyEditor ||
// {plain literal}`, whose keys are published. Any other write fails.
func (w *scopeWalk) publishIdiom(n *ast.AssignExpression) {
	right := n.Right
	if or, ok := right.(*ast.BinaryExpression); ok && or.Operator == token.LOGICAL_OR {
		if win := nsWindow(or.Left); win != nil {
			w.use(win, ctxDotLeft, namespaceName)
			right = or.Right
		}
	}
	if lit, ok := right.(*ast.ObjectLiteral); ok && n.Operator == token.ASSIGN {
		w.object(lit, true)
		return
	}
	w.errorf(n, "unresolved write to the namespace")
	w.expr(n.Right)
}

// resolve credits each identifier to its nearest binding, fails every use the
// walk cannot follow, and turns dotted accesses on the namespace into reads
// and publications.
func (w *scopeWalk) resolve() scriptFacts {
	written := map[*jsBinding]bool{}
	for _, u := range w.ids {
		if b := u.scope.lookup(u.id.Name.String()); b != nil && b.nsAlias && u.ctx == ctxTarget {
			written[b] = true
		}
	}
	for _, u := range w.ids {
		name := u.id.Name.String()
		b := u.scope.lookup(name)
		switch {
		case b == nil && name == "window":
			if u.ctx != ctxDotLeft || !slices.Contains(windowMembers, u.prop) {
				w.errorf(u.id, "global window used outside window.%v", windowMembers)
			}
		case b == nil && slices.Contains(guardedGlobals, name):
			w.errorf(u.id, "guarded global %s", name)
		case b == nil:
		case b.nsAlias && u.ctx == ctxTarget:
			w.errorf(u.id, "write to alias %s", name)
		case b.nsAlias && u.ctx == ctxValue:
			w.errorf(u.id, "alias %s used as a value", name)
		case u.ctx != ctxTarget && !u.scope.within(b): // a function calling itself is not a use
			b.uses++
		}
	}
	facts := scriptFacts{path: w.path, funcs: w.funcs, published: w.published, members: map[string]bool{}}
	for _, d := range w.dots {
		if !w.onNamespace(d, written) {
			continue
		}
		name := d.node.Identifier.Name.String()
		switch d.write {
		case 0:
			facts.members[name] = true
		case token.ASSIGN:
			facts.published = append(facts.published, pubMember{name, w.pos(d.node)})
		default:
			w.errorf(d.node, "compound write to namespace member %s", name)
		}
	}
	return facts
}

// onNamespace reports whether a dot's object is window.LightPartyEditor or an
// alias of it that nothing writes.
func (w *scopeWalk) onNamespace(d dotUse, written map[*jsBinding]bool) bool {
	if nsWindow(d.node.Left) != nil {
		return true
	}
	id, ok := d.node.Left.(*ast.Identifier)
	if !ok {
		return false
	}
	b := d.scope.lookup(id.Name.String())
	return b != nil && b.nsAlias && !written[b]
}

// publishedMsg is the message for a member no other script reads.
func publishedMsg(path string, m pubMember) string {
	return fmt.Sprintf("%s: %s.%s is published but no other script uses it (published at %s)", path, namespaceName, m.name, m.at)
}
