//go:build integration

package app_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/auth"
	"github.com/softsrv/light-party/internal/db"
	"github.com/softsrv/light-party/internal/storage"
)

func TestUserService_RevokeSession(t *testing.T) {
	pool := testDB(t)
	ctx := context.Background()
	queries := db.New(pool)
	blobs, err := storage.NewLocalDisk(t.TempDir())
	if err != nil {
		t.Fatalf("open test storage: %v", err)
	}
	defer blobs.Close()
	users := app.NewUserService(queries, blobs)

	ownerID := uuid.New()
	owner, err := queries.CreateUser(ctx, db.CreateUserParams{ID: ownerID, Email: ownerID.String() + "@example.com", PasswordHash: "unused"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	foreignID := uuid.New()
	foreign, err := queries.CreateUser(ctx, db.CreateUserParams{ID: foreignID, Email: foreignID.String() + "@example.com", PasswordHash: "unused"})
	if err != nil {
		t.Fatalf("create foreign user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, "DELETE FROM users WHERE id = ANY($1)", []uuid.UUID{owner.ID, foreign.ID})
	})

	var tokens [3]struct {
		id  uuid.UUID
		raw string
	}
	for i := range tokens {
		raw, hash, err := auth.GenerateRefreshToken()
		if err != nil {
			t.Fatalf("generate token: %v", err)
		}
		id := uuid.New()
		if _, err := queries.InsertRefreshToken(ctx, db.InsertRefreshTokenParams{ID: id, UserID: owner.ID, TokenHash: hash, ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true}}); err != nil {
			t.Fatalf("insert owner session: %v", err)
		}
		tokens[i].id = id
		tokens[i].raw = raw
	}
	foreignRaw, foreignHash, err := auth.GenerateRefreshToken()
	if err != nil {
		t.Fatalf("generate foreign token: %v", err)
	}
	foreignTokenID := uuid.New()
	if _, err := queries.InsertRefreshToken(ctx, db.InsertRefreshTokenParams{ID: foreignTokenID, UserID: foreign.ID, TokenHash: foreignHash, ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true}}); err != nil {
		t.Fatalf("insert foreign session: %v", err)
	}

	_, current, err := users.RevokeSession(ctx, owner.ID, tokens[0].id, tokens[0].raw)
	if err != nil || !current {
		t.Fatalf("matching revoke current=%v err=%v, want true/nil", current, err)
	}
	_, current, err = users.RevokeSession(ctx, owner.ID, tokens[1].id, tokens[2].raw)
	if err != nil || current {
		t.Fatalf("nonmatching revoke current=%v err=%v, want false/nil", current, err)
	}
	if _, current, err := users.RevokeSession(ctx, owner.ID, tokens[2].id, ""); err != nil || current {
		t.Fatalf("absent cookie revoke current=%v err=%v, want false/nil", current, err)
	}
	for _, token := range tokens {
		row, err := queries.GetRefreshTokenByID(ctx, token.id)
		if err != nil || !row.RevokedAt.Valid {
			t.Errorf("owner session %s revoked=%v err=%v, want revoked/nil", token.id, row.RevokedAt.Valid, err)
		}
	}
	missingID := uuid.New()
	if _, current, err := users.RevokeSession(ctx, owner.ID, missingID, tokens[0].raw); err != app.ErrTokenNotFound || current {
		t.Fatalf("missing revoke current=%v err=%v, want false/ErrTokenNotFound", current, err)
	}
	if _, current, err := users.RevokeSession(ctx, owner.ID, foreignTokenID, foreignRaw); err != app.ErrForbidden || current {
		t.Fatalf("foreign revoke current=%v err=%v, want false/ErrForbidden", current, err)
	}
	row, err := queries.GetRefreshTokenByID(ctx, foreignTokenID)
	if err != nil || row.RevokedAt.Valid {
		t.Fatalf("foreign session revoked=%v err=%v, want active/nil", row.RevokedAt.Valid, err)
	}
}
