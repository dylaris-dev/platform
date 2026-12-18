package gateway

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"dylaris-core/handlers/httpx"
	"dylaris-core/handlers/nodeops"
	"dylaris-core/services"
	"dylaris-core/store"

	"dylaris-pkg/protocol"

	"github.com/redis/go-redis/v9"
)

// The route-only link's API. A route-only kit is one container that talks to
// Core and to nothing else of ours: no warp, no Redis login. Everything it used
// to read and write in Redis it now asks of Core here, authenticated by its kit
// key (WarpAPIKeyMiddleware), and Core writes the Redis keys the edges, the Hub
// and the panel read - with the TTLs the link used to write them with, so none
// of those readers changed.
//
// What that buys is authority. The link used to re-assert its own token as
// valid on every keepalive, so revoking the kit depended on its Redis login
// being dropped in the same moment. Now only Core writes the token key, and it
// writes it only while the key is live and the account is not cut off.

const (
	// linkTokenTTL and linkOnlineTTL are the TTLs the link itself used to write
	// (gateway/link providers.go SelfRegister / KeepAlive). The edge rechecks
	// link:<token> every 30s; the panel reads online_link:<token>.
	linkTokenTTL  = 24 * time.Hour
	linkOnlineTTL = 15 * time.Second

	// linkStatsMaxLen matches the link's own publisher (~18 min at 3s).
	linkStatsMaxLen = 360
)

// routeOnlyKey is the gate every route-only call passes: a live link- kit key
// with an owner, gateway routing on, and an owner who is not cut off. It
// answers the refusal itself.
//
// cutOff reports that the owner is past a grace, so the heartbeat can take the
// link's keys down at once instead of leaving the token valid until the next
// hourly enforcement pass.
func (h *WarpHandler) routeOnlyKey(w http.ResponseWriter, r *http.Request) (key store.WarpAPIKey, token string, ok, cutOff bool) {
	key, ok = r.Context().Value(warpKeyCtx).(store.WarpAPIKey)
	if !ok {
		httpx.SendJSONError(w, "Unauthorized", http.StatusUnauthorized)
		return key, "", false, false
	}
	// Same shape LinkBoot accepts for a kit: an owner-less link- key is not one.
	if !strings.HasPrefix(key.NodeID, "link-") || key.OwnerID == "" {
		httpx.SendJSONError(w, "Not a route-only link key", http.StatusForbidden)
		return key, "", false, false
	}
	if !h.links.routing(func() bool { return services.GatewayRoutingEnabled(h.d.Store) }) || h.d.Gateway == nil || h.d.Redis == nil {
		httpx.SendJSONError(w, "Gateway routing is disabled", http.StatusConflict)
		return key, "", false, false
	}
	token = h.d.Gateway.LinkToken(key.NodeID)
	// Fail open on a DB fault, loudly, exactly as LinkBoot does: a blip must not
	// take a paying tenant's link down.
	cut, berr := h.links.cutOff(key.OwnerID, func() (bool, error) {
		b, err := h.d.Store.GetUserBilling(key.OwnerID)
		if err != nil {
			return false, err
		}
		return store.OwnerCutOff(b, h.d.SuspendGrace, services.OverLimitGrace, time.Now()), nil
	})
	if berr != nil {
		log.Printf("route-only link %s: billing lookup failed, suspension gate skipped: %v", key.NodeID, berr)
	} else if cut {
		httpx.SendJSONError(w, "Account suspended", http.StatusForbidden)
		return key, token, false, true
	}
	return key, token, true, false
}

// linkRevoked re-reads the key. The middleware read it before the handler ran,
// and a revoke can land in between.
func (h *WarpHandler) linkRevoked(nodeID string) bool {
	fresh, err := h.d.Store.GetWarpAPIKeyByNodeID(nodeID)
	if err != nil {
		log.Printf("route-only link %s: fresh revoke check failed, proceeding: %v", nodeID, err)
		return false
	}
	return fresh.RevokedAt != nil
}

