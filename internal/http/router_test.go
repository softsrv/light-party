package http

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/yuin/goldmark"
	mdast "github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	east "github.com/yuin/goldmark/extension/ast"
	mdparser "github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"golang.org/x/crypto/bcrypt"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/db"
	"github.com/softsrv/light-party/internal/email"
	"github.com/softsrv/light-party/internal/http/handlers"
	"github.com/softsrv/light-party/web"
)

const forgotRoute = "POST /auth/forgot-password"

// ── Pure checks (decided on parsed syntax, never on function names) ──────────

// httpImportName returns the name f refers to package net/http by: its alias,
// "http" when unaliased, "." for a dot import, "" when f does not import it.
func httpImportName(f *ast.File) string {
	for _, imp := range f.Imports {
		if p, err := strconv.Unquote(imp.Path.Value); err != nil || p != "net/http" {
			continue
		}
		if imp.Name != nil {
			if imp.Name.Name == "_" {
				return ""
			}
			return imp.Name.Name
		}
		return "http"
	}
	return ""
}

// isHTTPRequestPtr reports whether e is the type *net/http.Request, where
// httpName is the file's name for net/http (see httpImportName).
func isHTTPRequestPtr(e ast.Expr, httpName string) bool {
	star, ok := e.(*ast.StarExpr)
	if !ok || httpName == "" {
		return false
	}
	switch x := star.X.(type) {
	case *ast.SelectorExpr:
		pkg, ok := x.X.(*ast.Ident)
		return ok && httpName != "." && pkg.Name == httpName && x.Sel.Name == "Request"
	case *ast.Ident:
		return httpName == "." && x.Name == "Request"
	}
	return false
}

// isKeyFuncType reports whether t has the shape func(*net/http.Request) string.
func isKeyFuncType(t *ast.FuncType, httpName string) bool {
	if t == nil || t.Params == nil || t.Results == nil {
		return false
	}
	if t.Params.NumFields() != 1 || t.Results.NumFields() != 1 {
		return false
	}
	if !isHTTPRequestPtr(t.Params.List[0].Type, httpName) {
		return false
	}
	res, ok := t.Results.List[0].Type.(*ast.Ident)
	return ok && res.Name == "string"
}

// isKeyFuncSig reports whether t is a rate-limit key function by signature:
// func(*net/http.Request) string, or a func returning one.
func isKeyFuncSig(t *ast.FuncType, httpName string) bool {
	if isKeyFuncType(t, httpName) {
		return true
	}
	if t == nil || t.Results == nil || t.Results.NumFields() != 1 {
		return false
	}
	inner, ok := t.Results.List[0].Type.(*ast.FuncType)
	return ok && isKeyFuncType(inner, httpName)
}

// stringLit returns the unquoted value of e when it is a string literal.
func stringLit(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	return s, err == nil
}

// stringConsts collects every string constant declared in files (package level
// or inside a function body) by name, resolving constants built from other
// constants, literals and + concatenation.
func stringConsts(files []*ast.File) map[string]string {
	pending := map[string]ast.Expr{}
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			gd, ok := n.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				return true
			}
			for _, spec := range gd.Specs {
				vs := spec.(*ast.ValueSpec)
				for i, name := range vs.Names {
					if i < len(vs.Values) {
						pending[name.Name] = vs.Values[i]
					}
				}
			}
			return true
		})
	}
	out := map[string]string{}
	for changed := true; changed; {
		changed = false
		for name, e := range pending {
			if v, ok := stringValue(e, out); ok {
				out[name] = v
				delete(pending, name)
				changed = true
			}
		}
	}
	return out
}

// stringValue evaluates e to a string: a literal, a known constant, or a
// parenthesised or + concatenation of those.
func stringValue(e ast.Expr, consts map[string]string) (string, bool) {
	switch x := e.(type) {
	case *ast.BasicLit:
		return stringLit(x)
	case *ast.Ident:
		v, ok := consts[x.Name]
		return v, ok
	case *ast.ParenExpr:
		return stringValue(x.X, consts)
	case *ast.BinaryExpr:
		if x.Op != token.ADD {
			return "", false
		}
		l, ok := stringValue(x.X, consts)
		if !ok {
			return "", false
		}
		r, ok := stringValue(x.Y, consts)
		return l + r, ok
	}
	return "", false
}

// readsFormEmail reports whether body reads the form value "email" through
// FormValue, PostFormValue, or Form.Get / PostForm.Get, the field name given
// by any expression whose constant value is "email".
func readsFormEmail(body ast.Node, consts map[string]string) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		arg, ok := stringValue(call.Args[0], consts)
		if !ok || !strings.EqualFold(arg, "email") {
			return true
		}
		switch sel.Sel.Name {
		case "FormValue", "PostFormValue":
			found = true
		case "Get":
			if inner, ok := sel.X.(*ast.SelectorExpr); ok && (inner.Sel.Name == "Form" || inner.Sel.Name == "PostForm") {
				found = true
			}
		}
		return true
	})
	return found
}

