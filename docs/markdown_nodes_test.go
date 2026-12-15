package docs_test

import "github.com/yuin/goldmark/ast"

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
