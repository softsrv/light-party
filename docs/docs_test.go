package docs_test

import (
	"encoding/json"
	"errors"
	"fmt"
	goast "go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"
	"unicode"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
)

const templatePurpose = "A production-ready web application built for longevity"

// markdown is the one CommonMark parser every rendered check goes through.
var markdown = goldmark.New()

// parsed is a document as CommonMark renders it: its source and its AST.
type parsed struct {
	src []byte
	doc ast.Node
}

func parse(doc string) parsed {
	src := []byte(doc)
	return parsed{src: src, doc: markdown.Parser().Parse(text.NewReader(src))}
}

// textOf joins the literal text segments under n. It reads *ast.Text and
// *ast.String values, so raw HTML (comments, tags) contributes nothing.
func textOf(n ast.Node, src []byte) string {
	var b strings.Builder
	_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch t := c.(type) {
		case *ast.Text:
			b.Write(t.Value(src))
			if t.SoftLineBreak() || t.HardLineBreak() {
				b.WriteByte(' ')
			}
		case *ast.String:
			b.Write(t.Value)
		}
		return ast.WalkContinue, nil
	})
	return b.String()
}

// blocks returns the document's top-level blocks in order.
func blocks(p parsed) []ast.Node {
	var out []ast.Node
	for c := p.doc.FirstChild(); c != nil; c = c.NextSibling() {
		out = append(out, c)
	}
	return out
}

// headingIndex returns the index in nodes of the first heading of the given
// level whose text is name, or -1. A heading inside a code block or an HTML
// comment is not a heading node, so it never matches.
func headingIndex(nodes []ast.Node, src []byte, level int, name string) int {
	for i, n := range nodes {
		if h, ok := n.(*ast.Heading); ok && h.Level == level && strings.TrimSpace(textOf(h, src)) == name {
			return i
		}
	}
	return -1
}

// countHeadings counts the headings of any level anywhere under nodes (in a
// list or a block quote too) whose text is name.
func countHeadings(nodes []ast.Node, src []byte, name string) int {
	count := 0
	for _, n := range nodes {
		_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
			if h, ok := c.(*ast.Heading); ok && entering {
				if strings.TrimSpace(textOf(h, src)) == name {
					count++
				}
				return ast.WalkSkipChildren, nil
			}
			return ast.WalkContinue, nil
		})
	}
	return count
}

// section returns the blocks of nodes after the heading (level, name) up to
// the next heading of the same or a higher level. It fails when the heading
// is absent, and when more than one heading of any level under nodes has
// that text: every guard reads one section, so a second section of the same
// name would be shown to readers and never checked.
func section(nodes []ast.Node, src []byte, level int, name string) ([]ast.Node, error) {
	if n := countHeadings(nodes, src, name); n > 1 {
		return nil, fmt.Errorf("%d headings read %q; want exactly one", n, name)
	}
	start := headingIndex(nodes, src, level, name)
	if start < 0 {
		return nil, fmt.Errorf("missing heading %q", headingName(level, name))
	}
	var body []ast.Node
	for _, n := range nodes[start+1:] {
		if h, ok := n.(*ast.Heading); ok && h.Level <= level {
			break
		}
		body = append(body, n)
	}
	return body, nil
}

// contentOf joins the text a reader sees under n as section content: inline
// text (code spans included) and the lines of code blocks. A heading is a
// label, not content, so every *ast.Heading subtree is skipped; prose under a
// nested heading is its own block and still counts. HTML blocks and inline
// raw HTML show nothing.
func contentOf(n ast.Node, src []byte) string {
	var b strings.Builder
	_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch t := c.(type) {
		case *ast.Heading:
			return ast.WalkSkipChildren, nil
		case *ast.CodeBlock, *ast.FencedCodeBlock:
			lines := t.Lines()
			for i := 0; i < lines.Len(); i++ {
				seg := lines.At(i)
				b.Write(seg.Value(src))
			}
		case *ast.Text:
			b.Write(t.Value(src))
			b.WriteByte(' ')
		case *ast.String:
			b.Write(t.Value)
		}
		return ast.WalkContinue, nil
	})
	return b.String()
}

// hasVisibleText reports whether any node holds a letter or digit a reader
// sees as content, outside any heading (see contentOf).
func hasVisibleText(nodes []ast.Node, src []byte) bool {
	for _, n := range nodes {
		if strings.IndexFunc(contentOf(n, src), func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) >= 0 {
			return true
		}
	}
	return false
}

// hasLink reports whether any node holds a live link (an *ast.Link, never
// text in a code span, a fence or a comment) whose destination is exactly
// dest.
func hasLink(nodes []ast.Node, dest string) bool {
	found := false
	for _, n := range nodes {
		_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
			if l, ok := c.(*ast.Link); ok && entering && string(l.Destination) == dest {
				found = true
				return ast.WalkStop, nil
			}
			return ast.WalkContinue, nil
		})
	}
	return found
}

func headingName(level int, name string) string {
	return strings.Repeat("#", level) + " " + name
}

// requireSection fails when the heading is missing or its body shows no text.
func requireSection(nodes []ast.Node, src []byte, level int, name string) ([]ast.Node, error) {
	body, err := section(nodes, src, level, name)
	if err != nil {
		return nil, err
	}
	if !hasVisibleText(body, src) {
		return nil, fmt.Errorf("section %q is empty", headingName(level, name))
	}
	return body, nil
}

// requireSectionLink requires the section to exist, hold text and hold a
// live link to dest.
func requireSectionLink(nodes []ast.Node, src []byte, level int, name, dest string) error {
	body, err := requireSection(nodes, src, level, name)
	if err != nil {
		return err
	}
	if !hasLink(body, dest) {
		return fmt.Errorf("%s: no link to %q", headingName(level, name), dest)
	}
	return nil
}

func checkReadme(doc string) error {
	p := parse(doc)
	for _, h := range []string{"Goals", "Non-goals"} {
		if _, err := requireSection(blocks(p), p.src, 2, h); err != nil {
			return err
		}
	}
	return nil
}

// checkOverview reads the raw bytes, whitespace collapsed, for the starter
// sentence (so a comment or a re-wrap does not hide it), then the rendered
// Purpose section for its README link.
func checkOverview(doc string) error {
	if strings.Contains(strings.Join(strings.Fields(doc), " "), templatePurpose) {
		return fmt.Errorf("starter template purpose text is back: %q", templatePurpose)
	}
	p := parse(doc)
	return requireSectionLink(blocks(p), p.src, 2, "Purpose", "../README.md")
}

func checkClaude(doc string) error {
	p := parse(doc)
	top := blocks(p)
	if err := requireSectionLink(top, p.src, 2, "Product scope", "README.md"); err != nil {
		return err
	}
	if err := requireSectionLink(top, p.src, 2, "Operations", "docs/05-infrastructure.md#operations"); err != nil {
		return err
	}
	commands := headingIndex(top, p.src, 2, "Commands")
	if commands < 0 {
		return fmt.Errorf("missing heading %q", "## Commands")
	}
	if headingIndex(top, p.src, 2, "Product scope") > commands {
		return fmt.Errorf("## Product scope must come before ## Commands")
	}
	return nil
}

var operationsHeadings = []string{"Production", "Logs", "Release", "Rollback", "Specs"}

