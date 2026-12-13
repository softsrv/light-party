package app_test

import (
	"math/big"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/softsrv/light-party/internal/design"
)

// referenceCheckSQL builds the whole designs_reference_check predicate from
// its Go owners: the units, length bounds and photo dimensions. Segment
// coordinates are fractions in [0, 1] (design.Segment). The integration test
// has Postgres render this predicate and requires its definition to equal the
// migrated constraint's whole definition, so any difference on either side
// fails, wherever in the predicate it is.
func referenceCheckSQL(units []string, minLength, maxLength float64, minPixels, maxPixels int) string {
	quoted := make([]string, len(units))
	for i, u := range units {
		quoted[i] = "'" + strings.ReplaceAll(u, "'", "''") + "'"
	}
	// Exponent form is always a numeric literal in PostgreSQL, as the
	// migration's 0.000001 and 1e9 are; 'f' form would make 1e9 an int4
	// literal, which pg_get_constraintdef renders differently.
	length := func(v float64) string { return strconv.FormatFloat(v, 'e', -1, 64) }
	pixels := minMax(strconv.Itoa(minPixels), strconv.Itoa(maxPixels))
	return "num_nonnulls(ref_x1, ref_y1, ref_x2, ref_y2, ref_length, ref_unit, photo_w, photo_h) = 0 OR (" +
		"ref_x1 BETWEEN 0 AND 1 AND ref_y1 BETWEEN 0 AND 1 AND ref_x2 BETWEEN 0 AND 1 AND ref_y2 BETWEEN 0 AND 1" +
		" AND ref_length " + minMax(length(minLength), length(maxLength)) +
		" AND ref_unit IN (" + strings.Join(quoted, ", ") + ")" +
		" AND photo_w " + pixels + " AND photo_h " + pixels +
		") IS TRUE"
}

func minMax(lo, hi string) string { return "BETWEEN " + lo + " AND " + hi }

// goReferenceCheck is the predicate the design package's constants define.
func goReferenceCheck() string {
	return referenceCheckSQL(design.Units(), design.MinReferenceLength, design.MaxReferenceLength,
		design.MinPhotoDimension, design.MaxPhotoDimension)
}

var (
	spaces       = regexp.MustCompile(`\s+`)
	numberToken  = regexp.MustCompile(`\b\d+(?:\.\d+)?(?:[eE][+-]?\d+)?\b`)
	migrationChk = regexp.MustCompile(`(?s)ADD CONSTRAINT designs_reference_check CHECK \((.*)\);\s*$`)
)

// pgLiteral is how PostgreSQL types and stores a numeric literal token: digits
// only are int4, else int8 when they fit, else numeric; a point or exponent
// makes numeric, whose stored scale is its fraction digits less its exponent.
// The result is what pg_get_constraintdef renders from, so two tokens with the
// same pgLiteral deparse alike (1e9 and 1e+09) and two without do not (1e9 and
// 1000000000).
func pgLiteral(t *testing.T, tok string) string {
	t.Helper()
	if !strings.ContainsAny(tok, ".eE") {
		if _, err := strconv.ParseInt(tok, 10, 32); err == nil {
			return "int4:" + tok
		}
		if _, err := strconv.ParseInt(tok, 10, 64); err == nil {
			return "int8:" + tok
		}
	}
	mantissa, exp := tok, 0
	if i := strings.IndexAny(tok, "eE"); i >= 0 {
		e, err := strconv.Atoi(tok[i+1:])
		if err != nil {
			t.Fatalf("number %q: %v", tok, err)
		}
		mantissa, exp = tok[:i], e
	}
	scale := 0
	if i := strings.IndexByte(mantissa, '.'); i >= 0 {
		scale = len(mantissa) - i - 1
	}
	scale = max(scale-exp, 0)
	v, ok := new(big.Rat).SetString(tok)
	if !ok {
		t.Fatalf("number %q: not a decimal", tok)
	}
	return "numeric:" + v.FloatString(scale)
}

// canonicalSQL folds layout and the spellings PostgreSQL stores alike, and
// keeps each literal's type and scale, so two predicates compare equal only
// when pg_get_constraintdef would render them alike.
func canonicalSQL(t *testing.T, s string) string {
	t.Helper()
	s = strings.TrimSpace(spaces.ReplaceAllString(s, " "))
	s = strings.ReplaceAll(strings.ReplaceAll(s, "( ", "("), " )", ")")
	return numberToken.ReplaceAllStringFunc(s, func(n string) string { return pgLiteral(t, n) })
}

