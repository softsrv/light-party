package handlers_test

import (
	"fmt"
	"slices"

	"github.com/dop251/goja/ast"
	"github.com/dop251/goja/file"
	"github.com/dop251/goja/parser"
	"github.com/dop251/goja/token"
)

type scriptFile struct{ Path, Src string }

// jsBinding is one name a script binds: a function declaration, a var, a
// let/const, a parameter, a catch parameter or a function expression's name.
type jsBinding struct {
	name     string
	fn       bool // a function declaration, the only kind checked for use
	nsAlias  bool // bound to window.LightPartyEditor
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

// useCtx is the position an identifier occurs in. Only ctxDotLeft and ctxNot
// may hold an alias of the namespace; every other position fails on one.
type useCtx int

const (
	ctxValue   useCtx = iota // read as a value: passed, returned, compared, called
	ctxDotLeft               // the object of a dotted member access
	ctxNot                   // the operand of !
	ctxTarget                // assigned, incremented or decremented
)

// idUse is one identifier occurrence in code, resolved after the whole script
// is walked, so a write anywhere in the script counts against its binding.
type idUse struct {
	id    *ast.Identifier
	scope *jsScope
	ctx   useCtx
	prop  string // with ctxDotLeft, the member name after the dot
}

// dotUse is one dotted member access; write is 0 for a read, else the
// operator that writes it (=, +=, ++, --, ...).
type dotUse struct {
	node  *ast.DotExpression
	scope *jsScope
	write token.Token
}

// pubMember is one member published on window.LightPartyEditor.
type pubMember struct {
	name string
	at   file.Position
}

// scopeWalk reads one script's syntax tree. It handles only the syntax the
// editor scripts use; any other node is an error naming its type and place, so
// a form the walk cannot resolve can never pass unread.
type scopeWalk struct {
	prog      *ast.Program
	path      string
	scope     *jsScope
	ids       []idUse
	dots      []dotUse
	computed  []bracketUse
	top       map[string]*jsBinding
	funcs     []*jsBinding
	published []pubMember
	errs      []string
}

// scriptFacts is what one script's resolved syntax tree says: the functions it
// declares and their uses, what it publishes on window.LightPartyEditor, and
// the members of it the script reads.
type scriptFacts struct {
	path      string
	funcs     []*jsBinding
	published []pubMember
	members   map[string]bool
	top       map[string]*jsBinding // the script's top-level bindings, shared with every script
}

func (w *scopeWalk) pos(n ast.Node) file.Position {
	return w.prog.File.Position(int(n.Idx0()) - w.prog.File.Base())
}

// errorf records a failure in the form `<path>: <message> at <path>:<line>:<col>`.
func (w *scopeWalk) errorf(n ast.Node, format string, args ...any) {
	w.errs = append(w.errs, fmt.Sprintf("%s: %s at %s", w.path, fmt.Sprintf(format, args...), w.pos(n)))
}

func (w *scopeWalk) unsupported(n ast.Node) { w.errorf(n, "unsupported syntax %T", n) }

func (w *scopeWalk) use(id *ast.Identifier, ctx useCtx, prop string) {
	w.ids = append(w.ids, idUse{id: id, scope: w.scope, ctx: ctx, prop: prop})
}

func (w *scopeWalk) push(fn bool, owner *jsBinding) {
	w.scope = &jsScope{parent: w.scope, fn: fn, owner: owner, names: map[string]*jsBinding{}}
}

func (w *scopeWalk) pop() { w.scope = w.scope.parent }

// declare binds id in s. A repeat of a plain var or parameter is the same
// binding, as in JavaScript; a repeat involving a function declaration or a
// namespace alias fails, since either would change what a use resolves to.
func (w *scopeWalk) declare(s *jsScope, id *ast.Identifier, fn, alias bool) *jsBinding {
	name := id.Name.String()
	w.guardBinding(id)
	if s.parent == nil && slices.Contains(scriptGlobals, name) && !slices.Contains(reservedNames, name) { // would rebind it for every later script
		w.errorf(id, "top-level binding of the global %s", name)
	}
	if b, ok := s.names[name]; ok {
		if b.fn || b.nsAlias || fn || alias {
			w.errorf(id, "redeclared %s", name)
		}
		return b
	}
	b := &jsBinding{name: name, fn: fn, nsAlias: alias, declared: w.pos(id)}
	s.names[name] = b
	return b
}

// bind declares a var (in the nearest function scope) or a let/const (here).
// A binding initialised with window.LightPartyEditor is an alias of it.
func (w *scopeWalk) bind(list []*ast.Binding, isVar bool) {
	s := w.scope
	for isVar && !s.fn {
		s = s.parent
	}
	for _, b := range list {
		id, ok := b.Target.(*ast.Identifier)
		if !ok {
			w.unsupported(b.Target)
			w.expr(b.Initializer)
			continue
		}
		// A var hoists past the blocks around it, but its initializer writes
		// the nearest binding of its name: a catch parameter or a block-bound
		// name between here and the function scope would take the value.
		for in := w.scope; in != s; in = in.parent {
			if _, ok := in.names[id.Name.String()]; ok {
				w.errorf(id, "var %s redeclares a block-bound name", id.Name.String())
			}
		}
		if win := nsWindow(b.Initializer); win != nil {
			w.declare(s, id, false, true)
			w.use(win, ctxDotLeft, namespaceName)
			continue
		}
		w.declare(s, id, false, false)
		w.expr(b.Initializer)
	}
}

// function walks a function's parameters and body in a new function scope.
func (w *scopeWalk) function(f *ast.FunctionLiteral, owner *jsBinding) {
	w.push(true, owner)
	defer w.pop()
	if owner == nil && f.Name != nil { // a function expression's own name
		w.declare(w.scope, f.Name, false, false)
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
		w.declare(w.scope, id, false, false)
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
			if b := w.declare(w.scope, fd.Function.Name, true, false); !slices.Contains(w.funcs, b) {
				w.funcs = append(w.funcs, b)
			}
		}
	}
	for _, s := range list {
		w.stmt(s)
	}
}

