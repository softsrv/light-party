package docs_test

import (
	"fmt"
	"path"
	"strings"
	"testing"
)

// runtimeCopy returns the source and absolute destination of the Dockerfile's
// one COPY --from=builder of the go build output, the destination resolved
// against the WORKDIR of the stage that holds the COPY. A destination ending
// in "/" is a directory target for Docker, so its trailing "/" is kept: it is
// never the same destination as the file target without it.
func runtimeCopy(df string) (src, dest string, err error) {
	_, buildOut, _, err := dockerFacts(df)
	if err != nil {
		return "", "", err
	}
	workdir := "/"
	var dests []string
	for _, in := range dockerInstructions(df) {
		fs := strings.Fields(in)
		switch {
		case len(fs) == 0:
		case strings.EqualFold(fs[0], "FROM"):
			workdir = "/"
		case strings.EqualFold(fs[0], "WORKDIR") && len(fs) == 2:
			if path.IsAbs(fs[1]) {
				workdir = path.Clean(fs[1])
			} else {
				workdir = path.Join(workdir, fs[1])
			}
		case strings.EqualFold(fs[0], "COPY"):
			var args []string
			fromBuilder := false
			for _, a := range fs[1:] {
				if a == "--from=builder" {
					fromBuilder = true
				}
				if !strings.HasPrefix(a, "--") {
					args = append(args, a)
				}
			}
			if !fromBuilder || len(args) != 2 || args[0] != buildOut {
				continue
			}
			dests = append(dests, copyDest(workdir, args[1]))
		}
	}
	if len(dests) != 1 {
		return "", "", fmt.Errorf("Dockerfile has %d COPY --from=builder of %s; want 1", len(dests), buildOut)
	}
	return buildOut, dests[0], nil
}

// copyDest resolves a COPY destination against workdir as Docker does: a
// relative destination is under workdir, and a trailing "/" (a directory
// target) is kept.
func copyDest(workdir, d string) string {
	dir := strings.HasSuffix(d, "/")
	if !path.IsAbs(d) {
		d = path.Join(workdir, d)
	}
	d = path.Clean(d)
	if dir && d != "/" {
		d += "/"
	}
	return d
}

// copyLine is the one fence line of "### Multi-Stage Build" that documents
// the builder-to-runtime binary copy.
func copyLine(src, dest string) string {
	return "- Copy compiled binary from builder stage (`" + src + "` → `" + dest + "`)"
}

// checkRuntimeCopy requires the "### Multi-Stage Build" fence to document the
// Dockerfile's builder-to-runtime binary copy in exactly one place: every
// fence line naming a copy (holding "→") must equal copyLine for the
// Dockerfile's source and destination, and there must be exactly one.
func checkRuntimeCopy(infra, dockerfile string) error {
	src, dest, err := runtimeCopy(dockerfile)
	if err != nil {
		return err
	}
	want := copyLine(src, dest)
	p := parse(infra)
	body, err := section(blocks(p), p.src, 3, "Multi-Stage Build")
	if err != nil {
		return err
	}
	var got []string
	for _, f := range fencesOf(body) {
		for _, l := range joinedLines(fenceLines(f, p.src)) {
			if strings.Contains(l, "→") {
				got = append(got, strings.TrimSpace(l))
			}
		}
	}
	if len(got) != 1 || got[0] != want {
		return fmt.Errorf("### Multi-Stage Build fence copy lines %q; want exactly one, %q", got, want)
	}
	return nil
}

// joinedLines joins shell continuations across lines.
func joinedLines(lines []string) []string {
	return strings.Split(joinContinuations(strings.Join(lines, "\n")), "\n")
}

