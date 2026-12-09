package docs_test

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
)

const templatePurpose = "A production-ready web application built for longevity"

// htmlTag matches an HTML tag, which renders as no visible text.
var htmlTag = regexp.MustCompile(`<[^>]*>`)

// mdLink matches an inline Markdown link and captures its destination.
var mdLink = regexp.MustCompile(`\[[^\]]+\]\(([^)\s]+)\)`)

// docLine is one line of a document as a reader sees it.
type docLine struct {
	text   string
	fenced bool // inside (or on the edge of) a code fence
}

// render is the one place that decides what a reader sees: HTML comments
// (also multi-line, and an unterminated one hides the rest) are removed
// outside code fences, and every line is marked as fenced or not.
func render(doc string) []docLine {
	var out []docLine
	inFence, inComment := false, false
	for _, raw := range strings.Split(doc, "\n") {
		line := raw
		if !inComment {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
				inFence = !inFence
				out = append(out, docLine{text: line, fenced: true})
				continue
			}
		}
		if inFence {
			out = append(out, docLine{text: line, fenced: true})
			continue
		}
		var kept strings.Builder
		for line != "" {
			if inComment {
				end := strings.Index(line, "-->")
				if end < 0 {
					line = ""
					break
				}
				line, inComment = line[end+3:], false
				continue
			}
			start := strings.Index(line, "<!--")
			if start < 0 {
				kept.WriteString(line)
				break
			}
			kept.WriteString(line[:start])
			line, inComment = line[start+4:], true
		}
		out = append(out, docLine{text: kept.String()})
	}
	return out
}

func joinLines(lines []docLine) string {
	texts := make([]string, len(lines))
	for i, l := range lines {
		texts[i] = l.text
	}
	return strings.Join(texts, "\n")
}

// headingLevel returns the level of an ATX heading line, or 0.
func headingLevel(text string) int {
	trimmed := strings.TrimRight(text, " \t\r")
	n := len(trimmed) - len(strings.TrimLeft(trimmed, "#"))
	if n == 0 || n == len(trimmed) || trimmed[n] != ' ' {
		return 0
	}
	return n
}

// headingIndex returns the index of the first visible heading line equal to
// heading, or -1.
func headingIndex(lines []docLine, heading string) int {
	for i, l := range lines {
		if !l.fenced && strings.TrimRight(l.text, " \t\r") == heading {
			return i
		}
	}
	return -1
}

// visible is the text a reader sees: no comments, no tags.
func visible(doc string) string {
	return htmlTag.ReplaceAllString(joinLines(render(doc)), "")
}

// section returns the rendered body of the first visible heading line equal
// to heading (for example "## Goals"), up to the next heading of the same or
// a higher level. found is false when the heading is absent.
func section(doc, heading string) (body string, found bool) {
	lines := render(doc)
	start := headingIndex(lines, heading)
	if start < 0 {
		return "", false
	}
	level := headingLevel(heading)
	end := len(lines)
	for i := start + 1; i < len(lines); i++ {
		if l := headingLevel(lines[i].text); !lines[i].fenced && l > 0 && l <= level {
			end = i
			break
		}
	}
	return joinLines(lines[start+1 : end]), true
}

// requireSection fails when the heading is missing or no visible text
// remains in its body.
func requireSection(doc, heading string) error {
	body, found := section(doc, heading)
	if !found {
		return fmt.Errorf("missing heading %q", heading)
	}
	if strings.TrimSpace(htmlTag.ReplaceAllString(body, "")) == "" {
		return fmt.Errorf("section %q is empty", heading)
	}
	return nil
}

// requireLink fails unless doc holds a live Markdown link, outside comments
// and code fences, whose destination is exactly dest.
func requireLink(doc, dest string) error {
	for _, l := range render(doc) {
		if l.fenced {
			continue
		}
		for _, m := range mdLink.FindAllStringSubmatch(l.text, -1) {
			if m[1] == dest {
				return nil
			}
		}
	}
	return fmt.Errorf("no link to %q", dest)
}

