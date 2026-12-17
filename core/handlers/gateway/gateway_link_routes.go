package gateway

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"

	"dylaris-core/handlers/access"
	"dylaris-core/handlers/guard"
	"dylaris-core/services/storeclient"

	"dylaris-core/handlers/httpx"
	"dylaris-core/handlers/reqctx"
	"dylaris-core/handlers/validate"
	"dylaris-core/services"
	"dylaris-core/store"

	"github.com/gorilla/mux"
)

// Route-only ("via Link") routes: a protected address pointed at a server
// the customer runs on their OWN machine, reached through their own outbound Link
// tunnel — no managed node, no exposed origin. The customer runs one link
// container that talks to Core over HTTPS; the edge opens a stream on their Link
// and the Link dials the LOCAL target. Splice + rolling updates work exactly as for a
// managed server, because it uses the same tunnel path. The Link's own
// allow-list (LINK_ALLOWED_TARGETS) is the authority on what it will dial.

// validateLocalTarget sanity-checks a route-only target. The target is dialed by
// the customer's Link on its LOCAL network, so LAN / loopback / private addresses
// are EXPECTED and allowed here — the Link, not Core, decides what it will dial.
// We only reject empty or malformed input.
func validateLocalTarget(host string) error {
	host = strings.TrimSpace(strings.ToLower(host))
	if host == "" {
		return fmt.Errorf("target host is required")
	}
	// The Link treats exactly one address as "this machine": 127.0.0.1, which it
	// allows without a list and rewrites to the host on Docker Desktop. ::1 gets
	// neither, so the route would be refused by the Link with nothing in the
	// panel saying why.
	if ip := net.ParseIP(host); ip != nil {
		// Any other spelling of loopback, ::1 or ::ffff:127.0.0.1 alike.
		if ip.IsLoopback() && strings.Contains(host, ":") {
			return fmt.Errorf("use 127.0.0.1 for this machine")
		}
		return nil // any other IP literal, including LAN / loopback
	}
	// Hostname (e.g. localhost, my-pc.local): basic format check, no wildcard.
	if !validate.IsHostname(host, 1) {
		return fmt.Errorf("invalid target host")
	}
	return nil
}

// effectiveRouteLimit resolves the cap on addresses ON OUR DOMAINS for one
// tenant. Returns nil for "no cap".
//
// Four scopes, most specific first: "admin:<id>" (an operator's ceiling over
// the purchase), "user:<id>" (what the store sold), then "user_default", then
// "global". A scope with NO ROW says nothing and the next one is asked. A scope
// WITH a row answers, and its answer may be NULL - "I am set, and I set no cap" -
// which is a decision and therefore stops the walk.
//
// That distinction is the whole point. This used to be one int where 0 meant
// "disabled" at the user scope and "ignore me" at the other two, so the same
// stored number meant two different things depending on which row it sat in, and
// a computed zero from the store was silently rewritten into "no override" and
// fell through to a scope nobody had set - which is unlimited. Now zero means
// none wherever it is, and absence is spelled by the row not existing.
//
// Only sql.ErrNoRows is "no row". Any other read failure is returned: read as
// "no row", it walked on to "no cap" and let a capped or disabled tenant create
// routes while the database was failing.
func (h *GatewayHandler) effectiveRouteLimit(userID string) (*int64, error) {
	for _, scope := range []string{storeclient.AdminRouteScope(userID), storeclient.UserRouteScope(userID), "user_default", "global"} {
		l, err := h.d.Store.GetGatewayRouteLimit(scope)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("route limit %s: %w", scope, err)
		}
		if err != nil || l == nil {
			continue // no row here: ask the next scope
		}
		if l.MaxRoutes == nil {
			return nil, nil // set, and explicitly no cap
		}
		n := int64(*l.MaxRoutes)
		return &n, nil
	}
	return nil, nil
}

