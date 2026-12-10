package app

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/softsrv/light-party/internal/db"
	"github.com/softsrv/light-party/internal/storage"
)

// allowedPhotoTypes maps sniffed content types to the file extension used in
// the storage key. The type is detected from the bytes, never trusted from the
// client's Content-Type header or filename.
var allowedPhotoTypes = map[string]string{
	"image/jpeg": ".jpg",
	"image/png":  ".png",
	"image/webp": ".webp",
}

// PhotoQuerier is the subset of db.Querier the photo service needs.
type PhotoQuerier interface {
	CreatePhoto(ctx context.Context, arg db.CreatePhotoParams) (db.Photo, error)
	ListPhotosByUserID(ctx context.Context, userID uuid.UUID) ([]db.Photo, error)
	CountPhotosByUserID(ctx context.Context, userID uuid.UUID) (int64, error)
	GetPhotoForUser(ctx context.Context, arg db.GetPhotoForUserParams) (db.Photo, error)
	DeletePhotoForUser(ctx context.Context, arg db.DeletePhotoForUserParams) (db.Photo, error)
}

// PhotoServiceConfig holds photo upload limits.
type PhotoServiceConfig struct {
	MaxBytes   int64 // per-photo size cap
	MaxPerUser int64 // number of photos a user may keep
}

// PhotoService stores user photos: metadata in Postgres, bytes in a BlobStore.
type PhotoService struct {
	q     PhotoQuerier
	blobs storage.BlobStore
	cfg   PhotoServiceConfig
}

// NewPhotoService constructs a PhotoService.
func NewPhotoService(q PhotoQuerier, blobs storage.BlobStore, cfg PhotoServiceConfig) *PhotoService {
	return &PhotoService{q: q, blobs: blobs, cfg: cfg}
}

// MaxBytes returns the configured per-photo size cap.
func (s *PhotoService) MaxBytes() int64 { return s.cfg.MaxBytes }

// Upload validates r as an image and stores it for userID.
func (s *PhotoService) Upload(ctx context.Context, userID uuid.UUID, r io.Reader) (Photo, error) {
	count, err := s.q.CountPhotosByUserID(ctx, userID)
	if err != nil {
		return Photo{}, fmt.Errorf("count photos: %w", err)
	}
	if count >= s.cfg.MaxPerUser {
		return Photo{}, ErrPhotoLimitReached
	}

	// Sniff the type from the first 512 bytes without consuming them.
	br := bufio.NewReaderSize(r, 512)
	head, err := br.Peek(512)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, bufio.ErrBufferFull) {
		return Photo{}, fmt.Errorf("read photo: %w", err)
	}
	contentType := http.DetectContentType(head)
	ext, ok := allowedPhotoTypes[contentType]
	if !ok {
		return Photo{}, ErrPhotoUnsupported
	}

	id, err := uuid.NewV7()
	if err != nil {
		return Photo{}, fmt.Errorf("generate photo id: %w", err)
	}
	key := fmt.Sprintf("users/%s/%s%s", userID, id, ext)

	// Read at most MaxBytes+1 so we can tell "exactly at the limit" from "over".
	counter := &countingReader{r: io.LimitReader(br, s.cfg.MaxBytes+1)}
	if err := s.blobs.Put(ctx, key, counter); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return Photo{}, ErrPhotoTooLarge
		}
		return Photo{}, fmt.Errorf("store photo: %w", err)
	}
	if counter.n > s.cfg.MaxBytes {
		s.deleteBlob(ctx, key)
		return Photo{}, ErrPhotoTooLarge
	}

	photo, err := s.q.CreatePhoto(ctx, db.CreatePhotoParams{
		ID:          id,
		UserID:      userID,
		StorageKey:  key,
		ContentType: contentType,
		SizeBytes:   counter.n,
	})
	if err != nil {
		s.deleteBlob(ctx, key)
		return Photo{}, fmt.Errorf("record photo: %w", err)
	}
	return photoFromDB(photo), nil
}

// List returns userID's photos, newest first.
func (s *PhotoService) List(ctx context.Context, userID uuid.UUID) ([]Photo, error) {
	photos, err := s.q.ListPhotosByUserID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list photos: %w", err)
	}
	result := make([]Photo, 0, len(photos))
	for _, photo := range photos {
		result = append(result, photoFromDB(photo))
	}
	return result, nil
}

// Open returns a photo's metadata and bytes, enforcing ownership: a photo that
// belongs to someone else is reported as not found.
func (s *PhotoService) Open(ctx context.Context, userID, photoID uuid.UUID) (Photo, io.ReadCloser, error) {
	photo, err := s.q.GetPhotoForUser(ctx, db.GetPhotoForUserParams{ID: photoID, UserID: userID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Photo{}, nil, ErrPhotoNotFound
		}
		return Photo{}, nil, fmt.Errorf("get photo: %w", err)
	}
	rc, err := s.blobs.Open(ctx, photo.StorageKey)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return Photo{}, nil, ErrPhotoNotFound
		}
		return Photo{}, nil, err
	}
	return photoFromDB(photo), rc, nil
}

// Delete removes one of userID's photos.
func (s *PhotoService) Delete(ctx context.Context, userID, photoID uuid.UUID) error {
	photo, err := s.q.DeletePhotoForUser(ctx, db.DeletePhotoForUserParams{ID: photoID, UserID: userID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPhotoNotFound
		}
		return fmt.Errorf("delete photo: %w", err)
	}
	s.deleteBlob(ctx, photo.StorageKey)
	return nil
}

// deleteBlob removes a blob, logging rather than failing: the DB row is the
// source of truth, so an orphaned blob is harmless clutter, not a broken state.
func (s *PhotoService) deleteBlob(ctx context.Context, key string) {
	if err := s.blobs.Delete(ctx, key); err != nil {
		slog.WarnContext(ctx, "delete photo blob", "key", key, "error", err)
	}
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}
