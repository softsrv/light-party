package catalog_test

import (
	"reflect"
	"testing"

	"github.com/softsrv/light-party/internal/catalog"
)

func TestAll_WellFormed(t *testing.T) {
	all := catalog.All()
	if len(all) == 0 {
		t.Fatal("catalog is empty")
	}
	seen := map[string]bool{}
	for _, l := range all {
		if l.ID == "" || seen[l.ID] {
			t.Errorf("empty or duplicate id %q", l.ID)
		}
		seen[l.ID] = true
		if l.Name == "" || l.Style == "" || l.Colour == "" || l.BulbSize == "" || l.Hex == "" {
			t.Errorf("light %q has an empty field: %+v", l.ID, l)
		}
		if l.LengthFt <= 0 {
			t.Errorf("light %q has length %d", l.ID, l.LengthFt)
		}
	}
}

func TestAll_ReferencesExistInTables(t *testing.T) {
	styles := map[string]catalog.Style{}
	for _, s := range catalog.Styles() {
		styles[s.ID] = s
	}
	for _, id := range []string{"c9", "mini", "icicle", "net"} {
		if _, ok := styles[id]; !ok {
			t.Errorf("style %q missing", id)
		}
	}
	colours := map[string]catalog.Colour{}
	for _, c := range catalog.Colours() {
		colours[c.ID] = c
	}
	sizes := map[string]bool{}
	for _, b := range catalog.BulbSizes() {
		sizes[b.ID] = true
	}
	lengths := map[int]bool{}
	for _, n := range catalog.Lengths() {
		lengths[n] = true
	}
	for _, l := range catalog.All() {
		s, ok := styles[l.Style]
		if !ok {
			t.Errorf("%s: unknown style %q", l.ID, l.Style)
		}
		c, ok := colours[l.Colour]
		if !ok {
			t.Errorf("%s: unknown colour %q", l.ID, l.Colour)
		} else if l.Hex != c.Hex {
			t.Errorf("%s: swatch %q, want %q", l.ID, l.Hex, c.Hex)
		}
		if !sizes[l.BulbSize] {
			t.Errorf("%s: unknown bulb size %q", l.ID, l.BulbSize)
		}
		if !lengths[l.LengthFt] {
			t.Errorf("%s: unknown length %d", l.ID, l.LengthFt)
		}
		if !contains(s.BulbSizes, l.BulbSize) || !contains(s.Lengths, l.LengthFt) {
			t.Errorf("%s: size or length not offered by style %q", l.ID, l.Style)
		}
	}
	// Every style's table entries appear in the tables too.
	for _, s := range styles {
		for _, b := range s.BulbSizes {
			if !sizes[b] {
				t.Errorf("style %s offers unknown size %q", s.ID, b)
			}
		}
		for _, n := range s.Lengths {
			if !lengths[n] {
				t.Errorf("style %s offers unknown length %d", s.ID, n)
			}
		}
	}
}

// combo is one (style, colour, bulb size, length) tuple a light stands for.
type combo struct {
	Style, Colour, BulbSize string
	LengthFt                int
}

// TestAll_EveryCompatibleCombinationExactlyOnce derives the expected set from
// the tables alone (each style x every colour x that style's own bulb sizes x
// that style's own lengths) and compares it to All() both ways: a combination
// missing from the catalog, one listed twice, or one the tables do not offer
// each fail.
func TestAll_EveryCompatibleCombinationExactlyOnce(t *testing.T) {
	want := map[combo]bool{}
	for _, s := range catalog.Styles() {
		for _, c := range catalog.Colours() {
			for _, b := range s.BulbSizes {
				for _, n := range s.Lengths {
					want[combo{s.ID, c.ID, b, n}] = true
				}
			}
		}
	}
	if len(want) == 0 {
		t.Fatal("tables offer no combinations")
	}

	got := map[combo]int{}
	for _, l := range catalog.All() {
		got[combo{l.Style, l.Colour, l.BulbSize, l.LengthFt}]++
	}
	for k := range want {
		if n := got[k]; n != 1 {
			t.Errorf("combination %+v appears %d times, want exactly 1", k, n)
		}
	}
	for k, n := range got {
		if !want[k] {
			t.Errorf("combination %+v (%d lights) is not offered by the tables", k, n)
		}
	}
	if len(catalog.All()) != len(want) {
		t.Errorf("All() has %d lights, want %d", len(catalog.All()), len(want))
	}
}

