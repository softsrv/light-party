package docs_test

import (
	"errors"
	"fmt"
	goast "go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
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

// goFiles parses each non-test .go file directly in dir with mode.
func goFiles(fsys fs.FS, dir string, mode parser.Mode) ([]*goast.File, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	var out []*goast.File
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := fs.ReadFile(fsys, path.Join(dir, name))
		if err != nil {
			return nil, err
		}
		f, err := parser.ParseFile(fset, path.Join(dir, name), src, mode|parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, nil
}

// boundaryFacts are the facts of the code that "## Module Boundaries" in
// docs/01 states: which packages import internal/db, which types
// internal/app/models.go declares, and whether the layering test exists.
type boundaryFacts struct {
	importers    []string // dirs under cmd/ and internal/ (not internal/db) whose non-test files import internal/db, sorted
	models       []string // exported type names internal/app/models.go declares, in source order
	layeringTest bool     // internal/http/layering_test.go exists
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
			files, err := goFiles(fsys, p, parser.ImportsOnly)
			if err != nil {
				return err
			}
			read += len(files)
			for _, file := range files {
				if importsPath(file, want) {
					f.importers = append(f.importers, p)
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

	src, err := fs.ReadFile(fsys, modelsFile)
	if err != nil {
		return f, err
	}
	file, err := parser.ParseFile(token.NewFileSet(), modelsFile, src, parser.SkipObjectResolution)
	if err != nil {
		return f, err
	}
	for _, d := range file.Decls {
		g, ok := d.(*goast.GenDecl)
		if !ok || g.Tok != token.TYPE {
			continue
		}
		for _, s := range g.Specs {
			if ts := s.(*goast.TypeSpec); ts.Name.IsExported() {
				f.models = append(f.models, ts.Name.Name)
			}
		}
	}
	if len(f.models) == 0 {
		return f, fmt.Errorf("%s declares no exported type", modelsFile)
	}
	_, statErr := fs.Stat(fsys, layeringFile)
	f.layeringTest = statErr == nil
	return f, nil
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

// canonicalBoundary returns the exact sentences "## Module Boundaries" must
// hold for f: one per importer of internal/db; when no package under
// internal/http imports it, the sentence citing the layering test that keeps
// it so (an error when that test is gone); and the sentence naming the models.
func canonicalBoundary(f boundaryFacts) ([]string, error) {
	var out []string
	httpImports := false
	for _, d := range f.importers {
		out = append(out, "`"+d+"` imports `internal/db`.")
		if d == "internal/http" || strings.HasPrefix(d, "internal/http/") {
			httpImports = true
		}
	}
	if !httpImports {
		if !f.layeringTest {
			return nil, fmt.Errorf("%s is missing: the doc cannot cite it", layeringFile)
		}
		out = append(out, "No package under `internal/http` imports `internal/db`; `"+layeringFile+"` fails if one does.")
	}
	if len(f.models) == 0 {
		return nil, fmt.Errorf("%s declares no exported type", modelsFile)
	}
	names := make([]string, len(f.models))
	for i, m := range f.models {
		names[i] = "`app." + m + "`"
	}
	list := names[len(names)-1]
	if len(names) > 1 {
		list = strings.Join(names[:len(names)-1], ", ") + " and " + list
	}
	out = append(out, "`"+modelsFile+"` defines the types "+list+"; the HTTP layer uses them instead of the sqlc row types.")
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
// A new sentence in the section is added here together with its doc text: no
// test of wording decides whether a statement is allowed.
var boundaryAllowed = map[string]bool{
	"The codebase is organized around a strict layering rule:":                                 true,
	"Handlers are thin: parse input, call a service method, render output. No business logic.": true,
	"Repositories (`internal/db/`) are generated by sqlc: pure data access, no logic.":         true,
	"Services (`internal/app/`) orchestrate: validate business rules, call one or more repository " +
		"functions, and return application-owned types converted from the sqlc rows. Most results are " +
		"the models in `internal/app/models.go`; small types `internal/app` defines where no model fits " +
		"(such as `TokenResult` in `auth_service.go`) and values such as the blob reader (`io.ReadCloser`) " +
		"that `PhotoService.Open` returns beside the photo are returned too. No exported service method " +
		"returns an sqlc row type.": true,
	"Blob storage (`internal/storage/`) is a `BlobStore` interface plus a local-disk implementation. " +
		"Photo metadata lives in Postgres through `internal/db/`; the photo bytes live behind `BlobStore`, " +
		"which `internal/app/` calls.": true,
	"Cross-cutting concerns (auth, logging, security headers, body-size limit, rate limiting) live in " +
		"middleware and are composed on the router. There are no CSRF tokens; CSRF is mitigated by " +
		"`SameSite=Lax` cookies plus same-origin form posts.": true,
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
			case *ast.HTMLBlock:
				s := segmentsText(t.Lines(), src)
				if t.HasClosure() {
					s += string(t.ClosureLine.Value(src))
				}
				if isHTMLComment(s) {
					return ast.WalkSkipChildren, nil
				}
				bad = fmt.Errorf("## Module Boundaries holds an %s that is not one HTML comment (only comments are allowed): %q", c.Kind(), strings.TrimSpace(s))
			case *ast.RawHTML:
				s := segmentsText(t.Segments, src)
				if isHTMLComment(s) {
					return ast.WalkSkipChildren, nil
				}
				bad = fmt.Errorf("## Module Boundaries holds %s that is not one HTML comment (only comments are allowed): %q", c.Kind(), s)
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
	body, found := section(blocks(p), p.src, 2, "Module Boundaries")
	if !found {
		return fmt.Errorf("missing heading %q", "## Module Boundaries")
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
	importers:    []string{"cmd/app", "internal/app"},
	models:       []string{"User", "Photo", "Session"},
	layeringTest: true,
}

const (
	bIntro    = "The codebase is organized around a strict layering rule:\n"
	bDiagram  = "```\n" + boundaryDiagram + "\n```\n"
	bHandlers = "- **Handlers** are thin: parse input, call a service method, render output. No business logic.\n"
	bRepos    = "- **Repositories** (`internal/db/`) are generated by sqlc: pure data access, no logic.\n"
	bCmd      = "- `cmd/app` imports `internal/db`.\n"
	bApp      = "- `internal/app` imports `internal/db`.\n"
	bHTTP     = "- No package under `internal/http` imports `internal/db`; `internal/http/layering_test.go` fails if one does.\n"
	bModels   = "- `internal/app/models.go` defines the types `app.User`, `app.Photo` and `app.Session`; the HTTP layer uses them instead of the sqlc row types.\n"
	bCross    = "Cross-cutting concerns (auth, logging, security headers, body-size limit, rate limiting) live in middleware and are composed on the router. There are no CSRF tokens; CSRF is mitigated by `SameSite=Lax` cookies plus same-origin form posts.\n"
)

const goodBoundaries = "# O\n\n## Module Boundaries\n\n" + bIntro + "\n" + bDiagram + "\n" +
	bHandlers + bRepos + bCmd + bApp + bHTTP + bModels + "\n" + bCross + "\n## Next\n\nText.\n"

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
		"one word changed":        sub(bApp, "- `internal/app` avoids `internal/db`.\n"),
		"canonical plus a clause": sub(bApp, "- `internal/app` imports `internal/db`. Not really.\n"),
		"allowed sentence edited": sub(bRepos, "- **Repositories** (`internal/db/`) are generated by sqlc and hold every type.\n"),
		"package without span":    sub(bApp, "- internal/app imports `internal/db`.\n"),
		"missing importer":        sub(bApp, ""),
		"missing http sentence":   sub(bHTTP, ""),
		"missing models sentence": sub(bModels, ""),
		"models list short":       sub(bModels, "- `internal/app/models.go` defines the types `app.User` and `app.Photo`; the HTTP layer uses them instead of the sqlc row types.\n"),
		"autolink in allowed":     reposPlus(" <https://example.com/db-types-stay-in-db>"),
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
		importers:    []string{"cmd/app", "internal/app", "internal/blank", "internal/deep/a/b/c", "internal/dot"},
		models:       []string{"User", "Photo", "Session"},
		layeringTest: true,
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("scanBoundaryFacts = %v, want %v", got, want)
	}

	// No importer at all is a fact, not an error.
	none := fstest.MapFS{
		"go.mod":          {Data: []byte(goMod)},
		modelsFile:        {Data: []byte("package app\n\ntype User struct{}\n")},
		"cmd/app/main.go": file("\t\"fmt\"\n", "var _ = fmt.Sprint"),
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
	if _, err := canonicalBoundary(boundaryFacts{importers: []string{"internal/app"}, models: []string{"User"}}); err == nil {
		t.Error("layering test missing, http sentence generated: want error")
	}
	s, err := canonicalBoundary(boundaryFacts{importers: []string{"internal/http/handlers"}, models: []string{"User"}})
	if err != nil {
		t.Fatalf("http importer without layering test: %v", err)
	}
	wantS := []string{
		"`internal/http/handlers` imports `internal/db`.",
		"`internal/app/models.go` defines the types `app.User`; the HTTP layer uses them instead of the sqlc row types.",
	}
	if strings.Join(s, "\n") != strings.Join(wantS, "\n") {
		t.Errorf("canonicalBoundary = %q, want %q", s, wantS)
	}
	if _, err := canonicalBoundary(boundaryFacts{layeringTest: true}); err == nil {
		t.Error("no models: want error")
	}
}
