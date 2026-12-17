package store

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/lib/pq"
)

// ManagedRouteClaim is a server's hold on a domain the hub routes. Age is how
// long ago the route was last seen live, on the database's clock.
type ManagedRouteClaim struct {
	Domain    string
	ServerID  int
	LinkToken string
	Age       time.Duration
}

// ManagedRouteSeen is one managed route as Redis holds it now.
type ManagedRouteSeen struct {
	Domain     string
	ServerUUID string
	LinkToken  string
}

// RecordManagedRoutes notes the managed routes that are live now. A route of a
// server this platform does not know is skipped. An unchanged row is rewritten
// only every few minutes: the caller runs each minute.
func (s *PostgresStore) RecordManagedRoutes(routes []ManagedRouteSeen) error {
	if len(routes) == 0 {
		return nil
	}
	domains, uuids, tokens := make([]string, len(routes)), make([]string, len(routes)), make([]string, len(routes))
	for i, r := range routes {
		domains[i], uuids[i], tokens[i] = r.Domain, r.ServerUUID, r.LinkToken
	}
	if _, err := s.db.Exec(`INSERT INTO managed_route_claims AS c (domain, server_id, link_token)
		SELECT r.domain, sv.id, r.token FROM unnest($1::text[], $2::text[], $3::text[]) AS r(domain, uuid, token)
		JOIN servers sv ON sv.uuid::text = r.uuid ORDER BY r.domain
		ON CONFLICT (domain) DO UPDATE SET server_id = EXCLUDED.server_id, link_token = EXCLUDED.link_token, seen_at = NOW()
		WHERE c.server_id <> EXCLUDED.server_id OR c.link_token <> EXCLUDED.link_token
			OR c.seen_at < NOW() - INTERVAL '3 minutes'`,
		pq.Array(domains), pq.Array(uuids), pq.Array(tokens)); err != nil {
		return fmt.Errorf("managed route claims: record: %w", err)
	}
	return nil
}

// GetManagedRouteClaim returns the hold on domain, or nil when there is none.
func (s *PostgresStore) GetManagedRouteClaim(domain string) (*ManagedRouteClaim, error) {
	c := ManagedRouteClaim{Domain: domain}
	var age float64
	err := s.db.QueryRow(`SELECT server_id, link_token, EXTRACT(EPOCH FROM NOW() - seen_at)
		FROM managed_route_claims WHERE domain = $1`, domain).Scan(&c.ServerID, &c.LinkToken, &age)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("managed route claims: get %s: %w", domain, err)
	}
	c.Age = time.Duration(age * float64(time.Second))
	return &c, nil
}

func (s *PostgresStore) DeleteManagedRouteClaim(domain string) error {
	if _, err := s.db.Exec(`DELETE FROM managed_route_claims WHERE domain = $1`, domain); err != nil {
		return fmt.Errorf("managed route claims: delete %s: %w", domain, err)
	}
	return nil
}
