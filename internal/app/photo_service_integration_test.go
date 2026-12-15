//go:build integration

package app_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/db"
	"github.com/softsrv/light-party/internal/storage"
)

// TestIntegration_PhotoUploadAllowList drives PhotoService.Upload against the
// real migrated photos table: every allow-list member is stored and recorded,
// and a type outside it is refused with nothing recorded.
func TestIntegration_PhotoUploadAllowList(t *testing.T) {
	pool := testDB(t)
	ctx := context.Background()
	queries := db.New(pool)
	blobs, err := storage.NewLocalDisk(t.TempDir())
	if err != nil {
		t.Fatalf("open test storage: %v", err)
	}
	defer blobs.Close()
	svc := app.NewPhotoService(queries, blobs, app.PhotoServiceConfig{MaxBytes: 1 << 20, MaxPerUser: 10})

	userID := uuid.New()
	if _, err := queries.CreateUser(ctx, db.CreateUserParams{ID: userID, Email: userID.String() + "@example.com", PasswordHash: "unused"}); err != nil {
		t.Fatalf("create user: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, "DELETE FROM users WHERE id = $1", userID) })

	samples := map[string][]byte{
		"image/jpeg": {0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F'},
		"image/png":  testPNG(t),
		"image/webp": []byte("RIFF\x00\x00\x00\x00WEBPVP8 "),
	}
	for _, contentType := range strings.Split(svc.PhotoAccept(), ",") {
		t.Run(contentType, func(t *testing.T) {
			data, ok := samples[contentType]
			if !ok {
				t.Fatalf("no sample bytes for allowed type %q: add one", contentType)
			}
			photo, err := svc.Upload(ctx, userID, bytes.NewReader(data))
			if err != nil {
				t.Fatalf("Upload(%s): %v", contentType, err)
			}
			row, err := queries.GetPhotoForUser(ctx, db.GetPhotoForUserParams{ID: photo.ID, UserID: userID})
			if err != nil {
				t.Fatalf("stored row: %v", err)
			}
			if row.ContentType != contentType || row.SizeBytes != int64(len(data)) {
				t.Fatalf("row type=%q size=%d, want %q %d", row.ContentType, row.SizeBytes, contentType, len(data))
			}
		})
	}

	before, err := queries.CountPhotosByUserID(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"gif": []byte("GIF89a\x01\x00\x01\x00"), "text": []byte("not an image")} {
		if _, err := svc.Upload(ctx, userID, bytes.NewReader(data)); !errors.Is(err, app.ErrPhotoUnsupported) {
			t.Errorf("%s: got %v, want ErrPhotoUnsupported", name, err)
		}
	}
	after, err := queries.CountPhotosByUserID(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Errorf("rejected uploads recorded rows: %d -> %d", before, after)
	}
}
