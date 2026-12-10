package handlers_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/auth"
	"github.com/softsrv/light-party/internal/http/handlers"
	"github.com/softsrv/light-party/internal/http/middleware"
)

// stubUserService implements the (unexported) userServicer interface that
// SessionHandler depends on.
type stubUserService struct {
	listFn   func(context.Context, uuid.UUID) ([]app.Session, error)
	revokeFn func(context.Context, uuid.UUID, uuid.UUID, string) (app.Session, bool, error)
}

func (s *stubUserService) ListSessions(ctx context.Context, id uuid.UUID) ([]app.Session, error) {
	if s.listFn != nil {
		return s.listFn(ctx, id)
	}
	return nil, nil
}

func (s *stubUserService) RevokeSession(ctx context.Context, userID, tokenID uuid.UUID, raw string) (app.Session, bool, error) {
	if s.revokeFn != nil {
		return s.revokeFn(ctx, userID, tokenID, raw)
	}
	return app.Session{}, false, nil
}

// authedRequest wraps h in the real Authenticate middleware and returns a
// request carrying a valid access-token cookie for userID, so the handler sees
// the user in context exactly as it would in production.
func authedRequest(t *testing.T, h http.HandlerFunc, userID uuid.UUID, method, target string) (http.Handler, *http.Request) {
	t.Helper()
	fetcher := &handlerUserFetcher{user: app.User{ID: userID, Email: "a@b.com", EmailVerified: true}}
	protected := middleware.Authenticate(fetcher, testJWTSecret)(h)

	tp, err := auth.IssueAccessToken(userID, "a@b.com", testJWTSecret, 15*time.Minute)
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	req := httptest.NewRequest(method, target, nil)
	req.AddCookie(&http.Cookie{Name: "access_token", Value: tp.AccessToken})
	return protected, req
}

func TestListSessions_Success(t *testing.T) {
	t.Parallel()
	userID := uuid.New()
	stub := &stubUserService{
		listFn: func(context.Context, uuid.UUID) ([]app.Session, error) {
			return []app.Session{{ID: uuid.New()}, {ID: uuid.New()}}, nil
		},
	}
	h := handlers.NewSessionHandler(stub, newTestRenderer(t), false)

	protected, req := authedRequest(t, h.ListSessions, userID, http.MethodGet, "/auth/sessions")
	rr := httptest.NewRecorder()
	protected.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	if body := rr.Body.String(); body != "sessions:2" {
		t.Errorf("body = %q, want sessions:2", body)
	}
}

func TestRevokeSession_InvalidIDReturns400(t *testing.T) {
	t.Parallel()
	userID := uuid.New()
	h := handlers.NewSessionHandler(&stubUserService{}, newTestRenderer(t), false)

	protected, req := authedRequest(t, h.RevokeSession, userID, http.MethodDelete, "/auth/sessions/not-a-uuid")
	req.SetPathValue("id", "not-a-uuid")
	rr := httptest.NewRecorder()
	protected.ServeHTTP(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rr.Code)
	}
	assertNoSessionCookieEffects(t, rr)
}

func TestRevokeSession_ServiceErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{"foreign session", app.ErrForbidden, http.StatusNotFound},
		{"missing session", app.ErrTokenNotFound, http.StatusNotFound},
		{"service failure", errors.New("revoke failed"), http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			userID, tokenID := uuid.New(), uuid.New()
			stub := &stubUserService{
				revokeFn: func(context.Context, uuid.UUID, uuid.UUID, string) (app.Session, bool, error) {
					return app.Session{}, false, tc.err
				},
			}
			h := handlers.NewSessionHandler(stub, newTestRenderer(t), false)
			protected, req := authedRequest(t, h.RevokeSession, userID, http.MethodDelete, "/auth/sessions/"+tokenID.String())
			req.SetPathValue("id", tokenID.String())
			rr := httptest.NewRecorder()
			protected.ServeHTTP(rr, req)
			if rr.Code != tc.want {
				t.Errorf("status = %d, want %d", rr.Code, tc.want)
			}
			assertNoSessionCookieEffects(t, rr)
		})
	}
}

func TestRevokeSession_CurrentClearsCookies(t *testing.T) {
	t.Parallel()
	userID := uuid.New()
	tokenID := uuid.New()
	stub := &stubUserService{
		revokeFn: func(_ context.Context, _, _ uuid.UUID, raw string) (app.Session, bool, error) {
			return app.Session{ID: tokenID}, raw == "current-refresh-token", nil
		},
		listFn: func(context.Context, uuid.UUID) ([]app.Session, error) {
			return []app.Session{{ID: uuid.New()}}, nil
		},
	}
	h := handlers.NewSessionHandler(stub, newTestRenderer(t), false)

	protected, req := authedRequest(t, h.RevokeSession, userID, http.MethodDelete, "/auth/sessions/"+tokenID.String())
	req.SetPathValue("id", tokenID.String())
	req.AddCookie(&http.Cookie{Name: "refresh_token", Value: "current-refresh-token"})
	rr := httptest.NewRecorder()
	protected.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	if rr.Header().Get("HX-Redirect") != "/login" {
		t.Errorf("HX-Redirect = %q, want /login", rr.Header().Get("HX-Redirect"))
	}
	cookies := rr.Result().Cookies()
	if len(cookies) != 2 {
		t.Fatalf("got %d cookies, want two expired auth cookies", len(cookies))
	}
	wantNames := map[string]bool{"access_token": true, "refresh_token": true}
	for _, cookie := range cookies {
		if !wantNames[cookie.Name] || cookie.MaxAge >= 0 {
			t.Errorf("unexpected deletion cookie %q, MaxAge=%d", cookie.Name, cookie.MaxAge)
		}
		delete(wantNames, cookie.Name)
	}
	if rr.Body.Len() != 0 {
		t.Errorf("body = %q, want empty current-session response", rr.Body.String())
	}
}

func TestRevokeSession_OtherSessionReturnsListWithoutClearingCookies(t *testing.T) {
	t.Parallel()
	userID := uuid.New()
	tokenID := uuid.New()
	stub := &stubUserService{
		revokeFn: func(_ context.Context, _, _ uuid.UUID, raw string) (app.Session, bool, error) {
			return app.Session{ID: tokenID}, raw == "matched", nil
		},
		listFn: func(context.Context, uuid.UUID) ([]app.Session, error) {
			return []app.Session{{ID: uuid.New()}}, nil
		},
	}
	h := handlers.NewSessionHandler(stub, newTestRenderer(t), false)
	for _, raw := range []string{"different-session", ""} {
		protected, req := authedRequest(t, h.RevokeSession, userID, http.MethodDelete, "/auth/sessions/"+tokenID.String())
		req.SetPathValue("id", tokenID.String())
		if raw != "" {
			req.AddCookie(&http.Cookie{Name: "refresh_token", Value: raw})
		}
		rr := httptest.NewRecorder()
		protected.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK || rr.Body.String() != "sessions:1" {
			t.Errorf("status/body = %d/%q, want 200/sessions:1", rr.Code, rr.Body.String())
		}
		assertNoSessionCookieEffects(t, rr)
	}
}

func assertNoSessionCookieEffects(t *testing.T, rr *httptest.ResponseRecorder) {
	t.Helper()
	if rr.Header().Get("HX-Redirect") != "" || len(rr.Result().Cookies()) != 0 {
		t.Errorf("unexpected redirect or cookies: redirect=%q cookies=%v", rr.Header().Get("HX-Redirect"), rr.Result().Cookies())
	}
}
