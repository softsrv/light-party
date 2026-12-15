package handlers_test

import (
	"fmt"

	"github.com/dop251/goja/ast"
	"github.com/dop251/goja/file"
	"github.com/dop251/goja/parser"
	"github.com/dop251/goja/token"
)

// namespaceName is the object the editor scripts publish to each other on.
const namespaceName = "LightPartyEditor"

type scriptFile struct{ Path, Src string }

// jsBinding is one name a script binds: a function declaration, a var, a
// let/const, a parameter, a catch parameter or a function expression's name.
type jsBinding struct {
	name     string
	isFunc   bool // a function declaration, the only kind checked for use
	nsAlias  bool // a var bound to window.LightPartyEditor
	uses     int
	declared file.Position
}

// jsScope is one lexical scope. A function scope takes the script's var and
// parameter bindings; a block scope takes let, const and function declarations.
type jsScope struct {
	parent *jsScope
	fn     bool
	owner  *jsBinding // the function declaration whose body this is
	names  map[string]*jsBinding
}

func (s *jsScope) lookup(name string) *jsBinding {
	for ; s != nil; s = s.parent {
		if b, ok := s.names[name]; ok {
			return b
		}
	}
	return nil
}

// within reports whether s is inside the body of b's own function.
func (s *jsScope) within(b *jsBinding) bool {
	for ; s != nil; s = s.parent {
		if s.owner == b {
			return true
		}
	}
	return false
}

type dotUse struct {
	node   *ast.DotExpression
	target bool // assigned to, so a publish
}

// scopeWalk reads one script's syntax tree. It handles only the syntax the
// editor scripts use; any other node is an error naming its type and place, so
// a form the walk cannot resolve can never pass unread.
type scopeWalk struct {
	prog      *ast.Program
	path      string
	scope     *jsScope
	uses      map[*ast.Identifier]*jsScope // every identifier read in code, with its scope
	dots      []dotUse
	funcs     []*jsBinding
	published []string
	errs      []string
}

// scriptFacts is what one script's resolved syntax tree says: the functions it
// declares and their uses, what it publishes on window.LightPartyEditor, and
// the members of it the script reads.
type scriptFacts struct {
	path      string
	funcs     []*jsBinding
	published []string
	members   map[string]bool
}

func (w *scopeWalk) pos(n ast.Node) file.Position {
	return w.prog.File.Position(int(n.Idx0()) - w.prog.File.Base())
}

func (w *scopeWalk) unsupported(n ast.Node) {
	w.errs = append(w.errs, fmt.Sprintf("%s: unsupported syntax %T at %s", w.path, n, w.pos(n)))
}

func (w *scopeWalk) push(fn bool, owner *jsBinding) {
	w.scope = &jsScope{parent: w.scope, fn: fn, owner: owner, names: map[string]*jsBinding{}}
}

func (w *scopeWalk) pop() { w.scope = w.scope.parent }

func (w *scopeWalk) declare(s *jsScope, id *ast.Identifier) *jsBinding {
	b := &jsBinding{name: id.Name.String(), declared: w.pos(id)}
	s.names[b.name] = b
	return b
}

// bind declares a var (in the nearest function scope) or a let/const (here).
func (w *scopeWalk) bind(list []*ast.Binding, isVar bool) {
	s := w.scope
	for isVar && !s.fn {
		s = s.parent
	}
	for _, b := range list {
		id, ok := b.Target.(*ast.Identifier)
		if !ok {
			w.unsupported(b.Target)
			continue
		}
		decl := w.declare(s, id)
		decl.nsAlias = w.isNamespaceDot(b.Initializer)
		w.expr(b.Initializer)
	}
}

// isNamespaceDot reports `window.LightPartyEditor`, with window the global.
func (w *scopeWalk) isNamespaceDot(e ast.Expression) bool {
	d, ok := e.(*ast.DotExpression)
	if !ok || d.Identifier.Name.String() != namespaceName {
		return false
	}
	left, ok := d.Left.(*ast.Identifier)
	return ok && left.Name.String() == "window" && w.scope.lookup("window") == nil
}