// requireSectionLink requires heading's section to hold a link to dest.
func requireSectionLink(doc, heading, dest string) error {
	if err := requireSection(doc, heading); err != nil {
		return err
	}
	body, _ := section(doc, heading)
	if err := requireLink(body, dest); err != nil {
		return fmt.Errorf("%s: %w", heading, err)
	}
	return nil
}

func checkReadme(doc string) error {
	for _, h := range []string{"## Goals", "## Non-goals"} {
		if err := requireSection(doc, h); err != nil {
			return err
		}
	}
	return nil
}

func checkOverview(doc string) error {
	if strings.Contains(visible(doc), templatePurpose) {
		return fmt.Errorf("starter template purpose text is back: %q", templatePurpose)
	}
	return requireSectionLink(doc, "## Purpose", "../README.md")
}

func checkClaude(doc string) error {
	if err := requireSectionLink(doc, "## Product scope", "README.md"); err != nil {
		return err
	}
	if err := requireSectionLink(doc, "## Operations", "docs/05-infrastructure.md#operations"); err != nil {
		return err
	}
	lines := render(doc)
	scope, commands := headingIndex(lines, "## Product scope"), headingIndex(lines, "## Commands")
	if commands >= 0 && scope > commands {
		return fmt.Errorf("## Product scope must come before ## Commands")
	}
	return nil
}

var operationsHeadings = []string{"### Production", "### Logs", "### Release", "### Rollback", "### Specs"}

// checkInfra requires ## Operations and each of its five subsections to exist
// inside it and to hold content ("Not decided yet" counts).
func checkInfra(doc string) error {
	if err := requireSection(doc, "## Operations"); err != nil {
		return err
	}
	ops, _ := section(doc, "## Operations")
	for _, h := range operationsHeadings {
		if err := requireSection(ops, h); err != nil {
			return fmt.Errorf("## Operations: %w", err)
		}
	}
	return nil
}

const goodReadme = "# X\n\n## Goals\n\nPhotos today.\n\n## Non-goals\n\nNot decided yet.\n"

const goodOverview = "# O\n\n## Purpose\n\nSee the [README](../README.md).\n\n## Stack\n\nGo.\n"

const goodInfra = "# I\n\n## Stack\n\nGo.\n\n## Operations\n\nIntro.\n\n### Production\n\nNot decided yet.\n\n### Logs\n\nstdout.\n\n### Release\n\nNone.\n\n### Rollback\n\nNone.\n\n### Specs\n\ndocs/specs/.\n"

const goodClaude = "# C\n\n## Product scope\n\nSee [README.md](README.md).\n\n## Operations\n\nSee [ops](docs/05-infrastructure.md#operations).\n\n## Commands\n\nmake test\n"

