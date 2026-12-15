package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/crypto/bcrypt"

	"github.com/softsrv/light-party/internal/auth"
	"github.com/softsrv/light-party/internal/db"
	"github.com/softsrv/light-party/internal/users"
)

// Login authenticates a user and returns a token pair.
func (s *AuthService) Login(ctx context.Context, rawEmail, password string, meta DeviceMeta) (TokenResult, error) {
	normalizedEmail := users.NormalizeEmail(rawEmail)

	user, err := s.q.GetUserByEmail(ctx, normalizedEmail)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// Spend comparable time to the real-password path so response
			// latency doesn't reveal whether the email is registered.
			if s.dummyHash != nil {
				_ = bcrypt.CompareHashAndPassword(s.dummyHash, []byte(password))
			}
			return TokenResult{}, ErrInvalidCredentials
		}
		return TokenResult{}, fmt.Errorf("get user: %w", err)
	}

	// Check account lock before anything else.
	if user.LockedUntil.Valid && user.LockedUntil.Time.After(time.Now()) {
		return TokenResult{}, ErrAccountLocked
	}

	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)); err != nil {
		if incrErr := s.q.IncrementFailedLoginAttempts(ctx, user.ID); incrErr != nil {
			slog.Error("increment failed login attempts", "user_id", user.ID, "error", incrErr)
		}
		if user.FailedLoginAttempts+1 >= maxFailedLoginAttempts {
			lockedUntil := time.Now().Add(lockDuration)
			if lockErr := s.q.LockAccount(ctx, db.LockAccountParams{
				ID:          user.ID,
				LockedUntil: pgtype.Timestamptz{Time: lockedUntil, Valid: true},
			}); lockErr != nil {
				slog.Error("lock account", "user_id", user.ID, "error", lockErr)
			}
		}
		return TokenResult{}, ErrInvalidCredentials
	}

	if err := s.q.ResetLoginAttempts(ctx, user.ID); err != nil {
		slog.Error("reset login attempts", "error", err, "user_id", user.ID)
	}

	result, err := s.issueTokenPair(ctx, user.ID, user.Email, meta)
	if err != nil {
		return TokenResult{}, err
	}
	result.EmailVerified = user.EmailVerified
	return result, nil
}

// Logout revokes the given raw refresh token.
func (s *AuthService) Logout(ctx context.Context, rawRefreshToken string) error {
	hash := auth.HashToken(rawRefreshToken)
	rt, err := s.q.GetRefreshTokenByHash(ctx, hash)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return fmt.Errorf("get refresh token: %w", err)
	}
	return s.q.RevokeRefreshToken(ctx, rt.ID)
}

// Refresh validates a raw refresh token, issues a new access token, and returns
// the same refresh token (no rotation). The refresh token's last_used_at and
// device metadata are updated in place.
func (s *AuthService) Refresh(ctx context.Context, rawRefreshToken string, meta DeviceMeta) (TokenResult, error) {
	hash := auth.HashToken(rawRefreshToken)

	rt, err := s.q.GetRefreshTokenByHash(ctx, hash)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return TokenResult{}, ErrTokenNotFound
		}
		return TokenResult{}, fmt.Errorf("get refresh token: %w", err)
	}

	if rt.RevokedAt.Valid {
		return TokenResult{}, ErrTokenRevoked
	}

	if rt.ExpiresAt.Time.Before(time.Now()) {
		return TokenResult{}, ErrTokenExpired
	}

	user, err := s.q.GetUserByID(ctx, rt.UserID)
	if err != nil {
		return TokenResult{}, fmt.Errorf("get user: %w", err)
	}

	if err := s.q.UpdateRefreshTokenLastUsed(ctx, db.UpdateRefreshTokenLastUsedParams{
		ID:         rt.ID,
		DeviceName: pgtype.Text{String: meta.DeviceName, Valid: meta.DeviceName != ""},
		IpAddress:  meta.IPAddress,
		UserAgent:  pgtype.Text{String: meta.UserAgent, Valid: meta.UserAgent != ""},
	}); err != nil {
		slog.Error("update refresh token last used", "token_id", rt.ID, "error", err)
	}

	tp, err := auth.IssueAccessToken(user.ID, user.Email, s.cfg.JWTSecret, s.cfg.AccessExpiry)
	if err != nil {
		return TokenResult{}, fmt.Errorf("issue access token: %w", err)
	}

	return TokenResult{
		AccessToken:        tp.AccessToken,
		AccessTokenExpiry:  tp.ExpiresAt,
		RefreshToken:       rawRefreshToken,
		RefreshTokenExpiry: rt.ExpiresAt.Time,
	}, nil
}

func (s *AuthService) issueTokenPair(
	ctx context.Context,
	userID uuid.UUID,
	userEmail string,
	meta DeviceMeta,
) (TokenResult, error) {
	tp, err := auth.IssueAccessToken(userID, userEmail, s.cfg.JWTSecret, s.cfg.AccessExpiry)
	if err != nil {
		return TokenResult{}, fmt.Errorf("issue access token: %w", err)
	}

	rawRefresh, hashedRefresh, err := auth.GenerateRefreshToken()
	if err != nil {
		return TokenResult{}, fmt.Errorf("generate refresh token: %w", err)
	}

	newID, err := uuid.NewV7()
	if err != nil {
		return TokenResult{}, fmt.Errorf("generate token id: %w", err)
	}
	expiresAt := time.Now().Add(s.cfg.RefreshExpiry)

	_, err = s.q.InsertRefreshToken(ctx, db.InsertRefreshTokenParams{
		ID:         newID,
		UserID:     userID,
		TokenHash:  hashedRefresh,
		DeviceName: pgtype.Text{String: meta.DeviceName, Valid: meta.DeviceName != ""},
		IpAddress:  meta.IPAddress,
		UserAgent:  pgtype.Text{String: meta.UserAgent, Valid: meta.UserAgent != ""},
		ExpiresAt:  pgtype.Timestamptz{Time: expiresAt, Valid: true},
	})
	if err != nil {
		return TokenResult{}, fmt.Errorf("insert refresh token: %w", err)
	}

	return TokenResult{
		AccessToken:        tp.AccessToken,
		AccessTokenExpiry:  tp.ExpiresAt,
		RefreshToken:       rawRefresh,
		RefreshTokenExpiry: expiresAt,
	}, nil
}
