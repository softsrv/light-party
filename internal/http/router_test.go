package http

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yuin/goldmark"
	mdast "github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	east "github.com/yuin/goldmark/extension/ast"
	mdparser "github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"

	"github.com/softsrv/light-party/internal/http/middleware"
)

const (
	forgotRoute    = "POST /auth/forgot-password"
	middlewarePath = "github.com/softsrv/light-party/internal/http/middleware"
)

// ── Type-checked source (the Go type checker decides, never spelling) ───────

// guardFset and guardImporter are shared by every type check in this file so
// the standard library is loaded from source once per test binary.
var (
	guardFset         = token.NewFileSet()
	guardImporterOnce sync.Once
	guardImporter     types.Importer
)

// fixtureImporter resolves the import paths in srcs to in-memory packages and
// every other path through the shared source importer.
type fixtureImporter map[string]string

func (fi fixtureImporter) Import(path string) (*types.Package, error) {
	if src, ok := fi[path]; ok {
		f, err := parser.ParseFile(guardFset, path+"/fixture.go", src, 0)
		if err != nil {
			return nil, err
		}
		pkg, _, err := typeCheck(path, []*ast.File{f}, fi)
		return pkg, err
	}
	guardImporterOnce.Do(func() { guardImporter = importer.ForCompiler(guardFset, "source", nil) })
	return guardImporter.Import(path)
}

// typeCheck type-checks files as package path, recording uses, definitions,
// selections and constant values. Any type error is returned.
func typeCheck(path string, files []*ast.File, imp types.Importer) (*types.Package, *types.Info, error) {
	info := &types.Info{
		Types:      map[ast.Expr]types.TypeAndValue{},
		Defs:       map[*ast.Ident]types.Object{},
		Uses:       map[*ast.Ident]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
	}
	conf := types.Config{Importer: imp}
	pkg, err := conf.Check(path, guardFset, files, info)
	return pkg, info, err
}

// typedPackage is a type-checked package: its files and what the checker knows.
type typedPackage struct {
	files []*ast.File
	info  *types.Info
}

// checkDir parses and type-checks the non-test Go files of dir as path.
func checkDir(t *testing.T, dir, path string) typedPackage {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no Go sources in %s: %v", dir, err)
	}
	var files []*ast.File
	for _, p := range paths {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(guardFset, p, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", p, err)
		}
		files = append(files, f)
	}
	_, info, err := typeCheck(path, files, fixtureImporter{})
	if err != nil {
		t.Fatalf("type-check %s: %v", dir, err)
	}
	return typedPackage{files: files, info: info}
}

// checkSrc type-checks one fixture source as package path. deps maps import
// paths to the sources of fixture-only packages.
func checkSrc(t *testing.T, path, src string, deps map[string]string) typedPackage {
	t.Helper()
	f, err := parser.ParseFile(guardFset, path+"/x.go", src, 0)
	if err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	_, info, err := typeCheck(path, []*ast.File{f}, fixtureImporter(deps))
	if err != nil {
		t.Fatalf("type-check fixture: %v\n%s", err, src)
	}
	return typedPackage{files: []*ast.File{f}, info: info}
}

// ── Pure checks over types ──────────────────────────────────────────────────

// isNamed reports whether t (through aliases) is the named type pkg.name.
func isNamed(t types.Type, pkg, name string) bool {
	n, ok := types.Unalias(t).(*types.Named)
	if !ok {
		return false
	}
	obj := n.Obj()
	return obj.Pkg() != nil && obj.Pkg().Path() == pkg && obj.Name() == name
}

// isRequestPtr reports whether t is *net/http.Request, however spelled.
func isRequestPtr(t types.Type) bool {
	p, ok := types.Unalias(t).Underlying().(*types.Pointer)
	return ok && isNamed(p.Elem(), "net/http", "Request")
}

// isKeySig reports whether t's underlying type is func(*net/http.Request) string.
func isKeySig(t types.Type) bool {
	sig, ok := types.Unalias(t).Underlying().(*types.Signature)
	if !ok || sig.Variadic() || sig.Params().Len() != 1 || sig.Results().Len() != 1 {
		return false
	}
	if !isRequestPtr(sig.Params().At(0).Type()) {
		return false
	}
	b, ok := types.Unalias(sig.Results().At(0).Type()).Underlying().(*types.Basic)
	return ok && b.Kind() == types.String
}

// isKeyFunc reports whether a function of type t is a rate-limit key
// function: its type is a key signature, or its single result's is.
func isKeyFunc(t types.Type) bool {
	if isKeySig(t) {
		return true
	}
	sig, ok := types.Unalias(t).Underlying().(*types.Signature)
	return ok && sig.Results().Len() == 1 && isKeySig(sig.Results().At(0).Type())
}

