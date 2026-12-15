package docs_test

import (
	"fmt"
	"io/fs"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/yuin/goldmark/ast"
)

// ── Claim 2.1: docs/02 lists exactly the migrations on disk ──────────────

// checkMigrations requires the fenced block(s) under "## Migration Strategy"
// to list, one per line, exactly the .sql files in db/migrations of fsys:
// none missing, none that do not exist, none twice.
func checkMigrations(doc string, fsys fs.FS) error {
	entries, err := fs.ReadDir(fsys, "db/migrations")
	if err != nil {
		return err
	}
	onDisk := map[string]bool{}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			onDisk[e.Name()] = true
		}
	}
	if len(onDisk) == 0 {
		return fmt.Errorf("db/migrations holds no .sql files")
	}
	p := parse(doc)
	body, err := section(blocks(p), p.src, 2, "Migration Strategy")
	if err != nil {
		return err
	}
	listed := map[string]int{}
	for _, f := range fencesOf(body) {
		for _, line := range fenceLines(f, p.src) {
			line = strings.TrimSpace(line)
			if line != "" && line != "db/migrations/" {
				listed[line]++
			}
		}
	}
	var problems []string
	for _, name := range sortedKeys(onDisk) {
		if listed[name] == 0 {
			problems = append(problems, "missing "+name)
		}
	}
	for _, name := range sortedKeys(listed) {
		switch {
		case !onDisk[name]:
			problems = append(problems, name+" is not in db/migrations")
		case listed[name] > 1:
			problems = append(problems, name+" is listed twice")
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("## Migration Strategy: %s", strings.Join(problems, "; "))
	}
	return nil
}

// ── Claim 2.2: docs/02 shows the real db/sqlc.yaml ───────────────────────

// normalizeYAML ignores trailing whitespace and trailing blank lines only;
// indentation is kept so a nesting drift fails.
func normalizeYAML(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t")
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return strings.Join(lines, "\n")
}

// checkSqlcConfig requires exactly one yaml fence under "## sqlc
// Configuration" and that it equals the real sqlc.yaml.
func checkSqlcConfig(doc, sqlcYAML string) error {
	p := parse(doc)
	body, err := section(blocks(p), p.src, 2, "sqlc Configuration")
	if err != nil {
		return err
	}
	var yamls []*ast.FencedCodeBlock
	for _, f := range fencesOf(body) {
		if string(f.Language(p.src)) == "yaml" {
			yamls = append(yamls, f)
		}
	}
	if len(yamls) != 1 {
		return fmt.Errorf("## sqlc Configuration holds %d yaml fences; want exactly 1", len(yamls))
	}
	got := normalizeYAML(strings.Join(fenceLines(yamls[0], p.src), "\n"))
	if want := normalizeYAML(sqlcYAML); got != want {
		return fmt.Errorf("## sqlc Configuration yaml differs from db/sqlc.yaml:\n--- doc\n%s\n--- file\n%s", got, want)
	}
	return nil
}

func migrationFS(names ...string) fs.FS {
	m := fstest.MapFS{}
	for _, n := range names {
		m["db/migrations/"+n] = &fstest.MapFile{Data: []byte("x")}
	}
	return m
}

