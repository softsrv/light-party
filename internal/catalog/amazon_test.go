package catalog

import (
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func parseSearch(t *testing.T, raw string) (*url.URL, url.Values) {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse %q: %v", raw, err)
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		t.Fatalf("parse query %q: %v", u.RawQuery, err)
	}
	return u, q
}

func TestSearchURLEveryLightNamesItsAttributes(t *testing.T) {
	for _, l := range All() {
		u, q := parseSearch(t, SearchURL(l, ""))
		if u.Scheme != "https" || u.Host != "www.amazon.com" || u.Path != "/s" {
			t.Fatalf("%s: got %s, want an https www.amazon.com/s search", l.ID, u)
		}
		k := q.Get("k")
		for _, want := range []string{l.StyleName(), l.ColourName(), l.BulbSizeName(), strconv.Itoa(l.LengthFt) + " ft"} {
			if !strings.Contains(k, want) {
				t.Fatalf("%s: query %q lacks %q", l.ID, k, want)
			}
		}
		if len(q) != 1 {
			t.Fatalf("%s: want only the k parameter without a tag, got %v", l.ID, q)
		}
	}
}

func TestSearchURLTag(t *testing.T) {
	l, ok := Get("c9-warm-white-c9-25ft")
	if !ok {
		t.Fatal("fixture light missing from catalog")
	}
	for _, tc := range []struct {
		name, tag, want string // want is "" when no tag parameter is expected
	}{
		{"empty", "", ""},
		{"blank", "  \t", ""},
		{"plain", "party-20", "party-20"},
		{"trimmed", " party-20 ", "party-20"},
		{"reserved characters", "a&tag=evil b+c#d=e/é", "a&tag=evil b+c#d=e/é"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := SearchURL(l, tc.tag)
			_, q := parseSearch(t, raw)
			if tc.want == "" {
				if q.Has("tag") {
					t.Fatalf("got a tag in %s, want none", raw)
				}
				return
			}
			if got := q["tag"]; len(got) != 1 || got[0] != tc.want {
				t.Fatalf("tag = %q, want exactly [%q] in %s", got, tc.want, raw)
			}
			if len(q["k"]) != 1 {
				t.Fatalf("a tag value injected or dropped the query: %s", raw)
			}
			if strings.ContainsAny(raw, " #") {
				t.Fatalf("URL is not escaped: %s", raw)
			}
		})
	}
}

func TestSearchURLEscapesNames(t *testing.T) {
	l := Light{ID: "x", Style: "weird&style", Colour: "red=blue", BulbSize: "5 mm#", LengthFt: 25}
	raw := SearchURL(l, "")
	if rest := strings.TrimPrefix(raw, "https://www.amazon.com/s?k="); strings.ContainsAny(rest, " #&=") {
		t.Fatalf("unescaped query value in %s", raw)
	}
	_, q := parseSearch(t, raw)
	if len(q) != 1 {
		t.Fatalf("query keys = %v, want only k", q)
	}
	for _, want := range []string{"weird&style", "red=blue", "5 mm#", "25 ft"} {
		if !strings.Contains(q.Get("k"), want) {
			t.Fatalf("query %q lacks %q", q.Get("k"), want)
		}
	}
}

func TestLightNames(t *testing.T) {
	l, _ := Get("mini-red-m5-50ft")
	if l.StyleName() != "Mini" || l.ColourName() != "Red" || l.BulbSizeName() != "M5" {
		t.Fatalf("got %q %q %q", l.StyleName(), l.ColourName(), l.BulbSizeName())
	}
}
