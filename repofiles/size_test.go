package repofiles_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// maxLines is the most lines a hand-written file may have. Modules stay small
// enough to read whole; a file that grows past it turns CI red.
const maxLines = 500

// gitTimeout bounds the git ls-files call so a hung git fails the guard
// instead of stalling CI.
const gitTimeout = 30 * time.Second

// exceptions are the files that were over maxLines when the guard landed. The
// list only shrinks: an entry whose file is no longer oversized, is exempt
// anyway or is gone fails the guard until the entry is deleted. A listed file
// is exempt from the limit, not from growing; do not add to this list.
var exceptions = []string{
	"buildpins/pins_test.go",
	"docs/docs_test.go",
	"internal/app/auth_service.go",
	"internal/http/handlers/designs_test.go",
	"internal/http/handlers/domain_templates_test.go",
	"internal/http/router_test.go",
	"web/static/js/design-editor.js",
}

// vendored are third-party files kept in the tree as published, exempt by
// exact path. The same name in another directory is not exempt.
var vendored = []string{
	"web/static/js/htmx.min.js",
}

// lineCount counts lines the way an editor does: every newline ends one, and a
// final line without a newline still counts.
func lineCount(b []byte) int {
	n := bytes.Count(b, []byte{'\n'})
	if len(b) > 0 && b[len(b)-1] != '\n' {
		n++
	}
	return n
}

// generated reports whether the file is a Go file carrying the standard
// "Code generated ... DO NOT EDIT." line before its package clause. Only Go
// files qualify, and the comment is recognised by the Go parser, not by text.
func generated(name string, src []byte) bool {
	if path.Ext(name) != ".go" {
		return false
	}
	f, err := parser.ParseFile(token.NewFileSet(), name, src, parser.PackageClauseOnly|parser.ParseComments)
	if err != nil {
		return false
	}
	return ast.IsGenerated(f)
}

// check returns one violation per problem found, sorted, over the listed files
// of fsys: an oversized file that is neither generated, vendored nor an
// exception, and each exception or vendored entry that is stale.
func check(fsys fs.FS, files, exceptions, vendored []string) []string {
	var out []string
	listed := map[string]bool{}
	for _, f := range files {
		listed[f] = true
	}
	counts := map[string]int{}
	exempt := map[string]bool{} // generated or vendored
	for _, f := range files {
		if slices.Contains(vendored, f) {
			exempt[f] = true
			continue
		}
		src, err := fs.ReadFile(fsys, f)
		if err != nil {
			out = append(out, fmt.Sprintf("%s: cannot read: %v", f, err))
			continue
		}
		counts[f] = lineCount(src)
		exempt[f] = generated(f, src)
	}
	for _, f := range files {
		n, ok := counts[f]
		if !ok || exempt[f] || n <= maxLines || slices.Contains(exceptions, f) {
			continue
		}
		out = append(out, fmt.Sprintf("%s: %d lines, over the %d-line limit; split it", f, n, maxLines))
	}
	for _, e := range exceptions {
		switch {
		case !listed[e]:
			out = append(out, fmt.Sprintf("%s: stale exception, the file is not tracked; delete the entry", e))
		case slices.Contains(vendored, e) || exempt[e]:
			out = append(out, fmt.Sprintf("%s: stale exception, the file is generated or vendored; delete the entry", e))
		case counts[e] <= maxLines:
			if _, read := counts[e]; read {
				out = append(out, fmt.Sprintf("%s: stale exception, the file is %d lines, within the %d-line limit; delete the entry", e, counts[e], maxLines))
			}
		}
	}
	for _, v := range vendored {
		if !listed[v] {
			out = append(out, fmt.Sprintf("%s: stale vendored path, the file is not tracked; delete the entry", v))
		}
	}
	slices.Sort(out)
	return out
}

// trackedFiles lists the files git tracks under dir that exist in the working
// tree as regular files. A git failure or an empty listing is an error: the
// guard never passes because it saw nothing.
func trackedFiles(dir string) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "ls-files", "-z")
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	b, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-files in %s: %w: %s", dir, err, strings.TrimSpace(stderr.String()))
	}
	var files []string
	for _, f := range strings.Split(string(b), "\x00") {
		if f != "" {
			files = append(files, f)
		}
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("git ls-files in %s listed no files", dir)
	}
	root := os.DirFS(dir)
	return presentFiles(files, func(f string) (fs.FileInfo, error) { return fs.Stat(root, f) })
}

