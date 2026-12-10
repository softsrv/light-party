package docs_test

import (
	"fmt"
	goast "go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
	"testing/fstest"
)

// ── Claim 3.3: the Router Layout names /dashboard the photo dashboard ──────

const routerLayoutHeading = "Router Layout (internal/http/router.go)"

// checkRouterLayout requires the fenced route table under the Router Layout
// heading to have exactly one "GET /dashboard" line, which says it is the
// photo dashboard, and no line anywhere in the fence that calls anything a
// placeholder. Only the rendered fence counts: the same words in a comment,
// a heading or prose do not.
func checkRouterLayout(doc string) error {
	p := parse(doc)
	body, err := section(blocks(p), p.src, 2, routerLayoutHeading)
	if err != nil {
		return err
	}
	fences := fencesOf(body)
	if len(fences) != 1 {
		return fmt.Errorf("Router Layout holds %d fenced blocks; want exactly one", len(fences))
	}
	dashboard := ""
	n := 0
	for _, line := range fenceLines(fences[0], p.src) {
		if strings.Contains(strings.ToLower(line), "placeholder") {
			return fmt.Errorf("Router Layout still says placeholder: %q", strings.TrimSpace(line))
		}
		if f := strings.Fields(line); len(f) >= 2 && f[0] == "GET" && f[1] == "/dashboard" {
			dashboard = line
			n++
		}
	}
	if n != 1 {
		return fmt.Errorf("Router Layout has %d GET /dashboard lines; want exactly one", n)
	}
	if !strings.Contains(strings.ToLower(dashboard), "photo dashboard") {
		return fmt.Errorf("GET /dashboard line does not name the photo dashboard: %q", strings.TrimSpace(dashboard))
	}
	return nil
}

func TestRouterLayoutDashboard(t *testing.T) {
	t.Parallel()

	doc := func(fence string) string {
		return "# H\n\n## " + "Router Layout (`internal/http/router.go`)" + "\n\n" + fence + "\n## Next\n\nText.\n"
	}
	good := "```\nProtected:\n  GET  /dashboard                 → photo dashboard: upload form and gallery\n  GET  /profile                   → render profile\n```\n"
	if err := checkRouterLayout(doc(good)); err != nil {
		t.Fatalf("good fixture rejected: %v", err)
	}
	bad := map[string]string{
		"placeholder on the dashboard line": doc("```\n  GET  /dashboard   → main authenticated view (placeholder)\n```\n"),
		"placeholder on another line":       doc("```\n  GET  /dashboard   → photo dashboard\n  GET  /x   → Placeholder page\n```\n"),
		"dashboard not named":               doc("```\n  GET  /dashboard   → main authenticated view\n```\n"),
		"no dashboard line":                 doc("```\n  GET  /profile   → photo dashboard\n```\n"),
		"two dashboard lines":               doc("```\n  GET  /dashboard   → photo dashboard\n  GET  /dashboard   → photo dashboard\n```\n"),
		"named only in a comment":           doc("```\n  GET  /dashboard   → main view\n```\n<!-- photo dashboard -->\n"),
		"named only in prose":               doc("```\n  GET  /dashboard   → main view\n```\nThe photo dashboard.\n"),
		"route only in a comment":           doc("<!--\n" + good + "-->\n"),
		"two fences":                        doc(good + "\n" + good),
		"no fence":                          doc("  GET /dashboard → photo dashboard\n"),
		"heading missing":                   "# H\n\n" + good,
		"duplicate heading":                 doc(good) + "\n## Router Layout (`internal/http/router.go`)\n\nText.\n",
	}
	for _, name := range sortedKeys(bad) {
		if err := checkRouterLayout(bad[name]); err == nil {
			t.Errorf("%s: check passed, want failure", name)
		}
	}

	real := readRepo(t, "docs/04-http-layer.md")
	if err := checkRouterLayout(real); err != nil {
		t.Errorf("docs/04-http-layer.md: %v", err)
	}
	// The doc as it was: the dashboard a placeholder.
	line := "→ photo dashboard: upload form and the user's photo gallery"
	if err := checkRouterLayout(revert(t, real, line, "→ main authenticated view (placeholder)")); err == nil {
		t.Error("real doc with the placeholder back: check passed, want failure")
	}
}

// ── Claim 3.4: the Photo upload section draws every Upload outcome ─────────

var lineCited = regexp.MustCompile(`:\d+(-\d+)?$`)

// uploadFacts are what the Photo upload diagram must show, besides the
// sentinels: the storage key, the sniff, the limited put, the row insert and
// the blob delete whose failure is only logged.
var uploadFacts = []string{
	"users/<uid>/<uuidv7><ext>",
	"first 512 bytes",
	"LimitReader(MaxBytes+1)",
	"CreatePhoto",
	"deleteBlob(key)",
	"logs a warning",
}

