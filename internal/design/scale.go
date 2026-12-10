// Package design measures runs on the plane of a calibrated photo.
package design

import (
	"errors"
	"fmt"
	"math"

	"github.com/softsrv/light-party/internal/catalog"
)

const (
	Feet   = "ft"
	Metres = "m"
)

var (
	ErrInvalidReference = errors.New("invalid reference measurement")
	ErrInvalidRun       = errors.New("invalid light run measurement")
)

// Segment endpoints are fractions of the full photo's width and height.
type Segment struct {
	X1 float64 `json:"x1"`
	Y1 float64 `json:"y1"`
	X2 float64 `json:"x2"`
	Y2 float64 `json:"y2"`
}

// Reference is one straight line of known length on the full photo.
type Reference struct {
	Segment
	Length float64 `json:"length"`
	Unit   string  `json:"unit"`
	PhotoW int     `json:"photo_w"`
	PhotoH int     `json:"photo_h"`
}

// Measurement is the real run length and whole catalog strands needed.
type Measurement struct {
	Length  float64 `json:"length"`
	Unit    string  `json:"unit"`
	Strands int64   `json:"strands"`
}

// ValidateReference accepts nil as unset. A supplied reference must have
// positive dimensions, a positive real length and a nonzero span on the photo.
func ValidateReference(ref *Reference) error {
	if ref == nil {
		return nil
	}
	switch {
	case ref.Unit != Feet && ref.Unit != Metres:
		return fmt.Errorf("%w: choose feet or metres", ErrInvalidReference)
	case !(ref.Length > 0) || math.IsInf(ref.Length, 0):
		return fmt.Errorf("%w: enter a positive finite length", ErrInvalidReference)
	case ref.PhotoW <= 0 || ref.PhotoH <= 0:
		return fmt.Errorf("%w: photo dimensions must be positive", ErrInvalidReference)
	case !ref.Segment.valid():
		return fmt.Errorf("%w: endpoints must be on the photo", ErrInvalidReference)
	case ref.X1 == ref.X2 && ref.Y1 == ref.Y2:
		return fmt.Errorf("%w: draw a line with two different endpoints", ErrInvalidReference)
	}
	return nil
}

func (s Segment) valid() bool {
	return onPhoto(s.X1) && onPhoto(s.Y1) && onPhoto(s.X2) && onPhoto(s.Y2)
}

func onPhoto(v float64) bool { return v >= 0 && v <= 1 }

func (s Segment) pixels(w, h int) float64 {
	return math.Hypot((s.X2-s.X1)*float64(w), (s.Y2-s.Y1)*float64(h))
}

// MeasureRun returns nil when no reference is set. With a reference, a
// coincident-endpoint run has an explicit length and count of zero.
func MeasureRun(ref *Reference, run Segment, light catalog.Light) (*Measurement, error) {
	if ref == nil {
		return nil, nil
	}
	if err := ValidateReference(ref); err != nil {
		return nil, err
	}
	if !run.valid() || light.LengthFt <= 0 {
		return nil, ErrInvalidRun
	}
	return measure(ref, run, light.LengthFt)
}

func measure(ref *Reference, run Segment, strandFeet int) (*Measurement, error) {
	if run.X1 == run.X2 && run.Y1 == run.Y2 {
		return &Measurement{Unit: ref.Unit}, nil
	}
	strandLength := float64(strandFeet)
	if ref.Unit == Metres {
		strandLength *= 0.3048
	}
	length := (run.pixels(ref.PhotoW, ref.PhotoH) / ref.Segment.pixels(ref.PhotoW, ref.PhotoH)) * ref.Length
	count := math.Ceil(length / strandLength)
	if !(length > 0) || math.IsInf(length, 0) || count >= 0x1p63 {
		return nil, ErrInvalidRun
	}
	return &Measurement{Length: length, Unit: ref.Unit, Strands: int64(count)}, nil
}
