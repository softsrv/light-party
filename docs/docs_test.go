package docs_test

import (
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"unicode"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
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

// section returns the blocks of nodes after the heading (level, name) up to
// the next heading of the same or a higher level. found is false when the
// heading is absent.
func section(nodes []ast.Node, src []byte, level int, name string) (body []ast.Node, found bool) {
	start := headingIndex(nodes, src, level, name)
	if start < 0 {
		return nil, false
	}
	for _, n := range nodes[start+1:] {
		if h, ok := n.(*ast.Heading); ok && h.Level <= level {
			break
		}
		body = append(body, n)
	}
	return body, true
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
	body, found := section(nodes, src, level, name)
	if !found {
		return nil, fmt.Errorf("missing heading %q", headingName(level, name))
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
	body, found := section(blocks(p), p.src, 2, "Directory Structure")
	if !found {
		return fmt.Errorf("missing heading %q", "## Directory Structure")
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

// dbImporters returns the directories among dirs whose non-test .go files
// import <module>/internal/db. Imports are matched by their path, so an alias
// or a blank or dot import still counts; only the import clauses are parsed.
func dbImporters(fsys fs.FS, dirs []string) ([]string, error) {
	mod, err := moduleOf(fsys)
	if err != nil {
		return nil, err
	}
	want := mod + "/internal/db"
	var out []string
	for _, dir := range dirs {
		entries, err := fs.ReadDir(fsys, dir)
		if err != nil {
			return nil, err
		}
		fset := token.NewFileSet()
	files:
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			src, err := fs.ReadFile(fsys, path.Join(dir, name))
			if err != nil {
				return nil, err
			}
			f, err := parser.ParseFile(fset, name, src, parser.ImportsOnly)
			if err != nil {
				return nil, err
			}
			for _, imp := range f.Imports {
				if p, err := strconv.Unquote(imp.Path.Value); err == nil && p == want {
					out = append(out, dir)
					break files
				}
			}
		}
	}
	return out, nil
}

// httpDirs are the packages whose imports of internal/db the Module
// Boundaries section must account for.
var httpDirs = []string{"internal/http/handlers", "internal/http/middleware"}

// boundaryUnit is one list item (without its nested lists) or one paragraph
// outside any list: the span of prose a reader takes as one statement.
type boundaryUnit struct {
	text  string
	spans []string
}

func unitOf(n ast.Node, src []byte) boundaryUnit {
	var u boundaryUnit
	var b strings.Builder
	_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch t := c.(type) {
		case *ast.List:
			return ast.WalkSkipChildren, nil
		case *ast.CodeSpan:
			s := textOf(t, src)
			u.spans = append(u.spans, s)
			b.WriteString(s)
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
	u.text = b.String()
	return u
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
// found in nodes. Raw HTML and comments are not units; headings are labels.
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

var (
	dbTypeSpan = regexp.MustCompile(`^db\.[A-Z][A-Za-z0-9]*$`)
	// typesStay matches a statement that database types are confined to
	// internal/db, in the indicative or as a rule (must, should, ...).
	typesStay = regexp.MustCompile(`(?i)\btypes?\s+` +
		`(?:(?:must|should|shall|will|need\s+to|needs\s+to|have\s+to|has\s+to|are\s+to|is\s+to|can\s+only|may\s+only)\s+)?` +
		`(?:only\s+)?(?:stay|stays|remain|remains|be\s+kept|are\s+kept|is\s+kept|be\s+confined|are\s+confined|is\s+confined)` +
		`(?:\s+only)?\s+(?:in|inside|within)\s+internal/db`)
	// negation matches a word that turns a statement of use into a denial.
	negation = regexp.MustCompile(`(?i)\b(?:not|never|no|none|nor|without|cannot)\b|n't\b`)
)

// checkModuleBoundaries requires, for each package in importers (the packages
// that import internal/db), one unit of "## Module Boundaries" that names the
// package path in a code span and holds a db.<Type> code span, and forbids
// any unit that says database types stay in internal/db and any unit that
// names an importer with a db.<Type> span but denies the use (a negation).
func checkModuleBoundaries(doc string, importers []string) error {
	if len(importers) == 0 {
		return errors.New("no package importing internal/db was found: the import scan is broken")
	}
	p := parse(doc)
	body, found := section(blocks(p), p.src, 2, "Module Boundaries")
	if !found {
		return fmt.Errorf("missing heading %q", "## Module Boundaries")
	}
	units := boundaryUnits(body, p.src)
	if len(units) == 0 {
		return errors.New("## Module Boundaries holds no list item or paragraph")
	}
	for _, u := range units {
		if typesStay.MatchString(u.text) {
			return fmt.Errorf("## Module Boundaries says database types stay in internal/db: %q", strings.TrimSpace(u.text))
		}
	}
	for _, pkg := range importers {
		for _, u := range units {
			if unitNamesPackageWithDBType(u, pkg) && negation.MatchString(u.text) {
				return fmt.Errorf("## Module Boundaries denies that `%s` uses a db.<Type>: %q", pkg, strings.TrimSpace(u.text))
			}
		}
	}
	for _, pkg := range importers {
		if !unitsNamePackageWithDBType(units, pkg) {
			return fmt.Errorf("## Module Boundaries has no item naming `%s` with a db.<Type> code span", pkg)
		}
	}
	return nil
}

func unitsNamePackageWithDBType(units []boundaryUnit, pkg string) bool {
	for _, u := range units {
		if unitNamesPackageWithDBType(u, pkg) {
			return true
		}
	}
	return false
}

func unitNamesPackageWithDBType(u boundaryUnit, pkg string) bool {
	var named, typed bool
	for _, s := range u.spans {
		if strings.TrimSuffix(strings.TrimSpace(s), "/") == pkg {
			named = true
		}
		if dbTypeSpan.MatchString(strings.TrimSpace(s)) {
			typed = true
		}
	}
	return named && typed
}

const goodBoundaries = "# O\n\n## Module Boundaries\n\n" +
	"- **Handlers** are thin.\n" +
	"- `internal/http/handlers` uses sqlc types directly: `db.User` and `db.Photo`.\n" +
	"- `internal/http/middleware` uses sqlc types directly, as a `db.User`.\n\n" +
	"## Next\n\nText.\n"

var boundaryImporters = []string{"internal/http/handlers", "internal/http/middleware"}

func TestModuleBoundaries(t *testing.T) {
	t.Parallel()

	sub := func(old, repl string) string {
		if !strings.Contains(goodBoundaries, old) {
			t.Fatalf("fixture text %q not in goodBoundaries", old)
		}
		return strings.Replace(goodBoundaries, old, repl, 1)
	}
	handlers := "- `internal/http/handlers` uses sqlc types directly: `db.User` and `db.Photo`.\n"
	middleware := "- `internal/http/middleware` uses sqlc types directly, as a `db.User`.\n"

	good := map[string]string{
		"list items":                 goodBoundaries,
		"paragraph":                  "# O\n\n## Module Boundaries\n\n`internal/http/handlers` and `internal/http/middleware` use sqlc types directly: `db.User`.\n",
		"trailing slash and wrapped": sub(handlers, "- `internal/http/handlers/` uses sqlc\n  types directly: `db.Photo`.\n"),
		"nested item holds both":     sub(middleware, "- Others:\n  - `internal/http/middleware` uses `db.User`.\n"),
		"negation in other unit":     sub("- **Handlers** are thin.\n", "- **Handlers** are thin: no business logic, not a `db.User` check.\n"),
		"types stay elsewhere":       sub("- **Handlers** are thin.\n", "- Domain types stay in `internal/app/`.\n"),
	}
	for name, doc := range good {
		if err := checkModuleBoundaries(doc, boundaryImporters); err != nil {
			t.Errorf("%s: good fixture rejected: %v", name, err)
		}
	}

	oldBullet := "- **Domain types** flow upward; database types stay in `internal/db/`.\n"
	bad := map[string]string{
		"old bullet kept next to correct ones":    sub(handlers, handlers+oldBullet),
		"old bullet as paragraph":                 sub(handlers, handlers+"\n"+oldBullet[2:]+"\n"),
		"old bullet worded sqlc types remain":     sub(handlers, handlers+"- sqlc types remain only in `internal/db`.\n"),
		"old bullet wrapped across lines":         sub(handlers, handlers+"- Database types stay\n  in `internal/db/`.\n"),
		"old rule with must":                      sub(handlers, handlers+"- Database types must stay in `internal/db/`.\n"),
		"old rule with should remain":             sub(handlers, handlers+"- sqlc types should remain inside `internal/db`.\n"),
		"old rule need to be kept":                sub(handlers, handlers+"- Database types need to be kept within `internal/db/`.\n"),
		"old rule are confined":                   sub(handlers, handlers+"- Database types are confined within `internal/db/`.\n"),
		"old rule may only stay":                  sub(handlers, handlers+"- DB types may only stay in `internal/db/`.\n"),
		"denies direct use":                       sub(handlers, "- `internal/http/handlers` does not use `db.User` directly.\n"),
		"denies with contraction":                 sub(handlers, "- `internal/http/handlers` doesn't touch `db.User`.\n"),
		"denies with never":                       sub(handlers, "- `internal/http/handlers` never sees a `db.Photo`.\n"),
		"denies with no longer":                   sub(handlers, "- `internal/http/handlers` no longer takes `db.User`.\n"),
		"denial next to correct bullet":           sub(handlers, handlers+"- `internal/http/handlers` does not use `db.User` directly.\n"),
		"denial for middleware":                   sub(middleware, "- `internal/http/middleware` cannot see `db.User`.\n"),
		"package in unrelated bullet":             sub(handlers, "- `internal/http/handlers` are thin.\n- Types are `db.User`.\n"),
		"db type in a different bullet":           sub(middleware, "- `internal/http/middleware` uses sqlc types directly.\n- Other: `db.User`.\n"),
		"package named without code span":         sub(handlers, "- internal/http/handlers uses sqlc types directly: `db.User`.\n"),
		"db type without code span":               sub(handlers, "- `internal/http/handlers` uses db.User directly.\n"),
		"db type not a type name":                 sub(handlers, "- `internal/http/handlers` uses `db.` and `db.user` and `mydb.User`.\n"),
		"nested item holds the type, parent does": sub(middleware, "- `internal/http/middleware` uses:\n  - `db.User`\n"),
		"item only in a comment":                  sub(handlers, "<!-- - `internal/http/handlers` uses `db.User`. -->\n"),
		"item only in a fence":                    sub(handlers, "```\n- `internal/http/handlers` uses `db.User`.\n```\n"),
		"item only under a heading":               sub(handlers, "### `internal/http/handlers` `db.User`\n"),
		"item in another section":                 sub(handlers, "") + "\n## Other\n\n- `internal/http/handlers` uses `db.User`.\n",
		"empty list item":                         sub(handlers, "-\n"),
		"no section":                              "# O\n\n## Other\n\n" + handlers + middleware,
		"empty section":                           "# O\n\n## Module Boundaries\n\n## Next\n\nText.\n",
		"heading in comment":                      "# O\n\n<!--\n## Module Boundaries\n-->\n" + handlers + middleware,
	}
	for name, doc := range bad {
		if err := checkModuleBoundaries(doc, boundaryImporters); err == nil {
			t.Errorf("%s: check passed, want failure", name)
		}
	}
	if err := checkModuleBoundaries(goodBoundaries, nil); err == nil {
		t.Error("no importers: check passed, want failure")
	}
	if err := checkModuleBoundaries(goodBoundaries, append([]string{"internal/http/other"}, boundaryImporters...)); err == nil {
		t.Error("extra importer not named: check passed, want failure")
	}

	real, err := os.ReadFile("01-system-overview.md")
	if err != nil {
		t.Fatal(err)
	}
	importers, err := dbImporters(os.DirFS(".."), httpDirs)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkModuleBoundaries(string(real), importers); err != nil {
		t.Errorf("01-system-overview.md: %v", err)
	}
}

func TestDBImporters(t *testing.T) {
	t.Parallel()

	file := func(imports string) *fstest.MapFile {
		return &fstest.MapFile{Data: []byte("package p\n\nimport (\n" + imports + ")\n\nvar _ = 1\n")}
	}
	fsys := fstest.MapFS{
		"go.mod":        {Data: []byte("// c\nmodule example.com/m\n\ngo 1.27\n")},
		"a/plain.go":    file("\t\"example.com/m/internal/db\"\n"),
		"b/alias.go":    file("\tstore \"example.com/m/internal/db\"\n"),
		"c/blank.go":    file("\t_ \"example.com/m/internal/db\"\n"),
		"d/other.go":    file("\t\"example.com/m/internal/app\"\n\t\"example.com/m/internal/dbx\"\n"),
		"e/testonly.go": file("\t\"fmt\"\n"),
		"e/x_test.go":   file("\t\"example.com/m/internal/db\"\n"),
		"f/comment.go":  {Data: []byte("package p\n\n// import \"example.com/m/internal/db\"\nvar s = \"example.com/m/internal/db\"\n")},
		"g/sub/deep.go": file("\t\"example.com/m/internal/db\"\n"),
		"g/shallow.go":  file("\t\"fmt\"\n"),
		"h/foreign.go":  file("\t\"other.com/x/internal/db\"\n"),
	}
	got, err := dbImporters(fsys, []string{"a", "b", "c", "d", "e", "f", "g", "h"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"a", "b", "c"}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("dbImporters = %v, want %v", got, want)
	}
	if _, err := dbImporters(fsys, []string{"missing"}); err == nil {
		t.Error("missing dir: want error")
	}
	if _, err := dbImporters(fstest.MapFS{}, []string{"a"}); err == nil {
		t.Error("no go.mod: want error")
	}
}
