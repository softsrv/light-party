package docs_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func readRepo(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// revert returns doc with the one occurrence of old replaced, failing the
// test when old is not in doc (so a doc edit cannot silently void a case).
func revert(t *testing.T, doc, old, repl string) string {
	t.Helper()
	if strings.Count(doc, old) != 1 {
		t.Fatalf("want exactly one %q in the doc, found %d", old, strings.Count(doc, old))
	}
	return strings.Replace(doc, old, repl, 1)
}

func migrationFS(names ...string) fs.FS {
	m := fstest.MapFS{}
	for _, n := range names {
		m["db/migrations/"+n] = &fstest.MapFile{Data: []byte("x")}
	}
	return m
}