// isEmailConst reports whether the checker gives e the constant string value
// "email" (any case), whatever constants, scopes or concatenation produce it.
func isEmailConst(info *types.Info, e ast.Expr) bool {
	tv, ok := info.Types[e]
	return ok && tv.Value != nil && tv.Value.Kind() == constant.String &&
		strings.EqualFold(constant.StringVal(tv.Value), "email")
}

// isRequestFormField reports whether e selects the Form or PostForm field of
// a net/http.Request.
func isRequestFormField(info *types.Info, e ast.Expr) bool {
	sel, ok := ast.Unparen(e).(*ast.SelectorExpr)
	if !ok {
		return false
	}
	s := info.Selections[sel]
	if s == nil || s.Kind() != types.FieldVal {
		return false
	}
	f := s.Obj()
	return f.Pkg() != nil && f.Pkg().Path() == "net/http" && (f.Name() == "Form" || f.Name() == "PostForm") &&
		isNamed(derefType(s.Recv()), "net/http", "Request")
}

func derefType(t types.Type) types.Type {
	if p, ok := types.Unalias(t).Underlying().(*types.Pointer); ok {
		return p.Elem()
	}
	return t
}

// readsFormEmail reports whether node (function literals inside it included)
// calls (*net/http.Request).FormValue or PostFormValue, or url.Values.Get on a
// Request's Form or PostForm, with a field name whose constant value is
// "email". Callees are resolved by the type checker, method expressions too.
func readsFormEmail(info *types.Info, node ast.Node) bool {
	found := false
	ast.Inspect(node, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || found {
			return !found
		}
		sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
		if !ok {
			return true
		}
		s := info.Selections[sel]
		if s == nil {
			return true
		}
		fn, ok := s.Obj().(*types.Func)
		if !ok || fn.Pkg() == nil {
			return true
		}
		args := call.Args
		recvExpr := sel.X
		switch s.Kind() {
		case types.MethodVal:
		case types.MethodExpr: // (*http.Request).FormValue(r, "email")
			if len(args) == 0 {
				return true
			}
			recvExpr, args = args[0], args[1:]
		default:
			return true
		}
		if len(args) == 0 || !isEmailConst(info, args[0]) {
			return true
		}
		recv := derefType(s.Recv())
		switch {
		case fn.Pkg().Path() == "net/http" && isNamed(recv, "net/http", "Request") &&
			(fn.Name() == "FormValue" || fn.Name() == "PostFormValue"):
			found = true
		case fn.Pkg().Path() == "net/url" && isNamed(recv, "net/url", "Values") && fn.Name() == "Get" &&
			isRequestFormField(info, recvExpr):
			found = true
		}
		return true
	})
	return found
}

// emailKeyFuncs walks a type-checked package's function declarations and
// package-level variables. Those whose type is a rate-limit key function (see
// isKeyFunc) are inspected; offenders are the inspected ones whose body reads
// the form email.
func emailKeyFuncs(p typedPackage) (inspected, offenders []string) {
	check := func(name string, obj types.Object, body ast.Node) {
		if obj == nil || body == nil || !isKeyFunc(obj.Type()) {
			return
		}
		inspected = append(inspected, name)
		if readsFormEmail(p.info, body) {
			offenders = append(offenders, name)
		}
	}
	for _, f := range p.files {
		for _, d := range f.Decls {
			switch decl := d.(type) {
			case *ast.FuncDecl:
				if decl.Body != nil {
					check(decl.Name.Name, p.info.Defs[decl.Name], decl.Body)
				}
			case *ast.GenDecl:
				if decl.Tok != token.VAR {
					continue
				}
				for _, spec := range decl.Specs {
					vs := spec.(*ast.ValueSpec)
					for i, name := range vs.Names {
						if i < len(vs.Values) {
							check(name.Name, p.info.Defs[name], vs.Values[i])
						}
					}
				}
			}
		}
	}
	return inspected, offenders
}

// isMiddlewareFunc reports whether call's callee resolves to the function
// name of package internal/http/middleware.
func isMiddlewareFunc(info *types.Info, call *ast.CallExpr, name string) bool {
	var id *ast.Ident
	switch fun := ast.Unparen(call.Fun).(type) {
	case *ast.SelectorExpr:
		id = fun.Sel
	case *ast.Ident:
		id = fun
	default:
		return false
	}
	fn, ok := info.Uses[id].(*types.Func)
	return ok && fn.Pkg() != nil && fn.Pkg().Path() == middlewarePath && fn.Name() == name &&
		fn.Type().(*types.Signature).Recv() == nil
}

