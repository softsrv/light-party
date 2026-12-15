package docs_test

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/yuin/goldmark/ast"
)

// ── Claim 2.3: no code span or link names a repo path that is gone ───────

// linkPathOf returns the repo path a relative link destination names, from
// the directory dir of the document that holds it.
func linkPathOf(dir, dest string) (string, bool) {
	if i := strings.IndexAny(dest, "#?"); i >= 0 {
		dest = dest[:i]
	}
	if dest == "" || strings.HasPrefix(dest, "/") || strings.Contains(dest, ":") {
		return "", false
	}
	return path.Join(dir, dest), true
}

// checkRepoPaths requires every code span and relative link of the rendered
// doc (which lives in dir, relative to the repo root fsys) to exist if it
// names a repo path. Raw HTML other than a comment fails: a path in it could
// not be checked.
func checkRepoPaths(doc, dir string, fsys fs.FS) error {
	p := parse(doc)
	if _, err := renderedText(p.doc, p.src); err != nil {
		return err
	}
	var missing []string
	need := func(rel string) {
		if _, err := fs.Stat(fsys, rel); err != nil {
			missing = append(missing, rel)
		}
	}
	for _, s := range codeSpans(p.doc, p.src) {
		if rel, ok := repoPathOf(s); ok {
			need(rel)
		}
	}
	_ = ast.Walk(p.doc, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if l, ok := c.(*ast.Link); ok && entering {
			if rel, ok := linkPathOf(dir, string(l.Destination)); ok {
				need(rel)
			}
		}
		return ast.WalkContinue, nil
	})
	if len(missing) > 0 {
		sort.Strings(missing)
		return fmt.Errorf("names paths that do not exist: %s", strings.Join(missing, ", "))
	}
	return nil
}

