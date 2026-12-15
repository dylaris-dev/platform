package storage

import (
	"context"
	"strings"
	"testing"
	"time"
)

// AWS S3 refuses a PutObject without a Content-Length, and an unseekable body
// with size 0 goes out chunked. A caller that knows the size (the storage
// migration copy, a core-storage backup target) must get it to the object
// store through every wrapper the live provider is built from.
func TestWriteFileSizedReachesTheObjectStore(t *testing.T) {
	res, _ := newTestRes(time.Millisecond, time.Minute)
	tests := []struct {
		name  string
		build func(fos *fakeObjectStore) func(ctx context.Context, key string, body string, size int64) error
		key   string
	}{
		{"s3 provider", func(fos *fakeObjectStore) func(context.Context, string, string, int64) error {
			p := &S3Provider{os: fos, prefix: "p"}
			return func(ctx context.Context, k, b string, n int64) error {
				return WriteFileSized(ctx, p, k, strings.NewReader(b), n)
			}
		}, "p/a/b.bin"},
		{"resilient s3 provider", func(fos *fakeObjectStore) func(context.Context, string, string, int64) error {
			p := NewS3ResilientProvider(&S3Provider{os: fos, prefix: "p"}, res)
			return func(ctx context.Context, k, b string, n int64) error {
				return WriteFileSized(ctx, p, k, strings.NewReader(b), n)
			}
		}, "p/a/b.bin"},
		{"core-storage backup adapter", func(fos *fakeObjectStore) func(context.Context, string, string, int64) error {
			a := NewCoreStorageBackupAdapter(NewS3ResilientProvider(&S3Provider{os: fos, prefix: "p"}, res))
			return func(ctx context.Context, k, b string, n int64) error {
				return a.Put(ctx, k, strings.NewReader(b), n)
			}
		}, "p/a/b.bin"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fos := newFakeObjectStore()
			if err := tc.build(fos)(context.Background(), "a/b.bin", "hello", 5); err != nil {
				t.Fatalf("write: %v", err)
			}
			if got := fos.putSizes[tc.key]; got != 5 {
				t.Errorf("object store got size %d, want 5", got)
			}
			if string(fos.m[tc.key]) != "hello" {
				t.Errorf("stored %q, want \"hello\"", fos.m[tc.key])
			}
		})
	}
}