// TestScopeDocs runs each check over fixtures that must fail and over the
// real files, which must pass.
func TestScopeDocs(t *testing.T) {
	t.Parallel()

	checks := []struct {
		name  string
		file  string
		check func(string) error
		good  string
		bad   map[string]string
	}{
		{
			name: "README goals and non-goals", file: "../README.md", check: checkReadme, good: goodReadme,
			bad: map[string]string{
				"no goals heading":       "# X\n\n## Non-goals\n\nNot decided yet.\n",
				"no non-goals heading":   "# X\n\n## Goals\n\nPhotos today.\n",
				"blank goals":            "# X\n\n## Goals\n\n   \n\n## Non-goals\n\nNot decided yet.\n",
				"blank non-goals at end": "# X\n\n## Goals\n\nPhotos today.\n\n## Non-goals\n\n",
				"heading only in fence":  "# X\n\n```\n## Goals\nx\n```\n\n## Non-goals\n\nNot decided yet.\n",
				"goals only a comment":   "# X\n\n## Goals\n\n<!-- Rewrite these goals before launch. -->\n\n## Non-goals\n\nNot decided yet.\n",
				"multiline comment body": "# X\n\n## Goals\n\nPhotos today.\n\n## Non-goals\n\n<!--\nNot decided yet.\n-->\n",
				"heading in comment":     "# X\n\n<!--\n## Goals\n-->\nPhotos today.\n\n## Non-goals\n\nNot decided yet.\n",
			},
		},
		{
			name: "overview purpose", file: "01-system-overview.md", check: checkOverview, good: goodOverview,
			bad: map[string]string{
				"template sentence back": "# O\n\n## Purpose\n\n" + templatePurpose + " and [README.md](../README.md).\n",
				"no README link":         "# O\n\n## Purpose\n\nA photo app.\n",
				"filename not a link":    "# O\n\n## Purpose\n\nSee README.md for product scope.\n",
				"link commented out":     "# O\n\n## Purpose\n\n<!-- See [README](../README.md). -->\n\nA photo app.\n",
				"link outside purpose":   "# O\n\n## Purpose\n\nA photo app.\n\n## Stack\n\n[README.md](../README.md)\n",
				"partial link target":    "# O\n\n## Purpose\n\nSee [README](../README.md.bak).\n",
				"wrong link target":      "# O\n\n## Purpose\n\nSee [README](README.md).\n",
				"template in plain tags": "# O\n\n## Purpose\n\n" + templatePurpose + " [README](../README.md)\n\n",
				"no purpose heading":     "# O\n\nSee [README.md](../README.md).\n",
			},
		},
		{
			name: "CLAUDE product scope", file: "../CLAUDE.md", check: checkClaude, good: goodClaude,
			bad: map[string]string{
				"no section":                  "# C\n\n## Operations\n\nSee [ops](docs/05-infrastructure.md#operations).\n\n## Commands\n\nmake test\n",
				"no link":                     "# C\n\n## Product scope\n\nPhotos.\n\n## Operations\n\nSee [ops](docs/05-infrastructure.md#operations).\n\n## Commands\n\nmake test\n",
				"no operations section":       "# C\n\n## Product scope\n\nSee [README.md](README.md).\n\n## Commands\n\nmake test\n",
				"empty operations":            "# C\n\n## Product scope\n\nSee [README.md](README.md).\n\n## Operations\n\n## Commands\n\nmake test\n",
				"operations no pointer":       "# C\n\n## Product scope\n\nSee [README.md](README.md).\n\n## Operations\n\nAsk someone.\n\n## Commands\n\nmake test\n",
				"pointer outside operations":  "# C\n\n## Product scope\n\nSee [README.md](README.md) and [ops](docs/05-infrastructure.md).\n\n## Operations\n\nAsk someone.\n\n## Commands\n\nmake test\n",
				"empty section":               "# C\n\n## Product scope\n\n## Operations\n\nSee [ops](docs/05-infrastructure.md#operations).\n\n## Commands\n\nmake test\n",
				"scope only a comment":        "# C\n\n## Product scope\n\n<!-- See [README.md](README.md). -->\n\n## Operations\n\nSee [ops](docs/05-infrastructure.md#operations).\n\n## Commands\n\nmake test\n",
				"scope link partial target":   "# C\n\n## Product scope\n\nSee [README](README.md.bak).\n\n## Operations\n\nSee [ops](docs/05-infrastructure.md#operations).\n\n## Commands\n\nmake test\n",
				"scope README as plain text":  "# C\n\n## Product scope\n\nSee README.md.\n\n## Operations\n\nSee [ops](docs/05-infrastructure.md#operations).\n\n## Commands\n\nmake test\n",
				"ops pointer only in a fence": "# C\n\n## Product scope\n\nSee [README.md](README.md).\n\n## Operations\n\nAsk.\n\n```\n[ops](docs/05-infrastructure.md#operations)\n```\n\n## Commands\n\nmake test\n",
				"ops heading in comment":      "# C\n\n## Product scope\n\nSee [README.md](README.md).\n\n<!--\n## Operations\n-->\nSee [ops](docs/05-infrastructure.md#operations).\n\n## Commands\n\nmake test\n",
				"after commands":              "# C\n\n## Operations\n\nSee [ops](docs/05-infrastructure.md#operations).\n\n## Commands\n\nmake test\n\n## Product scope\n\nSee [README.md](README.md).\n",
				"link commented out":          "# C\n\n## Product scope\n\n<!-- See [README.md](README.md). -->\n\nRead the scope first.\n\n## Operations\n\nSee [ops](docs/05-infrastructure.md#operations).\n\n## Commands\n\nmake test\n",
				"ops link commented out":      "# C\n\n## Product scope\n\nSee [README.md](README.md).\n\n## Operations\n\n<!-- See [ops](docs/05-infrastructure.md#operations). -->\n\n## Commands\n\nmake test\n",
				"ops link without anchor":     "# C\n\n## Product scope\n\nSee [README.md](README.md).\n\n## Operations\n\nSee [ops](docs/05-infrastructure.md).\n\n## Commands\n\nmake test\n",
				"ops link other anchor":       "# C\n\n## Product scope\n\nSee [README.md](README.md).\n\n## Operations\n\nSee [ops](docs/05-infrastructure.md#stack).\n\n## Commands\n\nmake test\n",
			},
		},
		{
			name: "infrastructure operations", file: "05-infrastructure.md", check: checkInfra, good: goodInfra,
			bad: map[string]string{
				"no operations":                 "# I\n\n## Stack\n\nGo.\n",
				"empty operations":              "# I\n\n## Operations\n\n## Stack\n\nGo.\n",
				"operations only fence":         "# I\n\n```\n## Operations\n```\n",
				"operations only in comment":    "# I\n\n<!--\n## Operations\n-->\n",
				"operations only html tag":      "# I\n\n## Operations\n\n<br>\n",
				"no production":                 strings.Replace(goodInfra, "### Production\n\nNot decided yet.\n\n", "", 1),
				"no logs":                       strings.Replace(goodInfra, "### Logs\n\nstdout.\n\n", "", 1),
				"no release":                    strings.Replace(goodInfra, "### Release\n\nNone.\n\n", "", 1),
				"no rollback":                   strings.Replace(goodInfra, "### Rollback\n\nNone.\n\n", "", 1),
				"no specs":                      strings.Replace(goodInfra, "### Specs\n\ndocs/specs/.\n", "", 1),
				"empty production":              strings.Replace(goodInfra, "Not decided yet.\n", "\n", 1),
				"empty logs":                    strings.Replace(goodInfra, "stdout.\n", "  \n", 1),
				"empty release":                 strings.Replace(goodInfra, "### Release\n\nNone.\n", "### Release\n\n", 1),
				"empty rollback":                strings.Replace(goodInfra, "### Rollback\n\nNone.\n", "### Rollback\n\n", 1),
				"empty specs at end":            strings.Replace(goodInfra, "docs/specs/.\n", "", 1),
				"production only a comment":     strings.Replace(goodInfra, "Not decided yet.\n", "<!-- Not decided yet. -->\n", 1),
				"logs only a comment":           strings.Replace(goodInfra, "stdout.\n", "<!-- stdout. -->\n", 1),
				"release only a comment":        strings.Replace(goodInfra, "### Release\n\nNone.\n", "### Release\n\n<!-- None. -->\n", 1),
				"rollback only a comment":       strings.Replace(goodInfra, "### Rollback\n\nNone.\n", "### Rollback\n\n<!-- None. -->\n", 1),
				"specs only a comment":          strings.Replace(goodInfra, "docs/specs/.\n", "<!-- docs/specs/. -->\n", 1),
				"heading hidden in comment":     strings.Replace(goodInfra, "### Logs\n\nstdout.\n", "<!--\n### Logs\n-->\nstdout.\n", 1),
				"subsection outside operations": "# I\n\n## Operations\n\nIntro.\n\n## Other\n\n### Production\n\nx\n### Logs\n\nx\n### Release\n\nx\n### Rollback\n\nx\n### Specs\n\nx\n",
			},
		},
	}

	for _, c := range checks {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			if err := c.check(c.good); err != nil {
				t.Fatalf("good fixture rejected: %v", err)
			}
			for name, doc := range c.bad {
				if err := c.check(doc); err == nil {
					t.Errorf("%s: check passed, want failure", name)
				}
			}

			real, err := os.ReadFile(c.file)
			if err != nil {
				t.Fatalf("read %s: %v", c.file, err)
			}
			if err := c.check(string(real)); err != nil {
				t.Errorf("%s: %v", c.file, err)
			}
		})
	}
}
