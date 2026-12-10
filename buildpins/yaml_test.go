package buildpins_test

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

// The config reader handles block mappings and sequences, plain/quoted scalars,
// and block scalars. Unmodeled YAML (including aliases, merges and flow maps)
// must not stand in for policy-bearing declarations.
type node struct {
	file   string
	line   int
	text   string
	fields map[string]*node
	items  []*node
}

func (n *node) err(format string, args ...any) error {
	return fmt.Errorf("%s:%d: %s", n.file, n.line, fmt.Sprintf(format, args...))
}

func (n *node) field(key string) *node {
	if n == nil {
		return nil
	}
	return n.fields[key]
}

func (n *node) require(key string) (*node, error) {
	if child := n.field(key); child != nil {
		return child, nil
	}
	return nil, n.err("missing %s", key)
}

func (n *node) scalar() bool { return n.fields == nil && n.items == nil }

type yamlReader struct {
	file  string
	lines []string
	at    int
}

func uncomment(s string) string {
	var quote rune
	escaped := false
	for i, r := range s {
		switch {
		case escaped:
			escaped = false
		case quote == '"' && r == '\\':
			escaped = true
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '\'' || r == '"':
			quote = r
		case r == '#' && (i == 0 || unicode.IsSpace(rune(s[i-1]))):
			return strings.TrimSpace(s[:i])
		}
	}
	return strings.TrimSpace(s)
}

func indent(s string) int { return len(s) - len(strings.TrimLeft(s, " ")) }

func (p *yamlReader) peek() (int, string) {
	for p.at < len(p.lines) {
		s := p.lines[p.at]
		if text := uncomment(s); text != "" {
			return indent(s), text
		}
		p.at++
	}
	return -1, ""
}

func yaml(file, src string) (*node, error) {
	p := yamlReader{file: file, lines: strings.Split(src, "\n")}
	depth, _ := p.peek()
	n, err := p.block(depth)
	if err != nil {
		return nil, err
	}
	if n.fields == nil || depth != 0 {
		return nil, n.err("expected a top-level YAML mapping")
	}
	if d, _ := p.peek(); d >= 0 {
		return nil, (&node{file: file, line: p.at + 1}).err("unsupported trailing YAML entry")
	}
	return n, nil
}

func sequence(s string) bool { return s == "-" || strings.HasPrefix(s, "- ") }

func (p *yamlReader) block(depth int) (*node, error) {
	n := &node{file: p.file, line: p.at + 1}
	_, first := p.peek()
	if sequence(first) {
		n.items = []*node{}
	} else {
		n.fields = map[string]*node{}
	}
	if depth < 0 || depth > 100 {
		return nil, n.err("missing or unsupported YAML indentation")
	}
	for {
		d, s := p.peek()
		if d < depth || (d == depth && n.items == nil && sequence(s)) {
			break
		}
		line := p.at + 1
		raw := p.lines[p.at]
		p.at++
		if d != depth || strings.HasPrefix(raw[depth:], "\t") || sequence(s) != (n.items != nil) {
			return nil, (&node{file: p.file, line: line}).err("unsupported YAML indentation or entry")
		}
		if n.fields != nil {
			if err := p.entry(n, depth, line, s); err != nil {
				return nil, err
			}
			continue
		}
		value := strings.TrimSpace(s[1:])
		child := &node{file: p.file, line: line}
		var err error
		if yamlColon(value) >= 0 {
			child.fields = map[string]*node{}
			inner := depth + len(raw[depth:]) - len(strings.TrimLeft(raw[depth+1:], " "))
			err = p.entry(child, inner, line, value)
			if d, _ := p.peek(); err == nil && d > depth {
				if d != inner {
					return nil, child.err("unsupported YAML sequence mapping indentation")
				}
				var more *node
				more, err = p.block(inner)
				if err == nil {
					if more.fields == nil {
						return nil, more.err("expected YAML mapping")
					}
					for k, v := range more.fields {
						if e := child.add(k, v); e != nil {
							return nil, e
						}
					}
				}
			}
		} else {
			child, err = p.value(child, depth, value)
		}
		if err != nil {
			return nil, err
		}
		n.items = append(n.items, child)
	}
	return n, nil
}

