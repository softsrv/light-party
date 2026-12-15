package http

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/softsrv/light-party/internal/http/middleware"
)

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