// routeStats is what an account holds: addresses on our domains, routes on
// its own domains, and whether the domain asked about is already its route-only
// entry.
type routeStats struct {
	ours, custom int
	ownsDomain   bool
	bases        []string // our domains, as the count above used them
}

// ownerRouteStats counts the tenant's addresses on our domains and, in the same
// pass, reports whether `domain` is one they ALREADY hold.
//
// The second answer is what separates creating an address from editing one. A
// tenant changes a route's target by posting the same domain again - that is the
// only overwrite CreateRouteViaLink permits - and the allowance check counts
// what they already hold. Without this, a tenant sitting exactly on their cap
// could not change the port of a route THEY OWN: the check would refuse them
// over the very route it was counting, and the message would tell them to buy
// more addresses to keep the number of addresses the same.
//
// Managed routes count too, through the server they serve: the hub publishes
// them with no owner_id, and matching on owner_id alone made every server route
// free - a tenant capped at N addresses could hold any number of them.
func (h *GatewayHandler) ownerRouteStats(userID, domain string) (routeStats, error) {
	var st routeStats
	owned, err := services.OwnedServerUUIDs(h.d.Store, userID)
	if err != nil {
		return st, err
	}
	raw, err := h.d.Store.GetSetting(services.HosterDomainsSettingKey)
	if services.SettingReadFailed(err) {
		return st, err
	}
	bases := services.HosterBaseDomains(raw)
	st.bases = bases
	domain = strings.ToLower(strings.TrimSpace(domain))
	count := func(d string) {
		if services.DomainIsOurs(d, bases) {
			st.ours++
		} else {
			st.custom++
		}
	}
	// Route-only entries come from their durable rows, by owner, so the cost
	// follows the tenant and not the size of the platform's route table.
	// ownsDomain is only ever true for these: a route-only entry is the only
	// kind CreateRouteViaLink will overwrite, so it is the only kind an edit can
	// be. A managed server's route on the same domain would otherwise wave the
	// allowance check through for a request the gateway then refuses anyway.
	mine, err := h.d.Store.ListCoreLinkRoutesByOwner(userID)
	if err != nil {
		return st, err
	}
	for _, rt := range mine {
		if domain != "" && strings.EqualFold(rt.Domain, domain) {
			st.ownsDomain = true
		}
		count(rt.Domain)
	}
	// Managed routes carry no owner, so they are still found through the
	// servers the tenant owns.
	for _, rt := range services.GetRoutesFromRedis(h.ctx(), h.d.Redis) {
		if !rt.CoreOwned && services.RouteHeldBy(rt, userID, owned) {
			count(rt.Domain)
		}
	}
	return st, nil
}

// customDomainCapFor is services.CustomDomainCapFor, which the over-limit sweep
// shares.
func customDomainCapFor(st store.Store, userID string) (limit *int64, scoped bool, err error) {
	return services.CustomDomainCapFor(st, userID)
}

// The external API maps these two messages to the public codes link_limit and
// route_limit by fragment (externalErrorCodes); the tests build them here too.
func linkLimitMessage(limit int64) string { return fmt.Sprintf("Link limit reached (%d)", limit) }

func ourDomainsCapMessage(limit int64) string {
	return fmt.Sprintf("You have used all %d addresses on our domains. Point your own domain at us instead.", limit)
}

// customDomainCapError is the refusal for an account at its cap, or "".
func (h *GatewayHandler) customDomainCapError(userID string, held int) (string, error) {
	limit, _, err := customDomainCapFor(h.d.Store, userID)
	if err != nil {
		return "", err
	}
	if !services.AtOrOver(limit, int64(held)) {
		return "", nil
	}
	return fmt.Sprintf("You have reached the limit of %d routes on your own domains.", *limit), nil
}

