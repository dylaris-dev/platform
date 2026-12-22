package services

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"sort"
	"strconv"
	"strings"

	"dylaris-core/store"

	"github.com/redis/go-redis/v9"
)

// RouteEditionsKey is the per-route edition hash the edge and the
// bedrock-bridge read (gateway repo, edge/cmd/route_editions.go, compiles its
// own reader): domain -> "both" | "bedrock" | "none". A domain without a
// field is Java only. Values are EFFECTIVE: the platform's Bedrock switch is
// already folded in, so the gateway needs no setting of its own.
const RouteEditionsKey = "sys:route:editions"

// EditionValue folds one route's stored editions with whether Bedrock is on
// for the platform. "" is Java only and is not written.
func EditionValue(java, bedrock, bedrockActive bool) string {
	b := bedrock && bedrockActive
	switch {
	case java && b:
		return "both"
	case b:
		return "bedrock"
	case java:
		return ""
	}
	return "none"
}

// BedrockActive is whether routes with Bedrock take Bedrock players now:
// the switch is anything but off. A nil flags reads as off.
func BedrockActive(ctx context.Context, f *FeatureFlags) bool {
	return f != nil && f.BedrockAudience(ctx) != "off"
}

// LinkRouteBedrockSubject is the name a route-only address's Floodgate key is
// published under, in place of a server uuid: the bridge reads
// dylaris:server:<subject>:floodgate (gateway repo, floodgateSubject, compiles
// its own copy). Under the owner: prefix like LinkRouteVoiceSubject, and per
// domain because every address has its own key.
func LinkRouteBedrockSubject(ownerID, domain string) string {
	return trafficOwnerSubjectPrefix + ownerID + ":bedrock:" + domain
}

// ResetOwnToEdge turns every own route of a server back into Geyser at
// Dylaris (Bedrock on, Java as stored) and republishes. For a server that
// left a BYON node: own is only admitted on one, and our node must not start
// the customer's forwarder. The publish also gives the server its Floodgate
// key. Nothing to reset is not an error.
func (b *BedrockService) ResetOwnToEdge(ctx context.Context, serverID int) error {
	rows, err := b.store.ListRouteEditions(serverID)
	if err != nil {
		return fmt.Errorf("list route editions: %w", err)
	}
	reset := false
	for _, r := range rows {
		if r.Mode != BedrockModeOwn {
			continue
		}
		if err := b.store.SetRouteEdition(serverID, r.Domain, r.Java, true); err != nil {
			return fmt.Errorf("reset %s: %w", r.Domain, err)
		}
		reset = true
	}
	if !reset {
		return nil
	}
	return b.PublishEditions(ctx, BedrockActive(ctx, b.flags))
}

// PublishEditions rewrites RouteEditionsKey from both tables in one MULTI, and
// gives every server with a Bedrock route, and every route-only address with
// a row, its Floodgate key. Keys are never
// taken away here: Floodgate reads the key at startup, so a key that changed
// on every off-and-on would need a restart each time, and access is decided
// by this hash, not by the key.
//
// A route-only address of an account with a managed gateway plan takes
// Bedrock whatever active says (owner decision 2026-11-14); server routes
// follow active alone.
func (b *BedrockService) PublishEditions(ctx context.Context, active bool) error {
	rows, err := b.store.ListRouteEditions(0)
	if err != nil {
		return fmt.Errorf("list route editions: %w", err)
	}
	links, err := b.store.ListLinkRouteEditions()
	if err != nil {
		return fmt.Errorf("list link route editions: %w", err)
	}
	// Read before anything is written: the hash is rewritten whole, so a lookup
	// error taken as "not managed" would pause every managed customer's
	// Bedrock at once. Aborting leaves the published hash as it was.
	managed := map[string]bool{}
	if !active {
		for _, r := range links {
			if _, seen := managed[r.OwnerID]; seen || BedrockSetting(r.Bedrock, r.Mode) == "off" {
				continue
			}
			m, err := HasManagedProduct(b.store, r.OwnerID)
			if err != nil {
				return fmt.Errorf("managed plan of %s: %w", r.OwnerID, err)
			}
			managed[r.OwnerID] = m
		}
	}
	refs, err := b.store.ListBedrockServerRefs()
	if err != nil {
		return fmt.Errorf("list bedrock servers: %w", err)
	}
	hasKey := map[int]bool{}
	for _, r := range refs {
		hasKey[r.ServerID] = true
	}
	var fields []interface{}
	var own []ownRoute
	for _, r := range rows {
		isOwn := r.Mode == BedrockModeOwn
		if isOwn {
			// An own row says Bedrock off to the edge's editions hash: its
			// Bedrock goes through sys:route:bedrock-own instead.
			r.Bedrock = false
			if active && r.MediaKey != nil && r.GeyserTarget != "" {
				own = append(own, ownRoute{domain: r.Domain, subject: r.ServerUUID, serverUUID: r.ServerUUID, target: r.GeyserTarget, key: r.MediaKey})
			}
		}
		if r.Bedrock && !hasKey[r.ServerID] {
			if err := b.Enable(ctx, r.ServerID, r.ServerUUID); err != nil {
				return err
			}
			hasKey[r.ServerID] = true
		}
		if v := EditionValue(r.Java, r.Bedrock, active); v != "" {
			fields = append(fields, r.Domain, v)
		}
	}
	for _, r := range links {
		// No key: unreadable at rest (logged by the store). The one already
		// in Redis stays; Reconcile keeps its name.
		if r.Key != nil {
			if err := b.PublishKey(ctx, LinkRouteBedrockSubject(r.OwnerID, r.Domain), r.Key); err != nil {
				return err
			}
		}
		linkActive := active || managed[r.OwnerID]
		if r.Mode == BedrockModeOwn {
			r.Bedrock = false
			if linkActive && r.MediaKey != nil && r.GeyserTarget != "" {
				own = append(own, ownRoute{domain: r.Domain, subject: LinkRouteBedrockSubject(r.OwnerID, r.Domain), target: r.GeyserTarget, key: r.MediaKey})
			}
		}
		if v := EditionValue(r.Java, r.Bedrock, linkActive); v != "" {
			fields = append(fields, r.Domain, v)
		}
	}
	// The own part is best effort: an error in it must not hold back the normal
	// editions, which are already decided. On an error the own state in Redis
	// stays as it was (no keys are deleted) until the next publish.
	ownFields, nodeKeys, err := b.ownPublication(ctx, own)
	ownOK := err == nil
	if !ownOK {
		log.Printf("bedrock own: publication skipped, last own state kept: %v", err)
	}
	// Server keys of servers that were own before and are not now. Read before
	// the MULTI so a scan error leaves them as they were.
	var stale []string
	if ownOK && b.redis != nil {
		old, err := scanKeysErr(ctx, b.redis, "dylaris:server:*:bedrock")
		if err != nil {
			log.Printf("bedrock own: stale node keys not removed: %v", err)
		}
		for _, k := range old {
			if _, keep := nodeKeys[k]; !keep {
				stale = append(stale, k)
			}
		}
	}
	pipe := b.redis.TxPipeline()
	pipe.Del(ctx, RouteEditionsKey)
	if len(fields) > 0 {
		pipe.HSet(ctx, RouteEditionsKey, fields...)
	}
	if ownOK {
		pipe.Del(ctx, BedrockOwnKey)
		if len(ownFields) > 0 {
			pipe.HSet(ctx, BedrockOwnKey, ownFields...)
		}
		for k, v := range nodeKeys {
			pipe.Set(ctx, k, v, 0)
		}
	}
	if len(stale) > 0 {
		pipe.Del(ctx, stale...)
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return fmt.Errorf("publish route editions: %w", err)
	}
	return nil
}

