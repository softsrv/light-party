package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
)

// LocalDisk stores blobs as files under a root directory.
type LocalDisk struct {
	root *os.Root
}

// NewLocalDisk creates dir if needed and returns a store rooted there. All
// access goes through os.Root, so a key can never escape the directory
// (including via symlinks or "..").
func NewLocalDisk(dir string) (*LocalDisk, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("create storage dir: %w", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open storage root: %w", err)
	}
	return &LocalDisk{root: root}, nil
}

// Close releases the root directory handle.
func (s *LocalDisk) Close() error { return s.root.Close() }

// Put writes to a temp file and renames it into place, so readers never see a
// partially written blob.
func (s *LocalDisk) Put(_ context.Context, key string, r io.Reader) error {
	name := filepath.FromSlash(key)
	if dir := path.Dir(key); dir != "." {
		if err := s.root.MkdirAll(filepath.FromSlash(dir), 0o750); err != nil {
			return fmt.Errorf("create blob dir: %w", err)
		}
	}

	tmp := name + ".tmp"
	f, err := s.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o640)
	if err != nil {
		return fmt.Errorf("create blob: %w", err)
	}
	if _, err := io.Copy(f, r); err != nil {
		_ = f.Close()
		_ = s.root.Remove(tmp)
		return fmt.Errorf("write blob: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = s.root.Remove(tmp)
		return fmt.Errorf("close blob: %w", err)
	}
	if err := s.root.Rename(tmp, name); err != nil {
		_ = s.root.Remove(tmp)
		return fmt.Errorf("commit blob: %w", err)
	}
	return nil
}

// Open returns the blob at key.
func (s *LocalDisk) Open(_ context.Context, key string) (io.ReadCloser, error) {
	f, err := s.root.Open(filepath.FromSlash(key))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("open blob: %w", err)
	}
	return f, nil
}

// Delete removes the blob at key.
func (s *LocalDisk) Delete(_ context.Context, key string) error {
	err := s.root.Remove(filepath.FromSlash(key))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("delete blob: %w", err)
	}
	return nil
}
