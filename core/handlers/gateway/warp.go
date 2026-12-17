package gateway

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"dylaris-core/handlers/access"
	"dylaris-core/handlers/guard"

	"dylaris-pkg/validate"

	"dylaris-core/handlers/httpx"
	"dylaris-core/handlers/reqctx"
	"dylaris-core/services"
	"dylaris-core/services/redisacl"
	"dylaris-core/services/storeclient"
	"dylaris-core/store"

	"github.com/gorilla/mux"
)

type warpCtxKey string

const warpKeyCtx warpCtxKey = "warpAPIKey"

// WarpHandler serves enrollment + admin warp endpoints.
type WarpHandler struct {
	d     Deps
	svc   *services.WarpService
	links linkKeyCache // route-only key + cut-off lookups, see link_key_cache.go
}

func NewWarpHandler(d Deps, svc *services.WarpService) *WarpHandler {
	return &WarpHandler{d: d, svc: svc}
}

// WarpAPIKeyMiddleware authenticates a Bearer warp API key (separate from user
// sessions) and stuffs the resolved key into the request context.
func (h *WarpHandler) WarpAPIKeyMiddleware(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "Bearer ") {
			httpx.SendJSONError(w, "Missing Authorization", http.StatusUnauthorized)
			return
		}
		plaintext := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
		hash := services.HashAPIKey(plaintext)
		kp, err := h.links.getKey(hash, func() (store.WarpAPIKey, error) {
			k, err := h.d.Store.GetWarpAPIKeyByHash(hash)
			if err != nil {
				return store.WarpAPIKey{}, err
			}
			return *k, nil
		})
		key := &kp
		if errors.Is(err, sql.ErrNoRows) {
			httpx.SendJSONError(w, "Invalid warp key", http.StatusUnauthorized)
			return
		}
		if err != nil {
			// Not an answer about the key. A 401 here told a link booting during a
			// database blip that its key was revoked, and it exited for good.
			log.Printf("warp key lookup failed: %v", err)
			httpx.SendJSONError(w, "Could not check the key right now", http.StatusServiceUnavailable)
			return
		}
		if key.RevokedAt != nil {
			httpx.SendJSONError(w, "Key revoked", http.StatusUnauthorized)
			return
		}
		ctx := context.WithValue(r.Context(), warpKeyCtx, *key)
		next(w, r.WithContext(ctx))
	}
}

// WarpKeyID is the row id of the key WarpAPIKeyMiddleware authenticated.
func WarpKeyID(r *http.Request) (int, bool) {
	key, ok := r.Context().Value(warpKeyCtx).(store.WarpAPIKey)
	return key.ID, ok
}