func TestMigrations(t *testing.T) {
	t.Parallel()

	const head = "# D\n\n## Migration Strategy\n\n"
	doc := func(body string) string { return head + body }
	fence := "```\ndb/migrations/\n  000001_a.up.sql\n  000001_a.down.sql\n```\n"
	fsys := migrationFS("000001_a.up.sql", "000001_a.down.sql")
	if err := checkMigrations(doc(fence), fsys); err != nil {
		t.Fatalf("good fixture rejected: %v", err)
	}
	bad := map[string]struct {
		doc  string
		fsys fs.FS
	}{
		"migration missing from doc":   {doc("```\n000001_a.up.sql\n```\n"), fsys},
		"migration not on disk":        {doc(fence), migrationFS("000001_a.up.sql", "000001_a.down.sql", "000002_b.up.sql", "000002_b.down.sql")},
		"listed file does not exist":   {doc("```\n000001_a.up.sql\n000001_a.down.sql\n000002_b.up.sql\n```\n"), fsys},
		"listed twice":                 {doc("```\n000001_a.up.sql\n000001_a.down.sql\n000001_a.up.sql\n```\n"), fsys},
		"renamed on disk":              {doc(fence), migrationFS("000001_c.up.sql", "000001_c.down.sql")},
		"only in a comment":            {doc("<!--\n" + fence + "-->\n"), fsys},
		"only in prose":                {doc("000001_a.up.sql and 000001_a.down.sql\n"), fsys},
		"only in a heading":            {doc("### 000001_a.up.sql\n\n### 000001_a.down.sql\n"), fsys},
		"empty list item":              {doc("-\n"), fsys},
		"in another section":           {"# D\n\n## Other\n\n" + fence + "\n## Migration Strategy\n\nText.\n", fsys},
		"duplicate section lists them": {doc("Text.\n\n") + "## Migration Strategy\n\n" + fence, fsys},
		"no migrations on disk":        {doc(fence), migrationFS()},
		"no heading":                   {"# D\n\n" + fence, fsys},
	}
	for _, name := range sortedKeys(bad) {
		if err := checkMigrations(bad[name].doc, bad[name].fsys); err == nil {
			t.Errorf("%s: check passed, want failure", name)
		}
	}

	real := readRepo(t, "docs/02-database.md")
	root := os.DirFS("..")
	if err := checkMigrations(real, root); err != nil {
		t.Errorf("docs/02-database.md: %v", err)
	}
	// The doc as it was before migrations 000005-000008 were listed.
	stale := revert(t, real, "  000008_create_photos.down.sql\n", "")
	if err := checkMigrations(stale, root); err == nil {
		t.Error("real doc without migration 000008: check passed, want failure")
	}
}

func TestSqlcConfig(t *testing.T) {
	t.Parallel()

	const yml = "version: \"2\"\nsql:\n  - engine: \"postgresql\"\n    queries: \"queries/\"\n"
	doc := func(body string) string { return "# D\n\n## sqlc Configuration\n\n" + body }
	good := doc("```yaml\n" + yml + "```\n")
	if err := checkSqlcConfig(good, yml); err != nil {
		t.Fatalf("good fixture rejected: %v", err)
	}
	if err := checkSqlcConfig(doc("```yaml\n"+strings.ReplaceAll(strings.TrimSuffix(yml, "\n"), "\n", "  \n")+"\n\n\n```\n"), yml); err != nil {
		t.Errorf("trailing whitespace and blank lines must be ignored: %v", err)
	}
	bad := map[string]string{
		"stale queries path": doc("```yaml\n" + strings.Replace(yml, "queries/", "db/queries/", 1) + "```\n"),
		"stale driver key":   doc("```yaml\n" + yml + "    sql_driver: \"pgx/v5\"\n```\n"),
		"indentation drift":  doc("```yaml\n" + strings.Replace(yml, "    queries", "  queries", 1) + "```\n"),
		"line dropped":       doc("```yaml\nversion: \"2\"\nsql:\n  - engine: \"postgresql\"\n```\n"),
		"only in a comment":  doc("<!--\n```yaml\n" + yml + "```\n-->\n"),
		"in prose":           doc(strings.ReplaceAll(yml, "\n", " ") + "\n"),
		"not a yaml fence":   doc("```\n" + yml + "```\n"),
		"two yaml fences":    doc("```yaml\n" + yml + "```\n\n```yaml\n" + yml + "```\n"),
		"in another section": "# D\n\n## Other\n\n```yaml\n" + yml + "```\n\n## sqlc Configuration\n\nText.\n",
		"duplicate section":  good + "\n## sqlc Configuration\n\n```yaml\n" + yml + "```\n",
		"empty fence":        doc("```yaml\n```\n"),
		"no heading":         "# D\n\n```yaml\n" + yml + "```\n",
	}
	for _, name := range sortedKeys(bad) {
		if err := checkSqlcConfig(bad[name], yml); err == nil {
			t.Errorf("%s: check passed, want failure", name)
		}
	}

	real := readRepo(t, "docs/02-database.md")
	sqlc := readRepo(t, "db/sqlc.yaml")
	if err := checkSqlcConfig(real, sqlc); err != nil {
		t.Errorf("docs/02-database.md: %v", err)
	}
	for _, old := range []string{"    queries: \"queries/\"", "        sql_package: \"pgx/v5\"", "        emit_empty_slices: true", "            go_type: \"github.com/google/uuid.UUID\""} {
		repl := strings.TrimSpace(old) + "  # drift"
		if strings.Contains(old, "queries") {
			repl = "    queries: \"db/queries/\""
		}
		if err := checkSqlcConfig(revert(t, real, old, repl), sqlc); err == nil {
			t.Errorf("real doc with %q changed: check passed, want failure", old)
		}
	}
}
