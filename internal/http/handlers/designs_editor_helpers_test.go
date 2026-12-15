package handlers_test

import (
	"html"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// editorElement records the explicit tag nesting in our rendered templates.
// This is a markup check, not a browser's HTML parser or layout engine.
type editorElement struct {
	name     string
	attrs    map[string]string
	parent   *editorElement
	children []*editorElement
	text     string
}

var (
	editorTags  = regexp.MustCompile(`(?s)<!--.*?-->|<(/?)([a-zA-Z][\w-]*)((?:[^>"']|"[^"]*"|'[^']*')*)>`)
	editorAttrs = regexp.MustCompile(`\s+([\w:-]+)(?:="([^"]*)"|='([^']*)'|=([^\s>]+))?`)
)

func editorMarkup(t *testing.T, body string) *editorElement {
	t.Helper()
	root := &editorElement{}
	parent := root
	last := 0
	for _, loc := range editorTags.FindAllStringSubmatchIndex(body, -1) {
		parent.text += body[last:loc[0]]
		last = loc[1]
		if loc[2] < 0 { // comment
			continue
		}
		name := body[loc[4]:loc[5]]
		if loc[2] != loc[3] {
			if parent.name != name {
				t.Fatalf("unexpected closing %s inside %s", name, parent.name)
			}
			parent = parent.parent
			continue
		}
		raw := body[loc[6]:loc[7]]
		e := &editorElement{name: name, attrs: map[string]string{}, parent: parent}
		for _, a := range editorAttrs.FindAllStringSubmatch(raw, -1) {
			e.attrs[a[1]] = html.UnescapeString(a[2] + a[3] + a[4])
		}
		parent.children = append(parent.children, e)
		switch name {
		case "meta", "link", "img", "input", "br", "hr", "source", "wbr":
			continue
		}
		if !strings.HasSuffix(raw, "/") {
			parent = e
		}
	}
	if parent != root {
		t.Fatalf("unclosed %s", parent.name)
	}
	return root
}

func (e *editorElement) find(name, attr, value string) *editorElement {
	got, present := e.attrs[attr]
	if (name == "" || e.name == name) && (attr == "" || present && (value == "" || got == value)) {
		return e
	}
	for _, child := range e.children {
		if found := child.find(name, attr, value); found != nil {
			return found
		}
	}
	return nil
}

func (e *editorElement) require(t *testing.T, name, attr, value string) *editorElement {
	t.Helper()
	found := e.find(name, attr, value)
	if found == nil {
		t.Fatalf("no %q with %s=%q in %s", name, attr, value, e.name)
	}
	return found
}

func (e *editorElement) checkClasses(t *testing.T, classes ...string) {
	t.Helper()
	for _, class := range classes {
		if !slices.Contains(strings.Fields(e.attrs["class"]), class) {
			t.Errorf("%s class=%q lacks %q", e.name, e.attrs["class"], class)
		}
	}
}
