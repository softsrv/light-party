package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/softsrv/light-party/internal/db"
	"github.com/softsrv/light-party/internal/storage"
)

// UserService handles user-related business logic.
type UserService struct {
	q     *db.Queries
	blobs storage.BlobStore
}

// NewUserService constructs a UserService. blobs is where user photos live, so
// deleting an account can remove the files as well as the rows.
func NewUserService(q *db.Queries, blobs storage.BlobStore) *UserService {
	return &UserService{q: q, blobs: blobs}
}

// GetByID fetches a user by ID.
func (s *UserService) GetByID(ctx context.Context, id uuid.UUID) (db.User, error) {
	user, err := s.q.GetUserByID(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return db.User{}, ErrUserNotFound
		}
		return db.User{}, fmt.Errorf("get user by id: %w", err)
	}
	return user, nil
}

// ListSessions returns all active refresh tokens for a user.
func (s *UserService) ListSessions(ctx context.Context, userID uuid.UUID) ([]db.RefreshToken, error) {
	sessions, err := s.q.ListActiveRefreshTokensByUserID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	return sessions, nil
}

// DeleteAccount permanently deletes the user and all associated data. Rows go
// via ON DELETE CASCADE; photo files are removed from blob storage afterwards.
func (s *UserService) DeleteAccount(ctx context.Context, userID uuid.UUID) error {
	photos, err := s.q.ListPhotosByUserID(ctx, userID)
	if err != nil {
		return fmt.Errorf("list photos for deletion: %w", err)
	}
	if err := s.q.DeleteUserByID(ctx, userID); err != nil {
		return fmt.Errorf("delete account: %w", err)
	}
	for _, p := range photos {
		if err := s.blobs.Delete(ctx, p.StorageKey); err != nil {
			slog.WarnContext(ctx, "delete photo blob for deleted account", "key", p.StorageKey, "error", err)
		}
	}
	return nil
}

// RevokeSession revokes a specific refresh token, enforcing ownership.
// It returns the revoked token so the caller can determine whether it was the
// caller's own active session.
func (s *UserService) RevokeSession(ctx context.Context, userID, tokenID uuid.UUID) (db.RefreshToken, error) {
	rt, err := s.q.GetRefreshTokenByID(ctx, tokenID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return db.RefreshToken{}, ErrTokenNotFound
		}
		return db.RefreshToken{}, fmt.Errorf("get session: %w", err)
	}

	// Authorization check: the token must belong to the requesting user.
	if rt.UserID != userID {
		return db.RefreshToken{}, ErrForbidden
	}

	return rt, s.q.RevokeRefreshToken(ctx, tokenID)
}
