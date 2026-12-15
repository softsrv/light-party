package http

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"strings"
	"testing"
)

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