func contains[T comparable](xs []T, x T) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func TestGet(t *testing.T) {
	for _, want := range catalog.All() {
		got, ok := catalog.Get(want.ID)
		if !ok || got != want {
			t.Errorf("Get(%q) = %+v, %v; want %+v", want.ID, got, ok, want)
		}
	}
	for _, id := range []string{"", "nope", "C9-RED-C9-25FT"} {
		if l, ok := catalog.Get(id); ok {
			t.Errorf("Get(%q) = %+v, want not found", id, l)
		}
	}
}

func expect(pred func(catalog.Light) bool) []catalog.Light {
	var out []catalog.Light
	for _, l := range catalog.All() {
		if pred(l) {
			out = append(out, l)
		}
	}
	return out
}

func TestFilter_EveryTableValue(t *testing.T) {
	check := func(name string, c catalog.Criteria, pred func(catalog.Light) bool) {
		t.Helper()
		got, want := catalog.Filter(c), expect(pred)
		if len(want) == 0 {
			t.Errorf("%s: expected set is empty", name)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %d lights, want %d", name, len(got), len(want))
		}
	}
	for _, s := range catalog.Styles() {
		check("style "+s.ID, catalog.Criteria{Style: s.ID}, func(l catalog.Light) bool { return l.Style == s.ID })
	}
	for _, c := range catalog.Colours() {
		check("colour "+c.ID, catalog.Criteria{Colour: c.ID}, func(l catalog.Light) bool { return l.Colour == c.ID })
	}
	for _, b := range catalog.BulbSizes() {
		check("size "+b.ID, catalog.Criteria{BulbSize: b.ID}, func(l catalog.Light) bool { return l.BulbSize == b.ID })
	}
	for _, n := range catalog.Lengths() {
		check("length", catalog.Criteria{LengthFt: n}, func(l catalog.Light) bool { return l.LengthFt == n })
	}
	check("combined", catalog.Criteria{Style: "mini", Colour: "red", BulbSize: "5mm", LengthFt: 50},
		func(l catalog.Light) bool {
			return l.Style == "mini" && l.Colour == "red" && l.BulbSize == "5mm" && l.LengthFt == 50
		})
	if got := catalog.Filter(catalog.Criteria{}); !reflect.DeepEqual(got, catalog.All()) {
		t.Error("empty criteria should return every light")
	}
	if got := catalog.Filter(catalog.Criteria{Style: "nope"}); len(got) != 0 {
		t.Errorf("unknown style matched %d lights", len(got))
	}
}

func TestAll_CallerCannotChangeCatalog(t *testing.T) {
	first := catalog.All()
	id := first[0].ID
	n := len(first)
	first[0].Name = "changed"
	first[0].LengthFt = -1
	_ = append(first[:1], first[2:]...) // shifts elements in the shared backing array if shared

	again := catalog.All()
	if len(again) != n {
		t.Fatalf("length changed: %d, want %d", len(again), n)
	}
	if again[0].ID != id || again[0].Name == "changed" || again[0].LengthFt <= 0 {
		t.Errorf("All() saw the caller's edit: %+v", again[0])
	}
	if l, _ := catalog.Get(id); l.Name == "changed" || l.LengthFt <= 0 {
		t.Errorf("Get saw the caller's edit: %+v", l)
	}
}

func TestStyles_CallerCannotChangeCatalog(t *testing.T) {
	s := catalog.Styles()
	s[0].Lengths[0] = 999
	s[0].BulbSizes[0] = "x"
	s[0].ID = "x"
	again := catalog.Styles()
	if again[0].ID == "x" || again[0].Lengths[0] == 999 || again[0].BulbSizes[0] == "x" {
		t.Error("Styles() shares memory with the catalog")
	}
}