// presentFiles keeps the listed paths that are regular files in the worktree.
// A path that does not exist (tracked but deleted) and a directory (a
// submodule) drop out; an exception naming one is then reported stale. Any
// other stat error, any other kind of entry, and an empty result are errors:
// the guard never passes over a file it could not inspect.
func presentFiles(files []string, stat func(string) (fs.FileInfo, error)) ([]string, error) {
	var present []string
	var errs []error
	for _, f := range files {
		info, err := stat(f)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			errs = append(errs, fmt.Errorf("%s: cannot stat: %w", f, err))
		case info.IsDir():
		case info.Mode().IsRegular():
			present = append(present, f)
		default:
			errs = append(errs, fmt.Errorf("%s: not a regular file (%v); cannot count it", f, info.Mode().Type()))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	if len(present) == 0 {
		return nil, fmt.Errorf("none of the %d tracked paths is a file in the worktree", len(files))
	}
	return present, nil
}

// ciRunsAllTests checks that the test job of the workflow runs `go test` over
// every package: each go test step in the job matches goTestRunsAll's closed
// grammar, no working-directory key appears before jobs: or anywhere in the
// test job, no `if:` gates the job's steps, and the text GOFLAGS or GOENV
// (goFlagNames) appears nowhere in the file. A go test step it cannot
// interpret fails. Go settings made outside the file (repository or
// organisation variables, the runner's environment) are not seen.
func ciRunsAllTests(workflow []byte) error {
	if name, ok := goFlagName(workflow); ok {
		return fmt.Errorf("the workflow mentions %s; it can change what go test runs, so it may not appear anywhere in the file", name)
	}
	top, _, _ := strings.Cut("\n"+string(workflow), "\njobs:\n")
	if k, ok := keyLine(strings.Split(top, "\n"), "working-directory"); ok {
		return fmt.Errorf("the workflow sets %q outside the step; it changes what ./... means", k)
	}
	block, ok := jobBlock(string(workflow), "test")
	if !ok {
		return fmt.Errorf("no `test` job under jobs:")
	}
	blockLines := strings.Split(block, "\n")
	if k, ok := keyLine(blockLines, "working-directory"); ok {
		return fmt.Errorf("the test job sets %q; it changes what ./... means", k)
	}
	var found bool
	for n, line := range blockLines {
		t := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- "))
		if strings.HasPrefix(t, "if:") {
			return fmt.Errorf("the test job gates a step or itself with %q; the guard must always run", t)
		}
		cmd, ok := strings.CutPrefix(t, "run:")
		if !ok {
			continue
		}
		cmd = strings.TrimSpace(cmd)
		if strings.HasPrefix(cmd, "|") || strings.HasPrefix(cmd, ">") {
			if body := scalarBody(blockLines[n+1:], line); goTestRE.MatchString(body) {
				return fmt.Errorf("cannot interpret the multi-line run block %q holding go test; write the go test step on one run: line", t)
			}
			continue
		}
		if !goTestRE.MatchString(cmd) {
			continue
		}
		if err := goTestRunsAll(cmd); err != nil {
			return fmt.Errorf("go test step %q: %w", t, err)
		}
		found = true
	}
	if !found {
		return fmt.Errorf("the test job has no `go test ... ./...` step")
	}
	return nil
}

// goTestRE finds a go test invocation however it is spaced.
var goTestRE = regexp.MustCompile(`\bgo\s+test\b`)

// goTestFlags is the closed set of flags the test step may pass, each with
// whether it takes a value. None of them changes which packages or tests run;
// any other flag is refused rather than interpreted.
var goTestFlags = map[string]bool{
	"race":    false,
	"v":       false,
	"count":   true,
	"tags":    true,
	"timeout": true,
}

// goTestRunsAll checks one run: line against a closed grammar, by argument
// role rather than spelling: after shell-word splitting it must be exactly
// `go test`, then only flags of goTestFlags (`-name`, or `-name=V` / `-name V`
// for one taking a value), then one positional argument, `./...`, as the last
// word. Anything else is an error naming what was not understood.
func goTestRunsAll(cmd string) error {
	words, err := shellWords(cmd)
	if err != nil {
		return err
	}
	if len(words) < 2 || words[0] != "go" || words[1] != "test" {
		return fmt.Errorf("cannot interpret: the command must start with `go test`, got words %q", words)
	}
	rest := words[2:]
	for len(rest) > 0 && strings.HasPrefix(rest[0], "-") {
		w := rest[0]
		rest = rest[1:]
		name, value, hasValue := strings.Cut(strings.TrimPrefix(w, "-"), "=")
		takesValue, known := goTestFlags[name]
		switch {
		case !known || strings.HasPrefix(w, "--"):
			return fmt.Errorf("cannot interpret the flag %s; only -race, -v, -count, -tags and -timeout are understood", w)
		case !takesValue && hasValue:
			return fmt.Errorf("cannot interpret %s; -%s takes no value", w, name)
		case takesValue && !hasValue:
			if len(rest) == 0 {
				return fmt.Errorf("the flag %s has no value", w)
			}
			value, rest = rest[0], rest[1:]
		}
		if takesValue && (value == "" || value == "./..." || strings.HasPrefix(value, "-")) {
			return fmt.Errorf("cannot interpret %q as the value of -%s", value, name)
		}
	}
	if len(rest) != 1 || rest[0] != "./..." {
		return fmt.Errorf("the package arguments %q must be exactly ./... as the last word", rest)
	}
	return nil
}

// keyLine returns the first line among lines setting the YAML key, as a list
// item or a mapping entry at any depth.
func keyLine(lines []string, key string) (string, bool) {
	for _, line := range lines {
		t := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- "))
		if strings.HasPrefix(t, key+":") {
			return t, true
		}
	}
	return "", false
}

// goFlagNames are the Go environment settings that change what every go
// command runs without appearing in the step's run: line: GOFLAGS can add
// -run, -short or -skip, and GOENV can point at a file that sets GOFLAGS.
var goFlagNames = []string{"GOFLAGS", "GOENV"}

// goFlagName reports the first goFlagNames name found anywhere in the
// workflow text, in any case: a key in any env scope, quoted or not, an
// inline assignment on a run line, or a comment. No YAML scope is decided.
func goFlagName(workflow []byte) (string, bool) {
	text := strings.ToUpper(string(workflow))
	for _, name := range goFlagNames {
		if strings.Contains(text, name) {
			return name, true
		}
	}
	return "", false
}

// shellWords splits a one-line shell command into the words the shell passes
// on, removing single and double quotes. Anything whose effect it cannot
// decide (expansions, escapes, operators, globs, comments, an unclosed quote)
// is an error, never a guess.
func shellWords(s string) ([]string, error) {
	var words []string
	var cur strings.Builder
	var quote rune
	inWord := false
	for _, r := range s {
		switch {
		case quote == '\'':
			if r == '\'' {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case quote == '"':
			switch {
			case r == '"':
				quote = 0
			case strings.ContainsRune("$`\\", r):
				return nil, fmt.Errorf("cannot interpret %q inside double quotes in %q", r, s)
			default:
				cur.WriteRune(r)
			}
		case r == ' ' || r == '\t':
			if inWord {
				words = append(words, cur.String())
				cur.Reset()
				inWord = false
			}
		case r == '\'' || r == '"':
			quote, inWord = r, true
		case strings.ContainsRune("$`\\;&|<>()*?[]{}~#!", r):
			return nil, fmt.Errorf("cannot interpret %q in %q", r, s)
		default:
			cur.WriteRune(r)
			inWord = true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("cannot interpret the unclosed %c quote in %q", quote, s)
	}
	if inWord {
		words = append(words, cur.String())
	}
	return words, nil
}

// scalarBody returns the lines of a YAML block scalar: those after the key
// line indented deeper than it, blank lines included.
func scalarBody(rest []string, key string) string {
	indent := len(key) - len(strings.TrimLeft(key, " "))
	var out []string
	for _, l := range rest {
		if strings.TrimSpace(l) != "" && len(l)-len(strings.TrimLeft(l, " ")) <= indent {
			break
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

// jobBlock returns the lines of the named job under the top-level jobs: key,
// up to the next job at the same indent.
func jobBlock(workflow, name string) (string, bool) {
	var in, injobs bool
	var out []string
	for _, line := range strings.Split(workflow, "\n") {
		switch {
		case line == "jobs:":
			injobs = true
		case injobs && line != "" && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "#"):
			injobs = false
			in = false
		case injobs && strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "   "):
			in = strings.TrimSpace(line) == name+":"
		case in:
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n"), len(out) > 0
}

func TestRepoFileSizes(t *testing.T) {
	files, err := trackedFiles("..")
	if err != nil {
		t.Fatalf("cannot list tracked files (the guard needs a usable git checkout; if git reports dubious ownership, run `git config --global --add safe.directory <repo>`): %v", err)
	}
	for _, v := range check(os.DirFS(".."), files, exceptions, vendored) {
		t.Error(v)
	}
}

func TestCIRunsAllTests(t *testing.T) {
	b, err := os.ReadFile("../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	if err := ciRunsAllTests(b); err != nil {
		t.Error(err)
	}
}
