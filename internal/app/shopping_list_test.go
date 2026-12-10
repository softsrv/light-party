package app

import (
	"math"
	"testing"

	"github.com/softsrv/light-party/internal/design"
)

const (
	c9Warm25   = "c9-warm-white-c9-25ft"
	miniRed50  = "mini-red-m5-50ft"
	icicleBlue = "icicle-blue-5mm-16ft"
)

// ref1000 maps the full photo width (1000 px) to 100 units.
func ref1000(unit string) *design.Reference {
	return &design.Reference{
		Segment: design.Segment{X1: 0, Y1: 0, X2: 1, Y2: 0},
		Length:  100, Unit: unit, PhotoW: 1000, PhotoH: 1000,
	}
}

func run(id string, x2 float64) Placement {
	return Placement{LightID: id, X1: 0, Y1: 0.5, X2: x2, Y2: 0.5}
}

func TestShoppingListGroupsRunsByLightInFirstAppearanceOrder(t *testing.T) {
	// 0.3 of the width is 30 ft: two strands of 25 ft each; 0.6 is 60 ft.
	layout := []Placement{
		run(miniRed50, 0.6), // 60 ft: 2 x 50 ft
		run(c9Warm25, 0.3),  // 30 ft: 2 x 25 ft
		run(miniRed50, 0.4), // 40 ft: 1 x 50 ft
		{LightID: icicleBlue, X1: 0.5, Y1: 0.5, X2: 0.5, Y2: 0.5}, // single point
		run(c9Warm25, 0.3), // 30 ft again
	}
	ref := ref1000(design.Feet)
	estimates, err := measureLayout(ref, layout)
	if err != nil {
		t.Fatal(err)
	}
	lines := ShoppingList(layout, estimates)
	if len(lines) != 2 {
		t.Fatalf("got %d lines, want 2 (a single point gets no row): %+v", len(lines), lines)
	}
	// The sums are computed here from the per-run estimates, not from totals.
	want := []struct {
		id      string
		strands int64
		length  float64
	}{
		{miniRed50, estimates[0].Strands + estimates[2].Strands, estimates[0].Length + estimates[2].Length},
		{c9Warm25, estimates[1].Strands + estimates[4].Strands, estimates[1].Length + estimates[4].Length},
	}
	for i, w := range want {
		got := lines[i]
		if got.Light.ID != w.id || got.Strands != w.strands || math.Abs(got.Length-w.length) > 1e-9 || got.Unit != design.Feet {
			t.Errorf("line %d = %+v, want light %s strands %d length %v ft", i, got, w.id, w.strands, w.length)
		}
	}
	if lines[0].Strands != 3 || lines[1].Strands != 4 {
		t.Fatalf("strands = %d and %d, want 3 and 4 (two 30 ft runs of 25 ft strands need 4, not 3)", lines[0].Strands, lines[1].Strands)
	}
	if lines[1].Light.StyleName() != "C9" || lines[1].Light.LengthFt != 25 {
		t.Fatalf("line keeps the catalog light: %+v", lines[1].Light)
	}
}

// A point counts for first-appearance order even though it adds no strands.
func TestShoppingListOrdersByFirstPlacementIncludingPoints(t *testing.T) {
	point := func(id string) Placement {
		return Placement{LightID: id, X1: 0.5, Y1: 0.5, X2: 0.5, Y2: 0.5}
	}
	for _, tc := range []struct {
		name   string
		layout []Placement
		want   []string
	}{
		{"A point, B run, A run", []Placement{point(miniRed50), run(c9Warm25, 0.3), run(miniRed50, 0.6)}, []string{miniRed50, c9Warm25}},
		{"A points twice, B run, A run", []Placement{point(miniRed50), point(miniRed50), run(c9Warm25, 0.3), run(miniRed50, 0.6)}, []string{miniRed50, c9Warm25}},
		{"B run, A point, C run, A run", []Placement{run(c9Warm25, 0.3), point(miniRed50), run(icicleBlue, 0.2), run(miniRed50, 0.6)}, []string{c9Warm25, miniRed50, icicleBlue}},
		{"A point only before B run", []Placement{point(miniRed50), run(c9Warm25, 0.3)}, []string{c9Warm25}},
		{"A run, B point, A point", []Placement{run(miniRed50, 0.6), point(c9Warm25), point(miniRed50)}, []string{miniRed50}},
		{"points only", []Placement{point(miniRed50), point(c9Warm25)}, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			estimates, err := measureLayout(ref1000(design.Feet), tc.layout)
			if err != nil {
				t.Fatal(err)
			}
			lines := ShoppingList(tc.layout, estimates)
			got := make([]string, len(lines))
			for i, l := range lines {
				got[i] = l.Light.ID
				if l.Strands == 0 {
					t.Errorf("line %s has zero strands", l.Light.ID)
				}
			}
			if len(got) != len(tc.want) {
				t.Fatalf("order = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("order = %v, want %v", got, tc.want)
				}
			}
		})
	}
	// Totals ignore the point: A-point, B-run, A-run gives A only the run's strands.
	layout := []Placement{point(miniRed50), run(c9Warm25, 0.3), run(miniRed50, 0.6)}
	estimates, err := measureLayout(ref1000(design.Feet), layout)
	if err != nil {
		t.Fatal(err)
	}
	lines := ShoppingList(layout, estimates)
	if lines[0].Strands != estimates[2].Strands || math.Abs(lines[0].Length-estimates[2].Length) > 1e-9 {
		t.Fatalf("A line = %+v, want only the run's %d strands", lines[0], estimates[2].Strands)
	}
}

func TestNewShoppingSummaryStates(t *testing.T) {
	one := []Placement{run(c9Warm25, 0.3)}
	point := []Placement{{LightID: c9Warm25, X1: 0.2, Y1: 0.2, X2: 0.2, Y2: 0.2}}
	for _, tc := range []struct {
		name           string
		ref            *design.Reference
		layout         []Placement
		placed, calib  bool
		lines, strands int
	}{
		{"empty, no reference", nil, []Placement{}, false, false, 0, 0},
		{"empty, reference", ref1000(design.Feet), []Placement{}, false, true, 0, 0},
		{"placed, no reference", nil, one, true, false, 0, 0},
		{"single point, reference", ref1000(design.Feet), point, false, true, 0, 0},
		{"single point, no reference", nil, point, true, false, 0, 0},
		{"run, reference", ref1000(design.Feet), one, true, true, 1, 2},
		{"run, metres", ref1000(design.Metres), one, true, true, 1, 4}, // 30 m of 7.62 m strands
	} {
		t.Run(tc.name, func(t *testing.T) {
			estimates, err := measureLayout(tc.ref, tc.layout)
			if err != nil {
				t.Fatal(err)
			}
			got := NewShoppingSummary(tc.ref, tc.layout, estimates)
			if got.Placed != tc.placed || got.Calibrated != tc.calib || len(got.Lines) != tc.lines || got.Lines == nil {
				t.Fatalf("got %+v, want placed=%v calibrated=%v with %d non-nil lines", got, tc.placed, tc.calib, tc.lines)
			}
			if tc.lines > 0 && (int(got.Lines[0].Strands) != tc.strands || got.Lines[0].Unit != tc.ref.Unit) {
				t.Fatalf("line = %+v, want %d strands in %s", got.Lines[0], tc.strands, tc.ref.Unit)
			}
		})
	}
}