func TestRuntimeCopy(t *testing.T) {
	t.Parallel()

	dockerfile := readRepo(t, "Dockerfile")
	infra := readRepo(t, "docs/05-infrastructure.md")
	if err := checkRuntimeCopy(infra, dockerfile); err != nil {
		t.Fatalf("real files: %v", err)
	}

	// Stale text put back in the docs only.
	docReverts := map[string]struct{ old, repl string }{
		"old runtime path /app/bin/app": {"→ `/app/app`", "→ `/app/bin/app`"},
		"another copy source":           {"(`/build/bin/app` →", "(`/app/bin/app` →"},
		"correct pair only in a parenthetical after a stale line": {
			"(`/build/bin/app` → `/app/app`)",
			"(`/build/bin/app` → `/app/bin/app`) (not `/build/bin/app` → `/app/app`)",
		},
		"correct pair also on a second line": {
			"    - Copy compiled binary from builder stage (`/build/bin/app` → `/app/app`)",
			"    - Copy compiled binary from builder stage (`/build/bin/app` → `/app/bin/app`)\n      (was `/build/bin/app` → `/app/app`)",
		},
		"destination as a directory": {"→ `/app/app`", "→ `/app/app/`"},
	}
	for _, name := range sortedKeys(docReverts) {
		r := docReverts[name]
		if err := checkRuntimeCopy(revert(t, infra, r.old, r.repl), dockerfile); err == nil {
			t.Errorf("real docs/05 with %s: check passed, want failure", name)
		}
	}
	// The Dockerfile changing without the docs.
	cp := "COPY --from=builder --chown=65532:65532 /build/bin/app ./app"
	dfReverts := map[string]struct{ old, repl string }{
		"copy destination changed":         {cp, "COPY --from=builder --chown=65532:65532 /build/bin/app ./bin/app"},
		"copy destination a directory":     {cp, cp + "/"},
		"runtime WORKDIR changed":          {"WORKDIR /app\n\n# Create", "WORKDIR /srv\n\n# Create"},
		"binary copy removed":              {cp + "\n", ""},
		"copy destination wrapped with \\": {cp, "COPY --from=builder --chown=65532:65532 /build/bin/app \\\n    ./bin/app"},
	}
	for _, name := range sortedKeys(dfReverts) {
		r := dfReverts[name]
		if err := checkRuntimeCopy(infra, revert(t, dockerfile, r.old, r.repl)); err == nil {
			t.Errorf("Dockerfile %s: check passed, want failure", name)
		}
	}

	const df = "FROM b AS builder\nWORKDIR /x\nRUN go build -o /b/app ./cmd/app\nFROM r\nWORKDIR /app\nCOPY --from=builder /b/app ./app\nENTRYPOINT [\"./app\"]\n"
	doc := func(body string) string { return "# I\n\n### Multi-Stage Build\n\n" + body }
	good := doc("```\n    - Copy compiled binary from builder stage (`/b/app` → `/app/app`)\n```\n")
	if err := checkRuntimeCopy(good, df); err != nil {
		t.Fatalf("good fixture rejected: %v", err)
	}
	abs := strings.Replace(df, "/b/app ./app", "/b/app /opt/app", 1)
	if err := checkRuntimeCopy(doc("```\n- Copy compiled binary from builder stage (`/b/app` → `/opt/app`)\n```\n"), abs); err != nil {
		t.Errorf("absolute destination rejected: %v", err)
	}
	dir := strings.Replace(df, "/b/app ./app", "/b/app ./bin/", 1)
	if err := checkRuntimeCopy(doc("```\n- Copy compiled binary from builder stage (`/b/app` → `/app/bin/`)\n```\n"), dir); err != nil {
		t.Errorf("directory destination documented as a directory rejected: %v", err)
	}
	if err := checkRuntimeCopy(doc("```\n- Copy compiled binary from builder stage (`/b/app` → `/app/bin`)\n```\n"), dir); err == nil {
		t.Error("directory destination documented as a file: check passed, want failure")
	}
	line := "- Copy compiled binary from builder stage (`/b/app` → `/app/app`)"
	bad := map[string]string{
		"stale destination":           doc("```\n- Copy compiled binary from builder stage (`/b/app` → `/app/bin/app`)\n```\n"),
		"relative destination":        doc("```\n- Copy compiled binary from builder stage (`/b/app` → `./app`)\n```\n"),
		"pair without the line":       doc("```\n(`/b/app` → `/app/app`)\n```\n"),
		"trailing note":               doc("```\n" + line + " (or `/app/bin/app`)\n```\n"),
		"stale line, correct note":    doc("```\n- Copy compiled binary from builder stage (`/b/app` → `/app/bin/app`)\n  (`/b/app` → `/app/app`)\n```\n"),
		"correct line twice":          doc("```\n" + line + "\n" + line + "\n```\n"),
		"only in prose":               doc(line + "\n"),
		"only in a comment":           doc("<!--\n```\n" + line + "\n```\n-->\n"),
		"in another section":          "# I\n\n### Other\n\n```\n" + line + "\n```\n\n### Multi-Stage Build\n\nText.\n",
		"continued onto a stale tail": doc("```\n" + line + " \\\n  → `/app/bin/app`\n```\n"),
	}
	for _, name := range sortedKeys(bad) {
		if err := checkRuntimeCopy(bad[name], df); err == nil {
			t.Errorf("%s: check passed, want failure", name)
		}
	}
	twice := strings.Replace(df, "ENTRYPOINT", "COPY --from=builder /b/app ./app2\nENTRYPOINT", 1)
	if err := checkRuntimeCopy(good, twice); err == nil {
		t.Error("two copies of the binary: check passed, want failure")
	}
}

func TestCopyDest(t *testing.T) {
	t.Parallel()
	cases := []struct{ workdir, d, want string }{
		{"/app", "./app", "/app/app"},
		{"/app", "./app/", "/app/app/"},
		{"/app", "app", "/app/app"},
		{"/app", "app/", "/app/app/"},
		{"/app", "/opt/app", "/opt/app"},
		{"/app", "/opt/app/", "/opt/app/"},
		{"/app", ".", "/app"},
		{"/app", "./", "/app/"},
		{"/", "/", "/"},
	}
	for _, c := range cases {
		if got := copyDest(c.workdir, c.d); got != c.want {
			t.Errorf("copyDest(%q, %q) = %q, want %q", c.workdir, c.d, got, c.want)
		}
	}
}