// definingCall returns the call expression v is initialised with (v := call
// or var v = call) and how many other assignments to v the files hold.
func definingCall(p typedPackage, v types.Object) (def *ast.CallExpr, reassigned int) {
	for _, f := range p.files {
		ast.Inspect(f, func(n ast.Node) bool {
			switch s := n.(type) {
			case *ast.AssignStmt:
				for i, lhs := range s.Lhs {
					id, ok := lhs.(*ast.Ident)
					if !ok {
						continue
					}
					switch {
					case p.info.Defs[id] == v && len(s.Rhs) == len(s.Lhs):
						def, _ = ast.Unparen(s.Rhs[i]).(*ast.CallExpr)
					case p.info.Uses[id] == v:
						reassigned++
					}
				}
			case *ast.ValueSpec:
				for i, id := range s.Names {
					if p.info.Defs[id] == v && i < len(s.Values) {
						def, _ = ast.Unparen(s.Values[i]).(*ast.CallExpr)
					}
				}
			case *ast.UnaryExpr: // &v lets anything write v
				if id, ok := s.X.(*ast.Ident); ok && s.Op == token.AND && p.info.Uses[id] == v {
					reassigned++
				}
			}
			return true
		})
	}
	return def, reassigned
}

// limiterCall is the argument list of the NewRateLimiter call building the
// limiter registered on the forgot-password route.
type limiterCall struct {
	limit, window, key ast.Expr
}

// forgotLimiter finds, by resolved objects, the variable whose
// (*middleware.RateLimiter).Middleware wraps the handler registered on the
// forgot-password route, and the middleware.NewRateLimiter call it holds.
func forgotLimiter(p typedPackage) (limiterCall, error) {
	var limiter types.Object
	for _, f := range p.files {
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 2 {
				return true
			}
			tv := p.info.Types[call.Args[0]]
			if tv.Value == nil || tv.Value.Kind() != constant.String || constant.StringVal(tv.Value) != forgotRoute {
				return true
			}
			wrap, ok := ast.Unparen(call.Args[1]).(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := ast.Unparen(wrap.Fun).(*ast.SelectorExpr)
			if !ok {
				return true
			}
			s := p.info.Selections[sel]
			if s == nil || s.Kind() != types.MethodVal || s.Obj().Name() != "Middleware" ||
				!isNamed(derefType(s.Recv()), middlewarePath, "RateLimiter") {
				return true
			}
			if id, ok := ast.Unparen(sel.X).(*ast.Ident); ok {
				limiter = p.info.Uses[id]
			}
			return true
		})
	}
	if limiter == nil {
		return limiterCall{}, fmt.Errorf("no %q route wrapped by a RateLimiter variable's Middleware", forgotRoute)
	}
	def, reassigned := definingCall(p, limiter)
	if def == nil || !isMiddlewareFunc(p.info, def, "NewRateLimiter") || len(def.Args) != 4 {
		return limiterCall{}, fmt.Errorf("limiter %q is not built by middleware.NewRateLimiter", limiter.Name())
	}
	if reassigned > 0 {
		return limiterCall{}, fmt.Errorf("limiter %q is reassigned after it is built", limiter.Name())
	}
	return limiterCall{limit: def.Args[1], window: def.Args[2], key: def.Args[3]}, nil
}

// forgotLimiterViolations returns what is wrong with the forgot-password
// limiter in p: its limit must be its own integer literal (not the service's
// per-address 3), its window time.Hour, and its key the identifier ipKey,
// holding middleware.IPKeyFunc(...) and never reassigned.
func forgotLimiterViolations(p typedPackage) []string {
	lc, err := forgotLimiter(p)
	if err != nil {
		return []string{err.Error()}
	}
	var v []string
	if n, ok := intLit(p.info, lc.limit); !ok {
		v = append(v, "forgot-password limiter limit is not an integer literal")
	} else if n == 3 {
		v = append(v, "forgot-password limiter limit equals the service's per-address cap (3)")
	}
	if tv := p.info.Types[lc.window]; tv.Value == nil || !isNamed(tv.Type, "time", "Duration") ||
		constant.Compare(tv.Value, token.NEQ, constant.MakeInt64(int64(time.Hour))) {
		v = append(v, "forgot-password limiter window is not time.Hour")
	}
	id, ok := ast.Unparen(lc.key).(*ast.Ident)
	if !ok || id.Name != "ipKey" {
		return append(v, fmt.Sprintf("forgot-password limiter key is %s, want the ipKey variable", types.ExprString(lc.key)))
	}
	keyVar, ok := p.info.Uses[id].(*types.Var)
	if !ok {
		return append(v, "forgot-password limiter key ipKey is not a variable")
	}
	def, reassigned := definingCall(p, keyVar)
	if def == nil || !isMiddlewareFunc(p.info, def, "IPKeyFunc") {
		v = append(v, "ipKey is not initialised with middleware.IPKeyFunc(...)")
	}
	if reassigned > 0 {
		v = append(v, "ipKey is reassigned after middleware.IPKeyFunc(...)")
	}
	return v
}

