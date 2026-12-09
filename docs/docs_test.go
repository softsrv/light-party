package docs_test

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
)

const templatePurpose = "A production-ready web application built for longevity"

// htmlComment matches an HTML comment, which renders as nothing; an
// unterminated one hides the rest of the document, as in Markdown.
var htmlComment = regexp.MustCompile(`(?s)<!--.*?(?:-->|$)`)

// stripComments removes what a reader never sees, so a heading, a link or a
// body hidden in a comment does not count.
func stripComments(doc string) string {
	return htmlComment.ReplaceAllString(doc, "")
}

// section returns the body of the first heading line equal to heading (for
// example "## Goals"), up to the next heading of the same or a higher level.
// Lines inside code fences are never headings. found is false when the
// heading is absent.
func section(doc, heading string) (body string, found bool) {
	doc = stripComments(doc)
	level := strings.IndexByte(heading, ' ')
	var out []string
	inFence, inSection := false, false
	for _, line := range strings.Split(doc, "\n") {
		trimmed := strings.TrimRight(line, " \t\r")
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
		}
		isHeading := !inFence && strings.HasPrefix(trimmed, "#")
		if isHeading && inSection {
			hashes := strings.IndexByte(trimmed+" ", ' ')
			if hashes <= level {
				break
			}
		}
		if isHeading && !inSection && trimmed == heading {
			inSection, found = true, true
			continue
		}
		if inSection {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n"), found
}

// requireSection fails when the heading is missing or its body is blank.
func requireSection(doc, heading string) error {
	body, found := section(doc, heading)
	if !found {
		return fmt.Errorf("missing heading %q", heading)
	}
	if strings.TrimSpace(body) == "" {
		return fmt.Errorf("section %q is empty", heading)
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
	if strings.Contains(doc, templatePurpose) {
		return fmt.Errorf("starter template purpose text is back: %q", templatePurpose)
	}
	if err := requireSection(doc, "## Purpose"); err != nil {
		return err
	}
	body, _ := section(doc, "## Purpose")
	if !strings.Contains(body, "](../README.md") {
		return fmt.Errorf("## Purpose does not link to ../README.md")
	}
	return nil
}

func checkClaude(doc string) error {
	if err := requireSection(doc, "## Product scope"); err != nil {
		return err
	}
	body, _ := section(doc, "## Product scope")
	if !strings.Contains(body, "](README.md)") {
		return fmt.Errorf("## Product scope does not link to README.md")
	}
	if err := requireSection(doc, "## Operations"); err != nil {
		return err
	}
	ops, _ := section(doc, "## Operations")
	if !strings.Contains(ops, "](docs/05-infrastructure.md#operations)") {
		return fmt.Errorf("## Operations does not link to docs/05-infrastructure.md#operations")
	}
	scope := strings.Index(doc, "\n## Product scope")
	commands := strings.Index(doc, "\n## Commands")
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
				"no purpose heading":     "# O\n\nSee [README.md](../README.md).\n",
			},
		},
		{
			name: "CLAUDE product scope", file: "../CLAUDE.md", check: checkClaude, good: goodClaude,
			bad: map[string]string{
				"no section":                 "# C\n\n## Commands\n\nmake test\n",
				"no link":                    "# C\n\n## Product scope\n\nPhotos.\n\n## Operations\n\nSee [ops](docs/05-infrastructure.md#operations).\n\n## Commands\n\nmake test\n",
				"no operations section":      "# C\n\n## Product scope\n\nSee [README.md](README.md).\n\n## Commands\n\nmake test\n",
				"empty operations":           "# C\n\n## Product scope\n\nSee [README.md](README.md).\n\n## Operations\n\n## Commands\n\nmake test\n",
				"operations no pointer":      "# C\n\n## Product scope\n\nSee [README.md](README.md).\n\n## Operations\n\nAsk someone.\n\n## Commands\n\nmake test\n",
				"pointer outside operations": "# C\n\n## Product scope\n\nSee [README.md](README.md) and [ops](docs/05-infrastructure.md).\n\n## Operations\n\nAsk someone.\n\n## Commands\n\nmake test\n",
				"empty section":              "# C\n\n## Product scope\n\n## Commands\n\nmake test\n",
				"after commands":             "# C\n\n## Operations\n\nSee [ops](docs/05-infrastructure.md#operations).\n\n## Commands\n\nmake test\n\n## Product scope\n\nSee [README.md](README.md).\n",
				"link commented out":         "# C\n\n## Product scope\n\n<!-- See [README.md](README.md). -->\n\nRead the scope first.\n\n## Operations\n\nSee [ops](docs/05-infrastructure.md#operations).\n\n## Commands\n\nmake test\n",
				"ops link commented out":     "# C\n\n## Product scope\n\nSee [README.md](README.md).\n\n## Operations\n\n<!-- See [ops](docs/05-infrastructure.md#operations). -->\n\n## Commands\n\nmake test\n",
				"ops link without anchor":    "# C\n\n## Product scope\n\nSee [README.md](README.md).\n\n## Operations\n\nSee [ops](docs/05-infrastructure.md).\n\n## Commands\n\nmake test\n",
				"ops link other anchor":      "# C\n\n## Product scope\n\nSee [README.md](README.md).\n\n## Operations\n\nSee [ops](docs/05-infrastructure.md#stack).\n\n## Commands\n\nmake test\n",
			},
		},
		{
			name: "infrastructure operations", file: "05-infrastructure.md", check: checkInfra, good: goodInfra,
			bad: map[string]string{
				"no operations":                 "# I\n\n## Stack\n\nGo.\n",
				"empty operations":              "# I\n\n## Operations\n\n## Stack\n\nGo.\n",
				"operations only fence":         "# I\n\n```\n## Operations\n```\n",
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