func TestCanonicalSQLKeepsLiteralTypes(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		same bool
	}{
		{"1e9", "1e+09", true},
		{"1e9", "1000000000", false},
		{"1e9", "1000000000.0", false},
		{"0.000001", "1e-06", true},
		{"0.000001", "0.0000010", false},
		{"1", "1.0", false},
		{"1000000", "1000000", true},
		{"2147483647", "2147483648", false},
		{"7.5e+00", "7.5", true},
	} {
		if got := canonicalSQL(t, "x BETWEEN "+tc.a) == canonicalSQL(t, "x BETWEEN "+tc.b); got != tc.same {
			t.Errorf("%s vs %s: same=%v, want %v", tc.a, tc.b, got, tc.same)
		}
	}
	for tok, want := range map[string]string{
		"1": "int4:1", "1000000": "int4:1000000", "2147483648": "int8:2147483648",
		"1e9": "numeric:1000000000", "0.000001": "numeric:0.000001", "1e-06": "numeric:0.000001",
	} {
		if got := pgLiteral(t, tok); got != want {
			t.Errorf("pgLiteral(%s) = %s, want %s", tok, got, want)
		}
	}
}

// TestReferenceCheckSQLLiteralTypes sweeps every literal of the Go-built and
// migrated predicates, in order, so a literal typed differently from the
// migration's (an int4 1000000000 against numeric 1e9) fails here, before the
// live pg_get_constraintdef comparison could report it.
func TestReferenceCheckSQLLiteralTypes(t *testing.T) {
	src, err := os.ReadFile("../../db/migrations/000010_add_design_reference.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	m := migrationChk.FindSubmatch(src)
	if m == nil {
		t.Fatal("000010 has no designs_reference_check CHECK clause")
	}
	got := numberToken.FindAllString(goReferenceCheck(), -1)
	want := numberToken.FindAllString(string(m[1]), -1)
	if len(got) != len(want) {
		t.Fatalf("Go-built check has %d literals %v, migration has %d %v", len(got), got, len(want), want)
	}
	for i := range want {
		if g, w := pgLiteral(t, got[i]), pgLiteral(t, want[i]); g != w {
			t.Errorf("literal %d: Go-built %s is %s, migration %s is %s", i, got[i], g, want[i], w)
		}
	}
}

func TestReferenceCheckSQLMatchesMigration(t *testing.T) {
	src, err := os.ReadFile("../../db/migrations/000010_add_design_reference.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	m := migrationChk.FindSubmatch(src)
	if m == nil {
		t.Fatal("000010 has no designs_reference_check CHECK clause")
	}
	if got, want := canonicalSQL(t, goReferenceCheck()), canonicalSQL(t, string(m[1])); got != want {
		t.Fatalf("Go-built check differs from migration 000010:\n got %s\nwant %s", got, want)
	}
}

func TestReferenceCheckSQLFollowsEveryOwner(t *testing.T) {
	base := goReferenceCheck()
	units := append(design.Units(), "yd")
	for name, changed := range map[string]string{
		"unit added": referenceCheckSQL(units, design.MinReferenceLength, design.MaxReferenceLength,
			design.MinPhotoDimension, design.MaxPhotoDimension),
		"unit dropped": referenceCheckSQL(design.Units()[1:], design.MinReferenceLength, design.MaxReferenceLength,
			design.MinPhotoDimension, design.MaxPhotoDimension),
		"min length": referenceCheckSQL(design.Units(), design.MinReferenceLength*2, design.MaxReferenceLength,
			design.MinPhotoDimension, design.MaxPhotoDimension),
		"max length": referenceCheckSQL(design.Units(), design.MinReferenceLength, design.MaxReferenceLength*2,
			design.MinPhotoDimension, design.MaxPhotoDimension),
		"min pixels": referenceCheckSQL(design.Units(), design.MinReferenceLength, design.MaxReferenceLength,
			design.MinPhotoDimension+1, design.MaxPhotoDimension),
		"max pixels": referenceCheckSQL(design.Units(), design.MinReferenceLength, design.MaxReferenceLength,
			design.MinPhotoDimension, design.MaxPhotoDimension+1),
	} {
		if canonicalSQL(t, changed) == canonicalSQL(t, base) {
			t.Errorf("%s: check SQL unchanged: %s", name, changed)
		}
	}
	if added := referenceCheckSQL(units, 1, 2, 1, 2); !strings.Contains(added, "ref_unit IN ('ft', 'm', 'yd')") {
		t.Errorf("unit list not rendered whole: %s", added)
	}
}