// emailKeyFuncs walks the files' top-level key functions: function
// declarations and package-level variables holding a function literal. It
// returns the names of every key function it inspected and those among them
// that read the form email.
func emailKeyFuncs(files []*ast.File) (inspected, offenders []string) {
	consts := stringConsts(files)
	check := func(name string, t *ast.FuncType, body ast.Node, httpName string) {
		if body == nil || !isKeyFuncSig(t, httpName) {
			return
		}
		inspected = append(inspected, name)
		if readsFormEmail(body, consts) {
			offenders = append(offenders, name)
		}
	}
	for _, f := range files {
		httpName := httpImportName(f)
		for _, d := range f.Decls {
			switch decl := d.(type) {
			case *ast.FuncDecl:
				if decl.Body != nil {
					check(decl.Name.Name, decl.Type, decl.Body, httpName)
				}
			case *ast.GenDecl:
				if decl.Tok != token.VAR {
					continue
				}
				for _, spec := range decl.Specs {
					vs := spec.(*ast.ValueSpec)
					for i, name := range vs.Names {
						if i >= len(vs.Values) {
							continue
						}
						if lit, ok := vs.Values[i].(*ast.FuncLit); ok {
							check(name.Name, lit.Type, lit.Body, httpName)
						}
					}
				}
			}
		}
	}
	return inspected, offenders
}

// limiterCall is the argument list of a middleware.NewRateLimiter call.
type limiterCall struct {
	limit, window ast.Expr
}

// forgotLimiter finds the NewRateLimiter call whose limiter wraps the forgot
// password route in router source f.
func forgotLimiter(f *ast.File) (limiterCall, error) {
	// Variable name of the limiter wrapping the route: route.Handle(route, X.Middleware(...)).
	var limiterVar string
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) != 2 {
			return true
		}
		if route, ok := stringLit(call.Args[0]); !ok || route != forgotRoute {
			return true
		}
		wrap, ok := call.Args[1].(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := wrap.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Middleware" {
			return true
		}
		if id, ok := sel.X.(*ast.Ident); ok {
			limiterVar = id.Name
		}
		return true
	})
	if limiterVar == "" {
		return limiterCall{}, fmt.Errorf("no %q route wrapped by a limiter's Middleware found", forgotRoute)
	}

	var out *limiterCall
	ast.Inspect(f, func(n ast.Node) bool {
		as, ok := n.(*ast.AssignStmt)
		if !ok || len(as.Lhs) != 1 || len(as.Rhs) != 1 {
			return true
		}
		id, ok := as.Lhs[0].(*ast.Ident)
		if !ok || id.Name != limiterVar {
			return true
		}
		call, ok := as.Rhs[0].(*ast.CallExpr)
		if !ok || len(call.Args) != 4 {
			return true
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "NewRateLimiter" {
			out = &limiterCall{limit: call.Args[1], window: call.Args[2]}
		}
		return true
	})
	if out == nil {
		return limiterCall{}, fmt.Errorf("limiter %q is not built by NewRateLimiter with four arguments", limiterVar)
	}
	return *out, nil
}

// forgotLimiterViolations returns what is wrong with the forgot-password
// limiter's literal arguments in f: the limit its own integer literal (not the
// service's per-address 3), the window time.Hour. What the key resolves to is
// proven by driving the built router (TestForgotPasswordLimiterIsPerIP).
func forgotLimiterViolations(f *ast.File) []string {
	lc, err := forgotLimiter(f)
	if err != nil {
		return []string{err.Error()}
	}
	var v []string
	if n, ok := intLit(lc.limit); !ok {
		v = append(v, "forgot-password limiter limit is not an integer literal")
	} else if n == 3 {
		v = append(v, "forgot-password limiter limit equals the service's per-address cap (3)")
	}
	if sel, ok := lc.window.(*ast.SelectorExpr); !ok || sel.Sel.Name != "Hour" {
		v = append(v, "forgot-password limiter window is not time.Hour")
	}
	return v
}

func intLit(e ast.Expr) (int, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.INT {
		return 0, false
	}
	n, err := strconv.Atoi(lit.Value)
	return n, err == nil
}

// ── Helpers ──────────────────────────────────────────────────────────────────

func parseSrc(t *testing.T, name, src string) *ast.File {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), name, src, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", name, err)
	}
	return f
}

func parseFile(t *testing.T, path string) *ast.File {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	return f
}