// intLit returns the value of e when e is an integer literal.
func intLit(info *types.Info, e ast.Expr) (int64, bool) {
	lit, ok := ast.Unparen(e).(*ast.BasicLit)
	if !ok || lit.Kind != token.INT {
		return 0, false
	}
	return constant.Int64Val(info.Types[e].Value)
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// ── 1.3 guard ───────────────────────────────────────────────────────────────

func TestForgotPasswordLimiterNotEmailKeyed(t *testing.T) {
	t.Run("real middleware package declares no email key function", func(t *testing.T) {
		inspected, offenders := emailKeyFuncs(checkDir(t, "middleware", middlewarePath))
		// The guard must have really looked: the known key functions were reached.
		for _, want := range []string{"IPKeyFunc", "CookieRefreshTokenKeyFunc"} {
			if !contains(inspected, want) {
				t.Fatalf("guard did not inspect %s (inspected %v)", want, inspected)
			}
		}
		if contains(inspected, "RequireEmailVerified") {
			t.Fatalf("RequireEmailVerified is not a key function but was inspected: %v", inspected)
		}
		if len(offenders) > 0 {
			t.Fatalf("email-derived rate-limit key functions in middleware: %v", offenders)
		}
	})

	t.Run("real router keys the forgot-password limiter on ipKey", func(t *testing.T) {
		if v := forgotLimiterViolations(checkDir(t, ".", "github.com/softsrv/light-party/internal/http")); len(v) > 0 {
			t.Fatalf("forgot-password limiter: %v", v)
		}
	})

	t.Run("detector flags a re-added email key function", func(t *testing.T) {
		cases := map[string]string{
			"FormValue": `package m
import "net/http"
func Whatever(r *http.Request) string { _ = r.ParseForm(); return "e:" + r.FormValue("email") }`,
			"PostFormValue upper-case literal": `package m
import "net/http"
func Other(r *http.Request) string { return r.PostFormValue("Email") }`,
			"Form.Get": `package m
import "net/http"
func Third(r *http.Request) string { return r.Form.Get("email") }`,
			"constructor returning a key func literal": `package m
import "net/http"
func Make(n int) func(*http.Request) string {
	return func(r *http.Request) string { return r.PostForm.Get("email") }
}`,
			"factory returning a type alias of the key signature": `package m
import "net/http"
type KeyFn = func(*http.Request) string
func Aliased(n int) KeyFn {
	return func(r *http.Request) string { return r.FormValue("email") }
}`,
			"factory returning a named key type": `package m
import "net/http"
type KeyFunc func(*http.Request) string
func Named(n int) KeyFunc {
	return func(r *http.Request) string { return r.FormValue("email") }
}`,
			"declared with a named key type's signature via an alias": `package m
import "net/http"
type Req = http.Request
type Str string
func ViaAlias(r *Req) Str { return Str(r.FormValue("email")) }`,
			"net/http imported under an alias": `package m
import nethttp "net/http"
func ImportAliased(r *nethttp.Request) string { return r.FormValue("email") }`,
			"net/http dot-imported": `package m
import . "net/http"
func Dotted(r *Request) string { return r.FormValue("email") }`,
			"field name as a package constant": `package m
import "net/http"
const emailField = "email"
func PkgConst(r *http.Request) string { return "e:" + r.FormValue(emailField) }`,
			"package constant shadowed by an unrelated local constant": `package m
import "net/http"
const emailField = "email"
func Shadowed(r *http.Request) string { return r.FormValue(emailField) }
func unrelated() string {
	const emailField = "name"
	return emailField
}`,
			"field name as a constant built from constants": `package m
import "net/http"
const (
	prefix = "em"
	field  = prefix + "ail"
)
func Built(r *http.Request) string { return r.Form.Get(field) }`,
			"field name as a local constant": `package m
import "net/http"
func Local(r *http.Request) string {
	const f = "email"
	return r.PostFormValue(f)
}`,
			"method expression": `package m
import "net/http"
func MethodExpr(r *http.Request) string { return (*http.Request).FormValue(r, "email") }`,
			"key func held by a package variable": `package m
import "net/http"
var VarKey = func(r *http.Request) string { return r.FormValue("email") }`,
		}
		for name, src := range cases {
			inspected, offenders := emailKeyFuncs(checkSrc(t, "example.com/m", src, nil))
			if len(inspected) != 1 || len(offenders) != 1 {
				t.Errorf("%s: inspected=%v offenders=%v, want one each", name, inspected, offenders)
			}
		}
	})

	t.Run("detector ignores RequireEmailVerified and non-email keys", func(t *testing.T) {
		src := `package m
import "net/http"
const nameField = "name"
func RequireEmailVerified(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { next.ServeHTTP(w, r) })
}
func NotAKey(r *http.Request) { _ = r.FormValue("email") }
func IPish(r *http.Request) string { return r.FormValue(nameField) }
func Shadow(r *http.Request) string {
	const nameField = "email"
	_ = nameField
	return r.Header.Get("email")
}`
		inspected, offenders := emailKeyFuncs(checkSrc(t, "example.com/m", src, nil))
		if len(offenders) != 0 {
			t.Fatalf("false positives: %v", offenders)
		}
		if contains(inspected, "RequireEmailVerified") || contains(inspected, "NotAKey") {
			t.Fatalf("non key functions were inspected: %v", inspected)
		}
		if !contains(inspected, "IPish") || !contains(inspected, "Shadow") {
			t.Fatalf("key functions IPish and Shadow were not both inspected: %v", inspected)
		}
	})

	t.Run("detector decides the request type by import path, not spelling", func(t *testing.T) {
		// A package spelled http that is not net/http has no *http.Request key func.
		deps := map[string]string{"example.com/fake/http": `package http
type Request struct{}
func (*Request) FormValue(string) string { return "" }`}
		src := `package m
import http "example.com/fake/http"
func Fake(r *http.Request) string { return r.FormValue("email") }`
		if inspected, _ := emailKeyFuncs(checkSrc(t, "example.com/m", src, deps)); len(inspected) != 0 {
			t.Fatalf("non net/http Request treated as a key function: %v", inspected)
		}
	})

	t.Run("detector flags a forgot-password limiter not built from its literals and ipKey", func(t *testing.T) {
		const tmpl = `package http
import (
	"context"
	"net/http"
	"time"

	"github.com/softsrv/light-party/internal/http/middleware"
)
func f(ctx context.Context, mux *http.ServeMux, h http.Handler, trusted, limit int) {
	%s
	otherKey := middleware.IPKeyFunc(trusted)
	_, _ = ipKey, otherKey
	forgotRL := middleware.NewRateLimiter(ctx, %s, %s, %s)
	mux.Handle("POST /auth/forgot-password", forgotRL.Middleware(h))
}`
		const ipDecl = "ipKey := middleware.IPKeyFunc(trusted)"
		bad := map[string][4]string{
			"limit equals the service cap":         {ipDecl, "3", "time.Hour", "ipKey"},
			"limit not a literal":                  {ipDecl, "limit", "time.Hour", "ipKey"},
			"window not an hour":                   {ipDecl, "10", "time.Minute", "ipKey"},
			"key IPKeyFunc inline":                 {ipDecl, "10", "time.Hour", "middleware.IPKeyFunc(trusted)"},
			"key another ident with the same call": {ipDecl, "10", "time.Hour", "otherKey"},
			"key the refresh-token cookie":         {ipDecl, "10", "time.Hour", "middleware.CookieRefreshTokenKeyFunc"},
			"ipKey reassigned":                     {ipDecl + "\n\tipKey = middleware.CookieRefreshTokenKeyFunc", "10", "time.Hour", "ipKey"},
			"ipKey holds another key func":         {"ipKey := middleware.CookieRefreshTokenKeyFunc", "10", "time.Hour", "ipKey"},
			"ipKey holds an email key": {"ipKey := func(r *http.Request) string { return r.FormValue(\"email\") }",
				"10", "time.Hour", "ipKey"},
		}
		for name, b := range bad {
			p := checkSrc(t, "example.com/http", fmt.Sprintf(tmpl, b[0], b[1], b[2], b[3]), nil)
			if v := forgotLimiterViolations(p); len(v) == 0 {
				t.Errorf("%s: no violation reported", name)
			}
		}
		good := checkSrc(t, "example.com/http", fmt.Sprintf(tmpl, ipDecl, "10", "time.Hour", "ipKey"), nil)
		if v := forgotLimiterViolations(good); len(v) != 0 {
			t.Errorf("good limiter flagged: %v", v)
		}
		empty := checkSrc(t, "example.com/http", "package http\nfunc f() {}", nil)
		if v := forgotLimiterViolations(empty); len(v) == 0 {
			t.Error("a router with no forgot-password route must be a violation")
		}
	})
}

// ── 1.4 per-IP limit ────────────────────────────────────────────────────────

const forgotFlash = "If that email is registered, a reset link has been sent."

func TestForgotPasswordLimiterIsPerIP(t *testing.T) {
	// (a) Wiring, as the type checker reads router.go: the limiter registered
	// on the route is NewRateLimiter(ctx, 10, time.Hour, ipKey), ipKey holding
	// middleware.IPKeyFunc(cfg.TrustedProxyCount).
	p := checkDir(t, ".", "github.com/softsrv/light-party/internal/http")
	if v := forgotLimiterViolations(p); len(v) > 0 {
		t.Fatalf("forgot-password limiter: %v", v)
	}
	lc, err := forgotLimiter(p)
	if err != nil {
		t.Fatal(err)
	}
	limit, ok := intLit(p.info, lc.limit)
	if !ok || limit != 10 {
		t.Fatalf("forgot-password limit = %d (literal %v), want its own literal 10", limit, ok)
	}

	// (b) Behaviour of that configuration: the real limiter with the real
	// IPKeyFunc, in front of a handler answering the forgot-password flash.
	// Each request carries a different email, so only a key on the client IP
	// puts them in one bucket.
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(forgotFlash)) })
	sender := func(trustedProxies int) func(peer, client, addr string) *httptest.ResponseRecorder {
		h := middleware.NewRateLimiter(t.Context(), int(limit), time.Hour, middleware.IPKeyFunc(trustedProxies)).Middleware(next)
		return func(peer, client, addr string) *httptest.ResponseRecorder {
			form := url.Values{"email": {addr}}
			req := httptest.NewRequest(http.MethodPost, "/auth/forgot-password", strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			if client != "" {
				req.Header.Set("X-Forwarded-For", client)
			}
			req.RemoteAddr = peer + ":4000"
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			return rec
		}
	}

	t.Run("direct clients", func(t *testing.T) {
		send := sender(0)
		for i := 0; i < int(limit); i++ {
			rec := send("192.0.2.1", "", fmt.Sprintf("user%d@example.com", i))
			if rec.Code != http.StatusOK || rec.Body.String() != forgotFlash {
				t.Fatalf("request %d: status %d body %q, want 200 with the flash", i+1, rec.Code, rec.Body.String())
			}
		}
		for _, addr := range []string{"user0@example.com", "never-seen@example.com", "USER0@EXAMPLE.COM"} {
			rec := send("192.0.2.1", "", addr)
			if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
				t.Errorf("email %q over the limit: status %d Retry-After %q, want 429 with Retry-After",
					addr, rec.Code, rec.Header().Get("Retry-After"))
			}
		}
		// Another client has its own quota: the key is the IP, not the email.
		if rec := send("192.0.2.2", "", "user0@example.com"); rec.Code != http.StatusOK {
			t.Errorf("other IP: status %d, want 200", rec.Code)
		}
	})

	t.Run("behind a trusted proxy", func(t *testing.T) {
		send := sender(1)
		for i := 0; i < int(limit); i++ {
			if rec := send("10.0.0.1", "198.51.100.1", fmt.Sprintf("p%d@example.com", i)); rec.Code != http.StatusOK {
				t.Fatalf("request %d: status %d, want 200", i+1, rec.Code)
			}
		}
		if rec := send("10.0.0.1", "198.51.100.1", "other@example.com"); rec.Code != http.StatusTooManyRequests {
			t.Errorf("same forwarded client over the limit: status %d, want 429", rec.Code)
		}
		if rec := send("10.0.0.1", "198.51.100.2", "p0@example.com"); rec.Code != http.StatusOK {
			t.Errorf("second forwarded client through the same proxy: status %d, want 200", rec.Code)
		}
	})
}

