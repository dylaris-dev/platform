package services

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"dylaris-core/models"
	"dylaris-core/store"
	"dylaris-pkg/errlog"

	"github.com/redis/go-redis/v9"
)

const hubQueueKey = "dylaris:hub:queue"

// --- Redis-side types for reading gateway state ---

// GatewayEdgeInfo represents an Edge as stored in Redis (edge:registry:{id}).
// Stats are not part of the registry payload — they're published separately to
// the dylaris:edge:{id}:stats stream by the Edge service every few seconds and
// merged in by GetEdgesFromRedis.
type GatewayEdgeInfo struct {
	EdgeID      string `json:"edge_id"`
	Name        string `json:"name"`
	IP          string `json:"ip"`
	PrivateIP   string `json:"private_ip"`
	ServicePort string `json:"service_port"`
	SplicePort  string `json:"splice_port"`
	Status      string `json:"status"`
	// Region + Wildcard are advertised by regional edges for the DNS updater.
	// Region groups edges (eu/us); Wildcard is the A-record name the reconciler
	// points at this region's edge IPs (e.g. "*.eu.dylaris.com"). Empty on edges
	// not configured for multi-region DNS.
	Region   string         `json:"region,omitempty"`
	Wildcard string         `json:"wildcard,omitempty"`
	Stats    *EdgeLiveStats `json:"stats,omitempty"`
	// SpliceVersion is the RUNNING splice sidecar's version on this edge;
	// SpliceVersionLatest is the LATEST available version (baked into the edge's
	// own rolling :latest image). Both come straight from the edge heartbeat. The
	// panel compares them per region to surface a pending splice bump. Empty when a
	// pre-versioning splice/edge is deployed.
	SpliceVersion       string `json:"splice_version,omitempty"`
	SpliceVersionLatest string `json:"splice_version_latest,omitempty"`
	// SpliceImageRunning is the image the splice CONTAINER runs;
	// SpliceImageAvailable is what the edge's SPLICE_IMAGE reference resolves
	// to. The version pair above cannot answer "is the running splice the
	// pinned one": a tag deleted from the registry frees the name for a later
	// build, so two different images report the same version string - which is
	// what splice-0.13.0 did on both production edges while the panel read them
	// as current. Empty means the edge could not tell, and must never be read
	// as agreement.
	SpliceImageRunning   string `json:"splice_image_running,omitempty"`
	SpliceImageAvailable string `json:"splice_image_available,omitempty"`
}

// EdgeLiveStats mirrors the EdgeMetrics payload published by the Edge service
// to dylaris:edge:{id}:stats. Field names match the JSON the Edge produces.
type EdgeLiveStats struct {
	CPU             float64 `json:"cpu"`
	RAMUsed         uint64  `json:"ram_used"`
	RAMTotal        uint64  `json:"ram_total"`
	RAMPercent      float64 `json:"ram_pct"`
	RxSpeed         uint64  `json:"rx_speed"`
	TxSpeed         uint64  `json:"tx_speed"`
	ActiveTunnels   int     `json:"active_tunnels"`
	ActiveTokens    int     `json:"active_tokens"`
	ActiveMCStreams int64   `json:"active_mc_streams"`
}

// GatewayLinkStatus represents a link's online state as readable from Redis.
type GatewayLinkStatus struct {
	Token  string `json:"token"`
	Online bool   `json:"online"`
}

// GatewayRoute represents a route as stored in Redis (route:{domain}).
type GatewayRoute struct {
	Domain     string `json:"domain"`
	TargetIP   string `json:"target_ip"`
	TargetPort int    `json:"target_port"`
	TunnelID   string `json:"tunnel_id"` // link token (the customer's route-only Link, or a managed node's Link)
	ServerUUID string `json:"server_uuid"`
	// CoreOwned marks a route Core publishes DIRECTLY to Redis (not via the Hub
	// DB): the tenant route-only kits. It still rides the normal Link tunnel path
	// (TunnelID set) — the flag only tells the Hub's zombie sweep to leave it
	// alone, since the Hub doesn't own its lifecycle.
	CoreOwned bool `json:"core_owned,omitempty"`
	// OwnerID (user UUID) is published for Core-owned routes so the panel can list
	// and authorize them per owner. Empty for server-bound (managed) routes.
	OwnerID string `json:"owner_id,omitempty"`
	// ProxyProtocol makes the edge forward the real player address so the link
	// writes a PROXY v2 header to the backend. Absent reads as false.
	ProxyProtocol bool `json:"proxy_protocol,omitempty"`
}

// LinkFingerprint names a link without handing over its token.
//
// A link's identity IS its token (the Redis key is link:<token>), so a listing
// has to identify one somehow. A SHA-256 prefix is stable across polls, tells
// two links apart, and cannot be presented to an edge as a tunnel claim.
func LinkFingerprint(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:8])
}

// PublicRoute is a route as it may be shown to a CLIENT. It is GatewayRoute
// minus the tunnel token.
//
// That token is a credential, not a description. The edge admits a tunnel that
// presents it (IsValidTokenStrict against link:<token>) and then round-robins
// player streams across every session registered under it - so a second holder
// does not merely observe, it receives about half of the connections meant for
// the first and answers them itself.
//
// For a MANAGED server the token is derived from the NODE, so one route's
// tunnel_id is the credential for every server on that node. It was reachable
// through GET /api/servers/{id}/routes, which needs only network.read on one
// server - a capability an ordinary tenant holds on their own. Nothing has ever
// read the field on the client side; it was serialised because the whole struct
// was.
type PublicRoute struct {
	Domain     string `json:"domain"`
	TargetIP   string `json:"target_ip"`
	TargetPort int    `json:"target_port"`
	ServerUUID string `json:"server_uuid"`
	CoreOwned  bool   `json:"core_owned,omitempty"`
	OwnerID    string `json:"owner_id,omitempty"`
	// Always present, so the panel can show the switch without guessing what
	// a missing field means.
	ProxyProtocol bool `json:"proxy_protocol"`
	// Set only on a route an admin has suspended. Such a route is not in
	// Redis, so these come from the stored row.
	Suspended       bool   `json:"suspended,omitempty"`
	SuspendedReason string `json:"suspendedReason,omitempty"`
}

