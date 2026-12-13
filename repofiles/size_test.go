package repofiles_test

import (
	"bytes"
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path"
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
	// Tracked but deleted in the worktree, and directories (submodules), are
	// not files to count; an exception naming one is then reported stale.
	root := os.DirFS(dir)
	var present []string
	for _, f := range files {
		if info, err := fs.Stat(root, f); err == nil && info.Mode().IsRegular() {
			present = append(present, f)
		}
	}
	return present, nil
}

// ciRunsAllTests checks that the test job of the workflow runs `go test` over
// every package: a `./...` pattern, no other package path, none of -run,
// -short or -skip, and no `if:` gating the job's steps.
func ciRunsAllTests(workflow []byte) error {
	block, ok := jobBlock(string(workflow), "test")
	if !ok {
		return fmt.Errorf("no `test` job under jobs:")
	}
	var found bool
	for _, line := range strings.Split(block, "\n") {
		t := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- "))
		if strings.HasPrefix(t, "if:") {
			return fmt.Errorf("the test job gates a step or itself with %q; the guard must always run", t)
		}
		cmd, ok := strings.CutPrefix(t, "run:")
		if !ok || !strings.Contains(cmd, "go test") {
			continue
		}
		fields := strings.Fields(cmd)
		i := slices.Index(fields, "test")
		if i < 1 || fields[i-1] != "go" {
			continue
		}
		var all bool
		for _, f := range fields[i+1:] {
			flag := strings.TrimLeft(f, "-")
			name, _, _ := strings.Cut(flag, "=")
			switch {
			case f == "./...":
				all = true
			case strings.HasPrefix(f, "-") && (name == "run" || name == "short" || name == "skip"):
				return fmt.Errorf("go test step %q is narrowed by %s; the guard must always run", t, f)
			case strings.HasPrefix(f, "./") || strings.HasPrefix(f, "github.com/"):
				return fmt.Errorf("go test step %q names the package %s; it must run ./... only", t, f)
			}
		}
		if all {
			found = true
		}
	}
	if !found {
		return fmt.Errorf("the test job has no `go test ... ./...` step")
	}
	return nil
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
