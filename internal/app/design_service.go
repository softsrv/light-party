package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/softsrv/light-party/internal/db"
)

// MaxDesignNameLength is the maximum number of Unicode code points in a trimmed name.
const MaxDesignNameLength = 100

// DesignQuerier is the database API required by DesignService.
type DesignQuerier interface {
	CreateDesign(context.Context, db.CreateDesignParams) (db.Design, error)
	GetDesignForUser(context.Context, db.GetDesignForUserParams) (db.Design, error)
	GetPhotoForUser(context.Context, db.GetPhotoForUserParams) (db.Photo, error)
	ListDesignsByPhoto(context.Context, db.ListDesignsByPhotoParams) ([]db.Design, error)
}

// DesignService manages the current user's designs.
type DesignService struct {
	queries DesignQuerier
}

func NewDesignService(queries DesignQuerier) *DesignService {
	return &DesignService{queries: queries}
}

func normalizeDesignName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || !utf8.ValidString(name) || strings.ContainsRune(name, 0) || utf8.RuneCountInString(name) > MaxDesignNameLength {
		return "", ErrDesignInvalid
	}
	return name, nil
}

// Create adds a design to an owned photo. Replaying a submission key returns
// the existing design for that photo, leaving its name and layout unchanged.
func (s *DesignService) Create(ctx context.Context, userID, photoID, submissionKey uuid.UUID, name string) (db.Design, error) {
	name, err := normalizeDesignName(name)
	if err != nil || submissionKey == uuid.Nil {
		return db.Design{}, ErrDesignInvalid
	}
	design, err := s.queries.CreateDesign(ctx, db.CreateDesignParams{
		UserID: userID, PhotoID: photoID, Name: name, SubmissionKey: submissionKey,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return db.Design{}, ErrDesignNotFound
	}
	// A deletion racing the INSERT's photo SELECT can surface via a foreign key.
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" &&
		(pgErr.ConstraintName == "designs_photo_owner_fkey" || pgErr.ConstraintName == "designs_user_id_fkey") {
		return db.Design{}, ErrDesignNotFound
	}
	if err != nil {
		return db.Design{}, fmt.Errorf("create design: %w", err)
	}
	return design, nil
}

// Get returns an owned design, or ErrDesignNotFound if it is missing or foreign.
func (s *DesignService) Get(ctx context.Context, userID, designID uuid.UUID) (db.Design, error) {
	design, err := s.queries.GetDesignForUser(ctx, db.GetDesignForUserParams{ID: designID, UserID: userID})
	if errors.Is(err, pgx.ErrNoRows) {
		return db.Design{}, ErrDesignNotFound
	}
	if err != nil {
		return db.Design{}, fmt.Errorf("get design: %w", err)
	}
	return design, nil
}

// List returns the user's designs for a photo. An owned photo may have no designs.
func (s *DesignService) List(ctx context.Context, userID, photoID uuid.UUID) ([]db.Design, error) {
	_, err := s.queries.GetPhotoForUser(ctx, db.GetPhotoForUserParams{ID: photoID, UserID: userID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrDesignNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get design photo: %w", err)
	}
	designs, err := s.queries.ListDesignsByPhoto(ctx, db.ListDesignsByPhotoParams{UserID: userID, PhotoID: photoID})
	if err != nil {
		return nil, fmt.Errorf("list designs: %w", err)
	}
	return designs, nil
}
