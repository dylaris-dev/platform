package corestorage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"dylaris-core/storage"
)

// libraryPurgedKey records that the removed Library's files are gone, so the
// purge runs once per installation rather than walking the storage every boot.
const libraryPurgedKey = "library_purged_at"

// libraryPurgePendingKey is set by database phase 49 (applyLibraryRemoval) when
// it found the Library's leftovers, i.e. the Library ran on this install. The
// first start replaces libraryPurgeUnpinned with the location to purge.
const (
	libraryPurgePendingKey = "library_purge_pending"
	libraryPurgeUnpinned   = "true"
)

// PurgeLibraryStorage deletes everything the removed Library left under the
// Core storage "library" prefix, once, and only on an install phase 49 found
// the Library's leftovers on (libraryPurgePendingKey).
//
// Only the location Core storage uses on the first start is ever purged. One
// configured later may be a shared root with a library/ folder of its own, so
// without a usable config, or once the location changed, the purge is closed
// without deleting: files left behind are harmless, a foreign folder is not.
//
// It never fails the boot. A storage or write error is logged and the marker
// stays unset, so the next start tries again.
func (s *Manager) PurgeLibraryStorage(ctx context.Context) {
	if s.Store == nil {
		return
	}
	done, err := s.Store.GetSetting(libraryPurgedKey)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		log.Printf("library purge: reading %s failed, retrying on the next start: %v", libraryPurgedKey, err)
		return
	}
	if done != "" {
		return
	}
	// Without the phase-49 evidence this install never ran the Library, and a
	// library/ folder at the storage root belongs to someone else.
	pending, err := s.Store.GetSetting(libraryPurgePendingKey)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		log.Printf("library purge: reading %s failed, retrying on the next start: %v", libraryPurgePendingKey, err)
		return
	}
	if pending == "" {
		return
	}
	cfg, err := s.EffectiveConfig()
	if err == nil {
		err = Validate(cfg)
	}
	location := strings.Join([]string{cfg.Backend, cfg.Path, cfg.S3Endpoint, cfg.S3Bucket, cfg.S3Prefix}, "|")
	if err != nil || (pending != libraryPurgeUnpinned && pending != location) {
		if err := s.Store.SetSetting(libraryPurgedKey, time.Now().UTC().Format(time.RFC3339)); err != nil {
			log.Printf("library purge: recording that there is nothing to purge failed, retrying on the next start: %v", err)
			return
		}
		log.Printf("library purge: Core storage is not configured or has moved, nothing was deleted; a %s/ folder the removed Library left behind can be deleted by hand", PrefixLibrary)
		return
	}
	if pending == libraryPurgeUnpinned {
		if err := s.Store.SetSetting(libraryPurgePendingKey, location); err != nil {
			log.Printf("library purge: recording the location failed, retrying on the next start: %v", err)
			return
		}
	}
	n, err := purgeLibraryPrefix(ctx, s.BuildProvider)
	if err != nil {
		log.Printf("library purge: failed, retrying on the next start: %v", err)
		return
	}
	if err := s.Store.SetSetting(libraryPurgedKey, time.Now().UTC().Format(time.RFC3339)); err != nil {
		log.Printf("library purge: deleted %d file(s) but could not record it, it runs again on the next start: %v", n, err)
		return
	}
	log.Printf("library purge: deleted %d file(s) of the removed Library from Core storage", n)
}

// purgeLibraryPrefix deletes the library/ namespace through a provider rooted at
// the Core storage root, and returns how many files it held. Rooted there
// because a provider scoped to library/ cannot delete its own root
// (storage.ErrDeleteRoot), and deleting the namespace as one path also removes
// the directory itself on a host path.
func purgeLibraryPrefix(ctx context.Context, build func(subPrefix string) (storage.StorageProvider, error)) (int, error) {
	root, err := build("")
	if err != nil {
		return 0, fmt.Errorf("build Core storage provider: %w", err)
	}
	files, err := storage.WalkProvider(ctx, root, PrefixLibrary)
	if err != nil {
		return 0, fmt.Errorf("list %s/: %w", PrefixLibrary, err)
	}
	if err := root.DeletePath(ctx, PrefixLibrary); err != nil {
		return 0, fmt.Errorf("delete %s/: %w", PrefixLibrary, err)
	}
	return len(files), nil
}
