//go:build integration

package app_test

import (
	"context"
	"html/template"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/auth"
	"github.com/softsrv/light-party/internal/db"
	"github.com/softsrv/light-party/internal/email"
	internalhttp "github.com/softsrv/light-party/internal/http"
	"github.com/softsrv/light-party/internal/http/handlers"
	"github.com/softsrv/light-party/internal/storage"
	"github.com/softsrv/light-party/web"
)

func TestRouter_ProfileUsesUserService(t *testing.T) {
	pool := testDB(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	queries := db.New(pool)
	blobs, err := storage.NewLocalDisk(t.TempDir())
	if err != nil {
		t.Fatalf("open test photo storage: %v", err)
	}
	defer blobs.Close()
	const secret = "router-integration-secret-with-32-bytes"
	authSvc := app.NewAuthService(queries, pool, &email.NoopMailer{}, app.AuthServiceConfig{JWTSecret: secret, AccessExpiry: time.Hour, RefreshExpiry: 24 * time.Hour, BCryptCost: 4, PasswordMinLen: 8, AppBaseURL: "http://localhost", AppName: "test"})
	userSvc := app.NewUserService(queries, blobs)
	photoSvc := app.NewPhotoService(queries, blobs, app.PhotoServiceConfig{MaxBytes: 1 << 20, MaxPerUser: 5})
	base, err := template.ParseFS(web.FS, "templates/base.html", "templates/partials/*.html")
	if err != nil {
		t.Fatalf("parse templates: %v", err)
	}
	renderer := handlers.NewTemplateRenderer(base, web.FS, "templates")

	userID := uuid.New()
	registered, err := authSvc.Register(ctx, userID.String()+"@example.com", "correct-password-123")
	if err != nil {
		t.Fatalf("register user: %v", err)
	}
	if err := queries.SetEmailVerified(ctx, registered.ID); err != nil {
		t.Fatalf("verify user: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, "DELETE FROM users WHERE id = $1", registered.ID) })

	router := internalhttp.NewRouter(ctx, internalhttp.RouterConfig{Pool: pool, AuthSvc: authSvc, UserSvc: userSvc, PhotoSvc: photoSvc, Renderer: renderer, JWTSecret: secret})
	requestWithToken := func(id uuid.UUID) *httptest.ResponseRecorder {
		t.Helper()
		token, err := auth.IssueAccessToken(id, "ignored@example.com", secret, time.Hour)
		if err != nil {
			t.Fatalf("issue access token: %v", err)
		}
		req := httptest.NewRequest(http.MethodGet, "/profile", nil)
		req.AddCookie(&http.Cookie{Name: "access_token", Value: token.AccessToken})
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, req)
		return recorder
	}
	response := requestWithToken(registered.ID)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), registered.Email) || !strings.Contains(response.Body.String(), registered.CreatedAt.Format("January 2, 2006")) {
		t.Fatalf("profile response status/body did not contain the user's email and member-since date: status=%d body=%q", response.Code, response.Body.String())
	}
	missing := requestWithToken(uuid.New())
	if missing.Code != http.StatusSeeOther || missing.Header().Get("Location") != "/login" {
		t.Errorf("missing user response = %d location %q, want 303 /login", missing.Code, missing.Header().Get("Location"))
	}
}
