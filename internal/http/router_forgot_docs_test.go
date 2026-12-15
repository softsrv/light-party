package http

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yuin/goldmark"
	mdast "github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	east "github.com/yuin/goldmark/extension/ast"
	mdparser "github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

// ── 1.5 docs agree ───────────────────────────────────────────────────────────

var docMarkdown = goldmark.New(goldmark.WithExtensions(extension.Table))

// inlineText concatenates the text and code-span content under n.
func inlineText(n mdast.Node, src []byte) string {
	var b strings.Builder
	_ = mdast.Walk(n, func(c mdast.Node, entering bool) (mdast.WalkStatus, error) {
		if !entering {
			return mdast.WalkContinue, nil
		}
		switch v := c.(type) {
		case *mdast.Text:
			b.Write(v.Segment.Value(src))
		case *mdast.String:
			b.Write(v.Value)
		}
		return mdast.WalkContinue, nil
	})
	return b.String()
}

func TestForgotPasswordDocsAgree(t *testing.T) {
	t.Run("docs/03-auth.md rate limit section", func(t *testing.T) {
		src, err := os.ReadFile(filepath.Join("..", "..", "docs", "03-auth.md"))
		if err != nil {
			t.Fatal(err)
		}
		if v := rateLimitDocViolations(src); len(v) > 0 {
			t.Fatalf("docs/03-auth.md: %v", v)
		}
	})

	t.Run("rate limit doc check rejects reversed or detached ownership", func(t *testing.T) {
		const head = "## Password Reset Flow\n\n### Request Reset (`POST /auth/forgot-password`)\n\n1. Always return 200.\n\n## Rate Limiting\n\n" +
			"| Endpoint | Limit | Window | Key |\n|---|---|---|---|\n| `POST /auth/forgot-password` | 10 requests | 1 hour | IP address |\n\n"
		const link = "(see [Password Reset](#request-reset-post-authforgot-password))."
		good := head + "The per-address cap on forgot-password (3 per hour per normalized email) is not a middleware limiter: it is counted once, in the service, from the database " + link + "\n\n## Next\n"
		if v := rateLimitDocViolations([]byte(good)); len(v) != 0 {
			t.Fatalf("good fixture rejected: %v", v)
		}
		bad := map[string]string{
			"ownership reversed":                    head + "The per-address cap on forgot-password (3 per hour per normalized email) is not counted in the service: it is a middleware limiter, from the database " + link + "\n",
			"ownership negated":                     head + "The per-address cap on forgot-password (3 per hour per normalized email) is not a middleware limiter: it is not counted once, in the service, from the database " + link + "\n",
			"link to a heading that does not exist": head + "The per-address cap on forgot-password (3 per hour per normalized email) is not a middleware limiter: it is counted once, in the service, from the database (see [Password Reset](#request-reset-gone)).\n",
			"statement outside the rate limit section": "## Password Reset Flow\n\n### Request Reset (`POST /auth/forgot-password`)\n\nThe per-address cap on forgot-password (3 per hour per normalized email) is not a middleware limiter: it is counted once, in the service, from the database " + link + "\n\n## Rate Limiting\n\n" +
				"| Endpoint | Limit | Window | Key |\n|---|---|---|---|\n| `POST /auth/forgot-password` | 10 requests | 1 hour | IP address |\n",
			"row keyed on email": strings.Replace(good, "| IP address |", "| lowercase email |", 1),
		}
		for name, src := range bad {
			if v := rateLimitDocViolations([]byte(src)); len(v) == 0 {
				t.Errorf("%s: accepted", name)
			}
		}
	})

	t.Run("CLAUDE.md rate-limit line", func(t *testing.T) {
		src, err := os.ReadFile(filepath.Join("..", "..", "CLAUDE.md"))
		if err != nil {
			t.Fatal(err)
		}
		if v := claudeRateLimitViolations(src); len(v) > 0 {
			t.Fatalf("CLAUDE.md: %v", v)
		}
	})

	t.Run("CLAUDE.md check rejects reversed ownership", func(t *testing.T) {
		good := "In-memory. Key functions: `IPKeyFunc`, `CookieRefreshTokenKeyFunc`. Limits: forgot-password 10/hr per IP (the 3/hr per-address cap lives in `AuthService.RequestPasswordReset`), reset-password 5/hr.\n"
		if v := claudeRateLimitViolations([]byte(good)); len(v) != 0 {
			t.Fatalf("good fixture rejected: %v", v)
		}
		for name, src := range map[string]string{
			"cap moved to middleware": strings.Replace(good, "lives in `AuthService.RequestPasswordReset`", "lives in the forgot-password middleware limiter", 1),
			"cap not in the service":  strings.Replace(good, "lives in", "no longer lives in", 1),
			"email key listed":        strings.Replace(good, "`CookieRefreshTokenKeyFunc`", "`CookieRefreshTokenKeyFunc`, `FormEmailKeyFunc`", 1),
		} {
			if v := claudeRateLimitViolations([]byte(src)); len(v) == 0 {
				t.Errorf("%s: accepted", name)
			}
		}
	})
}