// function walks a function's parameters and body in a new function scope.
func (w *scopeWalk) function(f *ast.FunctionLiteral, owner *jsBinding) {
	w.push(true, owner)
	defer w.pop()
	if owner == nil && f.Name != nil { // a function expression's own name
		w.declare(w.scope, f.Name)
	}
	if f.ParameterList.Rest != nil {
		w.unsupported(f.ParameterList.Rest)
	}
	for _, p := range f.ParameterList.List {
		id, ok := p.Target.(*ast.Identifier)
		if !ok || p.Initializer != nil {
			w.unsupported(p)
			continue
		}
		w.declare(w.scope, id)
	}
	w.stmts(f.Body.List)
}

func (w *scopeWalk) block(list []ast.Statement) {
	w.push(false, nil)
	defer w.pop()
	w.stmts(list)
}

func (w *scopeWalk) stmts(list []ast.Statement) {
	for _, s := range list { // function declarations are hoisted to their scope
		if fd, ok := s.(*ast.FunctionDeclaration); ok {
			b := w.declare(w.scope, fd.Function.Name)
			b.isFunc = true
			w.funcs = append(w.funcs, b)
		}
	}
	for _, s := range list {
		w.stmt(s)
	}
}

func (w *scopeWalk) stmt(s ast.Statement) {
	switch n := s.(type) {
	case nil, *ast.EmptyStatement:
	case *ast.FunctionDeclaration:
		w.function(n.Function, w.scope.names[n.Function.Name.Name.String()])
	case *ast.BlockStatement:
		w.block(n.List)
	case *ast.ExpressionStatement:
		w.expr(n.Expression)
	case *ast.VariableStatement:
		w.bind(n.List, true)
	case *ast.LexicalDeclaration:
		w.bind(n.List, false)
	case *ast.IfStatement:
		w.expr(n.Test)
		w.stmt(n.Consequent)
		w.stmt(n.Alternate)
	case *ast.ReturnStatement:
		w.expr(n.Argument)
	case *ast.ThrowStatement:
		w.expr(n.Argument)
	case *ast.WhileStatement:
		w.expr(n.Test)
		w.stmt(n.Body)
	case *ast.ForStatement:
		w.push(false, nil)
		switch init := n.Initializer.(type) {
		case nil:
		case *ast.ForLoopInitializerVarDeclList:
			w.bind(init.List, true)
		case *ast.ForLoopInitializerExpression:
			w.expr(init.Expression)
		default:
			w.unsupported(init)
		}
		w.expr(n.Test)
		w.expr(n.Update)
		w.stmt(n.Body)
		w.pop()
	case *ast.TryStatement:
		w.block(n.Body.List)
		if n.Catch != nil {
			w.push(false, nil)
			if id, ok := n.Catch.Parameter.(*ast.Identifier); ok {
				w.declare(w.scope, id)
			} else if n.Catch.Parameter != nil {
				w.unsupported(n.Catch.Parameter)
			}
			w.block(n.Catch.Body.List)
			w.pop()
		}
		if n.Finally != nil {
			w.block(n.Finally.List)
		}
	default:
		w.unsupported(s)
	}
}

func (w *scopeWalk) exprs(list []ast.Expression) {
	for _, e := range list {
		w.expr(e)
	}
}

