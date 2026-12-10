package design_test

import (
	"errors"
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
