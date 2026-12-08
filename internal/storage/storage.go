// Package storage abstracts where binary blobs (user photos) live.
//
// Photo metadata lives in Postgres; the bytes live behind BlobStore. The local
// disk implementation is for development and single-host deployments. Swap in
// an object-storage implementation (S3, R2, GCS) for production without
// touching the service or HTTP layers.
package storage

import (
	"context"
	"errors"
	"io"
)

// ErrNotFound is returned when a key does not exist in the store.
var ErrNotFound = errors.New("storage: blob not found")

// BlobStore stores opaque blobs addressed by a slash-separated key.
type BlobStore interface {
	// Put writes r to key, replacing any existing blob.
	Put(ctx context.Context, key string, r io.Reader) error
	// Open returns a reader for key. Callers must close it.
	Open(ctx context.Context, key string) (io.ReadCloser, error)
	// Delete removes key. Deleting a missing key is not an error.
	Delete(ctx context.Context, key string) error
}
