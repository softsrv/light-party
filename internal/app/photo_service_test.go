package app_test

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/db"
	"github.com/softsrv/light-party/internal/storage"
)

// fakePhotoQuerier is an in-memory stand-in for the photos table.
type fakePhotoQuerier struct {
	mu     sync.Mutex
	photos []db.Photo
}

func (f *fakePhotoQuerier) CreatePhoto(_ context.Context, arg db.CreatePhotoParams) (db.Photo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := db.Photo{ID: arg.ID, UserID: arg.UserID, StorageKey: arg.StorageKey, ContentType: arg.ContentType, SizeBytes: arg.SizeBytes}
	f.photos = append(f.photos, p)
	return p, nil
}

func (f *fakePhotoQuerier) ListPhotosByUserID(_ context.Context, userID uuid.UUID) ([]db.Photo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []db.Photo
	for _, p := range f.photos {
		if p.UserID == userID {
			out = append(out, p)
		}
	}
	return out, nil
}

func (f *fakePhotoQuerier) CountPhotosByUserID(ctx context.Context, userID uuid.UUID) (int64, error) {
	ps, _ := f.ListPhotosByUserID(ctx, userID)
	return int64(len(ps)), nil
}

func (f *fakePhotoQuerier) GetPhotoForUser(_ context.Context, arg db.GetPhotoForUserParams) (db.Photo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.photos {
		if p.ID == arg.ID && p.UserID == arg.UserID {
			return p, nil
		}
	}
	return db.Photo{}, pgx.ErrNoRows
}

func (f *fakePhotoQuerier) DeletePhotoForUser(_ context.Context, arg db.DeletePhotoForUserParams) (db.Photo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, p := range f.photos {
		if p.ID == arg.ID && p.UserID == arg.UserID {
			f.photos = append(f.photos[:i], f.photos[i+1:]...)
			return p, nil
		}
	}
	return db.Photo{}, pgx.ErrNoRows
}

func testPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(1, 1, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func newPhotoService(t *testing.T, cfg app.PhotoServiceConfig) (*app.PhotoService, *fakePhotoQuerier) {
	t.Helper()
	blobs, err := storage.NewLocalDisk(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = blobs.Close() })
	q := &fakePhotoQuerier{}
	return app.NewPhotoService(q, blobs, cfg), q
}

