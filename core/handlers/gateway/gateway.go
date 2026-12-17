package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"dylaris-core/authz"
	"dylaris-core/handlers/gate"
	"dylaris-core/handlers/guard"
	"dylaris-core/handlers/nodeops"
	"dylaris-core/models"
	"dylaris-core/store"

	"dylaris-core/handlers/httpx"
	"dylaris-core/handlers/reqctx"
	"dylaris-core/handlers/validate"
	"dylaris-core/services"
	"dylaris-core/services/remotegw"

	"github.com/gorilla/mux"
)

type GatewayHandler struct {
	d Deps
	// txtResolver looks up a custom domain's ownership record; nil means the
	// real DNS (services.NewNetResolver). A field so tests answer it.
	txtResolver services.DomainResolver
}

func NewGatewayHandler(d Deps) *GatewayHandler {
	return &GatewayHandler{d: d}
}

func (h *GatewayHandler) ctx() context.Context {
	return context.Background()
}

// ==========================================
// ADMIN: Links
// ==========================================

// GetLinks GET /api/gateway/links - every link registered in Redis, each with
// its online flag.
func (h *GatewayHandler) GetLinks(w http.ResponseWriter, r *http.Request) {
	// A link IS its token here - the Redis key is link:<token> - so identifying
	// one without handing over the credential means naming it by a digest
	// instead. The whole token would let its holder claim that link's tunnel at
	// the edge and take a share of its players; the digest identifies the same
	// link across polls, which is all a listing needs. Nothing has ever read the
	// full value on the client side.
	links := services.GetLinksFromRedis(h.ctx(), h.d.Redis)
	out := make([]map[string]interface{}, 0, len(links))
	for _, l := range links {
		out = append(out, map[string]interface{}{
			"id":     services.LinkFingerprint(l.Token),
			"online": l.Online,
		})
	}
	json.NewEncoder(w).Encode(out)
}

// ==========================================
// ADMIN: Edges
// ==========================================

// GetEdges GET /api/gateway/edges - every edge currently registered in Redis.
// Edges are auto-discovered from their own heartbeats, never configured in
// Core.
func (h *GatewayHandler) GetEdges(w http.ResponseWriter, r *http.Request) {
	edges := services.GetEdgesFromRedis(h.ctx(), h.d.Redis)
	if edges == nil {
		edges = []services.GatewayEdgeInfo{}
	}
	json.NewEncoder(w).Encode(edges)
}

// ==========================================
// ADMIN: Routes (all routes overview)
// ==========================================

// GetAllRoutes GET /api/gateway/routes - every gateway route across the whole
// fleet, read from Redis.
func (h *GatewayHandler) GetAllRoutes(w http.ResponseWriter, r *http.Request) {
	// PublicRoutes, not the stored shape: every route carries the tunnel token
	// its link authenticates with, and this listing spans the whole fleet.
	out := services.PublicRoutes(services.GetRoutesFromRedis(h.ctx(), h.d.Redis))
	// Suspended routes are off Redis on purpose; without their rows the admin
	// who suspended one could no longer find it to lift the suspension.
	if suspended, err := services.SuspendedPublicRoutes(h.d.Store, ""); err != nil {
		log.Printf("GetAllRoutes: list suspended: %v", err)
	} else {
		out = services.MergeSuspended(out, suspended)
	}
	json.NewEncoder(w).Encode(out)
}

