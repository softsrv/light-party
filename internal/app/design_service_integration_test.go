//go:build integration

package app_test

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/softsrv/light-party/internal/app"
	"github.com/softsrv/light-party/internal/db"
	"github.com/softsrv/light-party/internal/storage"
)

func seedDesignPhoto(t *testing.T, ctx context.Context, queries *db.Queries, userID uuid.UUID) db.Photo {
	t.Helper()
	id := uuid.New()
	photo, err := queries.CreatePhoto(ctx, db.CreatePhotoParams{
		ID: id, UserID: userID, StorageKey: userID.String() + "/" + id.String() + ".jpg",
		ContentType: "image/jpeg", SizeBytes: 3,
	})
	if err != nil {
		t.Fatalf("seed photo: %v", err)
	}
	return photo
}

func createTestDesign(t *testing.T, ctx context.Context, svc *app.DesignService, photo db.Photo) app.Design {
	t.Helper()
	design, err := svc.Create(ctx, photo.UserID, photo.ID, uuid.New(), "Roofline")
	if err != nil {
		t.Fatalf("create design: %v", err)
	}
	return design
}

func TestIntegration_NewDesignPlacements(t *testing.T) {
	pool := testDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	queries := db.New(pool)
	userID := seedUser(t, ctx, pool)
	photo := seedDesignPhoto(t, ctx, queries, userID)
	design := createTestDesign(t, ctx, app.NewDesignService(queries), photo)

	var empty bool
	err := pool.QueryRow(ctx, `SELECT placements IS NOT NULL AND placements = '[]'::jsonb
		FROM designs WHERE id = $1 AND user_id = $2 AND photo_id = $3`, design.ID, userID, photo.ID).Scan(&empty)
	if err != nil || !empty {
		t.Fatalf("persisted placements are a non-null empty JSON array: got %t, err %v", empty, err)
	}
}

func TestIntegration_DesignPhotoOwnerConstraint(t *testing.T) {
	pool := testDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	owner := seedUser(t, ctx, pool)
	otherUser := seedUser(t, ctx, pool)
	photo := seedDesignPhoto(t, ctx, db.New(pool), owner)

	const insert = `INSERT INTO designs (user_id, photo_id, name, submission_key) VALUES ($1, $2, 'Roofline', $3)`
	if _, err := pool.Exec(ctx, insert, owner, photo.ID, uuid.New()); err != nil {
		t.Fatalf("insert with matching owner and photo: %v", err)
	}
	_, err := pool.Exec(ctx, insert, otherUser, photo.ID, uuid.New())
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23503" || pgErr.ConstraintName != "designs_photo_owner_fkey" {
		t.Fatalf("cross-owner insert: got %v, want photo ownership foreign key violation", err)
	}
	for _, tc := range []struct {
		column  string
		userID  any
		photoID any
	}{
		{column: "user_id", userID: nil, photoID: photo.ID},
		{column: "photo_id", userID: owner, photoID: nil},
	} {
		_, err := pool.Exec(ctx, insert, tc.userID, tc.photoID, uuid.New())
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "23502" || pgErr.ColumnName != tc.column {
			t.Errorf("insert with null %s: got %v, want not-null violation", tc.column, err)
		}
	}
}