// SuspendedPublicRoutes lists the stored routes an admin has suspended, as they
// appear in a route listing. They are absent from Redis by design, so a
// listing built from Redis alone would make a suspended route vanish from its
// owner and from the admin who suspended it. ownerID "" means every owner.
func SuspendedPublicRoutes(st store.Store, ownerID string) ([]PublicRoute, error) {
	var rows []store.CoreLinkRoute
	var err error
	if ownerID == "" {
		rows, err = st.ListCoreLinkRoutes()
	} else {
		rows, err = st.ListCoreLinkRoutesByOwner(ownerID)
	}
	if err != nil {
		return nil, err
	}
	var out []PublicRoute
	for _, r := range rows {
		if r.SuspendedAt == nil {
			continue
		}
		out = append(out, SuspendedPublicRoute(r))
	}
	return out, nil
}

// MergeSuspended adds the suspended stored routes to a listing built from
// Redis. A domain already listed (a stray key not yet withdrawn) is marked
// suspended in place instead of appearing twice.
func MergeSuspended(list []PublicRoute, suspended []PublicRoute) []PublicRoute {
	at := make(map[string]int, len(list))
	for i, r := range list {
		at[r.Domain] = i
	}
	for _, s := range suspended {
		if i, ok := at[s.Domain]; ok {
			list[i].Suspended, list[i].SuspendedReason = true, s.SuspendedReason
			continue
		}
		list = append(list, s)
	}
	return list
}

// SuspendedPublicRoute is one stored row as a listing shows it.
func SuspendedPublicRoute(r store.CoreLinkRoute) PublicRoute {
	return PublicRoute{Domain: r.Domain, TargetIP: r.TargetHost, TargetPort: r.TargetPort,
		CoreOwned: true, OwnerID: r.OwnerID, ProxyProtocol: r.ProxyProtocol,
		Suspended: true, SuspendedReason: r.SuspendedReason}
}

// Public strips the tunnel token off one route.
func (r GatewayRoute) Public() PublicRoute {
	return PublicRoute{
		Domain:     r.Domain,
		TargetIP:   r.TargetIP,
		TargetPort: r.TargetPort,
		ServerUUID: r.ServerUUID,
		CoreOwned:  r.CoreOwned,
		OwnerID:    r.OwnerID,

		ProxyProtocol: r.ProxyProtocol,
	}
}

// PublicRoutes strips the tunnel token off a list, preserving order. Returns a
// non-nil empty slice so a handler encodes [] rather than null.
func PublicRoutes(routes []GatewayRoute) []PublicRoute {
	out := make([]PublicRoute, 0, len(routes))
	for _, r := range routes {
		out = append(out, r.Public())
	}
	return out
}

// hubQueueMessage is the payload pushed to dylaris:hub:queue.
type hubQueueMessage struct {
	Action       string  `json:"action"`
	Domain       string  `json:"domain,omitempty"`
	TargetIP     string  `json:"target_ip,omitempty"`
	TargetPort   int     `json:"target_port,omitempty"`
	LinkToken    string  `json:"link_token,omitempty"`
	ServerUUID   string  `json:"server_uuid,omitempty"`
	ServerID     *uint   `json:"server_id,omitempty"`
	OwnerID      *string `json:"owner_id,omitempty"`
	NewLinkToken string  `json:"new_link_token,omitempty"`
	Enabled      *bool   `json:"enabled,omitempty"`
	// ProxyProtocol rides create_route and set_server_proxy_protocol. Omitted
	// when false, which an old or new hub reads the same way.
	ProxyProtocol bool `json:"proxy_protocol,omitempty"`
}

// coreOwnedRouteTTL is 0 (persistent). Core-owned (route-only) routes are
// published to Redis by Core directly (not via the hub DB), so they have no
// link-bound 24h refresh; Core owns their create/delete and the hub's zombie
// sweep skips them.
const coreOwnedRouteTTL = 0

// ErrRouteDomainTaken is returned when route:{domain} already belongs to
// someone else. route:{domain} is a single global namespace with two writers -
// the hub, from its own routes table, and Core, for route-only entries - and
// only the hub half has a uniqueness constraint (a unique index on domain).
// Nothing enforced the other half, so a plain SET handed a domain from one
// tenant to the next. CheckDomainAvailability has always reported the collision
// to the panel; it was only ever a hint, never a gate.
var ErrRouteDomainTaken = errors.New("domain is already routed")

// coreOwnedRouteHolder reads route:{domain} and reports whether it is a
// route-only (Core-owned) entry, plus the user UUID that owns it. ok is false
// when the key is absent, unreadable or not JSON - callers treat that as
// "someone else holds it" and refuse, because a domain we cannot prove is free
// is not free.
func (g *RedisGateway) coreOwnedRouteHolder(ctx context.Context, domain string) (ownerID string, coreOwned bool, ok bool) {
	val, err := g.redis.Get(ctx, "route:"+domain).Result()
	if err != nil {
		return "", false, false
	}
	var r GatewayRoute
	if json.Unmarshal([]byte(val), &r) != nil {
		return "", false, false
	}
	return r.OwnerID, r.CoreOwned, true
}

// --- GatewayProvider interface ---