func (w *scopeWalk) stmt(s ast.Statement) {
	switch n := s.(type) {
	case nil, *ast.EmptyStatement: // nil: an if without else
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
				w.declare(w.scope, id, false, false)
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

// expr walks an expression in value position.
func (w *scopeWalk) expr(e ast.Expression) {
	switch n := e.(type) {
	case nil, *ast.StringLiteral, *ast.NumberLiteral, *ast.BooleanLiteral, *ast.NullLiteral, *ast.RegExpLiteral:
	case *ast.TemplateLiteral:
		if n.Tag != nil {
			w.unsupported(n.Tag)
		}
		w.exprs(n.Expressions)
	case *ast.Identifier:
		w.use(n, ctxValue, "")
	case *ast.DotExpression:
		if nsWindow(n) != nil {
			w.errorf(n, "namespace used as a value")
			return
		}
		w.dot(n, 0)
	case *ast.BracketExpression:
		w.expr(n.Left)
		w.guardBracket(n)
		w.expr(n.Member)
	case *ast.CallExpression:
		w.expr(n.Callee)
		w.exprs(n.ArgumentList)
	case *ast.NewExpression:
		w.expr(n.Callee)
		w.exprs(n.ArgumentList)
	case *ast.AssignExpression:
		w.assign(n)
	case *ast.BinaryExpression:
		w.expr(n.Left)
		w.expr(n.Right)
	case *ast.UnaryExpression:
		w.unary(n)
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
		w.object(n, false)
	case *ast.FunctionLiteral:
		w.function(n, nil)
	default:
		w.unsupported(e)
	}
}

// dot walks a dotted member access; its object is the only expression
// position, besides !, where an alias of the namespace may stand.
func (w *scopeWalk) dot(n *ast.DotExpression, write token.Token) {
	w.guardProperty(n)
	if win := nsWindow(n.Left); win != nil {
		w.use(win, ctxDotLeft, namespaceName)
	} else if id, ok := n.Left.(*ast.Identifier); ok {
		w.use(id, ctxDotLeft, n.Identifier.Name.String())
	} else {
		w.expr(n.Left)
	}
	w.dots = append(w.dots, dotUse{node: n, scope: w.scope, write: write})
}

func (w *scopeWalk) assign(n *ast.AssignExpression) {
	switch left := n.Left.(type) {
	case *ast.Identifier:
		w.use(left, ctxTarget, "")
	case *ast.DotExpression:
		if win := nsWindow(left); win != nil {
			w.use(win, ctxDotLeft, namespaceName)
			w.publishIdiom(n)
			return
		}
		w.dot(left, n.Operator)
	default: // a bracket or a pattern: on the namespace or an alias, a value use
		w.expr(n.Left)
	}
	w.expr(n.Right)
}

func (w *scopeWalk) unary(n *ast.UnaryExpression) {
	switch n.Operator {
	case token.INCREMENT, token.DECREMENT: // the operand is written, as by an assignment
		switch op := n.Operand.(type) {
		case *ast.Identifier:
			w.use(op, ctxTarget, "")
		case *ast.DotExpression:
			if nsWindow(op) != nil {
				w.errorf(op, "unresolved write to the namespace")
				return
			}
			w.dot(op, n.Operator)
		default:
			w.expr(n.Operand)
		}
	case token.NOT: // the guard `!editorNs`
		if id, ok := n.Operand.(*ast.Identifier); ok {
			w.use(id, ctxNot, "")
		} else if win := nsWindow(n.Operand); win != nil {
			w.use(win, ctxDotLeft, namespaceName)
		} else {
			w.expr(n.Operand)
		}
	case token.DELETE:
		w.unsupported(n)
	default:
		w.expr(n.Operand)
	}
}

// object walks a plain object literal; publish records its keys as members of
// window.LightPartyEditor.
func (w *scopeWalk) object(n *ast.ObjectLiteral, publish bool) {
	for _, p := range n.Value {
		k, ok := p.(*ast.PropertyKeyed)
		if !ok || k.Computed || k.Kind != ast.PropertyKindValue {
			w.unsupported(p)
			continue
		}
		key, ok := k.Key.(*ast.StringLiteral)
		if !ok {
			w.unsupported(k.Key)
			continue
		}
		w.guardKey(key)
		if publish {
			w.published = append(w.published, pubMember{key.Value.String(), w.pos(key)})
		}
		w.expr(k.Value) // the key is a member name, never a variable
	}
}

// analyzeScript parses one script, walks it and resolves every identifier to
// its nearest lexical binding, crediting only that binding.
func analyzeScript(f scriptFile) (scriptFacts, []string) {
	prog, err := parser.ParseFile(nil, f.Path, f.Src, 0)
	if err != nil {
		return scriptFacts{}, []string{fmt.Sprintf("%s does not parse: %v", f.Path, err)}
	}
	w := &scopeWalk{prog: prog, path: f.Path}
	w.push(true, nil)
	w.top = w.scope.names
	w.stmts(prog.Body)
	facts := w.resolve()
	return facts, w.errs
}