// ── 1.5 docs agree ───────────────────────────────────────────────────────────

var docMarkdown = goldmark.New(goldmark.WithExtensions(extension.Table))

// inlineText concatenates the text and code-span content under n.
func inlineText(n mdast.Node, src []byte) string {
	var b strings.Builder
	_ = mdast.Walk(n, func(c mdast.Node, entering bool) (mdast.WalkStatus, error) {
		if !entering {
			return mdast.WalkContinue, nil
		}
		switch v := c.(type) {
		case *mdast.Text:
			b.Write(v.Segment.Value(src))
		case *mdast.String:
			b.Write(v.Value)
		}
		return mdast.WalkContinue, nil
	})
	return b.String()
}

func TestForgotPasswordDocsAgree(t *testing.T) {
	t.Run("docs/03-auth.md rate limit section", func(t *testing.T) {
		src, err := os.ReadFile(filepath.Join("..", "..", "docs", "03-auth.md"))
		if err != nil {
			t.Fatal(err)
		}
		if v := rateLimitDocViolations(src); len(v) > 0 {
			t.Fatalf("docs/03-auth.md: %v", v)
		}
	})

	t.Run("rate limit doc check rejects reversed or detached ownership", func(t *testing.T) {
		const head = "## Password Reset Flow\n\n### Request Reset (`POST /auth/forgot-password`)\n\n1. Always return 200.\n\n## Rate Limiting\n\n" +
			"| Endpoint | Limit | Window | Key |\n|---|---|---|---|\n| `POST /auth/forgot-password` | 10 requests | 1 hour | IP address |\n\n"
		const link = "(see [Password Reset](#request-reset-post-authforgot-password))."
		good := head + "The per-address cap on forgot-password (3 per hour per normalized email) is not a middleware limiter: it is counted once, in the service, from the database " + link + "\n\n## Next\n"
		if v := rateLimitDocViolations([]byte(good)); len(v) != 0 {
			t.Fatalf("good fixture rejected: %v", v)
		}
		bad := map[string]string{
			"ownership reversed":                    head + "The per-address cap on forgot-password (3 per hour per normalized email) is not counted in the service: it is a middleware limiter, from the database " + link + "\n",
			"ownership negated":                     head + "The per-address cap on forgot-password (3 per hour per normalized email) is not a middleware limiter: it is not counted once, in the service, from the database " + link + "\n",
			"link to a heading that does not exist": head + "The per-address cap on forgot-password (3 per hour per normalized email) is not a middleware limiter: it is counted once, in the service, from the database (see [Password Reset](#request-reset-gone)).\n",
			"statement outside the rate limit section": "## Password Reset Flow\n\n### Request Reset (`POST /auth/forgot-password`)\n\nThe per-address cap on forgot-password (3 per hour per normalized email) is not a middleware limiter: it is counted once, in the service, from the database " + link + "\n\n## Rate Limiting\n\n" +
				"| Endpoint | Limit | Window | Key |\n|---|---|---|---|\n| `POST /auth/forgot-password` | 10 requests | 1 hour | IP address |\n",
			"row keyed on email": strings.Replace(good, "| IP address |", "| lowercase email |", 1),
		}
		for name, src := range bad {
			if v := rateLimitDocViolations([]byte(src)); len(v) == 0 {
				t.Errorf("%s: accepted", name)
			}
		}
	})

	t.Run("CLAUDE.md rate-limit line", func(t *testing.T) {
		src, err := os.ReadFile(filepath.Join("..", "..", "CLAUDE.md"))
		if err != nil {
			t.Fatal(err)
		}
		if v := claudeRateLimitViolations(src); len(v) > 0 {
			t.Fatalf("CLAUDE.md: %v", v)
		}
	})

	t.Run("CLAUDE.md check rejects reversed ownership", func(t *testing.T) {
		good := "In-memory. Key functions: `IPKeyFunc`, `CookieRefreshTokenKeyFunc`. Limits: forgot-password 10/hr per IP (the 3/hr per-address cap lives in `AuthService.RequestPasswordReset`), reset-password 5/hr.\n"
		if v := claudeRateLimitViolations([]byte(good)); len(v) != 0 {
			t.Fatalf("good fixture rejected: %v", v)
		}
		for name, src := range map[string]string{
			"cap moved to middleware": strings.Replace(good, "lives in `AuthService.RequestPasswordReset`", "lives in the forgot-password middleware limiter", 1),
			"cap not in the service":  strings.Replace(good, "lives in", "no longer lives in", 1),
			"email key listed":        strings.Replace(good, "`CookieRefreshTokenKeyFunc`", "`CookieRefreshTokenKeyFunc`, `FormEmailKeyFunc`", 1),
		} {
			if v := claudeRateLimitViolations([]byte(src)); len(v) == 0 {
				t.Errorf("%s: accepted", name)
			}
		}
	})
}

