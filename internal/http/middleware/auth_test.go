package middleware_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/auth"
	"github.com/softsrv/light-party/internal/http/middleware"
)

const authTestSecret = "auth-test-secret-that-is-at-least-32-bytes!!"

// stubFetcher implements middleware.UserFetcher for testing.
type stubFetcher struct {
	user app.User
	err  error
}

func (s *stubFetcher) GetByID(_ context.Context, _ uuid.UUID) (app.User, error) {
	return s.user, s.err
}

func makeTestToken(t *testing.T, userID uuid.UUID, expiry time.Duration) string {
	t.Helper()
	tp, err := auth.IssueAccessToken(userID, "test@example.com", authTestSecret, expiry)
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}
	return tp.AccessToken
}

func TestAuthMiddleware(t *testing.T) {
	t.Parallel()

	userID := uuid.New()
	validUser := app.User{ID: userID, Email: "looked-up@example.com", EmailVerified: true, CreatedAt: time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)}

	protected := middleware.Authenticate(&stubFetcher{user: validUser}, authTestSecret)(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got, ok := middleware.UserFromContext(r.Context())
			if !ok {
				t.Error("user not found in context")
			}
			if got != validUser {
				t.Errorf("context user = %+v, want %+v", got, validUser)
			}
			w.WriteHeader(http.StatusOK)
		}),
	)

	t.Run("valid cookie passes through", func(t *testing.T) {
		t.Parallel()
		token := makeTestToken(t, userID, 15*time.Minute)
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.AddCookie(&http.Cookie{Name: "access_token", Value: token})
		rr := httptest.NewRecorder()
		protected.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Errorf("got %d, want 200", rr.Code)
		}
	})

	t.Run("valid bearer header passes through", func(t *testing.T) {
		t.Parallel()
		token := makeTestToken(t, userID, 15*time.Minute)
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rr := httptest.NewRecorder()
		protected.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Errorf("got %d, want 200", rr.Code)
		}
	})

	t.Run("lookup failure redirects to login without calling downstream", func(t *testing.T) {
		t.Parallel()
		called := false
		h := middleware.Authenticate(&stubFetcher{err: app.ErrUserNotFound}, authTestSecret)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
		token := makeTestToken(t, userID, 15*time.Minute)
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.AddCookie(&http.Cookie{Name: "access_token", Value: token})
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if called || rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != "/login" {
			t.Errorf("called=%v status=%d location=%q", called, rr.Code, rr.Header().Get("Location"))
		}
	})

	t.Run("lookup failure sends HTMX login redirect without calling downstream", func(t *testing.T) {
		t.Parallel()
		called := false
		h := middleware.Authenticate(&stubFetcher{err: context.DeadlineExceeded}, authTestSecret)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
		token := makeTestToken(t, userID, 15*time.Minute)
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("HX-Request", "true")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if called || rr.Code != http.StatusUnauthorized || rr.Header().Get("HX-Redirect") != "/login" {
			t.Errorf("called=%v status=%d HX-Redirect=%q", called, rr.Code, rr.Header().Get("HX-Redirect"))
		}
	})

	t.Run("unverified account is redirected by RequireEmailVerified", func(t *testing.T) {
		t.Parallel()
		h := middleware.Authenticate(&stubFetcher{user: app.User{ID: userID, Email: "test@example.com"}}, authTestSecret)(middleware.RequireEmailVerified(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("unverified user reached downstream") })))
		token := makeTestToken(t, userID, 15*time.Minute)
		for _, tc := range []struct {
			htmx   bool
			status int
			header string
		}{
			{false, http.StatusSeeOther, "Location"},
			{true, http.StatusForbidden, "HX-Redirect"},
		} {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.AddCookie(&http.Cookie{Name: "access_token", Value: token})
			if tc.htmx {
				req.Header.Set("HX-Request", "true")
			}
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if rr.Code != tc.status || rr.Header().Get(tc.header) != "/verify-email" {
				t.Errorf("HTMX=%v: status=%d %s=%q", tc.htmx, rr.Code, tc.header, rr.Header().Get(tc.header))
			}
		}
	})

	t.Run("missing token redirects", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		rr := httptest.NewRecorder()
		protected.ServeHTTP(rr, req)
		if rr.Code != http.StatusSeeOther {
			t.Errorf("got %d, want 303", rr.Code)
		}
	})

	t.Run("expired token sets HX-Trigger for HTMX requests", func(t *testing.T) {
		t.Parallel()
		token := makeTestToken(t, userID, -time.Second)
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.AddCookie(&http.Cookie{Name: "access_token", Value: token})
		req.Header.Set("HX-Request", "true")
		rr := httptest.NewRecorder()
		protected.ServeHTTP(rr, req)
		if rr.Header().Get("HX-Trigger") != "token-expired" {
			t.Errorf("expected HX-Trigger: token-expired, got %q", rr.Header().Get("HX-Trigger"))
		}
	})
}

// The editor's Save is a fetch PUT that does not follow redirects: an ended or
// unverified session must answer 303 (never a 2xx) so Save can tell the coach
// to sign in, and the HTMX variants must answer 401 and 403 with HX-Redirect.
func TestProtectedPutAuthFailures(t *testing.T) {
	t.Parallel()

	userID := uuid.New()
	verified := &stubFetcher{user: app.User{ID: userID, Email: "test@example.com", EmailVerified: true}}
	unverified := &stubFetcher{user: app.User{ID: userID, Email: "test@example.com"}}
	validToken := makeTestToken(t, userID, 15*time.Minute)
	expiredToken := makeTestToken(t, userID, -time.Second)

	for _, tc := range []struct {
		name     string
		users    *stubFetcher
		token    string
		htmx     bool
		status   int
		location string // Location for a plain request, HX-Redirect for HTMX
	}{
		{"no token", verified, "", false, http.StatusSeeOther, "/login"},
		{"no token, HTMX", verified, "", true, http.StatusUnauthorized, "/login"},
		{"expired token", verified, expiredToken, false, http.StatusSeeOther, "/login"},
		{"expired token, HTMX", verified, expiredToken, true, http.StatusUnauthorized, "/login"},
		{"unverified user", unverified, validToken, false, http.StatusSeeOther, "/verify-email"},
		{"unverified user, HTMX", unverified, validToken, true, http.StatusForbidden, "/verify-email"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reached := false
			chain := middleware.Authenticate(tc.users, authTestSecret)(middleware.RequireEmailVerified(
				http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					reached = true
					w.WriteHeader(http.StatusNoContent)
				})))
			req := httptest.NewRequest(http.MethodPut, "/designs/"+uuid.NewString(), strings.NewReader(`{"placements":[]}`))
			req.Header.Set("Content-Type", "application/json")
			if tc.token != "" {
				req.AddCookie(&http.Cookie{Name: "access_token", Value: tc.token})
			}
			if tc.htmx {
				req.Header.Set("HX-Request", "true")
			}
			rr := httptest.NewRecorder()
			chain.ServeHTTP(rr, req)
			header := "Location"
			if tc.htmx {
				header = "HX-Redirect"
			}
			if reached || rr.Code != tc.status || rr.Header().Get(header) != tc.location {
				t.Errorf("reached=%v status=%d %s=%q, want %d with %q and no handler call", reached, rr.Code, header, rr.Header().Get(header), tc.status, tc.location)
			}
			if rr.Code >= 200 && rr.Code < 300 {
				t.Errorf("status %d is a success: Save would read it as saved", rr.Code)
			}
		})
	}
}