func (w *scopeWalk) expr(e ast.Expression) {
	switch n := e.(type) {
	case nil, *ast.StringLiteral, *ast.NumberLiteral, *ast.BooleanLiteral, *ast.NullLiteral, *ast.ThisExpression, *ast.RegExpLiteral:
	case *ast.TemplateLiteral:
		if n.Tag != nil {
			w.unsupported(n.Tag)
		}
		w.exprs(n.Expressions)
	case *ast.Identifier:
		w.uses[n] = w.scope
	case *ast.DotExpression: // the name after the dot is a member, never a variable
		w.dots = append(w.dots, dotUse{node: n})
		w.expr(n.Left)
	case *ast.BracketExpression:
		w.expr(n.Left)
		w.expr(n.Member)
	case *ast.CallExpression:
		w.expr(n.Callee)
		w.exprs(n.ArgumentList)
	case *ast.NewExpression:
		w.expr(n.Callee)
		w.exprs(n.ArgumentList)
	case *ast.AssignExpression:
		if d, ok := n.Left.(*ast.DotExpression); ok {
			w.dots = append(w.dots, dotUse{node: d, target: true})
			w.expr(d.Left)
		} else {
			w.expr(n.Left)
		}
		if n.Operator == token.ASSIGN && w.isNamespaceDot(n.Left) {
			w.publishKeys(n.Right)
		}
		w.expr(n.Right)
	case *ast.BinaryExpression:
		w.expr(n.Left)
		w.expr(n.Right)
	case *ast.UnaryExpression:
		w.expr(n.Operand)
	case *ast.ConditionalExpression:
		w.expr(n.Test)
		w.expr(n.Consequent)
		w.expr(n.Alternate)
	case *ast.SequenceExpression:
		w.exprs(n.Sequence)
	case *ast.AwaitExpression:
		w.expr(n.Argument)
	case *ast.ArrayLiteral:
		w.exprs(n.Value)
	case *ast.ObjectLiteral:
		for _, p := range n.Value {
			k, ok := p.(*ast.PropertyKeyed)
			if !ok || k.Computed || k.Kind != ast.PropertyKindValue {
				w.unsupported(p)
				continue
			}
			w.expr(k.Value) // the key is a member name, never a variable
		}
	case *ast.FunctionLiteral:
		w.function(n, nil)
	default:
		w.unsupported(e)
	}
}

// publishKeys records every key of an object literal assigned to
// window.LightPartyEditor, directly or as an operand of ||.
func (w *scopeWalk) publishKeys(e ast.Expression) {
	switch n := e.(type) {
	case *ast.ObjectLiteral:
		for _, p := range n.Value {
			if k, ok := p.(*ast.PropertyKeyed); ok && !k.Computed {
				if key, ok := k.Key.(*ast.StringLiteral); ok {
					w.published = append(w.published, key.Value.String())
				}
			}
		}
	case *ast.BinaryExpression:
		if n.Operator == token.LOGICAL_OR {
			w.publishKeys(n.Left)
			w.publishKeys(n.Right)
		}
	}
}

// nsMember reports whether a dot's left side is window.LightPartyEditor, or a
// name whose own binding is an alias of it.
func (w *scopeWalk) nsMember(left ast.Expression, at *jsScope) bool {
	if id, ok := left.(*ast.Identifier); ok {
		b := at.lookup(id.Name.String())
		return b != nil && b.nsAlias
	}
	d, ok := left.(*ast.DotExpression)
	if !ok || d.Identifier.Name.String() != namespaceName {
		return false
	}
	win, ok := d.Left.(*ast.Identifier)
	return ok && win.Name.String() == "window" && w.uses[win] != nil && w.uses[win].lookup("window") == nil
}

// analyzeScript parses one script, resolves each identifier to its nearest
// lexical binding and credits only that binding.
func analyzeScript(f scriptFile) (scriptFacts, []string) {
	prog, err := parser.ParseFile(nil, f.Path, f.Src, 0)
	if err != nil {
		return scriptFacts{}, []string{fmt.Sprintf("%s does not parse: %v", f.Path, err)}
	}
	w := &scopeWalk{prog: prog, path: f.Path, uses: map[*ast.Identifier]*jsScope{}}
	w.push(true, nil)
	w.stmts(prog.Body)
	for id, at := range w.uses {
		if b := at.lookup(id.Name.String()); b != nil && !at.within(b) { // a function calling itself is not a use
			b.uses++
		}
	}
	facts := scriptFacts{path: f.Path, funcs: w.funcs, published: w.published, members: map[string]bool{}}
	for _, d := range w.dots {
		at := w.uses[leftmost(d.node)]
		if at == nil || !w.nsMember(d.node.Left, at) {
			continue
		}
		if d.target {
			facts.published = append(facts.published, d.node.Identifier.Name.String())
		} else {
			facts.members[d.node.Identifier.Name.String()] = true
		}
	}
	return facts, w.errs
}

// leftmost is the identifier a dot chain starts from, whose scope is the dot's.
func leftmost(e ast.Expression) *ast.Identifier {
	for {
		switch n := e.(type) {
		case *ast.DotExpression:
			e = n.Left
		case *ast.Identifier:
			return n
		default:
			return nil
		}
	}
}
