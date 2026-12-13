package app_test

import (
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

var (
	// refUnitList matches Postgres' rendering of ref_unit IN ('ft', 'm'), which
	// is ref_unit = ANY (ARRAY['ft'::text, 'm'::text]).
	refUnitList = regexp.MustCompile(`\bref_unit\s*=\s*ANY\s*\(\s*\(?ARRAY\[([^\]]*)\]`)
	refUnitWord = regexp.MustCompile(`\bref_unit\b`)
	nonNulls    = regexp.MustCompile(`\bnum_nonnulls\s*\([^)]*\)`)
	orWord      = regexp.MustCompile(`(?i)\bOR\b`)
	notWord     = regexp.MustCompile(`(?i)\bNOT\b`)
	quotedUnit  = regexp.MustCompile(`'([^']*)'`)
)

// constraintUnits returns the units the designs_reference_check definition
// allows. It fails closed: the whole unit predicate must be one
// ref_unit = ANY (ARRAY[...]) list ANDed with the other bounds. Any other
// reference to ref_unit (an extra comparison, a pattern, a second list), any
// OR besides the all-unset branch, or any NOT is an error, because the
// definition could then accept a unit the list does not show.
func constraintUnits(def string) ([]string, error) {
	if n := len(orWord.FindAllString(def, -1)); n != 1 {
		return nil, fmt.Errorf("want exactly one OR (the all-unset branch), found %d", n)
	}
	if notWord.MatchString(def) {
		return nil, fmt.Errorf("definition negates a predicate")
	}
	rest := nonNulls.ReplaceAllString(def, "num_nonnulls()")
	if n := len(refUnitWord.FindAllString(rest, -1)); n != 1 {
		return nil, fmt.Errorf("want ref_unit in exactly one predicate, found %d", n)
	}
	list := refUnitList.FindStringSubmatch(rest)
	if list == nil {
		return nil, fmt.Errorf("ref_unit predicate is not an = ANY (ARRAY[...]) list")
	}
	var units []string
	for _, m := range quotedUnit.FindAllStringSubmatch(list[1], -1) {
		units = append(units, m[1])
	}
	if len(units) == 0 {
		return nil, fmt.Errorf("ref_unit list is empty")
	}
	return units, nil
}

// pgReferenceCheck is how Postgres renders migration 000010's check.
const pgReferenceCheck = `CHECK (((num_nonnulls(ref_x1, ref_y1, ref_x2, ref_y2, ref_length, ref_unit, photo_w, photo_h) = 0) OR (((ref_x1 >= (0)::double precision) AND (ref_x1 <= (1)::double precision) AND (ref_length >= (0.000001)::double precision) AND (ref_length <= (1000000000)::double precision) AND (ref_unit = ANY (ARRAY['ft'::text, 'm'::text])) AND (photo_w >= 1) AND (photo_w <= 1000000) AND (photo_h >= 1) AND (photo_h <= 1000000)) IS TRUE)))`

func TestConstraintUnits(t *testing.T) {
	got, err := constraintUnits(pgReferenceCheck)
	if err != nil || !reflect.DeepEqual(got, []string{"ft", "m"}) {
		t.Fatalf("rendered 000010 check: got %v, %v; want [ft m]", got, err)
	}
	listed := "(ref_unit = ANY (ARRAY['ft'::text, 'm'::text]))"
	for _, tc := range []struct{ name, replacement string }{
		{"widened by OR equality", "((ref_unit = ANY (ARRAY['ft'::text, 'm'::text])) OR (ref_unit = 'yd'::text))"},
		{"widened by OR list", "((ref_unit = ANY (ARRAY['ft'::text, 'm'::text])) OR (ref_unit = ANY (ARRAY['yd'::text])))"},
		{"widened by OR pattern", "((ref_unit = ANY (ARRAY['ft'::text, 'm'::text])) OR (ref_unit ~~ 'y%'::text))"},
		{"widened by OR on another column", "((ref_unit = ANY (ARRAY['ft'::text, 'm'::text])) OR (ref_length > (0)::double precision))"},
		{"second unit predicate", "(ref_unit = ANY (ARRAY['ft'::text, 'm'::text])) AND (ref_unit <> 'cm'::text)"},
		{"negated list", "(NOT (ref_unit = ANY (ARRAY['cm'::text])))"},
		{"single equality", "(ref_unit = 'ft'::text)"},
		{"no unit predicate", "(ref_x2 >= (0)::double precision)"},
		{"empty list", "(ref_unit = ANY (ARRAY[]::text[]))"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			def := strings.Replace(pgReferenceCheck, listed, tc.replacement, 1)
			if def == pgReferenceCheck {
				t.Fatal("fixture did not change the definition")
			}
			if got, err := constraintUnits(def); err == nil {
				t.Fatalf("accepted %s as units %v; want an error", def, got)
			}
		})
	}
}
