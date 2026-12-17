package services

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"dylaris-core/store"
)

// managedClaimStale is how long a managed route may be missing from Redis,
// with its link still admitted, before its domain counts as free again. Well
// above both the republisher's and the hub's one-minute tick.
const managedClaimStale = 10 * time.Minute

type managedClaimStore interface {
	GetManagedRouteClaim(domain string) (*store.ManagedRouteClaim, error)
}

// ManagedRouteHeld reports whether a server still holds domain in the hub
// although route:<domain> may be missing: the hub withdraws the key with the
// link (suspended owner, link switched off) and writes it back with it. A
// missing link:<token> is exactly that state. With the link admitted and the
// route gone for longer than both sync loops take, the hub no longer has it.
func ManagedRouteHeld(ctx context.Context, st managedClaimStore, rdb *redis.Client, domain string) (bool, error) {
	c, err := st.GetManagedRouteClaim(domain)
	if err != nil || c == nil {
		return false, err
	}
	if c.Age < managedClaimStale {
		return true, nil
	}
	n, err := rdb.Exists(ctx, "link:"+c.LinkToken).Result()
	if err != nil {
		return false, fmt.Errorf("link of %s: %w", domain, err)
	}
	return n == 0, nil
}
