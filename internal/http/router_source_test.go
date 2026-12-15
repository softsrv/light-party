package http

import (
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const (
	forgotRoute    = "POST /auth/forgot-password"
	middlewarePath = "github.com/softsrv/light-party/internal/http/middleware"
)

// ── Type-checked source (the Go type checker decides, never spelling) ───────

// guardFset and guardImporter are shared by the type checks across this
// package's router tests so the standard library is loaded from source once
// per test binary.
var (
	guardFset         = token.NewFileSet()
	guardImporterOnce sync.Once
	guardImporter     types.Importer
)

// fixtureImporter resolves the import paths in srcs to in-memory packages and
// every other path through the shared source importer.
type fixtureImporter map[string]string

func (fi fixtureImporter) Import(path string) (*types.Package, error) {
	if src, ok := fi[path]; ok {
		f, err := parser.ParseFile(guardFset, path+"/fixture.go", src, 0)
		if err != nil {
			return nil, err
		}
		pkg, _, err := typeCheck(path, []*ast.File{f}, fi)
		return pkg, err
	}
	guardImporterOnce.Do(func() { guardImporter = importer.ForCompiler(guardFset, "source", nil) })
	return guardImporter.Import(path)
}

// typeCheck type-checks files as package path, recording uses, definitions,
// selections and constant values. Any type error is returned.
func typeCheck(path string, files []*ast.File, imp types.Importer) (*types.Package, *types.Info, error) {
	info := &types.Info{
		Types:      map[ast.Expr]types.TypeAndValue{},
		Defs:       map[*ast.Ident]types.Object{},
		Uses:       map[*ast.Ident]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
	}
	conf := types.Config{Importer: imp}
	pkg, err := conf.Check(path, guardFset, files, info)
	return pkg, info, err
}

// typedPackage is a type-checked package: its files and what the checker knows.
type typedPackage struct {
	files []*ast.File
	info  *types.Info
}

// checkDir parses and type-checks the non-test Go files of dir as path.
func checkDir(t *testing.T, dir, path string) typedPackage {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no Go sources in %s: %v", dir, err)
	}
	var files []*ast.File
	for _, p := range paths {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(guardFset, p, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", p, err)
		}
		files = append(files, f)
	}
	_, info, err := typeCheck(path, files, fixtureImporter{})
	if err != nil {
		t.Fatalf("type-check %s: %v", dir, err)
	}
	return typedPackage{files: files, info: info}
}

// checkSrc type-checks one fixture source as package path. deps maps import
// paths to the sources of fixture-only packages.
func checkSrc(t *testing.T, path, src string, deps map[string]string) typedPackage {
	t.Helper()
	f, err := parser.ParseFile(guardFset, path+"/x.go", src, 0)
	if err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	_, info, err := typeCheck(path, []*ast.File{f}, fixtureImporter(deps))
	if err != nil {
		t.Fatalf("type-check fixture: %v\n%s", err, src)
	}
	return typedPackage{files: []*ast.File{f}, info: info}
}
