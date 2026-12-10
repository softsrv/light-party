package app

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/softsrv/light-party/internal/db"
)

type layoutQuerier struct {
	DesignQuerier
	update func(context.Context, db.UpdateDesignPlacementsForUserParams) (int64, error)
}

func (q layoutQuerier) UpdateDesignPlacementsForUser(ctx context.Context, args db.UpdateDesignPlacementsForUserParams) (int64, error) {
	return q.update(ctx, args)
}

func TestSavePlacementsValidation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		layout []Placement
	}{
		{"nil", nil},
		{"blank ID", []Placement{{LightID: "\u2003"}}},
		{"NUL in ID", []Placement{{LightID: "x\x00"}}},
		{"invalid UTF-8", []Placement{{LightID: "\xff"}}},
		{"ID too long in bytes", []Placement{{LightID: strings.Repeat("é", 65)}}},
		{"negative x1", []Placement{{LightID: "x", X1: -0.1}}},
		{"large y1", []Placement{{LightID: "x", Y1: 1.1}}},
		{"infinite x2", []Placement{{LightID: "x", X2: math.Inf(1)}}},
		{"NaN y2", []Placement{{LightID: "x", Y2: math.NaN()}}},
		{"too many", make([]Placement, MaxDesignPlacements+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := NewDesignService(layoutQuerier{})
			if err := svc.SavePlacements(t.Context(), uuid.New(), uuid.New(), tc.layout); !errors.Is(err, ErrDesignPlacementsInvalid) {
				t.Fatalf("got %v, want invalid placements", err)
			}
		})
	}
}

func TestSavePlacementsEmptyArray(t *testing.T) {
	user, design := uuid.New(), uuid.New()
	svc := NewDesignService(layoutQuerier{update: func(ctx context.Context, p db.UpdateDesignPlacementsForUserParams) (int64, error) {
		if p.UserID != user || p.ID != design || string(p.Placements) != "[]" {
			t.Fatalf("unexpected clear params: %+v", p)
		}
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("save update has no deadline")
		}
		return 1, nil
	}})
	if err := svc.SavePlacements(t.Context(), user, design, []Placement{}); err != nil {
		t.Fatal(err)
	}
}

type createQuerier struct {
	DesignQuerier
	stored db.Design
}

// CreateDesign mimics the ON CONFLICT replay: a spent key returns the stored row.
func (q createQuerier) CreateDesign(_ context.Context, args db.CreateDesignParams) (db.Design, error) {
	if q.stored.SubmissionKey == args.SubmissionKey {
		return q.stored, nil
	}
	return db.Design{ID: uuid.New(), Name: args.Name, SubmissionKey: args.SubmissionKey}, nil
}

func TestCreateDesignReplay(t *testing.T) {
	spent := uuid.New()
	stored := db.Design{ID: uuid.New(), Name: "Roof line", SubmissionKey: spent}
	for _, tc := range []struct {
		caseName string
		key      uuid.UUID
		name     string
		wantErr  error
		wantID   uuid.UUID
	}{
		{caseName: "fresh key creates", key: uuid.New(), name: "Porch"},
		{caseName: "same key same name replays", key: spent, name: "Roof line", wantID: stored.ID},
		{caseName: "same key same name after trimming replays", key: spent, name: "  Roof line\n", wantID: stored.ID},
		{caseName: "same key different name refused", key: spent, name: "Porch", wantErr: ErrDesignSubmissionReused},
		{caseName: "same key name differing in case refused", key: spent, name: "roof line", wantErr: ErrDesignSubmissionReused},
		{caseName: "same key name extending old refused", key: spent, name: "Roof line 2", wantErr: ErrDesignSubmissionReused},
	} {
		t.Run(tc.caseName, func(t *testing.T) {
			svc := NewDesignService(createQuerier{stored: stored})
			got, err := svc.Create(t.Context(), uuid.New(), uuid.New(), tc.key, tc.name)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if tc.wantErr != nil {
				if got.ID != uuid.Nil {
					t.Fatalf("refused create returned design %+v", got)
				}
				return
			}
			if tc.wantID != uuid.Nil && got.ID != tc.wantID {
				t.Fatalf("replay returned %s, want %s", got.ID, tc.wantID)
			}
			if tc.wantID == uuid.Nil && (got.ID == stored.ID || got.Name != tc.name) {
				t.Fatalf("fresh create returned %+v", got)
			}
		})
	}
}

func TestNormalizeDesignName(t *testing.T) {
	longest := strings.Repeat("屋", MaxDesignNameLength)
	for _, tc := range []struct {
		caseName string
		input    string
		want     string
		wantErr  error
	}{
		{caseName: "trim whitespace", input: "\u2003 Roof line \n", want: "Roof line"},
		{caseName: "maximum counts code points not bytes", input: " " + longest + " ", want: longest},
		{caseName: "over maximum", input: longest + "屋", wantErr: ErrDesignInvalid},
		{caseName: "empty", input: "", wantErr: ErrDesignInvalid},
		{caseName: "blank", input: "\t \u2003\n", wantErr: ErrDesignInvalid},
		{caseName: "invalid UTF-8", input: "Roof\xff", wantErr: ErrDesignInvalid},
		{caseName: "embedded null", input: "Roof\x00line", wantErr: ErrDesignInvalid},
	} {
		t.Run(tc.caseName, func(t *testing.T) {
			got, err := normalizeDesignName(tc.input)
			if got != tc.want || err != tc.wantErr {
				t.Errorf("normalizeDesignName(%q) = (%q, %v), want (%q, %v)", tc.input, got, err, tc.want, tc.wantErr)
			}
		})
	}
}
