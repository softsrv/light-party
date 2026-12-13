// Package design measures runs on the plane of a calibrated photo.
package design

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/softsrv/light-party/internal/catalog"
)

const (
	Feet   = "ft"
	Metres = "m"

	MinReferenceLength = 0.000001
	MaxReferenceLength = 1_000_000_000
	MinPhotoDimension  = 1
	MaxPhotoDimension  = 1_000_000
	metresPerFoot      = 0.3048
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

// Units lists every reference unit, in the order the editor offers them. It
// is the one owner of the set: validation and the editor's select both read it.
func Units() []string { return []string{Feet, Metres} }

// ValidateReference accepts nil as unset and otherwise checks the scalar
// bounds and that the drawn line spans at least one natural photo pixel.
func ValidateReference(ref *Reference) error {
	_, err := referencePixels(ref)
	return err
}

func referencePixels(ref *Reference) (float64, error) {
	if ref == nil {
		return 0, nil
	}
	switch {
	case !slices.Contains(Units(), ref.Unit):
		return 0, fmt.Errorf("%w: choose a unit: %s", ErrInvalidReference, strings.Join(Units(), ", "))
	case !(ref.Length >= MinReferenceLength && ref.Length <= MaxReferenceLength):
		return 0, fmt.Errorf("%w: enter a length between %f and %d", ErrInvalidReference, MinReferenceLength, MaxReferenceLength)
	case !photoDimension(ref.PhotoW) || !photoDimension(ref.PhotoH):
		return 0, fmt.Errorf("%w: photo width and height must each be between %d and %d pixels", ErrInvalidReference, MinPhotoDimension, MaxPhotoDimension)
	case !ref.valid():
		return 0, fmt.Errorf("%w: endpoints must be on the photo", ErrInvalidReference)
	}
	pixels := ref.pixels(ref.PhotoW, ref.PhotoH)
	if pixels < 1 {
		return 0, fmt.Errorf("%w: draw a line at least one photo pixel long", ErrInvalidReference)
	}
	return pixels, nil
}

func (s Segment) valid() bool {
	return onPhoto(s.X1) && onPhoto(s.Y1) && onPhoto(s.X2) && onPhoto(s.Y2)
}

func onPhoto(v float64) bool { return v >= 0 && v <= 1 }

func photoDimension(v int) bool { return v >= MinPhotoDimension && v <= MaxPhotoDimension }

func (s Segment) pixels(w, h int) float64 {
	return math.Hypot((s.X2-s.X1)*float64(w), (s.Y2-s.Y1)*float64(h))
}

// MeasureRun returns nil when no reference is set. With a reference, a
// coincident-endpoint run has an explicit length and count of zero.
func MeasureRun(ref *Reference, run Segment, light catalog.Light) (*Measurement, error) {
	if ref == nil {
		return nil, nil
	}
	refPixels, err := referencePixels(ref)
	if err != nil {
		return nil, err
	}
	if !run.valid() || light.LengthFt <= 0 {
		return nil, ErrInvalidRun
	}
	runPixels := run.pixels(ref.PhotoW, ref.PhotoH)
	if runPixels == 0 {
		return &Measurement{Unit: ref.Unit}, nil
	}
	pixelRatio := runPixels / refPixels
	length := pixelRatio * ref.Length
	if pixelRatio < 0x1p-1022 {
		// Avoid rounding the pixel ratio to subnormal precision before
		// multiplying by the real length. The final length may still underflow.
		length = runPixels * (ref.Length / refPixels)
	}
	strandLength := float64(light.LengthFt)
	if ref.Unit == Metres {
		strandLength *= metresPerFoot
	}
	// Even a diagonal across the largest photo with the maximum reference
	// length per pixel needs fewer than 2^53 one-foot strands (in either unit).
	return &Measurement{Length: length, Unit: ref.Unit, Strands: wholeStrands(length / strandLength)}, nil
}

// wholeStrands counts a positive run, whose floating-point ratio may have
// underflowed. Snap only near positive integers, not near zero.
func wholeStrands(ratio float64) int64 {
	nearest := math.Round(ratio)
	if nearest > 0 {
		ulp := math.Nextafter(nearest, math.Inf(1)) - nearest
		if math.Abs(ratio-nearest) <= min(4*ulp, 0.125) {
			ratio = nearest
		}
	}
	return max(1, int64(math.Ceil(ratio)))
}
