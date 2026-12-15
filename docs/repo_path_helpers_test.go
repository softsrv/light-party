package docs_test

import (
	"path"
	"regexp"
	"strings"
)

// repoDirs are the top-level directories whose paths docs cite. A code span
// is a repo path only when it starts with one of these (or is a root file,
// see repoRootFile): net/http, /auth/x and fly.toml are not repo paths.
var repoDirs = map[string]bool{"cmd": true, "internal": true, "db": true, "docs": true, "web": true, ".github": true}

var (
	lineCitation  = regexp.MustCompile(`:\d+(-\d+)?$`)
	notPathTokens = "<>{}$()|,=\"'` \t\n"
)

// repoRootFile reports whether a bare name is a root file docs cite: the
// Makefile, a Dockerfile*, a Compose file with an extension, or a root
// dotfile config (an *ignore file, or a dotfile with an extension such as
// .air.toml). A bare extension (.html) or .env, which is never committed, is
// not a repo path.
func repoRootFile(name string) bool {
	if name == "Makefile" {
		return true
	}
	if rest, ok := strings.CutPrefix(name, "."); ok {
		return rest != "" && (strings.HasSuffix(rest, "ignore") || strings.Contains(rest, "."))
	}
	return rootTreeFile(name) && (strings.HasPrefix(name, "Dockerfile") || strings.Contains(name, "."))
}

// repoPathOf returns the repo path a code span names, if it names one: one
// token, a trailing line citation (:89, :89-104) and #fragment dropped, a
// glob cut back to its directory.
func repoPathOf(span string) (string, bool) {
	span = strings.TrimSpace(span)
	if span == "" || strings.ContainsAny(span, notPathTokens) {
		return "", false
	}
	span = lineCitation.ReplaceAllString(span, "")
	if i := strings.IndexByte(span, '#'); i >= 0 {
		span = span[:i]
	}
	span = strings.TrimPrefix(span, "./")
	first, _, multi := strings.Cut(span, "/")
	if (multi && !repoDirs[first]) || (!multi && !repoRootFile(span)) {
		return "", false
	}
	if i := strings.IndexAny(span, "*?["); i >= 0 {
		span = span[:i]
		if !strings.HasSuffix(span, "/") {
			span = path.Dir(span)
		}
	}
	return path.Clean(span), true
}
