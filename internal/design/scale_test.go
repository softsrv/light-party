package design_test

import (
	"errors"
	"math"
	"testing"

	"github.com/softsrv/light-party/internal/catalog"
	"github.com/softsrv/light-party/internal/design"
)

func TestReferenceStates(t *testing.T) {
	run := design.Segment{X1: 0.5, Y1: 0.5, X2: 0.5, Y2: 0.5}
	light := catalog.Light{LengthFt: 25}
	ref := design.Reference{Segment: design.Segment{X2: 0.5}, Length: 10, Unit: design.Feet, PhotoW: 800, PhotoH: 400}

	t.Run("unset", func(t *testing.T) {
		got, err := design.MeasureRun(nil, run, light)
		if got != nil || err != nil {
			t.Fatalf("unset reference: got %+v, %v; want no estimate and no error", got, err)
		}
	})
	t.Run("coincident reference", func(t *testing.T) {
		bad := ref
		bad.Segment = run
		got, err := design.MeasureRun(&bad, run, light)
		if got != nil || !errors.Is(err, design.ErrInvalidReference) {
			t.Fatalf("coincident reference: got %+v, %v; want reference error and no estimate", got, err)
		}
	})
	t.Run("coincident run", func(t *testing.T) {
		got, err := design.MeasureRun(&ref, run, light)
		if err != nil || got == nil || *got != (design.Measurement{Unit: design.Feet}) {
			t.Fatalf("coincident run: got %+v, %v; want explicit zero feet and zero strands", got, err)
		}
	})
}

func TestRunMeasurements(t *testing.T) {
	lights := catalog.Filter(catalog.Criteria{Style: "c9", LengthFt: 25})
	if len(lights) == 0 {
		t.Fatal("expected a 25 ft catalog entry")
	}
	for _, tc := range []struct {
		name, unit string
		refLength  float64
		run        design.Segment
		wantLength float64
		wantCount  int64
	}{
		{"shorter than one", design.Feet, 25, design.Segment{Y2: 0.5}, 12.5, 1},
		{"one in feet", design.Feet, 25, design.Segment{Y2: 1}, 25, 1},
		{"two in feet", design.Feet, 25, design.Segment{X2: 1}, 50, 2},
		{"one in metres", design.Metres, 7.62, design.Segment{Y2: 1}, 7.62, 1},
		{"two in metres", design.Metres, 7.62, design.Segment{X2: 1}, 15.24, 2},
		{"just below in metres", design.Metres, 7.62 - 1e-13, design.Segment{Y2: 1}, 7.62 - 1e-13, 1},
		{"just above in metres", design.Metres, 7.62 + 1e-13, design.Segment{Y2: 1}, 7.62 + 1e-13, 2},
		{"diagonal", design.Feet, 20, design.Segment{X2: 0.375, Y2: 1}, 25, 1},
		{"tiny positive", design.Feet, 1e-6, design.Segment{X2: 1e-300}, 2e-306, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ref := design.Reference{Segment: design.Segment{X2: 0.5}, Length: tc.refLength, Unit: tc.unit, PhotoW: 800, PhotoH: 400}
			assertMeasurement(t, &ref, tc.run, lights[0], tc.wantLength, tc.wantCount)
		})
	}
	t.Run("chosen catalog length", func(t *testing.T) {
		longer := catalog.Filter(catalog.Criteria{Style: "c9", LengthFt: 50})
		if len(longer) == 0 {
			t.Fatal("expected a 50 ft catalog entry")
		}
		ref := design.Reference{Segment: design.Segment{X2: 0.5}, Length: 25, Unit: design.Feet, PhotoW: 800, PhotoH: 400}
		assertMeasurement(t, &ref, design.Segment{X2: 1}, longer[0], 50, 1)
	})
	t.Run("very long", func(t *testing.T) {
		ref := design.Reference{Segment: design.Segment{X2: 1}, Length: 1e9, Unit: design.Feet, PhotoW: 1, PhotoH: 1_000_000}
		assertMeasurement(t, &ref, design.Segment{Y2: 1}, lights[0], 1e15, 40_000_000_000_000)
	})
	t.Run("bounded vertical ratios", func(t *testing.T) {
		// These dyadic coordinates give exact pixel spans; 12.5 ft per
		// pixel gives an independently known bracket for every run.
		ref := design.Reference{Segment: design.Segment{X2: 1}, Length: 50, Unit: design.Feet, PhotoW: 4, PhotoH: 256}
		for pixels := 1; pixels <= ref.PhotoH; pixels++ {
			run := design.Segment{Y2: float64(pixels) / float64(ref.PhotoH)}
			assertMeasurement(t, &ref, run, lights[0], float64(pixels)*12.5, int64((pixels+1)/2))
		}
	})
}

func assertMeasurement(t *testing.T, ref *design.Reference, run design.Segment, light catalog.Light, wantLength float64, wantCount int64) {
	t.Helper()
	got, err := design.MeasureRun(ref, run, light)
	if err != nil || got == nil {
		t.Fatalf("run %+v: got %+v, %v; want measurement", run, got, err)
	}
	if !(math.Abs(got.Length-wantLength) <= math.Abs(wantLength)*2e-15) {
		t.Errorf("run %+v: length %.17g, want %.17g", run, got.Length, wantLength)
	}
	if got.Unit != ref.Unit || got.Strands != wantCount {
		t.Errorf("run %+v: unit %q and %d strands, want %q and %d strands", run, got.Unit, got.Strands, ref.Unit, wantCount)
	}
}
