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
//     as a literal bracket key;
//   - a name no binding of its own script declares, unless it is one of
//     scriptGlobals: classic scripts share one top level, so a name another
//     script binds (an alias among them) cannot be followed, and no top-level
//     binding may take a scriptGlobals name;
//   - the global document anywhere but the object of a dot;
//   - a bracket key that is not a literal, unless its object is rooted at a
//     local binding that is not an alias; a key built only of literals
//     ('default' + 'View') fails on any object.
var (
	windowMembers  = []string{namespaceName, "LightPartyMarks", "addEventListener"}
	guardedGlobals = []string{namespaceName, "eval", "Function", "globalThis", "self", "top", "parent", "frames"}
	escapeProps    = []string{"defaultView", "constructor", "__proto__", "ownerDocument", "view", "contentWindow",
		"contentDocument", "opener", "getRootNode", "frameElement"}
	reservedNames = []string{"window", namespaceName}
	scriptGlobals = []string{"window", "document", "Math", "JSON", "Object", "Array", "Number", "String", "Set",
		"isFinite", "parseInt", "setTimeout", "clearTimeout", "fetch", "AbortController"}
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
// guarded global or an escape route, and records a key that is not a literal,
// whose object resolve must find rooted at a local binding.
func (w *scopeWalk) guardBracket(n *ast.BracketExpression) {
	m := n.Member
	var name string
	switch k := m.(type) {
	case *ast.StringLiteral:
		name = k.Value.String()
	case *ast.NumberLiteral:
		return
	case *ast.TemplateLiteral:
		if len(k.Expressions) > 0 || len(k.Elements) != 1 {
			w.computed = append(w.computed, bracketUse{n, w.scope})
			return
		}
		name = k.Elements[0].Parsed.String()
	default:
		w.computed = append(w.computed, bracketUse{n, w.scope})
		return
	}
	if slices.Contains(guardedGlobals, name) || slices.Contains(escapeProps, name) || slices.Contains(reservedNames, name) {
		w.errorf(m, "bracket key %s", name)
	}
}

// bracketUse is one bracket access whose key is not a literal.
type bracketUse struct {
	node  *ast.BracketExpression
	scope *jsScope
}

// constKey reports a key built only of literals ('default' + 'View'), which
// names a fixed member the literal-key guard would have to read.
func constKey(e ast.Expression) bool {
	switch k := e.(type) {
	case *ast.StringLiteral, *ast.NumberLiteral, *ast.BooleanLiteral, *ast.NullLiteral:
		return true
	case *ast.TemplateLiteral:
		return k.Tag == nil && !slices.ContainsFunc(k.Expressions, func(x ast.Expression) bool { return !constKey(x) })
	case *ast.BinaryExpression:
		return constKey(k.Left) && constKey(k.Right)
	case *ast.UnaryExpression:
		return constKey(k.Operand)
	case *ast.ConditionalExpression:
		return constKey(k.Test) && constKey(k.Consequent) && constKey(k.Alternate)
	}
	return false
}

// localRoot reports whether e is a chain of member accesses rooted at a
// binding of this script that is not an alias of the namespace.
func localRoot(e ast.Expression, s *jsScope) bool {
	for {
		switch n := e.(type) {
		case *ast.DotExpression:
			e = n.Left
		case *ast.BracketExpression:
			e = n.Left
		case *ast.Identifier:
			b := s.lookup(n.Name.String())
			return b != nil && !b.nsAlias
		default:
			return false
		}
	}
}

// guardComputed fails each computed key built of literals, and each whose
// object is not rooted at a local non-alias binding: window, document, a
// guarded global, the namespace, an alias, a call's result or another script's
// name.
func (w *scopeWalk) guardComputed() {
	for _, c := range w.computed {
		switch {
		case constKey(c.node.Member):
			w.errorf(c.node.Member, "computed key built only of literals")
		case !localRoot(c.node.Left, c.scope):
			w.errorf(c.node.Member, "computed key on something other than a local binding")
		}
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
		case b == nil && name == "document":
			if u.ctx != ctxDotLeft {
				w.errorf(u.id, "global document used outside a dotted access")
			}
		case b == nil && !slices.Contains(scriptGlobals, name):
			w.errorf(u.id, "unresolved name %s (classic scripts share one top level)", name)
		case b == nil:
		case b.nsAlias && u.ctx == ctxTarget:
			w.errorf(u.id, "write to alias %s", name)
		case b.nsAlias && u.ctx == ctxValue:
			w.errorf(u.id, "alias %s used as a value", name)
		case u.ctx != ctxTarget && !u.scope.within(b): // a function calling itself is not a use
			b.uses++
		}
	}
	facts := scriptFacts{path: w.path, funcs: w.funcs, published: w.published, members: map[string]bool{}, top: w.top}
	w.guardComputed()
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
