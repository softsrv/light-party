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
	"github.com/softsrv/light-party/internal/email"
	"github.com/softsrv/light-party/internal/users"
)

// Register creates a new user account and sends an email verification code.
func (s *AuthService) Register(ctx context.Context, rawEmail, password string) (User, error) {
	normalizedEmail := users.NormalizeEmail(rawEmail)
	if err := users.ValidateEmail(normalizedEmail); err != nil {
		return User{}, err
	}
	if err := users.ValidatePassword(password, s.cfg.PasswordMinLen); err != nil {
		return User{}, err
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(password), s.cfg.BCryptCost)
	if err != nil {
		return User{}, fmt.Errorf("hash password: %w", err)
	}

	id, err := uuid.NewV7()
	if err != nil {
		return User{}, fmt.Errorf("generate user id: %w", err)
	}

	user, err := s.q.CreateUser(ctx, db.CreateUserParams{
		ID:           id,
		Email:        normalizedEmail,
		PasswordHash: string(hash),
	})
	if err != nil {
		return User{}, fmt.Errorf("create user: %w", err)
	}

	s.goSend(func() {
		if sendErr := s.sendVerificationEmail(context.Background(), user); sendErr != nil {
			slog.Error("send verification code", "error", sendErr, "user_id", user.ID)
		}
	})

	return userFromDB(user), nil
}

// VerifyEmail validates a raw verification token from a link, marks the user's
// email as verified, and issues a token pair so the click auto-logs them in.
func (s *AuthService) VerifyEmail(ctx context.Context, rawToken string, meta DeviceMeta) (TokenResult, error) {
	hash := auth.HashToken(rawToken)
	record, err := s.q.GetVerificationCodeByTokenHash(ctx, hash)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return TokenResult{}, ErrTokenNotFound
		}
		return TokenResult{}, fmt.Errorf("get verification code: %w", err)
	}
	if record.UsedAt.Valid {
		return TokenResult{}, ErrTokenUsed
	}
	if record.ExpiresAt.Time.Before(time.Now()) {
		return TokenResult{}, ErrTokenExpired
	}
	if err := s.q.MarkVerificationCodeUsed(ctx, record.ID); err != nil {
		return TokenResult{}, fmt.Errorf("mark code used: %w", err)
	}
	if err := s.q.SetEmailVerified(ctx, record.UserID); err != nil {
		return TokenResult{}, fmt.Errorf("set email verified: %w", err)
	}
	user, err := s.q.GetUserByID(ctx, record.UserID)
	if err != nil {
		return TokenResult{}, fmt.Errorf("get user: %w", err)
	}
	result, err := s.issueTokenPair(ctx, user.ID, user.Email, meta)
	if err != nil {
		return TokenResult{}, err
	}
	result.EmailVerified = true
	return result, nil
}

// ResendVerification issues a fresh verification code if rate limit not exceeded.
func (s *AuthService) ResendVerification(ctx context.Context, userID uuid.UUID) error {
	user, err := s.q.GetUserByID(ctx, userID)
	if err != nil {
		return fmt.Errorf("get user: %w", err)
	}
	if user.EmailVerified {
		return ErrEmailAlreadyVerified
	}

	count, err := s.q.CountRecentVerificationCodesByUserID(ctx, userID)
	if err != nil {
		return fmt.Errorf("count codes: %w", err)
	}
	if count >= 3 {
		oldest, oldestErr := s.q.GetOldestRecentVerificationCode(ctx, userID)
		retryAt := time.Now().Add(time.Hour)
		if oldestErr == nil && oldest.Valid {
			retryAt = oldest.Time.Add(time.Hour)
		}
		return RateLimitedError{RetryAt: retryAt}
	}

	return s.sendVerificationEmail(ctx, user)
}

func (s *AuthService) sendVerificationEmail(ctx context.Context, user db.User) error {
	rawToken, hashedToken, err := auth.GenerateVerificationToken()
	if err != nil {
		return fmt.Errorf("generate verification token: %w", err)
	}

	id, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("generate code id: %w", err)
	}
	_, err = s.q.InsertEmailVerificationCode(ctx, db.InsertEmailVerificationCodeParams{
		ID:        id,
		UserID:    user.ID,
		TokenHash: hashedToken,
		ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(24 * time.Hour), Valid: true},
	})
	if err != nil {
		return fmt.Errorf("insert verification code: %w", err)
	}

	verifyURL := fmt.Sprintf("%s/auth/verify-email?token=%s", s.cfg.AppBaseURL, rawToken)
	subj, htmlBody, text := email.VerificationEmail(s.cfg.AppName, verifyURL)
	return s.mailer.Send(user.Email, subj, htmlBody, text)
}