// checkInfra requires ## Operations and each of its five ### subsections to
// exist inside it and to hold content ("Not decided yet" counts).
func checkInfra(doc string) error {
	p := parse(doc)
	ops, err := requireSection(blocks(p), p.src, 2, "Operations")
	if err != nil {
		return err
	}
	for _, h := range operationsHeadings {
		if _, err := requireSection(ops, p.src, 3, h); err != nil {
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
		// alsoGood are further fixtures that must pass.
		alsoGood map[string]string
		bad      map[string]string
	}{
		{
			name: "README goals and non-goals", file: "../README.md", check: checkReadme, good: goodReadme,
			alsoGood: map[string]string{
				"prose under nested headings":    "# X\n\n## Goals\n\n### Today\n\nPhotos today.\n\n### Planned\n\nLight design.\n\n## Non-goals\n\nNot decided yet.\n",
				"prose under one nested heading": "# X\n\n## Goals\n\n### Today\n\n### Planned\n\nNot decided yet.\n\n## Non-goals\n\nNot decided yet.\n",
			},
			bad: map[string]string{
				"goals only nested headings":    "# X\n\n## Goals\n\n### Today\n\n### Planned\n\n## Non-goals\n\nNot decided yet.\n",
				"non-goals only nested heading": "# X\n\n## Goals\n\nPhotos today.\n\n## Non-goals\n\n### Later\n",
				"goals only quoted heading":     "# X\n\n## Goals\n\n> ### Today\n\n## Non-goals\n\nNot decided yet.\n",
				"goals only heading in list":    "# X\n\n## Goals\n\n- ### Today\n\n## Non-goals\n\nNot decided yet.\n",
				"no goals heading":              "# X\n\n## Non-goals\n\nNot decided yet.\n",
				"no non-goals heading":          "# X\n\n## Goals\n\nPhotos today.\n",
				"blank goals":                   "# X\n\n## Goals\n\n   \n\n## Non-goals\n\nNot decided yet.\n",
				"blank non-goals at end":        "# X\n\n## Goals\n\nPhotos today.\n\n## Non-goals\n\n",
				"heading only in fence":         "# X\n\n```\n## Goals\nx\n```\n\n## Non-goals\n\nNot decided yet.\n",
				"goals only a comment":          "# X\n\n## Goals\n\n<!-- Rewrite these goals before launch. -->\n\n## Non-goals\n\nNot decided yet.\n",
				"multiline comment body":        "# X\n\n## Goals\n\nPhotos today.\n\n## Non-goals\n\n<!--\nNot decided yet.\n-->\n",
				"heading in comment":            "# X\n\n<!--\n## Goals\n-->\nPhotos today.\n\n## Non-goals\n\nNot decided yet.\n",
				"empty list item":               "# X\n\n## Goals\n\n-\n\n## Non-goals\n\nNot decided yet.\n",
				"only html tag":                 "# X\n\n## Goals\n\n<br>\n\n## Non-goals\n\nNot decided yet.\n",
				"heading is setext h1":          "# X\n\nGoals\n=====\n\nPhotos today.\n\n## Non-goals\n\nNot decided yet.\n",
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
				"purpose only a heading": "# O\n\n## Purpose\n\n### See [README](../README.md)\n\n## Stack\n\nGo.\n",
				"link only in fence":     "# O\n\n## Purpose\n\nA photo app.\n\n```\n[README](../README.md)\n```\n",
				"link only in code span": "# O\n\n## Purpose\n\nSee `[README](../README.md)`.\n",
				"template re-wrapped":    "# O\n\n## Purpose\n\nA production-ready web\napplication built for longevity. See [README](../README.md).\n",
				"template in comment":    "# O\n\n## Purpose\n\n<!-- " + templatePurpose + " -->\nSee [README](../README.md).\n",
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
				"scope only a heading":        "# C\n\n## Product scope\n\n### [README.md](README.md)\n\n## Operations\n\nSee [ops](docs/05-infrastructure.md#operations).\n\n## Commands\n\nmake test\n",
				"ops only a heading":          "# C\n\n## Product scope\n\nSee [README.md](README.md).\n\n## Operations\n\n### [ops](docs/05-infrastructure.md#operations)\n\n## Commands\n\nmake test\n",
				"no commands heading":         "# C\n\n## Product scope\n\nSee [README.md](README.md).\n\n## Operations\n\nSee [ops](docs/05-infrastructure.md#operations).\n",
				"scope link in code span":     "# C\n\n## Product scope\n\nSee `[README.md](README.md)`.\n\n## Operations\n\nSee [ops](docs/05-infrastructure.md#operations).\n\n## Commands\n\nmake test\n",
			},
		},
		{
			name: "infrastructure operations", file: "05-infrastructure.md", check: checkInfra, good: goodInfra,
			alsoGood: map[string]string{
				"prose under h4 heading": strings.Replace(goodInfra, "### Production\n\nNot decided yet.\n", "### Production\n\n#### Host\n\nNot decided yet.\n", 1),
			},
			bad: map[string]string{
				"no operations":                 "# I\n\n## Stack\n\nGo.\n",
				"operations only headings":      "# I\n\n## Operations\n\n### Production\n\n### Logs\n\n### Release\n\n### Rollback\n\n### Specs\n",
				"production only h4 heading":    strings.Replace(goodInfra, "### Production\n\nNot decided yet.\n", "### Production\n\n#### Host\n", 1),
				"logs only h4 heading":          strings.Replace(goodInfra, "### Logs\n\nstdout.\n", "### Logs\n\n#### Destination\n", 1),
				"release only h4 heading":       strings.Replace(goodInfra, "### Release\n\nNone.\n", "### Release\n\n#### Steps\n", 1),
				"rollback only h4 heading":      strings.Replace(goodInfra, "### Rollback\n\nNone.\n", "### Rollback\n\n#### Steps\n", 1),
				"specs only h4 heading at end":  strings.Replace(goodInfra, "### Specs\n\ndocs/specs/.\n", "### Specs\n\n#### Where\n", 1),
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
			for name, doc := range c.alsoGood {
				if err := c.check(doc); err != nil {
					t.Errorf("%s: good fixture rejected: %v", name, err)
				}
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

// treeConnectorWidth is the width of "├── " and "└── ", and of each indent
// step ("│   " or "    ") in the Directory Structure tree.
const treeConnectorWidth = 4

// treeEntry is one path the Directory Structure tree lists.
type treeEntry struct {
	path string
	dir  bool
}

// parseTree turns the lines of one box-drawing tree into the full repo path
// of every entry. A line's depth is its prefix width divided by 4, so a file
// is listed under the directory lines above it, never by basename alone. The
// root line "." and the "..." placeholder list nothing. A line that is not a
// tree line, a prefix that is not whole 4-wide steps and a line that skips a
// level are errors.
func parseTree(lines []string) ([]treeEntry, error) {
	var stack []string
	var out []treeEntry
	for _, line := range lines {
		line = strings.TrimRight(line, "\r\n")
		if strings.TrimSpace(line) == "." || strings.Trim(line, "│ \t") == "" {
			continue
		}
		runes := []rune(line)
		i := strings.IndexFunc(line, func(r rune) bool { return r == '├' || r == '└' })
		if i < 0 {
			return nil, fmt.Errorf("tree line %q has no connector", line)
		}
		i = len([]rune(line[:i]))
		if len(runes) < i+treeConnectorWidth || string(runes[i+1:i+treeConnectorWidth]) != "── " {
			return nil, fmt.Errorf("tree line %q has a malformed connector", line)
		}
		prefix := string(runes[:i])
		if i%treeConnectorWidth != 0 || strings.Trim(prefix, "│ ") != "" {
			return nil, fmt.Errorf("tree line %q is misaligned", line)
		}
		fields := strings.Fields(string(runes[i+treeConnectorWidth:]))
		if len(fields) == 0 {
			return nil, fmt.Errorf("tree line %q names nothing", line)
		}
		depth := i / treeConnectorWidth
		if depth > len(stack) {
			return nil, fmt.Errorf("tree line %q skips a level", line)
		}
		stack = stack[:depth]
		name := fields[0]
		if name == "..." {
			continue
		}
		isDir := strings.HasSuffix(name, "/")
		name = strings.TrimSuffix(name, "/")
		parts := append(append([]string{}, stack...), name)
		out = append(out, treeEntry{path: strings.Join(parts, "/"), dir: isDir})
		if isDir {
			stack = append(stack, name)
		}
	}
	return out, nil
}

// walkFiles calls fn with the path of every regular file under dir. A dir
// that does not exist holds no files.
func walkFiles(fsys fs.FS, dir string, fn func(p string)) error {
	return fs.WalkDir(fsys, dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if !d.IsDir() {
			fn(p)
		}
		return nil
	})
}

// requiredTreeFiles lists every file the Directory Structure tree must name:
// the non-test .go files under cmd/ and internal/, every file under
// web/templates and db/queries, web/embed.go, and the root Dockerfile* and
// Compose files (rootTreeFile).
func requiredTreeFiles(fsys fs.FS) ([]string, error) {
	req := []string{"web/embed.go"}
	for _, dir := range []string{"cmd", "internal"} {
		err := walkFiles(fsys, dir, func(p string) {
			if strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
				req = append(req, p)
			}
		})
		if err != nil {
			return nil, err
		}
	}
	for _, dir := range []string{"web/templates", "db/queries"} {
		if err := walkFiles(fsys, dir, func(p string) { req = append(req, p) }); err != nil {
			return nil, err
		}
	}
	root, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, err
	}
	for _, e := range root {
		if !e.IsDir() && rootTreeFile(e.Name()) {
			req = append(req, e.Name())
		}
	}
	sort.Strings(req)
	return req, nil
}

// rootTreeFile reports whether a file at the repo root must be in the tree:
// a Dockerfile* or a Compose file under either name Docker Compose reads,
// compose* or the legacy docker-compose*.
func rootTreeFile(name string) bool {
	for _, prefix := range []string{"Dockerfile", "compose", "docker-compose"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

// checkDirectoryTree reads the fenced trees directly under
// "## Directory Structure" in the rendered doc, and requires that every path
// they list exists in fsys (a directory where it ends in "/") and that every
// file requiredTreeFiles names is listed at its full path.
func checkDirectoryTree(doc string, fsys fs.FS) error {
	p := parse(doc)
	body, err := section(blocks(p), p.src, 2, "Directory Structure")
	if err != nil {
		return err
	}
	listed := map[string]bool{}
	for _, n := range body {
		f, ok := n.(*ast.FencedCodeBlock)
		if !ok {
			continue
		}
		var lines []string
		for i := 0; i < f.Lines().Len(); i++ {
			seg := f.Lines().At(i)
			lines = append(lines, string(seg.Value(p.src)))
		}
		entries, err := parseTree(lines)
		if err != nil {
			return err
		}
		for _, e := range entries {
			info, err := fs.Stat(fsys, e.path)
			if err != nil {
				return fmt.Errorf("tree lists %q, which does not exist: %w", e.path, err)
			}
			if info.IsDir() != e.dir {
				return fmt.Errorf("tree lists %q as a directory=%v, on disk directory=%v", e.path, e.dir, info.IsDir())
			}
			listed[e.path] = true
		}
	}
	if len(listed) == 0 {
		return fmt.Errorf("## Directory Structure holds no tree")
	}
	req, err := requiredTreeFiles(fsys)
	if err != nil {
		return err
	}
	var missing []string
	for _, f := range req {
		if !listed[f] {
			missing = append(missing, f)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("tree does not list: %s", strings.Join(missing, ", "))
	}
	return nil
}

const treeHeading = "# O\n\n## Directory Structure\n\n"

func treeDoc(tree string) string { return treeHeading + "```\n" + tree + "```\n" }

const goodTree = `.
├── cmd/
│   └── app/
│       └── main.go    # bootstrap
├── internal/
│   └── app/
│       └── svc.go
├── web/
│   ├── embed.go
│   └── templates/
│       ├── a.html
│       └── auth/
│           └── b.html
├── db/
│   ├── migrations/
│   │   └── ...
│   └── queries/
│       └── q.sql
├── Dockerfile
└── compose.dev.yaml
`

func treeFS(extra ...string) fs.FS {
	files := append([]string{
		"cmd/app/main.go", "cmd/app/main_test.go", "internal/app/svc.go", "internal/app/svc_test.go",
		"web/embed.go", "web/templates/a.html", "web/templates/auth/b.html", "db/queries/q.sql",
		"db/migrations/000001_x.up.sql", "Dockerfile", "compose.dev.yaml", "README.md",
	}, extra...)
	m := fstest.MapFS{}
	for _, f := range files {
		m[f] = &fstest.MapFile{Data: []byte("x")}
	}
	return m
}

// TestDirectoryTree runs the tree check over fixtures that must fail and
// over the real docs/01 against the real repo, which must pass.
func TestDirectoryTree(t *testing.T) {
	t.Parallel()

	sub := func(old, repl string) string {
		if !strings.Contains(goodTree, old) {
			t.Fatalf("fixture text %q not in goodTree", old)
		}
		return treeDoc(strings.Replace(goodTree, old, repl, 1))
	}
	if err := checkDirectoryTree(treeDoc(goodTree), treeFS()); err != nil {
		t.Errorf("good fixture rejected: %v", err)
	}

	bad := map[string]string{
		"file not listed":               sub("│       ├── a.html\n", ""),
		"template under dir not listed": sub("│           └── b.html\n", ""),
		"root compose not listed":       sub("└── compose.dev.yaml\n", "└── README.md\n"),
		"queries file not listed":       sub("│       └── q.sql\n", ""),
		"embed.go not listed":           sub("│   ├── embed.go\n", ""),
		"nonexistent file listed":       sub("│       └── svc.go\n", "│       ├── svc.go\n│       └── queries.sql.go\n"),
		"file under wrong directory":    sub("│       └── main.go    # bootstrap\n", "│       └── main.go\n│   └── svc.go\n"),
		"basename in wrong parent":      sub("│       └── svc.go\n", "│       └── main.go\n"),
		"directory listed as file":      sub("├── internal/\n", "├── internal\n"),
		"file listed as directory":      sub("├── Dockerfile\n", "├── Dockerfile/\n"),
		"level skipped":                 sub("│       └── svc.go\n", "│           └── svc.go\n"),
		"misaligned prefix":             sub("│       └── svc.go\n", "│      └── svc.go\n"),
		"not a tree line":               sub("│       └── svc.go\n", "svc.go\n"),
		"connector without name":        sub("│       └── svc.go\n", "│       └── \n"),
		"tree only in a comment":        treeHeading + "<!--\n```\n" + goodTree + "```\n-->\n",
		"tree in other section":         "# O\n\n## Other\n\n```\n" + goodTree + "```\n\n## Directory Structure\n\nSee above.\n",
		"empty fence":                   treeDoc(""),
		"fence of blank lines":          treeDoc("\n\n"),
		"only a root line":              treeDoc(".\n"),
		"tree only under a heading":     treeHeading + "### cmd/\n\n### internal/\n",
		"empty list item":               treeHeading + "-\n",
		"tree in indented block":        treeHeading + "    .\n    └── cmd/\n",
		"tree in html tag block":        treeHeading + "<pre>\n" + goodTree + "</pre>\n",
		"no heading":                    "# O\n\n```\n" + goodTree + "```\n",
		"heading in comment":            "# O\n\n<!--\n## Directory Structure\n-->\n```\n" + goodTree + "```\n",
		"duplicate section stale path":  treeDoc(goodTree) + "\n## Directory Structure\n\n```\n.\n└── internal/\n    └── db/\n        └── queries.sql.go\n```\n",
		"duplicate heading h3":          treeDoc(goodTree) + "\n### Directory Structure\n\nOld tree.\n",
	}
	for name, doc := range bad {
		if err := checkDirectoryTree(doc, treeFS()); err == nil {
			t.Errorf("%s: check passed, want failure", name)
		}
	}

	// Each root file the tree must name, added on disk but not to the tree.
	for _, f := range []string{"Dockerfile.dev", "compose.test.yml", "docker-compose.test.yml", "docker-compose.yaml"} {
		if err := checkDirectoryTree(treeDoc(goodTree), treeFS(f)); err == nil {
			t.Errorf("root %s not listed: check passed, want failure", f)
		}
	}
	// Root files outside those names need no tree entry.
	for _, f := range []string{"Makefile", "go.mod", ".dockerignore", "my-compose.yaml"} {
		if err := checkDirectoryTree(treeDoc(goodTree), treeFS(f)); err != nil {
			t.Errorf("root %s not listed: good fixture rejected: %v", f, err)
		}
	}

	real, err := os.ReadFile("01-system-overview.md")
	if err != nil {
		t.Fatal(err)
	}
	if err := checkDirectoryTree(string(real), os.DirFS("..")); err != nil {
		t.Errorf("01-system-overview.md: %v", err)
	}
}

// moduleOf reads the module path from go.mod in fsys.
func moduleOf(fsys fs.FS) (string, error) {
	b, err := fs.ReadFile(fsys, "go.mod")
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(b), "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[0] == "module" {
			return f[1], nil
		}
	}
	return "", errors.New("go.mod has no module line")
}

// goFile is one parsed Go source file and its path in the repository.
type goFile struct {
	path string
	ast  *goast.File
	fset *token.FileSet
}

// goFiles parses each non-test .go file directly in dir with mode.
func goFiles(fsys fs.FS, dir string, mode parser.Mode) ([]goFile, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	var out []goFile
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		p := path.Join(dir, name)
		src, err := fs.ReadFile(fsys, p)
		if err != nil {
			return nil, err
		}
		f, err := parser.ParseFile(fset, p, src, mode)
		if err != nil {
			return nil, err
		}
		out = append(out, goFile{path: p, ast: f, fset: fset})
	}
	return out, nil
}

// boundaryFacts are the facts of the code that "## Module Boundaries" in
// docs/01 states, each read from the Go source.
type boundaryFacts struct {
	importers        []string // dirs under cmd/ and internal/ (not internal/db) whose non-test files import internal/db, sorted
	storageImporters []string // dirs under cmd/ and internal/ whose non-test files import internal/storage, sorted
	layeringTest     bool     // internal/http/layering_test.go exists
	dbHandWritten    []string // non-test files of internal/db that are not sqlc output, sorted
	httpModels       []string // types internal/app/models.go declares that internal/http references, in source order
}

const (
	modelsFile   = "internal/app/models.go"
	layeringFile = "internal/http/layering_test.go"
)

// scanBoundaryFacts reads boundaryFacts from the repository in fsys. An
// import is matched by its path alone, so an alias, a blank or a dot import
// counts; a path in a comment or a string does not, nor does a test file.
// Reading no Go file at all is an error; finding no importer is not.
func scanBoundaryFacts(fsys fs.FS) (boundaryFacts, error) {
	var f boundaryFacts
	mod, err := moduleOf(fsys)
	if err != nil {
		return f, err
	}
	want := mod + "/internal/db"
	wantStorage := mod + "/internal/storage"
	read := 0
	for _, root := range []string{"cmd", "internal"} {
		err := fs.WalkDir(fsys, root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if p == root && errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if !d.IsDir() {
				return nil
			}
			if p == "internal/db" {
				return fs.SkipDir
			}
			files, err := goFiles(fsys, p, parser.ImportsOnly|parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			read += len(files)
			for _, file := range files {
				if importsPath(file.ast, want) {
					f.importers = append(f.importers, p)
					break
				}
			}
			for _, file := range files {
				if importsPath(file.ast, wantStorage) {
					f.storageImporters = append(f.storageImporters, p)
					break
				}
			}
			return nil
		})
		if err != nil {
			return f, err
		}
	}
	if read == 0 {
		return f, errors.New("the scan read no Go files under cmd/ and internal/")
	}
	sort.Strings(f.importers)
	sort.Strings(f.storageImporters)

	src, err := fs.ReadFile(fsys, modelsFile)
	if err != nil {
		return f, err
	}
	file, err := parser.ParseFile(token.NewFileSet(), modelsFile, src, parser.SkipObjectResolution)
	if err != nil {
		return f, err
	}
	var models []string
	for _, d := range file.Decls {
		g, ok := d.(*goast.GenDecl)
		if !ok || g.Tok != token.TYPE {
			continue
		}
		for _, s := range g.Specs {
			if ts := s.(*goast.TypeSpec); ts.Name.IsExported() {
				models = append(models, ts.Name.Name)
			}
		}
	}
	if len(models) == 0 {
		return f, fmt.Errorf("%s declares no exported type", modelsFile)
	}
	_, statErr := fs.Stat(fsys, layeringFile)
	f.layeringTest = statErr == nil
	if f.httpModels, err = scanHTTPModels(fsys, mod, models); err != nil {
		return f, err
	}
	if f.dbHandWritten, err = scanHandWritten(fsys); err != nil {
		return f, err
	}
	return f, nil
}

// importName returns the name file f refers to the package at want by: its
// alias, else the last element of the path. It is "" when f does not import
// want or imports it blank, and an error for a dot import, whose uses no
// selector shows.
func importName(f goFile, want string) (string, error) {
	for _, imp := range f.ast.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil || p != want {
			continue
		}
		if imp.Name == nil {
			return path.Base(want), nil
		}
		switch imp.Name.Name {
		case "_":
			return "", nil
		case ".":
			return "", fmt.Errorf("%s dot-imports %s: its uses cannot be resolved", f.path, want)
		}
		return imp.Name.Name, nil
	}
	return "", nil
}

// pkgSelector returns the selected name when e is pkg.Name and pkg is the
// file's import name (pkg != ""), not a local that shadows it: the parser
// resolves locals (Obj set) but never import names.
func pkgSelector(e goast.Node, pkg string) (string, bool) {
	s, ok := e.(*goast.SelectorExpr)
	if !ok || pkg == "" {
		return "", false
	}
	x, ok := s.X.(*goast.Ident)
	if !ok || x.Name != pkg || x.Obj != nil {
		return "", false
	}
	return s.Sel.Name, true
}

// scanHTTPModels returns, in the order of models, each model a non-test file
// under internal/http references as a selector on its own import name of
// internal/app (an alias counts; a local shadowing it does not).
func scanHTTPModels(fsys fs.FS, mod string, models []string) ([]string, error) {
	appPath := mod + "/internal/app"
	used := map[string]bool{}
	err := fs.WalkDir(fsys, "internal/http", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == "internal/http" && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if !d.IsDir() {
			return nil
		}
		files, err := goFiles(fsys, p, 0)
		if err != nil {
			return err
		}
		for _, f := range files {
			name, err := importName(f, appPath)
			if err != nil {
				return err
			}
			goast.Inspect(f.ast, func(n goast.Node) bool {
				if sel, ok := pkgSelector(n, name); ok {
					used[sel] = true
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, m := range models {
		if used[m] {
			out = append(out, m)
		}
	}
	return out, nil
}

// sqlcHeader is the first line sqlc writes to every file it generates.
const sqlcHeader = "Code generated by sqlc. DO NOT EDIT."

// scanHandWritten returns each non-test Go file of internal/db that does not
// open with sqlc's generated-code header. A package with no Go file is an
// error: the doc cannot call it generated.
func scanHandWritten(fsys fs.FS) ([]string, error) {
	files, err := goFiles(fsys, "internal/db", parser.ImportsOnly|parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, errors.New("internal/db holds no Go file")
	}
	var out []string
	for _, f := range files {
		c := f.ast.Comments
		if !goast.IsGenerated(f.ast) || len(c) == 0 || c[0].Pos() > f.ast.Package ||
			strings.TrimSpace(strings.SplitN(c[0].Text(), "\n", 2)[0]) != sqlcHeader {
			out = append(out, f.path)
		}
	}
	sort.Strings(out)
	return out, nil
}

// importsPath reports whether f has an import whose path is exactly want.
func importsPath(f *goast.File, want string) bool {
	for _, imp := range f.Imports {
		if p, err := strconv.Unquote(imp.Path.Value); err == nil && p == want {
			return true
		}
	}
	return false
}

// listOf joins names as "a", "a and b" or "a, b and c".
func listOf(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// canonicalBoundary returns the exact sentences "## Module Boundaries" must
// hold for f, each stating only what f read from the code: that internal/db
// is all sqlc output (an error naming any hand-written file); one sentence
// per importer of internal/db and of internal/storage; when no package under
// internal/http imports internal/db, the sentence citing the layering test
// that keeps it so (an error when that test is gone); and the models.go
// types internal/http references, when it references any. It states nothing
// about result types: no scan here derives them.
func canonicalBoundary(f boundaryFacts) ([]string, error) {
	if len(f.dbHandWritten) > 0 {
		return nil, fmt.Errorf("internal/db holds files sqlc did not generate (%s): the doc cannot call it sqlc output", strings.Join(f.dbHandWritten, ", "))
	}
	out := []string{"Repositories (`internal/db/`) are generated by sqlc: pure data access, no logic."}
	httpImports := false
	for _, d := range f.importers {
		out = append(out, "`"+d+"` imports `internal/db`.")
		if d == "internal/http" || strings.HasPrefix(d, "internal/http/") {
			httpImports = true
		}
	}
	for _, d := range f.storageImporters {
		out = append(out, "`"+d+"` imports `internal/storage`.")
	}
	if !httpImports {
		if !f.layeringTest {
			return nil, fmt.Errorf("%s is missing: the doc cannot cite it", layeringFile)
		}
		out = append(out, "No package under `internal/http` imports `internal/db`; `"+layeringFile+"` fails if one does.")
	}
	if len(f.httpModels) > 0 {
		names := make([]string, len(f.httpModels))
		for i, m := range f.httpModels {
			names[i] = "`app." + m + "`"
		}
		out = append(out, "`internal/http` uses the types "+listOf(names)+" that `"+modelsFile+"` defines.")
	}
	return out, nil
}

// boundaryUnit is one list item (without its nested lists) or one paragraph
// outside any list: the span of prose a reader takes as one statement. Its
// text is the visible text, whitespace-normalised, with code spans kept in
// backticks and autolinks kept as <url>, so all a reader sees is compared.
type boundaryUnit struct {
	text string
}

func unitOf(n ast.Node, src []byte) boundaryUnit {
	var b strings.Builder
	_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch t := c.(type) {
		case *ast.List:
			return ast.WalkSkipChildren, nil
		case *ast.CodeSpan:
			b.WriteString("`" + textOf(t, src) + "`")
			return ast.WalkSkipChildren, nil
		case *ast.AutoLink:
			b.WriteString("<" + string(t.URL(src)) + ">")
			return ast.WalkSkipChildren, nil
		case *ast.Text:
			b.Write(t.Value(src))
			if t.SoftLineBreak() || t.HardLineBreak() {
				b.WriteByte(' ')
			}
		case *ast.String:
			b.Write(t.Value)
		}
		return ast.WalkContinue, nil
	})
	return boundaryUnit{text: strings.Join(strings.Fields(b.String()), " ")}
}

func inListItem(n ast.Node) bool {
	for p := n.Parent(); p != nil; p = p.Parent() {
		if _, ok := p.(*ast.ListItem); ok {
			return true
		}
	}
	return false
}

// boundaryUnits returns each list item and each paragraph outside a list
// found in nodes. Every other node kind is judged by checkBoundaryNodes.
func boundaryUnits(nodes []ast.Node, src []byte) []boundaryUnit {
	var out []boundaryUnit
	for _, n := range nodes {
		_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
			if !entering {
				return ast.WalkContinue, nil
			}
			switch c.(type) {
			case *ast.Heading:
				return ast.WalkSkipChildren, nil
			case *ast.ListItem:
				out = append(out, unitOf(c, src))
			case *ast.Paragraph:
				if !inListItem(c) {
					out = append(out, unitOf(c, src))
				}
			}
			return ast.WalkContinue, nil
		})
	}
	return out
}

// boundaryAllowed is, with the canonicalBoundary sentences, the closed set of
// statements "## Module Boundaries" may hold, each as its rendered unit text.
// Each states a design intent no Go declaration owns; a fact about the code
// (an import, a file's origin, a model's use) is generated by
// canonicalBoundary from the code instead, never added here. A statement
// about the code that no scan derives (such as which types exported
// functions return) belongs in neither set. A new sentence
// in the section is added here together with its doc text: no test of
// wording decides whether a statement is allowed.
var boundaryAllowed = map[string]bool{
	"The codebase is organized around a strict layering rule:":                                       true,
	"Handlers are thin: parse input, call a service method, render output. No business logic.":       true,
	"Services (`internal/app/`) orchestrate: validate business rules and call repository functions.": true,
	"Blob storage (`internal/storage/`) holds the photo bytes, outside Postgres.":                    true,
	"Cross-cutting concerns live in middleware and are composed on the router.":                      true,
	"A validation rule (a bound, an enum or an allow-list) is defined once, in Go; templates, JS, tests and other layers read it from there or are checked against it by a test, never repeating it by hand.": true,
}

// boundaryDiagram is the content of the one code block the section may hold.
const boundaryDiagram = "HTTP Handlers  →  Service Layer (internal/app/)  →  Repository (internal/db/)  →  PostgreSQL"

// isHTMLComment reports whether s, trimmed, is exactly one HTML comment: it
// opens with <!-- and its first --> closes it at the very end.
func isHTMLComment(s string) bool {
	s = strings.TrimSpace(s)
	i := strings.Index(s, "-->")
	return strings.HasPrefix(s, "<!--") && i >= len("<!--") && i+len("-->") == len(s)
}

// onlyHTMLComments reports whether s is made of whole HTML comments and
// whitespace alone, so it renders nothing: removing every comment leaves no
// tag and no text. Goldmark keeps adjacent comments on one line in one HTML
// block, so a block may hold several. An unclosed comment is not whole.
func onlyHTMLComments(s string) bool {
	for s = strings.TrimSpace(s); s != ""; s = strings.TrimSpace(s) {
		i := strings.Index(s, "-->")
		if !strings.HasPrefix(s, "<!--") || i < len("<!--") {
			return false
		}
		s = s[i+len("-->"):]
	}
	return true
}

// rawHTMLText is the source of an HTML block (its closing line included) or
// of inline raw HTML; "" for any other node.
func rawHTMLText(n ast.Node, src []byte) string {
	switch t := n.(type) {
	case *ast.HTMLBlock:
		s := segmentsText(t.Lines(), src)
		if t.HasClosure() {
			s += string(t.ClosureLine.Value(src))
		}
		return s
	case *ast.RawHTML:
		return segmentsText(t.Segments, src)
	}
	return ""
}

func segmentsText(l *text.Segments, src []byte) string {
	var b strings.Builder
	for i := 0; i < l.Len(); i++ {
		seg := l.At(i)
		b.Write(seg.Value(src))
	}
	return b.String()
}

// checkBoundaryNodes decides every node of the section by its kind alone.
// Prose lives only in list items and paragraphs (judged as units); the one
// code block is the diagram; HTML is allowed only as one whole comment. Any
// other kind (a heading, a block quote, a thematic break, ...) fails.
func checkBoundaryNodes(nodes []ast.Node, src []byte) error {
	var bad error
	for _, n := range nodes {
		_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
			if !entering {
				return ast.WalkContinue, nil
			}
			switch t := c.(type) {
			case *ast.Paragraph, *ast.TextBlock, *ast.List, *ast.ListItem, *ast.Text, *ast.String,
				*ast.Emphasis, *ast.Link, *ast.AutoLink:
				return ast.WalkContinue, nil
			case *ast.CodeSpan:
				return ast.WalkSkipChildren, nil
			case *ast.FencedCodeBlock, *ast.CodeBlock:
				got := strings.TrimRight(segmentsText(t.Lines(), src), "\n")
				if got == boundaryDiagram {
					return ast.WalkSkipChildren, nil
				}
				bad = fmt.Errorf("## Module Boundaries holds a %s other than the layer diagram: %q", c.Kind(), got)
			case *ast.HTMLBlock, *ast.RawHTML:
				s := rawHTMLText(c, src)
				if isHTMLComment(s) {
					return ast.WalkSkipChildren, nil
				}
				bad = fmt.Errorf("## Module Boundaries holds %s that is not one HTML comment (only comments are allowed): %q", c.Kind(), strings.TrimSpace(s))
			default:
				bad = fmt.Errorf("## Module Boundaries holds a %s: only list items, paragraphs, the layer diagram and HTML comments are allowed", c.Kind())
			}
			return ast.WalkStop, nil
		})
		if bad != nil {
			return bad
		}
	}
	return nil
}

// checkModuleBoundaries requires "## Module Boundaries" to be a closed set:
// every node passes checkBoundaryNodes, every unit is a canonicalBoundary
// sentence for f or a boundaryAllowed sentence, and every canonical sentence
// is present.
func checkModuleBoundaries(doc string, f boundaryFacts) error {
	p := parse(doc)
	body, err := section(blocks(p), p.src, 2, "Module Boundaries")
	if err != nil {
		return err
	}
	units := boundaryUnits(body, p.src)
	if len(units) == 0 {
		return errors.New("## Module Boundaries holds no list item or paragraph")
	}
	if err := checkBoundaryNodes(body, p.src); err != nil {
		return err
	}
	canonical, err := canonicalBoundary(f)
	if err != nil {
		return err
	}
	want := map[string]bool{}
	for _, s := range canonical {
		want[s] = true
	}
	seen := map[string]bool{}
	for _, u := range units {
		switch {
		case want[u.text]:
			seen[u.text] = true
		case boundaryAllowed[u.text]:
		default:
			return fmt.Errorf("## Module Boundaries holds a statement that is neither generated from the code nor allowed: %q (if it belongs, add it to boundaryAllowed in docs/docs_test.go)", u.text)
		}
	}
	for _, s := range canonical {
		if !seen[s] {
			return fmt.Errorf("## Module Boundaries lacks the sentence %q", s)
		}
	}
	return nil
}

var boundaryFixtureFacts = boundaryFacts{
	importers:        []string{"cmd/app", "internal/app"},
	storageImporters: []string{"internal/app"},
	httpModels:       []string{"User", "Photo", "Session"},
	layeringTest:     true,
}

const (
	bIntro    = "The codebase is organized around a strict layering rule:\n"
	bDiagram  = "```\n" + boundaryDiagram + "\n```\n"
	bHandlers = "- **Handlers** are thin: parse input, call a service method, render output. No business logic.\n"
	bRepos    = "- **Repositories** (`internal/db/`) are generated by sqlc: pure data access, no logic.\n"
	bCmd      = "- `cmd/app` imports `internal/db`.\n"
	bApp      = "- `internal/app` imports `internal/db`.\n"
	bStore    = "- `internal/app` imports `internal/storage`.\n"
	bHTTP     = "- No package under `internal/http` imports `internal/db`; `internal/http/layering_test.go` fails if one does.\n"
	bModels   = "- `internal/http` uses the types `app.User`, `app.Photo` and `app.Session` that `internal/app/models.go` defines.\n"
	bCross    = "Cross-cutting concerns live in middleware and are composed on the router.\n"
)

const goodBoundaries = "# O\n\n## Module Boundaries\n\n" + bIntro + "\n" + bDiagram + "\n" +
	bHandlers + bRepos + bCmd + bApp + bStore + bHTTP + bModels + "\n" + bCross + "\n## Next\n\nText.\n"

// hasKind reports whether doc parses to at least one node of kind k.
func hasKind(doc string, k ast.NodeKind) bool {
	p := parse(doc)
	found := false
	_ = ast.Walk(p.doc, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering && c.Kind() == k {
			found = true
			return ast.WalkStop, nil
		}
		return ast.WalkContinue, nil
	})
	return found
}

func TestModuleBoundaries(t *testing.T) {
	t.Parallel()

	sub := func(old, repl string) string {
		if !strings.Contains(goodBoundaries, old) {
			t.Fatalf("fixture text %q not in goodBoundaries", old)
		}
		return strings.Replace(goodBoundaries, old, repl, 1)
	}
	appendRule := func(rule string) string { return sub(bModels, bModels+rule) }
	afterCross := func(block string) string { return sub(bCross, bCross+"\n"+block) }
	para := func(item string) string { return strings.TrimPrefix(item, "- ") }
	reposPlus := func(tail string) string { return sub(bRepos, strings.TrimSuffix(bRepos, "\n")+tail+"\n") }

	good := map[string]string{
		"list items":           goodBoundaries,
		"paragraphs":           sub(bCmd+bApp, "\n"+para(bCmd)+"\n"+para(bApp)+"\n"),
		"wrapped across lines": sub(bHTTP, "- No package under `internal/http` imports\n  `internal/db`; `internal/http/layering_test.go`\n  fails if one does.\n"),
		"reordered":            sub(bHandlers+bRepos+bCmd, bCmd+bRepos+bHandlers),
		"comment block":        sub(bRepos, bRepos+"\n<!-- a note -->\n\n"),
		"multi-line comment":   sub(bRepos, bRepos+"\n<!--\na note\nover lines\n-->\n\n"),
		"inline comment":       reposPlus(" <!-- note -->"),
	}
	for name, doc := range good {
		if err := checkModuleBoundaries(doc, boundaryFixtureFacts); err != nil {
			t.Errorf("%s: good fixture rejected: %v", name, err)
		}
	}

	bad := map[string]string{
		// The old rule, in any wording, beside the correct sentences.
		"old bullet kept":       appendRule("- **Domain types** flow upward; database types stay in `internal/db/`.\n"),
		"rule must always stay": appendRule("- Database types must always stay in `internal/db/`.\n"),
		"rule remain confined":  appendRule("- sqlc types remain confined to `internal/db`.\n"),
		"rule as paragraph":     afterCross("DB types belong to `internal/db` alone.\n"),
		"rule naming a type":    appendRule("- A `db.User` never leaves the repository.\n"),
		"rule no keyword":       appendRule("- Generated database model types must stay in internal/db.\n"),
		"rule no keyword para":  afterCross("Generated database model types must stay in internal/db.\n"),
		"instead of":            appendRule("- `internal/http/handlers` uses an app-defined user type instead of `db.User`.\n"),
		"denial":                appendRule("- `internal/app` does not import `internal/db`.\n"),
		"unrelated sentence":    appendRule("- Services are fast.\n"),
		"types elsewhere":       appendRule("- Domain types stay in `internal/app/`.\n"),
		// Generated and allowed sentences edited or missing.
		"one word changed":         sub(bApp, "- `internal/app` avoids `internal/db`.\n"),
		"canonical plus a clause":  sub(bApp, "- `internal/app` imports `internal/db`. Not really.\n"),
		"allowed sentence edited":  sub(bRepos, "- **Repositories** (`internal/db/`) are generated by sqlc and hold every type.\n"),
		"package without span":     sub(bApp, "- internal/app imports `internal/db`.\n"),
		"missing importer":         sub(bApp, ""),
		"missing http sentence":    sub(bHTTP, ""),
		"missing models sentence":  sub(bModels, ""),
		"models list short":        sub(bModels, "- `internal/http` uses the types `app.User` and `app.Photo` that `internal/app/models.go` defines.\n"),
		"missing storage sentence": sub(bStore, ""),
		"old services sentence":    appendRule("- No exported service method returns an sqlc row type.\n"),
		// A statement about result types no scan derives, in any wording.
		"return-type sentence":   appendRule("- No exported func or method in `internal/app` returns a type from `internal/db`.\n"),
		"return-type paraphrase": appendRule("- No exported app method returns a database type.\n"),
		"return-type paragraph":  afterCross("Exported functions in `internal/app` never hand back a `db.Photo`.\n"),
		"return-type always":     appendRule("- Services must always return app types, never sqlc rows.\n"),
		"return-type interface":  appendRule("- No exported interface in `internal/app` exposes a `db` row.\n"),
		"old models sentence":    sub(bModels, "- `internal/app/models.go` defines the types `app.User`, `app.Photo` and `app.Session`; the HTTP layer uses them instead of the sqlc row types.\n"),
		// A second section of the same name, at any level, beside a correct one.
		"duplicate section":         goodBoundaries + "\n## Module Boundaries\n\n- Database types stay in `internal/db/`.\n",
		"duplicate section h3":      sub(bCross, bCross+"\n### Module Boundaries\n\n- Database types stay in `internal/db/`.\n"),
		"duplicate section first":   "# O\n\n## Module Boundaries\n\n- Database types stay in `internal/db/`.\n\n" + strings.TrimPrefix(goodBoundaries, "# O\n\n"),
		"duplicate heading in item": sub(bCross, bCross+"\n- ## Module Boundaries\n"),
		"autolink in allowed":       reposPlus(" <https://example.com/db-types-stay-in-db>"),
		// Statements hidden, misplaced or in another node kind.
		"only in a comment":    sub(bApp, "<!-- "+strings.TrimSpace(bApp)+" -->\n"),
		"only in a fence":      sub(bApp, "```\n"+bApp+"```\n"),
		"only under a heading": sub(bApp, "### "+para(bApp)),
		"in another section":   sub(bApp, "") + "\n## Other\n\n" + bApp,
		"empty list item":      sub(bApp, bApp+"-\n"),
		"no section":           "# O\n\n## Other\n\n" + bCmd + bApp + bHTTP + bModels,
		"empty section":        "# O\n\n## Module Boundaries\n\n## Next\n\nText.\n",
		"heading in comment":   "# O\n\n<!--\n## Module Boundaries\n-->\n" + bCmd + bApp + bHTTP + bModels,
		"rule heading":         afterCross("### Database types stay in internal/db\n"),
		"second fence":         afterCross("```\nDatabase types stay in internal/db.\n```\n"),
		"indented code":        afterCross("    Database types stay in internal/db.\n"),
		"block quote":          afterCross("> Database types stay in internal/db.\n"),
		"table":                afterCross("| Types | Live in |\n|---|---|\n| db | internal/db |\n"),
		"thematic break":       afterCross("---\n"),
		"quote in item":        sub(bRepos, bRepos+"  > Database types stay in internal/db.\n"),
		"fence in item":        sub(bRepos, bRepos+"\n  ```\n  Database types stay in internal/db.\n  ```\n"),
		"diagram edited":       sub(bDiagram, "```\nHTTP Handlers  →  Repository (internal/db/)\n```\n"),
		"html p block":         afterCross("<p>Generated database model types must stay in internal/db.</p>\n"),
		"html div one line":    afterCross("<div>Database types stay in internal/db.</div>\n"),
		"html div multi-line":  afterCross("<div>\nDatabase types stay in internal/db.\n</div>\n"),
		"comment then text":    afterCross("<!-- note --> Database types stay in internal/db.\n"),
		"two comments":         afterCross("<!-- a --> <!-- b -->\n"),
		"html block in item":   sub(bRepos, bRepos+"\n  <div>Database types stay in internal/db.</div>\n"),
		"inline b tag":         sub(bApp, "- `internal/app` <b>imports</b> `internal/db`.\n"),
		"inline span tag":      sub(bApp, "- <span>`internal/app` imports `internal/db`.</span>\n"),
		"inline br tag":        reposPlus("<br>"),
		"inline img tag":       reposPlus(` <img src="x.png" alt="db types stay in db">`),
	}
	for name, doc := range bad {
		if err := checkModuleBoundaries(doc, boundaryFixtureFacts); err == nil {
			t.Errorf("%s: check passed, want failure", name)
		}
	}

	// Each node-kind fixture parses to a real node of that kind, so it
	// reaches the node pass and not only the closed set of units.
	kinds := map[string]ast.NodeKind{
		"html p block": ast.KindHTMLBlock, "html div one line": ast.KindHTMLBlock,
		"html div multi-line": ast.KindHTMLBlock, "comment then text": ast.KindHTMLBlock,
		"two comments": ast.KindHTMLBlock, "html block in item": ast.KindHTMLBlock,
		"inline b tag": ast.KindRawHTML, "inline span tag": ast.KindRawHTML,
		"inline br tag": ast.KindRawHTML, "inline img tag": ast.KindRawHTML,
		"autolink in allowed": ast.KindAutoLink, "block quote": ast.KindBlockquote,
		"quote in item": ast.KindBlockquote, "indented code": ast.KindCodeBlock,
		"fence in item": ast.KindFencedCodeBlock, "thematic break": ast.KindThematicBreak,
		"rule heading": ast.KindHeading,
	}
	for name, k := range kinds {
		if !hasKind(bad[name], k) {
			t.Errorf("%s: fixture holds no %s node", name, k)
		}
	}

	// The http sentence is false once a package under internal/http imports
	// internal/db; that package's own sentence replaces it.
	httpImports := boundaryFixtureFacts
	httpImports.importers = []string{"cmd/app", "internal/app", "internal/http/handlers"}
	if err := checkModuleBoundaries(goodBoundaries, httpImports); err == nil {
		t.Error("http importer: check passed, want failure")
	}
	if err := checkModuleBoundaries(sub(bHTTP, "- `internal/http/handlers` imports `internal/db`.\n"), httpImports); err != nil {
		t.Errorf("http importer named: good fixture rejected: %v", err)
	}
	noLayering := boundaryFixtureFacts
	noLayering.layeringTest = false
	if err := checkModuleBoundaries(goodBoundaries, noLayering); err == nil {
		t.Error("layering test missing: check passed, want failure")
	}

	real, err := os.ReadFile("01-system-overview.md")
	if err != nil {
		t.Fatal(err)
	}
	facts, err := scanBoundaryFacts(os.DirFS(".."))
	if err != nil {
		t.Fatal(err)
	}
	if err := checkModuleBoundaries(string(real), facts); err != nil {
		t.Errorf("01-system-overview.md: %v", err)
	}
}

func TestScanBoundaryFacts(t *testing.T) {
	t.Parallel()

	file := func(imports, body string) *fstest.MapFile {
		return &fstest.MapFile{Data: []byte("package p\n\nimport (\n" + imports + ")\n\n" + body + "\n")}
	}
	const (
		goMod  = "// c\nmodule example.com/m\n\ngo 1.27\n"
		dbPath = "\t\"example.com/m/internal/db\"\n"
		models = "package app\n\nimport (\n" + dbPath + ")\n\ntype User struct{}\n\ntype Photo struct{}\n\ntype row struct{}\n\ntype (\n\tSession struct{}\n)\n\nfunc New() {}\n\nvar _ db.User\n"
	)
	fsys := fstest.MapFS{
		"go.mod":                         {Data: []byte(goMod)},
		"internal/db/x.go":               {Data: []byte("package db\n\ntype User struct{}\n")},
		"internal/db/sub/y.go":           file(dbPath, "var _ db.User"),
		modelsFile:                       {Data: []byte(models)},
		"cmd/app/main.go":                file("\tstore \"example.com/m/internal/db\"\n", "var _ store.User"),
		"internal/blank/b.go":            file("\t_ \"example.com/m/internal/db\"\n", ""),
		"internal/dot/d.go":              file("\t. \"example.com/m/internal/db\"\n", "var _ User"),
		"internal/testonly/t.go":         file("\t\"fmt\"\n", "var _ = fmt.Sprint"),
		"internal/testonly/t_test.go":    file(dbPath, "var _ db.User"),
		"internal/comment/c.go":          {Data: []byte("package p\n\n// import \"example.com/m/internal/db\"\nvar s = \"example.com/m/internal/db\"\n")},
		"internal/near/n.go":             file("\t\"example.com/m/internal/dbx\"\n\t\"other.com/x/internal/db\"\n", "var _ dbx.User\nvar _ db.User"),
		"internal/http/router.go":        file("\t\"fmt\"\n", "var _ = fmt.Sprint"),
		layeringFile:                     file(dbPath, "var _ db.User"),
		"internal/http/handlers/h.go":    file("\t\"example.com/m/internal/app\"\n", "var _ app.User"),
		"internal/http/handlers/h.md":    {Data: []byte("# not go\n")},
		"internal/deep/a/b/c/deeper.go":  file(dbPath, "var _ db.User"),
		"internal/http/middleware/m.go":  file("\t\"net/http\"\n", "var _ http.Handler"),
		"internal/http/middleware/m2.go": file("\t\"example.com/m/internal/app\"\n", "var _ app.User"),
	}
	got, err := scanBoundaryFacts(fsys)
	if err != nil {
		t.Fatal(err)
	}
	want := boundaryFacts{
		importers:     []string{"cmd/app", "internal/app", "internal/blank", "internal/deep/a/b/c", "internal/dot"},
		layeringTest:  true,
		dbHandWritten: []string{"internal/db/x.go"},
		httpModels:    []string{"User"},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("scanBoundaryFacts = %v, want %v", got, want)
	}

	// Models referenced from internal/http through an import alias count; a
	// local type shadowing the import name does not. A file of internal/db
	// without sqlc's header is hand-written.
	const sqlcDB = "// Code generated by sqlc. DO NOT EDIT.\n\npackage db\n\ntype User struct{}\n"
	rows := fstest.MapFS{
		"go.mod":              {Data: []byte(goMod)},
		"internal/db/db.go":   {Data: []byte(sqlcDB)},
		modelsFile:            {Data: []byte("package app\n\ntype User struct{}\n\ntype Photo struct{}\n")},
		"internal/http/h.go":  file("\tcore \"example.com/m/internal/app\"\n", "var _ core.Photo"),
		"internal/http/l.go":  file("\t\"fmt\"\n", "type app struct{ User int }\n\nvar _ = fmt.Sprint(app{}.User)"),
		"internal/db/hand.go": {Data: []byte("package db\n\nfunc X() {}\n")},
	}
	gotRows, err := scanBoundaryFacts(rows)
	if err != nil {
		t.Fatal(err)
	}
	if w := "[Photo]"; fmt.Sprint(gotRows.httpModels) != w {
		t.Errorf("httpModels = %v, want %s (User is declared but never referenced from internal/http)", gotRows.httpModels, w)
	}
	if w := "[internal/db/hand.go]"; fmt.Sprint(gotRows.dbHandWritten) != w {
		t.Errorf("dbHandWritten = %v, want %s", gotRows.dbHandWritten, w)
	}

	// No importer at all is a fact, not an error.
	none := fstest.MapFS{
		"go.mod":            {Data: []byte(goMod)},
		"internal/db/db.go": {Data: []byte(sqlcDB)},
		modelsFile:          {Data: []byte("package app\n\ntype User struct{}\n")},
		"cmd/app/main.go":   file("\t\"fmt\"\n", "var _ = fmt.Sprint"),
	}
	if f, err := scanBoundaryFacts(none); err != nil || len(f.importers) != 0 || f.layeringTest {
		t.Errorf("no importer: got %v, %v; want no importers, no layering test, no error", f, err)
	}

	// Each error case asserts its own message, so it fails on its own path.
	errCases := map[string]struct {
		fsys fstest.MapFS
		want string
	}{
		"zero go files": {fstest.MapFS{
			"go.mod":             {Data: []byte(goMod)},
			"cmd/README.md":      {Data: []byte("x")},
			"internal/README.md": {Data: []byte("x")},
			modelsFile + ".txt":  {Data: []byte("x")},
		}, "the scan read no Go files"},
		"no go.mod": {fstest.MapFS{
			modelsFile: {Data: []byte(models)},
		}, "go.mod"},
		"no models.go": {fstest.MapFS{
			"go.mod":          {Data: []byte(goMod)},
			"cmd/app/main.go": file(dbPath, "var _ db.User"),
		}, "models.go"},
		"models.go without exported type": {fstest.MapFS{
			"go.mod":   {Data: []byte(goMod)},
			modelsFile: {Data: []byte("package app\n\ntype row struct{}\n\nfunc New() {}\n")},
		}, "declares no exported type"},
	}
	for name, c := range errCases {
		_, err := scanBoundaryFacts(c.fsys)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want one containing %q", name, err, c.want)
		}
	}

	// canonicalBoundary needs the layering test only when it generates the
	// http sentence; an http importer gets its own sentence instead.
	if _, err := canonicalBoundary(boundaryFacts{importers: []string{"internal/app"}}); err == nil {
		t.Error("layering test missing, http sentence generated: want error")
	}
	s, err := canonicalBoundary(boundaryFacts{importers: []string{"internal/http/handlers"}, httpModels: []string{"User"}})
	if err != nil {
		t.Fatalf("http importer without layering test: %v", err)
	}
	wantS := []string{
		"Repositories (`internal/db/`) are generated by sqlc: pure data access, no logic.",
		"`internal/http/handlers` imports `internal/db`.",
		"`internal/http` uses the types `app.User` that `internal/app/models.go` defines.",
	}
	if strings.Join(s, "\n") != strings.Join(wantS, "\n") {
		t.Errorf("canonicalBoundary = %q, want %q", s, wantS)
	}
	// A fact that makes a doc sentence false is an error naming its cause.
	for name, f := range map[string]boundaryFacts{
		"hand-written": {layeringTest: true, dbHandWritten: []string{"internal/db/x.go"}},
	} {
		if _, err := canonicalBoundary(f); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	// No model referenced from internal/http: no models sentence is claimed.
	s, err = canonicalBoundary(boundaryFacts{layeringTest: true})
	if err != nil || strings.Contains(strings.Join(s, "\n"), "`internal/http` uses") {
		t.Errorf("no http models: got %q, %v; want no models sentence", s, err)
	}
	// The real doc fails once the code drifts from it: here, internal/http
	// stops referencing app.Session, so the generated models sentence changes.
	real, err := os.ReadFile("01-system-overview.md")
	if err != nil {
		t.Fatal(err)
	}
	if err := checkModuleBoundaries(string(real), boundaryFacts{layeringTest: true, importers: []string{"cmd/app", "internal/app"},
		storageImporters: []string{"cmd/app", "internal/app"}, httpModels: []string{"User", "Photo"}}); err == nil {
		t.Error("real doc with a model dropped: check passed, want failure")
	}
}

// fencesOf returns the fenced code blocks that are direct blocks of nodes. A
// fence inside an HTML comment is not a node, so it is never returned.
func fencesOf(nodes []ast.Node) []*ast.FencedCodeBlock {
	var out []*ast.FencedCodeBlock
	for _, n := range nodes {
		if f, ok := n.(*ast.FencedCodeBlock); ok {
			out = append(out, f)
		}
	}
	return out
}

// fenceLines returns the lines of a fenced block, without line endings.
func fenceLines(f *ast.FencedCodeBlock, src []byte) []string {
	var lines []string
	for i := 0; i < f.Lines().Len(); i++ {
		seg := f.Lines().At(i)
		lines = append(lines, strings.TrimRight(string(seg.Value(src)), "\r\n"))
	}
	return lines
}

// walkFences returns every fenced block anywhere under root.
func walkFences(root ast.Node) []*ast.FencedCodeBlock {
	var out []*ast.FencedCodeBlock
	_ = ast.Walk(root, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if f, ok := c.(*ast.FencedCodeBlock); ok && entering {
			out = append(out, f)
		}
		return ast.WalkContinue, nil
	})
	return out
}

