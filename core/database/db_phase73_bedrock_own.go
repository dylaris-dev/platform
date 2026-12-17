package database

import (
	"database/sql"
	"fmt"
)

// applyBedrockOwnGeyser adds Bedrock Mode B (the customer's own Geyser) to the
// two edition tables. An old row reads as edge, so nothing changes for it.
//
// Locks: ADD COLUMN with a constant default is metadata-only on Postgres 11+.
// An older Core replica ignores the columns; Mode B rows are stored with
// bedrock = false, so it reads them as Bedrock off.
func applyBedrockOwnGeyser(db *sql.DB) error {
	for _, table := range []string{"route_editions", "link_route_editions"} {
		for _, col := range []string{
			`bedrock_mode TEXT NOT NULL DEFAULT 'edge' CHECK (bedrock_mode IN ('edge','own'))`,
			`geyser_target TEXT NOT NULL DEFAULT ''`,
			`media_key_enc TEXT NOT NULL DEFAULT ''`,
		} {
			if _, err := db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN IF NOT EXISTS ` + col); err != nil {
				return fmt.Errorf("bedrock own geyser: %s: %w", table, err)
			}
		}
	}
	return nil
}