// ownRoute is one published Mode B address before it is turned into Redis
// values. serverUUID is set for a hosted server's address only.
type ownRoute struct {
	domain, subject, serverUUID, target string
	key                                 []byte
}

// ownPublication turns the own addresses into the fields of BedrockOwnKey and
// the node keys of their servers. A server's node key carries its lexically
// first own address: the node forwarder reads one key per server.
func (b *BedrockService) ownPublication(ctx context.Context, own []ownRoute) (fields []interface{}, nodeKeys map[string]string, err error) {
	nodeKeys = map[string]string{}
	if len(own) == 0 {
		return nil, nodeKeys, nil
	}
	sort.Slice(own, func(i, j int) bool { return own[i].domain < own[j].domain })
	edges := GetEdgesFromRedis(ctx, b.redis)
	var names []string
	for _, o := range own {
		if _, regional := VoiceRegionFor(o.domain, edges); !regional {
			names = append(names, strings.ToLower(o.domain))
		}
	}
	checks := map[string]store.AddressDNSCheck{}
	if len(names) > 0 {
		if checks, err = b.store.GetAddressDNSChecks(names); err != nil {
			return nil, nil, fmt.Errorf("dns checks of own bedrock addresses: %w", err)
		}
	}
	// One Geyser per server: the router keys media by the server uuid, so every
	// address of a server carries the key and target of its canonical row (the
	// lexically first domain), which is also what the node forwarder gets.
	canon := map[string]ownRoute{}
	ports := map[string]int{}
	for _, o := range own {
		if o.serverUUID == "" {
			continue
		}
		if _, done := canon[o.serverUUID]; done {
			continue
		}
		_, portStr, _ := net.SplitHostPort(o.target)
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			log.Printf("bedrock own: server %s address %s: bad geyser target %q, skipped", o.serverUUID, o.domain, o.target)
			continue
		}
		canon[o.serverUUID], ports[o.serverUUID] = o, port
	}
	for _, o := range own {
		if o.serverUUID != "" {
			c, ok := canon[o.serverUUID]
			if !ok {
				continue
			}
			o.key, o.target = c.key, c.target
		}
		key := hex.EncodeToString(o.key)
		v, err := json.Marshal(BedrockOwnEntry{V: 1, Subject: o.subject, Key: key, Target: o.target})
		if err != nil {
			return nil, nil, err
		}
		fields = append(fields, o.domain, string(v))
	}
	for uuid, c := range canon {
		host, region := BedrockOwnLookup(c.domain, edges, checks)
		nv, err := json.Marshal(serverVoiceEntry{V: 1, Region: region, Port: 0, InternalPort: ports[uuid], Key: hex.EncodeToString(c.key), Host: host})
		if err != nil {
			return nil, nil, err
		}
		nodeKeys[ServerBedrockMediaKey(uuid)] = string(nv)
	}
	return fields, nodeKeys, nil
}

func scanKeysErr(ctx context.Context, rdb *redis.Client, match string) ([]string, error) {
	var out []string
	iter := rdb.Scan(ctx, 0, match, 200).Iterator()
	for iter.Next(ctx) {
		out = append(out, iter.Val())
	}
	if err := iter.Err(); err != nil {
		return nil, fmt.Errorf("scan %s: %w", match, err)
	}
	return out, nil
}