// codeSpans returns the text of every code span under root, headings
// included. Text in a fence or an HTML comment is not a code span.
func codeSpans(root ast.Node, src []byte) []string {
	var out []string
	_ = ast.Walk(root, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if s, ok := c.(*ast.CodeSpan); ok && entering {
			out = append(out, textOf(s, src))
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	return out
}

// renderedText is everything a reader sees as text: inline text (code spans,
// headings and autolinks included) and the lines of code blocks. Inline nodes join as rendered (test**containers** reads
// "testcontainers"); every block starts on a new line. Raw HTML made only of
// comments (one or several) shows nothing and is skipped; any other raw HTML (a <details>/<summary> block, an
// inline tag) may show text the guard cannot reliably extract, so it is an
// error rather than silently skipped.
func renderedText(root ast.Node, src []byte) (string, error) {
	var b strings.Builder
	var bad error
	_ = ast.Walk(root, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		if c.Type() == ast.TypeBlock {
			b.WriteByte('\n')
		}
		switch t := c.(type) {
		case *ast.HTMLBlock, *ast.RawHTML:
			if s := rawHTMLText(c, src); !onlyHTMLComments(s) {
				bad = fmt.Errorf("holds raw HTML the guard cannot inspect (only HTML comments are allowed): %q", strings.TrimSpace(s))
				return ast.WalkStop, nil
			}
			return ast.WalkSkipChildren, nil
		case *ast.CodeBlock, *ast.FencedCodeBlock:
			b.WriteString(segmentsText(t.Lines(), src))
			b.WriteByte('\n')
		case *ast.Text:
			b.Write(t.Value(src))
			if t.SoftLineBreak() || t.HardLineBreak() {
				b.WriteByte('\n')
			}
		case *ast.AutoLink:
			b.Write(t.Label(src))
		case *ast.String:
			b.Write(t.Value)
		}
		return ast.WalkContinue, nil
	})
	if bad != nil {
		return "", bad
	}
	return b.String(), nil
}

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

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// ── Claim 2.1: docs/02 lists exactly the migrations on disk ──────────────

// checkMigrations requires the fenced block(s) under "## Migration Strategy"
// to list, one per line, exactly the .sql files in db/migrations of fsys:
// none missing, none that do not exist, none twice.
func checkMigrations(doc string, fsys fs.FS) error {
	entries, err := fs.ReadDir(fsys, "db/migrations")
	if err != nil {
		return err
	}
	onDisk := map[string]bool{}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			onDisk[e.Name()] = true
		}
	}
	if len(onDisk) == 0 {
		return fmt.Errorf("db/migrations holds no .sql files")
	}
	p := parse(doc)
	body, err := section(blocks(p), p.src, 2, "Migration Strategy")
	if err != nil {
		return err
	}
	listed := map[string]int{}
	for _, f := range fencesOf(body) {
		for _, line := range fenceLines(f, p.src) {
			line = strings.TrimSpace(line)
			if line != "" && line != "db/migrations/" {
				listed[line]++
			}
		}
	}
	var problems []string
	for _, name := range sortedKeys(onDisk) {
		if listed[name] == 0 {
			problems = append(problems, "missing "+name)
		}
	}
	for _, name := range sortedKeys(listed) {
		switch {
		case !onDisk[name]:
			problems = append(problems, name+" is not in db/migrations")
		case listed[name] > 1:
			problems = append(problems, name+" is listed twice")
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("## Migration Strategy: %s", strings.Join(problems, "; "))
	}
	return nil
}

// ── Claim 2.2: docs/02 shows the real db/sqlc.yaml ───────────────────────

// normalizeYAML ignores trailing whitespace and trailing blank lines only;
// indentation is kept so a nesting drift fails.
func normalizeYAML(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t")
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return strings.Join(lines, "\n")
}

// checkSqlcConfig requires exactly one yaml fence under "## sqlc
// Configuration" and that it equals the real sqlc.yaml.
func checkSqlcConfig(doc, sqlcYAML string) error {
	p := parse(doc)
	body, err := section(blocks(p), p.src, 2, "sqlc Configuration")
	if err != nil {
		return err
	}
	var yamls []*ast.FencedCodeBlock
	for _, f := range fencesOf(body) {
		if string(f.Language(p.src)) == "yaml" {
			yamls = append(yamls, f)
		}
	}
	if len(yamls) != 1 {
		return fmt.Errorf("## sqlc Configuration holds %d yaml fences; want exactly 1", len(yamls))
	}
	got := normalizeYAML(strings.Join(fenceLines(yamls[0], p.src), "\n"))
	if want := normalizeYAML(sqlcYAML); got != want {
		return fmt.Errorf("## sqlc Configuration yaml differs from db/sqlc.yaml:\n--- doc\n%s\n--- file\n%s", got, want)
	}
	return nil
}

// ── Claim 2.3: no code span or link names a repo path that is gone ───────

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

// linkPathOf returns the repo path a relative link destination names, from
// the directory dir of the document that holds it.
func linkPathOf(dir, dest string) (string, bool) {
	if i := strings.IndexAny(dest, "#?"); i >= 0 {
		dest = dest[:i]
	}
	if dest == "" || strings.HasPrefix(dest, "/") || strings.Contains(dest, ":") {
		return "", false
	}
	return path.Join(dir, dest), true
}

// checkRepoPaths requires every code span and relative link of the rendered
// doc (which lives in dir, relative to the repo root fsys) to exist if it
// names a repo path. Raw HTML other than a comment fails: a path in it could
// not be checked.
func checkRepoPaths(doc, dir string, fsys fs.FS) error {
	p := parse(doc)
	if _, err := renderedText(p.doc, p.src); err != nil {
		return err
	}
	var missing []string
	need := func(rel string) {
		if _, err := fs.Stat(fsys, rel); err != nil {
			missing = append(missing, rel)
		}
	}
	for _, s := range codeSpans(p.doc, p.src) {
		if rel, ok := repoPathOf(s); ok {
			need(rel)
		}
	}
	_ = ast.Walk(p.doc, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if l, ok := c.(*ast.Link); ok && entering {
			if rel, ok := linkPathOf(dir, string(l.Destination)); ok {
				need(rel)
			}
		}
		return ast.WalkContinue, nil
	})
	if len(missing) > 0 {
		sort.Strings(missing)
		return fmt.Errorf("names paths that do not exist: %s", strings.Join(missing, ", "))
	}
	return nil
}

// ── Claims 2.4 and 2.5: build commands, images and entrypoint ────────────

var (
	makeVarLine    = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)\s*[:?]?=\s*(.*?)\s*$`)
	makeTargetLine = regexp.MustCompile(`^([A-Za-z0-9_.-]+):(\s|$)`)
	goBuildOut     = regexp.MustCompile(`\bgo build\b[^\n]*?\s-o(?:=|\s+)(\S+)`)
	goBuildWord    = regexp.MustCompile(`\bgo\s+build\b`)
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

// ── Claim 2.6: no testcontainers the module does not require ─────────────

// requiredModules returns the module paths go.mod requires.
func requiredModules(gomod string) []string {
	var mods []string
	for _, line := range strings.Split(gomod, "\n") {
		fs := strings.Fields(strings.TrimPrefix(strings.TrimSpace(line), "require "))
		if len(fs) >= 2 && strings.Contains(fs[0], "/") && strings.HasPrefix(fs[1], "v") {
			mods = append(mods, fs[0])
		}
	}
	return mods
}

// checkNoPhantomTestInfra fails when the rendered text names a
// testcontainers module (any token holding "testcontainers") that go.mod
// does not require. A token names a module only by its whole path or a whole
// trailing part of it (testcontainers-go, testcontainers-go/modules/postgres):
// each add-on module is versioned separately, so requiring the core module
// does not cover naming an add-on. The bare project name is covered by any
// required testcontainers module.
func checkNoPhantomTestInfra(doc, gomod string) error {
	p := parse(doc)
	mods := requiredModules(gomod)
	shown, err := renderedText(p.doc, p.src)
	if err != nil {
		return err
	}
	for _, tok := range strings.Fields(shown) {
		if !strings.Contains(strings.ToLower(tok), "testcontainers") {
			continue
		}
		tok = strings.Trim(tok, "`.,;:()\"'<>")
		if !namesRequiredModule(tok, mods) {
			return fmt.Errorf("names %q, which go.mod does not require", tok)
		}
	}
	return nil
}

// namesRequiredModule reports whether tok is a required module's path, a
// whole trailing part of one, or the bare project name with a testcontainers
// module required.
func namesRequiredModule(tok string, mods []string) bool {
	for _, m := range mods {
		if tok == m || strings.HasSuffix(m, "/"+tok) {
			return true
		}
		if strings.EqualFold(tok, "testcontainers") && strings.HasPrefix(m, "github.com/testcontainers/") {
			return true
		}
	}
	return false
}

// ── Tests for claims 2.1-2.6 ─────────────────────────────────────────────

