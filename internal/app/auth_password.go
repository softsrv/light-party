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

// RequestPasswordReset sends a reset email if the address exists.
// Always returns nil to prevent email enumeration.
func (s *AuthService) RequestPasswordReset(ctx context.Context, rawEmail string) error {
	normalizedEmail := users.NormalizeEmail(rawEmail)

	user, err := s.q.GetUserByEmail(ctx, normalizedEmail)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return fmt.Errorf("get user: %w", err)
	}

	rawToken, hashedToken, err := auth.GenerateResetToken()
	if err != nil {
		return fmt.Errorf("generate reset token: %w", err)
	}
	id, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("generate token id: %w", err)
	}

	issued, err := s.issueCappedResetToken(ctx, normalizedEmail, db.InsertPasswordResetTokenParams{
		ID:        id,
		UserID:    user.ID,
		TokenHash: hashedToken,
		ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true},
	})
	if err != nil {
		return err
	}
	if !issued {
		return nil
	}

	resetURL := fmt.Sprintf("%s/reset-password?token=%s", s.cfg.AppBaseURL, rawToken)
	subj, html, text := email.PasswordResetEmail(s.cfg.AppName, resetURL)
	s.goSend(func() {
		if sendErr := s.mailer.Send(normalizedEmail, subj, html, text); sendErr != nil {
			slog.Error("send reset email", "error", sendErr, "user_id", user.ID)
		}
	})

	return nil
}

// issueCappedResetToken decides the per-address cap and inserts the token as
// one serialized step: inside one transaction it takes a per-address advisory
// lock, counts the address's resets in the last hour and inserts only when
// under passwordResetsPerHour. Overlapping requests for one address wait on
// the lock, so they cannot both see the same count. issued is false when the
// address is at the cap.
func (s *AuthService) issueCappedResetToken(ctx context.Context, normalizedEmail string, arg db.InsertPasswordResetTokenParams) (issued bool, err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	qtx := s.q.WithTx(tx)
	if err := qtx.LockPasswordResetsForEmail(ctx, normalizedEmail); err != nil {
		return false, fmt.Errorf("lock resets: %w", err)
	}
	count, err := qtx.CountRecentPasswordResetsByEmail(ctx, normalizedEmail)
	if err != nil {
		return false, fmt.Errorf("count resets: %w", err)
	}
	if count >= passwordResetsPerHour {
		return false, nil
	}
	if _, err := qtx.InsertPasswordResetToken(ctx, arg); err != nil {
		return false, fmt.Errorf("insert reset token: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit: %w", err)
	}
	return true, nil
}

// CompletePasswordReset validates the token and updates the user's password.
func (s *AuthService) CompletePasswordReset(ctx context.Context, rawToken, newPassword string) error {
	if err := users.ValidatePassword(newPassword, s.cfg.PasswordMinLen); err != nil {
		return err
	}

	hashedToken := auth.HashToken(rawToken)
	prt, err := s.q.GetPasswordResetTokenByHash(ctx, hashedToken)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrTokenNotFound
		}
		return fmt.Errorf("get reset token: %w", err)
	}
	if prt.UsedAt.Valid {
		return ErrTokenUsed
	}
	if prt.ExpiresAt.Time.Before(time.Now()) {
		return ErrTokenExpired
	}

	newHash, err := bcrypt.GenerateFromPassword([]byte(newPassword), s.cfg.BCryptCost)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	qtx := s.q.WithTx(tx)
	if err := qtx.UpdatePasswordHash(ctx, db.UpdatePasswordHashParams{
		ID:           prt.UserID,
		PasswordHash: string(newHash),
	}); err != nil {
		return fmt.Errorf("update password: %w", err)
	}
	if err := qtx.MarkPasswordResetTokenUsed(ctx, prt.ID); err != nil {
		return fmt.Errorf("mark token used: %w", err)
	}
	if err := qtx.RevokeAllUserRefreshTokens(ctx, prt.UserID); err != nil {
		return fmt.Errorf("revoke sessions: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}

	user, userErr := s.q.GetUserByID(ctx, prt.UserID)
	if userErr != nil {
		slog.Error("get user after password reset", "user_id", prt.UserID, "error", userErr)
	} else {
		subj, html, text := email.PasswordChangedEmail(s.cfg.AppName)
		s.goSend(func() {
			if sendErr := s.mailer.Send(user.Email, subj, html, text); sendErr != nil {
				slog.Error("send password changed email", "error", sendErr, "user_id", user.ID)
			}
		})
	}

	return nil
}

// ChangePassword verifies the current password and replaces it with a new one.
func (s *AuthService) ChangePassword(ctx context.Context, userID uuid.UUID, currentPassword, newPassword string) error {
	user, err := s.q.GetUserByID(ctx, userID)
	if err != nil {
		return fmt.Errorf("get user: %w", err)
	}

	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(currentPassword)); err != nil {
		return ErrInvalidCredentials
	}

	if err := users.ValidatePassword(newPassword, s.cfg.PasswordMinLen); err != nil {
		return err
	}

	newHash, err := bcrypt.GenerateFromPassword([]byte(newPassword), s.cfg.BCryptCost)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}

	return s.q.UpdatePasswordHash(ctx, db.UpdatePasswordHashParams{
		ID:           userID,
		PasswordHash: string(newHash),
	})
}