// photoSentinels returns the ErrPhoto* variables declared in
// internal/app/errors.go of fsys, by parsing the Go source.
func photoSentinels(fsys fs.FS) ([]string, error) {
	src, err := fs.ReadFile(fsys, "internal/app/errors.go")
	if err != nil {
		return nil, err
	}
	f, err := parser.ParseFile(token.NewFileSet(), "errors.go", src, 0)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, d := range f.Decls {
		gd, ok := d.(*goast.GenDecl)
		if !ok || gd.Tok != token.VAR {
			continue
		}
		for _, s := range gd.Specs {
			vs, ok := s.(*goast.ValueSpec)
			if !ok {
				continue
			}
			for _, n := range vs.Names {
				if strings.HasPrefix(n.Name, "ErrPhoto") {
					out = append(out, n.Name)
				}
			}
		}
	}
	sort.Strings(out)
	if len(out) == 0 {
		return nil, fmt.Errorf("internal/app/errors.go declares no ErrPhoto sentinel")
	}
	return out, nil
}

// hasToken reports whether s holds tok as a whole identifier, so
// ErrPhotoTooLargeX or XErrPhotoTooLarge do not count as ErrPhotoTooLarge.
func hasToken(s, tok string) bool {
	return regexp.MustCompile(`(^|[^A-Za-z0-9_])` + regexp.QuoteMeta(tok) + `($|[^A-Za-z0-9_])`).MatchString(s)
}

// checkUploadSection requires "## Photo upload" to hold exactly one fenced
// diagram that names every ErrPhoto* sentinel declared in errors.go of fsys
// and every fact in uploadFacts, and requires each repo path in a code span
// of the section to exist and to carry no :line citation.
func checkUploadSection(doc string, fsys fs.FS) error {
	sentinels, err := photoSentinels(fsys)
	if err != nil {
		return err
	}
	p := parse(doc)
	body, err := section(blocks(p), p.src, 2, "Photo upload")
	if err != nil {
		return err
	}
	fences := fencesOf(body)
	if len(fences) != 1 {
		return fmt.Errorf("Photo upload holds %d fenced diagrams; want exactly one", len(fences))
	}
	diagram := strings.Join(fenceLines(fences[0], p.src), "\n")
	var missing []string
	for _, s := range sentinels {
		if !hasToken(diagram, s) {
			missing = append(missing, s)
		}
	}
	for _, f := range uploadFacts {
		if !strings.Contains(diagram, f) {
			missing = append(missing, f)
		}
	}
	// The blob is deleted on both failure paths: size check and row insert.
	if strings.Count(diagram, "deleteBlob(key)") < 2 {
		missing = append(missing, "deleteBlob(key) on both the size check and the insert failure")
	}
	if len(missing) > 0 {
		return fmt.Errorf("Photo upload diagram lacks: %s", strings.Join(missing, ", "))
	}
	for _, n := range body {
		for _, span := range codeSpans(n, p.src) {
			rel, ok := repoPathOf(span)
			if !ok {
				continue
			}
			if lineCited.MatchString(strings.TrimSpace(span)) {
				return fmt.Errorf("Photo upload cites a line number in %q", span)
			}
			if _, err := fs.Stat(fsys, rel); err != nil {
				return fmt.Errorf("Photo upload names %q, which does not exist", rel)
			}
		}
	}
	return nil
}

func uploadFS(sentinels ...string) fs.FS {
	var b strings.Builder
	b.WriteString("package app\n\nimport \"errors\"\n\nvar (\n\tErrOther = errors.New(\"x\")\n")
	for _, s := range sentinels {
		b.WriteString("\t" + s + " = errors.New(\"x\")\n")
	}
	b.WriteString(")\n")
	return fstest.MapFS{
		"internal/app/errors.go":                {Data: []byte(b.String())},
		"internal/app/photo_service.go":         {Data: []byte("x")},
		"internal/http/handlers/photos.go":      {Data: []byte("x")},
		"internal/http/router.go":               {Data: []byte("x")},
		"internal/app/photo_service_test.go":    {Data: []byte("x")},
		"internal/http/handlers/photos_test.go": {Data: []byte("x")},
	}
}

