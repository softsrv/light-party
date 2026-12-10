package app

import (
	"github.com/softsrv/light-party/internal/catalog"
	"github.com/softsrv/light-party/internal/design"
)

// ShoppingLine is the total of one catalog light across every run that uses it.
// Strands is the sum of the per-run strand counts and Length the sum of the run
// lengths, in Unit, so two 30 ft runs of 25 ft strands need 4 strands, not 3.
type ShoppingLine struct {
	Light   catalog.Light
	Strands int64
	Length  float64
	Unit    string
}

// ShoppingSummary is what the shopping list shows for one layout.
// Calibrated says whether a reference measurement is set. Placed is true when
// there is something to buy or, without a reference, to measure: any placement
// when uncalibrated, and at least one run needing a strand when calibrated.
// Lines is empty unless the design is calibrated and placed.
type ShoppingSummary struct {
	Placed     bool
	Calibrated bool
	Lines      []ShoppingLine
}

// ShoppingList groups the per-run estimates by catalog light, in the order each
// light first appears in layout. Runs with zero strands (single points) add
// nothing, and a light with no counted run gets no line. estimates[i] must
// measure layout[i]; with no estimates (no reference) the list is empty.
func ShoppingList(layout []Placement, estimates []design.Measurement) []ShoppingLine {
	lines := []ShoppingLine{}
	index := map[string]int{}
	for i, p := range layout {
		if i >= len(estimates) || estimates[i].Strands == 0 {
			continue
		}
		at, seen := index[p.LightID]
		if !seen {
			light, _ := catalog.Get(p.LightID)
			at = len(lines)
			index[p.LightID] = at
			lines = append(lines, ShoppingLine{Light: light, Unit: estimates[i].Unit})
		}
		lines[at].Strands += estimates[i].Strands
		lines[at].Length += estimates[i].Length
	}
	return lines
}

// NewShoppingSummary is the one place the page state and the lines are decided;
// both Get and PreviewShopping call it over measureLayout's output.
func NewShoppingSummary(ref *design.Reference, layout []Placement, estimates []design.Measurement) ShoppingSummary {
	if ref == nil {
		return ShoppingSummary{Placed: len(layout) > 0, Lines: []ShoppingLine{}}
	}
	lines := ShoppingList(layout, estimates)
	return ShoppingSummary{Placed: len(lines) > 0, Calibrated: true, Lines: lines}
}
