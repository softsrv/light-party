package docs_test

import (
	"errors"
	"io/fs"
)

// walkFiles calls fn with the path of every regular file under dir. A dir
// that does not exist holds no files.
func walkFiles(fsys fs.FS, dir string, fn func(p string)) error {
	return fs.WalkDir(fsys, dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if !d.IsDir() {
			fn(p)
		}
		return nil
	})
}