// AdminDeleteRoute DELETE /api/gateway/routes/{domain} - removes any route by
// domain, without the per-server ownership check its /api/servers twin
// applies.
func (h *GatewayHandler) AdminDeleteRoute(w http.ResponseWriter, r *http.Request) {
	domain := mux.Vars(r)["domain"]
	if domain == "" {
		http.Error(w, "domain required", http.StatusBadRequest)
		return
	}
	// JSON on the failure path too. http.Error writes text/plain, and the panel
	// reads res.error out of a JSON body - so a refused delete arrived as an
	// undefined field and was reported with a generic message that named
	// nothing.
	if err := h.d.Gateway.DeleteRoute(domain); err != nil {
		log.Printf("AdminDeleteRoute: %s: %v", domain, err)
		httpx.SendJSONError(w, "Failed to delete route", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(map[string]any{"success": true, "message": "Route deleted"})
}

// BulkDeleteRoutesBySuffix deletes every route whose domain equals OR ends
// with `.<suffix>`. Independent of the hoster-domain list in settings — it
// operates purely on what's currently in the routes table / Redis cache.
// POST /api/gateway/routes/bulk-delete  body: {"suffix": "mc.example.com"}
func (h *GatewayHandler) BulkDeleteRoutesBySuffix(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Suffix string `json:"suffix"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.SendJSONError(w, "Invalid JSON", http.StatusBadRequest)
		return
	}
	suffix := strings.ToLower(strings.TrimSpace(req.Suffix))
	if suffix == "" {
		httpx.SendJSONError(w, "suffix required", http.StatusBadRequest)
		return
	}

	routes := services.GetRoutesFromRedis(h.ctx(), h.d.Redis)
	deleted := 0
	failed := 0
	for _, rt := range routes {
		d := strings.ToLower(rt.Domain)
		if d == suffix || strings.HasSuffix(d, "."+suffix) {
			if err := h.d.Gateway.DeleteRoute(rt.Domain); err != nil {
				failed++
			} else {
				deleted++
			}
		}
	}
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"deleted": deleted,
		"failed":  failed,
		"suffix":  suffix,
	})
}

// GetRouteSuffixes returns the unique apex (1-dot) and parent (2-dot) suffixes
// across every route currently registered. Powers the bulk-delete picker.
// GET /api/gateway/routes/suffixes
func (h *GatewayHandler) GetRouteSuffixes(w http.ResponseWriter, r *http.Request) {
	routes := services.GetRoutesFromRedis(h.ctx(), h.d.Redis)
	seen := map[string]int{} // suffix → match count
	for _, rt := range routes {
		d := strings.ToLower(strings.TrimSpace(rt.Domain))
		if strings.HasPrefix(d, "*.") {
			d = d[2:]
		}
		labels := strings.Split(d, ".")
		// Build apex (last 2 labels) and parent (last 3 labels if present).
		if len(labels) >= 2 {
			apex := strings.Join(labels[len(labels)-2:], ".")
			seen[apex]++
		}
		if len(labels) >= 3 {
			parent := strings.Join(labels[len(labels)-3:], ".")
			seen[parent]++
		}
	}
	type SuffixEntry struct {
		Suffix string `json:"suffix"`
		Count  int    `json:"count"`
		Depth  int    `json:"depth"` // 1 = apex (one dot), 2 = parent (two dots)
	}
	out := make([]SuffixEntry, 0, len(seen))
	for s, c := range seen {
		depth := strings.Count(s, ".")
		out = append(out, SuffixEntry{Suffix: s, Count: c, Depth: depth})
	}
	// Sort apex first, then by count desc, then alpha
	sort.Slice(out, func(i, j int) bool {
		if out[i].Depth != out[j].Depth {
			return out[i].Depth < out[j].Depth
		}
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Suffix < out[j].Suffix
	})
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":  true,
		"suffixes": out,
	})
}

// ==========================================
// ADMIN: Stats, Sync
// ==========================================

// GetLogs GET /api/gateway/logs - hub logs are not shipped to Redis, so this
// answers with the last 100 service error entries instead.
func (h *GatewayHandler) GetLogs(w http.ResponseWriter, r *http.Request) {
	// Hub logs are not in Redis; return service error logs instead
	errors := services.GetAllServiceErrorsFromRedis(h.d.Redis, 100)
	json.NewEncoder(w).Encode(errors)
}

// GetStats GET /api/gateway/stats - counts only: links and edges, how many of
// each are online, and the route total.
func (h *GatewayHandler) GetStats(w http.ResponseWriter, r *http.Request) {
	links := services.GetLinksFromRedis(h.ctx(), h.d.Redis)
	edges := services.GetEdgesFromRedis(h.ctx(), h.d.Redis)
	routeCount := services.CountRoutesFromRedis(h.ctx(), h.d.Redis)

	onlineLinks := 0
	for _, l := range links {
		if l.Online {
			onlineLinks++
		}
	}
	onlineEdges := 0
	for _, e := range edges {
		if e.Status == "online" {
			onlineEdges++
		}
	}

	json.NewEncoder(w).Encode(map[string]interface{}{
		"links":       len(links),
		"linksOnline": onlineLinks,
		"edges":       len(edges),
		"edgesOnline": onlineEdges,
		"routes":      routeCount,
	})
}

// TriggerSync POST /api/gateway/sync - a no-op kept for the panel button. The
// hub syncs autonomously, so Core has nothing to trigger.
func (h *GatewayHandler) TriggerSync(w http.ResponseWriter, r *http.Request) {
	// Sync is managed by Hub autonomously; no-op from Core side
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(map[string]string{"message": "Sync is managed by Hub"})
}

// ==========================================
// ADMIN: Errors
// ==========================================

// GetErrors GET /api/gateway/errors - the 50 most recent gateway service
// errors; ?service= narrows them to one component.
func (h *GatewayHandler) GetErrors(w http.ResponseWriter, r *http.Request) {
	service := r.URL.Query().Get("service")
	if service != "" {
		errors := services.GetServiceErrorsFromRedis(h.d.Redis, service, 50)
		json.NewEncoder(w).Encode(errors)
	} else {
		errors := services.GetAllServiceErrorsFromRedis(h.d.Redis, 50)
		json.NewEncoder(w).Encode(errors)
	}
}

// CheckDomainAvailability tells the panel whether a candidate domain is
// already registered, so the route-create form can show a live "available
// / in use" hint while the user types. Resolves the same three input
// shapes as CreateServerRoute (subdomain+hosterDomain, customDomain, or
// raw domain) and answers only `{available}` — never leaks who owns a
// taken domain.
//
// GET /api/gateway/check-domain?domain=foo.example.com
// GET /api/gateway/check-domain?subdomain=foo&hosterDomain=mc.example.com
// GET /api/gateway/check-domain?customDomain=play.acme.tld
func (h *GatewayHandler) CheckDomainAvailability(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	req := struct {
		Domain       string `json:"domain"`
		Subdomain    string `json:"subdomain"`
		HosterDomain string `json:"hosterDomain"`
		CustomDomain string `json:"customDomain"`
		TargetPort   int    `json:"targetPort"`
	}{
		Domain:       q.Get("domain"),
		Subdomain:    q.Get("subdomain"),
		HosterDomain: q.Get("hosterDomain"),
		CustomDomain: q.Get("customDomain"),
	}
	rg, merr := services.ActiveRemoteGateway(h.d.GatewayRemote, h.d.RemoteGateway)
	if gate.GatewayModeError(w, merr) {
		return
	}
	if rg != nil {
		h.checkDomainRemote(w, r, rg, &req)
		return
	}
	finalDomain, _, err := h.resolveRouteDomain(&req, reqctx.IsAdmin(r))
	if isGateFault(err) {
		writeGateRefusal(w, err)
		return
	}
	if err != nil {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"available": false,
			"reason":    err.Error(),
		})
		return
	}

	exists, err := h.d.Redis.Exists(h.ctx(), "route:"+finalDomain).Result()
	held := exists > 0
	if err == nil && !held {
		held, err = services.ManagedRouteHeld(h.ctx(), h.d.Store, h.d.Redis, finalDomain)
	}
	if err != nil {
		log.Printf("check-domain %s: %v", finalDomain, err)
		httpx.SendJSONError(w, "Could not check the address. Try again.", http.StatusInternalServerError)
		return
	}
	json.NewEncoder(w).Encode(map[string]interface{}{
		"available": !held,
		"domain":    finalDomain,
	})
}

// checkDomainRemote answers check-domain in the local path's shape: from the
// local rows first, which is where another server of this platform holds an
// address (the provider sees one account for all of them and would call it
// free), then from the provider.
func (h *GatewayHandler) checkDomainRemote(w http.ResponseWriter, r *http.Request, rg *services.RemoteGateway, req *routeDomainRequest) {
	finalDomain, _, err, answered := h.resolveRemoteRouteDomain(w, r, rg, req)
	if answered {
		return
	}
	if err != nil {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"available": false,
			"reason":    err.Error(),
		})
		return
	}
	held, err := h.d.Store.GetRemoteRoute(finalDomain)
	if err != nil {
		log.Printf("check-domain %s: %v", finalDomain, err)
		httpx.SendJSONError(w, "Could not check the address. Try again.", http.StatusInternalServerError)
		return
	}
	if held != nil {
		// Taken, as the local path says it: no reason, nothing about who.
		json.NewEncoder(w).Encode(map[string]interface{}{"available": false, "domain": finalDomain})
		return
	}
	available, reason, err := rg.CheckDomain(r.Context(), finalDomain)
	if gate.GatewayProviderError(w, err) {
		return
	}
	if err != nil {
		log.Printf("check-domain %s: %v", finalDomain, err)
		httpx.SendJSONError(w, "Could not check the address. Try again.", http.StatusInternalServerError)
		return
	}
	out := map[string]interface{}{"available": available, "domain": finalDomain}
	if msg := remoteCheckReason(reason, finalDomain); !available && msg != "" {
		out["reason"] = msg
	}
	json.NewEncoder(w).Encode(out)
}

// remoteCheckReason turns the provider's reason code into the sentence the
// local path gives for the same case. A taken address has none there, and an
// unknown code gets none rather than a raw code in front of a user.
func remoteCheckReason(code, domain string) string {
	switch code {
	case "blocked":
		label, _, _ := strings.Cut(domain, ".")
		return fmt.Sprintf("subdomain %q is reserved", label)
	case "not_hosted":
		return "custom domains are not enabled"
	case "invalid":
		return "invalid domain format"
	case "unverified":
		return "verify " + domain + " under Your own domains first"
	}
	return ""
}

// routeDomainRequest is the request shape of route create and check-domain.
type routeDomainRequest = struct {
	Domain       string `json:"domain"`
	Subdomain    string `json:"subdomain"`
	HosterDomain string `json:"hosterDomain"`
	CustomDomain string `json:"customDomain"`
	TargetPort   int    `json:"targetPort"`
}

// remoteRouteDomain is resolveRouteDomain on the managed gateway: the same
// per-hoster format rules and reserved names, against the PROVIDER's hoster
// domains. A name equal to or under one of them is always the hoster path,
// whatever field carried it. Anything else is a brought (own) domain, with
// the same rules as on the local path and isCustom=true: its two ownership
// proofs are checked by the caller (remoteOwnDomainGate).
func remoteRouteDomain(req *routeDomainRequest, hosters []services.HosterDomain, blocked map[string]bool, customEnabled bool) (dom string, isCustom bool, err error) {
	switch {
	case req.Subdomain != "" || req.HosterDomain != "":
		sub := strings.ToLower(strings.TrimSpace(req.Subdomain))
		host := validate.NormHost(req.HosterDomain)
		if sub == "" || host == "" {
			return "", false, fmt.Errorf("subdomain and hosterDomain must both be set")
		}
		for _, hd := range hosters {
			if hd.Domain == host {
				return resolveHosterSubdomain(sub, hd, blocked)
			}
		}
		return "", false, fmt.Errorf("hoster domain not configured: %s", host)
	case req.CustomDomain != "":
		return resolveBroughtDomain(validate.NormHost(req.CustomDomain), hosters, customEnabled, nil)
	case req.Domain != "":
		dom := validate.NormHost(req.Domain)
		if !validate.IsHostname(dom, 2) {
			return "", false, fmt.Errorf("invalid domain format")
		}
		for _, hd := range hosters {
			if dom == hd.Domain || strings.HasSuffix(dom, "."+hd.Domain) {
				sub := strings.TrimSuffix(strings.TrimSuffix(dom, hd.Domain), ".")
				return resolveHosterSubdomain(sub, hd, blocked)
			}
		}
		return resolveBroughtDomain(dom, hosters, customEnabled, nil)
	}
	return "", false, fmt.Errorf("no domain provided")
}

// providerHosters is the provider's hoster domains from its regions answer.
func providerHosters(regions remotegw.Regions) []services.HosterDomain {
	out := make([]services.HosterDomain, 0, len(regions.HosterDomains))
	for _, hd := range regions.HosterDomains {
		out = append(out, services.HosterDomain{Domain: validate.NormHost(hd.Domain), Validation: hd.Validation})
	}
	return out
}

// resolveRemoteRouteDomain resolves the request against the provider's hoster
// domains, with the reserved names lifted for an admin as on the local path.
// Own domains need the provider to allow them for the account and the local
// setting to allow them, for admins too, as resolveRouteDomain does.
// It answers the request itself when the provider list cannot be read.
func (h *GatewayHandler) resolveRemoteRouteDomain(w http.ResponseWriter, r *http.Request, rg *services.RemoteGateway, req *routeDomainRequest) (dom string, isCustom bool, resolveErr error, answered bool) {
	regions, err := rg.Regions(r.Context())
	if err != nil {
		if !gate.GatewayProviderError(w, err) {
			log.Printf("gateway hoster domains: %v", err)
			httpx.SendJSONError(w, "Could not load the address options. Try again.", http.StatusInternalServerError)
		}
		return "", false, nil, true
	}
	blocked := h.loadBlockedRoutePrefixes()
	if reqctx.IsAdmin(r) {
		blocked = nil
	}
	enabled, _ := h.d.Store.GetSetting("gateway_custom_domains_enabled")
	customEnabled := regions.CustomDomainsEnabled && enabled == "true"
	dom, isCustom, resolveErr = remoteRouteDomain(req, providerHosters(regions), blocked, customEnabled)
	return dom, isCustom, resolveErr, false
}

// remoteOwnerRoutes counts the addresses an account holds on the managed
// gateway: the local rows of the servers it owns, minus pending deletes, split
// into the provider's hoster domains and own domains (each has its own cap).
func remoteOwnerRoutes(ctx context.Context, st store.Store, rg *services.RemoteGateway, account string) (ours, custom int64, err error) {
	owned, err := services.OwnedServerUUIDs(st, account)
	if err != nil {
		return 0, 0, err
	}
	for uuid := range owned {
		domains, err := rg.ServerDomains(uuid)
		if err != nil {
			return 0, 0, err
		}
		for _, d := range domains {
			own, err := rg.IsCustomDomain(ctx, d)
			if err != nil {
				return 0, 0, err
			}
			if own {
				custom++
			} else {
				ours++
			}
		}
	}
	return ours, custom, nil
}

// ==========================================
// USER: Server Routes
// ==========================================

// GetServerRoutes GET /api/servers/{id}/routes - the gateway routes belonging
// to one server, filtered out of the full Redis set by server UUID.
func (h *GatewayHandler) GetServerRoutes(w http.ResponseWriter, r *http.Request) {
	serverID := mux.Vars(r)["id"]

	server, err := authz.ServerByID(r.Context(), h.d.Store, httpx.MustAtoi(serverID))
	if err != nil {
		http.Error(w, "Server not found", http.StatusNotFound)
		return
	}
	rg, merr := services.ActiveRemoteGateway(h.d.GatewayRemote, h.d.RemoteGateway)
	if gate.GatewayModeError(w, merr) {
		return
	}
	if rg != nil {
		routes, err := rg.ServerRoutes(server.UUID)
		if err != nil {
			log.Printf("server %d routes: %v", server.ID, err)
			http.Error(w, "Failed to load routes", http.StatusInternalServerError)
			return
		}
		json.NewEncoder(w).Encode(routes)
		return
	}

	var routes []services.GatewayRoute
	for _, rt := range services.GetRoutesFromRedis(h.ctx(), h.d.Redis) {
		if rt.ServerUUID == server.UUID {
			routes = append(routes, rt)
		}
	}
	// A managed route's tunnel token is derived from the NODE, so it is the same
	// credential for every server that node hosts. This endpoint needs only
	// network.read on ONE server, which an ordinary tenant holds on their own.
	json.NewEncoder(w).Encode(services.PublicRoutes(routes))
}

// CreateServerRoute POST /api/servers/{id}/routes - queues a route for one
// server. Three input shapes are accepted in priority order: {subdomain,
// hosterDomain} picked from the admin's hoster list, {customDomain} for a
// domain the user owns via CNAME, and a raw {domain} for scripts. 201 means
// queued, not live; 409 means the domain is already routed to someone else.
func (h *GatewayHandler) CreateServerRoute(w http.ResponseWriter, r *http.Request) {
	serverID := httpx.MustAtoi(mux.Vars(r)["id"])
	userID := r.Context().Value("userID").(string)

	// Three input shapes, listed in priority order:
	//   1. {subdomain, hosterDomain}      — user picked from the admin's hoster list
	//   2. {customDomain}                 — user brings their own domain (CNAME path)
	//   3. {domain}                       — legacy / admin / scripts; raw FQDN
	var req struct {
		Domain       string `json:"domain"`
		Subdomain    string `json:"subdomain"`
		HosterDomain string `json:"hosterDomain"`
		CustomDomain string `json:"customDomain"`
		TargetPort   int    `json:"targetPort"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request", http.StatusBadRequest)
		return
	}

	if req.TargetPort == 0 {
		req.TargetPort = 25565
	}

	// On the managed gateway the addresses are the provider's hoster domains
	// and the routes are counted from the local rows; the rest is local.
	rg, merr := services.ActiveRemoteGateway(h.d.GatewayRemote, h.d.RemoteGateway)
	if gate.GatewayModeError(w, merr) {
		return
	}

	// isCustomDomain comes from the resolver, not from which FIELD the request
	// used: a tenant's raw FQDN is normalised into a brought domain, and reading
	// the field here would have left that one unproven.
	var finalDomain string
	var isCustomDomain bool
	var err error
	if rg != nil {
		var answered bool
		if finalDomain, isCustomDomain, err, answered = h.resolveRemoteRouteDomain(w, r, rg, &req); answered {
			return
		}
	} else {
		finalDomain, isCustomDomain, err = h.resolveRouteDomain(&req, reqctx.IsAdmin(r))
	}
	if err != nil && rg != nil {
		gate.WriteGatewayError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if isGateFault(err) {
		writeGateRefusal(w, err)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// A server route is the SERVER OWNER's, whoever with network.write on it
	// creates it: their allowance pays for it and their claim proves its domain.
	// That is also the only account a managed route can be traced back to - the
	// hub publishes it with no owner, so a claim held by anyone else could
	// never find it to remove it.
	// An admin creating it is no exception, or the hub row names the admin. Only
	// a platform server, which has no owner, falls back to the caller.
	srv, serr := h.d.Store.GetServerByID(serverID)
	if serr != nil || srv == nil {
		http.Error(w, "Server not found", http.StatusNotFound)
		return
	}
	account := srv.OwnerID
	if account == "" {
		account = userID
	}
	// A cut-off owner kept claiming addresses on our domains and custom-domain
	// proofs, which nobody else could then take. An admin may still act for one.
	refusalFor := account
	if reqctx.IsAdmin(r) {
		refusalFor = userID
	}
	if msg := guard.OwnerRefusal(h.d.Store, h.d.SuspendGrace, r, refusalFor); msg != "" {
		http.Error(w, msg, http.StatusForbidden)
		return
	}

	// Ownership proof for a domain the tenant brought themselves. Admins skip it,
	// on the managed gateway only for a server without an owner.
	if rg != nil {
		if isCustomDomain && h.remoteOwnDomainGate(w, r, rg, srv, account, finalDomain) {
			return
		}
	} else if gErr := h.customDomainGate(r, account, finalDomain, isCustomDomain); gErr != nil {
		writeGateRefusal(w, gErr)
		return
	}

	// The gateway routes Minecraft TCP only (WS7): the HTTP/HTTPS edge ingress
	// was removed, so web (80/443) target ports and wildcard domains - which
	// only ever existed for that web data-plane - are no longer accepted. MC
	// routes target a specific hostname on an MC port.
	if req.TargetPort == 80 || req.TargetPort == 443 {
		http.Error(w, "Web routes (port 80/443) are no longer supported; the gateway routes Minecraft TCP only", http.StatusBadRequest)
		return
	}
	if strings.HasPrefix(finalDomain, "*.") {
		http.Error(w, "Wildcard domains are not supported", http.StatusBadRequest)
		return
	}

	// The same per-user route cap CreateLinkRoute applies, and for the same
	// reason: countOwnerRoutes counts EVERY route owned by this user, so the two
	// endpoints spend one shared allowance and only one of them was checking it.
	//
	// A tenant capped at N link routes could create unlimited managed-server
	// routes on the same account, and - the sharper half - the explicit
	// "disabled" mode an operator sets on /api/users/{id}/route-limit to stop an
	// abusive tenant was honoured on one door and ignored on the other.
	//
	// RedisGateway.CreateServerRoute says "limit counts skipped - Hub enforces
	// uniqueness in its DB", which is true and unrelated: uniqueness stops two
	// routes sharing a domain, it does not bound how many one account may hold.
	// The cap lives here because effectiveRouteLimit reads Core's settings.
	//
	// Admins are exempt. The cap is a tenant allowance, and an admin registering
	// the platform's own routes must not be blocked by user_default - the same
	// asymmetry resolveRouteDomain already applies to the reserved-name list.
	// Except over the owner's own cap: the over-limit sweep cuts the owner off
	// for holding more than that, whoever created it.
	//
	// The cap counts only addresses on OUR domains, matching CreateLinkRoute and
	// the over-limit sweep. Routes on the tenant's own domains have their own,
	// separate cap.
	//
	// On the managed gateway the count comes from the local route rows (this
	// Redis holds none), split by the provider's hoster domains.
	if !reqctx.IsAdmin(r) && rg != nil {
		limit, lerr := h.effectiveRouteLimit(account)
		if lerr != nil {
			gate.WriteGatewayError(w, http.StatusInternalServerError, "internal", "Could not check your allowance")
			return
		}
		if limit != nil && *limit == 0 {
			gate.WriteGatewayError(w, http.StatusForbidden, "route_limit", "Route creation is disabled for your account")
			return
		}
		ours, custom, cerr := remoteOwnerRoutes(r.Context(), h.d.Store, rg, account)
		if gate.GatewayProviderError(w, cerr) {
			return
		}
		if cerr != nil {
			gate.WriteGatewayError(w, http.StatusInternalServerError, "internal", "Could not count your routes")
			return
		}
		if !isCustomDomain && services.AtOrOver(limit, ours) {
			gate.WriteGatewayError(w, http.StatusForbidden, "route_limit", ourDomainsCapMessage(*limit))
			return
		}
		if isCustomDomain {
			msg, merr := h.customDomainCapError(account, int(custom))
			if merr != nil {
				gate.WriteGatewayError(w, http.StatusInternalServerError, "internal", "Could not check your allowance")
				return
			}
			if msg != "" {
				gate.WriteGatewayError(w, http.StatusForbidden, "custom_domain_cap", msg)
				return
			}
		}
	}
	if !reqctx.IsAdmin(r) && rg == nil {
		limit, lerr := h.effectiveRouteLimit(account)
		if lerr != nil {
			http.Error(w, "Could not check your allowance", http.StatusInternalServerError)
			return
		}
		if limit != nil && *limit == 0 {
			http.Error(w, "Route creation is disabled for your account", http.StatusForbidden)
			return
		}
		stats, serr := h.ownerRouteStats(account, "")
		if serr != nil {
			http.Error(w, "Could not count your routes", http.StatusInternalServerError)
			return
		}
		if services.DomainIsOurs(finalDomain, stats.bases) && services.AtOrOver(limit, int64(stats.ours)) {
			http.Error(w, ourDomainsCapMessage(*limit), http.StatusForbidden)
			return
		}
		if isCustomDomain {
			msg, merr := h.customDomainCapError(account, stats.custom)
			if merr != nil {
				http.Error(w, "Could not check your allowance", http.StatusInternalServerError)
				return
			}
			if msg != "" {
				http.Error(w, msg, http.StatusForbidden)
				return
			}
		}
	}

	if reqctx.IsAdmin(r) && rg == nil {
		limit, lerr := services.HeldRouteLimit(h.d.Store, account)
		if lerr != nil {
			http.Error(w, "Could not check the owner's address limit", http.StatusInternalServerError)
			return
		}
		if limit != nil {
			stats, serr := h.ownerRouteStats(account, "")
			if serr != nil {
				http.Error(w, "Could not count the owner's routes", http.StatusInternalServerError)
				return
			}
			if services.DomainIsOurs(finalDomain, stats.bases) && services.AtOrOver(limit, int64(stats.ours)) {
				http.Error(w, fmt.Sprintf("The server's owner already holds %d of %d addresses on our domains. Raise their address limit first.", stats.ours, *limit), http.StatusConflict)
				return
			}
		}
	}

	createRoute := func() error {
		return h.d.Gateway.CreateServerRoute(uint(serverID), account, finalDomain, req.TargetPort)
	}
	if rg != nil {
		// The row's own-domain flag is the decision the gate above ran on.
		createRoute = func() error {
			return rg.CreateServerRouteOwnDomain(uint(serverID), finalDomain, req.TargetPort, isCustomDomain)
		}
	}
	if err := createRoute(); err != nil {
		if rg != nil {
			if !gate.GatewayProviderError(w, err) {
				log.Printf("create route %s: %v", finalDomain, err)
				gate.WriteGatewayError(w, http.StatusInternalServerError, "internal", "Failed to create route")
			}
			return
		}
		errMsg := err.Error()
		if errors.Is(err, services.ErrRouteDomainTaken) {
			http.Error(w, fmt.Sprintf("%s is already in use", finalDomain), http.StatusConflict)
		} else if strings.Contains(errMsg, "not found") {
			http.Error(w, errMsg, http.StatusNotFound)
		} else if strings.Contains(errMsg, "disabled") {
			http.Error(w, errMsg, http.StatusForbidden)
		} else {
			http.Error(w, fmt.Sprintf("Failed to create route: %s", errMsg), http.StatusInternalServerError)
		}
		return
	}

	// Armed only now that the route exists: every rejection above would
	// otherwise have left a live claim, and its deadline counts against the
	// customer whether or not they ever got a route.
	// Not on the managed gateway: both proofs were checked above.
	ownershipNotice := ""
	if rg == nil {
		ownershipNotice = h.armCustomDomainClaim(r, account, finalDomain, isCustomDomain)
	}

	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(map[string]interface{}{
		"message": "Route creation queued",
		"domain":  finalDomain,
		// Empty unless a custom-domain grant was just armed. The customer has
		// four hours from here, and nothing else tells them.
		"ownershipNotice": ownershipNotice,
	})
}

// resolveRouteDomain inspects the three accepted input shapes and returns the
// final lowercase FQDN to register, plus whether it is a domain the TENANT
// brought themselves - which is what decides whether the ownership proof runs.
// It enforces the admin's hoster-domain configuration: subdomains must match
// the per-hoster validation mode, custom domains may only be used when the
// admin enabled them and may not collide with any hoster domain.
//
// isAdmin lifts the blocked-prefix check (the reserved names exist to keep
// confusable ones away from tenants; an admin is who they are reserved FOR)
// and keeps the raw-FQDN escape hatch open. A tenant has no escape hatch: see
// the raw path below for what that used to cost.
func (h *GatewayHandler) resolveRouteDomain(req *struct {
	Domain       string `json:"domain"`
	Subdomain    string `json:"subdomain"`
	HosterDomain string `json:"hosterDomain"`
	CustomDomain string `json:"customDomain"`
	TargetPort   int    `json:"targetPort"`
}, isAdmin bool) (string, bool, error) {
	hosters, customEnabled, _, err := h.loadGatewayDomainConfig()
	if err != nil {
		// An empty list read off a failure is the "no address policy" install
		// below, which hands a tenant any name without a proof.
		log.Printf("gateway: read the domain policy: %v", err)
		return "", false, gateFault("Could not check the address rules. Try again.")
	}
	blocked := h.loadBlockedRoutePrefixes()
	if isAdmin {
		blocked = nil
	}

	// 1) Hoster-picker path
	if req.Subdomain != "" || req.HosterDomain != "" {
		sub := strings.ToLower(strings.TrimSpace(req.Subdomain))
		host := validate.NormHost(req.HosterDomain)
		if sub == "" || host == "" {
			return "", false, fmt.Errorf("subdomain and hosterDomain must both be set")
		}
		var hd *services.HosterDomain
		for i := range hosters {
			if hosters[i].Domain == host {
				hd = &hosters[i]
				break
			}
		}
		if hd == nil {
			return "", false, fmt.Errorf("hoster domain not configured: %s", host)
		}
		return resolveHosterSubdomain(sub, *hd, blocked)
	}

	// 2) Custom-domain path
	if req.CustomDomain != "" {
		return resolveBroughtDomain(validate.NormHost(req.CustomDomain), hosters, customEnabled, blocked)
	}

	// 3) Raw-FQDN path (admin tools, scripts, backwards compat).
	//
	// For an ADMIN it stays what it says it is: whatever you type is registered.
	//
	// For a tenant it is not a third kind of address, it is one of the two above
	// written differently - and taking it at face value meant every rule the two
	// above enforce could be skipped by moving the same string into this field.
	// Measured on production: an ordinary account registered a foreign domain
	// while custom domains were switched OFF platform-wide, with no ownership
	// proof, and a name on our own apex that the picker's format rules would have
	// refused - and neither counted against its address allowance, because the
	// allowance only counts the configured hoster domains. First registration
	// wins, so that is a squatting lever, not just an untidy input.
	//
	// So a tenant's raw domain is normalised into whichever path it really is and
	// answers to that path's rules, the ownership proof included (the isCustom
	// return is what arms it at the call site).
	if req.Domain != "" {
		dom := validate.NormHost(req.Domain)
		if !validate.IsHostname(dom, 2) {
			return "", false, fmt.Errorf("invalid domain format")
		}
		if isAdmin {
			return dom, false, nil
		}
		// An operator who has configured NO address policy at all - no hoster
		// domain to pick from, custom domains off - has not said what a tenant may
		// claim, and there is nothing to ration either. That is the install the
		// panel's own picker calls "legacy" and falls back to, so closing this here
		// would leave those tenants with no way to create an address at all. The
		// reserved names still hold.
		if len(hosters) == 0 && !customEnabled {
			if labels := strings.Split(dom, "."); len(labels) > 0 && blocked[labels[0]] {
				return "", false, fmt.Errorf("leftmost label %q is reserved", labels[0])
			}
			return dom, false, nil
		}
		for _, hd := range hosters {
			if dom == hd.Domain || strings.HasSuffix(dom, "."+hd.Domain) {
				sub := strings.TrimSuffix(strings.TrimSuffix(dom, hd.Domain), ".")
				return resolveHosterSubdomain(sub, hd, blocked)
			}
		}
		return resolveBroughtDomain(dom, hosters, customEnabled, blocked)
	}

	return "", false, fmt.Errorf("no domain provided")
}

// resolveHosterSubdomain answers the subdomain-picker rules for one hoster
// domain. Shared by the picker path and by a tenant's raw FQDN that turns out
// to sit under a hoster domain, so the two cannot disagree about what a valid
// name is - which is exactly how the raw path came to accept names the picker
// refuses.
//
// An empty sub (the caller typed the hoster apex itself) fails validation, and
// that is the intended answer: the apex is not a tenant's to route.
func resolveHosterSubdomain(sub string, hd services.HosterDomain, blocked map[string]bool) (string, bool, error) {
	if !validate.ValidateSubdomain(sub, hd.Validation) {
		return "", false, fmt.Errorf("subdomain does not match the allowed format for %s", hd.Domain)
	}
	if blocked[sub] {
		return "", false, fmt.Errorf("subdomain %q is reserved", sub)
	}
	return sub + "." + hd.Domain, false, nil
}

// resolveBroughtDomain answers the rules for a domain the TENANT owns rather
// than one of ours. It reports isCustom=true on success so the caller runs the
// ownership gate and arms the claim: a domain reaching us through any input
// shape has to prove itself the same way.
func resolveBroughtDomain(dom string, hosters []services.HosterDomain, customEnabled bool, blocked map[string]bool) (string, bool, error) {
	if !customEnabled {
		return "", false, fmt.Errorf("custom domains are not enabled")
	}
	if !validate.IsHostname(dom, 1) {
		return "", false, fmt.Errorf("invalid custom domain format")
	}
	labels := strings.Split(dom, ".")
	// Apex (mc.de = 2 labels) up to apex + 2 subdomains (a.b.c.d = 4 labels)
	if len(labels) < 2 || len(labels) > 4 {
		return "", false, fmt.Errorf("custom domain may have at most two subdomain levels")
	}
	// No reserved-label check here. The list keeps names like admin.<our
	// domain> off our hoster domains; on a domain the customer has to prove
	// they own, "play" or "mc" impersonates nobody, and refusing it turned away
	// the most common name a server has.
	_ = blocked
	for _, h := range hosters {
		if dom == h.Domain || strings.HasSuffix(dom, "."+h.Domain) {
			return "", false, fmt.Errorf("custom domain may not be a subdomain of a hoster domain (%s) — use the subdomain picker instead", h.Domain)
		}
	}
	return dom, true, nil
}

// loadGatewayDomainConfig reads the hoster-domain list + custom flag straight
// from the settings store. Mirrors SettingsHandler.LoadGatewayDomainConfig
// but inlined here so GatewayHandler doesn't need a SettingsHandler reference.
// The error is a failed read, never a setting nobody saved.
func (h *GatewayHandler) loadGatewayDomainConfig() ([]services.HosterDomain, bool, string, error) {
	var failed error
	get := func(key string) string {
		v, err := h.d.Store.GetSetting(key)
		if failed == nil && services.SettingReadFailed(err) {
			failed = fmt.Errorf("read %s: %w", key, err)
		}
		return v
	}
	raw := get("gateway_hoster_domains")
	var hosters []services.HosterDomain
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &hosters)
	}
	enabled := get("gateway_custom_domains_enabled")
	cname := get("gateway_cname_target")
	return hosters, enabled == "true", cname, failed
}

// loadBlockedRoutePrefixes returns the reserved leftmost-label set as a lookup
// map. Unset (raw == "") falls back to the protective default shared with the
// settings handler; an explicitly-saved list (even empty) is honored as-is.
func (h *GatewayHandler) loadBlockedRoutePrefixes() map[string]bool {
	raw, _ := h.d.Store.GetSetting("gateway_blocked_route_prefixes")
	var list []string
	if raw == "" {
		list = services.DefaultBlockedRoutePrefixes
	} else {
		_ = json.Unmarshal([]byte(raw), &list)
	}
	m := make(map[string]bool, len(list))
	for _, p := range list {
		p = strings.ToLower(strings.TrimSpace(p))
		if p != "" {
			m[p] = true
		}
	}
	return m
}

// DeleteServerRoute DELETE /api/servers/{id}/routes/{domain} - queues removal
// of one of this server's routes. Ownership is enforced at the route by
// network.write; this only verifies the domain really belongs to the server
// named in the path.
func (h *GatewayHandler) DeleteServerRoute(w http.ResponseWriter, r *http.Request) {
	serverID := httpx.MustAtoi(mux.Vars(r)["id"])
	domain := mux.Vars(r)["domain"]

	if domain == "" {
		http.Error(w, "domain required", http.StatusBadRequest)
		return
	}

	// Ownership is enforced at the route via RequireCap(network.write) (Phase 4
	// Task 11); this only validates the route belongs to this server. For admins
	// too: the capability was resolved against {id}, so skipping this let a
	// platform server's id delete any route, a customer's included. Deleting any
	// route by name is DELETE /api/gateway/routes/{domain} (topology.write).
	server, serr := h.d.Store.GetServerByID(serverID)
	if serr != nil || server == nil {
		http.Error(w, "server not found", http.StatusNotFound)
		return
	}
	rg, merr := services.ActiveRemoteGateway(h.d.GatewayRemote, h.d.RemoteGateway)
	if gate.GatewayModeError(w, merr) {
		return
	}
	if rg != nil {
		h.deleteServerRouteRemote(w, rg, server.UUID, domain)
		return
	}
	all := services.GetRoutesFromRedis(h.ctx(), h.d.Redis)
	found := false
	for _, rt := range all {
		// The shared predicate, not a narrower copy: a route written before
		// server_uuid was persisted carries only target_ip, and checking one
		// field answered "not found" for a route that is plainly this server's.
		if rt.Domain == domain && services.RouteBelongsToServer(rt, server.UUID) {
			found = true
			break
		}
	}
	if !found {
		http.Error(w, "Route not found for this server", http.StatusNotFound)
		return
	}

	if err := h.d.Gateway.DeleteRoute(domain); err != nil {
		http.Error(w, "Failed to delete route", http.StatusInternalServerError)
		return
	}
	// The route's editions go with it, so a domain registered again later
	// starts as Java only. Best-effort: a leftover row only matters if the same
	// name comes back, and the next delete or save removes it.
	if err := h.d.Store.DeleteRouteEdition(domain); err != nil {
		log.Printf("route %s: delete editions: %v", domain, err)
	} else if err := h.bedrockService().PublishEditions(h.ctx(), services.BedrockActive(r.Context(), h.d.FeatureFlags)); err != nil {
		log.Printf("route %s: publish editions: %v", domain, err)
	}

	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(map[string]string{"message": "Route deletion queued"})
}

// deleteServerRouteRemote is DeleteServerRoute on the managed gateway: the
// local rows say which addresses are the server's, the provider deletes. Bedrock
// is not offered there, so there are no published editions to update.
func (h *GatewayHandler) deleteServerRouteRemote(w http.ResponseWriter, rg *services.RemoteGateway, serverUUID, domain string) {
	domains, err := rg.ServerDomains(serverUUID)
	if err != nil {
		log.Printf("delete route %s: %v", domain, err)
		gate.WriteGatewayError(w, http.StatusInternalServerError, "internal", "Failed to delete route")
		return
	}
	if !slices.Contains(domains, domain) {
		gate.WriteGatewayError(w, http.StatusNotFound, "not_found", "Route not found for this server")
		return
	}
	if err := h.d.Gateway.DeleteRoute(domain); err != nil {
		if !gate.GatewayProviderError(w, err) {
			log.Printf("delete route %s: %v", domain, err)
			gate.WriteGatewayError(w, http.StatusInternalServerError, "internal", "Failed to delete route")
		}
		return
	}
	if err := h.d.Store.DeleteRouteEdition(domain); err != nil {
		log.Printf("route %s: delete editions: %v", domain, err)
	}
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(map[string]string{"message": "Route deletion queued"})
}

// proxyProtocolOff answers 409 for a request to switch forwarding ON while the
// operator has not enabled real player IP forwarding, and reports whether it
// answered. The switches only do anything once every gateway piece that carries
// the address is deployed, so until then turning one on is refused.
//
// Turning one OFF is never refused: an operator who disables the platform
// setting must not leave an owner stuck with forwarding they cannot remove.
func (h *GatewayHandler) proxyProtocolOff(w http.ResponseWriter, r *http.Request, enabled bool) bool {
	if !enabled || (h.d.FeatureFlags != nil && h.d.FeatureFlags.IsProxyProtocolEnabled(r.Context())) {
		return false
	}
	httpx.SendJSONErrorCode(w, "Real player IP forwarding is not enabled on this platform.", "proxy_protocol_disabled", http.StatusConflict)
	return true
}

// proxyProtocolNoLink answers 409 for a request to switch forwarding ON unless
// every matching route's link (its tunnel_id) has announced client-addr, and
// reports whether it answered. A server set to expect PROXY cannot be joined
// through a link that does not write the header, and the edge falls back to
// the header-less stream for exactly that link, so enabling it there locks the
// players out. It fails closed: a Redis error refuses too.
func (h *GatewayHandler) proxyProtocolNoLink(w http.ResponseWriter, r *http.Request, belongs func(services.GatewayRoute) bool) bool {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	routes, err := services.ReadRoutesFromRedis(ctx, h.d.Redis)
	if err != nil {
		log.Printf("proxy-protocol: link check: %v", err)
		httpx.SendJSONErrorCode(w, "Could not check the links of this server's routes. Try again.", "link_check_failed", http.StatusConflict)
		return true
	}
	found := false
	for _, rt := range routes {
		if !belongs(rt) {
			continue
		}
		found = true
		ok, err := services.LinkAnnouncesCap(ctx, h.d.Redis, rt.TunnelID, nodeops.LinkCapClientAddr)
		if err != nil {
			log.Printf("proxy-protocol: link check: route %s: %v", rt.Domain, err)
			httpx.SendJSONErrorCode(w, "Could not check the links of this server's routes. Try again.", "link_check_failed", http.StatusConflict)
			return true
		}
		if !ok {
			httpx.SendJSONErrorCode(w, fmt.Sprintf("The link of route %s has not reported that it can pass the player IP. Update the link, then try again.", rt.Domain), "link_without_client_addr", http.StatusConflict)
			return true
		}
	}
	if !found {
		httpx.SendJSONErrorCode(w, proxyProtocolNoRoutesText, "no_routes", http.StatusConflict)
		return true
	}
	return false
}

const proxyProtocolNoRoutesText = "This server has no gateway route yet. Add a route first."

// proxyProtocolNoKit is proxyProtocolNoLink on the managed gateway: every route
// of the server must sit on a node kit that is online and announced
// client-addr. Same answers, and it fails closed the same way.
func (h *GatewayHandler) proxyProtocolNoKit(w http.ResponseWriter, r *http.Request, rg *services.RemoteGateway, serverUUID string) bool {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	routes, gap, err := rg.ClientAddrGap(ctx, serverUUID)
	switch {
	case err != nil:
		log.Printf("proxy-protocol: link check: %v", err)
		httpx.SendJSONErrorCode(w, "Could not check the links of this server's routes. Try again.", "link_check_failed", http.StatusConflict)
	case routes == 0:
		httpx.SendJSONErrorCode(w, proxyProtocolNoRoutesText, "no_routes", http.StatusConflict)
	case gap != "":
		httpx.SendJSONErrorCode(w, fmt.Sprintf("The link of route %s has not reported that it can pass the player IP. Update the link, then try again.", gap), "link_without_client_addr", http.StatusConflict)
	default:
		return false
	}
	return true
}

// decodeProxyProtocolBody reads {"enabled": bool}. The field is required: a
// body without it must not read as "switch it off".
func decodeProxyProtocolBody(r *http.Request) (bool, bool) {
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Enabled == nil {
		return false, false
	}
	return *req.Enabled, true
}

// SetServerProxyProtocol PATCH /api/servers/{id}/proxy-protocol - switches
// real player IP forwarding (a PROXY v2 header from the gateway) for one
// server. Body {"enabled": bool}. The server software must be configured to
// expect the header, or every player is refused.
//
// The column is the truth and is written first; the node key and the hub
// message follow it. A failure after the column answers 502 so the caller saves
// again, which rewrites all three. On the managed gateway, turning it on asks
// the provider for the first route before anything is stored, and its refusal
// is the answer.
func (h *GatewayHandler) SetServerProxyProtocol(w http.ResponseWriter, r *http.Request) {
	srv, err := h.d.Store.GetServerByID(httpx.MustAtoi(mux.Vars(r)["id"]))
	if err != nil || srv == nil {
		httpx.SendJSONError(w, "Server not found", http.StatusNotFound)
		return
	}
	if guard.RefuseIfSuspended(w, r, h.d.Store, h.d.SuspendGrace, srv) {
		return
	}
	mode, ok := decodeProxyModeBody(r)
	if !ok {
		httpx.SendJSONError(w, `Invalid request: expected {"mode": "auto"|"on"|"off"}`, http.StatusBadRequest)
		return
	}
	// Off is never refused, not even while the mode is unreadable; only on and
	// auto depend on which gateway carries the routes.
	rg, merr := services.ActiveRemoteGateway(h.d.GatewayRemote, h.d.RemoteGateway)
	if mode != store.ProxyModeOff && gate.GatewayModeError(w, merr) {
		return
	}
	if mode == store.ProxyModeAuto {
		// The auto reconcile runs only against the local gateway.
		if rg != nil {
			httpx.SendJSONErrorCode(w, "Auto is not available with the managed gateway. Choose on or off.", "gateway_remote", http.StatusConflict)
			return
		}
		h.setServerProxyAuto(w, r, srv)
		return
	}
	enabled := mode == store.ProxyModeOn
	if h.proxyProtocolOff(w, r, enabled) {
		return
	}
	if enabled && rg != nil {
		if h.proxyProtocolNoKit(w, r, rg, srv.UUID) {
			return
		}
	} else if enabled && h.proxyProtocolNoLink(w, r, func(rt services.GatewayRoute) bool { return services.RouteBelongsToServer(rt, srv.UUID) }) {
		return
	}
	var hub interface {
		SetServerProxyProtocol(serverUUID string, enabled bool) error
	} = h.d.Gateway
	if enabled && rg != nil {
		// The managed provider is asked BEFORE anything is stored, so its
		// refusal leaves the switch as it was instead of showing it on while
		// the outbox retries in vain. Asked once: the write below skips it.
		if err := rg.SetServerProxyProtocol(srv.UUID, true); err != nil {
			// The shared mapping reads no_routes as voice chat's refusal.
			var ae *remotegw.APIError
			if errors.As(err, &ae) && ae.Code == "no_routes" {
				gate.WriteGatewayError(w, http.StatusConflict, "no_routes", proxyProtocolNoRoutesText)
				return
			}
			if !gate.GatewayProviderError(w, err) {
				log.Printf("proxy-protocol: server %d: %v", srv.ID, err)
				httpx.SendJSONError(w, "Failed to save the setting", http.StatusInternalServerError)
			}
			return
		}
		hub = proxyProtocolSent{}
	}
	if err := h.d.Store.SetServerProxyMode(srv.ID, mode); err != nil {
		log.Printf("proxy-protocol: server %d: mode: %v", srv.ID, err)
		if _, sent := hub.(proxyProtocolSent); sent {
			// The provider already switched it on while this platform still
			// says off; turning it off again is only ever queued.
			if uerr := rg.SetServerProxyProtocol(srv.UUID, false); uerr != nil {
				log.Printf("proxy-protocol: server %d: undo on the provider not queued: %v", srv.ID, uerr)
			}
		}
		httpx.SendJSONError(w, "Failed to save the setting", http.StatusInternalServerError)
		return
	}
	if err := services.ApplyServerProxyProtocol(r.Context(), h.d.Store, h.d.Redis, hub, srv.ID, srv.UUID, enabled); err != nil {
		log.Printf("proxy-protocol: server %d: %v", srv.ID, err)
		switch {
		case errors.Is(err, services.ErrProxyProtocolNodeKey):
			httpx.SendJSONError(w, "The setting was saved, but the node could not be told. Save again to apply it.", http.StatusBadGateway)
		case errors.Is(err, services.ErrProxyProtocolHub):
			httpx.SendJSONError(w, "The setting was saved, but the gateway could not be told. Save again to apply it.", http.StatusBadGateway)
		default:
			httpx.SendJSONError(w, "Failed to save the setting", http.StatusInternalServerError)
		}
		return
	}
	// The owner's own choice supersedes a pending request from an install, and
	// turning it on vouches for the sub-server that is running.
	services.ForgetProxyProtocolInstall(r.Context(), h.d.Redis, srv.UUID)
	if enabled {
		if err := services.MarkProxyProtocolSubConfigured(r.Context(), h.d.Redis, srv.UUID, srv.ActiveSubServer); err != nil {
			log.Printf("proxy-protocol: server %d: recording %s: %v", srv.ID, srv.ActiveSubServer, err)
		}
	}
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "proxyProtocol": enabled, "mode": mode})
}