// resolveOwnedLinkToken confirms the caller owns the link kit identified by
// linkID and returns its derived Link tunnel token. Ownership is enforced by
// only ever looking at the caller's own kits, so a tenant can never point a
// route at another tenant's Link.
func (h *GatewayHandler) resolveOwnedLinkToken(userID, linkID string) (string, error) {
	linkID = strings.TrimSpace(linkID)
	if linkID == "" {
		return "", fmt.Errorf("link is required")
	}
	kits, err := h.d.Store.ListWarpAPIKeysByOwner(userID)
	if err != nil {
		return "", errLinksUnreadable
	}
	for _, k := range kits {
		if k.NodeID == linkID {
			// A retiring kit is being emptied: routes already on it keep working
			// and may be moved off or deleted, nothing new lands on it.
			if k.RetireAt != nil {
				return "", errKitRetiring
			}
			return h.d.Gateway.LinkToken(linkID), nil
		}
	}
	return "", fmt.Errorf("unknown link")
}

// kitRetiringMessage refuses a write onto a retiring link kit (code kit_retiring).
const kitRetiringMessage = "This link is retiring: it accepts no new routes or features and is revoked at its retire time. Use another link."

var errKitRetiring = errors.New(kitRetiringMessage)

// errLinksUnreadable is a store fault, answered 500 so a client retries it
// rather than reading it as a refusal of its input.
var errLinksUnreadable = errors.New("failed to load your links")

// linkTokenRetiring reports whether token belongs to one of owner's retiring
// kits. A failed read answers false: the worst that lets through is a feature
// switched on for a kit that is gone within hours anyway.
func (h *GatewayHandler) linkTokenRetiring(ownerID, token string) bool {
	kits, err := h.d.Store.ListWarpAPIKeysByOwner(ownerID)
	if err != nil {
		log.Printf("link routes: retiring check for %s: %v", ownerID, err)
		return false
	}
	for _, k := range kits {
		if k.RetireAt != nil && k.NodeID != "" && h.d.Gateway.LinkToken(k.NodeID) == token {
			return true
		}
	}
	return false
}