// Enroll POST /api/warp/enroll - registers a warp client's public key and
// answers with its overlay address, the region's leader endpoints and the Core
// and Redis addresses it should proxy to. Refused with 409 while platform
// routing is not in gateway mode, since there is no overlay to enroll into,
// and with 403 once a tenant's suspension has outlived the grace period.
func (h *WarpHandler) Enroll(w http.ResponseWriter, r *http.Request) {
	key, ok := r.Context().Value(warpKeyCtx).(store.WarpAPIKey)
	if !ok {
		httpx.SendJSONError(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	// Warp peers are only reachable through the gateway overlay; with platform
	// routing in ip_port mode there is nothing to enroll into. Refuse here so
	// home nodes don't enroll into a dormant overlay (matches the panel, which
	// only offers the mint-key button when routing is gateway+beam).
	if !services.GatewayRoutingEnabled(h.d.Store) {
		httpx.SendJSONError(w, "Gateway routing is disabled; enable gateway or both mode before enrolling warp peers.", http.StatusConflict)
		return
	}
	// A route-only kit never joins the overlay: its link talks to Core over
	// HTTPS (link_api.go), and a customer who wants route-only does not want a
	// VPN into their network. Refused here, where the tunnel would be made, so
	// no route-only machine can become a warp peer by running a warp client with
	// its key.
	if strings.HasPrefix(key.NodeID, "link-") {
		httpx.SendJSONError(w, "A route-only link key does not join the overlay; run the route-only kit instead.", http.StatusForbidden)
		return
	}
	var req struct {
		PublicKey     string   `json:"public_key"`
		TunnelSubnets []string `json:"tunnel_subnets"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.PublicKey == "" {
		httpx.SendJSONError(w, "Invalid request (public_key required)", http.StatusBadRequest)
		return
	}

	// A tenant whose suspension has outlived the grace loses the tunnel itself,
	// not only what it carries. The hourly enforcement pass drops their peers at
	// the leader; without this gate the client's own re-enroll would put them
	// straight back within minutes and the two would fight hourly, forever.
	//
	// Owner-scoped keys only: a platform key has no billing row, and suspension
	// is a tenant concept. Same fail-open-but-loud posture as LinkBoot - a DB
	// fault must not lock out paying tenants on reconnect, but it has to be
	// visible that the gate was skipped. Within the grace a suspended tenant
	// still enrolls, which is the whole point of the grace.
	if key.OwnerID != "" {
		if b, berr := h.d.Store.GetUserBilling(key.OwnerID); berr != nil {
			log.Printf("warp enroll: billing lookup for owner of key %d failed, suspension gate skipped: %v", key.ID, berr)
		} else if store.OwnerCutOff(b, h.d.SuspendGrace, services.OverLimitGrace, time.Now()) {
			httpx.SendJSONError(w, "Account suspended", http.StatusForbidden)
			return
		}
	}

	// Node admission's NETWORK gate belongs here, not on the gRPC node-enroll.
	//
	// A BYON node reaches Core's gRPC through the warp tunnel, so the TCP peer
	// there is the warp LEADER - measured: every denied enrol logged the same
	// 10.20.0.11 regardless of which customer it came from. An IP allowlist
	// evaluated on that address cannot tell two customers apart: enter a real
	// customer IP and everyone is locked out, enter the overlay range and
	// everyone is admitted.
	//
	// This request is different: it arrives over HTTPS, BEFORE any tunnel exists,
	// so clientIP(r) is the customer's real address (and is spoofing-resistant -
	// it only believes X-Forwarded-For from a configured trusted proxy).
	//
	// Node keys only. The setting is "node admission"; route-only kit keys are
	// refused above and never get this far. The JOIN gate (open / one-shot / disabled) stays on the
	// gRPC path, where it can be consumed exactly once per successful node enrol.
	if h.d.Admission != nil && strings.HasPrefix(key.NodeID, "node-") {
		allowed, reason, aerr := h.d.Admission.CheckNetwork(r.Context(), net.ParseIP(httpx.ClientIP(r)))
		if aerr != nil {
			// Fail closed: a DB fault must not silently open admission.
			log.Printf("warp enroll: admission check failed for key %d: %v", key.ID, aerr)
			httpx.SendJSONError(w, "Could not verify admission", http.StatusInternalServerError)
			return
		}
		if !allowed {
			log.Printf("warp enroll: rejected key %d (%s) from %s", key.ID, reason, httpx.ClientIP(r))
			httpx.SendJSONError(w, "This machine's network is not allowed to join", http.StatusForbidden)
			return
		}
	}

	res, err := h.svc.Enroll(r.Context(), key, req.PublicKey, req.TunnelSubnets)
	if err != nil {
		// 409 only for a genuine connection-limit conflict; everything else is
		// a server-side fault (no region configured, DB, IP allocation, leader
		// key) — surface it as 500 and log it instead of leaking internals.
		if errors.Is(err, store.ErrWarpLimitReached) {
			httpx.SendJSONError(w, "Connection limit reached for this key", http.StatusConflict)
			return
		}
		if errors.Is(err, store.ErrWarpKeyRevoked) {
			httpx.SendJSONError(w, "Key revoked", http.StatusUnauthorized)
			return
		}
		if errors.Is(err, services.ErrInvalidFixedWGIP) || errors.Is(err, store.ErrWarpIPTaken) {
			httpx.SendJSONError(w, err.Error(), http.StatusConflict)
			return
		}
		// Named rather than folded into the generic 500, because the fix is a
		// setting and the peer would otherwise retry a config that cannot work
		// every five seconds with nothing on either side saying why.
		if errors.Is(err, services.ErrNoWarpLeader) {
			log.Printf("warp enroll refused (key=%d): %v - add a leader for this region under Settings -> Warp", key.ID, err)
			httpx.SendJSONError(w, "No tunnel endpoint is available yet.", http.StatusConflict)
			return
		}
		log.Printf("warp enroll failed (key=%d): %v", key.ID, err)
		httpx.SendJSONError(w, "Enrollment failed", http.StatusInternalServerError)
		return
	}
	// The service now fills region subnet, region pubkey and the failover endpoint
	// list, so an idempotent re-enroll can never disagree with a fresh one.
	stampOverlayAddrs(&res)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(res)
}

// stampOverlayAddrs tells the peer's warp where its two local proxy ports must
// forward to. Same resolver as the panel's deploy snippet (warp_deploy_addrs.go),
// so a machine that uses the proxy and a machine with hand-copied addresses can
// never be pointed at different places.
//
// Here rather than in WarpService: the addresses come off AppState, which knows
// Core's own networks, and the service has no view of them.
func stampOverlayAddrs(res *services.EnrollResult) {
	res.CoreGRPCAddr, res.RedisAddr = overlayServiceAddrs(grpcPortFromEnv())
}

// Assignment handles GET /api/warp/assignment?public_key=... - the client's
// lightweight poll for its current endpoint order (warp API-key auth). It never
// changes the peer's region; it only reflects the stored home leader.
func (h *WarpHandler) Assignment(w http.ResponseWriter, r *http.Request) {
	key, ok := r.Context().Value(warpKeyCtx).(store.WarpAPIKey)
	if !ok {
		httpx.SendJSONError(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	pubkey := strings.TrimSpace(r.URL.Query().Get("public_key"))
	if pubkey == "" {
		httpx.SendJSONError(w, "public_key required", http.StatusBadRequest)
		return
	}
	res, err := h.svc.Assignment(r.Context(), key, pubkey)
	if err != nil {
		if errors.Is(err, services.ErrWarpPeerNotFound) {
			httpx.SendJSONError(w, "Peer not found", http.StatusNotFound)
			return
		}
		log.Printf("warp assignment failed (key=%d): %v", key.ID, err)
		httpx.SendJSONError(w, "Assignment failed", http.StatusInternalServerError)
		return
	}
	// The 30s poll is also the cheap address-refresh channel: warp reads the two
	// addresses off every assignment response, so an overlay that moved is picked
	// up within a tick without a second endpoint or a push.
	stampOverlayAddrs(&res)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(res)
}

// MintAPIKey (admin) creates a warp enrollment key and returns the plaintext ONCE.
func (h *WarpHandler) MintAPIKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name      string `json:"name"`
		Policy    string `json:"policy"`
		MaxConns  int    `json:"max_conns"`
		OnNewConn string `json:"on_new_conn"`
		FixedWGIP string `json:"fixed_wg_ip"`
		NodeID    string `json:"node_id"`
		Region    string `json:"region"` // "" = auto-assign at enroll
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.SendJSONError(w, "Invalid request", http.StatusBadRequest)
		return
	}
	// link- and node- are the ids of a customer's link kit and node key, always
	// minted with their owner (api_keys.go). node_id is not unique, so an admin
	// key carrying one was a second, owner-less row for the customer's id - which
	// link-boot answered with that customer's tunnel token and Redis login.
	if strings.HasPrefix(req.NodeID, "link-") || strings.HasPrefix(req.NodeID, "node-") {
		httpx.SendJSONError(w, "node_id prefixes link- and node- are reserved for customer keys", http.StatusBadRequest)
		return
	}
	if req.Policy != "fixed" && req.Policy != "general" {
		req.Policy = "general"
	}
	if req.OnNewConn != "kill_old" && req.OnNewConn != "block" {
		req.OnNewConn = "block"
	}
	if req.MaxConns < 1 {
		req.MaxConns = 1
	}
	// A fixed key is enforced at 1 regardless of what was stored (see
	// services/warp.go: policy "fixed" sets limit = 1). Storing anything else
	// leaves a row that disagrees with what actually happens at enrol, which is
	// what a "max 5" fixed key looked like in the list while the second machine
	// was being refused.
	if req.Policy == "fixed" {
		req.MaxConns = 1
	}
	// A pinned fixed overlay IP must be a legitimate host inside a known region's
	// subnet. Reject early so a junk key is never stored (the enroll path re-checks).
	if req.FixedWGIP != "" {
		if req.Region == "" {
			httpx.SendJSONError(w, "fixed_wg_ip requires a region", http.StatusBadRequest)
			return
		}
		reg, rerr := h.d.Store.GetWarpRegion(req.Region)
		if rerr != nil || reg == nil {
			httpx.SendJSONError(w, "Unknown region for fixed_wg_ip", http.StatusBadRequest)
			return
		}
		if verr := services.ValidateFixedWGIP(req.FixedWGIP, reg.Subnet); verr != nil {
			httpx.SendJSONError(w, verr.Error(), http.StatusBadRequest)
			return
		}
	}
	plaintext, err := services.GeneratePlaintextKey()
	if err != nil {
		httpx.SendJSONError(w, "Failed to generate key", http.StatusInternalServerError)
		return
	}
	id, err := h.d.Store.CreateWarpAPIKey(store.WarpAPIKey{
		Name: req.Name, KeyHash: services.HashAPIKey(plaintext), Policy: req.Policy,
		MaxConns: req.MaxConns, OnNewConn: req.OnNewConn, FixedWGIP: req.FixedWGIP,
		NodeID: req.NodeID, Region: req.Region,
	})
	if err != nil {
		httpx.SendJSONError(w, "Failed to create key", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true, "id": id, "api_key": plaintext,
	})
}

// externalNodeTokenDays is how long an External node's enroll token stays
// redeemable, the default a tenant's token gets (MintToken).
const externalNodeTokenDays = 7

// MintExternalNodeKey POST /api/admin/warp/external-nodes - everything an
// External node needs, in one call: an owner-less node- warp key and the
// platform enroll token bound to it. An External node is a machine the PLATFORM
// runs outside the datacenter, so the node it enrols is born unowned.
//
// This replaced minting a plain admin key for the purpose, which could never
// work: that key had no node- identity, so link-boot refused it and the kit
// carried no Link, and an admin enroll token made the machine the minting
// admin's own BYON node. The shape is the tenant's (MintNodeWarpKey plus
// MintToken): one machine per key, kill_old so a restart re-enrols cleanly.
//
// Not gated on the BYON flag: the machine belongs to nobody, so the tenant
// feature has nothing to say about it. Gateway routing is required, as for
// every overlay key - there is no overlay to join without it.
//
// Admins only, on top of the route's topology.write. That capability can be
// delegated to someone who is not an admin, and an unowned node is not a
// topology detail: automatic placement and the rebalancer put other customers'
// servers on it, so whoever adds one decides where those servers run.
//
// The token names the key rather than the other way round, and a platform token
// is redeemable only while that key is live (ConsumeNodeEnrollToken). So the
// key is the one thing an admin has to revoke, and a failure between the two
// inserts removes the key again: an owner-less node key with no token could
// still join the overlay, and would sit in the list as a machine that never
// arrives.
func (h *WarpHandler) MintExternalNodeKey(w http.ResponseWriter, r *http.Request) {
	if !reqctx.IsAdmin(r) {
		httpx.SendJSONError(w, "Only an admin can add an External node", http.StatusForbidden)
		return
	}
	if !services.GatewayRoutingEnabled(h.d.Store) || h.d.Gateway == nil {
		httpx.SendJSONError(w, "Gateway routing is disabled; enable gateway or both mode first.", http.StatusConflict)
		return
	}
	minterID := reqctx.ByonCallerID(r)
	if minterID == "" {
		httpx.SendJSONError(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.SendJSONError(w, "Invalid request", http.StatusBadRequest)
		return
	}
	// Same rule as a tenant's machine: the name becomes the node's name (the
	// enroll token's label) and lands in the deploy file's comments.
	name := strings.TrimSpace(req.Name)
	if !validate.IsLocationName(name) {
		httpx.SendJSONError(w, "Name this location: 4 to 20 characters, letters, digits and hyphens, not starting or ending with a hyphen.", http.StatusBadRequest)
		return
	}
	nodeID, err := generateNodeWarpIdentity()
	if err != nil {
		httpx.SendJSONError(w, "Failed to generate node identity", http.StatusInternalServerError)
		return
	}
	plaintext, err := services.GeneratePlaintextKey()
	if err != nil {
		httpx.SendJSONError(w, "Failed to generate key", http.StatusInternalServerError)
		return
	}
	tb := make([]byte, 32)
	if _, err := rand.Read(tb); err != nil {
		httpx.SendJSONError(w, "Failed to generate token", http.StatusInternalServerError)
		return
	}
	token := hex.EncodeToString(tb)

	id, err := h.d.Store.CreateWarpAPIKey(store.WarpAPIKey{
		Name:      name,
		KeyHash:   services.HashAPIKey(plaintext),
		Policy:    "general",
		MaxConns:  1,
		OnNewConn: "kill_old",
		NodeID:    nodeID,
	})
	if err != nil {
		httpx.SendJSONError(w, "Failed to create the node key", http.StatusInternalServerError)
		return
	}
	exp := time.Now().AddDate(0, 0, externalNodeTokenDays)
	if err := h.d.Store.CreatePlatformNodeEnrollToken(minterID, token, name, &exp, nodeID); err != nil {
		log.Printf("warp: external node %s: storing its enroll token failed, removing its key %d: %v", nodeID, id, err)
		if derr := h.d.Store.DeleteWarpAPIKeyByID(id); derr != nil {
			log.Printf("warp: external node %s: removing key %d failed too; revoke it from the Warp key list: %v", nodeID, id, derr)
		}
		httpx.SendJSONError(w, "Failed to create the enroll token", http.StatusInternalServerError)
		return
	}
	// Only while TLS is on, for the reason MintToken gives.
	fingerprint := ""
	if h.d.GRPCTLSEnabled {
		fingerprint = h.d.GRPCTLSFingerprint
	}
	log.Printf("warp: admin %s minted external node key %d (%s)", minterID, id, nodeID)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":              true,
		"id":                   id,
		"node_id":              nodeID,
		"warp_key":             plaintext,
		"enroll_token":         token,
		"grpc_tls_fingerprint": fingerprint,
	})
}

// ListAPIKeys GET /api/admin/warp/keys - the external-node inventory.
//
// Every admin-minted enrollment key with its live peers, so an operator can see
// what they issued and what is actually connected. The key itself is NOT
// returned - only its hash is stored, and that is the point: a key is shown once
// at mint time and never again.
//
// A key with no peers is minted-but-never-used; several peers on one key is the
// "general" policy doing its job.
func (h *WarpHandler) ListAPIKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := h.d.Store.ListWarpAPIKeys()
	if err != nil {
		httpx.SendJSONError(w, "Failed to load enrollment keys", http.StatusInternalServerError)
		return
	}
	type peerView struct {
		Pubkey         string `json:"pubkey"`
		WGIP           string `json:"wg_ip"`
		Region         string `json:"region"`
		AssignedLeader string `json:"assigned_leader"`
		CreatedAt      string `json:"created_at"`
	}
	type keyView struct {
		ID        int    `json:"id"`
		Name      string `json:"name"`
		Policy    string `json:"policy"`
		MaxConns  int    `json:"max_conns"`
		OnNewConn string `json:"on_new_conn"`
		Region    string `json:"region"`
		NodeID    string `json:"node_id"`
		FixedWGIP string `json:"fixed_wg_ip"`
		// The node an External node key enrolled, so the panel can put the key
		// beside its machine. 0 until the machine has enrolled.
		BoundNodeID int        `json:"bound_node_id,omitempty"`
		Revoked     bool       `json:"revoked"`
		CreatedAt   string     `json:"created_at"`
		Peers       []peerView `json:"peers"`
	}
	out := make([]keyView, 0, len(keys))
	for _, k := range keys {
		kv := keyView{
			ID: k.ID, Name: k.Name, Policy: k.Policy, MaxConns: k.MaxConns,
			OnNewConn: k.OnNewConn, Region: k.Region, NodeID: k.NodeID,
			FixedWGIP: k.FixedWGIP, BoundNodeID: k.BoundNodeID, Revoked: k.RevokedAt != nil,
			CreatedAt: k.CreatedAt.Format(time.RFC3339),
			Peers:     []peerView{},
		}
		peers, perr := h.d.Store.ListWarpPeersByKey(k.ID)
		if perr == nil {
			for _, p := range peers {
				kv.Peers = append(kv.Peers, peerView{
					Pubkey: p.Pubkey, WGIP: p.WGIP, Region: p.Region,
					AssignedLeader: p.AssignedLeader,
					CreatedAt:      p.CreatedAt.Format(time.RFC3339),
				})
			}
		}
		out = append(out, kv)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "keys": out})
}

// RevokeAPIKey DELETE /api/admin/warp/keys/{id} - revoke an enrollment key AND
// disconnect whatever it already enrolled.
//
// Marking the key revoked alone would only block the next enroll: an established
// WireGuard tunnel carries no memory of the key that created it and would keep
// forwarding indefinitely. So the peers are dropped from every leader of their
// region as well, which is what makes this an actual kill switch.
//
// An External node's key takes its enroll token with it when the machine has
// not redeemed it yet: a platform token is redeemable only while its key is
// live (store.ConsumeNodeEnrollToken), so there is nothing else to revoke.
// Purging the key below does the same. Only a token not yet consumed is
// affected: one already redeemed is spent, and the node it enrolled is removed
// separately. Deleting the admin who minted the token also removes an
// unredeemed one (user_id ON DELETE CASCADE), while this key stays.
func (h *WarpHandler) RevokeAPIKey(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(mux.Vars(r)["id"])
	if err != nil {
		httpx.SendJSONError(w, "Invalid key id", http.StatusBadRequest)
		return
	}
	key, err := h.d.Store.GetWarpAPIKeyByID(id)
	if err != nil || key == nil {
		httpx.SendJSONError(w, "Key not found", http.StatusNotFound)
		return
	}
	// Tenant link kits have their own teardown (routes + tunnel key); routing one
	// through here would revoke the key and leave those behind.
	if key.OwnerID != "" {
		httpx.SendJSONError(w, "This is a tenant link kit — revoke it from Protected Addresses", http.StatusBadRequest)
		return
	}
	if derr := h.d.Store.RevokeWarpAPIKeyByID(id); derr != nil {
		httpx.SendJSONError(w, "Failed to revoke key", http.StatusInternalServerError)
		return
	}
	h.links.dropKeyID(id)
	removed := 0
	if h.svc != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		removed = h.svc.DisconnectKeyPeers(ctx, id)
	}
	log.Printf("warp: revoked enrollment key %d (%s), disconnected %d peer(s)", id, key.Name, removed)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "disconnected": removed})
}

// RollExternalNodeKey POST /api/admin/warp/keys/{id}/roll - a new secret for an
// External node's key, same identity. The tenant roll refuses owner-less keys
// because it carries no capability; this one sits behind topology.write AND
// admin, the same gate as minting the key.
//
// The old secret keeps working for store.WarpKeyRollGrace. The admin redeploys
// warp and node with the new one, and the node then moves its Link onto it
// start-first. A node that does not say it will (services.NodeSwapsLinkKey)
// would leave the Link on the old secret, which stops working with the grace,
// so the roll is refused to it.
func (h *WarpHandler) RollExternalNodeKey(w http.ResponseWriter, r *http.Request) {
	if !reqctx.IsAdmin(r) {
		httpx.SendJSONError(w, "Only an admin can roll an External node key", http.StatusForbidden)
		return
	}
	id, err := strconv.Atoi(mux.Vars(r)["id"])
	if err != nil {
		httpx.SendJSONError(w, "Invalid key id", http.StatusBadRequest)
		return
	}
	key, err := h.d.Store.GetWarpAPIKeyByID(id)
	if err != nil || key == nil || key.OwnerID != "" || key.RevokedAt != nil || !strings.HasPrefix(key.NodeID, "node-") {
		httpx.SendJSONError(w, "External node key not found", http.StatusNotFound)
		return
	}
	if key.BoundNodeID != 0 {
		node, err := h.d.Store.GetNodeByID(key.BoundNodeID)
		if err != nil || node == nil {
			httpx.SendJSONError(w, "Failed to load the node", http.StatusInternalServerError)
			return
		}
		if !services.NodeSwapsLinkKey(r.Context(), h.d.Redis, node.Token) {
			httpx.SendJSONError(w, "This machine's node is offline, or cannot move its Link onto a new key by itself (it needs node 2026.10.12 or later with LINK_AUTO_UPDATE=true). Revoke the key and add the machine again instead.", http.StatusConflict)
			return
		}
	}
	plaintext, err := services.GeneratePlaintextKey()
	if err != nil {
		httpx.SendJSONError(w, "Failed to generate key", http.StatusInternalServerError)
		return
	}
	if err := h.d.Store.RollWarpAPIKeyHash(key.NodeID, services.HashAPIKey(plaintext)); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			httpx.SendJSONError(w, "External node key not found", http.StatusNotFound)
			return
		}
		httpx.SendJSONError(w, "Failed to roll the key", http.StatusInternalServerError)
		return
	}
	h.links.dropKeyID(id)
	log.Printf("warp: rolled External node key %d (%s); old secret valid for %s", id, key.NodeID, store.WarpKeyRollGrace)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "warp_key": plaintext, "node_id": key.NodeID})
}

// DeleteAPIKey DELETE /api/admin/warp/keys/{id}/purge - remove the key row
// entirely, after disconnecting whatever it enrolled.
//
// Revoke keeps the row so the history stays visible; this is for cleaning up
// test keys and decommissioned machines. Order matters and is not cosmetic:
// warp_peers cascades on delete, so the peers MUST be pushed out to the leaders
// first. Delete the row first and the peer rows vanish with it, leaving a live
// WireGuard peer on every leader and no record that would ever remove it - the
// resync rebuilds from the rows, and there would be none.
func (h *WarpHandler) DeleteAPIKey(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(mux.Vars(r)["id"])
	if err != nil {
		httpx.SendJSONError(w, "Invalid key id", http.StatusBadRequest)
		return
	}
	key, err := h.d.Store.GetWarpAPIKeyByID(id)
	if err != nil || key == nil {
		httpx.SendJSONError(w, "Key not found", http.StatusNotFound)
		return
	}
	if key.OwnerID != "" {
		httpx.SendJSONError(w, "This is a tenant link kit — remove it from Protected Addresses", http.StatusBadRequest)
		return
	}

	removed := 0
	if h.svc != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		removed = h.svc.DisconnectKeyPeers(ctx, id)
	}
	if derr := h.d.Store.DeleteWarpAPIKeyByID(id); derr != nil {
		httpx.SendJSONError(w, "Failed to delete key", http.StatusInternalServerError)
		return
	}
	log.Printf("warp: deleted enrollment key %d (%s), disconnected %d peer(s)", id, key.Name, removed)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "disconnected": removed})
}

// MintLinkKit (tenant) creates a route-only "link kit": a key bound to the
// calling user plus an auto-generated link identity (node_id). The customer runs
// one container, the link, which tunnels their LOCAL server out to the edges
// and talks to Core over HTTPS - no managed node, no overlay. Returns the
// plaintext key and the link identity ONCE; it does NOT return the link token.
// The link exchanges the key at /api/warp/link-boot for its derived token at
// boot, so the token never travels with the kit and the cluster secret never
// leaves Core (a tenant must never be able to derive another tenant's link
// token). The key lives in warp_api_keys beside the node keys, and warp enroll
// refuses it.
func (h *WarpHandler) MintLinkKit(w http.ResponseWriter, r *http.Request) {
	if !access.RouteOnlyActive(h.d.FeatureFlags, r) {
		httpx.SendJSONError(w, "Route-only is not enabled", http.StatusForbidden)
		return
	}
	// Route-only needs the gateway: routes and link tunnels only exist in
	// gateway/both routing mode. Match LinkBoot, which refuses otherwise.
	if !services.GatewayRoutingEnabled(h.d.Store) || h.d.Gateway == nil {
		httpx.SendJSONError(w, "Gateway routing is disabled; enable gateway or both mode first.", http.StatusConflict)
		return
	}
	userID := reqctx.ByonCallerID(r)
	if userID == "" {
		httpx.SendJSONError(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	// A link kit is the route-only product. See entitlement_gate.go for why the
	// cap below cannot carry this on its own.
	if !guard.RequireEntitlement(r, w, guard.Entitlement{Store: h.d.Store, Flags: h.d.FeatureFlags, StoreEnabled: h.d.StoreEnabled, Storefront: storeclient.Client{URL: h.d.StoreURL, SharedKey: h.d.StoreSharedKey}}, userID, services.EntitlementRouteOnly) {
		return
	}
	// Enforce the tenant's link cap. nil is no cap; 0 is a real cap that nothing
	// gets past, which is what an account holding no route-only product has.
	lim, lerr := services.EffectiveLimits(h.d.Store, userID)
	if lerr != nil {
		httpx.SendJSONError(w, "Failed to resolve limits", http.StatusInternalServerError)
		return
	}
	if lim.MaxLinks != nil {
		used, cerr := h.d.Store.CountLinkKitsByOwner(userID)
		if cerr != nil {
			httpx.SendJSONError(w, "Failed to count links", http.StatusInternalServerError)
			return
		}
		if services.AtOrOver(lim.MaxLinks, int64(used)) {
			httpx.SendJSONError(w, linkLimitMessage(*lim.MaxLinks), http.StatusForbidden)
			return
		}
	}
	var req struct {
		Name   string `json:"name"`
		Region string `json:"region"`
	}
	json.NewDecoder(r.Body).Decode(&req)
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = "Route-only link"
	}
	// A kit's region is the one its customer's addresses will live in, so it
	// must name a region that has an edge up right now. Empty keeps today's
	// behaviour: no region, the platform default.
	region := strings.ToLower(strings.TrimSpace(req.Region))
	if region != "" && !h.regionIsOnline(r.Context(), region) {
		httpx.SendJSONError(w, "Unknown region "+region, http.StatusBadRequest)
		return
	}

	nodeID, err := generateLinkIdentity()
	if err != nil {
		httpx.SendJSONError(w, "Failed to generate link identity", http.StatusInternalServerError)
		return
	}
	plaintext, err := services.GeneratePlaintextKey()
	if err != nil {
		httpx.SendJSONError(w, "Failed to generate key", http.StatusInternalServerError)
		return
	}
	// The policy columns are warp's and mean nothing for a kit key, which never
	// enrolls; they are filled because the table requires them.
	kit := store.WarpAPIKey{
		Name:      name,
		KeyHash:   services.HashAPIKey(plaintext),
		Policy:    "general",
		MaxConns:  1,
		OnNewConn: "kill_old",
		NodeID:    nodeID,
		OwnerID:   userID,
		Region:    region,
	}
	if lim.MaxLinks != nil {
		// The count above is the friendly answer; this is the one that holds
		// when two mints race.
		created, err := h.d.Store.CreateLinkKitUnderCap(kit, *lim.MaxLinks)
		if err != nil {
			httpx.SendJSONError(w, "Failed to create link kit", http.StatusInternalServerError)
			return
		}
		if !created {
			httpx.SendJSONError(w, linkLimitMessage(*lim.MaxLinks), http.StatusForbidden)
			return
		}
	} else if _, err := h.d.Store.CreateWarpAPIKey(kit); err != nil {
		httpx.SendJSONError(w, "Failed to create link kit", http.StatusInternalServerError)
		return
	}
	// A managed-gateway customer's beam tickets may name the new kit.
	publishBeamIssuers(r.Context(), h.d, userID)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":  true,
		"link_key": plaintext,
		"link_id":  nodeID,
		"note":     "Shown once. Paste it as LINK_KEY into the route-only .env.",
	})
}

// regionIsOnline reports whether an online edge advertises region (compared
// lowercase, as kits store it).
func (h *WarpHandler) regionIsOnline(ctx context.Context, region string) bool {
	if h.d.Redis == nil {
		return false
	}
	for _, e := range services.GetEdgesFromRedis(ctx, h.d.Redis) {
		if e.Status == "online" && strings.EqualFold(e.Region, region) {
			return true
		}
	}
	return false
}

// LinkBoot POST /api/warp/link-boot - a Link presents its key and receives its
// tunnel token. A route-only kit's key gets that token alone (mode "core"): the
// link then talks to Core's /api/warp/link/* endpoints and holds no Redis
// login. A node key (a BYON machine's or an External node's) gets the Link of
// the node it is bound to, with that node's scoped Redis credential
// (nodeLinkBoot). WarpAPIKeyMiddleware has already rejected an unknown or
// revoked key. The response is never logged.
func (h *WarpHandler) LinkBoot(w http.ResponseWriter, r *http.Request) {
	key, ok := r.Context().Value(warpKeyCtx).(store.WarpAPIKey)
	if !ok {
		httpx.SendJSONError(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	// A node's warp key must never get a ROUTE-ONLY answer: that would give the
	// machine a second tunnel identity beside its node's. It gets its node's own
	// Link instead.
	//
	// Owned or not. An owner-less node- key is an admin's External node key
	// (MintExternalNodeKey); admin keys cannot carry the prefix any other way
	// (MintAPIKey refuses it). Whether it may boot anything is decided by the
	// node it is bound to, in nodeLinkBoot: only an owner-less node answers it.
	nodeKey := strings.HasPrefix(key.NodeID, "node-")
	// A route-only kit always has an owner too; an owner-less link- key is not a
	// kit, and answering it would hand out whichever link that id names.
	linkKey := strings.HasPrefix(key.NodeID, "link-") && key.OwnerID != ""
	if !nodeKey && !linkKey {
		httpx.SendJSONError(w, "Not a route-only link key", http.StatusForbidden)
		return
	}
	if !services.GatewayRoutingEnabled(h.d.Store) || h.d.Gateway == nil {
		httpx.SendJSONError(w, "Gateway routing is disabled", http.StatusConflict)
		return
	}
	// A HARD-suspended tenant's link (suspended past the grace) cannot boot.
	// GetUserBilling never returns sql.ErrNoRows; a missing row yields Status
	// "active". A real DB fault fails OPEN so a transient blip does not lock out
	// paying tenants on reconnect, but it must be visible: the suspension gate is
	// silently degraded for that window. Within the grace a suspended tenant still
	// boots, consistent with the soft-enforcement posture.
	//
	// Only for a key with an owner. An External node key has nobody to suspend,
	// and asking with an empty id only ever failed and logged that the gate was
	// skipped - which read like a degraded gate on every boot of a machine that
	// never had one.
	if key.OwnerID != "" {
		b, berr := h.d.Store.GetUserBilling(key.OwnerID)
		if berr != nil {
			log.Printf("link-boot: billing lookup for %s failed, suspension gate skipped: %v", key.NodeID, berr)
		} else if store.OwnerCutOff(b, h.d.SuspendGrace, services.OverLimitGrace, time.Now()) {
			httpx.SendJSONError(w, "Account suspended", http.StatusForbidden)
			return
		}
	}
	// Re-check revoked_at with a fresh read: the middleware checked it once, and a
	// revoke can land between that check and this answer.
	if fresh, ferr := h.d.Store.GetWarpAPIKeyByNodeID(key.NodeID); ferr != nil {
		log.Printf("link-boot: fresh revoke check for %s failed, proceeding: %v", key.NodeID, ferr)
	} else if fresh.RevokedAt != nil {
		httpx.SendJSONError(w, "Key revoked", http.StatusUnauthorized)
		return
	}
	if nodeKey {
		h.nodeLinkBoot(w, key)
		return
	}
	// A route-only link gets its token and nothing else: no Redis login. From
	// here it talks to Core alone (link_api.go), which is what makes revoking
	// this key the whole revocation.
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":    true,
		"mode":       "core",
		"link_id":    key.NodeID,
		"link_token": h.d.Gateway.LinkToken(key.NodeID),
	})
}

// byonLinkRedisAddr is the Redis address a kit-run BYON Link is told: warp's
// local proxy on the customer's host. 25571 is the proxy port compiled into
// gateway/warp/proxy.go, platform/node/warp_proxy.go and the panel's
// warpDeploy.ts.
//
// The name is a SENTINEL to the Link, which resolves it to the gateway of the
// Docker network it is attached to instead of asking DNS - see hostGatewayHost
// in gateway/link/cmd/standalone/hostgateway.go. Not 127.0.0.1: the kit runs
// this Link on a Docker network, where loopback is its own container.
//
// The VALUE stays what it has always been, and that is a decision rather than
// inertia. Docker's own mapping of this name is the DEFAULT bridge rather than
// the network the container is on (measured 2026-09-12: 172.17.0.1 while warp
// was listening on 172.19.0.1), and on Docker Desktop it is Windows - which is
// why the Link stopped trusting it. But changing the string here would make
// every OLDER Link fail, and fail in the worst way: one with a warm cache keeps
// serving and then dies at the next password rotation, because redisboot
// validates address, user and password as one candidate and would refuse them
// all. A sentinel only the reader has to understand costs nothing.
const byonLinkRedisAddr = "host.docker.internal:25571"

// nodeLinkBoot answers a BYON node key with the Link of the node it is bound to.
//
// Everything in the answer is what the node-managed Link on that machine already
// runs on: the same derived tunnel token and node id, so routes do not move and
// the Hub's discovered row stays the same, and the node-link Redis user Core
// provisions for that node on every handshake (EnsureNodeACL), so nothing new is
// provisioned here. The machine holding this key runs that node and can derive
// the same login from its own secret - the answer hands it nothing it did not
// already have, and CLUSTER_SECRET is only ever used to derive.
func (h *WarpHandler) nodeLinkBoot(w http.ResponseWriter, key store.WarpAPIKey) {
	// 409, not a refusal: in a fresh kit the Link starts beside the node and asks
	// before the node has enrolled, so "not yet" is the normal first answer and
	// the Link waits it out. The other way here is an existing node redeployed
	// with the new kit whose key was never bound in the panel - its Link also
	// waits forever, so the message has to name both causes.
	if key.BoundNodeID == 0 {
		httpx.SendJSONError(w, "This key is not bound to an enrolled node yet: a new node is still enrolling, or an existing node's key must be bound to it in the panel (Update this machine). The Link retries until it has.", http.StatusConflict)
		return
	}
	node, err := h.d.Store.GetNodeByID(key.BoundNodeID)
	if err != nil {
		log.Printf("link-boot: node %d bound to key %s could not be loaded: %v", key.BoundNodeID, key.NodeID, err)
		httpx.SendJSONError(w, "Failed to load the node", http.StatusInternalServerError)
		return
	}
	// The binding was owner-checked when it was made. Asked again on every boot
	// because a node row's owner can change afterwards, and a key must never hand
	// out the Link of a machine its owner no longer holds.
	//
	// Two shapes pass: key and node owned by the same user, or both unowned (an
	// External node and the key minted with its platform token). A tenant's key
	// on a node that became unowned is refused, and so is an owner-less key on a
	// node that became someone's: either way the key would hand out the Link of
	// a machine that is no longer what it was minted for.
	nodeOwner := ""
	if node.OwnerID != nil {
		nodeOwner = *node.OwnerID
	}
	if nodeOwner != key.OwnerID {
		log.Printf("link-boot: key %s is bound to node %d, which its owner does not own; refused", key.NodeID, node.ID)
		httpx.SendJSONError(w, "This key does not belong to that machine's owner", http.StatusForbidden)
		return
	}
	secret, ok, err := redisacl.LoadNodeSecret(h.d.Store, h.d.ClusterSecret, node.ID)
	if err != nil {
		log.Printf("link-boot: loading the secret of node %d for key %s failed: %v", node.ID, key.NodeID, err)
		httpx.SendJSONError(w, "Failed to load the node's credentials", http.StatusInternalServerError)
		return
	}
	// No secret has two causes as well: a new node still enrolling, and a node
	// whose pairing was reset and that has not been let back in. The Link waits
	// out both, so the message names both.
	if !ok {
		httpx.SendJSONError(w, "This key's node has not finished pairing: a new node is still enrolling, or its pairing was reset and it must be admitted again in the panel. The Link retries until it has.", http.StatusConflict)
		return
	}
	log.Printf("link-boot: node key %s booted the Link of node %d", key.NodeID, node.ID)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":              true,
		"link_token":           h.d.Gateway.LinkToken(node.Token),
		"node_id":              node.Token,
		"link_discovery_proof": h.d.Gateway.DiscoveryProof(node.Token),
		"redis_user":           redisacl.LinkUsername(node.Token),
		"redis_pass":           redisacl.LinkPassword(secret, node.Token),
		"redis_db":             h.d.Redis.Options().DB,
		"redis_addr":           byonLinkRedisAddr,
	})
}

// ListLinkKits (tenant) returns the caller's route-only link kits (metadata only,
// no secrets). The link token is re-derivable from link_id, so it is re-revealed
// via the kit's reveal flow, not listed here.
func (h *WarpHandler) ListLinkKits(w http.ResponseWriter, r *http.Request) {
	if !access.RouteOnlyActive(h.d.FeatureFlags, r) {
		httpx.SendJSONError(w, "Route-only is not enabled", http.StatusForbidden)
		return
	}
	userID := reqctx.ByonCallerID(r)
	if userID == "" {
		httpx.SendJSONError(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	keys, err := h.d.Store.ListWarpAPIKeysByOwner(userID)
	if err != nil {
		httpx.SendJSONError(w, "Failed to load link kits", http.StatusInternalServerError)
		return
	}
	type linkKit struct {
		ID        int    `json:"id"`
		Name      string `json:"name"`
		LinkID    string `json:"link_id"`
		CreatedAt string `json:"created_at"`
		// Online is whether this kit's Link is keeping its liveness key alive
		// right now. Absent means Core could not ask (no Redis, a failed read),
		// which the panel must show as "no answer" rather than as not connected:
		// a wrong "not connected" sends a customer to debug a machine that is
		// fine. Until this existed the row rendered a green shield either way.
		Online *bool `json:"online,omitempty"`
		// Region is where the kit was pinned at mint ("" = unset). Caps is what
		// its Link announced (client-addr, voice, ...), [] while offline: the
		// provider API's clients decide moves and proxy protocol from it.
		Region string   `json:"region"`
		Caps   []string `json:"caps"`
		// RetireAt is when a retiring kit is revoked (RFC 3339); absent for a
		// kit that is not retiring.
		RetireAt string `json:"retire_at,omitempty"`
	}
	// warp_api_keys also holds this tenant's BYON node keys. They are a different
	// product with a different cap, so listing them here would show a node as a
	// route-only location and let it be revoked through the wrong door.
	out := make([]linkKit, 0, len(keys))
	retiring := 0
	for _, k := range keys {
		if !strings.HasPrefix(k.NodeID, "link-") {
			continue
		}
		kit := linkKit{ID: k.ID, Name: k.Name, LinkID: k.NodeID, CreatedAt: k.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
			Region: k.Region, Caps: []string{}}
		if k.RetireAt != nil {
			kit.RetireAt = k.RetireAt.UTC().Format(time.RFC3339)
			retiring++
		}
		out = append(out, kit)
	}
	// One round trip for every kit on the page: the token a route-only Link runs
	// with is the one LinkBoot derives from the kit's id, so Core can ask about
	// it without the Link having told anyone anything.
	if h.d.Gateway != nil {
		tokens := make([]string, 0, len(out))
		for _, k := range out {
			tokens = append(tokens, h.d.Gateway.LinkToken(k.LinkID))
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		online, caps := services.LinkPresence(ctx, h.d.Redis, tokens)
		cancel()
		for i := range out {
			tok := h.d.Gateway.LinkToken(out[i].LinkID)
			if v, ok := online[tok]; ok {
				out[i].Online = &v
				// An offline kit, or one that announced nothing, keeps [].
				if c := caps[tok]; v && c != nil {
					out[i].Caps = c
				}
			}
		}
	}

	// Surface the effective link cap + current link-kit count so the panel can show
	// "X of Y links used". used counts live kits only, the number the cap is
	// checked against; retiring is the kits on their way out beside it.
	lim, _ := services.EffectiveLimits(h.d.Store, userID)
	used, _ := h.d.Store.CountLinkKitsByOwner(userID)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "kits": out, "used": used, "retiring": retiring, "limit": lim.MaxLinks})
}

// RevokeLinkKit DELETE /api/warp/link-kits/{linkID} - owner or admin. Tears the
// route-only link down end to end: marks the key revoked so it can never boot or
// heartbeat again, deletes its tunnel key so the edge closes the tunnel within
// 30s, and removes its Core-owned routes. The durable revoke comes first so a
// partial failure cannot undo itself; the heartbeat re-checks after its own
// write, so a beat racing the revoke cannot bring the tunnel key back.
func (h *WarpHandler) RevokeLinkKit(w http.ResponseWriter, r *http.Request) {
	userID, _ := r.Context().Value("userID").(string)
	isAdmin, _ := r.Context().Value("isAdmin").(bool)
	if userID == "" {
		httpx.SendJSONError(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	linkID := mux.Vars(r)["linkID"]
	if !strings.HasPrefix(linkID, "link-") {
		httpx.SendJSONError(w, "Invalid link id", http.StatusBadRequest)
		return
	}
	key, ok := h.warpKeyOrFail(w, linkID, "Link not found")
	if !ok {
		return
	}
	if key.OwnerID != userID && (!isAdmin || access.KitOwnedByOther(h.d.FeatureFlags, key.OwnerID, userID)) {
		httpx.SendJSONError(w, "Link not found", http.StatusNotFound)
		return
	}

	if err := h.revokeKit(r.Context(), key); err != nil {
		httpx.SendJSONError(w, "Failed to revoke link", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true})
}

// warpKeyOrFail loads the key behind id, answering 404 only for a key that
// does not exist. Any other error is a 500: a customer Core reads 404 as
// "already revoked" and forgets a kit that stays live here.
func (h *WarpHandler) warpKeyOrFail(w http.ResponseWriter, id, notFound string) (*store.WarpAPIKey, bool) {
	key, err := h.d.Store.GetWarpAPIKeyByNodeID(id)
	if errors.Is(err, sql.ErrNoRows) {
		httpx.SendJSONError(w, notFound, http.StatusNotFound)
		return nil, false
	}
	if err != nil {
		log.Printf("warp key %s: lookup: %v", id, err)
		httpx.SendJSONError(w, "Could not load the key. Try again.", http.StatusInternalServerError)
		return nil, false
	}
	return key, true
}

// RevokeRetiredKit is the owner's kit revoke for the retirement tick
// (services.StartKitRetirement): the same revokeKit, so routes, Redis keys,
// peers and beam issuers go exactly as they do on DELETE.
func (h *WarpHandler) RevokeRetiredKit(ctx context.Context, ownerID, linkID string) error {
	key, err := h.d.Store.GetWarpAPIKeyByNodeID(linkID)
	if err != nil {
		return fmt.Errorf("load kit: %w", err)
	}
	if key.OwnerID != ownerID {
		return fmt.Errorf("kit %s changed owner", linkID)
	}
	return h.revokeKit(ctx, key)
}

// revokeKit tears one route-only link kit down end to end.
func (h *WarpHandler) revokeKit(parent context.Context, key *store.WarpAPIKey) error {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()

	// Durable-first revoke, ACL dropped before the tunnel key, routes cleaned up
	// last - shared with the admin force-suspend path (billing_lifecycle.go
	// SuspendNow) so the ordering has one source of truth. See its doc comment.
	removed, rerr := services.RevokeLinkKitTeardown(ctx, h.d.Store, h.d.Gateway, h.d.Redis, key.NodeID, key.OwnerID)
	h.links.dropKeyID(key.ID)
	if rerr != nil {
		log.Printf("revoke link %s: %v", key.NodeID, rerr)
		return rerr
	}
	// A kit key cannot enroll any more, but a kit from the warp era may still be
	// a peer; revoking it must take that away too.
	peers := 0
	if h.svc != nil {
		peers = h.svc.DisconnectKeyPeers(ctx, key.ID)
	}
	log.Printf("revoke link %s: revoked, %d route(s) removed, %d peer(s) disconnected", key.NodeID, removed, peers)
	// The kit leaves the owner's beam issuer records (its beam:ext key went
	// with the teardown).
	publishBeamIssuers(parent, h.d, key.OwnerID)
	return nil
}

// rollWarpKeySecret replaces the secret of one live warp key in place, after
// checking the caller owns it, and returns the new plaintext.
//
// Shared by the node-key and link-kit roll endpoints because the two differ only
// in their id prefix and their wording. Both are the SAME operation on the same
// table, and writing it twice is how the two drift.
//
// It deliberately does NOT disconnect the peer or delete a tunnel key, which is
// what makes this different from revoke. For a node key a roll is "the machine
// keeps running, and the old secret stops opening anything new once
// store.WarpKeyRollGrace has passed": the customer edits one line and redeploys
// within that hour, and the key's kill_old policy replaces the old tunnel at
// that moment. A route-only link uses its key on every heartbeat, so there the
// old one stops working when the grace ends: the link shows offline until it is
// redeployed, and its tunnels stay up until the token Core last marked valid
// expires (24 hours). Revoke is the immediate-cutoff path and already exists
// beside it - a leaked key wants that one, not this.
func (h *WarpHandler) rollWarpKeySecret(w http.ResponseWriter, r *http.Request, id, prefix, notFound string) (string, bool) {
	userID, _ := r.Context().Value("userID").(string)
	isAdmin, _ := r.Context().Value("isAdmin").(bool)
	if userID == "" {
		httpx.SendJSONError(w, "Unauthorized", http.StatusUnauthorized)
		return "", false
	}
	// Same reason RevokeLinkKit and RevokeNodeWarpKey check it: the two kinds of
	// key must not be reachable through each other's endpoint.
	if !strings.HasPrefix(id, prefix) {
		httpx.SendJSONError(w, "Invalid id", http.StatusBadRequest)
		return "", false
	}
	key, ok := h.warpKeyOrFail(w, id, notFound)
	if !ok {
		return "", false
	}
	// Same message for "not yours" as for "does not exist", so a reply cannot
	// confirm that an id belongs to someone. An admin is no exception for a
	// customer's key: a roll hands back the new plaintext, which boots warp or
	// link AS the customer's machine. Abuse goes through suspension instead.
	//
	// Nor for an owner-less key, which is an External node's. These endpoints
	// carry no capability, so "any admin" would be the whole gate, and a rolled
	// External node key boots that machine's Link. The admin way to act on one
	// is RevokeAPIKey / DeleteAPIKey under /api/admin/warp/keys.
	if key.OwnerID == "" || (key.OwnerID != userID && (!isAdmin || access.KitOwnedByOther(h.d.FeatureFlags, key.OwnerID, userID))) {
		httpx.SendJSONError(w, notFound, http.StatusNotFound)
		return "", false
	}
	// A revoked key is not rollable: rolling it would quietly bring a revoked
	// identity back to life under a new secret.
	if key.RevokedAt != nil {
		httpx.SendJSONError(w, notFound, http.StatusNotFound)
		return "", false
	}
	if key.RetireAt != nil {
		httpx.SendJSONErrorCode(w, kitRetiringMessage, "kit_retiring", http.StatusConflict)
		return "", false
	}
	plaintext, err := services.GeneratePlaintextKey()
	if err != nil {
		httpx.SendJSONError(w, "Failed to generate key", http.StatusInternalServerError)
		return "", false
	}
	if err := h.d.Store.RollWarpAPIKeyHash(id, services.HashAPIKey(plaintext)); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			// A retire that won the race leaves no rollable row either.
			if fresh, ferr := h.d.Store.GetWarpAPIKeyByNodeID(id); ferr == nil && fresh.RevokedAt == nil && fresh.RetireAt != nil {
				httpx.SendJSONErrorCode(w, kitRetiringMessage, "kit_retiring", http.StatusConflict)
				return "", false
			}
			httpx.SendJSONError(w, notFound, http.StatusNotFound)
			return "", false
		}
		httpx.SendJSONError(w, "Failed to roll the key", http.StatusInternalServerError)
		return "", false
	}
	h.links.dropKeyID(key.ID)
	log.Printf("rolled warp key %s (owner %s); identity and peer left in place", id, key.OwnerID)
	return plaintext, true
}

// RollNodeWarpKey POST /api/warp/node-keys/{nodeID}/roll - owner or admin.
// New secret, same machine: node_id and the location name do not move, so the
// tenant's servers keep resolving to the same node row.
func (h *WarpHandler) RollNodeWarpKey(w http.ResponseWriter, r *http.Request) {
	if !access.ByonActive(h.d.FeatureFlags, r) {
		httpx.SendJSONError(w, "BYON is not enabled", http.StatusForbidden)
		return
	}
	nodeID := mux.Vars(r)["nodeID"]
	plaintext, ok := h.rollWarpKeySecret(w, r, nodeID, "node-", "Node key not found")
	if !ok {
		return
	}
	// The customer is told to leave the link alone only when their node says it
	// will move the link itself; otherwise the old advice, redeploy both.
	swaps := false
	if key, err := h.d.Store.GetWarpAPIKeyByNodeID(nodeID); err == nil && key.BoundNodeID != 0 {
		if node, err := h.d.Store.GetNodeByID(key.BoundNodeID); err == nil && node != nil {
			swaps = services.NodeSwapsLinkKey(r.Context(), h.d.Redis, node.Token)
		}
	}
	note := "Shown once. Replace API_KEY in the warp service AND LINK_BOOT_KEY in the link service, then redeploy both. The old key keeps working for one hour."
	if swaps {
		note = "Shown once. Replace API_KEY in the warp service AND LINK_BOOT_KEY in the link service, then run `docker compose up -d --no-deps warp node`: the node moves the link onto the new key without disconnecting anyone. The old key keeps working for one hour."
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":    true,
		"warp_key":   plaintext,
		"node_id":    nodeID,
		"link_swaps": swaps,
		"note":       note,
	})
}

// RollLinkKit POST /api/warp/link-kits/{linkID}/roll - owner or admin. The
// route-only twin of RollNodeWarpKey; the link trades this key for its own
// tunnel token at boot, so redeploying is what picks it up.
func (h *WarpHandler) RollLinkKit(w http.ResponseWriter, r *http.Request) {
	linkID := mux.Vars(r)["linkID"]
	plaintext, ok := h.rollWarpKeySecret(w, r, linkID, "link-", "Link not found")
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":  true,
		"link_key": plaintext,
		"link_id":  linkID,
		"note":     "Shown once. Replace LINK_KEY and redeploy within the hour the old key keeps working. After that, until you do, the running link is offline in the panel, and its tunnel expires within 24 hours - then players cannot connect.",
	})
}

// ListRegions returns the full warp registry (regions + leaders + liveness +
// peer counts) for the admin panel.
func (h *WarpHandler) ListRegions(w http.ResponseWriter, r *http.Request) {
	regions, err := h.svc.RegionsOverview(r.Context())
	if err != nil {
		httpx.SendJSONError(w, "Failed to load regions", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "regions": regions})
}

// UpsertRegion (admin) creates or updates a region's subnet + enabled flag.
func (h *WarpHandler) UpsertRegion(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Region  string `json:"region"`
		Subnet  string `json:"subnet"`
		Enabled bool   `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Region == "" || req.Subnet == "" {
		httpx.SendJSONError(w, "region and subnet are required", http.StatusBadRequest)
		return
	}
	if _, _, err := net.ParseCIDR(req.Subnet); err != nil {
		httpx.SendJSONError(w, "subnet must be a CIDR (e.g. 10.99.1.0/24)", http.StatusBadRequest)
		return
	}
	if err := h.d.Store.UpsertWarpRegion(req.Region, req.Subnet, req.Enabled); err != nil {
		httpx.SendJSONError(w, "Failed to save region", http.StatusInternalServerError)
		return
	}
	// Mirror to Redis for the warp leader's boot resolve. Best-effort: the DB write
	// above is the source of truth, and the boot backfill self-heals a missed write.
	if err := services.PublishRegionSubnet(r.Context(), h.d.Redis, req.Region, req.Subnet); err != nil {
		log.Printf("warp region subnet mirror failed for %s: %v", req.Region, err)
	}
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true})
}

// DeleteRegion (admin) removes a region (cascades its leaders). Refused while
// peers are still enrolled in it.
//
// The refusal is not tidiness, it is the only exit that exists. warp_leaders has
// an ON DELETE CASCADE to warp_regions, so deleting the region takes every leader
// row with it - while warp_peers.region is a plain TEXT column with no foreign
// key, so the peer rows SURVIVE, pointing at a region that is gone.
//
// From that moment nothing can remove those tunnels. Every leader command goes
// through pushToRegion, which enumerates ListWarpLeaders and matches on region;
// with no leader rows left it matches nothing and silently sends nothing. So
// DisconnectKeyPeers, revoke, delete-key and the suspension cutoff all report
// success and push no command, while the leader PROCESSES keep running with their
// full WireGuard peer set. The only way back is re-creating the region under the
// identical id.
//
// This is the same hazard DeleteAPIKey spells out ("the peers MUST be pushed out
// to the leaders first ... leaving a live WireGuard peer on every leader and no
// record that would ever remove it"), reached from the other direction, and the
// same guard the platform-regions sibling applies (handlers/regions.go refuses to
// delete a region that still has servers or nodes).
//
// Fails CLOSED on a count error, for the reason regions.go states: discarding it
// would let a database fault read as "empty" and delete the region anyway.
func (h *WarpHandler) DeleteRegion(w http.ResponseWriter, r *http.Request) {
	region := mux.Vars(r)["region"]
	peers, err := h.d.Store.ListWarpPeersByRegion(region)
	if err != nil {
		httpx.SendJSONError(w, "Could not verify the region is empty", http.StatusInternalServerError)
		return
	}
	if len(peers) > 0 {
		httpx.SendJSONError(w, fmt.Sprintf(
			"Region still has %d enrolled peer(s). Revoke or delete their enrollment keys first - deleting the region removes its leaders, and Core can no longer reach a leader it has no row for, so those tunnels would stay up with nothing able to remove them.",
			len(peers)), http.StatusConflict)
		return
	}
	// A region whose leaders are still announcing is re-created by the
	// self-registrar within a minute, together with every leader row this
	// delete cascades away. The row coming back is not the problem; a delete
	// that reports success and then quietly undoes itself is.
	if leader, lerr := h.announcingLeaderIn(r.Context(), region); lerr != nil {
		httpx.SendJSONError(w, "Could not check whether the region's leaders are still running", http.StatusServiceUnavailable)
		return
	} else if leader != "" {
		httpx.SendJSONError(w, fmt.Sprintf(
			"Leader %q in this region is still running and registers itself, so the region would be re-created within a minute. Stop that warp leader first, or disable the region instead.",
			leader), http.StatusConflict)
		return
	}
	removed, err := h.d.Store.DeleteWarpRegion(region)
	if err != nil {
		httpx.SendJSONError(w, "Failed to delete region", http.StatusInternalServerError)
		return
	}
	if !removed {
		httpx.SendJSONError(w, "Region not found", http.StatusNotFound)
		return
	}
	log.Printf("warp: deleted region %s (no enrolled peers)", region)
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true})
}