func TestIntegration_DesignReferenceSchema(t *testing.T) {
	pool := testDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	queries := db.New(pool)
	owner := seedUser(t, ctx, pool)
	photo := seedDesignPhoto(t, ctx, queries, owner)
	design := createTestDesign(t, ctx, app.NewDesignService(queries), photo)

	const update = `UPDATE designs SET (ref_x1, ref_y1, ref_x2, ref_y2, ref_length, ref_unit, photo_w, photo_h)
		= ($3, $4, $5, $6, $7, $8, $9, $10) WHERE id = $1 AND user_id = $2`
	const fieldCount = 8
	fields := [fieldCount]string{"ref_x1", "ref_y1", "ref_x2", "ref_y2", "ref_length", "ref_unit", "photo_w", "photo_h"}
	valid := [fieldCount]any{0.0, 0.25, 1.0, 0.25, 7.62, "m", int32(1200), int32(800)}
	apply := func(t *testing.T, values [fieldCount]any, wantViolation bool) {
		t.Helper()
		args := append([]any{design.ID, owner}, values[:]...)
		tag, err := pool.Exec(ctx, update, args...)
		if wantViolation {
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "23514" || pgErr.ConstraintName != "designs_reference_check" {
				t.Fatalf("update %v: got %v, want designs_reference_check violation", values, err)
			}
			return
		}
		if err != nil || tag.RowsAffected() != 1 {
			t.Fatalf("update %v: affected %d rows, err %v; want one updated row", values, tag.RowsAffected(), err)
		}
	}

	t.Run("complete metres", func(t *testing.T) { apply(t, valid, false) })
	t.Run("complete feet at lower bounds", func(t *testing.T) {
		apply(t, [fieldCount]any{1.0, 0.0, 0.0, 1.0, 0.000001, "ft", int32(1), int32(1)}, false)
	})
	t.Run("complete at upper bounds", func(t *testing.T) {
		apply(t, [fieldCount]any{0.0, 1.0, 1.0, 0.0, 1e9, "m", int32(1000000), int32(1000000)}, false)
	})
	for i, field := range fields {
		t.Run("missing/"+field, func(t *testing.T) {
			partial := valid
			partial[i] = nil
			apply(t, partial, true)
		})
	}
	for i, field := range fields[:4] {
		t.Run("coordinate_range/"+field, func(t *testing.T) {
			for _, v := range []float64{-0.01, 1.01, math.Inf(-1), math.Inf(1), math.NaN()} {
				bad := valid
				bad[i] = v
				apply(t, bad, true)
			}
		})
	}
	t.Run("length_range", func(t *testing.T) {
		for _, v := range []float64{0, -1, math.Nextafter(0.000001, 0), math.Nextafter(1e9, math.Inf(1)), math.Inf(-1), math.Inf(1), math.NaN()} {
			bad := valid
			bad[4] = v
			apply(t, bad, true)
		}
	})
	t.Run("unsupported_unit", func(t *testing.T) {
		bad := valid
		bad[5] = "cm"
		apply(t, bad, true)
	})
	for i := 6; i < fieldCount; i++ {
		t.Run("pixel_dimension_range/"+fields[i], func(t *testing.T) {
			for _, v := range []int32{0, -1, 1000001} {
				bad := valid
				bad[i] = v
				apply(t, bad, true)
			}
		})
	}
	t.Run("all unset", func(t *testing.T) { apply(t, [fieldCount]any{}, false) })
}

func TestIntegration_DesignAccountDeletion(t *testing.T) {
	pool := testDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	queries := db.New(pool)
	blobs, err := storage.NewLocalDisk(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := blobs.Close(); err != nil {
			t.Error(err)
		}
	})
	deletedUser := seedUser(t, ctx, pool)
	remainingUser := seedUser(t, ctx, pool)
	deletedPhoto := seedDesignPhoto(t, ctx, queries, deletedUser)
	remainingPhoto := seedDesignPhoto(t, ctx, queries, remainingUser)
	for _, photo := range []db.Photo{deletedPhoto, remainingPhoto} {
		if err := blobs.Put(ctx, photo.StorageKey, strings.NewReader("jpg")); err != nil {
			t.Fatalf("seed photo blob: %v", err)
		}
	}
	designs := app.NewDesignService(queries)
	deletedDesign := createTestDesign(t, ctx, designs, deletedPhoto)
	remainingDesign := createTestDesign(t, ctx, designs, remainingPhoto)

	if err := app.NewUserService(queries, blobs).DeleteAccount(ctx, deletedUser); err != nil {
		t.Fatalf("delete account: %v", err)
	}

	const rowsExist = `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1),
		EXISTS (SELECT 1 FROM photos WHERE id = $2),
		EXISTS (SELECT 1 FROM designs WHERE id = $3)`
	for _, tc := range []struct {
		design app.Design
		want   bool
	}{
		{design: deletedDesign, want: false},
		{design: remainingDesign, want: true},
	} {
		var user, photo, design bool
		err := pool.QueryRow(ctx, rowsExist, tc.design.UserID, tc.design.PhotoID, tc.design.ID).Scan(&user, &photo, &design)
		if err != nil {
			t.Fatal(err)
		}
		if user != tc.want || photo != tc.want || design != tc.want {
			t.Errorf("user %s: user/photo/design exist = %t/%t/%t, want all %t", tc.design.UserID, user, photo, design, tc.want)
		}
	}
}