// serviceCapStatement is the one sentence docs/03-auth.md's Rate Limiting
// section states the per-address cap's owner with, as rendered text.
const serviceCapStatement = "The per-address cap on forgot-password (3 per hour per normalized email) is not a middleware limiter: it is counted once, in the service, from the database (see Password Reset)."

// rateLimitDocViolations parses src as Markdown and returns what is wrong
// with its Rate Limiting section: the forgot-password row must read 10
// requests / 1 hour / IP address, and a paragraph of that section must be
// exactly serviceCapStatement, linking to the id of the Request Reset heading
// the document really has.
func rateLimitDocViolations(src []byte) []string {
	md := goldmark.New(goldmark.WithExtensions(extension.Table), goldmark.WithParserOptions(mdparser.WithAutoHeadingID()))
	root := md.Parser().Parse(text.NewReader(src))

	var resetID string
	var inSection bool
	var rowCells []string
	var statement bool
	var statementLinks []string
	for n := root.FirstChild(); n != nil; n = n.NextSibling() {
		if h, ok := n.(*mdast.Heading); ok {
			title := strings.TrimSpace(inlineText(h, src))
			if h.Level == 3 && strings.HasPrefix(title, "Request Reset") && strings.Contains(title, "/auth/forgot-password") {
				if id, ok := h.AttributeString("id"); ok {
					if b, ok := id.([]byte); ok {
						resetID = string(b)
					}
				}
			}
			if h.Level <= 2 {
				inSection = h.Level == 2 && title == "Rate Limiting"
			}
			continue
		}
		if !inSection {
			continue
		}
		switch v := n.(type) {
		case *east.Table:
			_ = mdast.Walk(v, func(c mdast.Node, entering bool) (mdast.WalkStatus, error) {
				if row, ok := c.(*east.TableRow); ok && entering {
					var cells []string
					for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
						cells = append(cells, strings.TrimSpace(inlineText(cell, src)))
					}
					if len(cells) > 0 && cells[0] == forgotRoute {
						rowCells = cells
					}
				}
				return mdast.WalkContinue, nil
			})
		case *mdast.Paragraph:
			if strings.Join(strings.Fields(inlineText(v, src)), " ") != serviceCapStatement {
				continue
			}
			statement = true
			_ = mdast.Walk(v, func(c mdast.Node, entering bool) (mdast.WalkStatus, error) {
				if l, ok := c.(*mdast.Link); ok && entering {
					statementLinks = append(statementLinks, string(l.Destination))
				}
				return mdast.WalkContinue, nil
			})
		}
	}

	var out []string
	want := []string{forgotRoute, "10 requests", "1 hour", "IP address"}
	if strings.Join(rowCells, "|") != strings.Join(want, "|") {
		out = append(out, fmt.Sprintf("Rate Limiting forgot-password row = %q, want %q", rowCells, want))
	}
	if !statement {
		out = append(out, fmt.Sprintf("Rate Limiting section has no paragraph reading %q", serviceCapStatement))
	}
	if resetID == "" {
		out = append(out, "no Request Reset (POST /auth/forgot-password) heading")
	} else if statement && (len(statementLinks) != 1 || statementLinks[0] != "#"+resetID) {
		out = append(out, fmt.Sprintf("service-cap statement links to %q, want exactly %q", statementLinks, "#"+resetID))
	}
	return out
}