func TestPhotoService_UploadOpenDelete(t *testing.T) {
	svc, q := newPhotoService(t, app.PhotoServiceConfig{MaxBytes: 1 << 20, MaxPerUser: 5})
	ctx := context.Background()
	owner, other := uuid.New(), uuid.New()
	data := testPNG(t)

	photo, err := svc.Upload(ctx, owner, bytes.NewReader(data))
	if err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if photo.ContentType != "image/png" || photo.SizeBytes != int64(len(data)) {
		t.Fatalf("got type=%q size=%d", photo.ContentType, photo.SizeBytes)
	}
	q.mu.Lock()
	var storedKey string
	for _, row := range q.photos {
		if row.ID == photo.ID {
			storedKey = row.StorageKey
			break
		}
	}
	q.mu.Unlock()
	if storedKey == "" {
		t.Fatal("uploaded photo row not found")
	}
	if !strings.HasPrefix(storedKey, "users/"+owner.String()+"/") {
		t.Fatalf("stored key %q not namespaced by user", storedKey)
	}

	_, rc, err := svc.Open(ctx, owner, photo.ID)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	if !bytes.Equal(got, data) {
		t.Fatal("stored bytes differ from upload")
	}

	if _, _, err := svc.Open(ctx, other, photo.ID); !errors.Is(err, app.ErrPhotoNotFound) {
		t.Fatalf("Open by other user: got %v, want ErrPhotoNotFound", err)
	}
	if err := svc.Delete(ctx, other, photo.ID); !errors.Is(err, app.ErrPhotoNotFound) {
		t.Fatalf("Delete by other user: got %v, want ErrPhotoNotFound", err)
	}

	if err := svc.Delete(ctx, owner, photo.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, _, err := svc.Open(ctx, owner, photo.ID); !errors.Is(err, app.ErrPhotoNotFound) {
		t.Fatalf("Open after delete: got %v, want ErrPhotoNotFound", err)
	}
}

func TestPhotoService_UploadAcceptsEveryAllowedType(t *testing.T) {
	ctx := context.Background()
	// Minimal real signatures, as http.DetectContentType sniffs them.
	samples := map[string][]byte{
		"image/jpeg": {0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F'},
		"image/png":  testPNG(t),
		"image/webp": []byte("RIFF\x00\x00\x00\x00WEBPVP8 "),
	}
	accepted := strings.Split(app.PhotoAccept(), ",")
	if len(accepted) != len(samples) {
		t.Fatalf("allow-list has %d types %v, test has samples for %d: add a sample", len(accepted), accepted, len(samples))
	}
	for _, contentType := range accepted {
		t.Run(contentType, func(t *testing.T) {
			data, ok := samples[contentType]
			if !ok {
				t.Fatalf("no sample bytes for allowed type %q", contentType)
			}
			svc, _ := newPhotoService(t, app.PhotoServiceConfig{MaxBytes: 1 << 20, MaxPerUser: 5})
			photo, err := svc.Upload(ctx, uuid.New(), bytes.NewReader(data))
			if err != nil {
				t.Fatalf("Upload(%s): %v", contentType, err)
			}
			if photo.ContentType != contentType {
				t.Fatalf("ContentType = %q, want %q", photo.ContentType, contentType)
			}
		})
	}

	t.Run("gif is rejected", func(t *testing.T) {
		svc, q := newPhotoService(t, app.PhotoServiceConfig{MaxBytes: 1 << 20, MaxPerUser: 5})
		_, err := svc.Upload(ctx, uuid.New(), strings.NewReader("GIF89a\x01\x00\x01\x00"))
		if !errors.Is(err, app.ErrPhotoUnsupported) {
			t.Fatalf("got %v, want ErrPhotoUnsupported", err)
		}
		if len(q.photos) != 0 {
			t.Fatal("rejected upload was recorded")
		}
	})
}

func TestPhotoAllowList_Texts(t *testing.T) {
	if got, want := app.PhotoAccept(), "image/jpeg,image/png,image/webp"; got != want {
		t.Errorf("PhotoAccept = %q, want %q", got, want)
	}
	if got, want := app.PhotoTypesLabel(), "JPEG, PNG, or WebP"; got != want {
		t.Errorf("PhotoTypesLabel = %q, want %q", got, want)
	}
	if got, want := app.ErrPhotoUnsupported.Error(), "photo must be a "+app.PhotoTypesLabel()+" image"; got != want {
		t.Errorf("ErrPhotoUnsupported = %q, want %q", got, want)
	}
}

func TestPhotoService_UploadRejections(t *testing.T) {
	ctx := context.Background()
	user := uuid.New()

	t.Run("not an image", func(t *testing.T) {
		svc, q := newPhotoService(t, app.PhotoServiceConfig{MaxBytes: 1 << 20, MaxPerUser: 5})
		_, err := svc.Upload(ctx, user, strings.NewReader("<html><script>alert(1)</script></html>"))
		if !errors.Is(err, app.ErrPhotoUnsupported) {
			t.Fatalf("got %v, want ErrPhotoUnsupported", err)
		}
		if len(q.photos) != 0 {
			t.Fatal("rejected upload was recorded")
		}
	})

	t.Run("too large", func(t *testing.T) {
		data := testPNG(t)
		svc, q := newPhotoService(t, app.PhotoServiceConfig{MaxBytes: int64(len(data)) - 1, MaxPerUser: 5})
		if _, err := svc.Upload(ctx, user, bytes.NewReader(data)); !errors.Is(err, app.ErrPhotoTooLarge) {
			t.Fatalf("got %v, want ErrPhotoTooLarge", err)
		}
		if len(q.photos) != 0 {
			t.Fatal("rejected upload was recorded")
		}
	})

	t.Run("exactly at limit is allowed", func(t *testing.T) {
		data := testPNG(t)
		svc, _ := newPhotoService(t, app.PhotoServiceConfig{MaxBytes: int64(len(data)), MaxPerUser: 5})
		if _, err := svc.Upload(ctx, user, bytes.NewReader(data)); err != nil {
			t.Fatalf("got %v, want success", err)
		}
	})

	t.Run("per-user limit", func(t *testing.T) {
		svc, _ := newPhotoService(t, app.PhotoServiceConfig{MaxBytes: 1 << 20, MaxPerUser: 1})
		if _, err := svc.Upload(ctx, user, bytes.NewReader(testPNG(t))); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Upload(ctx, user, bytes.NewReader(testPNG(t))); !errors.Is(err, app.ErrPhotoLimitReached) {
			t.Fatalf("got %v, want ErrPhotoLimitReached", err)
		}
		if _, err := svc.Upload(ctx, uuid.New(), bytes.NewReader(testPNG(t))); err != nil {
			t.Fatalf("limit leaked across users: %v", err)
		}
	})
}
