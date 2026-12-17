package corestorage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dylaris-core/storage"
)

func TestPurgeLibraryPrefixDeletesOnlyTheLibrary(t *testing.T) {
	base := t.TempDir()
	for _, f := range []string{"library/a.jar", "library/b/c.jar", "library-old/keep.jar", "ticket-attachments/1/x.png"} {
		p := filepath.Join(base, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	build := func(subPrefix string) (storage.StorageProvider, error) {
		if subPrefix != "" {
			t.Errorf("built a provider under %q, want the storage root", subPrefix)
		}
		return &storage.LocalProvider{BasePath: base}, nil
	}

	n, err := purgeLibraryPrefix(context.Background(), build)
	if err != nil {
		t.Fatalf("purge: %v", err)
	}
	if n != 2 {
		t.Errorf("deleted %d files, want 2", n)
	}
	if _, err := os.Stat(filepath.Join(base, "library")); !os.IsNotExist(err) {
		t.Errorf("library/ still exists: %v", err)
	}
	for _, keep := range []string{"library-old/keep.jar", "ticket-attachments/1/x.png"} {
		if _, err := os.Stat(filepath.Join(base, filepath.FromSlash(keep))); err != nil {
			t.Errorf("%s was touched: %v", keep, err)
		}
	}

	// A second run finds nothing and still succeeds: the marker is only an
	// optimisation, never what makes this safe to repeat.
	if n, err := purgeLibraryPrefix(context.Background(), build); err != nil || n != 0 {
		t.Errorf("second run = %d, %v; want 0, nil", n, err)
	}
}

// purgeFakeStore serves settings and records writes.
type purgeFakeStore struct {
	coreStorageFakeStore
}

func (f *purgeFakeStore) SetSetting(k, v string) error {
	f.values[k] = v
	return nil
}

// The purge deletes library/ at the Core storage root, so it may only run on an
// install the removed Library actually ran on. A fresh install (or one whose
// storage root is a shared NAS or bucket) can hold an unrelated library/ folder.
func TestPurgeLibraryStorageOnlyWhereTheLibraryRan(t *testing.T) {
	tests := []struct {
		name       string
		pending    bool
		purged     string
		wantGone   bool
		wantMarker bool
	}{
		{"fresh install keeps a foreign library/", false, "", false, false},
		{"upgraded install purges once", true, "", true, true},
		{"already purged does nothing", true, "2026-11-01T00:00:00Z", false, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			keep := filepath.Join(base, "library", "foreign.txt")
			if err := os.MkdirAll(filepath.Dir(keep), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(keep, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			// Validate wants a Linux-absolute path; drop the volume on Windows.
			root := filepath.ToSlash(strings.TrimPrefix(base, filepath.VolumeName(base)))
			values := map[string]string{KeyBackend: "path", KeyPath: root, KeyPathConfirm: "true"}
			if tc.pending {
				values[libraryPurgePendingKey] = "true"
			}
			if tc.purged != "" {
				values[libraryPurgedKey] = tc.purged
			}
			s := &Manager{Store: &purgeFakeStore{coreStorageFakeStore{values: values}}}
			s.PurgeLibraryStorage(context.Background())

			_, err := os.Stat(keep)
			if gone := os.IsNotExist(err); gone != tc.wantGone {
				t.Errorf("library/ deleted = %v, want %v (stat err %v)", gone, tc.wantGone, err)
			}
			if got := values[libraryPurgedKey] != ""; got != tc.wantMarker {
				t.Errorf("purged marker set = %v, want %v", got, tc.wantMarker)
			}
		})
	}
}

// failMarkerStore cannot record the finished purge.
type failMarkerStore struct{ purgeFakeStore }

func (f *failMarkerStore) SetSetting(k, v string) error {
	if k == libraryPurgedKey {
		return errors.New("db down")
	}
	return f.purgeFakeStore.SetSetting(k, v)
}

// The Library's files can only be where Core storage pointed on the first start
// after its removal. A location configured later may be a shared root with a
// library/ folder of its own.
func TestPurgeLibraryStorageNeverFollowsALaterLocation(t *testing.T) {
	newRoot := func(t *testing.T) (root, keep string) {
		base := t.TempDir()
		keep = filepath.Join(base, "library", "foreign.txt")
		if err := os.MkdirAll(filepath.Dir(keep), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(keep, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		return filepath.ToSlash(strings.TrimPrefix(base, filepath.VolumeName(base))), keep
	}
	configure := func(values map[string]string, root string) {
		values[KeyBackend], values[KeyPath], values[KeyPathConfirm] = "path", root, "true"
	}

	t.Run("configured only after the first start", func(t *testing.T) {
		values := map[string]string{libraryPurgePendingKey: "true"}
		s := &Manager{Store: &purgeFakeStore{coreStorageFakeStore{values: values}}}
		s.PurgeLibraryStorage(context.Background())
		root, keep := newRoot(t)
		configure(values, root)
		s.PurgeLibraryStorage(context.Background())
		if _, err := os.Stat(keep); err != nil {
			t.Errorf("a foreign library/ was deleted: %v", err)
		}
	})
	t.Run("moved before the purge was recorded", func(t *testing.T) {
		first, gone := newRoot(t)
		values := map[string]string{libraryPurgePendingKey: "true"}
		configure(values, first)
		st := purgeFakeStore{coreStorageFakeStore{values: values}}
		(&Manager{Store: &failMarkerStore{st}}).PurgeLibraryStorage(context.Background())
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("the first start did not purge: %v", err)
		}
		second, keep := newRoot(t)
		configure(values, second)
		(&Manager{Store: &st}).PurgeLibraryStorage(context.Background())
		if _, err := os.Stat(keep); err != nil {
			t.Errorf("a foreign library/ was deleted: %v", err)
		}
	})
	t.Run("same location retries", func(t *testing.T) {
		root, _ := newRoot(t)
		values := map[string]string{libraryPurgePendingKey: "true"}
		configure(values, root)
		st := purgeFakeStore{coreStorageFakeStore{values: values}}
		(&Manager{Store: &failMarkerStore{st}}).PurgeLibraryStorage(context.Background())
		(&Manager{Store: &st}).PurgeLibraryStorage(context.Background())
		if values[libraryPurgedKey] == "" {
			t.Error("the retry at the same location did not finish")
		}
	})
}