func readRepo(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// revert returns doc with the one occurrence of old replaced, failing the
// test when old is not in doc (so a doc edit cannot silently void a case).
func revert(t *testing.T, doc, old, repl string) string {
	t.Helper()
	if strings.Count(doc, old) != 1 {
		t.Fatalf("want exactly one %q in the doc, found %d", old, strings.Count(doc, old))
	}
	return strings.Replace(doc, old, repl, 1)
}

func migrationFS(names ...string) fs.FS {
	m := fstest.MapFS{}
	for _, n := range names {
		m["db/migrations/"+n] = &fstest.MapFile{Data: []byte("x")}
	}
	return m
}

func TestMigrations(t *testing.T) {
	t.Parallel()

	const head = "# D\n\n## Migration Strategy\n\n"
	doc := func(body string) string { return head + body }
	fence := "```\ndb/migrations/\n  000001_a.up.sql\n  000001_a.down.sql\n```\n"
	fsys := migrationFS("000001_a.up.sql", "000001_a.down.sql")
	if err := checkMigrations(doc(fence), fsys); err != nil {
		t.Fatalf("good fixture rejected: %v", err)
	}
	bad := map[string]struct {
		doc  string
		fsys fs.FS
	}{
		"migration missing from doc":   {doc("```\n000001_a.up.sql\n```\n"), fsys},
		"migration not on disk":        {doc(fence), migrationFS("000001_a.up.sql", "000001_a.down.sql", "000002_b.up.sql", "000002_b.down.sql")},
		"listed file does not exist":   {doc("```\n000001_a.up.sql\n000001_a.down.sql\n000002_b.up.sql\n```\n"), fsys},
		"listed twice":                 {doc("```\n000001_a.up.sql\n000001_a.down.sql\n000001_a.up.sql\n```\n"), fsys},
		"renamed on disk":              {doc(fence), migrationFS("000001_c.up.sql", "000001_c.down.sql")},
		"only in a comment":            {doc("<!--\n" + fence + "-->\n"), fsys},
		"only in prose":                {doc("000001_a.up.sql and 000001_a.down.sql\n"), fsys},
		"only in a heading":            {doc("### 000001_a.up.sql\n\n### 000001_a.down.sql\n"), fsys},
		"empty list item":              {doc("-\n"), fsys},
		"in another section":           {"# D\n\n## Other\n\n" + fence + "\n## Migration Strategy\n\nText.\n", fsys},
		"duplicate section lists them": {doc("Text.\n\n") + "## Migration Strategy\n\n" + fence, fsys},
		"no migrations on disk":        {doc(fence), migrationFS()},
		"no heading":                   {"# D\n\n" + fence, fsys},
	}
	for _, name := range sortedKeys(bad) {
		if err := checkMigrations(bad[name].doc, bad[name].fsys); err == nil {
			t.Errorf("%s: check passed, want failure", name)
		}
	}

	real := readRepo(t, "docs/02-database.md")
	root := os.DirFS("..")
	if err := checkMigrations(real, root); err != nil {
		t.Errorf("docs/02-database.md: %v", err)
	}
	// The doc as it was before migrations 000005-000008 were listed.
	stale := revert(t, real, "  000008_create_photos.down.sql\n", "")
	if err := checkMigrations(stale, root); err == nil {
		t.Error("real doc without migration 000008: check passed, want failure")
	}
}

func TestSqlcConfig(t *testing.T) {
	t.Parallel()

	const yml = "version: \"2\"\nsql:\n  - engine: \"postgresql\"\n    queries: \"queries/\"\n"
	doc := func(body string) string { return "# D\n\n## sqlc Configuration\n\n" + body }
	good := doc("```yaml\n" + yml + "```\n")
	if err := checkSqlcConfig(good, yml); err != nil {
		t.Fatalf("good fixture rejected: %v", err)
	}
	if err := checkSqlcConfig(doc("```yaml\n"+strings.ReplaceAll(strings.TrimSuffix(yml, "\n"), "\n", "  \n")+"\n\n\n```\n"), yml); err != nil {
		t.Errorf("trailing whitespace and blank lines must be ignored: %v", err)
	}
	bad := map[string]string{
		"stale queries path": doc("```yaml\n" + strings.Replace(yml, "queries/", "db/queries/", 1) + "```\n"),
		"stale driver key":   doc("```yaml\n" + yml + "    sql_driver: \"pgx/v5\"\n```\n"),
		"indentation drift":  doc("```yaml\n" + strings.Replace(yml, "    queries", "  queries", 1) + "```\n"),
		"line dropped":       doc("```yaml\nversion: \"2\"\nsql:\n  - engine: \"postgresql\"\n```\n"),
		"only in a comment":  doc("<!--\n```yaml\n" + yml + "```\n-->\n"),
		"in prose":           doc(strings.ReplaceAll(yml, "\n", " ") + "\n"),
		"not a yaml fence":   doc("```\n" + yml + "```\n"),
		"two yaml fences":    doc("```yaml\n" + yml + "```\n\n```yaml\n" + yml + "```\n"),
		"in another section": "# D\n\n## Other\n\n```yaml\n" + yml + "```\n\n## sqlc Configuration\n\nText.\n",
		"duplicate section":  good + "\n## sqlc Configuration\n\n```yaml\n" + yml + "```\n",
		"empty fence":        doc("```yaml\n```\n"),
		"no heading":         "# D\n\n```yaml\n" + yml + "```\n",
	}
	for _, name := range sortedKeys(bad) {
		if err := checkSqlcConfig(bad[name], yml); err == nil {
			t.Errorf("%s: check passed, want failure", name)
		}
	}

	real := readRepo(t, "docs/02-database.md")
	sqlc := readRepo(t, "db/sqlc.yaml")
	if err := checkSqlcConfig(real, sqlc); err != nil {
		t.Errorf("docs/02-database.md: %v", err)
	}
	for _, old := range []string{"    queries: \"queries/\"", "        sql_package: \"pgx/v5\"", "        emit_empty_slices: true", "            go_type: \"github.com/google/uuid.UUID\""} {
		repl := strings.TrimSpace(old) + "  # drift"
		if strings.Contains(old, "queries") {
			repl = "    queries: \"db/queries/\""
		}
		if err := checkSqlcConfig(revert(t, real, old, repl), sqlc); err == nil {
			t.Errorf("real doc with %q changed: check passed, want failure", old)
		}
	}
}

func TestRepoPaths(t *testing.T) {
	t.Parallel()

	fsys := fstest.MapFS{
		"internal/http/router.go":   {Data: []byte("x")},
		"web/templates/a.html":      {Data: []byte("x")},
		"Makefile":                  {Data: []byte("x")},
		"Dockerfile":                {Data: []byte("x")},
		"compose.dev.yaml":          {Data: []byte("x")},
		"README.md":                 {Data: []byte("x")},
		"docs/05-infrastructure.md": {Data: []byte("x")},
		"db/queries/photos.sql":     {Data: []byte("x")},
		".air.toml":                 {Data: []byte("x")},
		".dockerignore":             {Data: []byte("x")},
	}
	good := map[string]string{
		"existing path":             "See `internal/http/router.go`.\n",
		"root dotfile configs":      "`.air.toml` and `.dockerignore`.\n",
		"env file and extension":    "`.env`, `.env*` and `.html` files.\n",
		"line citation":             "See `internal/http/router.go:89`.\n",
		"line range citation":       "See `internal/http/router.go:89-104`.\n",
		"glob":                      "All `web/templates/**` and `db/queries/*.sql`.\n",
		"root files":                "`Makefile`, `Dockerfile`, `compose.dev.yaml`.\n",
		"stdlib and url paths":      "`net/http`, `html/template`, `/auth/login`, `fly.toml`.\n",
		"command with spaces":       "`docker compose -f docker-compose.test.yml up`\n",
		"relative link":             "See [readme](../README.md) and [ops](05-infrastructure.md#operations).\n",
		"external link":             "[x](https://example.com/internal/nope.go)\n",
		"anchor only link":          "[x](#top)\n",
		"missing path in a comment": "<!-- `docker-compose.test.yml` and [x](nope.md) -->\n",
		"adjacent comments":         "<!-- keep for reference --> <!-- `docker-compose.test.yml` -->\n",
		"adjacent comments no gap":  "<!-- a --><!-- `internal/nope/x.go` -->\n",
		"comment lines in a block":  "<!-- a -->\n<!-- `docker-compose.test.yml` -->\n",
		"inline adjacent comments":  "Text <!-- a --> <!-- `internal/nope/x.go` --> here.\n",
		"missing path in a fence":   "```\ndocker-compose.test.yml\ninternal/nope/x.go\n```\n",
		"missing bare name":         "`router.go` and `main.go`.\n",
	}
	for _, name := range sortedKeys(good) {
		if err := checkRepoPaths(good[name], "docs", fsys); err != nil {
			t.Errorf("%s: good fixture rejected: %v", name, err)
		}
	}
	bad := map[string]string{
		"stale compose file":     "Run `docker-compose.test.yml`.\n",
		"missing internal file":  "See `internal/nope/x.go`.\n",
		"missing with citation":  "See `internal/nope/x.go:12`.\n",
		"missing with range":     "See `internal/nope/x.go:12-40`.\n",
		"missing glob dir":       "See `web/nope/**`.\n",
		"missing relative link":  "See [x](missing.md).\n",
		"missing link with frag": "See [x](missing.md#top).\n",
		"link above docs":        "See [x](../nope/y.md).\n",
		"in a heading":           "## The `internal/nope/x.go` file\n",
		"in emphasis":            "**`db/migrations/000099.sql`**\n",
		"in a list item":         "- `cmd/nope/main.go`\n",
		"missing Dockerfile.dev": "`Dockerfile.dev`\n",
		"missing root yaml":      "`docker-compose.test.yml`\n",
		"dot slash path":         "`./internal/nope.go`\n",
		"missing air config":     "`.air.old.toml`\n",
		"missing ignore file":    "### `.gitignore`\n",
		"path in an html block":  "<details>\n<summary>See internal/nope/x.go</summary>\n\n</details>\n",
		"path in inline html":    "See <code>internal/nope/x.go</code>.\n",
		"comment then tag":       "<!-- a --> <div>internal/nope/x.go</div>\n",
		"comment then text":      "<!-- a --> See internal/nope/x.go\n",
		"comments around text":   "<!-- a --> internal/nope/x.go <!-- b -->\n",
		"unclosed second":        "<!-- a --> <!-- internal/nope/x.go\n",
	}
	// Each comment-only and comment-plus fixture parses to an HTML block, so
	// it reaches the raw-HTML rule and not some other branch.
	for _, f := range []string{good["adjacent comments"], good["adjacent comments no gap"], good["comment lines in a block"], bad["comment then tag"], bad["comment then text"], bad["comments around text"], bad["unclosed second"]} {
		if !hasKind(f, ast.KindHTMLBlock) {
			t.Errorf("%q: fixture holds no HTML block", f)
		}
	}
	for _, name := range sortedKeys(bad) {
		if err := checkRepoPaths(bad[name], "docs", fsys); err == nil {
			t.Errorf("%s: check passed, want failure", name)
		}
	}
	// A link in CLAUDE.md at the repo root resolves from the root.
	if err := checkRepoPaths("[x](docs/05-infrastructure.md#operations)\n", ".", fsys); err != nil {
		t.Errorf("root link: %v", err)
	}
	if err := checkRepoPaths("[x](05-infrastructure.md)\n", ".", fsys); err == nil {
		t.Error("root link to a file only under docs/: check passed, want failure")
	}

	// The real docs, CLAUDE.md and README.md, docs/04 included.
	root := os.DirFS("..")
	docs := map[string]string{
		"docs/01-system-overview.md": "docs", "docs/02-database.md": "docs", "docs/03-auth.md": "docs",
		"docs/04-http-layer.md": "docs", "docs/05-infrastructure.md": "docs", "CLAUDE.md": ".", "README.md": ".",
	}
	for _, name := range sortedKeys(docs) {
		if err := checkRepoPaths(readRepo(t, name), docs[name], root); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// docs/05 as it was: a stale compose file named in a code span.
	stale := readRepo(t, "docs/05-infrastructure.md") + "\nUse `docker-compose.test.yml`.\n"
	if err := checkRepoPaths(stale, "docs", root); err == nil {
		t.Error("real docs/05 with the stale compose file: check passed, want failure")
	}
	// docs/05 citing root configs after a rename.
	real05 := readRepo(t, "docs/05-infrastructure.md")
	for _, r := range []struct{ old, repl string }{
		{"`.air.toml` is configured", "`.air.old.toml` is configured"},
		{"### `.dockerignore`", "### `.containerignore`"},
	} {
		if err := checkRepoPaths(revert(t, real05, r.old, r.repl), "docs", root); err == nil {
			t.Errorf("real docs/05 with %q: check passed, want failure", r.repl)
		}
	}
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

func TestNoPhantomTestInfra(t *testing.T) {
	t.Parallel()

	const without = "module m\n\ngo 1.27\n\nrequire (\n\tgithub.com/google/uuid v1.6.0\n)\n"
	const with = without + "\nrequire github.com/testcontainers/testcontainers-go v0.30.0\n"
	good := map[string]string{
		"no mention":                      "Tests use `TEST_DATABASE_URL`.\n",
		"mention only in comment":         "<!-- uses testcontainers-go -->\n",
		"comment under Integration Tests": "### Integration Tests\n\n<!--\nRun tests with testcontainers-go\n-->\n\nText.\n",
		"inline comment":                  "Tests use Postgres <!-- not testcontainers-go -->.\n",
		"adjacent comments":               "<!-- keep for reference --> <!-- testcontainers-go; docker-compose.test.yml -->\n",
		"adjacent comments no gap":        "<!-- a --><!-- testcontainers-go -->\n",
		"inline adjacent comments":        "Tests use Postgres <!-- a --> <!-- testcontainers-go -->.\n",
	}
	for _, name := range sortedKeys(good) {
		if err := checkNoPhantomTestInfra(good[name], without); err != nil {
			t.Errorf("%s: good fixture rejected: %v", name, err)
		}
	}
	if err := checkNoPhantomTestInfra("Uses `testcontainers-go`.\n", with); err != nil {
		t.Errorf("a required module may be named: %v", err)
	}
	// The core module does not cover a separately versioned add-on.
	for _, d := range []string{"Uses `github.com/testcontainers/testcontainers-go/modules/postgres`.\n", "Uses testcontainers-go/modules/postgres.\n", "Uses `testcontainers`-go-old.\n"} {
		if err := checkNoPhantomTestInfra(d, with); err == nil {
			t.Errorf("%q with only the core module required: check passed, want failure", d)
		}
	}
	const withPostgres = with + "require github.com/testcontainers/testcontainers-go/modules/postgres v0.30.0\n"
	if err := checkNoPhantomTestInfra("Uses `github.com/testcontainers/testcontainers-go/modules/postgres`.\n", withPostgres); err != nil {
		t.Errorf("a required add-on may be named: %v", err)
	}
	bad := map[string]string{
		"prose":             "Tests use testcontainers-go.\n",
		"code span":         "Tests use `github.com/testcontainers/testcontainers-go`.\n",
		"heading":           "## Testcontainers\n",
		"fence":             "```\nmake test-integration # uses testcontainers\n```\n",
		"list item":         "- testcontainers-go/modules/postgres\n",
		"capitalised":       "Testcontainers starts Postgres.\n",
		"autolink":          "## <https://golang.testcontainers.org/>\n",
		"split by emphasis": "Tests use test**containers**.\n",
		"details summary":   "### Integration Tests\n\n<details>\n<summary>Run tests with testcontainers-go</summary>\n\nSteps.\n\n</details>\n",
		"inline raw HTML":   "Tests use <b>testcontainers</b>-go.\n",
		"html block":        "<div>testcontainers-go</div>\n",
		"comment then tag":  "<!-- a --> <b>testcontainers</b>\n",
		"comment then text": "<!-- a --> uses testcontainers-go\n",
		"text between":      "<!-- a --> testcontainers-go <!-- b -->\n",
		"inline then tag":   "Tests use <!-- a --><b>testcontainers</b>.\n",
	}
	for _, name := range []string{"adjacent comments", "adjacent comments no gap"} {
		if !hasKind(good[name], ast.KindHTMLBlock) {
			t.Errorf("good %s: fixture holds no HTML block", name)
		}
	}
	for _, name := range []string{"comment then tag", "comment then text", "text between"} {
		if !hasKind(bad[name], ast.KindHTMLBlock) {
			t.Errorf("bad %s: fixture holds no HTML block", name)
		}
	}
	for _, name := range sortedKeys(bad) {
		if err := checkNoPhantomTestInfra(bad[name], without); err == nil {
			t.Errorf("%s: check passed, want failure", name)
		}
	}

	gomod := readRepo(t, "go.mod")
	for _, f := range []string{"docs/05-infrastructure.md", "CLAUDE.md"} {
		real := readRepo(t, f)
		if err := checkNoPhantomTestInfra(real, gomod); err != nil {
			t.Errorf("%s: %v", f, err)
		}
		if err := checkNoPhantomTestInfra(real+"\nIntegration tests use testcontainers-go.\n", gomod); err == nil {
			t.Errorf("%s with testcontainers back: check passed, want failure", f)
		}
		if err := checkNoPhantomTestInfra(real+"\n<details>\n<summary>Run tests with testcontainers-go</summary>\n\nSteps.\n\n</details>\n", gomod); err == nil {
			t.Errorf("%s with a testcontainers <details> block: check passed, want failure", f)
		}
		if err := checkNoPhantomTestInfra(real+"\n<!-- Run tests with testcontainers-go -->\n", gomod); err != nil {
			t.Errorf("%s with testcontainers only in a comment rejected: %v", f, err)
		}
		if err := checkNoPhantomTestInfra(real+"\n<!-- keep for reference --> <!-- testcontainers-go; docker-compose.test.yml -->\n", gomod); err != nil {
			t.Errorf("%s with testcontainers only in adjacent comments rejected: %v", f, err)
		}
	}
}

// ── Claims 3.1, 3.2: the Router Layout matches router.go ─────────────────────

// Auth classes of a route, as router.go applies them.
const (
	classPublic   = "Public"
	classAuth     = "authMW"
	classVerified = "verifiedMW"
)

// routeFact is one route registered in router.go.
type routeFact struct {
	pattern string // "METHOD /path", as registered
	method  string
	path    string
	class   string // classPublic, classAuth or classVerified
	figure  string // "30/hour" when a rate limiter wraps it, else ""
	key     string // what the limiter buckets by ("IP", "refresh token") when figure is set
	handler string // the handler's method name; "" for an inline or stdlib handler
	owner   string // the handler type (ProfileHandler) or, for a plain function, its name
}

var httpMethods = map[string]bool{"GET": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true, "HEAD": true, "OPTIONS": true}

// durationOf evaluates time.Hour, time.Minute, time.Second and N*unit.
func durationOf(e goast.Expr, timeName string) (time.Duration, error) {
	switch v := e.(type) {
	case *goast.ParenExpr:
		return durationOf(v.X, timeName)
	case *goast.SelectorExpr:
		sel, ok := pkgSelector(v, timeName)
		if ok {
			switch sel {
			case "Hour":
				return time.Hour, nil
			case "Minute":
				return time.Minute, nil
			case "Second":
				return time.Second, nil
			}
		}
	case *goast.BinaryExpr:
		if v.Op == token.MUL {
			if lit, ok := v.X.(*goast.BasicLit); ok && lit.Kind == token.INT {
				n, err := strconv.Atoi(lit.Value)
				if err != nil {
					return 0, err
				}
				d, err := durationOf(v.Y, timeName)
				return time.Duration(n) * d, err
			}
		}
	}
	return 0, fmt.Errorf("cannot evaluate rate-limit window %T", e)
}

// figureOf writes a limit the way the docs do: 30/hour, 10/minute, 5/15min.
func figureOf(n int, d time.Duration) string {
	switch {
	case d == time.Hour:
		return fmt.Sprintf("%d/hour", n)
	case d == time.Minute:
		return fmt.Sprintf("%d/minute", n)
	case d%time.Hour == 0:
		return fmt.Sprintf("%d/%dh", n, d/time.Hour)
	case d%time.Minute == 0:
		return fmt.Sprintf("%d/%dmin", n, d/time.Minute)
	}
	return fmt.Sprintf("%d/%ds", n, d/time.Second)
}

// limiterKey names what a rate limiter's key function buckets by, from the
// closed set router.go uses: a variable bound to middleware.IPKeyFunc(...)
// is "IP"; middleware.CookieRefreshTokenKeyFunc is "refresh token". Any
// other key function is an error, so a new one has to be named here first.
func limiterKey(e goast.Expr, ipKeys map[any]bool, mwName string) (string, error) {
	if id, ok := e.(*goast.Ident); ok && id.Obj != nil && ipKeys[id.Obj] {
		return "IP", nil
	}
	if sel, ok := pkgSelector(e, mwName); ok && sel == "CookieRefreshTokenKeyFunc" {
		return "refresh token", nil
	}
	return "", fmt.Errorf("the limiter's key function %T is not one the check can name", e)
}

// routeHead is the one form the part of a Router Layout route line left of
// its first "→" takes, built from the router fact: "METHOD /path" for a route
// with no limiter, "METHOD /path [rate F per K]" for a rate-limited one. The
// head is a closed form compared by equality, so no prose can sit beside the
// rate fact; the description after "→" is free text the rate check never
// reads.
func routeHead(r routeFact) string {
	if r.figure == "" {
		return r.method + " " + r.path
	}
	return fmt.Sprintf("%s %s [rate %s per %s]", r.method, r.path, r.figure, r.key)
}

// muxRegistrations returns the route registrations on the one
// *http.ServeMux router.go builds. The mux is bound once, as
// `mux := http.NewServeMux()`, and the file may then use it in exactly two
// shapes: a statement `mux.Handle("<literal>", h)` or
// `mux.HandleFunc("<literal>", h)`, and the whole value as the one argument
// of a middleware-built wrapper (`middleware.BodyLimitWithOverrides(...)(mux)`,
// as router.go hands it on). Every other use of the mux names a position and
// fails: an alias (`m := mux`), a method value (`r := mux.HandleFunc`), its
// address, a return, a non-literal pattern, a registration inside another
// expression. Nothing is tracked through assignments, so nothing escapes by
// being renamed: a renamed mux is itself a forbidden use.
func muxRegistrations(f goFile, httpName, mwName string) ([]*goast.CallExpr, error) {
	pos := func(n goast.Node) string { return f.fset.Position(n.Pos()).String() }
	var (
		muxObj any // the mux's resolved object, compared by identity
		muxDef *goast.Ident
		ctors  int
		err    error
	)
	goast.Inspect(f.ast, func(n goast.Node) bool {
		if c, ok := n.(*goast.CallExpr); ok {
			if sel, ok := pkgSelector(c.Fun, httpName); ok && sel == "NewServeMux" {
				ctors++
			}
		}
		as, ok := n.(*goast.AssignStmt)
		if !ok || as.Tok != token.DEFINE || len(as.Lhs) != 1 || len(as.Rhs) != 1 {
			return true
		}
		c, ok := as.Rhs[0].(*goast.CallExpr)
		if !ok {
			return true
		}
		if sel, ok := pkgSelector(c.Fun, httpName); ok && sel == "NewServeMux" {
			id, ok := as.Lhs[0].(*goast.Ident)
			if !ok || id.Obj == nil || muxDef != nil {
				err = fmt.Errorf("%s: the ServeMux is not bound as `mux := http.NewServeMux()`", pos(as))
				return false
			}
			muxObj, muxDef = id.Obj, id
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	if ctors != 1 || muxDef == nil {
		return nil, fmt.Errorf("router.go builds %d ServeMux values, bound as `mux := http.NewServeMux()` %t; want exactly one, so bound", ctors, muxDef != nil)
	}
	var (
		regs  []*goast.CallExpr
		stack []goast.Node
	)
	parent := func(i int) goast.Node {
		if len(stack) < i+1 {
			return nil
		}
		return stack[len(stack)-1-i]
	}
	goast.Inspect(f.ast, func(n goast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return false
		}
		defer func() { stack = append(stack, n) }()
		id, ok := n.(*goast.Ident)
		if !ok || id.Obj == nil || any(id.Obj) != muxObj || id == muxDef || err != nil {
			return true
		}
		// A registration statement: mux.Handle|HandleFunc("<literal>", h).
		if sel, ok := parent(0).(*goast.SelectorExpr); ok && sel.X == id && (sel.Sel.Name == "Handle" || sel.Sel.Name == "HandleFunc") {
			if call, ok := parent(1).(*goast.CallExpr); ok && call.Fun == sel {
				if _, ok := parent(2).(*goast.ExprStmt); ok {
					if len(call.Args) == 0 {
						err = fmt.Errorf("%s: mux.%s has no pattern", pos(call), sel.Sel.Name)
						return true
					}
					if lit, ok := call.Args[0].(*goast.BasicLit); !ok || lit.Kind != token.STRING {
						err = fmt.Errorf("%s: mux.%s pattern is not a string literal", pos(call.Args[0]), sel.Sel.Name)
						return true
					}
					regs = append(regs, call)
					return true
				}
			}
		}
		// The whole mux handed to a middleware-built wrapper: mw.F(...)(mux).
		if call, ok := parent(0).(*goast.CallExpr); ok && len(call.Args) == 1 && call.Args[0] == id {
			if inner, ok := call.Fun.(*goast.CallExpr); ok {
				if _, ok := pkgSelector(inner.Fun, mwName); ok {
					return true
				}
			}
		}
		err = fmt.Errorf("%s: the mux is used other than as a mux.Handle/mux.HandleFunc(\"<literal>\", h) statement or a middleware wrapper's argument", pos(id))
		return true
	})
	if err != nil {
		return nil, err
	}
	return regs, nil
}

// routerFacts parses internal/http/router.go and returns every route
// registered on the *http.ServeMux built in the file, with the auth class and
// rate limit its wrappers give it. Names resolve through the parser's object
// resolution, so a shadowing local is a different variable; the net/http,
// middleware and time packages resolve through their import names.
func routerFacts(fsys fs.FS) ([]routeFact, error) {
	mod, err := moduleOf(fsys)
	if err != nil {
		return nil, err
	}
	files, err := goFiles(fsys, "internal/http", 0)
	if err != nil {
		return nil, err
	}
	var rf *goFile
	for i := range files {
		if files[i].path == "internal/http/router.go" {
			rf = &files[i]
		}
	}
	if rf == nil {
		return nil, errors.New("internal/http/router.go not found")
	}
	httpName, err := importName(*rf, "net/http")
	if err != nil {
		return nil, err
	}
	mwName, err := importName(*rf, mod+"/internal/http/middleware")
	if err != nil {
		return nil, err
	}
	timeName, err := importName(*rf, "time")
	if err != nil {
		return nil, err
	}
	handlersName, err := importName(*rf, mod+"/internal/http/handlers")
	if err != nil {
		return nil, err
	}
	// ownerOf names the type or function a handler expression belongs to.
	var ownerOfSel func(s *goast.SelectorExpr) string

	var (
		authVars = map[any]bool{}
		verified = map[any]bool{}
		limiters = map[any][2]string{} // limiter variable -> {figure, key}
		ipKeys   = map[any]bool{}      // variables bound to middleware.IPKeyFunc(...)
		ctors    = map[any]string{}    // handler variable -> its handler type
		facts    []routeFact
		walkErr  error
		isMWCall = func(e goast.Expr, name string) bool {
			c, ok := e.(*goast.CallExpr)
			if !ok {
				return false
			}
			sel, ok := pkgSelector(c.Fun, mwName)
			return ok && sel == name
		}
		callsAuth func(e goast.Node) bool
	)
	callsAuth = func(n goast.Node) bool {
		found := false
		goast.Inspect(n, func(c goast.Node) bool {
			if call, ok := c.(*goast.CallExpr); ok {
				if id, ok := call.Fun.(*goast.Ident); ok && id.Obj != nil && authVars[id.Obj] {
					found = true
				}
			}
			return !found
		})
		return found
	}
	callsRequireVerified := func(n goast.Node) bool {
		found := false
		goast.Inspect(n, func(c goast.Node) bool {
			if call, ok := c.(*goast.CallExpr); ok && isMWCall(call, "RequireEmailVerified") {
				found = true
			}
			return !found
		})
		return found
	}

	ownerOfSel = func(s *goast.SelectorExpr) string {
		if id, ok := s.X.(*goast.Ident); ok && id.Obj != nil {
			return ctors[id.Obj]
		}
		if _, ok := pkgSelector(s, handlersName); ok {
			return s.Sel.Name
		}
		return ""
	}

	// Declarations first: the router assigns each wrapper before it uses it.
	goast.Inspect(rf.ast, func(n goast.Node) bool {
		as, ok := n.(*goast.AssignStmt)
		if !ok || as.Tok != token.DEFINE || len(as.Lhs) != 1 || len(as.Rhs) != 1 {
			return true
		}
		id, ok := as.Lhs[0].(*goast.Ident)
		if !ok || id.Obj == nil {
			return true
		}
		switch rhs := as.Rhs[0].(type) {
		case *goast.CallExpr:
			// A constructor may be chained with setters that return the handler
			// (NewDesignHandler(...).WithAmazonTag(tag)): look through them.
			ctor := rhs
			for {
				s, ok := ctor.Fun.(*goast.SelectorExpr)
				if !ok {
					break
				}
				inner, ok := s.X.(*goast.CallExpr)
				if !ok {
					break
				}
				ctor = inner
			}
			if sel, ok := pkgSelector(ctor.Fun, handlersName); ok && strings.HasPrefix(sel, "New") {
				ctors[id.Obj] = strings.TrimPrefix(sel, "New")
			}
			if isMWCall(rhs, "Authenticate") {
				authVars[id.Obj] = true
			}
			if isMWCall(rhs, "IPKeyFunc") {
				ipKeys[id.Obj] = true
			}
			if isMWCall(rhs, "NewRateLimiter") {
				if len(rhs.Args) != 4 {
					walkErr = fmt.Errorf("%s: NewRateLimiter takes %d arguments; want 4", id.Name, len(rhs.Args))
					return true
				}
				lit, ok := rhs.Args[1].(*goast.BasicLit)
				if !ok || lit.Kind != token.INT {
					walkErr = fmt.Errorf("%s: the limit is not an integer literal", id.Name)
					return true
				}
				n, _ := strconv.Atoi(lit.Value)
				d, err := durationOf(rhs.Args[2], timeName)
				if err != nil {
					walkErr = fmt.Errorf("%s: %w", id.Name, err)
					return true
				}
				key, err := limiterKey(rhs.Args[3], ipKeys, mwName)
				if err != nil {
					walkErr = fmt.Errorf("%s: %w", id.Name, err)
					return true
				}
				limiters[id.Obj] = [2]string{figureOf(n, d), key}
			}
		case *goast.FuncLit:
			if callsAuth(rhs.Body) && callsRequireVerified(rhs.Body) {
				verified[id.Obj] = true
			}
		}
		return true
	})
	if walkErr != nil {
		return nil, walkErr
	}
	regs, err := muxRegistrations(*rf, httpName, mwName)
	if err != nil {
		return nil, err
	}
regLoop:
	for _, call := range regs {
		sel := call.Fun.(*goast.SelectorExpr)
		if len(call.Args) != 2 {
			walkErr = fmt.Errorf("a mux.%s call has %d arguments; want 2", sel.Sel.Name, len(call.Args))
			break regLoop
		}
		lit, ok := call.Args[0].(*goast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			walkErr = errors.New("a route pattern is not a string literal")
			break regLoop
		}
		pat, err := strconv.Unquote(lit.Value)
		if err != nil {
			walkErr = err
			break regLoop
		}
		f := strings.Fields(pat)
		if len(f) != 2 || !httpMethods[f[0]] {
			walkErr = fmt.Errorf("route %q is not \"METHOD /path\"", pat)
			break regLoop
		}
		rt := routeFact{pattern: pat, method: f[0], path: f[1], class: classPublic}
		e := call.Args[1]
		for {
			c, ok := e.(*goast.CallExpr)
			if !ok {
				if s, ok := e.(*goast.SelectorExpr); ok {
					rt.handler = s.Sel.Name
					rt.owner = ownerOfSel(s)
				}
				break
			}
			if s, ok := c.Fun.(*goast.SelectorExpr); ok {
				if id, ok := s.X.(*goast.Ident); ok && id.Obj != nil && s.Sel.Name == "Middleware" {
					lim, isLimiter := limiters[id.Obj]
					if isLimiter && len(c.Args) == 1 {
						rt.figure, rt.key = lim[0], lim[1]
						e = c.Args[0]
						continue
					}
				}
				if h, ok := pkgSelector(s, httpName); ok && h == "HandlerFunc" && len(c.Args) == 1 {
					e = c.Args[0]
					continue
				}
				if _, ok := pkgSelector(s, httpName); !ok {
					rt.handler = s.Sel.Name // handlers.HandleReadiness(pool)
					rt.owner = ownerOfSel(s)
				}
				break
			}
			if id, ok := c.Fun.(*goast.Ident); ok && id.Obj != nil && len(c.Args) == 1 {
				switch {
				case verified[id.Obj]:
					rt.class = classVerified
				case authVars[id.Obj] && rt.class != classVerified:
					rt.class = classAuth
				default:
					walkErr = fmt.Errorf("route %q is wrapped by %s, which the check cannot classify", pat, id.Name)
					break regLoop
				}
				e = c.Args[0]
				continue
			}
			break
		}
		facts = append(facts, rt)
	}
	if walkErr != nil {
		return nil, walkErr
	}
	if len(facts) == 0 {
		return nil, errors.New("router.go registers no route")
	}
	return facts, nil
}

// docRoute is one route line of the Router Layout fence.
type docRoute struct {
	line    string
	method  string
	path    string
	heading string
}

// groupClass returns the one auth class a group heading names: a whole word
// equal to Public, authMW or verifiedMW anywhere in it. A heading naming no
// class, or two distinct ones (authMW with verifiedMW included), is an error.
func groupClass(heading string) (string, error) {
	words := map[string]bool{}
	for _, w := range strings.FieldsFunc(heading, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' }) {
		words[w] = true
	}
	var found []string
	for _, c := range []string{classPublic, classAuth, classVerified} {
		if words[c] {
			found = append(found, c)
		}
	}
	if len(found) != 1 {
		return "", fmt.Errorf("group heading %q names %d auth classes; want exactly one of %s, %s, %s", heading, len(found), classPublic, classAuth, classVerified)
	}
	return found[0], nil
}

// parseRouterFence reads the route lines of the Router Layout fence. A line
// at column 0 that is not a route heads a group; a line whose first field is
// an HTTP method is a route and must belong to a group.
func parseRouterFence(lines []string) ([]docRoute, error) {
	var out []docRoute
	heading := ""
	for _, raw := range lines {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		f := strings.Fields(raw)
		if httpMethods[f[0]] {
			if len(f) < 2 {
				return nil, fmt.Errorf("route line %q has no path", strings.TrimSpace(raw))
			}
			if heading == "" {
				return nil, fmt.Errorf("route line %q is under no group heading", strings.TrimSpace(raw))
			}
			out = append(out, docRoute{line: raw, method: f[0], path: f[1], heading: heading})
			continue
		}
		if raw[0] != ' ' && raw[0] != '\t' {
			heading = strings.TrimSpace(raw)
		}
	}
	return out, nil
}

// checkRouteHead requires the text of a route line left of its first "→",
// with its whitespace runs collapsed to one space, to equal routeHead(r)
// exactly. A missing, wrong, extra or qualified rate token, or any word
// between the path and "→", fails; a line with no "→" is all head.
func checkRouteHead(r routeFact, line string) error {
	head, _, _ := strings.Cut(line, "→")
	got := strings.Join(strings.Fields(head), " ")
	if want := routeHead(r); got != want {
		return fmt.Errorf("route %q: the line left of \"→\" reads %q; want exactly %q", r.pattern, got, want)
	}
	return nil
}

// checkRoutes requires the Router Layout fence of docs/04 to list every route
// of router.go once, as a line whose first two fields are its method and
// path, under a group heading naming its auth class, and whose head (left of
// "→") is exactly routeHead: the route alone, or the route plus its one
// [rate F per K] token when router.go wraps it in a limiter.
func checkRoutes(doc string, fsys fs.FS) error {
	facts, err := routerFacts(fsys)
	if err != nil {
		return err
	}
	p := parse(doc)
	body, err := section(blocks(p), p.src, 2, routerLayoutHeading)
	if err != nil {
		return err
	}
	fences := fencesOf(body)
	if len(fences) != 1 {
		return fmt.Errorf("Router Layout holds %d fenced blocks; want exactly one", len(fences))
	}
	docRoutes, err := parseRouterFence(fenceLines(fences[0], p.src))
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, r := range facts {
		var hit []docRoute
		for _, d := range docRoutes {
			if d.method == r.method && d.path == r.path {
				hit = append(hit, d)
			}
		}
		if len(hit) != 1 {
			return fmt.Errorf("route %q has %d Router Layout lines; want exactly one", r.pattern, len(hit))
		}
		seen[hit[0].method+" "+hit[0].path] = true
		class, err := groupClass(hit[0].heading)
		if err != nil {
			return fmt.Errorf("route %q: %w", r.pattern, err)
		}
		if class != r.class {
			return fmt.Errorf("route %q is under a %s group; router.go makes it %s", r.pattern, class, r.class)
		}
		if err := checkRouteHead(r, hit[0].line); err != nil {
			return err
		}
	}
	for _, d := range docRoutes {
		if !seen[d.method+" "+d.path] {
			return fmt.Errorf("Router Layout lists %s %s, which router.go does not register", d.method, d.path)
		}
	}
	return nil
}

func TestRoutes(t *testing.T) {
	t.Parallel()

	root := os.DirFS("..")
	real := readRepo(t, "docs/04-http-layer.md")
	if err := checkRoutes(real, root); err != nil {
		t.Fatalf("docs/04-http-layer.md: %v", err)
	}
	facts, err := routerFacts(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(facts) != 33 {
		t.Errorf("router.go has %d routes; this test expects 33", len(facts))
	}
	byPattern := map[string]routeFact{}
	for _, f := range facts {
		byPattern[f.pattern] = f
	}
	for pat, want := range map[string]routeFact{
		"POST /photos":                     {class: classVerified, figure: "30/hour", handler: "Upload"},
		"POST /auth/logout":                {class: classAuth, handler: "Logout"},
		"GET /login":                       {class: classPublic, handler: "LoginPage"},
		"DELETE /photos/{id}":              {class: classVerified, handler: "Delete"},
		"POST /auth/login":                 {class: classPublic, figure: "5/15min", handler: "Login"},
		"POST /designs/{id}/shopping-list": {class: classVerified, handler: "ShoppingList"},
	} {
		got := byPattern[pat]
		if got.class != want.class || got.figure != want.figure || got.handler != want.handler {
			t.Errorf("%s: class/figure/handler = %q/%q/%q; want %q/%q/%q", pat, got.class, got.figure, got.handler, want.class, want.figure, want.handler)
		}
	}

	// Mutations of the real doc: each must fail.
	line := func(l string) string { return l }
	for name, doc := range map[string]string{
		"photo bracket with a wrong figure":       revert(t, real, "[rate 30/hour per IP]", "[rate 3/hour per IP]"),
		"photo bracket with a wrong window":       revert(t, real, "[rate 30/hour per IP]", "[rate 30/minute per IP]"),
		"photo bracket keyed wrong":               revert(t, real, "[rate 30/hour per IP]", "[rate 30/hour per user]"),
		"refresh bracket keyed by IP":             revert(t, real, "[rate 10/minute per refresh token]", "[rate 10/minute per IP]"),
		"login bracket with a wrong window":       revert(t, real, "[rate 5/15min per IP]", "[rate 5/hour per IP]"),
		"photo line without the bracket":          revert(t, real, "POST /photos [rate 30/hour per IP]", "POST /photos                     "),
		"bracket on an unlimited route":           revert(t, real, "  GET  /login                     →", "  GET  /login [rate 5/15min per IP] →"),
		"bracket on resend-verification":          revert(t, real, "  POST /auth/resend-verification  →", "  POST /auth/resend-verification [rate 3/hour per IP] →"),
		"prose before the bracket":                revert(t, real, "POST /photos [rate 30/hour per IP]", "POST /photos in development only [rate 30/hour per IP]"),
		"prose after the bracket":                 revert(t, real, "POST /photos [rate 30/hour per IP]", "POST /photos [rate 30/hour per IP] in development only"),
		"unparenthesised prose after the bracket": revert(t, real, "POST /photos [rate 30/hour per IP]", "POST /photos [rate 30/hour per IP] but not in production"),
		"a second bracket":                        revert(t, real, "POST /photos [rate 30/hour per IP]", "POST /photos [rate 30/hour per IP] [rate 60/hour per IP]"),
		"qualifier inside the bracket":            revert(t, real, "POST /photos [rate 30/hour per IP]", "POST /photos [rate 30/hour per IP in development only]"),
		"bracket moved after the arrow":           revert(t, real, "  POST /photos [rate 30/hour per IP]                    → upload one photo;", "  POST /photos                    → [rate 30/hour per IP] upload one photo;"),
		"old parenthesised form":                  revert(t, real, "  POST /photos [rate 30/hour per IP]                    → upload one photo; the limiter runs before authMW, see Photo upload\n", "  POST /photos                    → upload one photo; the limiter runs before authMW, see Photo upload (rate limited 30/hour per IP)\n"),
		"old form on login":                       revert(t, real, "  POST /auth/login [rate 5/15min per IP]                → process login\n", "  POST /auth/login                → process login (rate limited 5/15min per IP)\n"),
		"bracket in the wrong case":               revert(t, real, "[rate 30/hour per IP]", "[Rate 30/hour per IP]"),
		"route line removed":                      revert(t, real, "  DELETE /photos/{id}             → delete the owner's photo and its designs; re-render the gallery\n", ""),
		"verify-email page line removed":          revert(t, real, "  GET  /verify-email              → render \"check your email\" / verification status page\n", ""),
		"route moved to the public group":         revert(t, revert(t, real, "  GET  /profile                   → render profile page\n", ""), "  GET  /health ", "  GET  /profile                   → render profile page\n  GET  /health "),
		"path only as a longer path":              revert(t, real, "  GET  /verify-email              → render", "  GET  /verify-emails             → render"),
		"static line as a prefix":                 revert(t, real, "  GET  /static/   ", "  GET  /static/x/ "),
		"root route line removed":                 revert(t, real, "  GET  /                          → redirect to /login or /dashboard\n", ""),
		"method changed":                          revert(t, real, "  DELETE /photos/{id} ", "  GET    /photos/{id} "),
		"duplicate route line":                    revert(t, real, "  GET  /health ", "  GET  /ready                     → dup\n  GET  /health "),
		"extra route not registered":              revert(t, real, "  GET  /health ", "  GET  /nope                      → x\n  GET  /health "),
		"verified route in authMW group":          revert(t, real, "Verified routes (verifiedMW: valid JWT plus RequireEmailVerified):", "Authenticated again (authMW):"),
		"group names two classes":                 revert(t, real, "Verified routes (verifiedMW: valid JWT plus RequireEmailVerified):", "Verified routes (verifiedMW, Public):"),
		"static path with a /... suffix":          revert(t, real, "  GET  /static/   ", "  GET  /static/..."),
		"group names authMW and verifiedMW":       revert(t, real, "Verified routes (verifiedMW: valid JWT plus RequireEmailVerified):", "Verified routes (verifiedMW: authMW plus RequireEmailVerified):"),
		"group names no class":                    revert(t, real, "Verified routes (verifiedMW: valid JWT plus RequireEmailVerified):", "Verified routes:"),
		"authMW route under verified group":       revert(t, real, "Authenticated routes (authMW: valid JWT, any email state):", "Authenticated routes (verifiedMW):"),
		"route lines only in a comment":           "# H\n\n## " + "Router Layout (`internal/http/router.go`)" + "\n\n<!--\n" + line(real) + "-->\n",
	} {
		if err := checkRoutes(doc, root); err == nil {
			t.Errorf("%s: check passed, want failure", name)
		}
	}

	// A router change without a doc change fails.
	src, err := os.ReadFile("../internal/http/router.go")
	if err != nil {
		t.Fatal(err)
	}
	mod := func(old, repl string) fs.FS {
		s := string(src)
		if strings.Count(s, old) != 1 {
			t.Fatalf("want one %q in router.go", old)
		}
		gomod, _ := os.ReadFile("../go.mod")
		return fstest.MapFS{
			"go.mod":                  {Data: gomod},
			"internal/http/router.go": {Data: []byte(strings.Replace(s, old, repl, 1))},
		}
	}
	// Control: an unchanged router.go read through the same fixture passes.
	same := `mux.HandleFunc("GET /health", handlers.HandleLiveness)`
	if err := checkRoutes(real, mod(same, same)); err != nil {
		t.Fatalf("control: unchanged router.go rejected: %v", err)
	}
	for name, fsys := range map[string]fs.FS{
		"new route":                    mod(`mux.HandleFunc("GET /health", handlers.HandleLiveness)`, `mux.HandleFunc("GET /health", handlers.HandleLiveness); mux.HandleFunc("GET /new", handlers.HandleLiveness)`),
		"verified becomes auth":        mod(`verifiedMW(http.HandlerFunc(profileH.ProfilePage))`, `authMW(http.HandlerFunc(profileH.ProfilePage))`),
		"limiter dropped":              mod(`uploadRL.Middleware(verifiedMW(http.HandlerFunc(photoH.Upload)))`, `verifiedMW(http.HandlerFunc(photoH.Upload))`),
		"key changed":                  mod(`uploadRL := middleware.NewRateLimiter(ctx, 30, time.Hour, ipKey)`, `uploadRL := middleware.NewRateLimiter(ctx, 30, time.Hour, middleware.CookieRefreshTokenKeyFunc)`),
		"limit changed":                mod(`uploadRL := middleware.NewRateLimiter(ctx, 30, time.Hour, ipKey)`, `uploadRL := middleware.NewRateLimiter(ctx, 20, time.Hour, ipKey)`),
		"public becomes rate limited":  mod(`mux.HandleFunc("GET /login", authH.LoginPage)`, `mux.Handle("GET /login", loginRL.Middleware(http.HandlerFunc(authH.LoginPage)))`),
		"public becomes authenticated": mod(`mux.HandleFunc("GET /verify-email", authH.VerifyEmailPage)`, `mux.Handle("GET /verify-email", authMW(http.HandlerFunc(authH.VerifyEmailPage)))`),
	} {
		if err := checkRoutes(real, fsys); err == nil {
			t.Errorf("%s: check passed, want failure", name)
		}
	}
	// The mux is used in one shape only; any other use of it fails the guard
	// and names its position, so no registration can escape by renaming.
	for name, fsys := range map[string]fs.FS{
		"method value":               mod(same, same+"\n\tregisterPublic := mux.HandleFunc\n\tregisterPublic(\"GET /new\", handlers.HandleLiveness)"),
		"method value of Handle":     mod(same, same+"\n\treg := mux.Handle\n\treg(\"GET /new\", verifiedMW(http.HandlerFunc(photoH.Dashboard)))"),
		"alias by :=":                mod(same, same+"\n\tm := mux\n\tm.Handle(\"GET /new\", verifiedMW(http.HandlerFunc(photoH.Dashboard)))"),
		"alias by var":               mod(same, same+"\n\tvar routes = mux\n\troutes.HandleFunc(\"GET /new\", handlers.HandleLiveness)"),
		"alias in parens":            mod(same, same+"\n\tr1 := (mux)\n\tr1.HandleFunc(\"GET /new\", handlers.HandleLiveness)"),
		"alias by assignment":        mod(same, same+"\n\tvar routes *http.ServeMux\n\troutes = mux\n\troutes.HandleFunc(\"GET /new\", handlers.HandleLiveness)"),
		"address taken":              mod(same, same+"\n\tp := &mux\n\t(*p).HandleFunc(\"GET /new\", handlers.HandleLiveness)"),
		"passed to a helper":         mod(same, same+"\n\tfunc(m *http.ServeMux) { m.HandleFunc(\"GET /new\", handlers.HandleLiveness) }(mux)"),
		"non-literal pattern":        mod(same, same+"\n\tpat := \"GET /new\"\n\tmux.HandleFunc(pat, handlers.HandleLiveness)"),
		"registration in an expr":    mod(same, same+"\n\t_ = func() bool { mux.HandleFunc(\"GET /new\", handlers.HandleLiveness); return true }() && mux != nil"),
		"handed to a non-middleware": mod("})(mux)", "})(http.Handler(mux))"),
		"a second ServeMux":          mod(same, same+"\n\textra := http.NewServeMux()\n\textra.HandleFunc(\"GET /new\", handlers.HandleLiveness)"),
	} {
		if _, err := routerFacts(fsys); err == nil {
			t.Errorf("%s: routerFacts accepted it, want an error naming the use", name)
		} else if !strings.Contains(err.Error(), "router.go:") {
			t.Errorf("%s: error %q names no position", name, err)
		}
		if err := checkRoutes(real, fsys); err == nil {
			t.Errorf("%s: check passed, want failure", name)
		}
	}
}

// ── Claims 3.6, 3.7: handler rows and the expired-token error row ───────────

const handlersHeading = "Handler Responsibilities (internal/http/handlers/)"

// gfm parses with GitHub's table extension, for the checks that read tables:
// a table is what GitHub renders as one, and each row holds only the cells
// the header declares (the parser drops any beyond its width).
var gfm = goldmark.New(goldmark.WithExtensions(extension.Table))

func parseGFM(doc string) parsed {
	src := []byte(doc)
	return parsed{src: src, doc: gfm.Parser().Parse(text.NewReader(src))}
}

// tableRow is one rendered body row: the text of each cell the header
// declares, and the nearest preceding heading among the section's blocks.
type tableRow struct {
	header  []string // the header cells' text, one per column
	cells   []string
	heading string
}

// cell returns the row's cell under the header column named col, and whether
// the table has exactly one such column.
func (r tableRow) cell(col string) (string, bool) {
	at := -1
	for i, h := range r.header {
		if h == col {
			if at >= 0 {
				return "", false
			}
			at = i
		}
	}
	if at < 0 || at >= len(r.cells) {
		return "", false
	}
	return r.cells[at], true
}

// tableRows returns the rendered body rows of each table that is a direct
// block of nodes (parsed by parseGFM), tagged with the nearest preceding
// heading of any level in nodes ("" before the first). Pipe lines that do not
// render as a table, and tables in comments, fences or block quotes, hold no
// rows; a cell's text is what the reader sees (inline comments show nothing).
func tableRows(nodes []ast.Node, src []byte) []tableRow {
	var out []tableRow
	heading := ""
	for _, n := range nodes {
		switch t := n.(type) {
		case *ast.Heading:
			heading = strings.TrimSpace(textOf(t, src))
		case *east.Table:
			cellsOf := func(row ast.Node) []string {
				var cells []string
				for c := row.FirstChild(); c != nil; c = c.NextSibling() {
					cells = append(cells, strings.TrimSpace(textOf(c, src)))
				}
				return cells
			}
			var header []string
			for r := t.FirstChild(); r != nil; r = r.NextSibling() {
				switch row := r.(type) {
				case *east.TableHeader:
					header = cellsOf(row)
				case *east.TableRow:
					out = append(out, tableRow{header: header, cells: cellsOf(row), heading: heading})
				}
			}
		}
	}
	return out
}

// declKey is the handlerDecls key of a handler: a method is filed under its
// receiver type and name (CatalogHandler.Page), so two types may both declare
// a method of one name; a plain function is filed under its name.
func declKey(owner, name string) string {
	if owner == "" || owner == name {
		return name
	}
	return owner + "." + name
}

// recvTypeName returns the receiver type of a method, "" for a function.
func recvTypeName(fd *goast.FuncDecl) string {
	if fd.Recv == nil || len(fd.Recv.List) != 1 {
		return ""
	}
	t := fd.Recv.List[0].Type
	if star, ok := t.(*goast.StarExpr); ok {
		t = star.X
	}
	if idx, ok := t.(*goast.IndexExpr); ok {
		t = idx.X
	}
	if id, ok := t.(*goast.Ident); ok {
		return id.Name
	}
	return ""
}

// handlerDecls maps each handler declared in a non-test file directly in
// internal/http/handlers to the file it is declared in, by parsing the Go
// source: methods by receiver type and name (see declKey), plain functions by
// name.
func handlerDecls(fsys fs.FS) (map[string]string, error) {
	files, err := goFiles(fsys, "internal/http/handlers", 0)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, f := range files {
		for _, d := range f.ast.Decls {
			if fd, ok := d.(*goast.FuncDecl); ok && fd.Name.IsExported() {
				out[declKey(recvTypeName(fd), fd.Name.Name)] = path.Base(f.path)
			}
		}
	}
	return out, nil
}

// checkHandlerRows requires "## Handler Responsibilities" to hold, for every
// route router.go registers with a handler (every route but "GET /" and
// "GET /static/"), exactly one rendered table row whose Method cell equals its
// method and whose Path cell equals its path (cells as GitHub renders them:
// none past the header's width); that row must sit under the
// "### handlers/<file>" heading of the file declaring the handler, and its
// Handler cell must be the handler's name, or the documented descriptive form
// "Handle"+name.
func checkHandlerRows(doc string, fsys fs.FS) error {
	facts, err := routerFacts(fsys)
	if err != nil {
		return err
	}
	decls, err := handlerDecls(fsys)
	if err != nil {
		return err
	}
	p := parseGFM(doc)
	body, err := section(blocks(p), p.src, 2, handlersHeading)
	if err != nil {
		return err
	}
	rows := tableRows(body, p.src)
	for _, r := range facts {
		if r.handler == "" {
			if r.pattern == "GET /" || r.pattern == "GET /static/" {
				continue
			}
			return fmt.Errorf("route %q has no handler the check can name", r.pattern)
		}
		var hit []tableRow
		for _, row := range rows {
			m, okM := row.cell("Method")
			pth, okP := row.cell("Path")
			if okM && okP && m == r.method && pth == r.path {
				hit = append(hit, row)
			}
		}
		if len(hit) != 1 {
			return fmt.Errorf("route %q has %d Handler Responsibilities rows; want exactly one", r.pattern, len(hit))
		}
		file, ok := decls[declKey(r.owner, r.handler)]
		if !ok {
			return fmt.Errorf("route %q: handler %s is not declared in internal/http/handlers", r.pattern, r.handler)
		}
		if want := "handlers/" + file; hit[0].heading != want {
			return fmt.Errorf("route %q is under %q; its handler %s is declared in %s", r.pattern, hit[0].heading, r.handler, want)
		}
		first, _ := hit[0].cell("Handler")
		if first != r.handler && first != "Handle"+r.handler {
			return fmt.Errorf("route %q: row names handler %q; code names %q", r.pattern, first, r.handler)
		}
	}
	return nil
}

var (
	expiredTriggerRe  = regexp.MustCompile(`(^|[^A-Za-z0-9-])HX-Trigger: token-expired($|[^A-Za-z0-9-])`)
	expiredRedirectRe = regexp.MustCompile(`(^|[^A-Za-z0-9-])HX-Redirect: /login($|[^A-Za-z0-9/_-])`)
)

// checkErrorRow requires the "### Error Responses" table to have exactly one
// rendered row whose Scenario cell is "Auth failure (expired token)", whose
// Status cell is 401, and whose Response cell itself states both
// HX-Trigger: token-expired and HX-Redirect: /login. A cell past the header's
// width is dropped by the renderer, so it never counts.
func checkErrorRow(doc string) error {
	p := parseGFM(doc)
	body, err := section(blocks(p), p.src, 3, "Error Responses")
	if err != nil {
		return err
	}
	var hit []tableRow
	for _, row := range tableRows(body, p.src) {
		if sc, _ := row.cell("Scenario"); sc == "Auth failure (expired token)" {
			hit = append(hit, row)
		}
	}
	if len(hit) != 1 {
		return fmt.Errorf("Error Responses has %d expired-token rows; want exactly one", len(hit))
	}
	status, _ := hit[0].cell("Status")
	if status != "401" {
		return fmt.Errorf("expired-token row does not have status 401: %q", strings.Join(hit[0].cells, " | "))
	}
	text, _ := hit[0].cell("Response")
	if !expiredTriggerRe.MatchString(text) {
		return fmt.Errorf("expired-token row does not state HX-Trigger: token-expired: %q", text)
	}
	if !expiredRedirectRe.MatchString(text) {
		return fmt.Errorf("expired-token row does not state HX-Redirect: /login: %q", text)
	}
	return nil
}

func TestHandlerRows(t *testing.T) {
	t.Parallel()

	root := os.DirFS("..")
	real := readRepo(t, "docs/04-http-layer.md")
	if err := checkHandlerRows(real, root); err != nil {
		t.Fatalf("docs/04-http-layer.md: %v", err)
	}
	for name, doc := range map[string]string{
		"profile row removed":                    revert(t, real, "| `ProfilePage` | GET | `/profile` | Render the profile page |\n", ""),
		"upload row removed":                     revert(t, real, "| `Upload` | POST | `/photos` |", "| `Upload` | POST | `/photoz` |"),
		"delete photo method wrong":              revert(t, real, "| `Delete` | DELETE | `/photos/{id}` |", "| `Delete` | GET | `/photos/{id}` |"),
		"verify page path only as a longer path": revert(t, real, "| `HandleVerifyEmailPage` | GET | `/verify-email` |", "| `HandleVerifyEmailPage` | GET | `/verify-email/x` |"),
		"verify link row loses its path":         revert(t, real, "| `HandleVerifyEmail` | GET | `/auth/verify-email` |", "| `HandleVerifyEmail` | GET | `/verify-email` |"),
		"row under the wrong file heading":       revert(t, real, "### `handlers/photos.go`", "### `handlers/other.go`"),
		"handler name wrong":                     revert(t, real, "| `ChangePassword` | POST |", "| `ChangePw` | POST |"),
		"catalog row under the renderer file":    revert(t, real, "### `handlers/catalog.go`", "### `handlers/renderer.go`"),
		"catalog row names the receiver":         revert(t, real, "| `Page` | GET | `/catalog` |", "| `CatalogHandler.Page` | GET | `/catalog` |"),
		"shopping-list row removed":              revert(t, real, "| `ShoppingList` | POST |", "| `ShoppingList` | PUT |"),
		"handlers section in a comment":          "# H\n\n## Handler Responsibilities (`internal/http/handlers/`)\n\n<!--\n" + real + "-->\n",
		"heading missing":                        "# H\n\nText.\n",
		"photos table delimiter removed":         revert(t, real, "| Handler | Method | Path | Description |\n|---|---|---|---|\n| `Dashboard` |", "| Handler | Method | Path | Description |\n| `Dashboard` |"),
		"photos table delimiter of wrong width":  revert(t, real, "| Handler | Method | Path | Description |\n|---|---|---|---|\n| `Dashboard` |", "| Handler | Method | Path | Description |\n|---|---|\n| `Dashboard` |"),
		"wrong path, right one in a fifth cell":  revert(t, real, "| `Upload` | POST | `/photos` |", "| `Upload` | POST | `/photoz` | Upload | `/photos` |"),
		"wrong method, right one past the width": revert(t, real, "| `Delete` | DELETE | `/photos/{id}` |", "| `Delete` | GET | `/photos/{id}` | x | DELETE |"),
		"method and path swapped":                revert(t, real, "| `Upload` | POST | `/photos` |", "| `Upload` | `/photos` | POST |"),
		"photos table header removed":            revert(t, real, "| Handler | Method | Path | Description |\n|---|---|---|---|\n| `Dashboard` |", "|---|---|---|---|\n| `Dashboard` |"),
	} {
		if err := checkHandlerRows(doc, root); err == nil {
			t.Errorf("%s: check passed, want failure", name)
		}
	}
	// Rows that sit in a fence, a comment or a heading do not count.
	row := "| `ProfilePage` | GET | `/profile` | Render the profile page |\n"
	removed := revert(t, real, row, "")
	for name, doc := range map[string]string{
		"row only in a fence":      revert(t, removed, "### `handlers/photos.go`", "```\n"+row+"```\n\n### `handlers/photos.go`"),
		"row only in a comment":    revert(t, removed, "### `handlers/photos.go`", "<!--\n"+row+"-->\n\n### `handlers/photos.go`"),
		"row only in a heading":    revert(t, removed, "### `handlers/photos.go`", "### GET /profile\n\n### `handlers/photos.go`"),
		"row in the wrong section": removed + "\n## Elsewhere\n\n" + row,
	} {
		if err := checkHandlerRows(doc, root); err == nil {
			t.Errorf("%s: check passed, want failure", name)
		}
	}
	// A handler added to router.go without a row fails.
	src, err := os.ReadFile("../internal/http/router.go")
	if err != nil {
		t.Fatal(err)
	}
	gomod, _ := os.ReadFile("../go.mod")
	files := fstest.MapFS{"go.mod": {Data: gomod}}
	s := strings.Replace(string(src), `mux.HandleFunc("GET /health", handlers.HandleLiveness)`, `mux.HandleFunc("GET /health", handlers.HandleLiveness); mux.Handle("GET /new", verifiedMW(http.HandlerFunc(photoH.Dashboard)))`, 1)
	files["internal/http/router.go"] = &fstest.MapFile{Data: []byte(s)}
	for _, rel := range []string{"internal/http/handlers/photos.go", "internal/http/handlers/profile.go", "internal/http/handlers/auth.go", "internal/http/handlers/sessions.go", "internal/http/handlers/health.go"} {
		b, err := os.ReadFile(filepath.Join("..", rel))
		if err != nil {
			t.Fatal(err)
		}
		files[rel] = &fstest.MapFile{Data: b}
	}
	if err := checkHandlerRows(real, files); err == nil {
		t.Error("new route without a handler row: check passed, want failure")
	}
}

func TestErrorRow(t *testing.T) {
	t.Parallel()

	real := readRepo(t, "docs/04-http-layer.md")
	if err := checkErrorRow(real); err != nil {
		t.Fatalf("docs/04-http-layer.md: %v", err)
	}
	const row = "| Auth failure (expired token) | 401 | `HX-Trigger: token-expired` and `HX-Redirect: /login` (HTMX request); `303` to `/login` otherwise |"
	if strings.Count(real, row) != 1 {
		t.Fatalf("expired-token row not found verbatim")
	}
	doc := func(r string) string {
		return strings.Replace(real, row, r, 1)
	}
	for name, d := range map[string]string{
		"redirect dropped from the row": doc("| Auth failure (expired token) | 401 | `HX-Trigger: token-expired` (HTMX request) |"),
		"redirect only in the next row": doc("| Auth failure (expired token) | 401 | `HX-Trigger: token-expired` |"),
		"trigger dropped from the row":  doc("| Auth failure (expired token) | 401 | `HX-Redirect: /login` |"),
		"redirect to another path":      doc("| Auth failure (expired token) | 401 | `HX-Trigger: token-expired` and `HX-Redirect: /logins` |"),
		"trigger of another event":      doc("| Auth failure (expired token) | 401 | `HX-Trigger: token-expired-x` and `HX-Redirect: /login` |"),
		"wrong status":                  doc("| Auth failure (expired token) | 403 | `HX-Trigger: token-expired` and `HX-Redirect: /login` |"),
		"row removed":                   doc(""),
		"row twice":                     doc(row + "\n" + row),
		"row only in a comment":         doc("<!-- " + row + " -->"),
		"row in a fence":                doc("\n```\n" + row + "\n```\n"),
		"table delimiter removed":       revert(t, real, "| Scenario | Status | Response |\n|---|---|---|\n", "| Scenario | Status | Response |\n"),
		"redirect in a fourth cell":     doc("| Auth failure (expired token) | 401 | `HX-Trigger: token-expired` | `HX-Redirect: /login` |"),
		"redirect after inline comment": doc("| Auth failure (expired token) | 401 | `HX-Trigger: token-expired` <!-- `HX-Redirect: /login` --> |"),
		"table delimiter malformed":     revert(t, real, "| Scenario | Status | Response |\n|---|---|---|\n", "| Scenario | Status | Response |\n|---|x|---|\n"),
	} {
		if err := checkErrorRow(d); err == nil {
			t.Errorf("%s: check passed, want failure", name)
		}
	}
	// Both headers in another row, not the expired-token one.
	if err := checkErrorRow(doc("| Auth failure (expired token) | 401 | `HX-Trigger: token-expired` |\n| Other | 401 | `HX-Redirect: /login` |")); err == nil {
		t.Error("redirect in another row: check passed, want failure")
	}
	// A heading naming the row does not count.
	if err := checkErrorRow(doc("### Auth failure (expired token) 401 HX-Trigger: token-expired HX-Redirect: /login")); err == nil {
		t.Error("row only in a heading: check passed, want failure")
	}
}

// ── Claim 3.5: the Token Expiry section draws what the code does ────────────

const tokenExpiryHeading = "Token Expiry Handling (Client-Side)"

// listenerBlock returns the lines of the token-expired listener in app.js: the
// run of "//" comment lines directly above the addEventListener line, that
// line, and the lines down to the closing "});" at column 0, each trimmed.
func listenerBlock(js string) ([]string, error) {
	lines := strings.Split(strings.ReplaceAll(js, "\r\n", "\n"), "\n")
	start := -1
	for i, l := range lines {
		if strings.Contains(l, "addEventListener('token-expired'") {
			if start >= 0 {
				return nil, errors.New("app.js has more than one token-expired listener")
			}
			start = i
		}
	}
	if start < 0 {
		return nil, errors.New("app.js has no token-expired listener")
	}
	first := start
	for first > 0 && strings.HasPrefix(strings.TrimSpace(lines[first-1]), "//") {
		first--
	}
	for end := start; end < len(lines); end++ {
		if lines[end] == "});" {
			var out []string
			for _, l := range lines[first : end+1] {
				out = append(out, strings.TrimSpace(l))
			}
			return out, nil
		}
	}
	return nil, errors.New("app.js token-expired listener has no closing \"});\"")
}

// hxTriggerValues returns every hx-trigger attribute value in the .html files
// under web/templates of fsys, keyed by file.
func hxTriggerValues(fsys fs.FS) (map[string][]string, error) {
	re := regexp.MustCompile(`hx-trigger\s*=\s*"([^"]*)"`)
	out := map[string][]string{}
	err := walkFiles(fsys, "web/templates", func(p string) {
		if !strings.HasSuffix(p, ".html") {
			return
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return
		}
		for _, m := range re.FindAllStringSubmatch(string(b), -1) {
			out[p] = append(out[p], m[1])
		}
	})
	return out, err
}

// checkTokenExpiry requires the "### Token Expiry Handling (Client-Side)"
// section to hold exactly one js fence equal, line for line after trimming,
// to the token-expired listener of web/static/js/app.js (comments included);
// to mention HX-Redirect, /auth/refresh and the known-defect, out-of-scope
// statement in text a reader sees outside that fence; never to call the
// listener a "base template" block or say the refresh replays the request;
// and the facts it draws must hold in the code: auth.go sets both headers,
// and no hx-trigger in web/templates responds to retry.
func checkTokenExpiry(doc string, fsys fs.FS) error {
	jsb, err := fs.ReadFile(fsys, "web/static/js/app.js")
	if err != nil {
		return err
	}
	want, err := listenerBlock(string(jsb))
	if err != nil {
		return err
	}
	p := parse(doc)
	body, err := section(blocks(p), p.src, 3, tokenExpiryHeading)
	if err != nil {
		return err
	}
	var jsFences []*ast.FencedCodeBlock
	var prose strings.Builder
	for _, n := range body {
		if f, ok := n.(*ast.FencedCodeBlock); ok {
			if string(f.Language(p.src)) == "js" {
				jsFences = append(jsFences, f)
				continue
			}
			prose.WriteString(strings.Join(fenceLines(f, p.src), "\n") + "\n")
			continue
		}
		prose.WriteString(contentOf(n, p.src) + "\n")
	}
	if len(jsFences) != 1 {
		return fmt.Errorf("Token Expiry holds %d js fences; want exactly one", len(jsFences))
	}
	var got []string
	for _, l := range fenceLines(jsFences[0], p.src) {
		got = append(got, strings.TrimSpace(l))
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		return fmt.Errorf("Token Expiry js fence differs from the app.js listener:\n got: %q\nwant: %q", got, want)
	}
	text := prose.String()
	lower := strings.ToLower(text)
	for _, need := range []string{"HX-Redirect", "/auth/refresh", "web/static/js/app.js", "web/templates/profile.html"} {
		if !strings.Contains(text, need) {
			return fmt.Errorf("Token Expiry does not mention %q", need)
		}
	}
	plain := strings.Join(strings.Fields(strings.ReplaceAll(lower, "`", "")), " ")
	for _, need := range []string{"known defect", "out of scope", "does not listen for retry"} {
		if !strings.Contains(plain, need) {
			return fmt.Errorf("Token Expiry does not say %q", need)
		}
	}
	for _, bad := range []string{"base template", "replays the original request", "replays the request", "retries the request"} {
		if strings.Contains(plain, bad) {
			return fmt.Errorf("Token Expiry says %q, which the code does not do", bad)
		}
	}

	auth, err := fs.ReadFile(fsys, "internal/http/middleware/auth.go")
	if err != nil {
		return err
	}
	for _, need := range []string{`"HX-Trigger", "token-expired"`, `"HX-Redirect", "/login"`} {
		if !strings.Contains(string(auth), need) {
			return fmt.Errorf("middleware/auth.go no longer has %s: the Token Expiry drawing is stale", need)
		}
	}
	triggers, err := hxTriggerValues(fsys)
	if err != nil {
		return err
	}
	if len(triggers) != 1 || len(triggers["web/templates/profile.html"]) != 1 || triggers["web/templates/profile.html"][0] != "load" {
		return fmt.Errorf("hx-trigger attributes in web/templates are %v; the drawing expects only hx-trigger=\"load\" in profile.html", triggers)
	}
	return nil
}

func TestTokenExpiry(t *testing.T) {
	t.Parallel()

	root := os.DirFS("..")
	real := readRepo(t, "docs/04-http-layer.md")
	if err := checkTokenExpiry(real, root); err != nil {
		t.Fatalf("docs/04-http-layer.md: %v", err)
	}
	for name, doc := range map[string]string{
		"comment lines dropped from the fence": revert(t, real, "// When the server fires the token-expired event, attempt a silent refresh.\n", ""),
		"fence line changed":                   revert(t, real, "fetch('/auth/refresh', { method: 'POST' })", "fetch('/auth/refresh', { method: 'GET' })"),
		"retry-request event":                  revert(t, real, "htmx.trigger(active, 'retry')", "htmx.trigger(document.body, 'retry-request')"),
		"fence line removed":                   revert(t, real, "  } catch (_) {\n", ""),
		"base template wording":                revert(t, real, "It is not inline in the template:", "It is the base template block:"),
		"refresh replays claim":                revert(t, real, "do not rescue the original request.", "do not rescue the original request; the refresh replays the request."),
		"known defect dropped":                 revert(t, real, "This is a known defect, out of scope for this docs change: the listener", "The listener"),
		"out of scope dropped":                 revert(t, real, "known defect, out of scope for this docs change", "known defect"),
		"HX-Redirect dropped":                  strings.ReplaceAll(real, "HX-Redirect", "HX-Other"),
		"retry reaches nothing dropped":        revert(t, real, "which does not\n         listen for `retry`, so no request is replayed", "so no request is replayed"),
	} {
		if err := checkTokenExpiry(doc, root); err == nil {
			t.Errorf("%s: check passed, want failure", name)
		}
	}
	// The section's prose, fence and diagram only in a comment do not count.
	if err := checkTokenExpiry("# H\n\n### Token Expiry Handling (Client-Side)\n\n<!--\n"+real+"-->\n", root); err == nil {
		t.Error("section only in a comment: check passed, want failure")
	}
	if err := checkTokenExpiry(revert(t, real, "### Token Expiry Handling (Client-Side)", "### Elsewhere"), root); err == nil {
		t.Error("heading missing: check passed, want failure")
	}

	// Code changes under the drawing fail it.
	read := func(rel string) []byte {
		b, err := os.ReadFile(filepath.Join("..", rel))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	fsWith := func(rel, old, repl string) fs.FS {
		m := fstest.MapFS{}
		for _, r := range []string{"web/static/js/app.js", "internal/http/middleware/auth.go", "web/templates/profile.html", "web/templates/base.html"} {
			m[r] = &fstest.MapFile{Data: read(r)}
		}
		if old != "" {
			s := string(m[rel].Data)
			if strings.Count(s, old) != 1 {
				t.Fatalf("want one %q in %s", old, rel)
			}
			m[rel] = &fstest.MapFile{Data: []byte(strings.Replace(s, old, repl, 1))}
		}
		return m
	}
	if err := checkTokenExpiry(real, fsWith("", "", "")); err != nil {
		t.Fatalf("control: %v", err)
	}
	for name, fsys := range map[string]fs.FS{
		"app.js listener changed":      fsWith("web/static/js/app.js", "{ method: 'POST' }", "{ method: 'PUT' }"),
		"app.js comment changed":       fsWith("web/static/js/app.js", "attempt a silent refresh.", "attempt a refresh."),
		"auth.go stops the redirect":   fsWith("internal/http/middleware/auth.go", `"HX-Redirect", "/login"`, `"X-Other", "/login"`),
		"auth.go stops the trigger":    fsWith("internal/http/middleware/auth.go", `"HX-Trigger", "token-expired"`, `"HX-Trigger", "expired"`),
		"a new hx-trigger element":     fsWith("web/templates/profile.html", `hx-trigger="load"`, `hx-trigger="load, retry"`),
		"a second hx-trigger template": fsWith("web/templates/base.html", "<body", `<body hx-trigger="retry"`),
	} {
		if err := checkTokenExpiry(real, fsys); err == nil {
			t.Errorf("%s: check passed, want failure", name)
		}
	}
}

// ── Claims 3.8, 3.9: service methods and template files ─────────────────────

// serviceMethods returns the exported methods of each named type declared in
// the non-test files of internal/app, keyed by receiver type name.
func serviceMethods(fsys fs.FS) (map[string][]string, error) {
	files, err := goFiles(fsys, "internal/app", 0)
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for _, f := range files {
		for _, d := range f.ast.Decls {
			fd, ok := d.(*goast.FuncDecl)
			if !ok || fd.Recv == nil || len(fd.Recv.List) != 1 || !fd.Name.IsExported() {
				continue
			}
			t := fd.Recv.List[0].Type
			if st, ok := t.(*goast.StarExpr); ok {
				t = st.X
			}
			if id, ok := t.(*goast.Ident); ok {
				out[id.Name] = append(out[id.Name], fd.Name.Name)
			}
		}
	}
	for k := range out {
		sort.Strings(out[k])
	}
	return out, nil
}

var serviceNames = []string{"AuthService", "UserService", "PhotoService"}

// checkServiceMethods requires, for each service type, the one fenced block
// under its "### <Service>" heading in "## Service Layer" to list every
// exported method of that type: a line of the block whose first identifier,
// after indentation and tree drawing (├── └── │), is the method name followed
// by "(". A method only mentioned in prose inside the fence, a method of
// another service, or a method name inside a longer identifier, does not
// count.
func checkServiceMethods(doc string, fsys fs.FS) error {
	methods, err := serviceMethods(fsys)
	if err != nil {
		return err
	}
	p := parse(doc)
	layer, err := section(blocks(p), p.src, 2, "Service Layer (internal/app/)")
	if err != nil {
		return err
	}
	for _, svc := range serviceNames {
		want := methods[svc]
		if len(want) == 0 {
			return fmt.Errorf("internal/app declares no exported method on %s", svc)
		}
		body, err := section(layer, p.src, 3, svc)
		if err != nil {
			return err
		}
		fences := fencesOf(body)
		if len(fences) != 1 {
			return fmt.Errorf("%s holds %d fenced blocks; want exactly one", svc, len(fences))
		}
		listed := map[string]bool{}
		for _, l := range fenceLines(fences[0], p.src) {
			if m := serviceEntryRe.FindStringSubmatch(l); m != nil {
				listed[m[1]] = true
			}
		}
		var missing []string
		for _, m := range want {
			if !listed[m] {
				missing = append(missing, m)
			}
		}
		if len(missing) > 0 {
			return fmt.Errorf("%s block does not list %s as a method entry", svc, strings.Join(missing, ", "))
		}
	}
	return nil
}

// serviceEntryRe matches one method entry line of a service block.
var serviceEntryRe = regexp.MustCompile(`^[\s├└│─]*([A-Za-z_][A-Za-z0-9_]*)\(`)

// treePaths reads the box-free indented tree of the Template Organization
// fence: the first line is the root dir, a line ending its first field in "/"
// is a directory, and indentation (two spaces per level) nests.
func treePaths(lines []string) ([]string, error) {
	var out, stack []string
	for i, raw := range lines {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		indent := len(raw) - len(strings.TrimLeft(raw, " "))
		if indent%2 != 0 {
			return nil, fmt.Errorf("tree line %q has odd indentation", raw)
		}
		name := strings.Fields(raw)[0]
		if i == 0 {
			if !strings.HasSuffix(name, "/") {
				return nil, fmt.Errorf("tree root %q is not a directory", name)
			}
			stack = []string{strings.TrimSuffix(name, "/")}
			continue
		}
		depth := indent / 2
		if depth > len(stack) {
			return nil, fmt.Errorf("tree line %q is indented under nothing", raw)
		}
		stack = stack[:depth]
		if strings.HasSuffix(name, "/") {
			stack = append(stack, strings.TrimSuffix(name, "/"))
			continue
		}
		out = append(out, path.Join(append(append([]string{}, stack...), name)...))
	}
	return out, nil
}

// checkTemplates requires the one fence under "## Template Organization" to
// list exactly the .html files under web/templates, as full tree paths.
func checkTemplates(doc string, fsys fs.FS) error {
	var want []string
	if err := walkFiles(fsys, "web/templates", func(p string) {
		if strings.HasSuffix(p, ".html") {
			want = append(want, p)
		}
	}); err != nil {
		return err
	}
	if len(want) == 0 {
		return errors.New("web/templates holds no .html file")
	}
	sort.Strings(want)
	p := parse(doc)
	body, err := section(blocks(p), p.src, 2, "Template Organization (web/templates/)")
	if err != nil {
		return err
	}
	// The tree is the section's own fence, before its first subheading (the
	// Template Data Convention example below it is Go, not a listing).
	for i, n := range body {
		if _, ok := n.(*ast.Heading); ok {
			body = body[:i]
			break
		}
	}
	fences := fencesOf(body)
	if len(fences) != 1 {
		return fmt.Errorf("Template Organization holds %d fenced blocks; want exactly one", len(fences))
	}
	got, err := treePaths(fenceLines(fences[0], p.src))
	if err != nil {
		return err
	}
	sort.Strings(got)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		return fmt.Errorf("Template Organization lists %v; web/templates holds %v", got, want)
	}
	return nil
}

func TestServiceMethods(t *testing.T) {
	t.Parallel()

	root := os.DirFS("..")
	real := readRepo(t, "docs/04-http-layer.md")
	if err := checkServiceMethods(real, root); err != nil {
		t.Fatalf("docs/04-http-layer.md: %v", err)
	}
	methods, err := serviceMethods(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(methods["PhotoService"]) != 7 || len(methods["UserService"]) != 4 || len(methods["AuthService"]) != 11 {
		t.Errorf("service methods = %v; this test expects 11 Auth, 4 User, 7 Photo", methods)
	}
	for name, doc := range map[string]string{
		"DeleteAccount dropped":                     revert(t, real, "  └── DeleteAccount(ctx, userID) → error ", "  └── Remove(ctx, userID) → error "),
		"ChangePassword dropped":                    revert(t, real, "ChangePassword(ctx, userID, currentPassword", "Change(ctx, userID, currentPassword"),
		"Upload dropped":                            revert(t, real, "  Upload(ctx, userID, reader)", "  Send(ctx, userID, reader)"),
		"MaxBytes dropped":                          revert(t, real, "  MaxBytes() → int64\n", ""),
		"PhotoService Delete only as a longer name": revert(t, real, "  Delete(ctx, userID, photoID) → error\n", "  DeleteAll(ctx, userID, photoID) → error\n"),
		"Delete only under another service":         revert(t, revert(t, real, "  Delete(ctx, userID, photoID) → error\n", ""), "  Open(ctx, userID, photoID)", "  Open(ctx, userID, photoID)"),
		"service block in a comment":                revert(t, real, "### `PhotoService`", "<!--\n### `PhotoService`\n-->\n### `PhotoSvc`"),
		"block removed":                             revert(t, real, "### `UserService`", "### `UserSvc`"),
		"Delete only mentioned in a note":           revert(t, real, "  Delete(ctx, userID, photoID) → error\n", "  Delete is not listed here\n"),
		"Delete only in a trailing comment":         revert(t, real, "  Delete(ctx, userID, photoID) → error\n", "  MaxBytes2() → int64 // Delete(ctx, userID, photoID)\n"),
	} {
		if err := checkServiceMethods(doc, root); err == nil {
			t.Errorf("%s: check passed, want failure", name)
		}
	}
	// A method listed under the wrong service does not satisfy its own.
	moved := revert(t, real, "  Delete(ctx, userID, photoID) → error\n", "")
	moved = revert(t, moved, "  ├── GetByID(ctx, id)", "  ├── Delete(ctx, userID, photoID) → error\n  ├── GetByID(ctx, id)")
	if err := checkServiceMethods(moved, root); err == nil {
		t.Error("Delete listed under UserService only: check passed, want failure")
	}
	// A method added in code without a doc line fails (substring of another does not satisfy).
	src, err := os.ReadFile("../internal/app/user_service.go")
	if err != nil {
		t.Fatal(err)
	}
	// The fixture holds every non-test .go file of internal/app, wherever a
	// service's methods live; user_service.go is the one file mutated.
	fsys := fstest.MapFS{}
	entries, err := os.ReadDir("../internal/app")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || name == "user_service.go" {
			continue
		}
		b, err := os.ReadFile(filepath.Join("..", "internal/app", name))
		if err != nil {
			t.Fatal(err)
		}
		fsys["internal/app/"+name] = &fstest.MapFile{Data: b}
	}
	fsys["internal/app/user_service.go"] = &fstest.MapFile{Data: src}
	// The fixture is not partial: it declares the same methods as the repo.
	full, err := serviceMethods(fsys)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(full, methods) {
		t.Fatalf("fixture methods = %v; repo methods = %v", full, methods)
	}
	if err := checkServiceMethods(real, fsys); err != nil {
		t.Fatalf("control: unmutated fixture: %v", err)
	}
	fsys["internal/app/user_service.go"] = &fstest.MapFile{Data: append(src, []byte("\nfunc (s *UserService) Delete(ctx context.Context) error { return nil }\n")...)}
	err = checkServiceMethods(real, fsys)
	if err == nil {
		t.Fatal("UserService.Delete added without a doc line: check passed, want failure")
	}
	if !strings.Contains(err.Error(), "UserService") || !strings.Contains(err.Error(), "Delete") {
		t.Errorf("UserService.Delete added: error %q does not name UserService and Delete", err)
	}
}

func TestTemplates(t *testing.T) {
	t.Parallel()

	root := os.DirFS("..")
	real := readRepo(t, "docs/04-http-layer.md")
	if err := checkTemplates(real, root); err != nil {
		t.Fatalf("docs/04-http-layer.md: %v", err)
	}
	for name, doc := range map[string]string{
		"profile.html dropped":           revert(t, real, "  profile.html                \u2014 profile: change password, active sessions, delete account\n", ""),
		"photo-gallery dropped":          revert(t, real, "    photo-gallery.html        \u2014 photo gallery with delete buttons (for initial load + HTMX swaps)\n", ""),
		"template under wrong dir":       revert(t, real, "    verify-email.html         \u2014", "    verify-email.htm          \u2014"),
		"listed twice":                   revert(t, real, "  base.html ", "  profile.html\n  base.html "),
		"file listed at the wrong level": revert(t, real, "  profile.html ", "    profile.html "),
		"extra file":                     revert(t, real, "  base.html ", "  extra.html\n  base.html "),
		"fence in a comment":             "# H\n\n## Template Organization (`web/templates/`)\n\n<!--\n```\nweb/templates/\n  base.html\n```\n-->\n",
		"heading missing":                "# H\n\nText.\n",
	} {
		if err := checkTemplates(doc, root); err == nil {
			t.Errorf("%s: check passed, want failure", name)
		}
	}
	// A template added on disk without a doc line fails.
	fsys := fstest.MapFS{}
	if err := walkFiles(root, "web/templates", func(p string) { fsys[p] = &fstest.MapFile{Data: []byte("x")} }); err != nil {
		t.Fatal(err)
	}
	if err := checkTemplates(real, fsys); err != nil {
		t.Fatalf("control: %v", err)
	}
	fsys["web/templates/partials/new.html"] = &fstest.MapFile{Data: []byte("x")}
	if err := checkTemplates(real, fsys); err == nil {
		t.Error("new template without a doc line: check passed, want failure")
	}
}

// TestDocsMatchCodeBadFixtures is claim 3.10: each new check rejects a doc
// that holds its facts only where a reader does not see them as content: in
// an HTML comment, a heading (every line of the section as a heading), an
// empty list item, a second (wrong) section, or an inline comment inside a
// table row.
func TestDocsMatchCodeBadFixtures(t *testing.T) {
	t.Parallel()

	root := os.DirFS("..")
	real := readRepo(t, "docs/04-http-layer.md")
	type check struct {
		name  string
		level int
		head  string // heading text as written in the doc
		run   func(doc string) error
	}
	checks := []check{
		{"routes", 2, "Router Layout (`internal/http/router.go`)", func(d string) error { return checkRoutes(d, root) }},
		{"handler rows", 2, "Handler Responsibilities (`internal/http/handlers/`)", func(d string) error { return checkHandlerRows(d, root) }},
		{"error row", 3, "Error Responses", checkErrorRow},
		{"token expiry", 3, "Token Expiry Handling (Client-Side)", func(d string) error { return checkTokenExpiry(d, root) }},
		{"service methods", 2, "Service Layer (`internal/app/`)", func(d string) error { return checkServiceMethods(d, root) }},
		{"templates", 2, "Template Organization (`web/templates/`)", func(d string) error { return checkTemplates(d, root) }},
		{"upload section", 2, "Photo upload", func(d string) error { return checkUploadSection(d, root) }},
		{"upload truth", 2, "Photo upload", func(d string) error { return checkUploadTruth(d, root) }},
	}
	for _, c := range checks {
		prefix := strings.Repeat("#", c.level) + " " + c.head + "\n"
		i := strings.Index(real, prefix)
		if i < 0 {
			t.Fatalf("%s: heading %q not found", c.name, prefix)
		}
		rest := real[i+len(prefix):]
		// The section runs to the next heading of the same or a higher level.
		end := len(rest)
		for _, m := range regexp.MustCompile(`(?m)^#{1,`+strconv.Itoa(c.level)+`} `).FindAllStringIndex(rest, -1) {
			end = m[0]
			break
		}
		content := rest[:end]
		before, after := real[:i], rest[end:]
		// Every line of the section turned into a heading below it: the
		// facts stay in the section, but only as labels, never as content.
		var headingOnly strings.Builder
		for _, l := range strings.Split(content, "\n") {
			if strings.TrimSpace(l) == "" {
				headingOnly.WriteString("\n")
				continue
			}
			headingOnly.WriteString("###### " + strings.TrimSpace(l) + "\n\n")
		}
		if err := c.run(real); err != nil {
			t.Fatalf("%s: control: %v", c.name, err)
		}
		for name, doc := range map[string]string{
			"all content in an HTML comment":   before + prefix + "<!--\n" + strings.ReplaceAll(content, "-->", "") + "-->\n" + after,
			"content in a block quote":         before + prefix + "> " + strings.ReplaceAll(strings.TrimRight(content, "\n"), "\n", "\n> ") + "\n" + after,
			"content in an empty list item":    before + prefix + "-\n" + after,
			"content only in headings":         before + prefix + "\n" + headingOnly.String() + after,
			"section emptied":                  before + prefix + "\nText.\n\n" + after,
			"content under the wrong heading":  before + strings.Repeat("#", c.level) + " Elsewhere\n" + content + after,
			"content moved to a later section": before + prefix + "\nText.\n\n" + after + "\n" + strings.Repeat("#", c.level) + " Extra\n\n" + content,
			"duplicate heading":                real + "\n" + prefix + "\nText.\n",
		} {
			if err := c.run(doc); err == nil {
				t.Errorf("%s / %s: check passed, want failure", c.name, name)
			}
		}
	}
}

// ── docs/05-infrastructure.md against the Dockerfile and the Makefile ──────

var (
	uidRe  = regexp.MustCompile(`(?i)\b(UID|GID)\s*[:=]?\s*(\d+)`)
	userRe = regexp.MustCompile(`(?i)\bUSER\s+(\d+)(?::(\d+))?`)
	// idPairRe finds a numeric uid:gid pair by its shape alone, so a pair
	// with no UID, GID or USER keyword (`65532:65532`, `--user 1000:1000`)
	// is checked too; idPairs drops a pair that is part of a larger token.
	idPairRe = regexp.MustCompile(`\d+:\d+`)
	// userValueRe is a Docker user flag's numeric argument once the
	// shell has removed its quotes: UID or UID:GID.
	userValueRe = regexp.MustCompile(`^(\d+)(?::(\d+))?$`)
	entryRe     = regexp.MustCompile(`\bENTRYPOINT\s*(\[[^\]]*\])`)
	// imageRefRe matches an image reference repo:tag as a whole word: a
	// lowercase repository path not preceded by a path, URL or option
	// character, and the full tag up to its last word character, so
	// light-party:prod-old is read as tag prod-old, never as prod.
	imageRefRe = regexp.MustCompile(`(?:^|[^\w./:@$-])([a-z](?:[a-z0-9._/-]*[a-z0-9])?):(\w(?:[\w.-]*\w)?)`)
	makeWordRe = regexp.MustCompile(`(?:^|[^\w.-])make[ \t]+([A-Za-z](?:[\w./-]*\w)?)`)
	makeVarRe  = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)\s*:?=\s*(.*?)\s*$`)
	// makeRuleRe matches a rule line at column 0: its target list (literal
	// names or variable references such as $(DAISYUI)) before a single ':'.
	// Special targets (.PHONY and the like) start with '.' and are not targets.
	makeRuleRe = regexp.MustCompile(`^([^\s.:=#][^:=]*?)\s*:(?:[^=]|$)`)
	makeRefRe  = regexp.MustCompile(`\$\(([A-Za-z_][A-Za-z0-9_]*)\)`)
	absPathRe  = regexp.MustCompile(`(?:^|[^\w./-])(/[\w-][\w.-]*(?:/[\w.-]+)*)`)
	workdirRe  = regexp.MustCompile(`\bWORKDIR\s+(\S+)`)
)

// entry is one piece of text a reader sees: the rendered text of one inline
// block (a paragraph, a list item's text, a table cell), its code spans,
// emphasis and link text joined in reading order and a soft line break read
// as a space, or one line of a code block. spans holds the byte ranges of
// the code spans inside text. cont is true for a code line ending in an
// unescaped backslash that the next line of its block continues.
type entry struct {
	text  string
	spans [][2]int
	cont  bool
}

// htmlCommentRe matches one HTML comment; an unclosed one runs to the end.
var htmlCommentRe = regexp.MustCompile(`(?s)<!--.*?(?:-->|$)`)

// lineOf returns the 1-based line of byte offset off in src.
func lineOf(src []byte, off int) int {
	return 1 + strings.Count(string(src[:min(off, len(src))]), "\n")
}

// htmlBlockText returns the source of an HTML block, the offset it starts
// at (-1 when it holds no line) and what is left once its HTML comments are
// stripped, trimmed. A comment that opens a line makes CommonMark read the
// whole line as an HTML block, so text after the comment lands here.
func htmlBlockText(t *ast.HTMLBlock, src []byte) (raw string, start int, rest string) {
	var b strings.Builder
	start = -1
	lines := t.Lines()
	for i := 0; i < lines.Len(); i++ {
		seg := lines.At(i)
		if start < 0 {
			start = seg.Start
		}
		b.Write(seg.Value(src))
	}
	if t.HasClosure() {
		if start < 0 {
			start = t.ClosureLine.Start
		}
		closure := t.ClosureLine
		b.Write(closure.Value(src))
	}
	raw = b.String()
	return raw, start, strings.TrimSpace(htmlCommentRe.ReplaceAllString(raw, ""))
}

// htmlTagRe matches the start of an HTML tag, declaration or processing
// instruction.
var htmlTagRe = regexp.MustCompile(`<[A-Za-z/!?]`)

// htmlBlockVisible returns the text a reader sees in an HTML block: what is
// left once its comments are stripped, whitespace squeezed. CommonMark
// renders an HTML block as it stands, so that text is literal: a `##` after
// a leading comment stays the characters `##`, never a heading, and it is
// never parsed as Markdown. ok is false when HTML other than comments is
// left, which a reader sees rendered and checkNoRawHTML fails.
func htmlBlockVisible(t *ast.HTMLBlock, src []byte) (text string, ok bool) {
	_, start, rest := htmlBlockText(t, src)
	if start < 0 {
		return "", true
	}
	if htmlTagRe.MatchString(rest) {
		return "", false
	}
	return infraNormalizeSpace(rest), true
}

// checkNoRawHTML fails every HTML block and inline raw HTML under top,
// headings and table cells included, that is not only HTML comments. A
// reader sees rendered HTML that the collector cannot read, so the doc may
// hold comments only. Text left after an HTML block's comments is literal
// text the collector reads, as every other visible text; it fails here
// only if HTML other than comments is left.
func checkNoRawHTML(top []ast.Node, src []byte, bad func(string, ...any)) {
	report := func(start int, raw string) {
		bad("doc line %d holds raw HTML %q; docs/05 may hold HTML comments only, write the text as Markdown", lineOf(src, start), strings.TrimSpace(raw))
	}
	for _, n := range top {
		_ = ast.Walk(n, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
			if !entering {
				return ast.WalkContinue, nil
			}
			switch t := n.(type) {
			case *ast.HTMLBlock:
				if _, ok := htmlBlockVisible(t, src); !ok {
					raw, start, _ := htmlBlockText(t, src)
					report(start, raw)
				}
			case *ast.RawHTML:
				segs := t.Segments
				if segs.Len() == 0 {
					return ast.WalkContinue, nil
				}
				var b strings.Builder
				for i := 0; i < segs.Len(); i++ {
					seg := segs.At(i)
					b.Write(seg.Value(src))
				}
				raw := b.String()
				if !strings.HasPrefix(raw, "<!--") || !strings.HasSuffix(raw, "-->") {
					report(segs.At(0).Start, raw)
				}
			}
			return ast.WalkContinue, nil
		})
	}
}

// collector gathers the entries a reader sees in a document. Headings
// contribute nothing; raw HTML contributes nothing, and checkNoRawHTML fails
// any that is not only comments. Text after an HTML block's comments is
// collected as the literal text a reader sees, never parsed as Markdown.
type collector struct {
	src []byte
	out []entry
}

// inline renders the inline children of n into e.
func (c *collector) inline(n ast.Node, e *entry, b *strings.Builder) {
	for ch := n.FirstChild(); ch != nil; ch = ch.NextSibling() {
		switch t := ch.(type) {
		case *ast.RawHTML:
		case *ast.Text:
			b.Write(t.Value(c.src))
			switch {
			case t.HardLineBreak():
				b.WriteByte('\n')
			case t.SoftLineBreak():
				b.WriteByte(' ')
			}
		case *ast.String:
			b.Write(t.Value)
		case *ast.CodeSpan:
			start := b.Len()
			b.WriteString(textOf(t, c.src))
			e.spans = append(e.spans, [2]int{start, b.Len()})
		case *ast.AutoLink:
			b.Write(t.Label(c.src))
		default:
			c.inline(ch, e, b)
		}
	}
}

func (c *collector) node(n ast.Node) {
	switch t := n.(type) {
	case *ast.Heading:
	case *ast.HTMLBlock:
		// Text a reader sees after a leading comment renders literally
		// (a `##` there is no heading), so it is collected as it stands,
		// like every other visible text.
		if text, ok := htmlBlockVisible(t, c.src); ok && text != "" {
			c.out = append(c.out, entry{text: text})
		}
	case *ast.Paragraph, *ast.TextBlock, *east.TableCell:
		var e entry
		var b strings.Builder
		c.inline(n, &e, &b)
		if e.text = b.String(); e.text != "" {
			c.out = append(c.out, e)
		}
	case *ast.CodeBlock, *ast.FencedCodeBlock:
		// A code line ending in a backslash continues on the next line
		// of the same block, as the shell reads it; logicalLines joins it.
		lines := t.Lines()
		for i := 0; i < lines.Len(); i++ {
			seg := lines.At(i)
			text := strings.TrimRight(string(seg.Value(c.src)), "\r\n")
			c.out = append(c.out, entry{text: text, cont: i+1 < lines.Len() && continues(text)})
		}
	default:
		for ch := n.FirstChild(); ch != nil; ch = ch.NextSibling() {
			c.node(ch)
		}
	}
}

// visibleEntries returns the entries a reader sees under nodes.
func visibleEntries(nodes []ast.Node, src []byte) []entry {
	c := &collector{src: src}
	for _, n := range nodes {
		c.node(n)
	}
	return c.out
}

// visible returns the text of each entry a reader sees under nodes.
func visible(nodes []ast.Node, src []byte) []string {
	var out []string
	for _, e := range visibleEntries(nodes, src) {
		out = append(out, e.text)
	}
	return out
}

// idPairs returns each numeric uid:gid pair in s that stands as its own
// token: a pair inside a host:port, version, time or longer colon list
// (h:5432, 1.2:3, 1:2:3) is not a user ID.
func idPairs(s string) []string {
	var out []string
	for _, r := range idPairRe.FindAllStringIndex(s, -1) {
		if r[0] > 0 && (strings.ContainsRune(".:/@-", rune(s[r[0]-1])) || isWordByte(s[r[0]-1])) {
			continue
		}
		if r[1] < len(s) && (s[r[1]] == ':' || isWordByte(s[r[1]]) ||
			s[r[1]] == '.' && r[1]+1 < len(s) && isWordByte(s[r[1]+1])) {
			continue
		}
		out = append(out, s[r[0]:r[1]])
	}
	return out
}

// dockerUserValues returns the UID and GID ("" when absent) of each Docker
// user flag in the command line s, and s with every user flag and publish
// flag (and its argument) blanked, so the keyword and bare-pair rules
// neither read a user flag twice nor read a published port mapping as a
// uid:gid pair. Flags are read from s's shell words (quotes removed), by
// Docker's flag grammar: --user X, --user=X, -u X, -u=X, -uX, and the same
// forms of --publish and -p. A user value that is not UID or UID:GID once
// trailing prose punctuation is trimmed (a name, $(id -u)) is not compared.
func dockerUserValues(s string) (users [][2]string, rest string) {
	b := []byte(s)
	blank := func(w shellWord) {
		for i := w.start; i < w.end; i++ {
			b[i] = ' '
		}
	}
	words := shellWords(s)
	for i := 0; i < len(words); i++ {
		w := words[i]
		v, attached, isUser := flagArg(w.text, "--user", "-u")
		_, pubAttached, isPublish := flagArg(w.text, "--publish", "-p")
		if !isUser && !isPublish {
			continue
		}
		blank(w)
		if !attached && !pubAttached && i+1 < len(words) {
			i++
			v = words[i].text
			blank(words[i])
		}
		if !isUser {
			continue
		}
		if m := userValueRe.FindStringSubmatch(strings.TrimRight(v, ".,")); m != nil {
			users = append(users, [2]string{m[1], m[2]})
		}
	}
	return users, string(b)
}

// goBuildOutputs returns the -o output of each `go build` in the command
// line s, read from its shell words (quotes removed): -o X, -o=X, --o X or
// --o=X, as Go's flag package accepts them.
func goBuildOutputs(s string) []string {
	var out []string
	words := shellWords(s)
	for i := 0; i+1 < len(words); i++ {
		if words[i].text != "go" || words[i+1].text != "build" {
			continue
		}
		for j := i + 2; j < len(words); j++ {
			w := words[j].text
			if strings.HasPrefix(w, "--") {
				w = w[1:]
			}
			switch {
			case w == "-o" && j+1 < len(words):
				out = append(out, words[j+1].text)
			case strings.HasPrefix(w, "-o="):
				out = append(out, w[len("-o="):])
			default:
				continue
			}
			break
		}
	}
	return out
}

// flagArg reports whether word is the flag long or short, and returns the
// value attached to it (--user=X, -u=X, -uX); attached is false when the
// value is the next word.
func flagArg(word, long, short string) (value string, attached, ok bool) {
	switch {
	case word == long || word == short:
		return "", false, true
	case strings.HasPrefix(word, long+"="):
		return word[len(long)+1:], true, true
	case strings.HasPrefix(word, short):
		return strings.TrimPrefix(word[len(short):], "="), true, true
	}
	return "", false, false
}

// shellWord is one word of a command line after quote removal, and the
// byte range [start, end) of its source.
type shellWord struct {
	text       string
	start, end int
}

// shellWords splits s into words as a POSIX shell does: unquoted blanks and
// the operators ;&|()<> end a word; single quotes keep their contents
// literally; double quotes keep theirs but for a backslash before $ ` " \
// or a newline; an unquoted backslash keeps the next byte; and the quotes
// are removed. Docs prose is read the same way with two allowances, so
// English text does not swallow the words after it: an apostrophe between
// two letters (doesn't) is a letter, and a quote never closed is literal.
func shellWords(s string) []shellWord {
	var out []shellWord
	var b strings.Builder
	start := -1
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || strings.IndexByte(";&|()<>", c) >= 0 {
			if start >= 0 {
				out = append(out, shellWord{b.String(), start, i})
				b.Reset()
				start = -1
			}
			continue
		}
		if start < 0 {
			start = i
		}
		switch c {
		case '\\':
			if i+1 < len(s) {
				i++
			}
			b.WriteByte(s[i])
		case '\'':
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 || i > 0 && i+1 < len(s) && isLetterByte(s[i-1]) && isLetterByte(s[i+1]) {
				b.WriteByte(c)
				continue
			}
			b.WriteString(s[i+1 : i+1+j])
			i += 1 + j
		case '"':
			var q strings.Builder
			k := i + 1
			for ; k < len(s) && s[k] != '"'; k++ {
				if s[k] == '\\' && k+1 < len(s) && strings.IndexByte("$`\"\\\n", s[k+1]) >= 0 {
					k++
					if s[k] == '\n' {
						continue
					}
				}
				q.WriteByte(s[k])
			}
			if k >= len(s) {
				b.WriteByte(c)
				continue
			}
			b.WriteString(q.String())
			i = k
		default:
			b.WriteByte(c)
		}
	}
	if start >= 0 {
		out = append(out, shellWord{b.String(), start, len(s)})
	}
	return out
}

// logicalLines returns the text of each entry, a code line that ends in an
// unescaped backslash joined with the line after it (the backslash and
// newline removed), as the shell reads a continued command.
func logicalLines(entries []entry) []string {
	var out []string
	var b strings.Builder
	for _, e := range entries {
		if e.cont {
			b.WriteString(e.text[:len(e.text)-1])
			continue
		}
		b.WriteString(e.text)
		out = append(out, b.String())
		b.Reset()
	}
	return out
}

// continues reports whether a code line ends in an unescaped backslash.
func continues(line string) bool {
	n := len(line) - len(strings.TrimRight(line, `\`))
	return n%2 == 1
}

func isLetterByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

func isWordByte(b byte) bool {
	return b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

// makeCommands returns the targets of the `make <target>` commands in e. A
// code span holding only `make` names the tool, not a command, so a word
// after it (as in "`make` `bash`") is not a target.
func makeCommands(e entry) []string {
	var out []string
	for _, r := range makeWordRe.FindAllStringSubmatchIndex(e.text, -1) {
		mk := r[0] + strings.Index(e.text[r[0]:r[2]], "make")
		if slices.ContainsFunc(e.spans, func(s [2]int) bool { return s[0] == mk && s[1] == mk+len("make") }) {
			continue
		}
		out = append(out, e.text[r[2]:r[3]])
	}
	return out
}

// infraCodeSpans returns the text of each code span under n.
func infraCodeSpans(n ast.Node, src []byte) []string {
	var out []string
	_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if s, ok := c.(*ast.CodeSpan); ok && entering {
			out = append(out, textOf(s, src))
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	return out
}

// infraDockerFacts are the values the Dockerfile fixes.
type infraDockerFacts struct {
	images     map[string]string // FROM repo -> tag
	uid, gid   string
	entrypoint []string
	buildOut   []string // every `go build -o` output path
	// The runtime (last) stage: its WORKDIR, the binary ENTRYPOINT runs
	// (resolved against that WORKDIR) and every path it copies into.
	workdir      string
	workdirs     []string // every stage's WORKDIR
	binary       string
	runtimePaths []string
}

// infraJoinContinuations folds backslash-continued lines into one.
func infraJoinContinuations(s string) string { return strings.ReplaceAll(s, "\\\n", " ") }

func parseInfraDockerfile(src string) (infraDockerFacts, error) {
	d := infraDockerFacts{images: map[string]string{}, workdir: "/"}
	var copies []string
	resolve := func(p string) string {
		if strings.HasPrefix(p, "/") {
			return path.Clean(p)
		}
		return path.Join(d.workdir, p)
	}
	for _, line := range strings.Split(infraJoinContinuations(src), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || strings.HasPrefix(f[0], "#") {
			continue
		}
		switch strings.ToUpper(f[0]) {
		case "FROM":
			d.workdir, copies = "/", nil
			for _, a := range f[1:] {
				if strings.HasPrefix(a, "--") {
					continue
				}
				// An image pinned by digest (repo:tag@sha256:...) is
				// compared by its tag; the digest is not a tag.
				a, _, _ = strings.Cut(a, "@")
				repo, tag := a, "latest"
				if i := strings.LastIndex(a, ":"); i > strings.LastIndex(a, "/") {
					repo, tag = a[:i], a[i+1:]
				}
				d.images[repo] = tag
				break
			}
		case "USER":
			d.uid, d.gid, _ = strings.Cut(f[1], ":")
		case "WORKDIR":
			d.workdir = resolve(f[1])
			d.workdirs = append(d.workdirs, d.workdir)
		case "COPY", "ADD":
			copies = append(copies, resolve(f[len(f)-1]))
		case "ENTRYPOINT":
			if err := json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), f[0]))), &d.entrypoint); err != nil {
				return d, fmt.Errorf("Dockerfile ENTRYPOINT is not exec form: %w", err)
			}
		case "RUN":
			d.buildOut = append(d.buildOut, goBuildOutputs(line)...)
		}
	}
	switch {
	case len(d.images) == 0:
		return d, errors.New("Dockerfile has no FROM")
	case d.uid == "":
		return d, errors.New("Dockerfile has no USER")
	case len(d.entrypoint) == 0:
		return d, errors.New("Dockerfile has no ENTRYPOINT")
	}
	d.binary = resolve(d.entrypoint[0])
	d.runtimePaths = append([]string{d.workdir, d.binary}, copies...)
	return d, nil
}

// infraMakeFacts are the targets of a Makefile and their expanded recipes.
type infraMakeFacts struct {
	order   []string
	recipes map[string][]string // target -> recipe lines, variables expanded, @-+ stripped
}

func infraNormalizeSpace(s string) string { return strings.Join(strings.Fields(s), " ") }

func parseInfraMakefile(src string) (infraMakeFacts, error) {
	m := infraMakeFacts{recipes: map[string][]string{}}
	vars := map[string]string{}
	type rawRule struct {
		name  string
		lines []string
	}
	var rules []rawRule
	current := -1
	for _, line := range strings.Split(infraJoinContinuations(src), "\n") {
		switch {
		case strings.HasPrefix(line, "\t"):
			if current >= 0 {
				rules[current].lines = append(rules[current].lines, line)
			}
		case strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#"):
		default:
			current = -1
			if v := makeVarRe.FindStringSubmatch(line); v != nil {
				vars[v[1]] = v[2]
			} else if r := makeRuleRe.FindStringSubmatch(line); r != nil {
				rules = append(rules, rawRule{name: r[1]})
				current = len(rules) - 1
			}
		}
	}
	expand := func(s string) string {
		for range 8 {
			next := makeRefRe.ReplaceAllStringFunc(s, func(ref string) string {
				if v, ok := vars[makeRefRe.FindStringSubmatch(ref)[1]]; ok {
					return v
				}
				return ref
			})
			if next == s {
				break
			}
			s = next
		}
		return s
	}
	for _, r := range rules {
		for _, name := range strings.Fields(expand(r.name)) {
			if _, seen := m.recipes[name]; !seen {
				m.order = append(m.order, name)
				m.recipes[name] = nil
			}
			for _, l := range r.lines {
				l = strings.TrimLeft(infraNormalizeSpace(expand(l)), "@-+ ")
				if l != "" {
					m.recipes[name] = append(m.recipes[name], l)
				}
			}
		}
	}
	if len(m.order) == 0 {
		return m, errors.New("Makefile defines no targets")
	}
	return m, nil
}

// devOnly reports whether a recipe line of the target runs docker compose
// anywhere in it (after a shell setup command, a `&&` or a `;` too), i.e.
// needs the dev stack. Lines are compared by command words, not a prefix.
func (m infraMakeFacts) devOnly(target string) bool {
	for _, l := range m.recipes[target] {
		words := commandTokens(strings.NewReplacer(";", " ; ", "&&", " && ", "||", " || ", "(", " ( ", ")", " ) ").Replace(l))
		for i, w := range words {
			if w == "docker-compose" || (w == "docker" && i+1 < len(words) && words[i+1] == "compose") {
				return true
			}
		}
	}
	return false
}

// devOnlyTargets returns every target devOnly reports.
func (m infraMakeFacts) devOnlyTargets() []string {
	var out []string
	for _, t := range m.order {
		if m.devOnly(t) {
			out = append(out, t)
		}
	}
	return out
}

// namesWord reports whether text names word as a whole word: not inside a
// longer name (dev-up is not dev, migrate-down-all is not migrate-down).
func namesWord(text, word string) bool {
	re := regexp.MustCompile(`(?:^|[^\w/-])` + regexp.QuoteMeta(word) + `(?:$|[^\w/-])`)
	return re.MatchString(text)
}

// all returns every recipe line of every target.
func (m infraMakeFacts) all() []string {
	var out []string
	for _, t := range m.order {
		out = append(out, m.recipes[t]...)
	}
	return out
}

// commandTokens splits a command into its words, each stripped of the shell
// quotes around it.
func commandTokens(s string) []string {
	f := strings.Fields(s)
	for i, w := range f {
		f[i] = strings.Trim(w, `'"`)
	}
	return f
}

// tokenMatch reports whether a span word equals a recipe word. A span that
// is one word alone may also name a path piece of a recipe word, cut at a
// '/': its trailing file name (daisyui.mjs of web/static/css/daisyui.mjs) or,
// when it ends in '/', its leading directory. A piece never splits a word
// elsewhere, so `.` is not `./cmd` and `./cmd/app` is not `./cmd/appx`.
func tokenMatch(word, span string, alone bool) bool {
	if word == span {
		return true
	}
	if !alone || span == "" {
		return false
	}
	return strings.HasSuffix(word, "/"+span) || (strings.HasSuffix(span, "/") && strings.HasPrefix(word, span))
}

// pieceOf reports whether span is a piece of one of the recipe lines, by
// whole command words: each run of words between "…" appears as consecutive
// words of the line, the runs in order.
func pieceOf(lines []string, span string) bool {
	var parts [][]string
	for _, p := range strings.Split(span, "…") {
		if t := commandTokens(p); len(t) > 0 {
			parts = append(parts, t)
		}
	}
	alone := len(parts) == 1 && len(parts[0]) == 1
	for _, l := range lines {
		words := commandTokens(l)
		pos, ok := 0, true
		for _, p := range parts {
			at := -1
			for i := pos; i+len(p) <= len(words) && at < 0; i++ {
				all := true
				for j, w := range p {
					if !tokenMatch(words[i+j], w, alone) {
						all = false
						break
					}
				}
				if all {
					at = i
				}
			}
			if at < 0 {
				ok = false
				break
			}
			pos = at + len(p)
		}
		if ok && len(parts) > 0 {
			return true
		}
	}
	return false
}

// checkMakeRows reads the table rows under nodes: each row's first cell names
// make targets, each code span of its second cell is a piece of those targets'
// recipes. It returns the targets documented.
func checkMakeRows(nodes []ast.Node, src []byte, m infraMakeFacts, bad func(string, ...any)) map[string]bool {
	documented := map[string]bool{}
	for _, n := range nodes {
		_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
			row, ok := c.(*east.TableRow)
			if !ok || !entering {
				return ast.WalkContinue, nil
			}
			var cells []ast.Node
			for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
				cells = append(cells, cell)
			}
			if len(cells) < 2 {
				bad("Makefile table row %q has no command cell", textOf(row, src))
				return ast.WalkSkipChildren, nil
			}
			var targets []string
			args := map[string]string{}
			for _, span := range infraCodeSpans(cells[0], src) {
				f := strings.Fields(span)
				if len(f) > 0 && f[0] == "make" {
					f = f[1:]
				}
				if len(f) == 0 {
					continue
				}
				if _, ok := m.recipes[f[0]]; !ok {
					bad("doc documents make target %q, the Makefile defines no such target", f[0])
					continue
				}
				documented[f[0]] = true
				targets = append(targets, f[0])
				for _, a := range f[1:] {
					if k, v, ok := strings.Cut(a, "="); ok {
						args[k] = v
					}
				}
			}
			if len(targets) == 0 {
				bad("Makefile table row %q names no make target in a code span", textOf(cells[0], src))
				return ast.WalkSkipChildren, nil
			}
			var lines []string
			for _, t := range targets {
				for _, l := range m.recipes[t] {
					for k, v := range args {
						l = strings.ReplaceAll(l, "$("+k+")", v)
					}
					lines = append(lines, l)
				}
			}
			for _, span := range infraCodeSpans(cells[1], src) {
				if !pieceOf(lines, span) {
					bad("doc shows %q for make %s, which is not part of the Makefile recipe %q", span, strings.Join(targets, "/"), lines)
				}
			}
			return ast.WalkSkipChildren, nil
		})
	}
	return documented
}

// checkInfraCode requires docs/05 to agree with the Dockerfile and the
// Makefile it is given: every UID/GID/USER, image tag, ENTRYPOINT, build
// output path and `make <target>` a reader sees equals the value derived from
// them, the Makefile section documents every target, the .dockerignore
// section links the file instead of copying it, and the production checklist
// names no dev-only target and shows exactly the checklist items given.
// Headings and HTML comments show nothing.
func checkInfraCode(doc, dockerfile, makefile string, checklist []checklistItem) error {
	d, err := parseInfraDockerfile(dockerfile)
	if err != nil {
		return err
	}
	m, err := parseInfraMakefile(makefile)
	if err != nil {
		return err
	}
	var problems []string
	bad := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	p := parseGFM(doc)
	top := blocks(p)
	checkNoRawHTML(top, p.src, bad)
	entries := visibleEntries(top, p.src)

	makeImages := map[string]bool{}
	var makeBuildOut []string
	for _, l := range m.all() {
		for _, a := range imageRefRe.FindAllStringSubmatch(l, -1) {
			makeImages[a[1]+":"+a[2]] = true
		}
		makeBuildOut = append(makeBuildOut, goBuildOutputs(l)...)
	}
	// A `go build -o` the doc shows is owned by the file that runs it: under
	// ## Docker the Dockerfile builds, anywhere else a reader builds on the
	// host through the Makefile. Each is compared with its own owner only.
	dockerBody, dockerErr := section(top, p.src, 2, "Docker")
	foundDocker := dockerErr == nil
	if !foundDocker {
		bad("%v", dockerErr)
	}
	var hostNodes []ast.Node
	for _, n := range top {
		if !slices.Contains(dockerBody, n) {
			hostNodes = append(hostNodes, n)
		}
	}
	checkBuildOut := func(nodes []ast.Node, want []string, owner string) {
		for _, e := range logicalLines(visibleEntries(nodes, p.src)) {
			for _, o := range goBuildOutputs(e) {
				if !slices.Contains(want, o) {
					bad("doc says go build -o %s, the %s builds to %q", o, owner, want)
				}
			}
		}
	}
	checkBuildOut(dockerBody, d.buildOut, "Dockerfile")
	checkBuildOut(hostNodes, makeBuildOut, "Makefile")

	// The runtime image's layout is owned by the Dockerfile's last stage:
	// every path under its WORKDIR the Docker section shows is that WORKDIR,
	// the binary ENTRYPOINT runs, or a COPY destination (or inside one that
	// is a directory), and the section states where the binary is.
	showsBinary := false
	for _, e := range visible(dockerBody, p.src) {
		for _, w := range workdirRe.FindAllStringSubmatch(e, -1) {
			if !slices.Contains(d.workdirs, path.Clean(w[1])) {
				bad("doc says WORKDIR %s, the Dockerfile's WORKDIRs are %q", w[1], d.workdirs)
			}
		}
		for _, a := range absPathRe.FindAllStringSubmatch(e, -1) {
			got := path.Clean(a[1])
			if got == d.binary {
				showsBinary = true
			}
			if got != d.workdir && !strings.HasPrefix(got, d.workdir+"/") {
				continue
			}
			ok := slices.Contains(d.runtimePaths, got)
			for _, c := range d.runtimePaths[2:] {
				ok = ok || (c != d.binary && strings.HasPrefix(got, c+"/"))
			}
			if !ok {
				bad("doc says runtime path %s, the Dockerfile's runtime stage has only %q (binary %s)", got, d.runtimePaths, d.binary)
			}
		}
	}
	if foundDocker && !showsBinary {
		bad("## Docker does not state the runtime binary path %s (WORKDIR %s + ENTRYPOINT %q)", d.binary, d.workdir, d.entrypoint)
	}
	// User values are read per logical line: a code line ending in a
	// backslash continues on the next, as the shell joins them, so a flag
	// and its argument on two lines are read as one command.
	for _, e := range logicalLines(entries) {
		for _, u := range uidRe.FindAllStringSubmatch(e, -1) {
			want := d.uid
			if strings.EqualFold(u[1], "GID") {
				want = d.gid
			}
			if u[2] != want {
				bad("doc says %s %s, the Dockerfile USER sets %q", u[1], u[2], want)
			}
		}
		users, rest := dockerUserValues(e)
		for _, u := range users {
			if u[0] != d.uid || (u[1] != "" && u[1] != d.gid) {
				bad("doc says docker user flag %s:%s, the Dockerfile USER is %s:%s (UID %s)", u[0], u[1], d.uid, d.gid, d.uid)
			}
		}
		for _, u := range userRe.FindAllStringSubmatch(rest, -1) {
			if u[1] != d.uid || (u[2] != "" && u[2] != d.gid) {
				bad("doc says USER %s:%s, the Dockerfile USER is %s:%s", u[1], u[2], d.uid, d.gid)
			}
		}
		for _, pr := range idPairs(rest) {
			if pr != d.uid+":"+d.gid {
				bad("doc says user %s, the Dockerfile USER is %s:%s", pr, d.uid, d.gid)
			}
		}
	}
	for _, en := range entries {
		e := en.text
		// Every image reference is owned by one file: a repository the
		// Dockerfile builds FROM takes its tag from there; any other image
		// must be one a Makefile recipe names. An image neither defines
		// (an alternative base, a suffixed or renamed app tag) fails.
		for _, r := range imageRefRe.FindAllStringSubmatch(e, -1) {
			repo, tag := r[1], r[2]
			if want, ok := d.images[repo]; ok {
				if tag != want {
					bad("doc says base image %s:%s, the Dockerfile uses %s:%s", repo, tag, repo, want)
				}
				continue
			}
			if !makeImages[repo+":"+tag] {
				bad("doc says image %s:%s, which neither the Dockerfile FROM %q nor the Makefile (images %q) defines", repo, tag, d.images, slices.Sorted(maps.Keys(makeImages)))
			}
		}
		for _, r := range entryRe.FindAllStringSubmatch(e, -1) {
			var args []string
			if err := json.Unmarshal([]byte(r[1]), &args); err != nil || strings.Join(args, " ") != strings.Join(d.entrypoint, " ") {
				bad("doc says ENTRYPOINT %s, the Dockerfile has %q", r[1], d.entrypoint)
			}
		}
		for _, t := range makeCommands(en) {
			if _, ok := m.recipes[t]; !ok {
				bad("doc says make %s, the Makefile defines no target %q", t, t)
			}
		}
	}

	if body, err := section(top, p.src, 2, "Makefile"); err != nil {
		bad("%v", err)
	} else {
		documented := checkMakeRows(body, p.src, m, bad)
		for _, t := range m.order {
			if !documented[t] {
				bad("Makefile target %q is not documented in a table row of ## Makefile", t)
			}
		}
	}

	if body, err := section(top, p.src, 3, ".dockerignore"); err != nil {
		bad("%v", err)
	} else {
		if !hasLink(body, "../.dockerignore") {
			bad("### .dockerignore: no link to %q", "../.dockerignore")
		}
		for _, n := range body {
			_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
				switch c.(type) {
				case *ast.CodeBlock, *ast.FencedCodeBlock:
					bad("### .dockerignore holds a code block; the file is the one owner of its listing")
				}
				return ast.WalkContinue, nil
			})
		}
	}

	if body, err := section(top, p.src, 2, "Production Deployment Checklist"); err != nil {
		bad("%v", err)
	} else {
		devOnly := m.devOnlyTargets()
		for _, en := range visibleEntries(body, p.src) {
			e := en.text
			for _, t := range devOnly {
				if namesWord(e, t) {
					bad("production checklist names %s, a Makefile target that runs docker compose and works only on the dev stack", t)
				}
			}
		}
		checkChecklist(body, p.src, checklist, bad)
	}

	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}

// checklistItem is one item of the Production Deployment Checklist as a
// reader sees it: its visible text, whitespace squeezed (code spans,
// emphasis and link text rendered, comments dropped), and the destination
// of each live link in it.
type checklistItem struct {
	text  string
	links []string
}

// approvedChecklist is the one approved Production Deployment Checklist of
// docs/05-infrastructure.md, item by item in order. The checklist is pinned
// whole, not filtered by its wording: how production migrates is not
// decided yet (see Release), so any added, removed or reworded item must be
// approved here in the same change as the doc.
var approvedChecklist = []checklistItem{
	{text: "APP_ENV=production is set"},
	{text: "JWT_SECRET is ≥32 bytes of random data"},
	{text: "DATABASE_URL points to a production Postgres instance"},
	{text: "Migrations are applied to the production database before the new image serves traffic; how this is done is not decided yet (see Release)", links: []string{"#release"}},
	{text: "SMTP credentials are configured and tested"},
	{text: "Container runs as UID 65532 (enforced by Dockerfile)"},
	{text: "No .env files are present inside the image"},
	{text: "/ready endpoint is wired to the load balancer health check"},
	{text: "Configure the hosting platform to collect both stdout and stderr. App logs are JSON on stdout with APP_ENV=production and text on stdout otherwise; early configuration failures are plain text on stderr. No hosting platform or log collector has been selected yet. See Logs.", links: []string{"#logs"}},
}

// checkChecklist requires the checklist section body to show exactly the
// approved items, in order: every list item is compared, none is exempted
// by its wording, and visible text outside the list fails. An item with no
// visible text and no link shows nothing and is skipped.
func checkChecklist(body []ast.Node, src []byte, approved []checklistItem, bad func(string, ...any)) {
	const update = "update approvedChecklist in docs/docs_test.go together with docs/05-infrastructure.md"
	var got []checklistItem
	for _, n := range body {
		list, ok := n.(*ast.List)
		if !ok {
			if v := visible([]ast.Node{n}, src); len(v) > 0 {
				bad("production checklist shows %q outside its list; the checklist is its approved items only (%s)", infraNormalizeSpace(strings.Join(v, " ")), update)
			}
			continue
		}
		for li := list.FirstChild(); li != nil; li = li.NextSibling() {
			it := checklistItem{text: infraNormalizeSpace(strings.Join(visible([]ast.Node{li}, src), " ")), links: linkDestinations(li)}
			if it.text != "" || len(it.links) > 0 {
				got = append(got, it)
			}
		}
	}
	for i := range max(len(got), len(approved)) {
		switch {
		case i >= len(got):
			bad("production checklist is missing approved item %d %q; %s", i+1, approved[i].text, update)
		case i >= len(approved):
			bad("production checklist item %d %q is not in the approved list; %s", i+1, got[i].text, update)
		case got[i].text != approved[i].text:
			bad("production checklist item %d reads %q; the approved list has %q; %s", i+1, got[i].text, approved[i].text, update)
		case !slices.Equal(got[i].links, approved[i].links):
			bad("production checklist item %d %q links to %q; the approved list has %q; %s", i+1, got[i].text, got[i].links, approved[i].links, update)
		}
	}
}

// linkDestinations returns the destination of each live link under n.
func linkDestinations(n ast.Node) []string {
	var out []string
	_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if l, ok := c.(*ast.Link); ok && entering {
			out = append(out, string(l.Destination))
		}
		return ast.WalkContinue, nil
	})
	return out
}

