package docs_test

import (
	"fmt"
	goast "go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"unicode"

	"github.com/yuin/goldmark/ast"
)

// wordSet returns the identifier-like words of s (letters, digits, '_').
func wordSet(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' }) {
		out[w] = true
	}
	return out
}

// uploadWrapPrefixes returns the prefix of every fmt.Errorf("<prefix>: %w")
// that PhotoService.Upload returns, read from photo_service.go of fsys.
func uploadWrapPrefixes(fsys fs.FS) ([]string, error) {
	src, err := fs.ReadFile(fsys, "internal/app/photo_service.go")
	if err != nil {
		return nil, err
	}
	f, err := parser.ParseFile(token.NewFileSet(), "photo_service.go", src, 0)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, d := range f.Decls {
		fn, ok := d.(*goast.FuncDecl)
		if !ok || fn.Name.Name != "Upload" || fn.Recv == nil {
			continue
		}
		goast.Inspect(fn.Body, func(n goast.Node) bool {
			call, ok := n.(*goast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			sel, ok := call.Fun.(*goast.SelectorExpr)
			if !ok || sel.Sel.Name != "Errorf" {
				return true
			}
			lit, ok := call.Args[0].(*goast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			s, err := strconv.Unquote(lit.Value)
			if err == nil && strings.HasSuffix(s, ": %w") {
				out = append(out, strings.TrimSuffix(s, ": %w"))
			}
			return true
		})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("PhotoService.Upload wraps no error")
	}
	return out, nil
}

// loggingWriterUnwraps reports whether the logging middleware's
// responseWriter has an Unwrap or SetReadDeadline method, which
// http.ResponseController needs to reach the connection.
func loggingWriterUnwraps(fsys fs.FS) (bool, error) {
	src, err := fs.ReadFile(fsys, "internal/http/middleware/logging.go")
	if err != nil {
		return false, err
	}
	f, err := parser.ParseFile(token.NewFileSet(), "logging.go", src, 0)
	if err != nil {
		return false, err
	}
	for _, d := range f.Decls {
		fn, ok := d.(*goast.FuncDecl)
		if ok && fn.Recv != nil && (fn.Name.Name == "Unwrap" || fn.Name.Name == "SetReadDeadline") {
			return true, nil
		}
	}
	return false, nil
}

// checkUploadTruth requires docs/04 to match the code it describes:
// the resend route sends a link, not a code; the Photo upload diagram draws
// every error Upload wraps; the 2-minute deadline is not promised while the
// router's logging writer cannot pass it on; and the response prose does not
// claim the browser only gets 2xx gallery fragments.
func checkUploadTruth(doc string, fsys fs.FS) error {
	p := parse(doc)
	router, err := section(blocks(p), p.src, 2, routerLayoutHeading)
	if err != nil {
		return err
	}
	fences := fencesOf(router)
	if len(fences) != 1 {
		return fmt.Errorf("Router Layout holds %d fenced blocks; want exactly one", len(fences))
	}
	routes, err := parseRouterFence(fenceLines(fences[0], p.src))
	if err != nil {
		return err
	}
	var resend []string
	for _, r := range routes {
		if r.method == "POST" && r.path == "/auth/resend-verification" {
			resend = append(resend, r.line)
		}
	}
	if len(resend) != 1 {
		return fmt.Errorf("Router Layout has %d POST /auth/resend-verification lines; want exactly one", len(resend))
	}
	if words := wordSet(resend[0]); !words["link"] || words["code"] {
		return fmt.Errorf("resend line must say it emails a link, not a code: %q", strings.TrimSpace(resend[0]))
	}

	body, err := section(blocks(p), p.src, 2, "Photo upload")
	if err != nil {
		return err
	}
	upFences := fencesOf(body)
	if len(upFences) != 1 {
		return fmt.Errorf("Photo upload holds %d fenced diagrams; want exactly one", len(upFences))
	}
	diagram := strings.Join(fenceLines(upFences[0], p.src), "\n")
	prefixes, err := uploadWrapPrefixes(fsys)
	if err != nil {
		return err
	}
	for _, pre := range prefixes {
		if !strings.Contains(diagram, `"`+pre+`"`) {
			return fmt.Errorf("Photo upload diagram does not draw the %q error Upload returns", pre)
		}
	}
	if !strings.Contains(diagram, "multipart part fails") {
		return fmt.Errorf("Photo upload diagram does not draw a failed multipart read")
	}

	// The prose is what a reader sees as the section's content, through the
	// shared walker: headings are labels, comments and empty items show
	// nothing. The diagram is checked above, so fences are left out.
	var prose strings.Builder
	for _, n := range body {
		if _, ok := n.(*ast.FencedCodeBlock); ok {
			continue
		}
		prose.WriteString(contentOf(n, p.src) + "\n")
	}
	text := prose.String()
	words := wordSet(text)
	unwraps, err := loggingWriterUnwraps(fsys)
	if err != nil {
		return err
	}
	if !unwraps {
		if strings.Contains(text, "extends the read deadline") {
			return fmt.Errorf("Photo upload promises the 2-minute deadline; the logging writer does not pass it on")
		}
		if !words["ReadTimeout"] {
			return fmt.Errorf("Photo upload does not say the upload stays under the server ReadTimeout")
		}
	}
	if strings.Contains(text, "only swaps 2xx") {
		return fmt.Errorf("Photo upload claims HTMX only swaps 2xx responses")
	}
	if !strings.Contains(text, "500 Internal Server Error") {
		return fmt.Errorf("Photo upload does not say a failed gallery lookup answers a plain 500")
	}
	return nil
}

func TestUploadTruth(t *testing.T) {
	t.Parallel()

	root := os.DirFS("..")
	real := readRepo(t, "docs/04-http-layer.md")
	if err := checkUploadTruth(real, root); err != nil {
		t.Fatalf("docs/04-http-layer.md: %v", err)
	}

	// The doc as each finding read it: each must fail.
	for name, doc := range map[string]string{
		"resend sends a code":         revert(t, real, "email a fresh verification link", "send a fresh verification code"),
		"count error not drawn":       revert(t, real, `"count photos" error (500)`, `error (500)`),
		"read error not drawn":        revert(t, real, `"read photo" error`, `error`),
		"id error not drawn":          revert(t, real, `"generate photo id" error (500)`, `error (500)`),
		"multipart failure not drawn": revert(t, real, "reading the next multipart part fails", "a read error"),
		"deadline promised":           revert(t, real, "The handler asks for a 2-minute read deadline", "The handler extends the read deadline to 2 minutes. It asks for a 2-minute read deadline"),
		"ReadTimeout unnamed":         revert(t, real, "10-second `ReadTimeout`", "10-second timeout"),
		"2xx-only claim":              revert(t, real, "so the browser sees a normal swap", "because HTMX only swaps 2xx responses, so the browser sees a normal swap"),
		"plain 500 unsaid":            revert(t, real, "plain-text `500 Internal Server Error`", "plain-text error"),
		"resend line says code too":   revert(t, real, "email a fresh verification link", "email a fresh verification link or code"),
		"ReadTimeout only in a heading": revert(t, real, "10-second `ReadTimeout` set in `cmd/app/main.go`.",
			"10-second timeout set in `cmd/app/main.go`.\n\n### The server's `ReadTimeout`\n\n"),
		"500 only in a heading": revert(t, real, "answers a plain-text `500 Internal Server Error` instead,",
			"answers a plain-text error instead,\n\n### `500 Internal Server Error`\n\n"),
		"ReadTimeout only in a comment": revert(t, real, "10-second `ReadTimeout`", "10-second <!-- `ReadTimeout` --> timeout"),
	} {
		if err := checkUploadTruth(doc, root); err == nil {
			t.Errorf("%s: check passed, want failure", name)
		}
	}

	// A new wrapped error in Upload without a doc update fails.
	svc, err := os.ReadFile("../internal/app/photo_service.go")
	if err != nil {
		t.Fatal(err)
	}
	logging, err := os.ReadFile("../internal/http/middleware/logging.go")
	if err != nil {
		t.Fatal(err)
	}
	withSvc := func(s string) fs.FS {
		return fstest.MapFS{
			"internal/app/photo_service.go":       {Data: []byte(s)},
			"internal/http/middleware/logging.go": {Data: logging},
		}
	}
	added := strings.Replace(string(svc), `fmt.Errorf("count photos: %w", err)`, `fmt.Errorf("quota lookup: %w", err)`, 1)
	if added == string(svc) {
		t.Fatal("photo_service.go no longer wraps \"count photos\"")
	}
	if err := checkUploadTruth(real, withSvc(added)); err == nil {
		t.Error("Upload with a new wrapped error: check passed, want failure")
	}
	if err := checkUploadTruth(real, withSvc(string(svc))); err != nil {
		t.Errorf("real files in a MapFS: %v", err)
	}
}
