package database

import (
	"database/sql"
	"fmt"
)

// applyLibraryRemoval drops what the removed Library feature left in the
// database: its per-path denylist, its navbar row and its feature flag. Every
// statement is a no-op once it has run, so it stays safe on every boot.
//
// The files themselves live in Core storage, not here; AppState.PurgeLibraryStorage
// deletes those once the storage config is known.
func applyLibraryRemoval(db *sql.DB) error {
	// Recorded BEFORE the leftovers go: they are the only evidence that the
	// Library ran here. PurgeLibraryStorage deletes library/ at the Core storage
	// root only with this key set, so a fresh install pointed at a shared root
	// keeps an unrelated library/ folder. The key name is
	// corestorage.libraryPurgePendingKey.
	if _, err := db.Exec(`INSERT INTO settings (key, value)
		SELECT 'library_purge_pending', 'true'
		WHERE to_regclass('library_disabled') IS NOT NULL
		   OR EXISTS (SELECT 1 FROM modules WHERE name = 'Library' AND url = '/library')
		   OR EXISTS (SELECT 1 FROM settings WHERE key = 'feature_library_enabled')
		ON CONFLICT (key) DO NOTHING`); err != nil {
		return fmt.Errorf("library removal: %w", err)
	}
	for _, q := range []string{
		`DROP TABLE IF EXISTS library_disabled`,
		`DELETE FROM modules WHERE name = 'Library' AND url = '/library'`,
		`DELETE FROM settings WHERE key = 'feature_library_enabled'`,
	} {
		if _, err := db.Exec(q); err != nil {
			return fmt.Errorf("library removal: %w", err)
		}
	}
	return nil
}