// ticks turns ^ into a backtick so fixtures can hold Markdown code spans.
func ticks(s string) string { return strings.ReplaceAll(s, "^", "`") }

var goodDockerfile = "FROM golang:1.27-alpine AS builder\n" +
	"WORKDIR /build\n" +
	"RUN CGO_ENABLED=0 go build \\\n" +
	"      -ldflags=\"-s -w\" \\\n" +
	"      -o /build/bin/demo \\\n" +
	"      ./cmd/app\n" +
	"\n" +
	"# runtime\n" +
	"FROM gcr.io/distroless/static:latest\n" +
	"WORKDIR /app\n" +
	"USER 4242:4243\n" +
	"COPY --from=builder /build/bin/demo ./demo\n" +
	"ENTRYPOINT [\"./demo\"]\n"

var goodMakefile = "APP_NAME := demo\n" +
	"BIN_DIR  := ./out\n" +
	"DEV_COMPOSE := docker compose -f c.yaml\n" +
	"DEV_EXEC := $(DEV_COMPOSE) exec app\n" +
	"GEN := gen.txt\n" +
	"\n" +
	".PHONY: build prod clean migrate-up migrate-new\n" +
	"\n" +
	"# build it\n" +
	"build:\n" +
	"\tgo build -o $(BIN_DIR)/$(APP_NAME) ./cmd/app\n" +
	"\n" +
	"$(GEN):\n" +
	"\ttouch $(GEN)\n" +
	"\n" +
	"prod:\n" +
	"\tdocker build -t $(APP_NAME):prod \\\n" +
	"\t  .\n" +
	"\n" +
	"clean:\n" +
	"\trm -rf $(BIN_DIR)\n" +
	"\n" +
	"migrate-up:\n" +
	"\t$(DEV_EXEC) sh -c 'migrate up'\n" +
	"\n" +
	"migrate-new:\n" +
	"\t@test -n \"$(NAME)\" || exit 1\n" +
	"\t$(DEV_COMPOSE) run --rm app migrate create -seq $(NAME)\n"