// proxyProtocolSent stands in for the gateway once the switch already reached
// the managed provider.
type proxyProtocolSent struct{}

func (proxyProtocolSent) SetServerProxyProtocol(string, bool) error { return nil }

// decodeProxyModeBody reads {"mode": "auto"|"on"|"off"}, or the older
// {"enabled": bool} (true = on, false = off). One of the two is required: an
// empty body must not read as "switch it off".
func decodeProxyModeBody(r *http.Request) (string, bool) {
	var req struct {
		Mode    *string `json:"mode"`
		Enabled *bool   `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return "", false
	}
	switch {
	case req.Mode != nil:
		return *req.Mode, store.ValidProxyMode(*req.Mode)
	case req.Enabled != nil && *req.Enabled:
		return store.ProxyModeOn, true
	case req.Enabled != nil:
		return store.ProxyModeOff, true
	}
	return "", false
}

// setServerProxyAuto stores "auto" and makes the applied forwarding safe at
// once: forwarding the server has not shown it expects is switched off now,
// and the reconcile (services/proxy_protocol_auto.go) turns it on within 20 s
// once the node reports that it does. Never refused: auto cannot lock anyone
// out.
func (h *GatewayHandler) setServerProxyAuto(w http.ResponseWriter, r *http.Request, srv *models.Server) {
	if err := h.d.Store.SetServerProxyMode(srv.ID, store.ProxyModeAuto); err != nil {
		log.Printf("proxy-protocol: server %d: mode: %v", srv.ID, err)
		httpx.SendJSONError(w, "Failed to save the setting", http.StatusInternalServerError)
		return
	}
	ready, _ := h.d.Redis.Get(r.Context(), services.ServerProxyReadyKey(srv.UUID)).Result()
	if srv.ProxyProtocol && ready != "1" {
		if err := services.ApplyServerProxyProtocol(r.Context(), h.d.Store, h.d.Redis, h.d.Gateway, srv.ID, srv.UUID, false); err != nil {
			log.Printf("proxy-protocol: server %d: auto: %v", srv.ID, err)
			httpx.SendJSONError(w, "The setting was saved, but forwarding could not be switched off yet. Save again.", http.StatusBadGateway)
			return
		}
	}
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "mode": store.ProxyModeAuto, "proxyProtocol": srv.ProxyProtocol && ready == "1"})
}

// GetServerProxyProtocol GET /api/servers/{id}/proxy-protocol - the owner's
// mode, the forwarding applied now, and what the server's status ping showed:
// "yes" (expects a PROXY header), "no", or "unknown" (not reported yet, or an
// older node).
func (h *GatewayHandler) GetServerProxyProtocol(w http.ResponseWriter, r *http.Request) {
	srv, err := authz.ServerByID(r.Context(), h.d.Store, httpx.MustAtoi(mux.Vars(r)["id"]))
	if err != nil || srv == nil {
		httpx.SendJSONError(w, "Server not found", http.StatusNotFound)
		return
	}
	mode, err := h.d.Store.GetServerProxyMode(srv.ID)
	if err != nil {
		httpx.SendJSONError(w, "Failed to read the setting", http.StatusInternalServerError)
		return
	}
	detected := "unknown"
	if h.d.Redis != nil {
		switch v, _ := h.d.Redis.Get(r.Context(), services.ServerProxyReadyKey(srv.UUID)).Result(); v {
		case "1":
			detected = "yes"
		case "0":
			detected = "no"
		}
	}
	out := map[string]interface{}{"success": true, "mode": mode, "active": srv.ProxyProtocol, "detected": detected}
	// Auto's reconcile runs only against the local gateway; say so instead of
	// showing a mode that never acts.
	rg, merr := services.ActiveRemoteGateway(h.d.GatewayRemote, h.d.RemoteGateway)
	if gate.GatewayModeError(w, merr) {
		return
	}
	if rg != nil {
		out["autoAvailable"] = false
		// What a stored auto does here: nothing, so it reads as off. The row
		// keeps auto for a switch back to the local gateway.
		if mode == store.ProxyModeAuto {
			out["mode"] = store.ProxyModeOff
		}
	}
	json.NewEncoder(w).Encode(out)
}
