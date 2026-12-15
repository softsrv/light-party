package app

import (
	"context"
	"log/slog"
	"net/netip"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"

	"github.com/softsrv/light-party/internal/db"
	"github.com/softsrv/light-party/internal/email"
)

const (
	maxFailedLoginAttempts = 10
	lockDuration           = time.Hour

	// passwordResetsPerHour caps reset requests per address; the window is
	// the one hour in CountRecentPasswordResetsByEmail. This is the only
	// counter of the forgot-password per-address cap, decided under a
	// per-address lock by issueCappedResetToken.
	passwordResetsPerHour = 3
)

// DeviceMeta holds metadata captured from the HTTP request.
type DeviceMeta struct {
	DeviceName string
	IPAddress  *netip.Addr
	UserAgent  string
}

// TokenResult is returned after a successful login or token refresh.
type TokenResult struct {
	AccessToken        string
	AccessTokenExpiry  time.Time
	RefreshToken       string
	RefreshTokenExpiry time.Time
	EmailVerified      bool
}

// pgxBeginner is satisfied by *pgxpool.Pool.
type pgxBeginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// AuthServiceConfig holds the configuration for AuthService.
// Using a config struct instead of positional parameters makes call sites
// self-documenting and prevents accidental argument transposition.
type AuthServiceConfig struct {
	JWTSecret      string
	AccessExpiry   time.Duration
	RefreshExpiry  time.Duration
	BCryptCost     int
	PasswordMinLen int
	AppBaseURL     string
	AppName        string
}

// AuthService handles all authentication business logic.
type AuthService struct {
	q      *db.Queries
	pool   pgxBeginner
	mailer email.Mailer
	cfg    AuthServiceConfig

	// dummyHash is compared against the supplied password when the email does
	// not exist, so the login path spends comparable time whether or not the
	// account is real. This closes the timing oracle that would otherwise leak
	// which emails are registered.
	dummyHash []byte

	// wg tracks background email goroutines so Shutdown can drain them cleanly.
	wg sync.WaitGroup
}

// NewAuthService constructs an AuthService with all dependencies injected.
func NewAuthService(q *db.Queries, pool pgxBeginner, mailer email.Mailer, cfg AuthServiceConfig) *AuthService {
	// Precompute a throwaway hash at the configured cost so the no-user login
	// path can perform an equivalent bcrypt comparison. If generation fails we
	// leave it nil; Login handles that by skipping the comparison.
	dummyHash, err := bcrypt.GenerateFromPassword([]byte("timing-equalizer-not-a-real-password"), cfg.BCryptCost)
	if err != nil {
		slog.Error("generate dummy password hash", "error", err)
	}

	return &AuthService{
		q:         q,
		pool:      pool,
		mailer:    mailer,
		cfg:       cfg,
		dummyHash: dummyHash,
	}
}

// PasswordMinLen reports the minimum password length this service enforces.
// Pages read it from here so the form hint and the server check name the same number.
func (s *AuthService) PasswordMinLen() int {
	return s.cfg.PasswordMinLen
}

// Shutdown blocks until all in-flight background email goroutines have finished.
// Call this during application shutdown, after the HTTP server has stopped
// accepting new requests, to avoid cutting off in-progress email deliveries.
func (s *AuthService) Shutdown() {
	s.wg.Wait()
}

// goSend runs fn in a tracked background goroutine. The WaitGroup is incremented
// before launching so that Shutdown() can drain all outstanding sends.
func (s *AuthService) goSend(fn func()) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		fn()
	}()
}