// claudeForgotClause is the clause of CLAUDE.md's rate-limit paragraph that
// gives the forgot-password limit and the per-address cap's owner.
const claudeForgotClause = "forgot-password 10/hr per IP (the 3/hr per-address cap lives in AuthService.RequestPasswordReset)"

// claudeRateLimitViolations parses src as Markdown and returns what is wrong
// with its rate-limit paragraph (the one listing "Key functions:"): it names
// no FormEmailKeyFunc and holds claudeForgotClause verbatim.
func claudeRateLimitViolations(src []byte) []string {
	root := docMarkdown.Parser().Parse(text.NewReader(src))
	var line string
	_ = mdast.Walk(root, func(n mdast.Node, entering bool) (mdast.WalkStatus, error) {
		if p, ok := n.(*mdast.Paragraph); ok && entering {
			if s := inlineText(p, src); strings.Contains(s, "Key functions:") {
				line = strings.Join(strings.Fields(s), " ")
			}
		}
		return mdast.WalkContinue, nil
	})
	if line == "" {
		return []string{"no rate-limit paragraph listing key functions"}
	}
	var out []string
	if strings.Contains(line, "FormEmailKeyFunc") {
		out = append(out, fmt.Sprintf("still lists FormEmailKeyFunc: %q", line))
	}
	if !strings.Contains(line, claudeForgotClause) {
		out = append(out, fmt.Sprintf("rate-limit line %q does not hold %q", line, claudeForgotClause))
	}
	return out
}