var goodInfraDoc = ticks(`# I

## Docker

~~~
Stage 1: builder
  Base:    golang:1.27-alpine
  Step:    go build -ldflags="-s -w" -o /build/bin/demo ./cmd/app
Stage 2: runtime
  Base:    gcr.io/distroless/static:latest
  Run as UID 4242, GID 4243
  USER 4242:4243
  WORKDIR /app
  binary at /app/demo
  ENTRYPOINT ["./demo"]
~~~

The container runs as UID 4242. The ^demo:prod^ image is built by ^make prod^.

### ^.dockerignore^

The list lives in [^.dockerignore^](../.dockerignore).

## Makefile

All workflows are driven by ^make^. No ^bash^ scripts.

| Target | Command / Behavior |
|---|---|
| ^make build^ | ^go build -o ./out/demo ./cmd/app^ |
| ^make prod^ | ^docker build -t demo:prod .^ |
| ^make clean^ | ^rm -rf ./out^ |
| ^make gen.txt^ | ^touch gen.txt^ |
| ^make migrate-up^ | ^migrate … up^, run inside the dev app container |
| ^make migrate-new NAME=x^ | ^migrate create -seq x^, in a throwaway dev container |

## Environment Variables

| Variable | Notes |
|---|---|
| ^APP_ENV^ | ^production^ enables JSON logs |
| ^GET /health^ | Always 200 |

## Production Deployment Checklist

- ^APP_ENV=production^ is set
- Migrations are applied to the production database before the new image serves traffic; how this is done is not decided yet (see [Release](#release))
- Container runs as UID 4242
`)

