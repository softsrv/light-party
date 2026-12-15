package docs_test

import (
	"fmt"
	"sort"
	"strings"
	"unicode"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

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

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
