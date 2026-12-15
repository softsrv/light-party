package docs_test

import (
	"fmt"
	"strings"
	"testing"
)

// checkEntrypoint requires the "### Multi-Stage Build" fence to hold the
// Dockerfile's ENTRYPOINT instruction verbatim on its one line naming an
// ENTRYPOINT: a second line naming another one fails.
func checkEntrypoint(infra, dockerfile string) error {
	_, _, entry, err := dockerFacts(dockerfile)
	if err != nil {
		return err
	}
	p := parse(infra)
	body, err := section(blocks(p), p.src, 3, "Multi-Stage Build")
	if err != nil {
		return err
	}
	var got []string
	for _, f := range fencesOf(body) {
		for _, l := range joinedLines(fenceLines(f, p.src)) {
			if strings.Contains(strings.ToUpper(l), "ENTRYPOINT") {
				got = append(got, l)
			}
		}
	}
	if len(got) != 1 || !documentsInstruction(got[0], entry) {
		return fmt.Errorf("### Multi-Stage Build fence ENTRYPOINT lines %q; want exactly one documenting %q", got, entry)
	}
	return nil
}

// documentsInstruction reports whether a fence line documents instr as its
// instruction: the line, past an optional "- " list marker, is instr whole,
// optionally followed by a parenthesised annotation. instr inside an
// annotation, or followed by more of an instruction, does not count.
func documentsInstruction(line, instr string) bool {
	l := strings.TrimSpace(line)
	if rest, ok := strings.CutPrefix(l, "- "); ok {
		l = strings.TrimSpace(rest)
	}
	rest, ok := strings.CutPrefix(l, instr)
	if !ok {
		return false
	}
	if rest == "" {
		return true
	}
	note := strings.TrimLeft(rest, " \t")
	return note != rest && strings.HasPrefix(note, "(") && strings.HasSuffix(note, ")")
}

func TestEntrypoint(t *testing.T) {
	t.Parallel()

	dockerfile := readRepo(t, "Dockerfile")
	infra := readRepo(t, "docs/05-infrastructure.md")
	if err := checkEntrypoint(infra, dockerfile); err != nil {
		t.Fatalf("real files: %v", err)
	}
	const df = "FROM x\n# ENTRYPOINT [\"./old\"]\nRUN go build \\\n  -o /b/app \\\n  ./cmd/app\nENTRYPOINT [\"./app\"]\n"
	doc := func(body string) string { return "# I\n\n### Multi-Stage Build\n\n" + body }
	good := doc("```\n    - ENTRYPOINT [\"./app\"]   (WORKDIR /app)\n```\n")
	if err := checkEntrypoint(good, df); err != nil {
		t.Fatalf("good fixture rejected: %v", err)
	}
	bad := map[string]string{
		"changed entrypoint in doc": doc("```\n    - ENTRYPOINT [\"/app/bin/app\"]\n```\n"),
		"entrypoint without argv":   doc("```\n    - ENTRYPOINT ./app\n```\n"),
		"only the exec name":        doc("```\n    - entrypoint ./app\n```\n"),
		"only in a comment":         doc("<!--\n```\nENTRYPOINT [\"./app\"]\n```\n-->\n"),
		"only in prose":             doc("ENTRYPOINT [\"./app\"]\n"),
		"in another section":        "# I\n\n### Other\n\n```\nENTRYPOINT [\"./app\"]\n```\n\n### Multi-Stage Build\n\nText.\n",
		"suffix of another word":    doc("```\nXENTRYPOINT [\"./app\"]\n```\n"),
		"duplicate section":         good + "\n### Multi-Stage Build\n\nText.\n",
		"stale line beside right":   doc("```\n    - ENTRYPOINT [\"./app\"]\n    - ENTRYPOINT [\"/app/bin/app\"]\n```\n"),
		"wrapped onto more args":    doc("```\n    - ENTRYPOINT [\"./app\"] \\\n      --flag\n```\n"),
	}
	for _, name := range sortedKeys(bad) {
		if err := checkEntrypoint(bad[name], df); err == nil {
			t.Errorf("%s: check passed, want failure", name)
		}
	}
	if err := checkEntrypoint(good, strings.Replace(df, `ENTRYPOINT ["./app"]`, `ENTRYPOINT ["./server"]`, 1)); err == nil {
		t.Error("Dockerfile entrypoint changed: check passed, want failure")
	}
	if err := checkEntrypoint(good, "FROM x\n"); err == nil {
		t.Error("Dockerfile without ENTRYPOINT: check passed, want failure")
	}
	// A shell-form ENTRYPOINT is matched whole, not as a prefix.
	shell := strings.Replace(df, `ENTRYPOINT ["./app"]`, `ENTRYPOINT ./app`, 1)
	if err := checkEntrypoint(doc("```\n    - ENTRYPOINT ./app   (WORKDIR /app)\n```\n"), shell); err != nil {
		t.Errorf("shell-form entrypoint rejected: %v", err)
	}
	if err := checkEntrypoint(doc("```\n    - ENTRYPOINT ./app-old\n```\n"), shell); err == nil {
		t.Error("doc ENTRYPOINT ./app-old for Dockerfile ENTRYPOINT ./app: check passed, want failure")
	}
	if err := checkEntrypoint(doc("```\n    - ENTRYPOINT [\"./old\"]   (was ENTRYPOINT [\"./app\"])\n```\n"), df); err == nil {
		t.Error("entrypoint only in an annotation: check passed, want failure")
	}
	if err := checkEntrypoint(doc("```\n    - ENTRYPOINT [\"./app\"] --flag\n```\n"), df); err == nil {
		t.Error("entrypoint followed by more arguments: check passed, want failure")
	}
	if err := checkEntrypoint(revert(t, infra, `ENTRYPOINT ["./app"]`, `ENTRYPOINT /app/bin/app`), dockerfile); err == nil {
		t.Error("real docs/05 with the old entrypoint: check passed, want failure")
	}
}