// announcingLeaderIn returns the id of one leader of the region that is still
// refreshing its liveness key, or "" when none is. An error means Redis could
// not answer, which is not the same as "none" and must not be read as one.
func (h *WarpHandler) announcingLeaderIn(ctx context.Context, region string) (string, error) {
	leaders, err := h.d.Store.ListWarpLeadersByRegion(region)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for _, l := range leaders {
		alive, aerr := services.LeaderAnnouncing(ctx, h.d.Redis, l.LeaderID)
		if aerr != nil {
			return "", aerr
		}
		if alive {
			return l.LeaderID, nil
		}
	}
	return "", nil
}

// UpsertLeader (admin) creates or updates a leader endpoint within a region.
func (h *WarpHandler) UpsertLeader(w http.ResponseWriter, r *http.Request) {
	var req struct {
		LeaderID string `json:"leaderId"`
		Region   string `json:"region"`
		Endpoint string `json:"endpoint"`
		Enabled  bool   `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.LeaderID == "" || req.Region == "" || req.Endpoint == "" {
		httpx.SendJSONError(w, "leaderId, region and endpoint are required", http.StatusBadRequest)
		return
	}
	// Only on a real flip: a resync resets the tunnels the leader holds.
	toggled := false
	leaders, err := h.d.Store.ListWarpLeaders()
	if err != nil {
		httpx.SendJSONError(w, "Failed to read the leaders. Try again.", http.StatusInternalServerError)
		return
	}
	for _, l := range leaders {
		if l.LeaderID == req.LeaderID {
			toggled = l.Enabled != req.Enabled
		}
	}
	if err := h.d.Store.UpsertWarpLeader(req.LeaderID, req.Region, req.Endpoint, req.Enabled); err != nil {
		httpx.SendJSONError(w, "Failed to save leader (does the region exist?)", http.StatusInternalServerError)
		return
	}
	if toggled && h.svc != nil {
		// The process never learns of the switch and keeps the peers it has.
		if err := h.svc.RequestResync(r.Context(), req.LeaderID); err != nil {
			log.Printf("warp: leader %s saved, but its resync was not requested: %v", req.LeaderID, err)
		}
	}
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true})
}

// DeleteLeader (admin) removes a leader endpoint.
func (h *WarpHandler) DeleteLeader(w http.ResponseWriter, r *http.Request) {
	leaderID := mux.Vars(r)["leaderId"]
	// A leader that is still announcing registers itself again within a minute,
	// enabled, so this delete would report success and revert on its own. The
	// panel even promised the endpoint "has to be re-entered by hand". Measured
	// on production: deleted at T+0, gone at T+15s, back at T+30s.
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	alive, aerr := services.LeaderAnnouncing(ctx, h.d.Redis, leaderID)
	if aerr != nil {
		httpx.SendJSONError(w, "Could not check whether this leader is still running", http.StatusServiceUnavailable)
		return
	}
	if alive {
		httpx.SendJSONError(w, "This leader is still running and registers itself, so it would come back within a minute. Stop the warp leader first, or disable it instead - a disabled leader stays disabled.", http.StatusConflict)
		return
	}
	removed, err := h.d.Store.DeleteWarpLeader(leaderID)
	if err != nil {
		httpx.SendJSONError(w, "Failed to delete leader", http.StatusInternalServerError)
		return
	}
	if !removed {
		httpx.SendJSONError(w, "Leader not found", http.StatusNotFound)
		return
	}
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true})
}

// MintNodeWarpKey POST /api/warp/node-keys - tenant self-service. Mints the warp
// enrollment key a BYON machine needs to join the overlay before it can enroll as
// a node.
//
// This is the sibling of MintLinkKit and deliberately mirrors it: same BYON gate,
// same gateway-routing gate, same owner scoping, same shown-once secret. Two
// things differ, and both matter:
//
//   - The identity carries the "node-" prefix, not "link-". LinkBoot answers a
//     node key with the BYON Link of the machine it is bound to, never with a
//     route-only kit's token; and CountLinkKitsByOwner counts only "link-%", so
//     this never eats the tenant's route-only allowance.
//   - It is capped on max_nodes, counting EXISTING nodes plus unredeemed keys. A
//     minted key is a node that has not connected yet, so capping on connected
//     nodes alone would let a one-node plan mint keys without limit.
//
// It exists because a BYON machine needs BOTH a warp key (to reach the overlay)
// and a node enroll token (to become a node), and only the second was
// self-service - so the deploy snippet handed the tenant a placeholder and left
// the operator to pass the other secret by hand, per customer.
func (h *WarpHandler) MintNodeWarpKey(w http.ResponseWriter, r *http.Request) {
	if !access.ByonActive(h.d.FeatureFlags, r) {
		httpx.SendJSONError(w, "BYON is not enabled", http.StatusForbidden)
		return
	}
	// The overlay only exists in gateway/both routing mode; matches Enroll.
	if !services.GatewayRoutingEnabled(h.d.Store) || h.d.Gateway == nil {
		httpx.SendJSONError(w, "Gateway routing is disabled; enable gateway or both mode first.", http.StatusConflict)
		return
	}
	userID := reqctx.ByonCallerID(r)
	if userID == "" {
		httpx.SendJSONError(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	// A warp key attaches a machine of their own, which is the BYON product.
	if !guard.RequireEntitlement(r, w, guard.Entitlement{Store: h.d.Store, Flags: h.d.FeatureFlags, StoreEnabled: h.d.StoreEnabled, Storefront: storeclient.Client{URL: h.d.StoreURL, SharedKey: h.d.StoreSharedKey}}, userID, services.EntitlementByon) {
		return
	}

	lim, lerr := services.EffectiveLimits(h.d.Store, userID)
	if lerr != nil {
		httpx.SendJSONError(w, "Failed to resolve limits", http.StatusInternalServerError)
		return
	}
	if lim.MaxNodes != nil {
		// Both kinds of pending identity, not just this endpoint's own keys: an
		// enroll token is the OTHER half of the machine an unredeemed key
		// belongs to, and counting one but not the other let the two mint gates
		// hand out more slots between them than the cap allows. Asked as "what
		// would they hold after this", so the second half of a machine already
		// counted is not refused. See services.NodeSlots.
		slots, serr := services.CountNodeSlots(h.d.Store, userID)
		if serr != nil {
			httpx.SendJSONError(w, "Failed to count nodes", http.StatusInternalServerError)
			return
		}
		if services.Exceeds(lim.MaxNodes, slots.UsedWithWarpKey()) {
			httpx.SendJSONError(w, fmt.Sprintf("Node limit reached (%d). Remove a machine, or revoke an unused key or enroll token, before adding another.", *lim.MaxNodes), http.StatusForbidden)
			return
		}
	}

	var req struct {
		Name string `json:"name"`
	}
	json.NewDecoder(r.Body).Decode(&req)
	// Required, and to a fixed shape. It used to fall back to "BYON node" for
	// everyone who left it blank, which made a list of machines unreadable the
	// moment there was more than one - and the name becomes the node's name
	// when its enroll token is redeemed.
	name := strings.TrimSpace(req.Name)
	if !validate.IsLocationName(name) {
		httpx.SendJSONError(w, "Name this location: 4 to 20 characters, letters, digits and hyphens, not starting or ending with a hyphen.", http.StatusBadRequest)
		return
	}

	nodeID, err := generateNodeWarpIdentity()
	if err != nil {
		httpx.SendJSONError(w, "Failed to generate node identity", http.StatusInternalServerError)
		return
	}
	plaintext, err := services.GeneratePlaintextKey()
	if err != nil {
		httpx.SendJSONError(w, "Failed to generate key", http.StatusInternalServerError)
		return
	}
	// One customer machine, one warp peer; kill_old so a restart re-enrolls
	// cleanly instead of hitting the connection limit. Same as a link kit.
	if _, err := h.d.Store.CreateWarpAPIKey(store.WarpAPIKey{
		Name:      name,
		KeyHash:   services.HashAPIKey(plaintext),
		Policy:    "general",
		MaxConns:  1,
		OnNewConn: "kill_old",
		NodeID:    nodeID,
		OwnerID:   userID,
	}); err != nil {
		httpx.SendJSONError(w, "Failed to create the node key", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":  true,
		"warp_key": plaintext,
		"node_id":  nodeID,
		"note":     "Shown once. Paste it as API_KEY in the node's warp service.",
	})
}

// ListNodeWarpKeys GET /api/warp/node-keys - the caller's own BYON node keys,
// metadata only (the secret is stored as a hash and is gone after minting).
func (h *WarpHandler) ListNodeWarpKeys(w http.ResponseWriter, r *http.Request) {
	if !access.ByonActive(h.d.FeatureFlags, r) {
		httpx.SendJSONError(w, "BYON is not enabled", http.StatusForbidden)
		return
	}
	userID := reqctx.ByonCallerID(r)
	if userID == "" {
		httpx.SendJSONError(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	keys, err := h.d.Store.ListWarpAPIKeysByOwner(userID)
	if err != nil {
		httpx.SendJSONError(w, "Failed to load node keys", http.StatusInternalServerError)
		return
	}
	type nodeKey struct {
		ID        int    `json:"id"`
		Name      string `json:"name"`
		NodeID    string `json:"node_id"`
		CreatedAt string `json:"created_at"`
		// The machine the key belongs to; absent until it is bound.
		BoundNodeID int `json:"bound_node_id,omitempty"`
	}
	out := make([]nodeKey, 0, len(keys))
	for _, k := range keys {
		if !strings.HasPrefix(k.NodeID, "node-") {
			continue
		}
		out = append(out, nodeKey{ID: k.ID, Name: k.Name, NodeID: k.NodeID, CreatedAt: k.CreatedAt.Format("2006-01-02T15:04:05Z07:00"), BoundNodeID: k.BoundNodeID})
	}
	lim, _ := services.EffectiveLimits(h.d.Store, userID)
	// Through the same counter the mint gates use, or the panel shows a number
	// the endpoint does not enforce and the cap looks arbitrary the moment it is
	// hit. It did: this counted nodes plus every unrevoked key in the list -
	// which includes keys already redeemed by a machine that is now a node, and
	// omits pending enroll tokens entirely.
	used, _ := services.NodeSlotsUsed(h.d.Store, userID)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true, "keys": out,
		"used": used, "limit": lim.MaxNodes,
	})
}

// BindNodeWarpKey POST /api/warp/node-keys/{nodeID}/bind - owner only. Ties one
// of the caller's BYON node keys to one of the caller's machines, for a machine
// that enrolled before keys were bound at enrol. Once bound, link-boot answers
// the key with that node's Link, so the machine's kit can run the Link beside
// the node instead of inside it. Binding changes nothing on the machine until it
// is redeployed with that kit.
//
// Owner-checked on BOTH ends, admins included: a key and a machine of two
// different owners must never be joined. Owner-less keys and machines are not
// this endpoint's: an External node's key is bound once, at its enrolment, by
// the platform token minted with it (store.BindWarpKeyFromEnrollToken).
func (h *WarpHandler) BindNodeWarpKey(w http.ResponseWriter, r *http.Request) {
	if !access.ByonActive(h.d.FeatureFlags, r) {
		httpx.SendJSONError(w, "BYON is not enabled", http.StatusForbidden)
		return
	}
	userID := reqctx.ByonCallerID(r)
	if userID == "" {
		httpx.SendJSONError(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	var req struct {
		Node int `json:"node"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Node <= 0 {
		httpx.SendJSONError(w, "Choose the machine this key belongs to", http.StatusBadRequest)
		return
	}
	key, status, msg := access.OwnNodeKey(h.d.Store, mux.Vars(r)["nodeID"], userID)
	if key == nil {
		httpx.SendJSONError(w, msg, status)
		return
	}
	// Same answer for "not yours" as for "does not exist", as for the key.
	node, err := h.d.Store.GetNodeByID(req.Node)
	if err != nil || node.OwnerID == nil || *node.OwnerID != userID {
		httpx.SendJSONError(w, "Machine not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if key.BoundNodeID == node.ID {
		// Already the answer; a second click is not an error.
		json.NewEncoder(w).Encode(map[string]interface{}{"success": true})
		return
	}
	if key.BoundNodeID != 0 {
		httpx.SendJSONError(w, "This key already belongs to another machine", http.StatusConflict)
		return
	}
	// Asked before the write so the refusal can say why. The unique index on
	// bound_node_id is what holds it under a race.
	keys, err := h.d.Store.ListWarpAPIKeysByOwner(userID)
	if err != nil {
		httpx.SendJSONError(w, "Failed to load node keys", http.StatusInternalServerError)
		return
	}
	for _, k := range keys {
		if k.BoundNodeID == node.ID {
			httpx.SendJSONError(w, "This machine already has a key for its Link", http.StatusConflict)
			return
		}
	}
	bound, err := h.d.Store.BindWarpAPIKey(key.ID, node.ID)
	if errors.Is(err, store.ErrWarpKeyNodeTaken) {
		httpx.SendJSONError(w, "This machine already has a key for its Link", http.StatusConflict)
		return
	}
	if err != nil {
		log.Printf("bind node key %s to node %d: %v", key.NodeID, node.ID, err)
		httpx.SendJSONError(w, "Failed to bind the key", http.StatusInternalServerError)
		return
	}
	if !bound {
		httpx.SendJSONError(w, "This key changed in the meantime. Reload and try again.", http.StatusConflict)
		return
	}
	log.Printf("bind node key %s to node %d (owner %s)", key.NodeID, node.ID, userID)
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true})
}

