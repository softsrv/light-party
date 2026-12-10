package http

import (
	"context"
	"io/fs"
	"net/http"
	"time"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/auth"
	"github.com/softsrv/light-party/internal/http/handlers"
	"github.com/softsrv/light-party/internal/http/middleware"
	"github.com/softsrv/light-party/web"
)

// RouterConfig holds all dependencies required to build the router.
type RouterConfig struct {
	Pool              handlers.DBPinger
	AuthSvc           *app.AuthService
	UserSvc           *app.UserService
	PhotoSvc          *app.PhotoService
	DesignSvc         *app.DesignService
	Renderer          *handlers.TemplateRenderer
	JWTSecret         string
	Secure            bool // true in production
	TrustedProxyCount int
	// AmazonAssociateTag is optional; blank adds no tag to product links.
	AmazonAssociateTag string
}

// NewRouter builds and returns the main http.Handler with all routes and middleware.
// ctx controls the lifetime of background goroutines (rate-limiter sweepers); it
// should be cancelled during application shutdown after the HTTP server drains.
func NewRouter(ctx context.Context, cfg RouterConfig) http.Handler {
	mux := http.NewServeMux()

	// ── Handlers ──────────────────────────────────────────────────────────────
	authH := handlers.NewAuthHandler(cfg.AuthSvc, cfg.Renderer, cfg.Secure, cfg.TrustedProxyCount)
	sessH := handlers.NewSessionHandler(cfg.UserSvc, cfg.Renderer, cfg.Secure)
	profileH := handlers.NewProfileHandler(cfg.AuthSvc, cfg.UserSvc, cfg.Renderer, cfg.Secure)
	photoH := handlers.NewPhotoHandler(cfg.PhotoSvc, cfg.Renderer)
	designH := handlers.NewDesignHandler(cfg.DesignSvc, cfg.Renderer).WithAmazonTag(cfg.AmazonAssociateTag)
	catalogH := handlers.NewCatalogHandler(cfg.Renderer)

	// ── Rate limiters ─────────────────────────────────────────────────────────
	// Each limiter spawns a sweep goroutine that exits when ctx is cancelled.
	ipKey := middleware.IPKeyFunc(cfg.TrustedProxyCount)
	loginRL := middleware.NewRateLimiter(ctx, 5, 15*time.Minute, ipKey)
	registerRL := middleware.NewRateLimiter(ctx, 3, time.Hour, ipKey)
	refreshRL := middleware.NewRateLimiter(ctx, 10, time.Minute, middleware.CookieRefreshTokenKeyFunc)
	// Per-IP volume cap only. The per-address cap (3/hr) is owned by
	// AuthService.RequestPasswordReset, counted in the database.
	forgotRL := middleware.NewRateLimiter(ctx, 10, time.Hour, ipKey)
	resetRL := middleware.NewRateLimiter(ctx, 5, time.Hour, ipKey)
	uploadRL := middleware.NewRateLimiter(ctx, 30, time.Hour, ipKey)

	authMW := middleware.Authenticate(cfg.UserSvc, cfg.JWTSecret)
	verifiedMW := func(h http.Handler) http.Handler { return authMW(middleware.RequireEmailVerified(h)) }

	// ── Static assets ─────────────────────────────────────────────────────────
	staticFS, _ := fs.Sub(web.FS, "static")
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(staticFS)))

	// ── Public routes ─────────────────────────────────────────────────────────
	mux.HandleFunc("GET /health", handlers.HandleLiveness)
	mux.HandleFunc("GET /ready", handlers.HandleReadiness(cfg.Pool))

	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		// Only send the user to the dashboard if they present a genuinely valid
		// access token; a stale or malformed cookie should land on /login rather
		// than bouncing through a protected route.
		if cookie, err := r.Cookie("access_token"); err == nil && cookie.Value != "" {
			if _, vErr := auth.ValidateAccessToken(cookie.Value, cfg.JWTSecret); vErr == nil {
				http.Redirect(w, r, "/dashboard", http.StatusFound)
				return
			}
		}
		http.Redirect(w, r, "/login", http.StatusFound)
	})
	mux.HandleFunc("GET /login", authH.LoginPage)
	mux.HandleFunc("GET /register", authH.RegisterPage)
	mux.HandleFunc("GET /forgot-password", authH.ForgotPasswordPage)
	mux.HandleFunc("GET /reset-password", authH.ResetPasswordPage)
	mux.HandleFunc("GET /verify-email", authH.VerifyEmailPage)

	mux.Handle("POST /auth/login", loginRL.Middleware(http.HandlerFunc(authH.Login)))
	mux.Handle("POST /auth/register", registerRL.Middleware(http.HandlerFunc(authH.Register)))
	mux.Handle("POST /auth/refresh", refreshRL.Middleware(http.HandlerFunc(authH.Refresh)))
	mux.Handle("POST /auth/forgot-password", forgotRL.Middleware(http.HandlerFunc(authH.ForgotPassword)))
	mux.Handle("POST /auth/reset-password", resetRL.Middleware(http.HandlerFunc(authH.ResetPassword)))

	// ── Protected routes ──────────────────────────────────────────────────────
	mux.Handle("POST /auth/logout", authMW(http.HandlerFunc(authH.Logout)))
	mux.Handle("POST /auth/resend-verification", authMW(http.HandlerFunc(authH.ResendVerification)))

	// Email verification: public GET so users can click directly from their inbox.
	mux.HandleFunc("GET /auth/verify-email", authH.VerifyEmail)
	mux.Handle("GET /auth/sessions", verifiedMW(http.HandlerFunc(sessH.ListSessions)))
	mux.Handle("DELETE /auth/sessions/{id}", verifiedMW(http.HandlerFunc(sessH.RevokeSession)))

	mux.Handle("GET /profile", verifiedMW(http.HandlerFunc(profileH.ProfilePage)))
	mux.Handle("POST /profile/change-password", verifiedMW(http.HandlerFunc(profileH.ChangePassword)))
	mux.Handle("POST /profile/delete", verifiedMW(http.HandlerFunc(profileH.DeleteAccount)))

	mux.Handle("GET /dashboard", verifiedMW(http.HandlerFunc(photoH.Dashboard)))

	mux.Handle("GET /catalog", verifiedMW(http.HandlerFunc(catalogH.Page)))

	mux.Handle("POST /photos", uploadRL.Middleware(verifiedMW(http.HandlerFunc(photoH.Upload))))
	mux.Handle("GET /photos/{id}", verifiedMW(http.HandlerFunc(photoH.Serve)))
	mux.Handle("DELETE /photos/{id}", verifiedMW(http.HandlerFunc(photoH.Delete)))

	mux.Handle("GET /photos/{id}/designs", verifiedMW(http.HandlerFunc(designH.List)))
	mux.Handle("POST /photos/{id}/designs", verifiedMW(http.HandlerFunc(designH.Create)))
	mux.Handle("GET /designs/{id}", verifiedMW(http.HandlerFunc(designH.Editor)))
	mux.Handle("PUT /designs/{id}", verifiedMW(http.HandlerFunc(designH.SavePlacements)))
	mux.Handle("POST /designs/{id}/preview", verifiedMW(http.HandlerFunc(designH.Preview)))
	mux.Handle("POST /designs/{id}/shopping-list", verifiedMW(http.HandlerFunc(designH.ShoppingList)))

	// ── Global middleware chain ───────────────────────────────────────────────
	// BodyLimit is innermost so it wraps r.Body before any handler reads it.
	// Photo uploads get the photo size cap plus headroom for multipart framing.
	return middleware.RequestID(
		middleware.Logging(
			middleware.SecurityHeaders(cfg.Secure,
				middleware.BodyLimitWithOverrides(middleware.DefaultMaxBodyBytes, map[string]int64{
					"POST /photos": cfg.PhotoSvc.MaxBytes() + middleware.DefaultMaxBodyBytes,
				})(mux),
			),
		),
	)
}
