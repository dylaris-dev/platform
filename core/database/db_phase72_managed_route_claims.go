package database

import (
	"database/sql"
	"fmt"
)

// applyManagedRouteClaims records which server holds a managed (hub) route.
// route:<domain> goes away while the route's link is withdrawn and the hub's
// own table is out of Core's reach, so without this a route-only entry could
// take a domain a server still holds, and the two would overwrite each other
// once the link came back.
//
// Locks: none on an existing table but a brief SHARE ROW EXCLUSIVE on servers
// for the foreign key. An older Core replica never touches the table.
func applyManagedRouteClaims(db *sql.DB) error {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS managed_route_claims (
		domain     TEXT PRIMARY KEY,
		server_id  INTEGER NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
		link_token TEXT NOT NULL,
		seen_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
	)`); err != nil {
		return fmt.Errorf("managed route claims: %w", err)
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS managed_route_claims_server_idx ON managed_route_claims (server_id)`); err != nil {
		return fmt.Errorf("managed route claims: %w", err)
	}
	return nil
}
