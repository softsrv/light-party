package docs_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
)

const templatePurpose = "A production-ready web application built for longevity"

// markdown is the one parser every rendered check goes through: CommonMark
// plus GFM tables, so a table is read as rows and cells.
var markdown = goldmark.New(goldmark.WithExtensions(extension.Table))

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

// ── docs/05-infrastructure.md against the Dockerfile and the Makefile ──────

var (
	uidRe      = regexp.MustCompile(`\b(UID|GID)\s*[:=]?\s*(\d+)`)
	userRe     = regexp.MustCompile(`\bUSER\s+(\d+)(?::(\d+))?`)
	entryRe    = regexp.MustCompile(`\bENTRYPOINT\s*(\[[^\]]*\])`)
	buildOutRe = regexp.MustCompile(`\bgo build\b.*?\s-o\s+(\S+)`)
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
// the code spans inside text.
type entry struct {
	text  string
	spans [][2]int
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
	return normalizeSpace(rest), true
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
		lines := t.Lines()
		for i := 0; i < lines.Len(); i++ {
			seg := lines.At(i)
			c.out = append(c.out, entry{text: strings.TrimRight(string(seg.Value(c.src)), "\r\n")})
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

// codeSpans returns the text of each code span under n.
func codeSpans(n ast.Node, src []byte) []string {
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

// dockerFacts are the values the Dockerfile fixes.
type dockerFacts struct {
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

// joinContinuations folds backslash-continued lines into one.
func joinContinuations(s string) string { return strings.ReplaceAll(s, "\\\n", " ") }

func parseDockerfile(src string) (dockerFacts, error) {
	d := dockerFacts{images: map[string]string{}, workdir: "/"}
	var copies []string
	resolve := func(p string) string {
		if strings.HasPrefix(p, "/") {
			return path.Clean(p)
		}
		return path.Join(d.workdir, p)
	}
	for _, line := range strings.Split(joinContinuations(src), "\n") {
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
			if m := buildOutRe.FindStringSubmatch(line); m != nil {
				d.buildOut = append(d.buildOut, m[1])
			}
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

// makeFacts are the targets of a Makefile and their expanded recipes.
type makeFacts struct {
	order   []string
	recipes map[string][]string // target -> recipe lines, variables expanded, @-+ stripped
}

func normalizeSpace(s string) string { return strings.Join(strings.Fields(s), " ") }

func parseMakefile(src string) (makeFacts, error) {
	m := makeFacts{recipes: map[string][]string{}}
	vars := map[string]string{}
	type rawRule struct {
		name  string
		lines []string
	}
	var rules []rawRule
	current := -1
	for _, line := range strings.Split(joinContinuations(src), "\n") {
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
				l = strings.TrimLeft(normalizeSpace(expand(l)), "@-+ ")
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
func (m makeFacts) devOnly(target string) bool {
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
func (m makeFacts) devOnlyTargets() []string {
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
func (m makeFacts) all() []string {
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
func checkMakeRows(nodes []ast.Node, src []byte, m makeFacts, bad func(string, ...any)) map[string]bool {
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
			for _, span := range codeSpans(cells[0], src) {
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
			for _, span := range codeSpans(cells[1], src) {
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
	d, err := parseDockerfile(dockerfile)
	if err != nil {
		return err
	}
	m, err := parseMakefile(makefile)
	if err != nil {
		return err
	}
	var problems []string
	bad := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	p := parse(doc)
	top := blocks(p)
	checkNoRawHTML(top, p.src, bad)
	entries := visibleEntries(top, p.src)

	makeImages := map[string]bool{}
	var makeBuildOut []string
	for _, l := range m.all() {
		for _, a := range imageRefRe.FindAllStringSubmatch(l, -1) {
			makeImages[a[1]+":"+a[2]] = true
		}
		if o := buildOutRe.FindStringSubmatch(l); o != nil {
			makeBuildOut = append(makeBuildOut, o[1])
		}
	}
	// A `go build -o` the doc shows is owned by the file that runs it: under
	// ## Docker the Dockerfile builds, anywhere else a reader builds on the
	// host through the Makefile. Each is compared with its own owner only.
	dockerBody, foundDocker := section(top, p.src, 2, "Docker")
	if !foundDocker {
		bad("missing heading %q", "## Docker")
	}
	var hostNodes []ast.Node
	for _, n := range top {
		if !slices.Contains(dockerBody, n) {
			hostNodes = append(hostNodes, n)
		}
	}
	checkBuildOut := func(nodes []ast.Node, want []string, owner string) {
		for _, e := range visible(nodes, p.src) {
			for _, r := range buildOutRe.FindAllStringSubmatch(e, -1) {
				if !slices.Contains(want, r[1]) {
					bad("doc says go build -o %s, the %s builds to %q", r[1], owner, want)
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
	for _, en := range entries {
		e := en.text
		for _, u := range uidRe.FindAllStringSubmatch(e, -1) {
			want := d.uid
			if u[1] == "GID" {
				want = d.gid
			}
			if u[2] != want {
				bad("doc says %s %s, the Dockerfile USER sets %q", u[1], u[2], want)
			}
		}
		for _, u := range userRe.FindAllStringSubmatch(e, -1) {
			if u[1] != d.uid || (u[2] != "" && u[2] != d.gid) {
				bad("doc says USER %s:%s, the Dockerfile USER is %s:%s", u[1], u[2], d.uid, d.gid)
			}
		}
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

	if body, found := section(top, p.src, 2, "Makefile"); !found {
		bad("missing heading %q", "## Makefile")
	} else {
		documented := checkMakeRows(body, p.src, m, bad)
		for _, t := range m.order {
			if !documented[t] {
				bad("Makefile target %q is not documented in a table row of ## Makefile", t)
			}
		}
	}

	if body, found := section(top, p.src, 3, ".dockerignore"); !found {
		bad("missing heading %q", "### .dockerignore")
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

	if body, found := section(top, p.src, 2, "Production Deployment Checklist"); !found {
		bad("missing heading %q", "## Production Deployment Checklist")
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
				bad("production checklist shows %q outside its list; the checklist is its approved items only (%s)", normalizeSpace(strings.Join(v, " ")), update)
			}
			continue
		}
		for li := list.FirstChild(); li != nil; li = li.NextSibling() {
			it := checklistItem{text: normalizeSpace(strings.Join(visible([]ast.Node{li}, src), " ")), links: linkDestinations(li)}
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
		"checklist names a host-only target":     approving(doc(app, app+"\n- Run ^clean^ and ^make build^"), "Run clean and make build"),
		"checklist item emphasis and wrapping":   doc("how this is done is not decided yet", "how this is done\n  is **not decided yet**"),
		"checklist item hidden comment":          doc("(see [Release](#release))", "(see [Release](#release))<!-- run migrate on the host -->"),
		"checklist trailing comment procedure":   doc("- Container runs as UID 4242\n", "- Container runs as UID 4242\n<!-- Before switching traffic, apply the pending SQL files in order against the production database using psql. -->\n"),
		"checklist item in a comment":            doc("- Container runs as UID 4242\n", "- Container runs as UID 4242\n- <!-- apply the SQL files with psql -->\n"),
		"checklist then a multi-line comment":    doc("- Container runs as UID 4242\n", "- Container runs as UID 4242\n\n<!--\nBefore switching traffic, apply the SQL with psql.\n-->\n"),
		"comment between checklist items":        doc(app+"\n", app+"\n<!-- apply the SQL with psql -->\n"),
		"comment after a bullet on its line":     doc("- Container runs as UID 4242\n", "- Container runs as UID 4242 <!-- apply the SQL with psql -->\n"),
		"comment mid-paragraph":                  doc("The container runs as UID 4242.", "The container runs <!-- as UID 1000 --> as UID 4242."),
		"comment opens a correct paragraph":      doc("The container runs as UID 4242.", "<!-- UID 1000 --> The container runs as UID 4242."),
		"comment then an accurate heading-like":  doc("The container runs as UID 4242.", "<!-- UID 1000 --> ## The container runs as UID 4242."),
		"checklist names a longer word": approving(infraInput{swap(goodInfraDoc, app, app+"\n- No cleanup or clean-all step exists"),
			goodDockerfile, swap(goodMakefile, "\trm -rf $(BIN_DIR)\n", "\t$(DEV_EXEC) rm -rf $(BIN_DIR)\n"), nil}, "No cleanup or clean-all step exists"),
	}

	bad := map[string]infraInput{
		"UID in prose":      doc("The container runs as UID 4242.", "The container runs as UID 1000."),
		"UID in fence":      doc("Run as UID 4242, GID 4243", "Run as UID 1000, GID 4243"),
		"GID in fence":      doc("GID 4243", "GID 1000"),
		"USER in fence":     doc("USER 4242:4243", "USER 1000"),
		"USER gid in fence": doc("USER 4242:4243", "USER 4242:1000"),
		"UID in code span":  doc("The container runs", "The container (^UID 1000^) runs"),
		"UID in table cell": doc("run inside the dev app container", "run as UID 1000"),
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