// GatewayProvider handles route lifecycle operations (write path only).
// Reads are done directly from Redis using the helper functions below.
type GatewayProvider interface {
	CreateServerRoute(serverID uint, ownerID string, domain string, port int) error
	// SetServerProxyProtocol tells the hub to flip the real-IP switch on every
	// route of one server.
	SetServerProxyProtocol(serverUUID string, enabled bool) error
	// SetCoreOwnedRouteProxyProtocol flips the real-IP switch on a route-only
	// entry: the stored row first, then the live Redis value.
	SetCoreOwnedRouteProxyProtocol(domain string, enabled bool) error
	// CreateRouteViaLink publishes a route-only entry that rides the tenant's own
	// Link tunnel: the edge opens a stream on linkToken and the customer's Link
	// dials targetHost:port on its LOCAL network. No managed node, no exposed
	// origin, splice + rolling updates preserved.
	CreateRouteViaLink(ownerID string, domain string, linkToken string, targetHost string, port int) error
	DeleteCoreOwnedRoute(domain string) error
	// SuspendCoreOwnedRoute / UnsuspendCoreOwnedRoute take a route-only route
	// off the edges, or put it back, and return its owner for the audit trail.
	SuspendCoreOwnedRoute(domain, reason string) (ownerID string, err error)
	UnsuspendCoreOwnedRoute(domain string) (ownerID string, err error)
	DeleteRoute(domain string) error
	// DeleteServerRoutes tells the hub to drop every route of a deleted server,
	// keyed by the server rather than by domains read back from Redis.
	DeleteServerRoutes(serverUUID string) error
	MigrateServerRoutes(serverID uint, newNodeID uint) error
	// LinkToken derives the deterministic Link tunnel token for a link identity
	// (a warp key's node_id). Core holds the cluster secret; tenants receive only
	// the derived token via their kit, never the secret itself.
	LinkToken(nodeID string) string
	// DiscoveryProof derives the Link discovery-heartbeat proof for a link
	// identity, so a secret-free BYON Link can prove its identity without ever
	// holding CLUSTER_SECRET.
	DiscoveryProof(nodeID string) string
	// SetNodeLinkEnabled switches the link with this tunnel token on or off in
	// the Hub, which takes its routes and its tunnel key with it.
	SetNodeLinkEnabled(linkToken string, enabled bool) error
}

// --- RedisGateway (active in gateway / both routing modes) ---

type RedisGateway struct {
	redis         *redis.Client
	store         store.Store
	clusterSecret string
}

func NewRedisGateway(r *redis.Client, s store.Store, secret string) *RedisGateway {
	return &RedisGateway{redis: r, store: s, clusterSecret: secret}
}

func (g *RedisGateway) CreateServerRoute(serverID uint, ownerID string, domain string, port int) error {
	// 1. Resolve server
	server, err := g.store.GetServerByID(int(serverID))
	if err != nil {
		return fmt.Errorf("server not found: %w", err)
	}

	// 2. Resolve node → the token of the link that serves it
	node, err := g.store.GetNodeByID(server.NodeID)
	if err != nil {
		return fmt.Errorf("node not found: %w", err)
	}
	linkToken := effectiveLinkToken(node, g.clusterSecret)

	// 3. Port enable checks (limit counts skipped — Hub enforces uniqueness in its DB)
	if port == 25565 {
		if val, _ := g.store.GetSetting("gateway_port_mc_enabled"); val == "false" {
			return fmt.Errorf("minecraft port (25565) routing is disabled")
		}
	}

	// 4. Refuse to queue a route that would land on a tenant's route-only entry.
	// The hub enforces uniqueness only within its OWN routes table, and a
	// route-only entry has no row there - so the create would succeed, and the
	// hub's next sync would SET route:{domain} straight over the tenant's.
	// Managed-vs-managed needs no check here: that collision hits the hub's
	// unique index, which keeps the first route.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, coreOwned, ok := g.coreOwnedRouteHolder(ctx, domain); ok && coreOwned {
		return ErrRouteDomainTaken
	}
	// The stored row is the claim: a suspended entry has no Redis key, and a
	// live one loses its key with a Redis restart until the republisher's
	// next tick.
	if stored, err := g.storedRoute(domain); err != nil {
		return err
	} else if stored != nil {
		return ErrRouteDomainTaken
	}

	// 5. Push to queue
	sID := uint(serverID)
	oID := ownerID
	msg := hubQueueMessage{
		Action:     "create_route",
		Domain:     domain,
		TargetIP:   fmt.Sprintf("mc_%s", server.UUID),
		TargetPort: port,
		LinkToken:  linkToken,
		ServerUUID: server.UUID,
		ServerID:   &sID,
		OwnerID:    &oID,

		ProxyProtocol: server.ProxyProtocol,
	}

	return g.pushToQueue(msg)
}

// SetServerProxyProtocol queues the switch for every route the hub holds for
// this server. An old hub logs the action as unknown and drops it, which
// leaves the routes as they were: no header.
func (g *RedisGateway) SetServerProxyProtocol(serverUUID string, enabled bool) error {
	return g.pushToQueue(hubQueueMessage{
		Action:        "set_server_proxy_protocol",
		ServerUUID:    serverUUID,
		ProxyProtocol: enabled,
	})
}

// ServerProxyProtocolKey is the node's copy of a server's real-IP switch. The
// node only asks whether it EXISTS, and prefixes its status ping with a PROXY
// v2 LOCAL header when it does: a backend that requires the header refuses a
// bare ping. Core writes "1" with no TTL when the switch is on and deletes the
// key when it is off. It sits under dylaris:server:<uuid>:*, which the node's
// Redis ACL already grants for each server it hosts.
func ServerProxyProtocolKey(serverUUID string) string {
	return "dylaris:server:" + serverUUID + ":proxy_protocol"
}

// ErrRouteNotStored is returned for a route-only domain with no durable row.
// Every change to such a route is made on the row, so without one there is
// nothing to change.
var ErrRouteNotStored = errors.New("route has no stored record")

// ErrRouteSuspended is returned when a route-only domain is suspended by an
// admin. It is refused for the owner and for every other tenant: the domain
// stays claimed for the length of the suspension.
var ErrRouteSuspended = errors.New("This route was suspended by an administrator. Contact support.")

