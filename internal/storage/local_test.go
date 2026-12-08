package storage

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestLocalDiskRoundTrip(t *testing.T) {
	s, err := NewLocalDisk(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	ctx := context.Background()

	if err := s.Put(ctx, "users/abc/photo.jpg", strings.NewReader("hello")); err != nil {
		t.Fatalf("put: %v", err)
	}
	rc, err := s.Open(ctx, "users/abc/photo.jpg")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(got) != "hello" {
		t.Fatalf("got %q, want %q", got, "hello")
	}

	if err := s.Delete(ctx, "users/abc/photo.jpg"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := s.Open(ctx, "users/abc/photo.jpg"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("open after delete: got %v, want ErrNotFound", err)
	}
	if err := s.Delete(ctx, "users/abc/photo.jpg"); err != nil {
		t.Fatalf("delete missing: %v", err)
	}
}

func TestLocalDiskRejectsEscape(t *testing.T) {
	s, err := NewLocalDisk(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if err := s.Put(context.Background(), "../escape.jpg", strings.NewReader("x")); err == nil {
		t.Fatal("expected error writing outside root")
	}
}
