package http

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const databaseImportPath = "github.com/softsrv/light-party/internal/db"

func TestHTTPDoesNotImportDB(t *testing.T) {
	err := filepath.WalkDir(".", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || filepath.Ext(path) != ".go" {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range file.Imports {
			importPath, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				return err
			}
			if importPath == databaseImportPath || strings.HasPrefix(importPath, databaseImportPath+"/") {
				t.Errorf("%s imports forbidden package %q", path, importPath)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("scan HTTP source imports: %v", err)
	}
}