// ErrRouteNotCoreOwned is returned for a route that exists but is a managed
// server route, which suspend does not cover.
var ErrRouteNotCoreOwned = errors.New("route is a managed server route, not a route-only route")

// ErrRouteAlreadySuspended / ErrRouteNotSuspended refuse a no-op change, so a
// second suspend cannot overwrite the first reason.
var (
	ErrRouteAlreadySuspended = errors.New("route is already suspended")
	ErrRouteNotSuspended     = errors.New("route is not suspended")
)

// ErrRouteChangeNotApplied wraps a failure that happened AFTER the stored row
// changed (the Redis or voice step). The row is the truth, the republisher and
// the voice reconcile repair the rest, and the caller must still audit it.
var ErrRouteChangeNotApplied = errors.New("route row changed but the live state was not updated")

// SuspendCoreOwnedRoute takes one route-only route off the edges: the columns
// first, so the republisher can no longer put it back, then the Redis key and
// index entry in the same call. Row first for the reason DeleteCoreOwnedRoute
// gives: the worst case is a stale key that the next tick removes.
func (g *RedisGateway) SuspendCoreOwnedRoute(domain, reason string) (ownerID string, err error) {
	row, err := g.suspendableRow(domain)
	if err != nil {
		return "", err
	}
	if row.SuspendedAt != nil {
		return row.OwnerID, ErrRouteAlreadySuspended
	}
	now := time.Now().UTC()
	if _, err := g.store.SetCoreLinkRouteSuspended(domain, &now, reason); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// The row has changed from here on; a failure below is reported as
	// ErrRouteChangeNotApplied so the caller still audits it.
	if err := withdrawCoreOwnedRoute(ctx, g.redis, *row); err != nil {
		return row.OwnerID, fmt.Errorf("%w: %v", ErrRouteChangeNotApplied, err)
	}
	// Its voice port is a separate public listener on the relay.
	if v, err := g.store.GetLinkRouteVoice(domain); err != nil {
		return row.OwnerID, fmt.Errorf("%w: read voice: %v", ErrRouteChangeNotApplied, err)
	} else if v != nil {
		if err := UnpublishLinkRouteVoice(ctx, g.redis, *v); err != nil {
			return row.OwnerID, fmt.Errorf("%w: %v", ErrRouteChangeNotApplied, err)
		}
	}
	return row.OwnerID, nil
}

// UnsuspendCoreOwnedRoute clears the suspension and publishes the route right
// away instead of waiting for the republisher tick.
func (g *RedisGateway) UnsuspendCoreOwnedRoute(domain string) (ownerID string, err error) {
	row, err := g.suspendableRow(domain)
	if err != nil {
		return "", err
	}
	if row.SuspendedAt == nil {
		return row.OwnerID, ErrRouteNotSuspended
	}
	if _, err := g.store.SetCoreLinkRouteSuspended(domain, nil, ""); err != nil {
		return "", err
	}
	row.SuspendedAt, row.SuspendedReason = nil, ""
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rp := &RouteRepublisher{store: g.store, redis: g.redis}
	if rp.republish(ctx, *row) == republishSkipped {
		return row.OwnerID, fmt.Errorf("%w: route %s not published", ErrRouteChangeNotApplied, domain)
	}
	if v, err := g.store.GetLinkRouteVoice(domain); err != nil {
		return row.OwnerID, fmt.Errorf("%w: read voice: %v", ErrRouteChangeNotApplied, err)
	} else if v != nil {
		if err := PublishLinkRouteVoice(ctx, g.redis, *v); err != nil {
			return row.OwnerID, fmt.Errorf("%w: %v", ErrRouteChangeNotApplied, err)
		}
	}
	return row.OwnerID, nil
}

