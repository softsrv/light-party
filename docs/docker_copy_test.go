package docs_test

import (
	"fmt"
	"path"
	"strings"
	"testing"
)

// runtimeCopy returns the source and absolute destination of the Dockerfile's
// one COPY --from=builder of the go build output, the destination resolved
// against the WORKDIR of the stage that holds the COPY.
func runtimeCopy(df string) (src, dest string, err error) {
	buildOut, _, err := dockerFacts(df)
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
			if !fromBuilder || len(args) != 2 || path.Clean(args[0]) != path.Clean(buildOut) {
				continue
			}
			d := args[1]
			if !path.IsAbs(d) {
				d = path.Join(workdir, d)
			}
			dests = append(dests, path.Clean(d))
		}
	}
	if len(dests) != 1 {
		return "", "", fmt.Errorf("Dockerfile has %d COPY --from=builder of %s; want 1", len(dests), buildOut)
	}
	return buildOut, dests[0], nil
}

// checkRuntimeCopy requires the "### Multi-Stage Build" fence to name the
// Dockerfile's builder-to-runtime binary copy as "`src` → `dest`".
func checkRuntimeCopy(infra, dockerfile string) error {
	src, dest, err := runtimeCopy(dockerfile)
	if err != nil {
		return err
	}
	want := "`" + src + "` → `" + dest + "`"
	p := parse(infra)
	body, err := section(blocks(p), p.src, 3, "Multi-Stage Build")
	if err != nil {
		return err
	}
	for _, f := range fencesOf(body) {
		for _, l := range fenceLines(f, p.src) {
			if strings.Contains(l, want) {
				return nil
			}
		}
	}
	return fmt.Errorf("### Multi-Stage Build fence does not contain %q", want)
}

func TestRuntimeCopy(t *testing.T) {
	t.Parallel()

	dockerfile := readRepo(t, "Dockerfile")
	infra := readRepo(t, "docs/05-infrastructure.md")
	if err := checkRuntimeCopy(infra, dockerfile); err != nil {
		t.Fatalf("real files: %v", err)
	}

	// The stale runtime path put back in the docs only.
	if err := checkRuntimeCopy(revert(t, infra, "→ `/app/app`", "→ `/app/bin/app`"), dockerfile); err == nil {
		t.Error("real docs/05 with the old runtime path /app/bin/app: check passed, want failure")
	}
	if err := checkRuntimeCopy(revert(t, infra, "(`/build/bin/app` →", "(`/app/bin/app` →"), dockerfile); err == nil {
		t.Error("real docs/05 with another copy source: check passed, want failure")
	}
	// The Dockerfile changing without the docs.
	copyLine := "COPY --from=builder --chown=65532:65532 /build/bin/app ./app"
	if err := checkRuntimeCopy(infra, revert(t, dockerfile, copyLine, "COPY --from=builder --chown=65532:65532 /build/bin/app ./bin/app")); err == nil {
		t.Error("Dockerfile copy destination changed: check passed, want failure")
	}
	if err := checkRuntimeCopy(infra, revert(t, dockerfile, "WORKDIR /app\n\n# Create", "WORKDIR /srv\n\n# Create")); err == nil {
		t.Error("Dockerfile runtime WORKDIR changed: check passed, want failure")
	}
	if err := checkRuntimeCopy(infra, revert(t, dockerfile, copyLine+"\n", "")); err == nil {
		t.Error("Dockerfile without the binary copy: check passed, want failure")
	}

	const df = "FROM b AS builder\nWORKDIR /x\nRUN go build -o /b/app ./cmd/app\nFROM r\nWORKDIR /app\nCOPY --from=builder /b/app ./app\nENTRYPOINT [\"./app\"]\n"
	doc := func(body string) string { return "# I\n\n### Multi-Stage Build\n\n" + body }
	if err := checkRuntimeCopy(doc("```\n    - Copy binary (`/b/app` → `/app/app`)\n```\n"), df); err != nil {
		t.Fatalf("good fixture rejected: %v", err)
	}
	abs := strings.Replace(df, "/b/app ./app", "/b/app /opt/app", 1)
	if err := checkRuntimeCopy(doc("```\n(`/b/app` → `/opt/app`)\n```\n"), abs); err != nil {
		t.Errorf("absolute destination rejected: %v", err)
	}
	bad := map[string]string{
		"stale destination":    doc("```\n(`/b/app` → `/app/bin/app`)\n```\n"),
		"relative destination": doc("```\n(`/b/app` → `./app`)\n```\n"),
		"only in prose":        doc("(`/b/app` → `/app/app`)\n"),
		"only in a comment":    doc("<!--\n```\n(`/b/app` → `/app/app`)\n```\n-->\n"),
		"in another section":   "# I\n\n### Other\n\n```\n(`/b/app` → `/app/app`)\n```\n\n### Multi-Stage Build\n\nText.\n",
	}
	for _, name := range sortedKeys(bad) {
		if err := checkRuntimeCopy(bad[name], df); err == nil {
			t.Errorf("%s: check passed, want failure", name)
		}
	}
	twice := strings.Replace(df, "ENTRYPOINT", "COPY --from=builder /b/app ./app2\nENTRYPOINT", 1)
	if err := checkRuntimeCopy(doc("```\n(`/b/app` → `/app/app`)\n```\n"), twice); err == nil {
		t.Error("two copies of the binary: check passed, want failure")
	}
}