func TestUploadSection(t *testing.T) {
	t.Parallel()

	diagram := "```\n" +
		"ErrPhotoLimitReached\n" +
		"ErrPhotoUnsupported\n" +
		"sniff the first 512 bytes\n" +
		"key = users/<uid>/<uuidv7><ext>\n" +
		"blobs.Put(key, LimitReader(MaxBytes+1))\n" +
		"ErrPhotoTooLarge\n" +
		"CreatePhoto row\n" +
		"deleteBlob(key)\n" +
		"deleteBlob(key)\n" +
		"deleteBlob logs a warning\n" +
		"ErrPhotoNotFound is not an Upload outcome\n" +
		"```\n"
	doc := func(body string) string {
		return "# H\n\n## Photo upload\n\nSee `internal/app/photo_service.go`.\n\n" + body + "\n## Next\n\nText.\n"
	}
	fsys := uploadFS("ErrPhotoLimitReached", "ErrPhotoUnsupported", "ErrPhotoTooLarge", "ErrPhotoNotFound")
	if err := checkUploadSection(doc(diagram), fsys); err != nil {
		t.Fatalf("good fixture rejected: %v", err)
	}

	// Dropping any one sentinel or fact from the diagram must fail.
	for _, tok := range append(append([]string{}, "ErrPhotoLimitReached", "ErrPhotoUnsupported", "ErrPhotoTooLarge", "ErrPhotoNotFound"), uploadFacts...) {
		if strings.Count(diagram, tok) < 1 {
			t.Fatalf("fixture lacks %q", tok)
		}
		d := strings.ReplaceAll(diagram, tok, "gone")
		if err := checkUploadSection(doc(d), fsys); err == nil {
			t.Errorf("diagram without %q: check passed, want failure", tok)
		}
	}

	bad := map[string]struct {
		doc  string
		fsys fs.FS
	}{
		"sentinel declared, not drawn": {doc(diagram), uploadFS("ErrPhotoLimitReached", "ErrPhotoUnsupported", "ErrPhotoTooLarge", "ErrPhotoNotFound", "ErrPhotoBlurry")},
		"sentinel only as a substring": {doc(strings.ReplaceAll(diagram, "ErrPhotoTooLarge", "ErrPhotoTooLargeX")), fsys},
		"sentinel only as a suffix":    {doc(strings.ReplaceAll(diagram, "ErrPhotoTooLarge", "XErrPhotoTooLarge")), fsys},
		"diagram only in a comment":    {doc("<!--\n" + diagram + "-->\n"), fsys},
		"diagram only in prose":        {doc(strings.NewReplacer("```\n", "").Replace(diagram)), fsys},
		"diagram only in a heading":    {doc("### ErrPhotoLimitReached ErrPhotoUnsupported ErrPhotoTooLarge ErrPhotoNotFound\n"), fsys},
		"two diagrams":                 {doc(diagram + "\n" + diagram), fsys},
		"sentinels in another section": {"# H\n\n## Other\n\n" + diagram + "\n## Photo upload\n\nText.\n", fsys},
		"no section":                   {"# H\n\n" + diagram, fsys},
		"duplicate section":            {doc(diagram) + "\n## Photo upload\n\nText.\n", fsys},
		"no sentinels declared":        {doc(diagram), uploadFS()},
		"line citation":                {doc(diagram + "\nSee `internal/app/photo_service.go:59-112`.\n"), fsys},
		"single line citation":         {doc(diagram + "\nSee `internal/http/handlers/photos.go:65`.\n"), fsys},
		"missing path":                 {doc(diagram + "\nSee `internal/app/nope.go`.\n"), fsys},
		"missing path in a list item":  {doc(diagram + "\n- `internal/http/nope/photos.go`\n"), fsys},
		"missing path with a citation": {doc(diagram + "\nSee `internal/app/nope.go:3`.\n"), fsys},
	}
	// "no sentinels declared" must fail on the sentinels, not pass for lack of any.
	for _, name := range sortedKeys(bad) {
		if err := checkUploadSection(bad[name].doc, bad[name].fsys); err == nil {
			t.Errorf("%s: check passed, want failure", name)
		}
	}

	// The real doc against the real errors.go, and the doc with a case reverted.
	root := os.DirFS("..")
	real := readRepo(t, "docs/04-http-layer.md")
	if err := checkUploadSection(real, root); err != nil {
		t.Errorf("docs/04-http-layer.md: %v", err)
	}
	for _, r := range []struct{ old, repl string }{
		{"→ ErrPhotoLimitReached\n", "→ limit reached\n"},
		{"→ ErrPhotoUnsupported\n", "→ unsupported\n"},
		{"users/<uid>/<uuidv7><ext>      (", "users/<uid>/<ext>      ("},
		{"the first 512 bytes", "the head"},
		{"insert fails: deleteBlob(key)", "insert fails: nothing"},
		{"bytes read > MaxBytes\n  │    deleteBlob(key)", "bytes read > MaxBytes\n  │    nothing"},
		{"deleteBlob logs a warning when", "deleteBlob ignores it when"},
	} {
		if err := checkUploadSection(revert(t, real, r.old, r.repl), root); err == nil {
			t.Errorf("real doc with %q reverted: check passed, want failure", r.old)
		}
	}
	// An ErrPhoto* sentinel added to errors.go without a doc update fails.
	fsReal := fstest.MapFS{}
	src, err := os.ReadFile("../internal/app/errors.go")
	if err != nil {
		t.Fatal(err)
	}
	fsReal["internal/app/errors.go"] = &fstest.MapFile{Data: []byte(strings.Replace(string(src), "ErrPhotoLimitReached ", "ErrPhotoBlurry = errors.New(\"x\")\n\tErrPhotoLimitReached ", 1))}
	for _, rel := range []string{"internal/app/photo_service.go", "internal/http/handlers/photos.go", "internal/http/router.go"} {
		fsReal[rel] = &fstest.MapFile{Data: []byte("x")}
	}
	if err := checkUploadSection(real, fsReal); err == nil {
		t.Error("real doc with a new ErrPhoto sentinel declared: check passed, want failure")
	}
}
