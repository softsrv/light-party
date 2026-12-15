package docs_test

import (
	"errors"
	"fmt"
	goast "go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"strconv"
	"strings"
)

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