// suspendableRow returns the stored row, ErrRouteNotCoreOwned for a managed
// route and ErrRouteNotStored for an unknown domain.
func (g *RedisGateway) suspendableRow(domain string) (*store.CoreLinkRoute, error) {
	row, err := g.storedRoute(domain)
	if err != nil {
		return nil, err
	}
	if row != nil {
		return row, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if n, err := g.redis.Exists(ctx, "route:"+domain).Result(); err != nil {
		return nil, err
	} else if n > 0 {
		return nil, ErrRouteNotCoreOwned
	}
	return nil, ErrRouteNotStored
}

// SetCoreOwnedRouteProxyProtocol writes the new switch into the stored row and
// then publishes it the way the republisher does, so the next tick finds
// nothing to correct and cannot flip it back.
//
// Only that column is written, and what is published is read afterwards: a
// read-modify-write of the whole row put back a target the owner changed in
// between.
func (g *RedisGateway) SetCoreOwnedRouteProxyProtocol(domain string, enabled bool) error {
	found, err := g.store.SetCoreLinkRouteProxyProtocol(domain, enabled)
	if err != nil {
		return err
	}
	if !found {
		return ErrRouteNotStored
	}
	row, err := g.storedRoute(domain)
	if err != nil {
		return err
	}
	if row == nil {
		return ErrRouteNotStored
	}
	if row.SuspendedAt != nil {
		// Saved; it goes out with the route when an admin lifts the suspension.
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rp := &RouteRepublisher{store: g.store, redis: g.redis}
	if rp.republish(ctx, *row) == republishSkipped {
		return fmt.Errorf("route %s saved but not published", domain)
	}
	return nil
}

// CreateRouteViaLink registers a route-only entry by publishing it DIRECTLY to
// Redis (route:{domain} + sys:index:routes), bypassing the hub's queue/DB. The
// route carries the tenant's Link token as tunnel_id, so the edge uses the normal
// tunnel path: it opens a stream on that tunnel and the customer's Link dials the
// LOCAL target. The hub does not own this route (Core direct-published it), it
// only learns to skip it in the zombie sweep via the core_owned flag.
//
// It also records the route durably (core_link_routes). Redis stays the live
// routing table and the atomic claim, but it is no longer the only copy: see
// RepublishCoreOwnedRoutes.
func (g *RedisGateway) CreateRouteViaLink(ownerID string, domain string, linkToken string, targetHost string, port int) error {
	if port == 25565 {
		if val, _ := g.store.GetSetting("gateway_port_mc_enabled"); val == "false" {
			return fmt.Errorf("minecraft port (25565) routing is disabled")
		}
	}
	if linkToken == "" {
		return fmt.Errorf("link token is required")
	}
	// Durable ownership is asked FIRST, and it outranks the Redis claim.
	// SETNX alone was a sufficient arbiter only while Redis held the only copy:
	// with a stored row behind it, an emptied Redis would let a second tenant
	// claim a domain the first one still owns on paper, and the republisher
	// would then fight the live entry every tick. The row answers even when the
	// cache is gone, which is precisely when the question gets asked.
	stored, err := g.storedRoute(domain)
	if err != nil {
		return err
	}
	// Ownership first: another tenant must not learn that this domain is
	// suspended, only that it is taken.
	if stored != nil && stored.OwnerID != ownerID {
		return ErrRouteDomainTaken
	}
	if stored != nil && stored.SuspendedAt != nil {
		return ErrRouteSuspended
	}
	row := store.CoreLinkRoute{
		Domain: domain, OwnerID: ownerID, LinkToken: linkToken,
		TargetHost: targetHost, TargetPort: port,
	}
	// An edit of the target keeps the real-IP switch; only its own endpoint
	// moves it.
	if stored != nil {
		row.ProxyProtocol = stored.ProxyProtocol
	}
	data, err := coreOwnedRouteValue(row)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// A server's route has no key while its link is withdrawn, so SETNX alone
	// would hand its domain over and the hub would overwrite us later.
	if stored == nil {
		held, err := ManagedRouteHeld(ctx, g.store, g.redis, domain)
		if err != nil {
			return err
		}
		if held {
			return ErrRouteDomainTaken
		}
	}
	// SETNX, not SET: one domain, one owner. Two tenants can post the same
	// domain at the same moment, so the claim has to be atomic - a read-then-
	// write here would let both through and hand the loser's players to the
	// winner's Link.
	claimed, err := g.redis.SetNX(ctx, "route:"+domain, data, coreOwnedRouteTTL).Result()
	if err != nil {
		return err
	}
	if !claimed {
		// Taken. The only permitted overwrite is this same tenant rewriting
		// their OWN route-only entry, which is how they change its target host
		// or port. Anything else - another tenant's entry, or a managed
		// server's route (no core_owned flag, written by the hub) - is refused.
		holder, coreOwned, ok := g.coreOwnedRouteHolder(ctx, domain)
		if !ok || !coreOwned || holder != ownerID {
			return ErrRouteDomainTaken
		}
		if err := g.redis.Set(ctx, "route:"+domain, data, coreOwnedRouteTTL).Err(); err != nil {
			return err
		}
	}
	if err := g.store.UpsertCoreLinkRoute(row); err != nil {
		// Give the claim back. A live Redis entry with no row behind it is
		// worse than no route at all: the panel would list it, the tenant was
		// told the create failed, and every path that removes a route now works
		// from the rows - so nothing could ever take it away again.
		if claimed {
			g.redis.Del(ctx, "route:"+domain)
		}
		return err
	}
	// An admin may have suspended the route between the check above and the
	// key being written. Re-read, and take the key back out rather than leave
	// a suspended route live until the next republisher tick.
	if again, err := g.storedRoute(domain); err == nil && again != nil && again.SuspendedAt != nil {
		if err := withdrawCoreOwnedRoute(ctx, g.redis, row); err != nil {
			log.Printf("route %s: withdraw after suspend race: %v", domain, err)
		}
		return ErrRouteSuspended
	}
	return g.redis.SAdd(ctx, "sys:index:routes", domain).Err()
}

// storedRoute reads the durable record for one domain, or nil when there is
// none. A read FAILURE is an error rather than a nil: "no row" and "could not
// ask" lead to opposite decisions at every call site here.
func (g *RedisGateway) storedRoute(domain string) (*store.CoreLinkRoute, error) {
	rows, err := g.store.ListCoreLinkRoutes()
	if err != nil {
		return nil, err
	}
	for i := range rows {
		if rows[i].Domain == domain {
			return &rows[i], nil
		}
	}
	return nil, nil
}

// DeleteCoreOwnedRoute removes a route-only entry: the durable row first, then
// the Redis entry.
//
// That order is deliberate. The row is what RepublishCoreOwnedRoutes writes
// back, so dropping the cache entry first would leave a window in which the
// republisher restores the route the caller is deleting - and if the process
// dies between the two steps, the route comes back. Deleting the row first
// makes the worst case a stale cache entry that the next delete, or the tenant,
// can still clear.
func (g *RedisGateway) DeleteCoreOwnedRoute(domain string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := g.store.DeleteCoreLinkRoute(domain); err != nil {
		return err
	}
	if err := g.redis.Del(ctx, "route:"+domain).Err(); err != nil {
		return err
	}
	return g.redis.SRem(ctx, "sys:index:routes", domain).Err()
}

// DeleteRoute removes a route whoever owns it.
//
// It used to ONLY push to the hub's queue, and that is wrong for half the routes
// this platform has. A route-only entry is Core's: Core direct-published it to
// Redis and recorded it in core_link_routes, and the hub has no row for it - so
// the queue message deleted nothing, RepublishCoreOwnedRoutes wrote the stored
// row straight back on its next tick, and the address kept routing. Deleting
// from the admin Routes screen looked like it worked and did nothing, because
// RPush succeeding is not the hub having acted.
//
// So both halves run, in this order:
//
//   - The durable row first, then the Redis entry. Same reason
//     DeleteCoreOwnedRoute gives: the row is what the republisher writes back, so
//     clearing the cache first leaves a window for it to restore what is being
//     deleted. Row first makes the worst case a stale cache entry.
//   - Then the queue message, for a route the HUB owns. Harmless for one it does
//     not: DeleteRouteByDomain deletes zero rows without erroring and re-syncs.
//   - Then, for a hub-owned route only, the cache entry. The queue message is
//     durable but not immediate, and nothing else clears an orphaned key except a
//     leader-only sweep - see the comment at that step.
//
// A caller that knows the route is Core's should still use DeleteCoreOwnedRoute -
// it skips a queue round trip that cannot apply. This one is for the paths that
// cannot tell, which is every admin-facing delete.
func (g *RedisGateway) DeleteRoute(domain string) error {
	stored, err := g.storedRoute(domain)
	if err != nil {
		return err
	}
	if stored != nil {
		if err := g.DeleteCoreOwnedRoute(domain); err != nil {
			return err
		}
	}
	if err := g.pushToQueue(hubQueueMessage{
		Action: "delete_route",
		Domain: domain,
	}); err != nil {
		return err
	}
	// After the push, so a failed one can be repeated with the hold intact.
	if err := g.store.DeleteManagedRouteClaim(domain); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// The editions go with the route: the next owner of the name would inherit
	// "Bedrock only" otherwise. Best-effort, the route itself is gone.
	if err := g.store.DeleteRouteEdition(domain); err != nil {
		log.Printf("delete route %s: editions: %v", domain, err)
	} else if err := g.redis.HDel(ctx, RouteEditionsKey, domain).Err(); err != nil {
		log.Printf("delete route %s: published editions: %v", domain, err)
	}
	if stored != nil {
		return nil
	}
	// A route the HUB owns: the queue message is the source of truth, and this
	// drops the cache entry so the address stops resolving while the hub catches
	// up. Without it the key survived the delete entirely - the hub's own
	// delete_route removes its DB ROW, its sync only ever WRITES keys, and the
	// one thing that clears an orphan is a leader-only sweep. Measured on
	// production: a route deleted from the admin screen, its row gone and its
	// `route:` key still there weeks later, still answering at the edge.
	//
	// Best-effort on purpose. The durable half has already succeeded, so a Redis
	// hiccup here must not report the delete as failed - and if the hub's sync
	// republishes the key before it processes the queue, the next sweep or the
	// next delete clears it, exactly as for the per-server cleanup.
	pipe := g.redis.Pipeline()
	pipe.Del(ctx, "route:"+domain)
	pipe.SRem(ctx, "sys:index:routes", domain)
	if _, perr := pipe.Exec(ctx); perr != nil {
		log.Printf("delete route %s: cache drop failed, the hub sweep has to clear it: %v", domain, perr)
	}
	return nil
}

// DeleteServerRoutes pushes delete_server_routes. A hub older than this action
// logs it as unknown and drops it; the per-domain delete_route messages that
// removeServerRoutes still sends cover what the cache can see.
func (g *RedisGateway) DeleteServerRoutes(serverUUID string) error {
	if strings.TrimSpace(serverUUID) == "" {
		return nil
	}
	return g.pushToQueue(hubQueueMessage{Action: "delete_server_routes", ServerUUID: serverUUID})
}

func (g *RedisGateway) MigrateServerRoutes(serverID uint, newNodeID uint) error {
	server, err := g.store.GetServerByID(int(serverID))
	if err != nil {
		return fmt.Errorf("server not found: %w", err)
	}

	node, err := g.store.GetNodeByID(int(newNodeID))
	if err != nil {
		return fmt.Errorf("node not found: %w", err)
	}
	newToken := effectiveLinkToken(node, g.clusterSecret)

	return g.pushToQueue(hubQueueMessage{
		Action:       "migrate_routes",
		ServerUUID:   server.UUID,
		NewLinkToken: newToken,
	})
}

// LinkToken derives the Link tunnel token for a link identity (warp key node_id).
func (g *RedisGateway) LinkToken(nodeID string) string {
	return DeriveLinkToken(nodeID, g.clusterSecret)
}

// DiscoveryProof derives the Link discovery-heartbeat proof for a link identity.
func (g *RedisGateway) DiscoveryProof(nodeID string) string {
	return DeriveDiscoveryProof(nodeID, g.clusterSecret)
}

// SetNodeLinkEnabled addresses the link by its token: Core does not know the
// Hub's row ids. The Hub resolves it (handleUpdateLink); a Hub from before that
// logs the message as missing its link_id and changes nothing.
func (g *RedisGateway) SetNodeLinkEnabled(linkToken string, enabled bool) error {
	return g.pushToQueue(hubQueueMessage{Action: "update_link", LinkToken: linkToken, Enabled: &enabled})
}

func (g *RedisGateway) pushToQueue(msg hubQueueMessage) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return g.redis.RPush(ctx, hubQueueKey, string(data)).Err()
}

// DeriveLinkToken computes SHA256(nodeID + clusterSecret) — same as Link and Hub binaries.
func DeriveLinkToken(nodeID, clusterSecret string) string {
	h := sha256.New()
	h.Write([]byte(nodeID + clusterSecret))
	return hex.EncodeToString(h.Sum(nil))
}

// DeriveDiscoveryProof computes SHA256("discovery:"+nodeID+":"+clusterSecret) -
// byte-identical to the Link + Hub binaries' deriveDiscoveryProof. Delivered to a
// BYON Link so it never needs the raw CLUSTER_SECRET for its discovery heartbeat.
func DeriveDiscoveryProof(nodeID, clusterSecret string) string {
	h := sha256.New()
	h.Write([]byte("discovery:" + nodeID + ":" + clusterSecret))
	return hex.EncodeToString(h.Sum(nil))
}

// --- Redis read helpers ---

// GetEdgesFromRedis reads all edges from Redis (edge:registry:{id} keys) and
// merges the latest stats snapshot from each edge's stats stream.
func GetEdgesFromRedis(ctx context.Context, rdb *redis.Client) []GatewayEdgeInfo {
	edges := listEdgeRegistry(ctx, rdb)
	for i := range edges {
		edges[i].Stats = readLatestEdgeStats(ctx, rdb, edges[i].EdgeID)
	}
	return edges
}

// GatewayEdgeRegistry is the edge registry without the per-edge stats reads,
// for the pointing check: a read that did not complete is NO list (unknown),
// never a partial one, which would make a domain pointing at an omitted edge
// look foreign.
func GatewayEdgeRegistry(ctx context.Context, rdb *redis.Client) []GatewayEdgeInfo {
	edges, err := readEdgeRegistry(ctx, rdb, true)
	if err != nil {
		log.Printf("[pointing] edge registry: %v", err)
		return nil
	}
	return edges
}

// GatewayRouteCovers reports whether name is, or lies under, a live gateway
// route: the pointing check's admission. A route on an own domain exists only
// after the TXT ownership gate passed at create (or an admin made it), so this
// keeps every other name away from the resolver. One EXISTS over the name and
// its parents.
func GatewayRouteCovers(ctx context.Context, rdb *redis.Client, name string) (bool, error) {
	labels := strings.Split(normaliseHost(name), ".")
	var keys []string
	for i := 0; i+2 <= len(labels); i++ {
		keys = append(keys, "route:"+strings.Join(labels[i:], "."))
	}
	if len(keys) == 0 {
		return false, nil
	}
	n, err := rdb.Exists(ctx, keys...).Result()
	if err != nil {
		return false, fmt.Errorf("route lookup for %s: %w", name, err)
	}
	return n > 0, nil
}

// listEdgeRegistry reads every edge:registry:* entry, without stats. A key
// whose GET fails is skipped and the scan goes on, as its display callers
// always had.
func listEdgeRegistry(ctx context.Context, rdb *redis.Client) []GatewayEdgeInfo {
	edges, _ := readEdgeRegistry(ctx, rdb, false)
	return edges
}

// readEdgeRegistry is listEdgeRegistry that reports a read that did not
// complete: strict stops at the first failed GET, otherwise that key is
// skipped. A key that expired between SCAN and GET is simply gone.
func readEdgeRegistry(ctx context.Context, rdb *redis.Client, strict bool) ([]GatewayEdgeInfo, error) {
	var edges []GatewayEdgeInfo
	var cursor uint64
	for {
		keys, next, err := rdb.Scan(ctx, cursor, "edge:registry:*", 100).Result()
		if err != nil {
			return edges, fmt.Errorf("scan edge registry: %w", err)
		}
		for _, key := range keys {
			val, err := rdb.Get(ctx, key).Result()
			if errors.Is(err, redis.Nil) {
				continue
			}
			if err != nil {
				if strict {
					return edges, fmt.Errorf("read %s: %w", key, err)
				}
				continue
			}
			var e GatewayEdgeInfo
			if json.Unmarshal([]byte(val), &e) == nil {
				if e.Status == "" {
					e.Status = "online"
				}
				edges = append(edges, e)
			}
		}
		cursor = next
		if cursor == 0 {
			break
		}
	}
	return edges, nil
}

// readLatestEdgeStats fetches the newest entry from the per-edge stats stream
// written by the Edge service's metrics collector. Returns nil if the stream
// is empty, missing, or unreadable — never blocks the overview response.
func readLatestEdgeStats(ctx context.Context, rdb *redis.Client, edgeID string) *EdgeLiveStats {
	if edgeID == "" {
		return nil
	}
	streamKey := "dylaris:edge:" + edgeID + ":stats"
	msgs, err := rdb.XRevRangeN(ctx, streamKey, "+", "-", 1).Result()
	if err != nil || len(msgs) == 0 {
		return nil
	}
	raw, ok := msgs[0].Values["data"].(string)
	if !ok || raw == "" {
		return nil
	}
	var s EdgeLiveStats
	if json.Unmarshal([]byte(raw), &s) != nil {
		return nil
	}
	return &s
}

// GetLinksFromRedis reads all known link tokens and their online status from Redis.
func GetLinksFromRedis(ctx context.Context, rdb *redis.Client) []GatewayLinkStatus {
	// Tokens with active keep-alive — one self-expiring key per live link
	// (online_link:<token>, 15s TTL). A dead link's key expires on its own,
	// unlike the old shared set whose single TTL any live link refreshed.
	onlineMap := make(map[string]bool)
	var oCursor uint64
	for {
		keys, next, err := rdb.Scan(ctx, oCursor, "online_link:*", 100).Result()
		if err != nil {
			break
		}
		for _, key := range keys {
			onlineMap[key[len("online_link:"):]] = true
		}
		oCursor = next
		if oCursor == 0 {
			break
		}
	}

	// All known tokens from link:{token} keys
	var links []GatewayLinkStatus
	var cursor uint64
	seen := make(map[string]bool)
	for {
		keys, next, err := rdb.Scan(ctx, cursor, "link:*", 100).Result()
		if err != nil {
			break
		}
		for _, key := range keys {
			token := key[5:] // strip "link:"
			if seen[token] {
				continue
			}
			seen[token] = true

			// Presence only. This used to also sum sys:stats:tunnels:<token> into
			// an active-tunnel count and OR it into Online, but nothing in either
			// repository has ever written that key - so the count was always zero
			// and the OR always a no-op.
			links = append(links, GatewayLinkStatus{
				Token:  token,
				Online: onlineMap[token],
			})
		}
		cursor = next
		if cursor == 0 {
			break
		}
	}
	return links
}

// GetRoutesFromRedis reads all routes from Redis (sys:index:routes + route:{domain}).
func GetRoutesFromRedis(ctx context.Context, rdb *redis.Client) []GatewayRoute {
	routes, _ := ReadRoutesFromRedis(ctx, rdb)
	return routes
}

// ReadRoutesFromRedis is GetRoutesFromRedis that also reports a Redis failure
// (an index entry whose key is gone is not one), for callers that must fail
// closed rather than read a partial list as the whole one.
func ReadRoutesFromRedis(ctx context.Context, rdb *redis.Client) ([]GatewayRoute, error) {
	domains, err := rdb.SMembers(ctx, "sys:index:routes").Result()
	if err != nil {
		return nil, err
	}
	var firstErr error
	routes := make([]GatewayRoute, 0, len(domains))
	for _, domain := range domains {
		val, err := rdb.Get(ctx, "route:"+domain).Result()
		if err != nil {
			if !errors.Is(err, redis.Nil) && firstErr == nil {
				firstErr = err
			}
			continue
		}
		var r GatewayRoute
		if json.Unmarshal([]byte(val), &r) == nil {
			r.Domain = domain
			routes = append(routes, r)
		}
	}
	return routes, firstErr
}

// CountRoutesFromRedis returns the total number of routes in Redis.
func CountRoutesFromRedis(ctx context.Context, rdb *redis.Client) int64 {
	count, _ := rdb.SCard(ctx, "sys:index:routes").Result()
	return count
}

// GetServiceErrorsFromRedis reads error log entries from Redis Streams.
func GetServiceErrorsFromRedis(rdb *redis.Client, service string, count int64) []errlog.Entry {
	streams, err := errlog.ScanErrorStreams(rdb, service)
	if err != nil {
		return nil
	}
	perStream := count
	if len(streams) > 1 {
		perStream = count / int64(len(streams))
		if perStream < 10 {
			perStream = 10
		}
	}
	var all []errlog.Entry
	for _, stream := range streams {
		entries, err := errlog.ReadEntries(rdb, stream, perStream)
		if err != nil {
			continue
		}
		all = append(all, entries...)
	}
	return all
}

// ErrorStreamServices are the service names whose Redis error streams the panel
// reads. A name here must match the FIRST argument every producer passes to
// errlog.New, because that argument is what forms the stream key
// (dylaris:errors:<service>:<instance>) - a scan for a name nobody writes finds
// nothing and reports it as "no errors".
//
// "edge" replaced "gate", and the gap it left is why this list is now a named
// constant with a test behind it. The service was renamed gate -> edge and its
// producer moved with it (edge/cmd/main.go passes "edge"), but this list did
// not: Core kept scanning dylaris:errors:gate:* while every edge wrote to
// dylaris:errors:edge:*. The ACL granted the new name, so the writes succeeded
// and the reads simply matched nothing - the panel showed an empty edge section,
// which looks exactly like a healthy edge. The component carrying all player
// traffic had no error reporting at all, and nothing anywhere failed to say so.
//
// "hub" belongs here: the Hub logs a dropped queue message to its own error
// stream, and leaving it out of this list is why a malformed create_route
// could fail silently for months while the panel still reported success.
// "beam" for the same reason: a relay that refuses to register over a
// region/host conflict writes the explanation here and nowhere else.
// "node" is the platform side rather than the gateway: it is the one component
// that can still reach Redis while its control channel to Core is broken, so it
// is the only thing able to report WHY a node looks offline.
// "core" is the platform side too, and the one that took longest to arrive:
// Core runs every periodic job - dunning, the backup scheduler, the retention
// sweeps, the ACL reconciler, the route republisher - and reported their
// failures to its own stdout and nowhere else. A container's stdout dies with
// the container, so a job that had been failing every night left no trace once
// Core was redeployed, which is the first thing anyone does when something
// looks wrong. See services/errsink.go for the producer side.
var ErrorStreamServices = errlog.Services

// GetAllServiceErrorsFromRedis reads errors for every service in
// ErrorStreamServices.
func GetAllServiceErrorsFromRedis(rdb *redis.Client, count int64) map[string][]errlog.Entry {
	result := make(map[string][]errlog.Entry)
	for _, svc := range ErrorStreamServices {
		entries := GetServiceErrorsFromRedis(rdb, svc, count)
		if len(entries) > 0 {
			result[svc] = entries
		}
	}
	return result
}

// LinkAnnouncesCap reports whether the link behind token announced cap in its
// presence key (online_link:<token> = {"caps":[...]}). An old link writes "1",
// which is not JSON and so announces nothing; a missing key is an offline link.
func LinkAnnouncesCap(ctx context.Context, rdb *redis.Client, token, cap string) (bool, error) {
	caps, err := LinkCaps(ctx, rdb, token)
	return slices.Contains(caps, cap), err
}

// LinkCaps returns every capability the link behind token announced; nil for an
// offline or old link (see LinkAnnouncesCap).
func LinkCaps(ctx context.Context, rdb *redis.Client, token string) ([]string, error) {
	caps, _, err := linkPresence(ctx, rdb, token)
	return caps, err
}

// linkPresence also says whether the link is heard from at all. The key lives
// 15 s, so a missing one says nothing about what the link can do.
func linkPresence(ctx context.Context, rdb *redis.Client, token string) (caps []string, online bool, err error) {
	v, err := rdb.Get(ctx, "online_link:"+token).Result()
	if errors.Is(err, redis.Nil) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var p struct {
		Caps []string `json:"caps"`
	}
	if json.Unmarshal([]byte(v), &p) != nil {
		return nil, true, nil
	}
	return p.Caps, true, nil
}

// TargetCarriesClientAddr reports whether target's link can carry the real
// player address. A server with Real player IP on must not be moved behind a
// link that cannot: the gateway keeps sending the header and every join is
// refused. Fails closed on a Redis error.
func (o *MigrationOrchestrator) TargetCarriesClientAddr(ctx context.Context, target *models.Node) bool {
	if o.gateway == nil || o.redis == nil {
		return false
	}
	tok := target.LinkToken
	if tok == "" {
		tok = o.gateway.LinkToken(target.Token)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ok, err := LinkAnnouncesCap(ctx, o.redis, tok, "client-addr")
	return err == nil && ok
}
