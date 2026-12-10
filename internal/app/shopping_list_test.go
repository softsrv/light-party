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
