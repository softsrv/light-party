package app_test

import (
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
	length := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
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
	numberToken  = regexp.MustCompile(`\b\d+(?:\.\d+)?(?:e[+-]?\d+)?\b`)
	migrationChk = regexp.MustCompile(`(?s)ADD CONSTRAINT designs_reference_check CHECK \((.*)\);\s*$`)
)

// canonicalSQL folds layout and number spelling (1e9, 1000000000) so two
// spellings of the same predicate compare equal and nothing else does.
func canonicalSQL(t *testing.T, s string) string {
	t.Helper()
	s = strings.TrimSpace(spaces.ReplaceAllString(s, " "))
	s = strings.ReplaceAll(strings.ReplaceAll(s, "( ", "("), " )", ")")
	return numberToken.ReplaceAllStringFunc(s, func(n string) string {
		v, err := strconv.ParseFloat(n, 64)
		if err != nil {
			t.Fatalf("number %q: %v", n, err)
		}
		return strconv.FormatFloat(v, 'g', -1, 64)
	})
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
