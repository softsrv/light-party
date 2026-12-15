package docs_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/yuin/goldmark/ast"
)

// ── Claim 2.6: no testcontainers the module does not require ─────────────

// requiredModules returns the module paths go.mod requires.
func requiredModules(gomod string) []string {
	var mods []string
	for _, line := range strings.Split(gomod, "\n") {
		fs := strings.Fields(strings.TrimPrefix(strings.TrimSpace(line), "require "))
		if len(fs) >= 2 && strings.Contains(fs[0], "/") && strings.HasPrefix(fs[1], "v") {
			mods = append(mods, fs[0])
		}
	}
	return mods
}

// checkNoPhantomTestInfra fails when the rendered text names a
// testcontainers module (any token holding "testcontainers") that go.mod
// does not require. A token names a module only by its whole path or a whole
// trailing part of it (testcontainers-go, testcontainers-go/modules/postgres):
// each add-on module is versioned separately, so requiring the core module
// does not cover naming an add-on. The bare project name is covered by any
// required testcontainers module.
func checkNoPhantomTestInfra(doc, gomod string) error {
	p := parse(doc)
	mods := requiredModules(gomod)
	shown, err := renderedText(p.doc, p.src)
	if err != nil {
		return err
	}
	for _, tok := range strings.Fields(shown) {
		if !strings.Contains(strings.ToLower(tok), "testcontainers") {
			continue
		}
		tok = strings.Trim(tok, "`.,;:()\"'<>")
		if !namesRequiredModule(tok, mods) {
			return fmt.Errorf("names %q, which go.mod does not require", tok)
		}
	}
	return nil
}

// namesRequiredModule reports whether tok is a required module's path, a
// whole trailing part of one, or the bare project name with a testcontainers
// module required.
func namesRequiredModule(tok string, mods []string) bool {
	for _, m := range mods {
		if tok == m || strings.HasSuffix(m, "/"+tok) {
			return true
		}
		if strings.EqualFold(tok, "testcontainers") && strings.HasPrefix(m, "github.com/testcontainers/") {
			return true
		}
	}
	return false
}

func TestNoPhantomTestInfra(t *testing.T) {
	t.Parallel()

	const without = "module m\n\ngo 1.27\n\nrequire (\n\tgithub.com/google/uuid v1.6.0\n)\n"
	const with = without + "\nrequire github.com/testcontainers/testcontainers-go v0.30.0\n"
	good := map[string]string{
		"no mention":                      "Tests use `TEST_DATABASE_URL`.\n",
		"mention only in comment":         "<!-- uses testcontainers-go -->\n",
		"comment under Integration Tests": "### Integration Tests\n\n<!--\nRun tests with testcontainers-go\n-->\n\nText.\n",
		"inline comment":                  "Tests use Postgres <!-- not testcontainers-go -->.\n",
		"adjacent comments":               "<!-- keep for reference --> <!-- testcontainers-go; docker-compose.test.yml -->\n",
		"adjacent comments no gap":        "<!-- a --><!-- testcontainers-go -->\n",
		"inline adjacent comments":        "Tests use Postgres <!-- a --> <!-- testcontainers-go -->.\n",
	}
	for _, name := range sortedKeys(good) {
		if err := checkNoPhantomTestInfra(good[name], without); err != nil {
			t.Errorf("%s: good fixture rejected: %v", name, err)
		}
	}
	if err := checkNoPhantomTestInfra("Uses `testcontainers-go`.\n", with); err != nil {
		t.Errorf("a required module may be named: %v", err)
	}
	// The core module does not cover a separately versioned add-on.
	for _, d := range []string{"Uses `github.com/testcontainers/testcontainers-go/modules/postgres`.\n", "Uses testcontainers-go/modules/postgres.\n", "Uses `testcontainers`-go-old.\n"} {
		if err := checkNoPhantomTestInfra(d, with); err == nil {
			t.Errorf("%q with only the core module required: check passed, want failure", d)
		}
	}
	const withPostgres = with + "require github.com/testcontainers/testcontainers-go/modules/postgres v0.30.0\n"
	if err := checkNoPhantomTestInfra("Uses `github.com/testcontainers/testcontainers-go/modules/postgres`.\n", withPostgres); err != nil {
		t.Errorf("a required add-on may be named: %v", err)
	}
	bad := map[string]string{
		"prose":             "Tests use testcontainers-go.\n",
		"code span":         "Tests use `github.com/testcontainers/testcontainers-go`.\n",
		"heading":           "## Testcontainers\n",
		"fence":             "```\nmake test-integration # uses testcontainers\n```\n",
		"list item":         "- testcontainers-go/modules/postgres\n",
		"capitalised":       "Testcontainers starts Postgres.\n",
		"autolink":          "## <https://golang.testcontainers.org/>\n",
		"split by emphasis": "Tests use test**containers**.\n",
		"details summary":   "### Integration Tests\n\n<details>\n<summary>Run tests with testcontainers-go</summary>\n\nSteps.\n\n</details>\n",
		"inline raw HTML":   "Tests use <b>testcontainers</b>-go.\n",
		"html block":        "<div>testcontainers-go</div>\n",
		"comment then tag":  "<!-- a --> <b>testcontainers</b>\n",
		"comment then text": "<!-- a --> uses testcontainers-go\n",
		"text between":      "<!-- a --> testcontainers-go <!-- b -->\n",
		"inline then tag":   "Tests use <!-- a --><b>testcontainers</b>.\n",
	}
	for _, name := range []string{"adjacent comments", "adjacent comments no gap"} {
		if !hasKind(good[name], ast.KindHTMLBlock) {
			t.Errorf("good %s: fixture holds no HTML block", name)
		}
	}
	for _, name := range []string{"comment then tag", "comment then text", "text between"} {
		if !hasKind(bad[name], ast.KindHTMLBlock) {
			t.Errorf("bad %s: fixture holds no HTML block", name)
		}
	}
	for _, name := range sortedKeys(bad) {
		if err := checkNoPhantomTestInfra(bad[name], without); err == nil {
			t.Errorf("%s: check passed, want failure", name)
		}
	}

	gomod := readRepo(t, "go.mod")
	for _, f := range []string{"docs/05-infrastructure.md", "CLAUDE.md"} {
		real := readRepo(t, f)
		if err := checkNoPhantomTestInfra(real, gomod); err != nil {
			t.Errorf("%s: %v", f, err)
		}
		if err := checkNoPhantomTestInfra(real+"\nIntegration tests use testcontainers-go.\n", gomod); err == nil {
			t.Errorf("%s with testcontainers back: check passed, want failure", f)
		}
		if err := checkNoPhantomTestInfra(real+"\n<details>\n<summary>Run tests with testcontainers-go</summary>\n\nSteps.\n\n</details>\n", gomod); err == nil {
			t.Errorf("%s with a testcontainers <details> block: check passed, want failure", f)
		}
		if err := checkNoPhantomTestInfra(real+"\n<!-- Run tests with testcontainers-go -->\n", gomod); err != nil {
			t.Errorf("%s with testcontainers only in a comment rejected: %v", f, err)
		}
		if err := checkNoPhantomTestInfra(real+"\n<!-- keep for reference --> <!-- testcontainers-go; docker-compose.test.yml -->\n", gomod); err != nil {
			t.Errorf("%s with testcontainers only in adjacent comments rejected: %v", f, err)
		}
	}
}