// RevokeNodeWarpKey DELETE /api/warp/node-keys/{nodeID} - owner or admin.
//
// Also the way out of a dead end: a minted key counts against max_nodes, and the
// secret is shown once. A tenant who loses it before using it would otherwise sit
// at their cap forever with nothing to revoke it through.
//
// Revoking blocks future warp enrollment for that identity AND drops whatever it
// already enrolled, which is the same pairing RevokeAPIKey and DeleteAPIKey
// perform and the suspension cutoff performs.
//
// An earlier version of this comment claimed a connected machine "keeps its
// current tunnel until it reconnects". Nothing implemented that, and nothing
// could: a re-enroll under a revoked key is refused at the middleware, and the
// refusal leaves the existing warp_peers row and the leader's WireGuard peer
// exactly where they are. The tunnel therefore stayed up indefinitely. That is
// precisely what DisconnectKeyPeers' own doc says makes revoke "a security
// control that is not one", and what suspendTenantWarpPeers says about a client
// that "happily keeps a working peer forever".
//
// This endpoint still owns the KEY, not the machine: the node row, its servers
// and its data are untouched, and removing the node is a separate action. What
// changed is that revoking now actually takes the overlay membership away, which
// is the one thing a tenant revoking a lost key is asking for.
//
// Best-effort by construction (DisconnectKeyPeers is per peer and per leader, and
// a leader that is down converges on its next resync). The durable revoke runs
// FIRST so a failure below cannot undo itself - same ordering as
// RevokeLinkKitTeardown.
func (h *WarpHandler) RevokeNodeWarpKey(w http.ResponseWriter, r *http.Request) {
	if !access.ByonActive(h.d.FeatureFlags, r) {
		httpx.SendJSONError(w, "BYON is not enabled", http.StatusForbidden)
		return
	}
	userID, _ := r.Context().Value("userID").(string)
	isAdmin, _ := r.Context().Value("isAdmin").(bool)
	if userID == "" {
		httpx.SendJSONError(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	nodeID := mux.Vars(r)["nodeID"]
	// Prefix-checked for the same reason RevokeLinkKit checks its own: the two
	// kinds of key must not be revocable through each other's endpoint.
	if !strings.HasPrefix(nodeID, "node-") {
		httpx.SendJSONError(w, "Invalid node key id", http.StatusBadRequest)
		return
	}
	key, ok := h.warpKeyOrFail(w, nodeID, "Node key not found")
	if !ok {
		return
	}
	// Same message for "not yours" as for "does not exist": a different one would
	// confirm the id belongs to someone. An owner-less key is an External node's
	// and is answered the same way: this endpoint has no capability, and the
	// admin kill switch for that key is RevokeAPIKey under /api/admin/warp/keys.
	if key.OwnerID == "" || (key.OwnerID != userID && (!isAdmin || access.UserOwnedByOther(h.d.FeatureFlags, &key.OwnerID, userID))) {
		httpx.SendJSONError(w, "Node key not found", http.StatusNotFound)
		return
	}
	if err := h.d.Store.RevokeWarpAPIKeyByNodeID(nodeID); err != nil {
		httpx.SendJSONError(w, "Failed to revoke the node key", http.StatusInternalServerError)
		return
	}
	h.links.dropKeyID(key.ID)
	removed := 0
	if h.svc != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		removed = h.svc.DisconnectKeyPeers(ctx, key.ID)
	}
	log.Printf("revoke node warp key %s (owner %s), disconnected %d peer(s)", nodeID, key.OwnerID, removed)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "disconnected": removed})
}