// serviceCapStatement is the one sentence docs/03-auth.md's Rate Limiting
// section states the per-address cap's owner with, as rendered text.
const serviceCapStatement = "The per-address cap on forgot-password (3 per hour per normalized email) is not a middleware limiter: it is counted once, in the service, from the database (see Password Reset)."

// rateLimitDocViolations parses src as Markdown and returns what is wrong
// with its Rate Limiting section: the forgot-password row must read 10
// requests / 1 hour / IP address, and a paragraph of that section must be
// exactly serviceCapStatement, linking to the id of the Request Reset heading
// the document really has.
func rateLimitDocViolations(src []byte) []string {
	md := goldmark.New(goldmark.WithExtensions(extension.Table), goldmark.WithParserOptions(mdparser.WithAutoHeadingID()))
	root := md.Parser().Parse(text.NewReader(src))

	var resetID string
	var inSection bool
	var rowCells []string
	var statement bool
	var statementLinks []string
	for n := root.FirstChild(); n != nil; n = n.NextSibling() {
		if h, ok := n.(*mdast.Heading); ok {
			title := strings.TrimSpace(inlineText(h, src))
			if h.Level == 3 && strings.HasPrefix(title, "Request Reset") && strings.Contains(title, "/auth/forgot-password") {
				if id, ok := h.AttributeString("id"); ok {
					if b, ok := id.([]byte); ok {
						resetID = string(b)
					}
				}
			}
			if h.Level <= 2 {
				inSection = h.Level == 2 && title == "Rate Limiting"
			}
			continue
		}
		if !inSection {
			continue
		}
		switch v := n.(type) {
		case *east.Table:
			_ = mdast.Walk(v, func(c mdast.Node, entering bool) (mdast.WalkStatus, error) {
				if row, ok := c.(*east.TableRow); ok && entering {
					var cells []string
					for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
						cells = append(cells, strings.TrimSpace(inlineText(cell, src)))
					}
					if len(cells) > 0 && cells[0] == forgotRoute {
						rowCells = cells
					}
				}
				return mdast.WalkContinue, nil
			})
		case *mdast.Paragraph:
			if strings.Join(strings.Fields(inlineText(v, src)), " ") != serviceCapStatement {
				continue
			}
			statement = true
			_ = mdast.Walk(v, func(c mdast.Node, entering bool) (mdast.WalkStatus, error) {
				if l, ok := c.(*mdast.Link); ok && entering {
					statementLinks = append(statementLinks, string(l.Destination))
				}
				return mdast.WalkContinue, nil
			})
		}
	}

	var out []string
	want := []string{forgotRoute, "10 requests", "1 hour", "IP address"}
	if strings.Join(rowCells, "|") != strings.Join(want, "|") {
		out = append(out, fmt.Sprintf("Rate Limiting forgot-password row = %q, want %q", rowCells, want))
	}
	if !statement {
		out = append(out, fmt.Sprintf("Rate Limiting section has no paragraph reading %q", serviceCapStatement))
	}
	if resetID == "" {
		out = append(out, "no Request Reset (POST /auth/forgot-password) heading")
	} else if statement && (len(statementLinks) != 1 || statementLinks[0] != "#"+resetID) {
		out = append(out, fmt.Sprintf("service-cap statement links to %q, want exactly %q", statementLinks, "#"+resetID))
	}
	return out
}

// claudeForgotClause is the clause of CLAUDE.md's rate-limit paragraph that
// gives the forgot-password limit and the per-address cap's owner.
const claudeForgotClause = "forgot-password 10/hr per IP (the 3/hr per-address cap lives in AuthService.RequestPasswordReset)"

// claudeRateLimitViolations parses src as Markdown and returns what is wrong
// with its rate-limit paragraph (the one listing "Key functions:"): it names
// no FormEmailKeyFunc and holds claudeForgotClause verbatim.
func claudeRateLimitViolations(src []byte) []string {
	root := docMarkdown.Parser().Parse(text.NewReader(src))
	var line string
	_ = mdast.Walk(root, func(n mdast.Node, entering bool) (mdast.WalkStatus, error) {
		if p, ok := n.(*mdast.Paragraph); ok && entering {
			if s := inlineText(p, src); strings.Contains(s, "Key functions:") {
				line = strings.Join(strings.Fields(s), " ")
			}
		}
		return mdast.WalkContinue, nil
	})
	if line == "" {
		return []string{"no rate-limit paragraph listing key functions"}
	}
	var out []string
	if strings.Contains(line, "FormEmailKeyFunc") {
		out = append(out, fmt.Sprintf("still lists FormEmailKeyFunc: %q", line))
	}
	if !strings.Contains(line, claudeForgotClause) {
		out = append(out, fmt.Sprintf("rate-limit line %q does not hold %q", line, claudeForgotClause))
	}
	return out
}
