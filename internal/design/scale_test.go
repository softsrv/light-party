package design_test

import (
	"errors"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/softsrv/light-party/internal/catalog"
	"github.com/softsrv/light-party/internal/design"
)

func TestReferenceStates(t *testing.T) {
	run := design.Segment{X1: 0.5, Y1: 0.5, X2: 0.5, Y2: 0.5}
	light := catalog.Light{LengthFt: 25}
	ref := design.Reference{Segment: design.Segment{X2: 0.5}, Length: 10, Unit: design.Feet, PhotoW: 800, PhotoH: 400}

	t.Run("unset", func(t *testing.T) {
		if err := design.ValidateReference(nil); err != nil {
			t.Fatalf("validating an unset reference: %v", err)
		}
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
	for _, tc := range []struct {
		name string
		edit func(*design.Reference)
	}{
		{"zero length", func(r *design.Reference) { r.Length = 0 }},
		{"negative length", func(r *design.Reference) { r.Length = -1 }},
		{"positive length below minimum", func(r *design.Reference) { r.Length = 0.0000009 }},
		{"length above maximum", func(r *design.Reference) { r.Length = 1_000_000_001 }},
		{"NaN length", func(r *design.Reference) { r.Length = math.NaN() }},
		{"infinite length", func(r *design.Reference) { r.Length = math.Inf(1) }},
		{"unsupported unit", func(r *design.Reference) { r.Unit = "cm" }},
		{"zero width", func(r *design.Reference) { r.PhotoW = 0 }},
		{"zero height", func(r *design.Reference) { r.PhotoH = 0 }},
		{"width below minimum", func(r *design.Reference) { r.PhotoW = design.MinPhotoDimension - 1 }},
		{"height below minimum", func(r *design.Reference) { r.PhotoH = design.MinPhotoDimension - 1 }},
		{"width above maximum", func(r *design.Reference) { r.PhotoW = design.MaxPhotoDimension + 1 }},
		{"height above maximum", func(r *design.Reference) { r.PhotoH = design.MaxPhotoDimension + 1 }},
		{"negative x1", func(r *design.Reference) { r.X1 = -0.1 }},
		{"nonfinite y1", func(r *design.Reference) { r.Y1 = math.NaN() }},
		{"nonfinite x2", func(r *design.Reference) { r.X2 = math.Inf(1) }},
		{"y2 off photo", func(r *design.Reference) { r.Y2 = 1.1 }},
		{"subpixel span", func(r *design.Reference) { r.X2 = 0.001 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := ref
			tc.edit(&bad)
			if err := design.ValidateReference(&bad); !errors.Is(err, design.ErrInvalidReference) {
				t.Fatalf("got %v; want invalid reference error", err)
			}
		})
	}
	t.Run("every listed unit", func(t *testing.T) {
		if len(design.Units()) == 0 {
			t.Fatal("design.Units() is empty")
		}
		for _, unit := range design.Units() {
			ok := ref
			ok.Unit = unit
			if err := design.ValidateReference(&ok); err != nil {
				t.Errorf("listed unit %q rejected: %v", unit, err)
			}
		}
		if slices.Contains(design.Units(), "cm") {
			t.Error(`"cm" must stay outside design.Units()`)
		}
	})
	t.Run("photo dimensions at their bounds", func(t *testing.T) {
		for _, w := range []int{design.MinPhotoDimension, design.MaxPhotoDimension} {
			ok := ref
			ok.Segment = design.Segment{Y2: 1}
			ok.PhotoW, ok.PhotoH = w, design.MaxPhotoDimension
			if err := design.ValidateReference(&ok); err != nil {
				t.Errorf("width %d rejected: %v", w, err)
			}
			ok.Segment = design.Segment{X2: 1}
			ok.PhotoW, ok.PhotoH = design.MaxPhotoDimension, w
			if err := design.ValidateReference(&ok); err != nil {
				t.Errorf("height %d rejected: %v", w, err)
			}
		}
	})
	t.Run("unsupported unit message lists design.Units()", func(t *testing.T) {
		bad := ref
		bad.Unit = "cm"
		err := design.ValidateReference(&bad)
		if err == nil {
			t.Fatal("unsupported unit accepted")
		}
		want := "choose a unit: " + strings.Join(design.Units(), ", ")
		if !strings.HasSuffix(err.Error(), want) {
			t.Fatalf("message %q does not end with %q", err.Error(), want)
		}
		for _, label := range []string{"feet", "metres"} {
			if strings.Contains(err.Error(), label) {
				t.Errorf("message %q keeps its own unit name %q", err.Error(), label)
			}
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
		{"just below in metres", design.Metres, 7.62 - 1e-14, design.Segment{Y2: 1}, 7.62 - 1e-14, 1},
		{"just above in metres", design.Metres, 7.62 + 1e-14, design.Segment{Y2: 1}, 7.62 + 1e-14, 2},
		{"diagonal", design.Feet, 20, design.Segment{X2: 0.375, Y2: 1}, 25, 1},
		{"tiny positive", design.Feet, 1e-6, design.Segment{X2: 1e-300}, 2e-306, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ref := design.Reference{Segment: design.Segment{X2: 0.5}, Length: tc.refLength, Unit: tc.unit, PhotoW: 800, PhotoH: 400}
			assertMeasurement(t, &ref, tc.run, lights[0], tc.wantLength, tc.wantCount)
		})
	}
	t.Run("invalid run", func(t *testing.T) {
		ref := design.Reference{Segment: design.Segment{X2: 1}, Length: 25, Unit: design.Feet, PhotoW: 800, PhotoH: 400}
		for _, tc := range []struct {
			run   design.Segment
			light catalog.Light
		}{
			{design.Segment{X2: math.NaN()}, lights[0]},
			{design.Segment{Y2: math.Inf(1)}, lights[0]},
			{design.Segment{X2: 1.1}, lights[0]},
			{design.Segment{Y2: 1}, catalog.Light{}},
		} {
			got, err := design.MeasureRun(&ref, tc.run, tc.light)
			if got != nil || !errors.Is(err, design.ErrInvalidRun) {
				t.Errorf("run %+v with length %d: got %+v, %v; want run error and no estimate", tc.run, tc.light.LengthFt, got, err)
			}
		}
	})
	t.Run("subnormal pixel ratio", func(t *testing.T) {
		ref := design.Reference{Segment: design.Segment{Y2: 1}, Length: 1e9, Unit: design.Feet, PhotoW: 1, PhotoH: 1_000_000}
		// The normalized run spans the smallest positive float in pixels.
		// The real length is representable even though runPixels/refPixels is not.
		run := design.Segment{X2: math.SmallestNonzeroFloat64}
		assertMeasurement(t, &ref, run, lights[0], 1000*math.SmallestNonzeroFloat64, 1)
		ref.Length = 1e-6
		assertMeasurement(t, &ref, run, lights[0], 0, 1)
	})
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
	t.Run("metre boundary with offset endpoints", func(t *testing.T) {
		ref := design.Reference{Segment: design.Segment{X2: 0.3}, Length: 7.62, Unit: design.Metres, PhotoW: 800, PhotoH: 400}
		// Both spans are 30% of the width, but subtracting offset
		// endpoints can put the computed ratio just above one strand.
		assertMeasurement(t, &ref, design.Segment{X1: 0.7, X2: 1}, lights[0], 7.62, 1)
	})
	t.Run("four ULP boundary through the photo", func(t *testing.T) {
		// The spans match exactly, and dividing by 4 ft preserves
		// the ULP steps on the ratio side of the strand boundary.
		light := catalog.Light{LengthFt: 4}
		ref := design.Reference{Segment: design.Segment{X2: 0.5}, Unit: design.Feet, PhotoW: 800, PhotoH: 400}
		run := design.Segment{Y2: 1}
		ulp := math.Nextafter(4, math.Inf(1)) - 4
		ref.Length = 4 + 4*ulp
		assertMeasurement(t, &ref, run, light, ref.Length, 1)
		ref.Length = 4 + 5*ulp
		assertMeasurement(t, &ref, run, light, ref.Length, 2)
	})
	t.Run("snap capped at one eighth strand", func(t *testing.T) {
		const n = 1 << 48
		ref := design.Reference{Segment: design.Segment{Y2: 1}, Unit: design.Feet, PhotoW: 1 << 19, PhotoH: 1}
		run := design.Segment{X2: 1}
		light := catalog.Light{LengthFt: 1}
		ref.Length = (n + 0.125) / (1 << 19)
		assertMeasurement(t, &ref, run, light, n+0.125, n)
		ref.Length = (n + 0.1875) / (1 << 19)
		assertMeasurement(t, &ref, run, light, n+0.1875, n+1)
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
