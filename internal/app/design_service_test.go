package app

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/softsrv/light-party/internal/catalog"
	"github.com/softsrv/light-party/internal/db"
)

// validLight is a real catalog ID, so a test fails on the coordinate rule it
// targets and never on the catalog lookup.
var validLight = catalog.All()[0].ID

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
		{"negative x1", []Placement{{LightID: validLight, X1: -0.1}}},
		{"large y1", []Placement{{LightID: validLight, Y1: 1.1}}},
		{"infinite x2", []Placement{{LightID: validLight, X2: math.Inf(1)}}},
		{"NaN y2", []Placement{{LightID: validLight, Y2: math.NaN()}}},
		{"too many", make([]Placement, MaxDesignPlacements+1)},
		{"unknown light", []Placement{{LightID: "not-in-catalog", X2: 1, Y2: 1}}},
		{"unknown light after a valid one", []Placement{{LightID: validLight}, {LightID: "not-in-catalog"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// A nil update func panics if a refused layout reaches the database.
			svc := NewDesignService(layoutQuerier{})
			if err := svc.SavePlacements(t.Context(), uuid.New(), uuid.New(), DesignDraft{Layout: tc.layout}); !errors.Is(err, ErrDesignPlacementsInvalid) {
				t.Fatalf("got %v, want invalid placements", err)
			}
		})
	}
}

func captureSave(t *testing.T, layout []Placement) (string, error) {
	t.Helper()
	var stored string
	svc := NewDesignService(layoutQuerier{update: func(_ context.Context, p db.UpdateDesignPlacementsForUserParams) (int64, error) {
		stored = string(p.Placements)
		return 1, nil
	}})
	err := svc.SavePlacements(t.Context(), uuid.New(), uuid.New(), DesignDraft{Layout: layout})
	return stored, err
}

func TestSavePlacementsAcceptsEveryCatalogLight(t *testing.T) {
	for _, l := range catalog.All() {
		stored, err := captureSave(t, []Placement{{LightID: l.ID, X1: 0.1, Y1: 0.2, X2: 0.3, Y2: 0.4}})
		if err != nil || stored == "" {
			t.Fatalf("catalog light %q refused: %v", l.ID, err)
		}
	}
}

func TestSavePlacementsCoordinateRange(t *testing.T) {
	bad := []float64{-1, -1e-9, -0.0001, 1.00004, 1.0001, 2, math.NaN(), math.Inf(1), math.Inf(-1), math.Nextafter(1, 2), math.Nextafter(0, -1)}
	r := rand.New(rand.NewPCG(1, 2))
	for range 50 {
		bad = append(bad, 1+r.Float64()*100, -r.Float64()*100)
	}
	good := []float64{0, 1, 0.5, 1e-9, math.Nextafter(1, 0)}
	for range 50 {
		good = append(good, r.Float64())
	}
	for pos := range 4 {
		set := func(v float64) []Placement {
			c := [4]float64{0.5, 0.5, 0.5, 0.5}
			c[pos] = v
			return []Placement{{LightID: validLight, X1: c[0], Y1: c[1], X2: c[2], Y2: c[3]}}
		}
		for _, v := range bad {
			if stored, err := captureSave(t, set(v)); !errors.Is(err, ErrDesignPlacementsInvalid) || stored != "" {
				t.Fatalf("coordinate %d = %v: err %v, stored %q; want refusal and no write", pos, v, err, stored)
			}
		}
		for _, v := range good {
			if _, err := captureSave(t, set(v)); err != nil {
				t.Fatalf("coordinate %d = %v refused: %v", pos, v, err)
			}
		}
	}
}

// A multi-run layout with one bad endpoint is refused, names that run, and writes nothing.
func TestSavePlacementsMultiRunRefusalNamesRun(t *testing.T) {
	good := Placement{LightID: validLight, X1: 0.1, Y1: 0.1, X2: 0.2, Y2: 0.2}
	for _, bad := range []Placement{
		{LightID: validLight, X1: 0.1, Y1: 0.1, X2: 1.01, Y2: 0.2},
		{LightID: validLight, X1: 0.1, Y1: 0.1, X2: 0.2, Y2: -0.01},
		{LightID: validLight, X1: 0.1, Y1: 0.1, X2: 1.00004, Y2: 0.2},
		{LightID: validLight, X1: 0.1, Y1: 0.1, X2: 1 + 1e-9, Y2: 0.2},
		{LightID: validLight, X1: math.NaN(), Y1: 0.1, X2: 0.2, Y2: 0.2},
		{LightID: validLight, X1: 0.1, Y1: 0.1, X2: math.Inf(1), Y2: 0.2},
	} {
		stored, err := captureSave(t, []Placement{good, good, bad})
		if !errors.Is(err, ErrDesignPlacementsInvalid) || !strings.Contains(err.Error(), "placement 3") || stored != "" {
			t.Fatalf("bad run %+v: err %v, stored %q; want refusal naming placement 3 and no write", bad, err, stored)
		}
	}
}

func TestSavePlacementsRoundsAndKeepsOrder(t *testing.T) {
	negZero := math.Copysign(0, -1)
	layout := []Placement{
		{LightID: catalog.All()[1].ID, X1: 0.9, Y1: 0.12344999, X2: 0.12345001, Y2: 1},
		{LightID: validLight, X1: negZero, Y1: 0.66666666, X2: 0.00004, Y2: 0.99996},
		{LightID: catalog.All()[1].ID, X1: 0.5, Y1: 0.5, X2: 0.5, Y2: 0.5},
	}
	stored, err := captureSave(t, layout)
	if err != nil {
		t.Fatal(err)
	}
	var got []Placement
	if err := json.Unmarshal([]byte(stored), &got); err != nil {
		t.Fatal(err)
	}
	want := []Placement{
		{LightID: layout[0].LightID, X1: 0.9, Y1: 0.1234, X2: 0.1235, Y2: 1},
		{LightID: validLight, X1: 0, Y1: 0.6667, X2: 0, Y2: 1},
		{LightID: layout[2].LightID, X1: 0.5, Y1: 0.5, X2: 0.5, Y2: 0.5},
	}
	if len(got) != len(want) {
		t.Fatalf("stored %d placements, want %d: %s", len(got), len(want), stored)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("placement %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	if strings.Contains(stored, "-0") {
		t.Errorf("stored layout keeps a negative zero: %s", stored)
	}
	if layout[1].Y1 != 0.66666666 {
		t.Error("SavePlacements mutated the caller's layout")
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
	if err := svc.SavePlacements(t.Context(), user, design, DesignDraft{Layout: []Placement{}}); err != nil {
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