// LinkHeartbeat POST /api/warp/link/heartbeat - a route-only link says it is
// running. Core marks its tunnel token valid for the edges (24 h) and the link
// online for the panel (15 s). A link beats every 5 s.
//
// Refused while the owner is cut off, and then the two keys are deleted at once:
// the edges drop the tunnel within their 30 s recheck, the same as a revoke.
func (h *WarpHandler) LinkHeartbeat(w http.ResponseWriter, r *http.Request) {
	key, token, ok, cutOff := h.routeOnlyKey(w, r)
	if cutOff {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		if err := h.d.Redis.Del(ctx, "link:"+token, "online_link:"+token, services.BeamExtKeyPrefix+key.NodeID).Err(); err != nil {
			log.Printf("route-only link %s: cut off, deleting its tunnel key failed: %v", key.NodeID, err)
		}
	}
	if !ok {
		return
	}
	if h.linkRevoked(key.NodeID) {
		httpx.SendJSONError(w, "Key revoked", http.StatusUnauthorized)
		return
	}
	presence := linkPresenceValue(r.Body)
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	_, err := h.d.Redis.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.Set(ctx, "link:"+token, "valid", linkTokenTTL)
		p.Set(ctx, "online_link:"+token, presence, linkOnlineTTL)
		// The beam relay finds a managed-gateway kit's tunnel by this token: it
		// is the string the kit's link sends the relay (link-boot's link_token),
		// the same one link:<token> is keyed by. Same TTL, same writer.
		p.Set(ctx, services.BeamExtKeyPrefix+key.NodeID, token, linkTokenTTL)
		return nil
	})
	if err != nil {
		log.Printf("route-only link %s: heartbeat write failed: %v", key.NodeID, err)
		httpx.SendJSONError(w, "Heartbeat not recorded", http.StatusServiceUnavailable)
		return
	}
	// Asked again AFTER the write. RevokeLinkKitTeardown marks the key revoked
	// and then deletes the token key. If this read still sees it live, the
	// revoke's mark comes later, so its delete comes after this write and wins.
	// If it sees it revoked, the delete may already have run before the write,
	// so this undoes the write itself. Either way no revoked token survives.
	if h.linkRevoked(key.NodeID) {
		h.d.Redis.Del(ctx, "link:"+token, "online_link:"+token, services.BeamExtKeyPrefix+key.NodeID)
		httpx.SendJSONError(w, "Key revoked", http.StatusUnauthorized)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// knownLinkCaps is every capability a link may announce. The edge reads
// online_link:<token> to decide whether a link understands a stream type, so
// only these names may ever reach that key.
var knownLinkCaps = []string{nodeops.LinkCapClientAddr, linkCapVoice, linkCapBedrockOwn}

// linkPresenceValue is what a heartbeat writes into online_link:<token>: the
// capabilities the link announced as {"caps":[...]}, or "1" when it announced
// none. An old link sends {} and keeps getting "1", which every existing reader
// (EXISTS) and the edge read as "no capabilities".
//
// The value is built here from the whitelist rather than copied from the body:
// the key is read by every edge, and the body is whatever the client sent.
func linkPresenceValue(body io.Reader) string {
	var req struct {
		Caps []string `json:"caps"`
	}
	if body == nil || json.NewDecoder(io.LimitReader(body, 4096)).Decode(&req) != nil {
		return "1"
	}
	var caps []string
	for _, known := range knownLinkCaps {
		for _, c := range req.Caps {
			if c == known {
				caps = append(caps, known)
				break
			}
		}
	}
	if len(caps) == 0 {
		return "1"
	}
	b, err := json.Marshal(map[string][]string{"caps": caps})
	if err != nil {
		return "1"
	}
	return string(b)
}

// linkEdge is one edge as a route-only link needs it: where to dial and which
// certificate to expect there.
type linkEdge struct {
	ID          string `json:"id"`
	Addr        string `json:"addr"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

// LinkEdges GET /api/warp/link/edges - every edge in sys:edges with a public
// tunnel address, and the certificate fingerprint it published. The link holds
// a tunnel to EVERY edge in this list, so it is not filtered by region or
// anything else: an edge missing here is an edge that cannot reach this link's
// servers.
//
// Only the PUBLIC address: a route-only link is outside our network, and the
// private one is not a path it could take.
func (h *WarpHandler) LinkEdges(w http.ResponseWriter, r *http.Request) {
	key, _, ok, _ := h.routeOnlyKey(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	edges, err := readLinkEdges(ctx, h.d.Redis)
	if err != nil {
		log.Printf("route-only link %s: reading the edge list failed: %v", key.NodeID, err)
		httpx.SendJSONError(w, "Edge list unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{"edges": edges})
}

// readLinkEdges reads what gateway/link RedisEdgeProvider.readEdges and
// verifyEdgeFingerprint read, in one round trip after the member list. An edge
// whose registry entry has expired is gone and left out; the link keeps its last
// good list when this comes back empty.
func readLinkEdges(ctx context.Context, rdb *redis.Client) ([]linkEdge, error) {
	ids, err := rdb.SMembers(ctx, "sys:edges").Result()
	if err != nil {
		return nil, err
	}
	out := make([]linkEdge, 0, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	pipe := rdb.Pipeline()
	regs := make([]*redis.StringCmd, len(ids))
	fps := make([]*redis.StringCmd, len(ids))
	for i, id := range ids {
		regs[i] = pipe.Get(ctx, "edge:registry:"+id)
		fps[i] = pipe.Get(ctx, "edge:cert:fingerprint:"+id)
	}
	// redis.Nil on a missing key is expected per command; only a failure of the
	// pipeline as a whole is an error here.
	if _, err := pipe.Exec(ctx); err != nil && err != redis.Nil {
		return nil, err
	}
	for i, id := range ids {
		raw, err := regs[i].Result()
		if err != nil {
			continue
		}
		var reg struct {
			EdgeID      string `json:"edge_id"`
			IP          string `json:"ip"`
			ServicePort string `json:"service_port"`
		}
		if json.Unmarshal([]byte(raw), &reg) != nil || reg.IP == "" || reg.ServicePort == "" {
			continue
		}
		e := linkEdge{ID: reg.EdgeID, Addr: reg.IP + ":" + reg.ServicePort}
		if e.ID == "" {
			e.ID = id
		}
		e.Fingerprint, _ = fps[i].Result()
		out = append(out, e)
	}
	return out, nil
}

// linkBeam is one beam relay as a route-only link needs it: where to dial its
// service port and which certificate to expect there.
type linkBeam struct {
	ID          string `json:"id"`
	Region      string `json:"region,omitempty"`
	PublicHost  string `json:"public_host"`
	ServicePort string `json:"service_port"`
	CertSHA256  string `json:"cert_sha256,omitempty"`
}

// LinkBeams GET /api/warp/link/beams - the beam relays a managed-gateway kit's
// link holds a tunnel to: every relay in sys:beams in the kit's region (all of
// them for a kit with no region), with its public address and the certificate
// fingerprint it published. PUBLIC addresses only, as LinkEdges.
func (h *WarpHandler) LinkBeams(w http.ResponseWriter, r *http.Request) {
	key, _, ok, _ := h.routeOnlyKey(w, r)
	if !ok {
		return
	}
	// Only a managed owner's kit carries beam (its tickets are the only ones
	// the relays route to a kit). A DB fault answers 503: the link retries
	// with backoff and keeps the tunnels it has.
	managed, err := services.HasManagedProduct(h.d.Store, key.OwnerID)
	if err != nil {
		log.Printf("route-only link %s: managed lookup failed: %v", key.NodeID, err)
		httpx.SendJSONError(w, "Beam relay list unavailable", http.StatusServiceUnavailable)
		return
	}
	if !managed {
		httpx.SendJSONErrorCode(w, "Beam relays need a managed gateway plan", "managed_required", http.StatusForbidden)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	beams, err := readLinkBeams(ctx, h.d.Redis, key.Region)
	if err != nil {
		log.Printf("route-only link %s: reading the beam relay list failed: %v", key.NodeID, err)
		httpx.SendJSONError(w, "Beam relay list unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{"beams": beams})
}

func readLinkBeams(ctx context.Context, rdb *redis.Client, region string) ([]linkBeam, error) {
	ids, err := rdb.SMembers(ctx, "sys:beams").Result()
	if err != nil {
		return nil, err
	}
	out := make([]linkBeam, 0, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	pipe := rdb.Pipeline()
	regs := make([]*redis.StringCmd, len(ids))
	fps := make([]*redis.StringCmd, len(ids))
	for i, id := range ids {
		regs[i] = pipe.Get(ctx, "beam:registry:"+id)
		fps[i] = pipe.Get(ctx, "beam:cert:fingerprint:"+id)
	}
	if _, err := pipe.Exec(ctx); err != nil && err != redis.Nil {
		return nil, err
	}
	for i, id := range ids {
		raw, err := regs[i].Result()
		if err != nil {
			continue
		}
		var reg struct {
			BeamID      string `json:"beam_id"`
			IP          string `json:"ip"`
			PublicHost  string `json:"public_host"`
			Region      string `json:"region"`
			ServicePort string `json:"service_port"`
		}
		if json.Unmarshal([]byte(raw), &reg) != nil || reg.ServicePort == "" {
			continue
		}
		if region != "" && !strings.EqualFold(strings.TrimSpace(reg.Region), region) {
			continue
		}
		host := publicBeamHost(reg.PublicHost, reg.IP)
		if host == "" {
			continue // no public address: not a path a link outside our network could take
		}
		b := linkBeam{ID: reg.BeamID, Region: reg.Region, PublicHost: host, ServicePort: reg.ServicePort}
		if b.ID == "" {
			b.ID = id
		}
		b.CertSHA256, _ = fps[i].Result()
		out = append(out, b)
	}
	return out, nil
}

// LinkStats POST /api/warp/link/stats - one of the link's telemetry records,
// written to the stream every consumer already reads,
// dylaris:link:<link id>:stats. The link does not get to name the stream or
// the id in it: both are the kit's own id.
func (h *WarpHandler) LinkStats(w http.ResponseWriter, r *http.Request) {
	key, _, ok, _ := h.routeOnlyKey(w, r)
	if !ok {
		return
	}
	var s protocol.GatewayStats
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&s); err != nil {
		httpx.SendJSONError(w, "Invalid stats record", http.StatusBadRequest)
		return
	}
	// Region joins Component and ID as something the kit does not get to name.
	// It is not cosmetic: it reaches metric_samples.region, which is part of a
	// unique index and of the hypertable's compress_segmentby, so a link varying
	// it every 30s creates a new long-lived series label each time. Core knows
	// which region the kit belongs to; the body is only a claim.
	s.Component, s.ID, s.Region = "link", key.NodeID, key.Region
	data, err := protocol.MarshalGatewayStats(s)
	if err != nil {
		httpx.SendJSONError(w, "Invalid stats record", http.StatusBadRequest)
		return
	}
	// The same pair of reads LinkHeartbeat does, for the same reason and with
	// more at stake than an orphan key. RevokeLinkKitTeardown DELETES this
	// stream, and the bandwidth consumer stops a goroutine only when the stream
	// is GONE - so an XAdd landing after that delete recreates a stream nothing
	// will ever write again, and every Core keeps a consumer and a consumer
	// group on it for as long as it runs.
	if h.linkRevoked(key.NodeID) {
		httpx.SendJSONError(w, "Key revoked", http.StatusUnauthorized)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	stream := "dylaris:link:" + key.NodeID + ":stats"
	if err := h.d.Redis.XAdd(ctx, &redis.XAddArgs{
		Stream: stream,
		MaxLen: linkStatsMaxLen,
		Approx: true,
		Values: map[string]interface{}{"data": string(data)},
	}).Err(); err != nil {
		log.Printf("route-only link %s: stats write failed: %v", key.NodeID, err)
		httpx.SendJSONError(w, "Stats not recorded", http.StatusServiceUnavailable)
		return
	}
	// Asked again AFTER the write: if the revoke's delete ran before this XAdd,
	// this undoes the stream it just brought back.
	if h.linkRevoked(key.NodeID) {
		h.d.Redis.Del(ctx, stream)
		httpx.SendJSONError(w, "Key revoked", http.StatusUnauthorized)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// linkVoiceRoute is one voice port as the link carries it: register for it at
// the edges of Domain with Key, forward to Target.
type linkVoiceRoute struct {
	Domain  string `json:"domain"`
	Subject string `json:"subject"`
	Port    int    `json:"port"`
	Key     string `json:"key"`
	Target  string `json:"target"`
}

// LinkVoice GET /api/warp/link/voice - the voice ports of this link's routes,
// and Core's clock: the relay refuses a REG more than 60 s off its own, and a
// customer's machine is the one that drifts. An empty list tells the link to
// stop: a route whose voice was turned off or whose link changed is no longer
// listed here.
func (h *WarpHandler) LinkVoice(w http.ResponseWriter, r *http.Request) {
	key, token, ok, _ := h.routeOnlyKey(w, r)
	if !ok {
		return
	}
	rows, err := h.d.Store.ListLinkRouteVoice()
	if err != nil {
		log.Printf("route-only link %s: reading voice ports failed: %v", key.NodeID, err)
		httpx.SendJSONError(w, "Voice ports unavailable", http.StatusServiceUnavailable)
		return
	}
	out := make([]linkVoiceRoute, 0)
	for _, v := range rows {
		if v.LinkToken != token || v.OwnerID != key.OwnerID {
			continue
		}
		// The link resolves Domain only to find the relays; for an address
		// on the customer's own domain that is OUR regional name, so their DNS
		// never steers the relay path. Subject stays the route's.
		lookup := v.Domain
		if v.Host != "" {
			lookup = v.Host
		}
		out = append(out, linkVoiceRoute{
			Domain:  lookup,
			Subject: services.LinkRouteVoiceSubject(v.OwnerID, v.Domain),
			Port:    v.Port,
			Key:     hex.EncodeToString(v.UplinkKey),
			Target:  net.JoinHostPort(v.TargetHost, strconv.Itoa(v.TargetPort)),
		})
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{"now_ms": time.Now().UnixMilli(), "routes": out})
}

// LinkBedrock GET /api/warp/link/bedrock - the own-Geyser (Mode B) addresses
// of this link's routes, in LinkVoice's shape: register for Domain's edges with
// Key (port is always 0, the media port is the router's), forward to Target.
// Same on/off rule as the edge hash: nothing while the platform's Bedrock
// switch is off, except for a managed account.
func (h *WarpHandler) LinkBedrock(w http.ResponseWriter, r *http.Request) {
	key, token, ok, _ := h.routeOnlyKey(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	fail := func(what string, err error) {
		log.Printf("route-only link %s: reading %s failed: %v", key.NodeID, what, err)
		httpx.SendJSONError(w, "Bedrock addresses unavailable", http.StatusServiceUnavailable)
	}
	out := make([]linkVoiceRoute, 0)
	rows, err := h.d.Store.ListLinkRouteEditions()
	if err != nil {
		fail("bedrock addresses", err)
		return
	}
	routes, err := h.d.Store.ListCoreLinkRoutes()
	if err != nil {
		fail("routes", err)
		return
	}
	mine := map[string]bool{}
	for _, rt := range routes {
		if rt.LinkToken == token && rt.OwnerID == key.OwnerID {
			mine[rt.Domain] = true
		}
	}
	active := services.BedrockActive(ctx, h.d.FeatureFlags)
	if !active {
		managed, err := services.HasManagedProduct(h.d.Store, key.OwnerID)
		if err != nil {
			fail("managed plan", err)
			return
		}
		active = managed
	}
	edges := services.GetEdgesFromRedis(ctx, h.d.Redis)
	var names []string
	for _, e := range rows {
		if e.Mode == services.BedrockModeOwn && e.OwnerID == key.OwnerID && mine[e.Domain] {
			if _, regional := services.VoiceRegionFor(e.Domain, edges); !regional {
				names = append(names, strings.ToLower(e.Domain))
			}
		}
	}
	checks := map[string]store.AddressDNSCheck{}
	if active && len(names) > 0 {
		if checks, err = h.d.Store.GetAddressDNSChecks(names); err != nil {
			fail("pointing checks", err)
			return
		}
	}
	for _, e := range rows {
		if !active || e.Mode != services.BedrockModeOwn || e.OwnerID != key.OwnerID || !mine[e.Domain] || e.MediaKey == nil || e.GeyserTarget == "" {
			continue
		}
		// Own-domain addresses are resolved by OUR regional name, as for voice.
		lookup, _ := services.BedrockOwnLookup(e.Domain, edges, checks)
		out = append(out, linkVoiceRoute{
			Domain:  lookup,
			Subject: services.LinkRouteBedrockSubject(e.OwnerID, e.Domain),
			Key:     hex.EncodeToString(e.MediaKey),
			Target:  e.GeyserTarget,
		})
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{"now_ms": time.Now().UnixMilli(), "routes": out})
}

// LinkTargets GET /api/warp/link/targets - the host:port pairs this link's
// routes point at. The link then dials only these (gateway/link
// core_targets.go): the edge names the target in every stream header, and
// without a list a compromised edge could make a host-networked route-only
// link dial any port on its customer's machine. Only this link's routes, of
// this key's owner, the same filter LinkVoice uses.
func (h *WarpHandler) LinkTargets(w http.ResponseWriter, r *http.Request) {
	key, token, ok, _ := h.routeOnlyKey(w, r)
	if !ok {
		return
	}
	rows, err := h.d.Store.ListCoreLinkRoutes()
	if err != nil {
		log.Printf("route-only link %s: reading routes failed: %v", key.NodeID, err)
		httpx.SendJSONError(w, "Routes unavailable", http.StatusServiceUnavailable)
		return
	}
	out := make([]string, 0)
	mine := map[string]bool{}
	for _, rt := range rows {
		if rt.LinkToken != token || rt.OwnerID != key.OwnerID {
			continue
		}
		out = append(out, net.JoinHostPort(rt.TargetHost, strconv.Itoa(rt.TargetPort)))
		mine[rt.Domain] = true
	}
	// The Geyser of an own-Geyser address is dialled by the media forwarder, so
	// it is an allowed target like the route's own.
	own, err := h.d.Store.ListLinkRouteEditions()
	if err != nil {
		log.Printf("route-only link %s: reading bedrock addresses failed: %v", key.NodeID, err)
		httpx.SendJSONError(w, "Routes unavailable", http.StatusServiceUnavailable)
		return
	}
	for _, e := range own {
		if e.Mode == services.BedrockModeOwn && e.OwnerID == key.OwnerID && e.GeyserTarget != "" && mine[e.Domain] {
			out = append(out, e.GeyserTarget)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{"targets": out})
}
