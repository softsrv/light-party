// Package catalog is the built-in set of Christmas lights a design can use.
//
// It is fixed seed data compiled into the app: no database and no outside
// call. Lights are generated from four small tables (styles, colours, bulb
// sizes and strand lengths) so the listing is large while the source stays
// short. Lengths are in feet.
package catalog

import "fmt"

// Style is a kind of light, with the bulb sizes and strand lengths it is sold in.
type Style struct {
	ID        string
	Name      string
	BulbSizes []string // ids of BulbSize
	Lengths   []int    // strand lengths in feet
}

// Colour is a light colour. Hex is the swatch shown for it.
type Colour struct {
	ID   string
	Name string
	Hex  string
}

// BulbSize is a bulb size.
type BulbSize struct {
	ID   string
	Name string
}

// Light is one catalog entry. Style, Colour and BulbSize are ids into the
// catalog's tables; Hex is the colour's swatch.
type Light struct {
	ID       string
	Name     string
	Style    string
	Colour   string
	BulbSize string
	LengthFt int
	Hex      string
}

// Criteria selects lights. A zero field matches any value.
type Criteria struct {
	Style    string
	Colour   string
	BulbSize string
	LengthFt int
}

var (
	styles = []Style{
		{ID: "c9", Name: "C9", BulbSizes: []string{"c9"}, Lengths: []int{25, 50, 100}},
		{ID: "mini", Name: "Mini", BulbSizes: []string{"5mm", "m5"}, Lengths: []int{20, 50, 100}},
		{ID: "icicle", Name: "Icicle", BulbSizes: []string{"5mm"}, Lengths: []int{9, 16, 25}},
		{ID: "net", Name: "Net", BulbSizes: []string{"5mm"}, Lengths: []int{4, 6, 9}},
	}
	colours = []Colour{
		{ID: "warm-white", Name: "Warm white", Hex: "#ffd9a0"},
		{ID: "cool-white", Name: "Cool white", Hex: "#e8f1ff"},
		{ID: "red", Name: "Red", Hex: "#e53935"},
		{ID: "green", Name: "Green", Hex: "#43a047"},
		{ID: "blue", Name: "Blue", Hex: "#1e88e5"},
		{ID: "multicolor", Name: "Multicolor", Hex: "#8e44ad"},
	}
	bulbSizes = []BulbSize{
		{ID: "c9", Name: "C9"},
		{ID: "5mm", Name: "5 mm"},
		{ID: "m5", Name: "M5"},
	}
	lengths = []int{4, 6, 9, 16, 20, 25, 50, 100}

	lights = build()
)

// build generates every light from the tables.
func build() []Light {
	sizeNames := make(map[string]string, len(bulbSizes))
	for _, b := range bulbSizes {
		sizeNames[b.ID] = b.Name
	}
	var out []Light
	for _, s := range styles {
		for _, c := range colours {
			for _, b := range s.BulbSizes {
				for _, l := range s.Lengths {
					out = append(out, Light{
						ID:       fmt.Sprintf("%s-%s-%s-%dft", s.ID, c.ID, b, l),
						Name:     fmt.Sprintf("%s %s, %s bulbs, %d ft", c.Name, s.Name, sizeNames[b], l),
						Style:    s.ID,
						Colour:   c.ID,
						BulbSize: b,
						LengthFt: l,
						Hex:      c.Hex,
					})
				}
			}
		}
	}
	return out
}

// All returns every light. The slice is a copy: changing it does not change the catalog.
func All() []Light {
	return append([]Light(nil), lights...)
}

// Get returns the light with the given id, and false when there is none.
func Get(id string) (Light, bool) {
	for _, l := range lights {
		if l.ID == id {
			return l, true
		}
	}
	return Light{}, false
}

// Filter returns the lights that match every non-zero field of f.
func Filter(f Criteria) []Light {
	var out []Light
	for _, l := range lights {
		if (f.Style == "" || l.Style == f.Style) &&
			(f.Colour == "" || l.Colour == f.Colour) &&
			(f.BulbSize == "" || l.BulbSize == f.BulbSize) &&
			(f.LengthFt == 0 || l.LengthFt == f.LengthFt) {
			out = append(out, l)
		}
	}
	return out
}

// Styles returns the style table, deeply copied.
func Styles() []Style {
	out := make([]Style, len(styles))
	for i, s := range styles {
		s.BulbSizes = append([]string(nil), s.BulbSizes...)
		s.Lengths = append([]int(nil), s.Lengths...)
		out[i] = s
	}
	return out
}

// Colours returns the colour table, copied.
func Colours() []Colour { return append([]Colour(nil), colours...) }

// BulbSizes returns the bulb size table, copied.
func BulbSizes() []BulbSize { return append([]BulbSize(nil), bulbSizes...) }

// Lengths returns the strand lengths in feet, copied.
func Lengths() []int { return append([]int(nil), lengths...) }

// StyleName returns the display name of the light's style, or its id when unknown.
func (l Light) StyleName() string {
	for _, s := range styles {
		if s.ID == l.Style {
			return s.Name
		}
	}
	return l.Style
}

// ColourName returns the display name of the light's colour, or its id when unknown.
func (l Light) ColourName() string {
	for _, c := range colours {
		if c.ID == l.Colour {
			return c.Name
		}
	}
	return l.Colour
}

// BulbSizeName returns the display name of the light's bulb size, or its id when unknown.
func (l Light) BulbSizeName() string {
	for _, b := range bulbSizes {
		if b.ID == l.BulbSize {
			return b.Name
		}
	}
	return l.BulbSize
}