// CreateLinkRoute POST /api/gateway/link-routes — authed, gateway-gated. 409
// means the domain is already routed to someone else.
func (h *GatewayHandler) CreateLinkRoute(w http.ResponseWriter, r *http.Request) {
	userID := r.Context().Value("userID").(string)
	if !access.RouteOnlyActive(h.d.FeatureFlags, r) {
		httpx.SendJSONError(w, "Route-only is not enabled", http.StatusForbidden)
		return
	}
	// The same gate minting a kit passes. Only the panel checked it before, so a
	// suspended tenant could still claim addresses through the API.
	if !guard.RequireEntitlement(r, w, guard.Entitlement{Store: h.d.Store, Flags: h.d.FeatureFlags, StoreEnabled: h.d.StoreEnabled, Storefront: storeclient.Client{URL: h.d.StoreURL, SharedKey: h.d.StoreSharedKey}}, userID, services.EntitlementRouteOnly) {
		return
	}

	var req struct {
		LinkID       string `json:"linkId"`
		Domain       string `json:"domain"`
		Subdomain    string `json:"subdomain"`
		HosterDomain string `json:"hosterDomain"`
		CustomDomain string `json:"customDomain"`
		TargetHost   string `json:"targetHost"`
		TargetPort   int    `json:"targetPort"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request", http.StatusBadRequest)
		return
	}
	if req.TargetPort == 0 {
		req.TargetPort = 25565
	}
	if req.TargetPort < 1 || req.TargetPort > 65535 {
		http.Error(w, "Invalid target port", http.StatusBadRequest)
		return
	}
	if err := validateLocalTarget(req.TargetHost); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Resolve (and authorize) the tenant's Link before doing anything else.
	linkToken, err := h.resolveOwnedLinkToken(userID, req.LinkID)
	if errors.Is(err, errKitRetiring) {
		httpx.SendJSONErrorCode(w, kitRetiringMessage, "kit_retiring", http.StatusConflict)
		return
	}
	if errors.Is(err, errLinksUnreadable) {
		http.Error(w, "Failed to load your links. Try again.", http.StatusInternalServerError)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Route creation switched off for this account is an operator decision about
	// the tenant, not about a domain, so it is answered before anything else -
	// and before any input validation can turn it into a confusing 400.
	limit, err := h.effectiveRouteLimit(userID)
	if err != nil {
		http.Error(w, "Could not check your allowance", http.StatusInternalServerError)
		return
	}
	if limit != nil && *limit == 0 {
		http.Error(w, "Route creation is disabled for your account", http.StatusForbidden)
		return
	}

	// isCustomDomain comes from the resolver rather than from which FIELD was
	// used: a tenant's raw FQDN is normalised into a brought domain, and reading
	// the field here would have left that one unproven.
	finalDomain, isCustomDomain, err := h.resolveRouteDomain(&struct {
		Domain       string `json:"domain"`
		Subdomain    string `json:"subdomain"`
		HosterDomain string `json:"hosterDomain"`
		CustomDomain string `json:"customDomain"`
		TargetPort   int    `json:"targetPort"`
	}{
		Domain: req.Domain, Subdomain: req.Subdomain, HosterDomain: req.HosterDomain,
		CustomDomain: req.CustomDomain, TargetPort: req.TargetPort,
	}, reqctx.IsAdmin(r))
	if isGateFault(err) {
		writeGateRefusal(w, err)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// The allowance itself can only be spent once we know whose domain this is: a
	// route the tenant points at us from their OWN domain costs the allowance
	// nothing, so refusing it on a full one would deny something we do not ration.
	//
	// An edit spends nothing either - see ownerRouteStats.
	stats, err := h.ownerRouteStats(userID, finalDomain)
	if err != nil {
		http.Error(w, "Could not count your routes", http.StatusInternalServerError)
		return
	}
	if !stats.ownsDomain && services.DomainIsOurs(finalDomain, stats.bases) && services.AtOrOver(limit, int64(stats.ours)) {
		http.Error(w, ourDomainsCapMessage(*limit), http.StatusForbidden)
		return
	}
	if !stats.ownsDomain && isCustomDomain && !reqctx.IsAdmin(r) {
		msg, err := h.customDomainCapError(userID, stats.custom)
		if err != nil {
			http.Error(w, "Could not check your allowance", http.StatusInternalServerError)
			return
		}
		if msg != "" {
			http.Error(w, msg, http.StatusForbidden)
			return
		}
	}

	// Ownership proof for a domain the tenant brought themselves. Admins skip it.
	if gErr := h.customDomainGate(r, userID, finalDomain, isCustomDomain); gErr != nil {
		writeGateRefusal(w, gErr)
		return
	}
	if strings.HasPrefix(finalDomain, "*.") {
		http.Error(w, "Wildcard domains are not allowed for route-only", http.StatusBadRequest)
		return
	}

	host := strings.TrimSpace(strings.ToLower(req.TargetHost))
	if host == "localhost" {
		// Same reason as ::1 in validateLocalTarget, but unambiguous enough to
		// fix rather than refuse.
		host = "127.0.0.1"
	}
	if err := h.d.Gateway.CreateRouteViaLink(userID, finalDomain, linkToken, host, req.TargetPort); err != nil {
		msg := err.Error()
		if errors.Is(err, services.ErrRouteSuspended) {
			http.Error(w, msg, http.StatusConflict)
		} else if errors.Is(err, services.ErrRouteDomainTaken) {
			// Same wording the availability hint uses, and deliberately silent
			// about who holds it.
			http.Error(w, fmt.Sprintf("%s is already in use", finalDomain), http.StatusConflict)
		} else if strings.Contains(msg, "disabled") {
			http.Error(w, msg, http.StatusForbidden)
		} else {
			http.Error(w, fmt.Sprintf("Failed to create route: %s", msg), http.StatusInternalServerError)
		}
		return
	}
	// After the route exists, not before - see armCustomDomainClaim.
	ownershipNotice := h.armCustomDomainClaim(r, userID, finalDomain, isCustomDomain)

	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "message": "Route created",
		"domain": finalDomain, "ownershipNotice": ownershipNotice})
}

// routeSuspended reports whether the owner's stored row for that domain is
// suspended. A read failure counts as suspended: refusing a delete is
// recoverable, handing the owner a way around a takedown is not.
func (h *GatewayHandler) routeSuspended(ownerID, domain string) bool {
	rows, err := h.d.Store.ListCoreLinkRoutesByOwner(ownerID)
	if err != nil {
		log.Printf("route %s: read suspension: %v", domain, err)
		return true
	}
	for _, rt := range rows {
		if rt.Domain == domain {
			return rt.SuspendedAt != nil
		}
	}
	return false
}

// coreRouteOwned reports whether this tenant may change that route, with the
// table's read error, returned only when Redis does not show the route as the
// caller's either.
//
// The stored row is asked first and the live Redis entry second, because either
// one proves ownership and they can disagree: a route whose Redis entry is gone
// is exactly the route a tenant most wants to delete, and asking only the cache
// meant the delete answered "Route not found" for something the panel had just
// listed. The reverse gap is the create path's rollback window.
func (h *GatewayHandler) coreRouteOwned(userID, domain string) (bool, error) {
	rows, err := h.d.Store.ListCoreLinkRoutes()
	if err == nil {
		for _, rt := range rows {
			if rt.Domain == domain && rt.OwnerID == userID {
				return true, nil
			}
		}
	}
	for _, rt := range services.GetRoutesFromRedis(h.ctx(), h.d.Redis) {
		if rt.Domain == domain && rt.CoreOwned && rt.OwnerID == userID {
			return true, nil
		}
	}
	return false, err
}

// ListLinkRoutes GET /api/gateway/link-routes — the caller's route-only entries.
func (h *GatewayHandler) ListLinkRoutes(w http.ResponseWriter, r *http.Request) {
	userID := r.Context().Value("userID").(string)

	// Which LINK each route runs through, resolved here because only this side
	// can. A route stores the link's derived tunnel TOKEN, which is a secret and
	// must not be listed; the panel knows kits by their link id. Without the
	// translation the edit form cannot show which link a route uses, and a save
	// would quietly move it to whichever link happened to be selected.
	linkIDByToken := map[string]string{}
	if kits, err := h.d.Store.ListWarpAPIKeysByOwner(userID); err == nil {
		for _, k := range kits {
			if k.NodeID != "" {
				linkIDByToken[h.d.Gateway.LinkToken(k.NodeID)] = k.NodeID
			}
		}
	}

	// services.PublicRoute, so the tunnel token stays out of the response for the
	// same reason as everywhere else: it is the link's credential at the edge,
	// not a description of the route. LinkID is what the UI needs instead.
	type linkRoute struct {
		services.PublicRoute
		LinkID       string             `json:"link_id,omitempty"`
		Voice        linkRouteVoiceView `json:"voice"`
		VoiceAllowed bool               `json:"voice_allowed"`
		// Bedrock is this address's editions; BedrockAllowed whether this
		// caller may give an address Bedrock, BedrockActive whether the
		// platform switch is on (off pauses Bedrock without forgetting it).
		Bedrock        linkRouteBedrockView `json:"bedrock"`
		BedrockAllowed bool                 `json:"bedrock_allowed"`
		BedrockActive  bool                 `json:"bedrock_active"`
	}
	voice := map[string]*store.LinkRouteVoice{}
	if rows, err := h.d.Store.ListLinkRouteVoice(); err == nil {
		for i := range rows {
			voice[rows[i].Domain] = &rows[i]
		}
	} else {
		log.Printf("voice: list route voice ports: %v", err)
	}
	// Only a list with voice on anywhere reads what the voice name views need.
	var ni voiceNameInfo
	if len(voice) > 0 {
		var rows []*store.LinkRouteVoice
		for _, v := range voice {
			if v.OwnerID == userID {
				rows = append(rows, v)
			}
		}
		ni = h.loadVoiceNameInfo(services.GetEdgesFromRedis(h.ctx(), h.d.Redis), activeVoiceNames(rows...))
	}
	allowed := h.linkRouteVoiceAllowed(userID)
	var mine []services.GatewayRoute
	var domains []string
	for _, rt := range services.GetRoutesFromRedis(h.ctx(), h.d.Redis) {
		if rt.CoreOwned && rt.OwnerID == userID {
			mine = append(mine, rt)
			domains = append(domains, rt.Domain)
		}
	}
	bedrock := map[string]linkRouteBedrockView{}
	if len(mine) > 0 {
		bedrock = h.linkRouteBedrockViews(h.ctx(), domains)
	}
	bedrockAllowed := h.bedrockAllowed(r)
	bedrockActive := services.BedrockActive(r.Context(), h.d.FeatureFlags)
	// A managed account on the external API: the flags take the decision its
	// enables take, or they would hide switches that work. A failed lookup is
	// a server error, never a "false" a client would act on. The panel path
	// carries no mark and keeps the answer above.
	if managedAPICall(r, userID) {
		refusal, err := h.linkRouteVoiceRefused(r, userID)
		if err != nil {
			log.Printf("link routes of %s: voice permission: %v", userID, err)
			httpx.SendJSONError(w, "Could not read the route permissions. Try again.", http.StatusInternalServerError)
			return
		}
		// PublishEditions gives a managed account's addresses Bedrock whatever
		// the audience says, so it is active for them too.
		allowed, bedrockAllowed, bedrockActive = refusal == "", true, true
	} else if err := managedLookupErr(r, userID); err != nil && !(allowed && bedrockAllowed && bedrockActive) {
		log.Printf("link routes of %s: %v", userID, err)
		httpx.SendJSONError(w, "Could not read the route permissions. Try again.", http.StatusInternalServerError)
		return
	}
	out := make([]linkRoute, 0, len(mine))
	for _, rt := range mine {
		out = append(out, linkRoute{PublicRoute: rt.Public(), LinkID: linkIDByToken[rt.TunnelID],
			Voice: newLinkRouteVoiceView(voice[rt.Domain], ni), VoiceAllowed: allowed,
			Bedrock: bedrock[rt.Domain], BedrockAllowed: bedrockAllowed, BedrockActive: bedrockActive})
	}
	// Suspended routes are not in Redis; list them from their rows so the owner
	// sees what happened to the address instead of it silently disappearing.
	if rows, err := h.d.Store.ListCoreLinkRoutesByOwner(userID); err != nil {
		log.Printf("link routes: list suspended: %v", err)
	} else {
		for _, row := range rows {
			if row.SuspendedAt == nil {
				continue
			}
			dup := false
			for i := range out {
				if out[i].Domain == row.Domain {
					out[i].Suspended, out[i].SuspendedReason = true, row.SuspendedReason
					dup = true
				}
			}
			if dup {
				continue
			}
			out = append(out, linkRoute{PublicRoute: services.SuspendedPublicRoute(row), LinkID: linkIDByToken[row.LinkToken],
				Voice: newLinkRouteVoiceView(voice[row.Domain], ni), VoiceAllowed: allowed,
				BedrockAllowed: bedrockAllowed, BedrockActive: bedrockActive})
		}
	}
	json.NewEncoder(w).Encode(out)
}

// DeleteLinkRoute DELETE /api/gateway/link-routes/{domain} — owner-scoped.
func (h *GatewayHandler) DeleteLinkRoute(w http.ResponseWriter, r *http.Request) {
	userID := r.Context().Value("userID").(string)
	isAdmin := r.Context().Value("isAdmin").(bool)
	domain := mux.Vars(r)["domain"]
	if domain == "" {
		http.Error(w, "domain required", http.StatusBadRequest)
		return
	}
	if !isAdmin {
		// A table error is no "not yours": the customer's outbox takes
		// not_found on a delete as done and would forget a route we keep.
		owned, err := h.coreRouteOwned(userID, domain)
		if !owned && err != nil {
			routeLookupFailed(w, domain, err)
			return
		}
		if !owned {
			http.Error(w, "Route not found", http.StatusNotFound)
			return
		}
	}
	// Deleting would let the owner lift the suspension by creating the route
	// again. Only an admin removes a suspended route.
	if !isAdmin && h.routeSuspended(userID, domain) {
		http.Error(w, services.ErrRouteSuspended.Error(), http.StatusConflict)
		return
	}
	if err := h.d.Gateway.DeleteCoreOwnedRoute(domain); err != nil {
		http.Error(w, "Failed to delete route", http.StatusInternalServerError)
		return
	}
	// Its editions row went with the route (cascade); tell the gateway now
	// rather than at the next reconcile, so a domain registered again at once
	// starts as Java only. Best-effort: the reconcile repeats it.
	if h.d.Redis != nil {
		if err := h.bedrockService().PublishEditions(h.ctx(), services.BedrockActive(r.Context(), h.d.FeatureFlags)); err != nil {
			log.Printf("link route %s: publish editions: %v", domain, err)
		}
	}
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "message": "Route deleted"})
}

// SetLinkRouteProxyProtocol PATCH /api/gateway/link-routes/{domain}/proxy-protocol
// - switches real player IP forwarding on one route-only entry. Body
// {"enabled": bool}. Owner-scoped like the delete beside it; the server behind
// the customer's link must be configured to expect the header.
func (h *GatewayHandler) SetLinkRouteProxyProtocol(w http.ResponseWriter, r *http.Request) {
	userID := r.Context().Value("userID").(string)
	isAdmin := r.Context().Value("isAdmin").(bool)
	domain := mux.Vars(r)["domain"]
	if domain == "" {
		httpx.SendJSONError(w, "domain required", http.StatusBadRequest)
		return
	}
	if !isAdmin && !h.ownsCoreRouteOrFail(w, userID, domain) {
		return
	}
	if msg := guard.OwnerRefusal(h.d.Store, h.d.SuspendGrace, r, userID); msg != "" {
		httpx.SendJSONError(w, msg, http.StatusForbidden)
		return
	}
	enabled, ok := decodeProxyProtocolBody(r)
	if !ok {
		httpx.SendJSONError(w, `Invalid request: expected {"enabled": true|false}`, http.StatusBadRequest)
		return
	}
	if h.proxyProtocolOff(w, r, enabled) {
		return
	}
	if enabled {
		// A suspended route has no Redis entry, which the link check below
		// would answer as "add a route first".
		row, err := h.coreRoute(domain)
		if err != nil {
			routeLookupFailed(w, domain, err)
			return
		}
		if row != nil && row.SuspendedAt != nil {
			httpx.SendJSONErrorCode(w, services.ErrRouteSuspended.Error(), "route_suspended", http.StatusConflict)
			return
		}
	}
	if enabled && h.proxyProtocolNoLink(w, r, func(rt services.GatewayRoute) bool { return rt.Domain == domain }) {
		return
	}
	if err := h.d.Gateway.SetCoreOwnedRouteProxyProtocol(domain, enabled); err != nil {
		if errors.Is(err, services.ErrRouteNotStored) {
			httpx.SendJSONError(w, "Route not found", http.StatusNotFound)
			return
		}
		log.Printf("proxy-protocol: link route %s: %v", domain, err)
		httpx.SendJSONError(w, "Failed to update the route", http.StatusInternalServerError)
		return
	}
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "proxyProtocol": enabled})
}