func middlewareFiles(t *testing.T) []*ast.File {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join("middleware", "*.go"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no middleware sources found: %v", err)
	}
	var files []*ast.File
	for _, p := range paths {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		files = append(files, parseFile(t, p))
	}
	return files
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// ── 1.3 guard ────────────────────────────────────────────────────────────────

func TestForgotPasswordLimiterNotEmailKeyed(t *testing.T) {
	t.Run("real middleware package declares no email key function", func(t *testing.T) {
		inspected, offenders := emailKeyFuncs(middlewareFiles(t))
		// The guard must have really looked: the known key functions were reached.
		for _, want := range []string{"IPKeyFunc", "CookieRefreshTokenKeyFunc"} {
			if !contains(inspected, want) {
				t.Fatalf("guard did not inspect %s (inspected %v)", want, inspected)
			}
		}
		if len(offenders) > 0 {
			t.Fatalf("email-derived rate-limit key functions in middleware: %v", offenders)
		}
	})

	t.Run("real router builds the forgot-password limiter from its own literals", func(t *testing.T) {
		if v := forgotLimiterViolations(parseFile(t, "router.go")); len(v) > 0 {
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
			"constructor returning a key func": `package m
import "net/http"
func Make(n int) func(*http.Request) string {
	return func(r *http.Request) string { return r.PostForm.Get("email") }
}`,
			"net/http imported under an alias": `package m
import nethttp "net/http"
func Aliased(r *nethttp.Request) string { return r.FormValue("email") }`,
			"net/http dot-imported": `package m
import . "net/http"
func Dotted(r *Request) string { return r.FormValue("email") }`,
			"field name as a package constant": `package m
import "net/http"
const emailField = "email"
func Named(r *http.Request) string { return "e:" + r.FormValue(emailField) }`,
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
			"key func held by a package variable": `package m
import "net/http"
var VarKey = func(r *http.Request) string { return r.FormValue("email") }`,
		}
		for name, src := range cases {
			inspected, offenders := emailKeyFuncs([]*ast.File{parseSrc(t, "x.go", src)})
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
func IPish(r *http.Request) string { return r.FormValue(nameField) }`
		inspected, offenders := emailKeyFuncs([]*ast.File{parseSrc(t, "x.go", src)})
		if len(offenders) != 0 {
			t.Fatalf("false positives: %v", offenders)
		}
		if contains(inspected, "RequireEmailVerified") || contains(inspected, "NotAKey") {
			t.Fatalf("non key functions were inspected: %v", inspected)
		}
		if !contains(inspected, "IPish") {
			t.Fatalf("key function IPish was not inspected: %v", inspected)
		}
	})

	t.Run("detector decides the request type by import path, not spelling", func(t *testing.T) {
		// A package spelled http that is not net/http has no *http.Request key func.
		src := `package m
import http "example.com/fake/http"
func Fake(r *http.Request) string { return r.FormValue("email") }`
		if inspected, _ := emailKeyFuncs([]*ast.File{parseSrc(t, "x.go", src)}); len(inspected) != 0 {
			t.Fatalf("non net/http Request treated as a key function: %v", inspected)
		}
	})

	t.Run("detector flags a forgot-password limiter with the wrong literals", func(t *testing.T) {
		const tmpl = `package http
func f() {
	ipKey := middleware.IPKeyFunc(0)
	_ = ipKey
	forgotRL := middleware.NewRateLimiter(ctx, %s, %s, %s)
	mux.Handle("POST /auth/forgot-password", forgotRL.Middleware(h))
}`
		bad := [][3]string{
			{"3", "time.Hour", "ipKey"},
			{"limit", "time.Hour", "ipKey"},
			{"10", "time.Minute", "ipKey"},
		}
		for _, b := range bad {
			f := parseSrc(t, "router.go", fmt.Sprintf(tmpl, b[0], b[1], b[2]))
			if v := forgotLimiterViolations(f); len(v) == 0 {
				t.Errorf("args %v: no violation reported", b)
			}
		}
		good := parseSrc(t, "router.go", fmt.Sprintf(tmpl, "10", "time.Hour", "ipKey"))
		if v := forgotLimiterViolations(good); len(v) != 0 {
			t.Errorf("good limiter flagged: %v", v)
		}
		if v := forgotLimiterViolations(parseSrc(t, "router.go", "package http\nfunc f() {}")); len(v) == 0 {
			t.Error("a router with no forgot-password route must be a violation")
		}
	})
}

// ── 1.4 per-IP limit ─────────────────────────────────────────────────────────

func TestForgotPasswordLimiterIsPerIP(t *testing.T) {
	lc, err := forgotLimiter(parseFile(t, "router.go"))
	if err != nil {
		t.Fatal(err)
	}
	limit, ok := intLit(lc.limit)
	if !ok || limit != 10 {
		t.Fatalf("forgot-password limit = %v (literal %v), want its own literal 10", limit, ok)
	}

	// Drive the registered route of the router as built, with its production
	// limiter and the real handler. Each request carries a different email and
	// a different refresh-token cookie, so only a key on the client IP puts
	// them in one bucket.
	t.Run("direct clients", func(t *testing.T) {
		send := routerSender(t, 0)
		for i := 0; i < limit; i++ {
			rec := send("192.0.2.1", "", fmt.Sprintf("user%d@example.com", i), i)
			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), forgotFlash) {
				t.Fatalf("request %d: status %d body %q, want 200 with the flash", i+1, rec.Code, rec.Body.String())
			}
		}
		for i, email := range []string{"user0@example.com", "never-seen@example.com", "USER0@EXAMPLE.COM"} {
			rec := send("192.0.2.1", "", email, 100+i)
			if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
				t.Errorf("email %q over the limit: status %d Retry-After %q, want 429 with Retry-After",
					email, rec.Code, rec.Header().Get("Retry-After"))
			}
		}
		// Another client has its own quota: the key is the IP, not the email.
		if rec := send("192.0.2.2", "", "user0@example.com", 200); rec.Code != http.StatusOK {
			t.Errorf("other IP: status %d, want 200", rec.Code)
		}
	})

	// Behind a trusted proxy the client is the forwarded address, so the route
	// is keyed by IPKeyFunc(cfg.TrustedProxyCount), not the socket peer.
	t.Run("behind a trusted proxy", func(t *testing.T) {
		send := routerSender(t, 1)
		for i := 0; i < limit; i++ {
			if rec := send("10.0.0.1", "198.51.100.1", fmt.Sprintf("p%d@example.com", i), i); rec.Code != http.StatusOK {
				t.Fatalf("request %d: status %d, want 200", i+1, rec.Code)
			}
		}
		if rec := send("10.0.0.1", "198.51.100.1", "other@example.com", 50); rec.Code != http.StatusTooManyRequests {
			t.Errorf("same forwarded client over the limit: status %d, want 429", rec.Code)
		}
		if rec := send("10.0.0.1", "198.51.100.2", "p0@example.com", 51); rec.Code != http.StatusOK {
			t.Errorf("second forwarded client through the same proxy: status %d, want 200", rec.Code)
		}
	})
}

const forgotFlash = "If that email is registered, a reset link has been sent."

// noUserDB is the database seen by the real AuthService in the route test:
// every lookup finds no row, so RequestPasswordReset takes its unknown-email
// path and the handler answers its 200 flash without a Postgres.
type noUserDB struct{}

func (noUserDB) Exec(context.Context, string, ...interface{}) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errors.New("noUserDB: unexpected Exec")
}

func (noUserDB) Query(context.Context, string, ...interface{}) (pgx.Rows, error) {
	return nil, errors.New("noUserDB: unexpected Query")
}

func (noUserDB) QueryRow(context.Context, string, ...interface{}) pgx.Row { return noRow{} }

type noRow struct{}

func (noRow) Scan(...any) error { return pgx.ErrNoRows }

// routerSender builds the production router with NewRouter and returns a
// function posting the forgot-password form to it from peer, optionally
// forwarded for client, with the given email and a refresh-token cookie unique
// to n.
func routerSender(t *testing.T, trustedProxies int) func(peer, client, email string, n int) *httptest.ResponseRecorder {
	t.Helper()
	q := db.New(noUserDB{})
	base, err := template.ParseFS(web.FS, "templates/base.html")
	if err != nil {
		t.Fatalf("parse base template: %v", err)
	}
	if _, err := base.ParseFS(web.FS, "templates/partials/*.html"); err != nil {
		t.Fatalf("parse partials: %v", err)
	}
	router := NewRouter(t.Context(), RouterConfig{
		Queries:           q,
		AuthSvc:           app.NewAuthService(q, nil, &email.NoopMailer{}, app.AuthServiceConfig{BCryptCost: bcrypt.MinCost}),
		PhotoSvc:          app.NewPhotoService(nil, nil, app.PhotoServiceConfig{}),
		Renderer:          handlers.NewTemplateRenderer(base, web.FS, "templates"),
		JWTSecret:         "router-test-secret-at-least-32-bytes!!",
		TrustedProxyCount: trustedProxies,
	})
	return func(peer, client, addr string, n int) *httptest.ResponseRecorder {
		form := url.Values{"email": {addr}}
		req := httptest.NewRequest(http.MethodPost, "/auth/forgot-password", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(&http.Cookie{Name: "refresh_token", Value: fmt.Sprintf("refresh-token-%04d-unique", n)})
		if client != "" {
			req.Header.Set("X-Forwarded-For", client)
		}
		req.RemoteAddr = peer + ":4000"
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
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