func TestRepoPaths(t *testing.T) {
	t.Parallel()

	fsys := fstest.MapFS{
		"internal/http/router.go":   {Data: []byte("x")},
		"web/templates/a.html":      {Data: []byte("x")},
		"Makefile":                  {Data: []byte("x")},
		"Dockerfile":                {Data: []byte("x")},
		"compose.dev.yaml":          {Data: []byte("x")},
		"README.md":                 {Data: []byte("x")},
		"docs/05-infrastructure.md": {Data: []byte("x")},
		"db/queries/photos.sql":     {Data: []byte("x")},
		".air.toml":                 {Data: []byte("x")},
		".dockerignore":             {Data: []byte("x")},
	}
	good := map[string]string{
		"existing path":             "See `internal/http/router.go`.\n",
		"root dotfile configs":      "`.air.toml` and `.dockerignore`.\n",
		"env file and extension":    "`.env`, `.env*` and `.html` files.\n",
		"line citation":             "See `internal/http/router.go:89`.\n",
		"line range citation":       "See `internal/http/router.go:89-104`.\n",
		"glob":                      "All `web/templates/**` and `db/queries/*.sql`.\n",
		"root files":                "`Makefile`, `Dockerfile`, `compose.dev.yaml`.\n",
		"stdlib and url paths":      "`net/http`, `html/template`, `/auth/login`, `fly.toml`.\n",
		"command with spaces":       "`docker compose -f docker-compose.test.yml up`\n",
		"relative link":             "See [readme](../README.md) and [ops](05-infrastructure.md#operations).\n",
		"external link":             "[x](https://example.com/internal/nope.go)\n",
		"anchor only link":          "[x](#top)\n",
		"missing path in a comment": "<!-- `docker-compose.test.yml` and [x](nope.md) -->\n",
		"adjacent comments":         "<!-- keep for reference --> <!-- `docker-compose.test.yml` -->\n",
		"adjacent comments no gap":  "<!-- a --><!-- `internal/nope/x.go` -->\n",
		"comment lines in a block":  "<!-- a -->\n<!-- `docker-compose.test.yml` -->\n",
		"inline adjacent comments":  "Text <!-- a --> <!-- `internal/nope/x.go` --> here.\n",
		"missing path in a fence":   "```\ndocker-compose.test.yml\ninternal/nope/x.go\n```\n",
		"missing bare name":         "`router.go` and `main.go`.\n",
	}
	for _, name := range sortedKeys(good) {
		if err := checkRepoPaths(good[name], "docs", fsys); err != nil {
			t.Errorf("%s: good fixture rejected: %v", name, err)
		}
	}
	bad := map[string]string{
		"stale compose file":     "Run `docker-compose.test.yml`.\n",
		"missing internal file":  "See `internal/nope/x.go`.\n",
		"missing with citation":  "See `internal/nope/x.go:12`.\n",
		"missing with range":     "See `internal/nope/x.go:12-40`.\n",
		"missing glob dir":       "See `web/nope/**`.\n",
		"missing relative link":  "See [x](missing.md).\n",
		"missing link with frag": "See [x](missing.md#top).\n",
		"link above docs":        "See [x](../nope/y.md).\n",
		"in a heading":           "## The `internal/nope/x.go` file\n",
		"in emphasis":            "**`db/migrations/000099.sql`**\n",
		"in a list item":         "- `cmd/nope/main.go`\n",
		"missing Dockerfile.dev": "`Dockerfile.dev`\n",
		"missing root yaml":      "`docker-compose.test.yml`\n",
		"dot slash path":         "`./internal/nope.go`\n",
		"missing air config":     "`.air.old.toml`\n",
		"missing ignore file":    "### `.gitignore`\n",
		"path in an html block":  "<details>\n<summary>See internal/nope/x.go</summary>\n\n</details>\n",
		"path in inline html":    "See <code>internal/nope/x.go</code>.\n",
		"comment then tag":       "<!-- a --> <div>internal/nope/x.go</div>\n",
		"comment then text":      "<!-- a --> See internal/nope/x.go\n",
		"comments around text":   "<!-- a --> internal/nope/x.go <!-- b -->\n",
		"unclosed second":        "<!-- a --> <!-- internal/nope/x.go\n",
	}
	// Each comment-only and comment-plus fixture parses to an HTML block, so
	// it reaches the raw-HTML rule and not some other branch.
	for _, f := range []string{good["adjacent comments"], good["adjacent comments no gap"], good["comment lines in a block"], bad["comment then tag"], bad["comment then text"], bad["comments around text"], bad["unclosed second"]} {
		if !hasKind(f, ast.KindHTMLBlock) {
			t.Errorf("%q: fixture holds no HTML block", f)
		}
	}
	for _, name := range sortedKeys(bad) {
		if err := checkRepoPaths(bad[name], "docs", fsys); err == nil {
			t.Errorf("%s: check passed, want failure", name)
		}
	}
	// A link in CLAUDE.md at the repo root resolves from the root.
	if err := checkRepoPaths("[x](docs/05-infrastructure.md#operations)\n", ".", fsys); err != nil {
		t.Errorf("root link: %v", err)
	}
	if err := checkRepoPaths("[x](05-infrastructure.md)\n", ".", fsys); err == nil {
		t.Error("root link to a file only under docs/: check passed, want failure")
	}

	// The real docs, CLAUDE.md and README.md, docs/04 included.
	root := os.DirFS("..")
	docs := map[string]string{
		"docs/01-system-overview.md": "docs", "docs/02-database.md": "docs", "docs/03-auth.md": "docs",
		"docs/04-http-layer.md": "docs", "docs/05-infrastructure.md": "docs", "CLAUDE.md": ".", "README.md": ".",
	}
	for _, name := range sortedKeys(docs) {
		if err := checkRepoPaths(readRepo(t, name), docs[name], root); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// docs/05 as it was: a stale compose file named in a code span.
	stale := readRepo(t, "docs/05-infrastructure.md") + "\nUse `docker-compose.test.yml`.\n"
	if err := checkRepoPaths(stale, "docs", root); err == nil {
		t.Error("real docs/05 with the stale compose file: check passed, want failure")
	}
	// docs/05 citing root configs after a rename.
	real05 := readRepo(t, "docs/05-infrastructure.md")
	for _, r := range []struct{ old, repl string }{
		{"`.air.toml` is configured", "`.air.old.toml` is configured"},
		{"### `.dockerignore`", "### `.containerignore`"},
	} {
		if err := checkRepoPaths(revert(t, real05, r.old, r.repl), "docs", root); err == nil {
			t.Errorf("real docs/05 with %q: check passed, want failure", r.repl)
		}
	}
}
