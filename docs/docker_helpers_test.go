package docs_test

import (
	"fmt"
	"regexp"
	"strings"
)

var (
	goBuildOut  = regexp.MustCompile(`\bgo build\b[^\n]*?\s-o(?:=|\s+)(\S+)`)
	goBuildWord = regexp.MustCompile(`\bgo\s+build\b`)
)

// joinContinuations joins every line ending in a shell continuation (a
// trailing backslash) with the next, so a wrapped command is one line.
func joinContinuations(s string) string {
	var out []string
	cur := ""
	for _, line := range strings.Split(s, "\n") {
		trimmed := strings.TrimRight(line, " \t\r")
		if strings.HasSuffix(trimmed, "\\") {
			cur += strings.TrimSuffix(trimmed, "\\") + " "
			continue
		}
		out = append(out, cur+line)
		cur = ""
	}
	if cur != "" {
		out = append(out, cur)
	}
	return strings.Join(out, "\n")
}

// dockerInstructions returns the Dockerfile's instructions, continuation
// lines joined and comments dropped.
func dockerInstructions(df string) []string {
	var out []string
	cur := ""
	for _, line := range strings.Split(df, "\n") {
		line = strings.TrimSpace(line)
		if cur == "" && (line == "" || strings.HasPrefix(line, "#")) {
			continue
		}
		if strings.HasSuffix(line, "\\") {
			cur += strings.TrimSpace(strings.TrimSuffix(line, "\\")) + " "
			continue
		}
		out = append(out, cur+line)
		cur = ""
	}
	if cur != "" {
		out = append(out, strings.TrimSpace(cur))
	}
	return out
}

// dockerFacts returns the Dockerfile's one go build command (from "go build"
// on, its continuation lines joined, whitespace collapsed), that command's
// -o path, and its one ENTRYPOINT instruction.
func dockerFacts(df string) (buildCmd, buildOut, entrypoint string, err error) {
	var cmds, builds, entries []string
	for _, in := range dockerInstructions(df) {
		if strings.HasPrefix(in, "ENTRYPOINT ") {
			entries = append(entries, in)
		}
		if strings.HasPrefix(in, "RUN ") {
			if m := goBuildOut.FindStringSubmatch(in); m != nil {
				builds = append(builds, m[1])
				cmds = append(cmds, splitGoBuild(in)...)
			}
		}
	}
	if len(builds) != 1 || len(cmds) != 1 || len(entries) != 1 {
		return "", "", "", fmt.Errorf("Dockerfile has %d go build -o instructions and %d ENTRYPOINTs; want 1 of each", len(builds), len(entries))
	}
	return cmds[0], builds[0], entries[0], nil
}

// splitGoBuild returns each go build command on one logical line s, whole:
// from "go build" up to the next go build, a closing backtick or the end of
// s, whitespace collapsed.
func splitGoBuild(s string) []string {
	var out []string
	idx := goBuildWord.FindAllStringIndex(s, -1)
	for i, m := range idx {
		end := len(s)
		if i+1 < len(idx) {
			end = idx[i+1][0]
		}
		c := s[m[0]:end]
		if j := strings.IndexByte(c, '`'); j >= 0 {
			c = c[:j]
		}
		out = append(out, strings.Join(strings.Fields(c), " "))
	}
	return out
}