// fixtureChecklist is the approved checklist of goodInfraDoc.
var fixtureChecklist = []checklistItem{
	{text: "APP_ENV=production is set"},
	{text: "Migrations are applied to the production database before the new image serves traffic; how this is done is not decided yet (see Release)", links: []string{"#release"}},
	{text: "Container runs as UID 4242"},
}

// infraInput is one run of the guard: a doc, a Dockerfile, a Makefile and
// the approved checklist (fixtureChecklist when nil).
type infraInput struct {
	doc, dockerfile, makefile string
	checklist                 []checklistItem
}

func (in infraInput) check() error {
	cl := in.checklist
	if cl == nil {
		cl = fixtureChecklist
	}
	return checkInfraCode(in.doc, in.dockerfile, in.makefile, cl)
}

// approving returns in with text approved as the checklist's second item,
// so a fixture adding that item is judged by the guard's other rules.
func approving(in infraInput, text string) infraInput {
	in.checklist = slices.Insert(slices.Clone(fixtureChecklist), 1, checklistItem{text: text})
	return in
}

// TestInfraMatchesCode runs the guard over fixtures that must fail, each
// naming the context of a stale value, then over the real files.
func TestInfraMatchesCode(t *testing.T) {
	t.Parallel()

	good := infraInput{goodInfraDoc, goodDockerfile, goodMakefile, nil}
	swap := func(s, old, repl string) string {
		old, repl = ticks(old), ticks(repl)
		if strings.Count(s, old) != 1 {
			t.Fatalf("fixture text %q must occur exactly once", old)
		}
		return strings.Replace(s, old, repl, 1)
	}
	doc := func(old, repl string) infraInput {
		return infraInput{swap(goodInfraDoc, old, repl), goodDockerfile, goodMakefile, nil}
	}
	docker := func(old, repl string) infraInput {
		return infraInput{goodInfraDoc, swap(goodDockerfile, old, repl), goodMakefile, nil}
	}
	mk := func(old, repl string) infraInput {
		return infraInput{goodInfraDoc, goodDockerfile, swap(goodMakefile, old, repl), nil}
	}
	const app = "- ^APP_ENV=production^ is set"
	// stale is the guard's worst-case hidden value set: one of each kind.
	const stale = "UID 1000, USER 1000, demo-old:prod, alpine:latest, golang:1.20-alpine, ENTRYPOINT [\"/app/bin/demo\"], go build -o bin/demo ./cmd/app, make deploy"

	alsoGood := map[string]infraInput{
		"stale values only in an html comment": doc("## Makefile\n", "<!--\n"+stale+"\n| ^make deploy^ | ^x^ |\n-->\n\n## Makefile\n"),
		"stale values only in a heading":       doc("## Makefile\n", "### "+stale+"\n\n## Makefile\n"),
		"stale values in an inline comment":    doc("The container runs", "The <!-- "+stale+" --> container runs"),
		"a target row only in a comment before the table": doc("| Target | Command / Behavior |",
			"<!-- | ^make deploy^ | ^x^ | -->\n\n| Target | Command / Behavior |"),
		"make and bash spans adjacent":           doc("^make^. No ^bash^ scripts.", "^make^ ^bash^ scripts."),
		"remake is not a make command":           doc("The container runs", "A remake of the container runs"),
		"table outside Makefile section":         doc("| ^GET /health^ | Always 200 |", "| ^GET /health^ | Always 200 |\n| ^DATABASE_URL^ | ^postgres://h:5432/db^ |"),
		"ellipsis span in order":                 doc("^migrate … up^", "^migrate … up^ and ^sh … migrate^"),
		"urls, volumes and ports are not images": doc("The container runs", "See ^https://h.example:8443/x^, ^demo-photos:/srv/data^, ^postgres://u@h:5432/db^. The container runs"),
		"colon numbers inside a token are not user IDs": doc("The container runs",
			"See ^127.0.0.1:8080^, ^[::1]:8080^, ^1.2:3^, ^1:2:3^ and ^0x10:20^. The container runs"),
		// Docker's publish flag takes a port mapping, never a uid:gid
		// pair: each form Docker accepts, as the Makefile's docker-run
		// recipe writes it (-p 8080:8080), in a table cell and a fence.
		"publish flag in a table cell": doc("| ^GET /health^ | Always 200 |",
			"| ^GET /health^ | Always 200 |\n| ^PORT^ | default 8080, published with ^-p 8080:8080^ or ^--publish 9090:9090^ |"),
		"publish flag in a docker run fence": doc("## Production Deployment Checklist\n",
			"~~~bash\ndocker run --rm -d \\\n  --env-file .env \\\n  -p 8080:8080 \\\n  --publish 9090:9090 --publish=7070:7070 -p=6060:6060 -p5050:5050 \\\n  -p 127.0.0.1:8081:8081 \\\n  demo:prod\n~~~\n\n## Production Deployment Checklist\n"),
		"docker user flag with the Dockerfile user": doc("The container runs",
			"Use ^--user 4242^, ^--user=4242:4243^, ^-u 4242:4243^ or ^-u=4242^. The container runs"),
		// The shell removes quotes and joins a continued line before
		// Docker reads its flags, so a quoted or continued port mapping is
		// still a published port, never a uid:gid pair.
		"publish flag double-quoted":             doc("The container runs", `Use ^docker run -p "8080:8080" demo:prod^. The container runs`),
		"publish flag single-quoted with equals": doc("The container runs", `Use ^docker run --publish='8080:8080' demo:prod^. The container runs`),
		"publish flag across a continuation line": doc("## Production Deployment Checklist\n",
			"~~~bash\ndocker run --rm \\\n  --user 4242:4243 \\\n  -p \\\n  8080:8080 \\\n  demo:prod\n~~~\n\n## Production Deployment Checklist\n"),
		"quoted docker user flag with the Dockerfile user": doc("The container runs",
			`Use ^--user="4242"^, ^-u '4242:4243'^ or ^--user "4242:4243"^. The container runs`),
		"checklist names a host-only target":    approving(doc(app, app+"\n- Run ^clean^ and ^make build^"), "Run clean and make build"),
		"checklist item emphasis and wrapping":  doc("how this is done is not decided yet", "how this is done\n  is **not decided yet**"),
		"checklist item hidden comment":         doc("(see [Release](#release))", "(see [Release](#release))<!-- run migrate on the host -->"),
		"checklist trailing comment procedure":  doc("- Container runs as UID 4242\n", "- Container runs as UID 4242\n<!-- Before switching traffic, apply the pending SQL files in order against the production database using psql. -->\n"),
		"checklist item in a comment":           doc("- Container runs as UID 4242\n", "- Container runs as UID 4242\n- <!-- apply the SQL files with psql -->\n"),
		"checklist then a multi-line comment":   doc("- Container runs as UID 4242\n", "- Container runs as UID 4242\n\n<!--\nBefore switching traffic, apply the SQL with psql.\n-->\n"),
		"comment between checklist items":       doc(app+"\n", app+"\n<!-- apply the SQL with psql -->\n"),
		"comment after a bullet on its line":    doc("- Container runs as UID 4242\n", "- Container runs as UID 4242 <!-- apply the SQL with psql -->\n"),
		"comment mid-paragraph":                 doc("The container runs as UID 4242.", "The container runs <!-- as UID 1000 --> as UID 4242."),
		"comment opens a correct paragraph":     doc("The container runs as UID 4242.", "<!-- UID 1000 --> The container runs as UID 4242."),
		"comment then an accurate heading-like": doc("The container runs as UID 4242.", "<!-- UID 1000 --> ## The container runs as UID 4242."),
		"checklist names a longer word": approving(infraInput{swap(goodInfraDoc, app, app+"\n- No cleanup or clean-all step exists"),
			goodDockerfile, swap(goodMakefile, "\trm -rf $(BIN_DIR)\n", "\t$(DEV_EXEC) rm -rf $(BIN_DIR)\n"), nil}, "No cleanup or clean-all step exists"),
	}

	bad := map[string]infraInput{
		"UID in prose":      doc("The container runs as UID 4242.", "The container runs as UID 1000."),
		"UID in fence":      doc("Run as UID 4242, GID 4243", "Run as UID 1000, GID 4243"),
		"GID in fence":      doc("GID 4243", "GID 1000"),
		"USER in fence":     doc("USER 4242:4243", "USER 1000"),
		"USER gid in fence": doc("USER 4242:4243", "USER 4242:1000"),
		// A uid:gid pair is a user ID by its shape, with or without a
		// keyword, in a fence, a code span, prose or a table cell.
		"bare uid:gid in fence":       doc("  USER 4242:4243\n", "  USER 4242:4243\n  Run as 1000:1000\n"),
		"bare uid:gid in code span":   doc("The container runs", "The container (^1000:1000^) runs"),
		"bare uid:gid in prose":       doc("The container runs", "It runs as 1000:1000. The container runs"),
		"bare uid:gid in table cell":  doc("run inside the dev app container", "run as 1000:1000"),
		"bare uid:gid gid only stale": doc("The container runs", "The container (^4242:1000^) runs"),
		"bare uid:gid via --user":     doc("The container runs", "Use ^docker run --user 1000:4243^. The container runs"),
		// Docker's user flag in every form it accepts, UID only or
		// UID:GID, is a user value checked against the Dockerfile USER.
		"user flag --user uid":          doc("The container runs", "Use ^docker run --user 1000 demo:prod^. The container runs"),
		"user flag --user=uid":          doc("The container runs", "Use ^docker run --user=1000 demo:prod^. The container runs"),
		"user flag --user=uid:gid":      doc("The container runs", "Use ^docker run --user=1000:4243 demo:prod^. The container runs"),
		"user flag --user=gid stale":    doc("The container runs", "Use ^docker run --user=4242:1000 demo:prod^. The container runs"),
		"user flag -u uid":              doc("The container runs", "Use ^docker run -u 1000 demo:prod^. The container runs"),
		"user flag -u uid:gid":          doc("The container runs", "Use ^docker run -u 1000:1000 demo:prod^. The container runs"),
		"user flag -u=uid":              doc("The container runs", "Use ^docker run -u=1000 demo:prod^. The container runs"),
		"user flag -u=uid:gid":          doc("The container runs", "Use ^docker run -u=1000:4243 demo:prod^. The container runs"),
		"user flag --user=uid in fence": doc("## Production Deployment Checklist\n", "~~~\ndocker run --rm --user=1000 -p 8080:8080 demo:prod\n~~~\n\n## Production Deployment Checklist\n"),
		"user flag -u uid in prose":     doc("The container runs", "Run it with -u 1000 if needed. The container runs"),
		"user flag in a table cell":     doc("run inside the dev app container", "run inside the dev app container with ^--user=1000^"),
		// Quotes and line continuations are shell spelling: Docker gets
		// the same user value, so the guard reads the same value.
		"user flag --user=\"uid\"": doc("The container runs", `Use ^docker run --user="1000" demo:prod^. The container runs`),
		"user flag --user 'uid'":   doc("The container runs", `Use ^docker run --user '1000' demo:prod^. The container runs`),
		"user flag -u \"uid:gid\"": doc("The container runs", `Use ^docker run -u "1000:1000" demo:prod^. The container runs`),
		"user flag across a continuation line": doc("## Production Deployment Checklist\n",
			"~~~bash\ndocker run --rm \\\n  --user \\\n  1000 \\\n  -p 8080:8080 \\\n  demo:prod\n~~~\n\n## Production Deployment Checklist\n"),
		"lowercase uid in prose":       doc("The container runs", "It runs as uid 1000. The container runs"),
		"code USER changed, bare pair": {swap(goodInfraDoc, "  USER 4242:4243\n", "  Run as 4242:4243\n"), swap(goodDockerfile, "USER 4242:4243", "USER 4242:5000"), goodMakefile, nil},
		"UID in code span":             doc("The container runs", "The container (^UID 1000^) runs"),
		"UID in table cell":            doc("run inside the dev app container", "run as UID 1000"),
		"UID in checklist": {swap(goodInfraDoc, "Container runs as UID 4242", "Container runs as UID 1000"), goodDockerfile, goodMakefile,
			[]checklistItem{fixtureChecklist[0], fixtureChecklist[1], {text: "Container runs as UID 1000"}}},
		"UID in indented code":                doc("The container runs", "    UID 1000\n\nThe container runs"),
		"UID split into a code span":          doc("The container runs", "Container runs as UID ^1000^. The container runs"),
		"UID split by emphasis":               doc("The container runs", "Container runs as UID **1000**. The container runs"),
		"UID split across a line break":       doc("The container runs", "Container runs as UID\n  1000. The container runs"),
		"GID split into a code span":          doc("The container runs", "^GID^ 1000. The container runs"),
		"USER split into a code span":         doc("The container runs", "USER ^1000^. The container runs"),
		"UID split into link text":            doc("The container runs", "UID [1000](#x). The container runs"),
		"image split across spans":            doc("The container runs", "Image ^demo^:^dev^. The container runs"),
		"ENTRYPOINT split into a code span":   doc("The container runs", `ENTRYPOINT ^["./app"]^. The container runs`),
		"build -o split into a code span":     doc("The container runs", "go build -o ^bin/app^ ./cmd/app. The container runs"),
		"make target split into a code span":  doc("The container runs", "make ^deploy^. The container runs"),
		"app image in code span":              doc("^demo:prod^", "^app:prod^"),
		"app image in prose":                  doc("The container runs", "Image demo:dev runs"),
		"app image in fence":                  doc("  USER 4242:4243\n", "  USER 4242:4243\n  Image: other:prod\n"),
		"app image in table cell":             doc("in a throwaway dev container", "in a throwaway dev container for app:dev"),
		"base image tag in fence":             doc("golang:1.27-alpine\n  Step", "golang:1.20-alpine\n  Step"),
		"base image tag in prose":             doc("The container runs", "Built on golang:1.20-alpine, the container runs"),
		"base image tag in span":              doc("The container runs", "The container (^gcr.io/distroless/static:1^) runs"),
		"alpine alternative in fence":         doc("static:latest\n", "static:latest (or alpine:latest)\n"),
		"alpine alternative in prose":         doc("The container runs", "Or alpine:latest. The container runs"),
		"versioned alpine alternative":        doc("static:latest\n", "static:latest (or alpine:3.22)\n"),
		"unknown versioned base in prose":     doc("The container runs", "Built on debian:12-slim, the container runs"),
		"unknown image in span":               doc("The container runs", "The container (^other:1.2^) runs"),
		"app tag with a suffix":               doc("^demo:prod^", "^demo:prod-old^"),
		"app tag with a dotted suffix":        doc("^demo:prod^", "^demo:prod.1^"),
		"app image renamed with same tag":     doc("^demo:prod^", "^demo-api:prod^"),
		"code app tag changed":                mk("$(APP_NAME):prod", "$(APP_NAME):release"),
		"ENTRYPOINT in fence":                 doc(`ENTRYPOINT ["./demo"]`, `ENTRYPOINT ["/app/bin/demo"]`),
		"ENTRYPOINT in prose":                 doc("The container runs", `ENTRYPOINT ["./app"] runs`),
		"ENTRYPOINT in span":                  doc("The container runs", `The ^ENTRYPOINT ["./app"]^ runs`),
		"build -o in fence":                   doc("-o /build/bin/demo", "-o /app/bin/demo"),
		"build -o in span":                    doc("The container runs", "The ^go build -o bin/app ./cmd/app^ runs"),
		"build -o in prose":                   doc("The container runs", "go build -o bin/app ./cmd/app runs"),
		"build -o quoted":                     doc("The container runs", `The ^go build -o "bin/app" ./cmd/app^ runs`),
		"build -o across a continuation line": doc("The container runs", "~~~\ngo build \\\n  -o \\\n  bin/app ./cmd/app\n~~~\n\nThe container runs"),
		"Docker build -o is the host output":  doc("-o /build/bin/demo", "-o ./out/demo"),
		"host build -o is the Docker output":  doc("^go build -o ./out/demo ./cmd/app^", "^go build -o ./out/demo ./cmd/app^, or go build -o /build/bin/demo ./cmd/app"),
		"no Docker section":                   doc("## Docker\n", "## Container\n"),
		"runtime binary path moved":           doc("binary at /app/demo", "binary at /app/bin/demo"),
		"runtime binary path in prose":        doc("The container runs", "The binary is /app/bin/demo. The container runs"),
		"runtime binary path in span":         doc("The container runs", "The binary is ^/app/other^. The container runs"),
		"runtime binary path only in comment": {swap(swap(goodInfraDoc, "  binary at /app/demo\n", ""), "The container runs", "The <!-- binary at /app/demo --> container runs"), goodDockerfile, goodMakefile, nil},
		"runtime binary path not stated":      doc("  binary at /app/demo\n", ""),
		"runtime WORKDIR stale":               doc("  WORKDIR /app\n", "  WORKDIR /srv\n"),
		"code runtime WORKDIR changed":        docker("WORKDIR /app\n", "WORKDIR /srv\n"),
		"build -o in table cell":              doc("^go build -o ./out/demo ./cmd/app^", "^go build -o ./out/demo ./cmd/app^ or go build -o bin/app"),
		"make target in prose":                doc("The container runs", "Run make deploy. The container runs"),
		"make target in fence":                doc("  USER 4242:4243\n", "  USER 4242:4243\n  make deploy\n"),
		"make target in span":                 doc("The container runs", "The ^make deploy^ container runs"),
		"make target in table cell":           doc("in a throwaway dev container", "in a throwaway dev container, then make deploy"),
		"make target in first cell":           doc("| ^make clean^ | ^rm -rf ./out^ |", "| ^make clean^ | ^rm -rf ./out^ |\n| ^make deploy^ | ^x^ |"),
		"make followed by a word":             doc("The container runs", "Make sure; make sure the container runs"),
		"row span not in the recipe":          doc("^rm -rf ./out^", "^rm -rf bin/^"),
		"row span of a wrong ellipsis":        doc("^migrate … up^", "^up … migrate^"),
		"row param not in the recipe":         doc("^migrate create -seq x^", "^migrate create -seq y^"),
		"row without a target span":           doc("| ^make clean^ |", "| clean |"),
		"target undocumented":                 doc("| ^make clean^ | ^rm -rf ./out^ |\n", ""),
		"target only in a comment":            doc("| ^make clean^ | ^rm -rf ./out^ |", "<!-- | ^make clean^ | ^rm -rf ./out^ | -->"),
		"target only in a heading":            doc("| ^make clean^ | ^rm -rf ./out^ |", "### ^make clean^"),
		"no Makefile section":                 doc("## Makefile", "## Make"),
		"dev-only target in checklist":        approving(doc(app, app+"\n- Run ^make migrate-up^"), "Run make migrate-up"),
		"dev-only target without make":        approving(doc(app, app+"\n- For rollback, use ^migrate-up^"), "For rollback, use migrate-up"),
		"dev-only target in prose, no make":   approving(doc(app, app+"\n- Run migrate-up first"), "Run migrate-up first"),
		"dev-only target split from make":     approving(doc(app, app+"\n- Run make ^migrate-up^"), "Run make migrate-up"),
		"code compose after a setup command": approving(infraInput{swap(goodInfraDoc, app, app+"\n- Run ^clean^"),
			goodDockerfile, swap(goodMakefile, "\trm -rf $(BIN_DIR)\n", "\tcd . && docker compose run app rm -rf $(BIN_DIR)\n"), nil}, "Run clean"),
		"code docker-compose binary": approving(infraInput{swap(goodInfraDoc, app, app+"\n- Run ^clean^"),
			goodDockerfile, swap(goodMakefile, "\trm -rf $(BIN_DIR)\n", "\tFOO=1 docker-compose run app rm -rf $(BIN_DIR)\n"), nil}, "Run clean"),
		"dev-only target with a first-line @":    approving(doc(app, app+"\n- Run ^make migrate-new^"), "Run make migrate-new"),
		"checklist adds a psql procedure":        doc("- Container runs as UID 4242", "- Before switching traffic, apply the pending SQL files in order against the production database using psql.\n- Container runs as UID 4242"),
		"checklist adds a trailing bullet":       doc("- Container runs as UID 4242\n", "- Container runs as UID 4242\n- Restart the load balancer after deploying\n"),
		"checklist adds a leading bullet":        doc(app, "- Back up the database\n"+app),
		"checklist rewords an item":              doc("Container runs as UID 4242", "Container usually runs as UID 4242"),
		"checklist removes an item":              doc(app+"\n", ""),
		"checklist reorders items":               {swap(swap(goodInfraDoc, app+"\n", ""), "- Container runs as UID 4242\n", "- Container runs as UID 4242\n"+app+"\n"), goodDockerfile, goodMakefile, nil},
		"checklist item link added":              doc("- Container runs as UID 4242", "- Container runs as [UID 4242](#uid)"),
		"checklist text outside the list":        doc("- Container runs as UID 4242\n", "- Container runs as UID 4242\n\nThen apply the SQL files with psql.\n"),
		"checklist second list":                  doc("- Container runs as UID 4242\n", "- Container runs as UID 4242\n\n1. Apply the SQL files with psql\n"),
		"checklist nested item":                  doc("- Container runs as UID 4242\n", "- Container runs as UID 4242\n  - apply the SQL files with psql\n"),
		"checklist gives a process":              doc("how this is done is not decided yet", "run the migrate tool"),
		"checklist adds a host procedure":        doc("- Container runs as UID 4242", "- Then apply migrations on the host with the migrate tool\n- Container runs as UID 4242"),
		"checklist adds a command beside it":     doc("- Container runs as UID 4242", "- Run ^migrate -path db/migrations up^ against production\n- Container runs as UID 4242"),
		"checklist command in the item":          doc("how this is done is not decided yet", "how this is done is not decided yet; meanwhile ^migrate up^"),
		"checklist command fence in the item":    doc("how this is done is not decided yet (see [Release](#release))", "how this is done is not decided yet (see [Release](#release))\n\n  ~~~\n  migrate up\n  ~~~"),
		"checklist schema item unlinked":         doc("- Container runs as UID 4242", "- Schema changes are applied by hand; not decided yet\n- Container runs as UID 4242"),
		"checklist item adds a host procedure":   doc("(see [Release](#release))", "(see [Release](#release)). Until then, an operator applies them from the host with the migrate binary before each release"),
		"checklist procedure in marker sentence": doc("how this is done is not decided yet", "how this is done is not decided yet beyond running the migrate binary on the host"),
		"checklist item negated rewording":       doc("Migrations are applied to", "Migrations are never applied to"),
		"checklist item inserted modifier":       doc("how this is done is not", "how this is always done by hand is not"),
		"checklist item synonym":                 doc("Migrations are applied to", "Migrations are run against"),
		"checklist item link elsewhere":          doc("(see [Release](#release))", "(see [Release](#runbook))"),
		"checklist item hidden extra link":       doc("(see [Release](#release))", "(see [Release](#release)[](https://x.example/runbook))"),
		"checklist migration item twice":         doc("- Container runs as UID 4242", "- Migrations are applied to the production database before the new image serves traffic; how this is done is not decided yet (see [Release](#release))\n- Container runs as UID 4242"),
		"checklist item link removed":            doc("(see [Release](#release))", "(see Release)"),
		"checklist item link in comment":         doc("(see [Release](#release))", "<!-- [Release](#release) -->"),
		"checklist migrations item removed":      doc("- Migrations are applied to the production database before the new image serves traffic; how this is done is not decided yet (see [Release](#release))\n", ""),
		"checklist missing":                      doc("## Production Deployment Checklist", "## Checklist"),
		"dockerignore not linked":                doc("[^.dockerignore^](../.dockerignore)", "^.dockerignore^"),
		"dockerignore wrong link":                doc("](../.dockerignore)", "](.dockerignore)"),
		"dockerignore link in comment":           doc("[^.dockerignore^](../.dockerignore).", "<!-- [^.dockerignore^](../.dockerignore) -->"),
		"dockerignore copied in fence":           doc("The list lives", "~~~\n.env\n~~~\n\nThe list lives"),
		"dockerignore copied indented":           doc("The list lives", "    .env\n\nThe list lives"),
		"no dockerignore section":                doc("### ^.dockerignore^", "### ignore"),
		"code USER changed":                      docker("USER 4242:4243", "USER 5000:4243"),
		"code GID changed":                       docker("USER 4242:4243", "USER 4242:5000"),
		"code ENTRYPOINT changed":                docker(`ENTRYPOINT ["./demo"]`, `ENTRYPOINT ["./other"]`),
		"code build -o changed":                  docker("-o /build/bin/demo", "-o /build/bin/other"),
		"code base image changed":                docker("golang:1.27-alpine", "golang:1.28-alpine"),
		"code runtime image changed":             docker("static:latest", "static:nonroot"),
		"code APP_NAME changed":                  mk("APP_NAME := demo", "APP_NAME := other"),
		"code BIN_DIR changed":                   mk("BIN_DIR  := ./out", "BIN_DIR  := ./dist"),
		"code recipe changed":                    mk("docker build -t $(APP_NAME):prod", "docker build -t $(APP_NAME):prod --pull"),
		"code recipe argument narrowed":          mk("\trm -rf $(BIN_DIR)\n", "\trm -rf $(BIN_DIR)/sub\n"),
		"code recipe argument extended":          mk("\trm -rf $(BIN_DIR)\n", "\trm -rf $(BIN_DIR)x\n"),
		"code recipe dot narrowed":               mk(":prod \\\n\t  .\n", ":prod \\\n\t  ./cmd\n"),
		"row span cut inside a word":             doc("^rm -rf ./out^", "^rm -rf ./ou^"),
		"row span word cut inside a word":        doc("^docker build -t demo:prod .^", "^-t demo^"),
		"code target added":                      mk("clean:\n", "extra:\n\ttrue\n\nclean:\n"),
		"code target removed":                    mk("clean:\n\trm -rf $(BIN_DIR)\n\n", ""),
		"variable-defined target undocumented":   doc("| ^make gen.txt^ | ^touch gen.txt^ |\n", ""),
		"code variable-defined target added":     mk("GEN := gen.txt", "GEN := gen.txt more.txt"),
		"code variable target renamed":           mk("GEN := gen.txt", "GEN := gen2.txt"),
		"code target made dev-only": approving(infraInput{swap(goodInfraDoc, app, app+"\n- Run ^make clean^"),
			goodDockerfile, swap(goodMakefile, "\trm -rf $(BIN_DIR)\n", "\t$(DEV_EXEC) rm -rf $(BIN_DIR)\n"), nil}, "Run make clean"),
		"Dockerfile without USER":     docker("USER 4242:4243\n", ""),
		"Dockerfile without FROM":     {goodInfraDoc, "USER 1\n", goodMakefile, nil},
		"Dockerfile shell ENTRYPOINT": docker(`ENTRYPOINT ["./demo"]`, "ENTRYPOINT ./demo"),
		"Makefile without targets":    {goodInfraDoc, goodDockerfile, "APP_NAME := demo\n", nil},
		// Raw HTML a reader sees, which the collector cannot read, fails
		// wherever it is: paragraph, list item, table cell, heading.
		"html paragraph after the checklist": doc("- Container runs as UID 4242\n", "- Container runs as UID 4242\n\n<p>Before switching traffic, apply the pending SQL files in order against the production database using psql.</p>\n"),
		"html span in an approved checklist item": approving(doc("- Migrations are applied", "- Container runs as UID 4242 <span>; apply the SQL files with psql</span>\n- Migrations are applied"),
			"Container runs as UID 4242 ; apply the SQL files with psql"),
		"comment then html on one line": doc("- Container runs as UID 4242\n", "- Container runs as UID 4242\n\n<!-- x --> <p>apply the SQL with psql</p>\n"),
		"comment then text on one line": doc("## Makefile\n", "<!-- x --> The container runs as UID 1000.\n\n## Makefile\n"),
		// Text after a leading comment is read as visible Markdown, so
		// each kind of stale value there fails on its own fact rule.
		"comment opens a stale UID paragraph":   doc("The container runs as UID 4242.", "<!-- UID 1000 --> The container runs as UID 1000."),
		"comment then a stale image":            doc("The container runs", "<!-- x --> Image demo:dev. The container runs"),
		"comment then a stale base image":       doc("The container runs", "<!-- x --> Built on golang:1.20-alpine.\n\nThe container runs"),
		"comment then a stale ENTRYPOINT span":  doc("The container runs", "<!-- x --> The ^ENTRYPOINT [\"./app\"]^ runs.\n\nThe container runs"),
		"comment then a stale build -o":         doc("The container runs", "<!-- x --> go build -o bin/app ./cmd/app\n\nThe container runs"),
		"comment then a stale make target":      doc("The container runs", "<!-- x --> Run ^make deploy^.\n\nThe container runs"),
		"comment then inline html":              doc("The container runs", "<!-- x --> The container <b>runs</b> as UID 4242.\n\nThe container runs"),
		"comment then text after the checklist": doc("- Container runs as UID 4242\n", "- Container runs as UID 4242\n\n<!-- x --> Then apply the SQL files with psql.\n"),
		// Text after a leading comment renders literally: a Markdown
		// marker there (heading, quote, list, emphasis) is shown as its
		// characters, never parsed, so the value after it is checked.
		"comment then a heading-like stale UID":      doc("## Makefile\n", "<!-- note --> ## UID 1000\n\n## Makefile\n"),
		"comment then an h1-like stale UID":          doc("## Makefile\n", "<!-- note --> # UID 1000\n\n## Makefile\n"),
		"comment then a quote-like stale UID":        doc("## Makefile\n", "<!-- note --> > UID 1000\n\n## Makefile\n"),
		"comment then a list-like stale UID":         doc("## Makefile\n", "<!-- note --> - UID 1000\n\n## Makefile\n"),
		"comment then a heading-like checklist step": doc("- Container runs as UID 4242\n", "- Container runs as UID 4242\n\n<!-- rollout note --> ## Run make migrate-up before traffic\n"),
		"html details block":                         doc("## Makefile\n", "<details>\n\nUID 1000\n\n</details>\n\n## Makefile\n"),
		"html break in a table cell":                 doc("| ^make clean^ | ^rm -rf ./out^ |", "| ^make clean^ | ^rm -rf ./out^<br>removes the output |"),
		"html in a heading":                          doc("# I\n", "# <b>x</b>\n"),
	}

	t.Run("good fixture", func(t *testing.T) {
		t.Parallel()
		if err := good.check(); err != nil {
			t.Fatalf("good fixture rejected: %v", err)
		}
	})
	for name, in := range alsoGood {
		t.Run("good/"+name, func(t *testing.T) {
			t.Parallel()
			if err := in.check(); err != nil {
				t.Errorf("good fixture rejected: %v", err)
			}
		})
	}
	for name, in := range bad {
		t.Run("bad/"+name, func(t *testing.T) {
			t.Parallel()
			if err := in.check(); err == nil {
				t.Error("check passed, want failure")
			} else if in.checklist != nil && strings.Contains(err.Error(), "approvedChecklist") {
				// A fixture that approves its own checklist item must fail on
				// another rule, not on the approved list.
				t.Errorf("fixture failed on the checklist it approves: %v", err)
			}
		})
	}

	t.Run("failure names the doc value and the code value", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			in     infraInput
			want   []string
			absent []string
		}{
			{doc("The container runs as UID 4242.", "The container runs as UID 1000."), []string{"1000", "4242"}, nil},
			{docker("USER 4242:4243", "USER 5000:4243"), []string{"4242", "5000"}, nil},
			{mk("APP_NAME := demo", "APP_NAME := other"), []string{"demo:prod", "other:prod"}, nil},
			{mk("BIN_DIR  := ./out", "BIN_DIR  := ./dist"), []string{"./out/demo", "./dist/demo"}, nil},
			{bad["checklist adds a psql procedure"], []string{"Before switching traffic, apply the pending SQL files in order against the production database using psql.", "update approvedChecklist", "docs/05-infrastructure.md"}, nil},
			{bad["checklist rewords an item"], []string{"Container usually runs as UID 4242", "Container runs as UID 4242", "update approvedChecklist"}, nil},
			{bad["checklist removes an item"], []string{"missing approved item", "update approvedChecklist"}, nil},
			// The split-UID fixtures leave the checklist approved, so the
			// UID fact rule alone must reject them.
			{bad["UID split into a code span"], []string{"doc says UID", "1000", "4242"}, []string{"approvedChecklist"}},
			{bad["UID split by emphasis"], []string{"doc says UID", "1000", "4242"}, []string{"approvedChecklist"}},
			{bad["UID split across a line break"], []string{"doc says UID", "1000", "4242"}, []string{"approvedChecklist"}},
			// A bare uid:gid pair fails on the pair rule itself, naming
			// the doc pair and the Dockerfile USER.
			{bad["bare uid:gid in fence"], []string{"doc says user 1000:1000", "4242:4243"}, []string{"approvedChecklist"}},
			{bad["bare uid:gid in code span"], []string{"doc says user 1000:1000", "4242:4243"}, []string{"approvedChecklist"}},
			{bad["bare uid:gid gid only stale"], []string{"doc says user 4242:1000", "4242:4243"}, nil},
			{bad["code USER changed, bare pair"], []string{"doc says user 4242:4243", "4242:5000"}, nil},
			// A UID-only Docker user flag in its equals form names the
			// doc value and the Dockerfile's UID.
			{bad["user flag --user=uid"], []string{"doc says docker user flag 1000:", "UID 4242"}, []string{"approvedChecklist"}},
			{bad["user flag -u uid"], []string{"doc says docker user flag 1000:", "UID 4242"}, []string{"approvedChecklist"}},
			{bad["user flag --user=gid stale"], []string{"doc says docker user flag 4242:1000", "4242:4243"}, nil},
			{bad["user flag --user=\"uid\""], []string{"doc says docker user flag 1000:", "UID 4242"}, []string{"approvedChecklist"}},
			{bad["user flag --user 'uid'"], []string{"doc says docker user flag 1000:", "UID 4242"}, []string{"approvedChecklist"}},
			{bad["user flag -u \"uid:gid\""], []string{"doc says docker user flag 1000:1000", "4242:4243"}, []string{"approvedChecklist"}},
			{bad["user flag across a continuation line"], []string{"doc says docker user flag 1000:", "UID 4242"}, []string{"approvedChecklist"}},
			// A comment hides the binary path; the fixture fails on the
			// missing path, not on raw HTML.
			{bad["runtime binary path only in comment"], []string{"does not state the runtime binary path /app/demo"}, []string{"raw HTML"}},
			// HTML a reader sees fails on the raw-HTML rule, naming its line,
			// even where the checklist comparison cannot see it.
			{bad["html paragraph after the checklist"], []string{"raw HTML", "doc line", "<p>Before switching traffic"}, []string{"approvedChecklist"}},
			{bad["html span in an approved checklist item"], []string{"raw HTML", "doc line", "<span>"}, []string{"approvedChecklist"}},
			{bad["comment then html on one line"], []string{"raw HTML", "doc line", "<p>apply the SQL with psql</p>"}, []string{"approvedChecklist"}},
			{bad["comment then text on one line"], []string{"doc says UID", "1000", "4242"}, []string{"raw HTML", "approvedChecklist"}},
			{bad["comment opens a stale UID paragraph"], []string{"doc says UID", "1000", "4242"}, []string{"raw HTML", "approvedChecklist"}},
			{bad["comment then a stale image"], []string{"doc says image demo:dev"}, []string{"raw HTML"}},
			{bad["comment then a stale base image"], []string{"doc says base image golang:1.20-alpine"}, []string{"raw HTML"}},
			{bad["comment then a stale ENTRYPOINT span"], []string{"doc says ENTRYPOINT"}, []string{"raw HTML"}},
			{bad["comment then a stale build -o"], []string{"doc says go build -o bin/app"}, []string{"raw HTML"}},
			{bad["comment then a stale make target"], []string{"doc says make deploy"}, []string{"raw HTML"}},
			{bad["comment then inline html"], []string{"raw HTML", "doc line", "<!-- x -->"}, []string{"approvedChecklist"}},
			{bad["comment then text after the checklist"], []string{"Then apply the SQL files with psql.", "outside its list"}, []string{"raw HTML"}},
			{bad["comment then a heading-like stale UID"], []string{"doc says UID", "1000", "4242"}, []string{"raw HTML", "approvedChecklist"}},
			{bad["comment then an h1-like stale UID"], []string{"doc says UID", "1000", "4242"}, []string{"raw HTML", "approvedChecklist"}},
			{bad["comment then a quote-like stale UID"], []string{"doc says UID", "1000", "4242"}, []string{"raw HTML", "approvedChecklist"}},
			{bad["comment then a list-like stale UID"], []string{"doc says UID", "1000", "4242"}, []string{"raw HTML", "approvedChecklist"}},
			{bad["comment then a heading-like checklist step"], []string{"production checklist names migrate-up", "## Run make migrate-up before traffic", "outside its list"}, []string{"raw HTML"}},
		}
		for _, c := range cases {
			err := c.in.check()
			if err == nil {
				t.Fatalf("check passed, want failure naming %v", c.want)
			}
			for _, w := range c.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not name %q", err, w)
				}
			}
			for _, a := range c.absent {
				if strings.Contains(err.Error(), a) {
					t.Errorf("error %q names %q, want the failure from another rule", err, a)
				}
			}
		}
	})

	t.Run("real files", func(t *testing.T) {
		t.Parallel()
		read := func(path string) string {
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s: %v", path, err)
			}
			return string(b)
		}
		realDoc, realDockerfile, realMakefile := read("05-infrastructure.md"), read("../Dockerfile"), read("../Makefile")
		if err := checkInfraCode(realDoc, realDockerfile, realMakefile, approvedChecklist); err != nil {
			t.Errorf("05-infrastructure.md disagrees with ../Dockerfile and ../Makefile: %v", err)
		}
	})
}