func yamlColon(s string) int {
	var q byte
	escaped := false
	for i := range len(s) {
		c := s[i]
		switch {
		case escaped:
			escaped = false
		case q == '"' && c == '\\':
			escaped = true
		case q != 0:
			if c == q {
				q = 0
			}
		case c == '\'' || c == '"':
			q = c
		case c == ':' && (i+1 == len(s) || s[i+1] == ' '):
			return i
		}
	}
	return -1
}

func unquote(s string) string {
	if len(s) >= 2 && (s[0] == '\'' || s[0] == '"') && s[0] == s[len(s)-1] {
		return s[1 : len(s)-1]
	}
	return s
}

func (n *node) add(key string, child *node) error {
	if _, exists := n.fields[key]; exists {
		return child.err("duplicate YAML key %s", key)
	}
	n.fields[key] = child
	return nil
}

func (p *yamlReader) entry(parent *node, depth, line int, s string) error {
	n := &node{file: p.file, line: line}
	i := yamlColon(s)
	if i < 1 {
		return n.err("unsupported YAML mapping entry")
	}
	key, err := yamlString(n, strings.TrimSpace(s[:i]))
	if err != nil {
		return err
	}
	if key == "<<" || strings.ContainsAny(key, "&*!{}[]\\\"'") {
		return n.err("unsupported YAML key %s", key)
	}
	child, err := p.value(n, depth, strings.TrimSpace(s[i+1:]))
	if err != nil {
		return err
	}
	return parent.add(key, child)
}

func (p *yamlReader) value(n *node, depth int, s string) (*node, error) {
	switch {
	case s == "":
		if d, v := p.peek(); d > depth || d == depth && sequence(v) {
			child, err := p.block(d)
			if err != nil {
				return nil, err
			}
			child.line = n.line
			return child, nil
		}
	case strings.ContainsAny(s[:1], "|>"):
		if s != "|" && s != "|-" && s != "|+" && s != ">" && s != ">-" && s != ">+" {
			return nil, n.err("unsupported YAML block scalar")
		}
		var lines []string
		minIndent := -1
		for p.at < len(p.lines) {
			raw := p.lines[p.at]
			d := indent(raw)
			if strings.TrimSpace(raw) != "" {
				if d <= depth {
					break
				}
				if minIndent < 0 {
					minIndent = d
				}
				if d < minIndent {
					return nil, n.err("unsupported YAML block scalar indentation")
				}
			}
			if d >= minIndent && minIndent >= 0 {
				raw = raw[minIndent:]
			} else {
				raw = ""
			}
			lines = append(lines, raw)
			p.at++
		}
		var out strings.Builder
		for i, line := range lines {
			if i > 0 {
				prev := lines[i-1]
				if s[0] == '>' && line != "" && prev != "" && indent(line) == 0 && indent(prev) == 0 {
					out.WriteByte(' ')
				} else {
					out.WriteByte('\n')
				}
			}
			out.WriteString(line)
		}
		n.text = out.String()
	case strings.ContainsAny(s[:1], "&*!{"):
		return nil, n.err("unsupported YAML alias, tag or flow mapping")
	default:
		var err error
		n.text, err = yamlString(n, s)
		if err != nil {
			return nil, err
		}
	}
	return n, nil
}

func yamlString(n *node, s string) (string, error) {
	if strings.HasPrefix(s, `"`) {
		value, err := strconv.Unquote(s)
		if err != nil {
			return "", n.err("unsupported double-quoted YAML scalar")
		}
		return value, nil
	}
	if strings.HasPrefix(s, "'") {
		if len(s) < 2 || !strings.HasSuffix(s, "'") || strings.Contains(strings.ReplaceAll(s[1:len(s)-1], "''", ""), "'") {
			return "", n.err("unsupported single-quoted YAML scalar")
		}
		return strings.ReplaceAll(s[1:len(s)-1], "''", "'"), nil
	}
	return s, nil
}
