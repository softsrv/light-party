package docs_test

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/yuin/goldmark/ast"
)

// ── Claims 2.4 and 2.5: build commands, images and entrypoint ────────────

var (
	makeVarLine    = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)\s*[:?]?=\s*(.*?)\s*$`)
	makeTargetLine = regexp.MustCompile(`^([A-Za-z0-9_.-]+):(\s|$)`)
	imageRef       = regexp.MustCompile(`([A-Za-z0-9][A-Za-z0-9_./-]*):(dev|prod)\b`)
)

// makefileFacts holds a Makefile's variables and, per target, its recipe
// lines with every $(VAR) expanded.
type makefileFacts struct {
	vars    map[string]string
	recipes map[string][]string
}

func parseMakefile(mk string) makefileFacts {
	f := makefileFacts{vars: map[string]string{}, recipes: map[string][]string{}}
	var raw = map[string][]string{}
	target := ""
	for _, line := range strings.Split(mk, "\n") {
		line = strings.TrimRight(line, "\r")
		switch {
		case strings.HasPrefix(line, "\t"):
			if cmd := strings.TrimPrefix(strings.TrimSpace(line), "@"); target != "" && cmd != "" {
				raw[target] = append(raw[target], cmd)
			}
		case makeVarLine.MatchString(line):
			m := makeVarLine.FindStringSubmatch(line)
			f.vars[m[1]] = m[2]
			target = ""
		case makeTargetLine.MatchString(line):
			target = makeTargetLine.FindStringSubmatch(line)[1]
		default:
			target = ""
		}
	}
	for t, cmds := range raw {
		for _, c := range cmds {
			for k, v := range f.vars {
				c = strings.ReplaceAll(c, "$("+k+")", v)
			}
			f.recipes[t] = append(f.recipes[t], c)
		}
	}
	return f
}

// goBuildCommands returns every go build command n shows a reader, each
// whole: a code span holding one, or a go build on a logical line of a code
// block (shell continuations joined). A go build shown anywhere else (in
// prose, split by emphasis) cannot be read as a whole command, so it fails.
func goBuildCommands(n ast.Node, src []byte) ([]string, error) {
	shown, err := renderedText(n, src)
	if err != nil {
		return nil, err
	}
	var cmds []string
	_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch t := c.(type) {
		case *ast.CodeSpan:
			cmds = append(cmds, splitGoBuild(textOf(t, src))...)
			return ast.WalkSkipChildren, nil
		case *ast.CodeBlock, *ast.FencedCodeBlock:
			for _, l := range strings.Split(joinContinuations(segmentsText(t.Lines(), src)), "\n") {
				cmds = append(cmds, splitGoBuild(l)...)
			}
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	if got := len(goBuildWord.FindAllStringIndex(shown, -1)); got != len(cmds) {
		return nil, fmt.Errorf("shows go build %d times but only %d as a whole command in a code span or code block", got, len(cmds))
	}
	return cmds, nil
}

// checkBuildAndImages compares docs/05 and CLAUDE.md with the Makefile and
// the Dockerfile: the three recipes are code spans of docs/05, the
// deployment fence runs the prod image, every go build command in docs/05
// equals the Makefile's or (under Multi-Stage Build) the Dockerfile's whole
// command, every :dev/:prod image reference in docs/05 uses APP_NAME, and
// CLAUDE.md's make build line is exactly "make build # Compile to <output>".
func checkBuildAndImages(infra, claude, makefile, dockerfile string) error {
	mf := parseMakefile(makefile)
	app := mf.vars["APP_NAME"]
	if app == "" {
		return fmt.Errorf("Makefile has no APP_NAME")
	}
	recipe := map[string]string{}
	for _, t := range []string{"build", "docker-build", "prod"} {
		if len(mf.recipes[t]) != 1 {
			return fmt.Errorf("Makefile target %s has %d recipe lines; want 1", t, len(mf.recipes[t]))
		}
		recipe[t] = mf.recipes[t][0]
	}
	makeOut := goBuildOut.FindStringSubmatch(recipe["build"])
	if makeOut == nil {
		return fmt.Errorf("Makefile build recipe %q has no go build -o", recipe["build"])
	}
	dockerCmd, _, _, err := dockerFacts(dockerfile)
	if err != nil {
		return err
	}

	p := parse(infra)
	spans := map[string]bool{}
	for _, s := range codeSpans(p.doc, p.src) {
		spans[strings.TrimSpace(s)] = true
	}
	for _, t := range []string{"build", "docker-build", "prod"} {
		if !spans[recipe[t]] {
			return fmt.Errorf("docs/05 has no code span equal to the Makefile %s recipe %q", t, recipe[t])
		}
	}

	flow, err := section(blocks(p), p.src, 2, "Development Workflow")
	if err != nil {
		return err
	}
	run := "docker run --env-file .env " + app + ":prod"
	found := false
	for _, f := range fencesOf(flow) {
		for _, l := range fenceLines(f, p.src) {
			if strings.TrimSpace(l) == run {
				found = true
			}
		}
	}
	if !found {
		return fmt.Errorf("## Development Workflow runs no line %q", run)
	}

	// A go build under "### Multi-Stage Build" describes the Dockerfile; every
	// other one describes the Makefile.
	stage, err := section(blocks(p), p.src, 3, "Multi-Stage Build")
	if err != nil {
		return err
	}
	inStage := map[ast.Node]bool{}
	for _, n := range stage {
		inStage[n] = true
	}
	for _, n := range blocks(p) {
		want, source := strings.Join(strings.Fields(recipe["build"]), " "), "Makefile"
		if inStage[n] {
			want, source = dockerCmd, "Dockerfile"
		}
		cmds, err := goBuildCommands(n, p.src)
		if err != nil {
			return fmt.Errorf("docs/05 %w", err)
		}
		for _, c := range cmds {
			if c != want {
				return fmt.Errorf("docs/05 documents %q where the %s runs %q", c, source, want)
			}
		}
	}
	text, err := renderedText(p.doc, p.src)
	if err != nil {
		return fmt.Errorf("docs/05 %w", err)
	}
	for _, m := range imageRef.FindAllStringSubmatch(text, -1) {
		if m[1] != app {
			return fmt.Errorf("docs/05 names image %q; the Makefile APP_NAME is %q", m[0], app)
		}
	}

	// CLAUDE.md states the binary in one place: its one make build line,
	// which must be exactly the documented comment for the Makefile output.
	wantLine := "make build # Compile to " + makeOut[1]
	cp := parse(claude)
	var lines []string
	for _, f := range walkFences(cp.doc) {
		for _, l := range fenceLines(f, cp.src) {
			if fs := strings.Fields(l); len(fs) >= 2 && fs[0] == "make" && fs[1] == "build" {
				lines = append(lines, strings.Join(fs, " "))
			}
		}
	}
	if len(lines) != 1 || lines[0] != wantLine {
		return fmt.Errorf("CLAUDE.md make build lines %q; want exactly one, %q", lines, wantLine)
	}
	return nil
}

func TestBuildAndImages(t *testing.T) {
	t.Parallel()

	makefile := readRepo(t, "Makefile")
	dockerfile := readRepo(t, "Dockerfile")
	infra := readRepo(t, "docs/05-infrastructure.md")
	claude := readRepo(t, "CLAUDE.md")
	if err := checkBuildAndImages(infra, claude, makefile, dockerfile); err != nil {
		t.Fatalf("real files: %v", err)
	}

	// Each stale text the docs once held, put back.
	reverts := map[string]struct{ old, repl string }{
		"binary bin/app in the build fence":  {"-o /build/bin/app ./cmd/app`", "-o /app/bin/app ./cmd/app`"},
		"build fence names the make binary":  {"-o /build/bin/app ./cmd/app`", "-o ./bin/light-party ./cmd/app`"},
		"build fence -o= names bin/app":      {"-o /build/bin/app ./cmd/app`", "-o=/app/bin/app ./cmd/app`"},
		"build recipe without ldflags":       {"`go build -ldflags=\"-s -w\" -o ./bin/light-party ./cmd/app`", "`go build -o ./bin/app ./cmd/app`"},
		"dev image app:dev":                  {"`docker build -t light-party:dev .`", "`docker build -t app:dev .`"},
		"prod image app:prod":                {"`docker build -t light-party:prod --build-arg APP_ENV=production .`", "`docker build -t app:prod --build-arg APP_ENV=production .`"},
		"docker run of app:prod":             {"docker run --env-file .env light-party:prod", "docker run --env-file .env app:prod"},
		"docker-run row names another image": {"Run `light-party:dev` detached", "Run `app:dev` detached"},
	}
	for _, name := range sortedKeys(reverts) {
		r := reverts[name]
		if err := checkBuildAndImages(revert(t, infra, r.old, r.repl), claude, makefile, dockerfile); err == nil {
			t.Errorf("docs/05 with %s: check passed, want failure", name)
		}
	}
	if err := checkBuildAndImages(infra, revert(t, claude, "Compile to ./bin/light-party", "Compile to ./bin/app"), makefile, dockerfile); err == nil {
		t.Error("CLAUDE.md naming ./bin/app: check passed, want failure")
	}
	if err := checkBuildAndImages(infra, revert(t, claude, "Compile to ./bin/light-party", "Compile to ./bin/light-party-old"), makefile, dockerfile); err == nil {
		t.Error("CLAUDE.md naming ./bin/light-party-old: check passed, want failure")
	}
	// CLAUDE.md states the binary once, as the whole make build comment: the
	// right path only in a qualification, or a second make build line, fails.
	claudeBad := map[string]string{
		"stale path, right one in a qualification": "make build            # Compile to ./bin/app (not ./bin/light-party)",
		"right path, stale one in a qualification": "make build            # Compile to ./bin/light-party (or ./bin/app)",
		"a second make build line":                 "make build            # Compile to ./bin/light-party\nmake build            # Compile to ./bin/app",
		"another comment":                          "make build            # Build ./bin/light-party",
	}
	for _, name := range sortedKeys(claudeBad) {
		if err := checkBuildAndImages(infra, revert(t, claude, "make build            # Compile to ./bin/light-party", claudeBad[name]), makefile, dockerfile); err == nil {
			t.Errorf("CLAUDE.md with %s: check passed, want failure", name)
		}
	}
	// Whole commands are compared: another spelling, a wrapped command with a
	// stale output, or a correct command followed by a stale one all fail.
	goBuild := "`go build -ldflags=\"-s -w\" -o /build/bin/app ./cmd/app`"
	cmdBad := map[string]string{
		"-o=/build/bin/app (not the Dockerfile's command)": "`go build -ldflags=\"-s -w\" -o=/build/bin/app ./cmd/app`",
		"extra flag":                      "`go build -ldflags=\"-s -w\" -trimpath -o /build/bin/app ./cmd/app`",
		"stale output in a qualification": goBuild + " (not `go build -o /app/bin/app ./cmd/app`)",
		"go build in prose":               goBuild + " then go build -o /app/bin/app",
	}
	for _, name := range sortedKeys(cmdBad) {
		if err := checkBuildAndImages(revert(t, infra, goBuild, cmdBad[name]), claude, makefile, dockerfile); err == nil {
			t.Errorf("docs/05 build fence with %s: check passed, want failure", name)
		}
	}
	wrapped := revert(t, infra, "    - Copy source; run "+goBuild+"\n", "    - Copy source; run:\n      go build -ldflags=\"-s -w\" \\\n        -o=/app/bin/app ./cmd/app\n")
	if err := checkBuildAndImages(wrapped, claude, makefile, dockerfile); err == nil {
		t.Error("docs/05 build fence wrapped with \\ and -o=/app/bin/app: check passed, want failure")
	}
	wrappedOK := revert(t, infra, "    - Copy source; run "+goBuild+"\n", "    - Copy source; run:\n      go build -ldflags=\"-s -w\" \\\n        -o /build/bin/app \\\n        ./cmd/app\n")
	if err := checkBuildAndImages(wrappedOK, claude, makefile, dockerfile); err != nil {
		t.Errorf("docs/05 build fence with the Dockerfile command wrapped with \\ rejected: %v", err)
	}
	if err := checkBuildAndImages(revert(t, infra, "## Makefile\n", "## Makefile\n\n<details><summary>Build with go build -o ./bin/app</summary>\n\nx\n\n</details>\n"), claude, makefile, dockerfile); err == nil {
		t.Error("docs/05 with a go build inside an HTML block: check passed, want failure")
	}
	// Facts changing without the docs.
	if err := checkBuildAndImages(infra, claude, strings.Replace(makefile, "APP_NAME         := light-party", "APP_NAME         := lp", 1), dockerfile); err == nil {
		t.Error("Makefile APP_NAME changed: check passed, want failure")
	}
	if err := checkBuildAndImages(infra, claude, revert(t, makefile, "-o $(BIN_DIR)/$(APP_NAME) ./cmd/app", "-o $(BIN_DIR)/lp ./cmd/app"), dockerfile); err == nil {
		t.Error("Makefile build output changed: check passed, want failure")
	}
	if err := checkBuildAndImages(infra, claude, revert(t, makefile, "docker build -t $(APP_NAME):dev .", "docker build -t $(APP_NAME):dev --pull ."), dockerfile); err == nil {
		t.Error("Makefile docker-build recipe changed: check passed, want failure")
	}
	if err := checkBuildAndImages(infra, claude, makefile, revert(t, dockerfile, "-o /build/bin/app", "-o /build/bin/server")); err == nil {
		t.Error("Dockerfile -o changed: check passed, want failure")
	}
	// Only in a comment or only in prose does not count.
	commented := revert(t, infra, "| `make build` | `go build -ldflags=\"-s -w\" -o ./bin/light-party ./cmd/app` |", "<!-- `go build -ldflags=\"-s -w\" -o ./bin/light-party ./cmd/app` -->")
	if err := checkBuildAndImages(commented, claude, makefile, dockerfile); err == nil {
		t.Error("build recipe only in a comment: check passed, want failure")
	}
	if err := checkBuildAndImages(infra, "# C\n\n```\nmake build\n```\n", makefile, dockerfile); err == nil {
		t.Error("CLAUDE.md make build without the binary: check passed, want failure")
	}
}
