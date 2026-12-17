package store

import (
	"fmt"
	"log"

	"dylaris-core/pkg/crypto"
)

// RouteEdition is one route's player editions. Only routes that differ from
// the default (Java only) have a row.
type RouteEdition struct {
	Domain     string
	ServerID   int
	ServerUUID string
	Java       bool
	Bedrock    bool
	// Mode is "edge" (our Geyser) or "own" (the customer's, Mode B). An own
	// row is stored with Bedrock false so an older Core reads it as off.
	Mode         string
	GeyserTarget string
	MediaKey     []byte // unsealed; nil when none
}

// SetRouteEdition stores which editions a route takes. Java only is the
// default and is stored as no row, so every route that predates editions
// already reads as what it is.
func (s *PostgresStore) SetRouteEdition(serverID int, domain string, java, bedrock bool) error {
	if java && !bedrock {
		return s.DeleteRouteEdition(domain)
	}
	if _, err := s.db.Exec(`INSERT INTO route_editions (domain, server_id, java, bedrock) VALUES ($1, $2, $3, $4)
		ON CONFLICT (domain) DO UPDATE SET server_id = EXCLUDED.server_id, java = EXCLUDED.java,
			bedrock = EXCLUDED.bedrock, bedrock_mode = 'edge', geyser_target = '', updated_at = NOW()`, domain, serverID, java, bedrock); err != nil {
		return fmt.Errorf("route editions: set %s: %w", domain, err)
	}
	return nil
}

// SetRouteEditionOwn stores Mode B for a route: bedrock stays false on purpose
// (an older Core then reads Bedrock off). key is the media key and is used
// only when the row has none yet, so the customer's config stays valid across
// edge <-> own switches.
func (s *PostgresStore) SetRouteEditionOwn(serverID int, domain string, java bool, target string, key []byte) error {
	if s.bedrockKey == nil {
		return errNoBedrockKey
	}
	enc, err := crypto.Encrypt(s.bedrockKey, key)
	if err != nil {
		return fmt.Errorf("route editions: encrypt media key: %w", err)
	}
	if _, err := s.db.Exec(`INSERT INTO route_editions (domain, server_id, java, bedrock, bedrock_mode, geyser_target, media_key_enc)
		VALUES ($1, $2, $3, false, 'own', $4, $5)
		ON CONFLICT (domain) DO UPDATE SET server_id = EXCLUDED.server_id, java = EXCLUDED.java, bedrock = false,
			bedrock_mode = 'own', geyser_target = EXCLUDED.geyser_target,
			media_key_enc = CASE WHEN route_editions.media_key_enc = '' THEN EXCLUDED.media_key_enc ELSE route_editions.media_key_enc END,
			updated_at = NOW()`, domain, serverID, java, target, enc); err != nil {
		return fmt.Errorf("route editions: set own %s: %w", domain, err)
	}
	return nil
}

func (s *PostgresStore) DeleteRouteEdition(domain string) error {
	if _, err := s.db.Exec(`DELETE FROM route_editions WHERE domain = $1`, domain); err != nil {
		return fmt.Errorf("route editions: delete %s: %w", domain, err)
	}
	return nil
}

// ListRouteEditions lists every stored edition; serverID 0 means all servers.
func (s *PostgresStore) ListRouteEditions(serverID int) ([]RouteEdition, error) {
	rows, err := s.db.Query(`SELECT e.domain, e.server_id, sv.uuid, e.java, e.bedrock,
		e.bedrock_mode, e.geyser_target, e.media_key_enc
		FROM route_editions e JOIN servers sv ON sv.id = e.server_id
		WHERE $1 = 0 OR e.server_id = $1 ORDER BY e.domain`, serverID)
	if err != nil {
		return nil, fmt.Errorf("route editions: list: %w", err)
	}
	defer rows.Close()
	var out []RouteEdition
	for rows.Next() {
		var e RouteEdition
		var enc string
		if err := rows.Scan(&e.Domain, &e.ServerID, &e.ServerUUID, &e.Java, &e.Bedrock, &e.Mode, &e.GeyserTarget, &enc); err != nil {
			return nil, fmt.Errorf("route editions: scan: %w", err)
		}
		if e.MediaKey, err = s.decodeMediaKey(enc); err != nil {
			log.Printf("route editions: %s: media key unreadable, edition kept without it: %v", e.Domain, err)
			e.MediaKey = nil
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
