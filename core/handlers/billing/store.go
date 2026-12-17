package billing

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"dylaris-core/services/storeclient"

	"dylaris-core/handlers/httpx"
	"dylaris-core/models"
	"dylaris-core/services"
	"dylaris-core/store"
)

// Store-linking: the bridge between the platform Core (source of truth for the
// real user) and the dylaris.com storefront (passwordless accounts + billing).
// The two are decoupled; the only join is the Core user UUID, which the store
// holds (single-owned link). Core never stores a copy — it reads "linked" status
// from the store on demand.
//
// Trust model (two layers):
//   - STORE_SHARED_KEY = service-to-service trust (this is my partner store),
//     carried in the X-Store-Key header on store<->core calls. NOT a user proof.
//   - The link-token = user proof. Core mints a single-use, short-TTL token bound
//     to the authenticated panel user's UUID+email, then redirects the browser to
//     the store. The store exchanges the token (over the shared key) for {uuid,
//     email} and asks the user to confirm before persisting the link.

const (
	storeLinkTokenPrefix = "dylaris:store:linktoken:"
	storeLinkTokenTTL    = 10 * time.Minute
)

// StoreHandler serves the core-side store-linking endpoints.
type StoreHandler struct {
	d Deps
}

func NewStoreHandler(d Deps) *StoreHandler {
	return &StoreHandler{d: d}
}

// requireStoreKey enforces the service-to-service shared key (constant-time) and
// that the store integration is enabled. Returns true when the request may
// proceed; otherwise it writes the error response and returns false.
func (h *StoreHandler) requireStoreKey(w http.ResponseWriter, r *http.Request) bool {
	if !h.d.StoreEnabled {
		httpx.SendJSONError(w, "Store integration not enabled", http.StatusNotFound)
		return false
	}
	if !h.validStoreKey(r) {
		httpx.SendJSONError(w, "Invalid store key", http.StatusUnauthorized)
		return false
	}
	return true
}

func (h *StoreHandler) validStoreKey(r *http.Request) bool {
	want := h.d.StoreSharedKey
	return want != "" && subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Store-Key")), []byte(want)) == 1
}

// LimitUnlessStoreKey rate-limits a service-to-service route for every caller
// that does not present the store key, which is who the limit is for: someone
// guessing it. The store itself is not limited. Every call it makes comes from
// its one address, so it shared a single per-IP count with each other and with
// the login routes, and anyone with a free store account could spend that count
// through the store's own connect page - activations, suspensions and usage
// reads for every customer then got 429 for as long as they kept it up.
func (h *StoreHandler) LimitUnlessStoreKey(l *httpx.IPRateLimiter, perMin int, next http.HandlerFunc) http.HandlerFunc {
	limited := l.Limit(perMin, next)
	return func(w http.ResponseWriter, r *http.Request) {
		if h.d.StoreEnabled && h.validStoreKey(r) {
			next(w, r)
			return
		}
		limited(w, r)
	}
}

// LinkStart POST /api/store/link/start — authed panel user. Mints a single-use,
// short-TTL token bound to the caller's UUID+email and returns the storefront
// redirect URL. The browser then lands on dylaris.com/connect?token=...
func (h *StoreHandler) LinkStart(w http.ResponseWriter, r *http.Request) {
	if !h.d.StoreEnabled {
		httpx.SendJSONError(w, "Store integration not enabled", http.StatusNotFound)
		return
	}
	userID, _ := r.Context().Value("userID").(string)
	if userID == "" {
		httpx.SendJSONError(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	user, err := h.d.Store.GetUserByID(userID)
	if err != nil || user == nil {
		httpx.SendJSONError(w, "User not found", http.StatusNotFound)
		return
	}

	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		httpx.SendJSONError(w, "Failed to mint token", http.StatusInternalServerError)
		return
	}
	token := hex.EncodeToString(tokenBytes)

	// Bind the token to uuid+email+username. Single-use is enforced by GetDel on
	// verify. Newline-delimited; verify tolerates an absent username (old tokens).
	value := user.ID + "\n" + user.Email + "\n" + user.Username
	if err := h.d.Redis.Set(r.Context(), storeLinkTokenPrefix+token, value, storeLinkTokenTTL).Err(); err != nil {
		httpx.SendJSONError(w, "Failed to store token", http.StatusInternalServerError)
		return
	}

	redirectURL := strings.TrimRight(h.d.StoreURL, "/") + "/connect?token=" + url.QueryEscape(token)
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "redirectUrl": redirectURL})
}

// LinkVerify POST /api/store/link/verify — store-key. Body {token}. Validates +
// consumes the token (single-use) and returns the bound {uuid, email, username}
// plus this Core's own panel URL. Called by dylaris.com during the connect flow.
//
// panelUrl travels HERE rather than as a query parameter on the /connect link,
// which is the obvious alternative and the wrong one: the storefront sends the
// browser back to it after linking, so a value taken from the URL would be an
// open redirect anyone could aim anywhere. Coming back over the store-key
// channel it is attested by the same Core that minted the token, and there is
// nothing for a visitor to tamper with.
func (h *StoreHandler) LinkVerify(w http.ResponseWriter, r *http.Request) {
	if !h.requireStoreKey(w, r) {
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Token == "" {
		httpx.SendJSONError(w, "Invalid token", http.StatusBadRequest)
		return
	}

	// GetDel = atomic read-and-consume, so a token can never be redeemed twice.
	value, err := h.d.Redis.GetDel(r.Context(), storeLinkTokenPrefix+req.Token).Result()
	if err != nil || value == "" {
		httpx.SendJSONError(w, "Invalid or expired token", http.StatusUnauthorized)
		return
	}
	parts := strings.SplitN(value, "\n", 3)
	if len(parts) < 2 {
		httpx.SendJSONError(w, "Malformed token", http.StatusInternalServerError)
		return
	}
	username := ""
	if len(parts) == 3 {
		username = parts[2]
	}
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":  true,
		"uuid":     parts[0],
		"email":    parts[1],
		"username": username,
		// Empty when FRONTEND_URL is unset; the storefront then simply offers no
		// way back and says so, rather than guessing an origin.
		"panelUrl": strings.TrimRight(h.d.FrontendURL, "/"),
	})
}

// VerifyUser GET /api/store/verify-user?uuid= — store-key. The purchase-gate
// doppelcheck: dylaris.com calls this right before charging to confirm the
// linked Core user still exists.
func (h *StoreHandler) VerifyUser(w http.ResponseWriter, r *http.Request) {
	if !h.requireStoreKey(w, r) {
		return
	}
	uuid := strings.TrimSpace(r.URL.Query().Get("uuid"))
	if uuid == "" {
		httpx.SendJSONError(w, "Missing uuid", http.StatusBadRequest)
		return
	}
	user, err := h.d.Store.GetUserByID(uuid)
	if err != nil && !store.IsNoSuchRow(err) {
		// Not "exists": false, which the store would act on as final.
		log.Printf("store: verify-user %s: %v", uuid, err)
		httpx.SendJSONError(w, "Database unavailable", http.StatusServiceUnavailable)
		return
	}
	if user == nil {
		json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "exists": false})
		return
	}
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":  true,
		"exists":   true,
		"uuid":     user.ID,
		"username": user.Username,
	})
}

// GetUsage GET /api/store/usage?uuid=[&period=YYYY-MM] — store-key. Returns the
// linked tenant's metered traffic for the current billing month, or for the
// month in period, so the store can compute overage and bill it. The store asks
// for a past month only to close it out: without that, whatever moved between
// its last daily run of a month and midnight was never billed. edge_bytes is the billable player traffic; the rest are for
// observability. A tenant with no traffic yet returns zeros (never an error).
func (h *StoreHandler) GetUsage(w http.ResponseWriter, r *http.Request) {
	if !h.requireStoreKey(w, r) {
		return
	}
	uuid := strings.TrimSpace(r.URL.Query().Get("uuid"))
	if uuid == "" {
		httpx.SendJSONError(w, "Missing uuid", http.StatusBadRequest)
		return
	}
	period, ok := storeUsagePeriod(r.URL.Query().Get("period"), time.Now())
	if !ok {
		httpx.SendJSONError(w, "Invalid period", http.StatusBadRequest)
		return
	}
	usage, err := h.d.Store.GetTrafficUsage(uuid, period)
	if err != nil {
		httpx.SendJSONError(w, "Failed to read usage", http.StatusInternalServerError)
		return
	}
	// The per-(region, kind) breakdown, each cell carrying the limit that
	// applies to it. Sent WITH the totals rather than behind a second endpoint:
	// the store asks this question hourly for every tenant, and a ceiling
	// assembled from two calls can be assembled from two different moments.
	//
	// Cells with no usage are omitted. They cannot be over a ceiling, and the
	// question "may this tenant buy more here" is asked at checkout, not here.
	//
	// A cell whose limit resolves to nil has no ceiling and is reported that
	// way. nil is not zero: zero would stop a tenant the operator never
	// configured a limit for.
	cells, err := h.d.Store.GetTrafficUsageRegions(uuid, period)
	if err != nil {
		httpx.SendJSONError(w, "Failed to read usage", http.StatusInternalServerError)
		return
	}
	// Non-regional kinds are folded into ONE cell BEFORE limits are resolved.
	//
	// File transfers have a single global allowance, so leaving them per region
	// would hand the store several cells that all resolve to the same row - and
	// each would then be judged against the FULL allowance, letting a tenant have
	// that allowance once per region it happened to move bytes in. Folding here
	// rather than in the store keeps the wire honest: one pool, one cell.
	type aggKey struct{ region, kind string }
	agg := map[aggKey]int64{}
	order := make([]aggKey, 0, len(cells))
	for _, c := range cells {
		// A managed tenant's own-ticket relay bytes are the managed pool's and
		// go out in managedPool.relayBytes. Leaving them in this breakdown would
		// let the BYON data overage bill them (with their grace bytes) as soon
		// as the managed plan is cancelled.
		if c.Kind == services.TrafficKindRelay && c.Product == store.TrafficProductRoute {
			continue
		}
		k := aggKey{services.TrafficLimitRegion(c.Region, c.Kind), c.Kind}
		if _, seen := agg[k]; !seen {
			order = append(order, k)
		}
		agg[k] += c.Bytes
	}
	regions := make([]map[string]interface{}, 0, len(order))
	for _, k := range order {
		lim, err := services.ResolveTrafficLimit(h.d.Store, uuid, k.region, k.kind)
		if err != nil {
			httpx.SendJSONError(w, "Failed to resolve traffic limits", http.StatusInternalServerError)
			return
		}
		regions = append(regions, map[string]interface{}{
			"region":        k.region,
			"kind":          k.kind,
			"bytes":         agg[k],
			"includedGb":    lim.IncludedGB,    // per UNIT held; null = no limit
			"maxPurchaseGb": lim.MaxPurchaseGB, // per UNIT held; null = no limit, 0 = not for sale
			"decidedBy":     lim.Scope,         // "" = nothing configured anywhere
		})
	}

	// The backup allowance, resolved HERE. The store owns the money and the
	// consent; Core owns what a purchase includes and what may be booked on top,
	// and hands both over rather than letting the store keep a second copy of a
	// number an operator edits on a Core screen. That second copy is exactly how
	// the pricing page came to promise a traffic allowance nothing enforced.
	billing, _ := h.d.Store.GetUserBilling(uuid)
	includedGB, bookableGB := billedBackupAllowance(h.d.Store, billing)
	// A managed-gateway tenant has ONE pool: edgeBytes + relayBytes (relay
	// includes their beam sessions through our relay, owner:<id>) against the
	// user "*" edge row. Sent as that row so the store bills the same numbers
	// the data throttle judges (services.ManagedPoolVerdictFor). null for
	// everyone else.
	var managedPool interface{}
	if pool, err := h.d.Store.GetTrafficLimit("user:"+uuid, services.TrafficRegionAny, services.TrafficKindEdge); err != nil {
		httpx.SendJSONError(w, "Failed to resolve traffic limits", http.StatusInternalServerError)
		return
	} else if pool != nil {
		// relayBytes: the pool's data part, own-ticket relay bytes without grace.
		managedPool = map[string]interface{}{"includedGb": pool.IncludedGB, "maxPurchaseGb": pool.MaxPurchaseGB,
			"relayBytes": usage.ManagedRelayBytes - usage.GraceRelayBytes()}
	}
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":          true,
		"managedPool":      managedPool,
		"period":           period.Format("2006-01-02"),
		"backupIncludedGb": includedGB,
		"backupBookableGb": bookableGB,
		"edgeBytes":        usage.EdgeBytes,
		// Without the data grace bytes, which the store must never count: they
		// are not in the pool, cannot cut players off and are never billed,
		// also not after a later consent (its baseline is taken on this number).
		// An older store ignores graceRelayBytes and bills the right pool.
		"relayBytes":      usage.RelayBytes - usage.GraceRelayBytes(),
		"graceRelayBytes": usage.GraceRelayBytes(),
		"backupBytes":     usage.BackupBytes,
		// What they keep on a bucket of their OWN. Reported separately and never
		// added to backupBytes: it is not billed and not capped, but leaving it
		// off the response entirely would make a tenant storing 400 GB read as
		// storing nothing on a screen that says "backup storage".
		"backupBytesOwnStorage": backupBytesOnOwnStorage(h.d.Store, uuid),
		"regions":               regions,
	})
}

// storeUsagePeriod is the first day of the month the store asked about: the current
// one when raw is empty, else raw as YYYY-MM. A future month is refused.
func storeUsagePeriod(raw string, now time.Time) (time.Time, bool) {
	now = now.UTC()
	current := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	if raw == "" {
		return current, true
	}
	t, err := time.Parse("2006-01", raw)
	if err != nil || t.After(current) {
		return time.Time{}, false
	}
	return t, true
}

// billedBackupAllowance is the allowance the store bills against. An
// administrator's per-user quota replaces the purchase on both sides: Core stops
// the tenant at it, so all of it is free and nothing more can be booked. Before,
// the store still billed past the purchase's allowance, charging for space an
// administrator had given.
func billedBackupAllowance(st store.Store, b *store.UserBilling) (includedGB, bookableGB int64) {
	if b != nil && b.R2QuotaGB != nil {
		return *b.R2QuotaGB, 0
	}
	return services.R2IncludedGB(st, b), services.R2BookableGB(st, b)
}

// backupBytesOnOwnStorage is a read that must never fail the usage response: it
// is informational, and the numbers beside it decide whether a tenant is billed.
// A failure reports zero and is not distinguished from "none", which is the one
// place that conflation is harmless - nothing acts on it.
func backupBytesOnOwnStorage(st store.Store, uuid string) int64 {
	n, err := st.BackupBytesByOwnerOnOwnStorage(uuid)
	if err != nil {
		return 0
	}
	return n
}

// parseEntitlement decodes one purchased-entitlement field into the (value, set)
// pair SetUserPurchasedEntitlement wants. It has to distinguish three inbound
// states that Go's usual *int64 collapses into two: the field being absent (do
// not touch this column), an explicit null (clear the override), and a number.
//
// A non-positive count is treated as "clear", not as the literal value. A stored
// number is a PURCHASE, and a purchase wins over a live manual grant (see
// services.grantedCap): writing a store's "0 nodes" through would read as having
// bought zero and override a grant an admin gave separately. Cleared, the column
// says nothing, and the entitlement gate - not the cap - refuses what is not held.
func parseEntitlement(raw json.RawMessage) (*int64, bool, error) {
	if len(raw) == 0 {
		return nil, false, nil
	}
	var v *int64
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, false, err
	}
	if v == nil || *v <= 0 {
		return nil, true, nil
	}
	return v, true, nil
}

// parseRoutePool decodes the purchased ADDRESS POOL, which cannot go through
// parseEntitlement even though it looks identical on the wire.
//
// The two need different answers for zero. parseEntitlement converts any
// non-positive number into "clear the override", because a stored count in
// user_billing is a purchase and would override a manual grant.
//
// max_routes lives in gateway_route_limits, where the user scope already has a
// perfectly good representation for zero: GetUserRouteLimit reports mode
// "disabled" for it and effectiveRouteLimit answers "Route creation is disabled
// for your account". A store that grants zero addresses is saying exactly that.
//
// Running it through the other table's convention threw that meaning away: the
// row was DELETED, the resolver fell through to user_default and then to global,
// and with neither set that is unlimited. The one number meaning "no addresses"
// produced no limit at all - the same trap as a zero node count, inverted.
//
// So: absent leaves the column alone, an explicit null clears the override (fall
// back to the platform default), and a number is written literally. A negative is
// clamped to 0 rather than cleared, because it is nonsense from the store and
// "none" is the safe reading of it - RoutePool already clamps the same way.
func parseRoutePool(raw json.RawMessage) (*int64, bool, error) {
	if len(raw) == 0 {
		return nil, false, nil
	}
	var v *int64
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, false, err
	}
	if v == nil {
		return nil, true, nil
	}
	n := *v
	if n < 0 {
		n = 0
	}
	return &n, true, nil
}

// isUnlimited reports whether a cap field is the string "unlimited". Any other
// string is an error; numbers, null and absent are left to parseRoutePool.
func isUnlimited(raw json.RawMessage) (bool, error) {
	var s string
	// null also unmarshals into a string without error, so gate on the quote.
	if len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &s) != nil {
		return false, nil
	}
	if s != "unlimited" {
		return false, errors.New("unknown cap string")
	}
	return true, nil
}

func unlimitedAsAbsent(raw json.RawMessage, unlimited bool) json.RawMessage {
	if unlimited {
		return nil
	}
	return raw
}

// parseTrafficLimits decodes the trafficLimits array into rows. nil raw or
// JSON null = not set. Limits convention per value: null = no limit, 0 = none,
// n = cap; negatives and duplicate (region, kind) pairs are refused.
func parseTrafficLimits(raw json.RawMessage) ([]models.TrafficLimit, bool, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, false, nil
	}
	var in []struct {
		Region        string `json:"region"`
		Kind          string `json:"kind"`
		IncludedGB    *int64 `json:"includedGb"`
		MaxPurchaseGB *int64 `json:"maxPurchaseGb"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, false, err
	}
	out := make([]models.TrafficLimit, 0, len(in))
	seen := map[[2]string]bool{}
	for _, r := range in {
		region, kind := strings.TrimSpace(r.Region), strings.TrimSpace(r.Kind)
		if region == "" || kind == "" || !validTrafficLabel(kind) {
			return nil, false, errors.New("bad region or kind")
		}
		// Same fold as the admin handler: a non-regional kind is stored under
		// the one region the resolver asks about.
		region = services.TrafficLimitRegion(region, kind)
		if region != services.TrafficRegionAny && !validTrafficLabel(region) {
			return nil, false, errors.New("bad region")
		}
		if (r.IncludedGB != nil && *r.IncludedGB < 0) || (r.MaxPurchaseGB != nil && *r.MaxPurchaseGB < 0) {
			return nil, false, errors.New("negative limit")
		}
		k := [2]string{region, kind}
		if seen[k] {
			return nil, false, errors.New("duplicate region and kind")
		}
		seen[k] = true
		out = append(out, models.TrafficLimit{Region: region, Kind: kind, IncludedGB: r.IncludedGB, MaxPurchaseGB: r.MaxPurchaseGB})
	}
	return out, true, nil
}

// Provision POST /api/store/provision — store-key. The store (source of truth
// for payment) drives the Core billing lifecycle for a linked tenant:
//
//	action "activate" -> billing active (+ optional plan assignment, + the
//	                     node/route entitlement the tenant actually bought)
//	                     (maxNodes, maxLinks, maxRoutes; maxCustomDomains is the cap on routes
//	                     on their own domains, kept in gateway_custom_domain_limits)
//	action "past_due" -> dunning grace window starts
//	action "suspend"  -> mark suspended now; servers stop + route-only links
//	                     are torn down after the grace window elapses (no data
//	                     deleted). Deliberately graced, not immediate: a buggy
//	                     webhook must not instant-kill a paying tenant. Compare
//	                     the admin-manual path (handlers/billing.go), which
//	                     uses the immediate SuspendNow instead.
//	                     entitlementEnded: true (the plan really ended: last
//	                     plan or grant, unlink, account deleted) also removes
//	                     the managed-only rows (user custom-domain row, user
//	                     "*" edge traffic row); a bare suspend (traffic
//	                     cutoff) keeps them.
//
// This is how a successful Stripe checkout / failed payment / canceled
// subscription reaches Core. It NEVER deletes user data.
func (h *StoreHandler) Provision(w http.ResponseWriter, r *http.Request) {
	if !h.requireStoreKey(w, r) {
		return
	}
	if h.d.Billing == nil {
		httpx.SendJSONError(w, "Billing not available", http.StatusServiceUnavailable)
		return
	}
	var req struct {
		UUID   string `json:"uuid"`
		Action string `json:"action"`
		// planId is deliberately not read any more. Plan tiers are gone; nothing
		// resolves a plan, so assigning one wrote a column no reader consults
		// while answering the store with success. A field that is silently
		// ignored is better than one that reports work it did not do - and an
		// older store that still sends it now gets the entitlement applied from
		// maxNodes/maxLinks below, which is what it always actually needed.
		// MaxNodes/MaxLinks carry the PURCHASED entitlement. The store sells a node
		// COUNT (quantity x per-node price), not one of Core's plans, so the number
		// the customer paid for arrives here rather than as a planId. Omitted =
		// "the store did not say", which leaves the column alone; explicit null =
		// clear the override and fall back to the plan.
		MaxNodes json.RawMessage `json:"maxNodes,omitempty"`
		MaxLinks json.RawMessage `json:"maxLinks,omitempty"`
		// MaxRoutes is the tenant's protected-ADDRESS pool, which the store
		// derives from every product they hold. It lives in gateway_route_limits
		// (scope "user:<uuid>"), not in user_billing: routes were already capped
		// there by hand, and two caps for one thing is how they drift apart.
		MaxRoutes json.RawMessage `json:"maxRoutes,omitempty"`
		// MaxCustomDomains caps routes on the tenant own domains. It lives in
		// gateway_custom_domain_limits (scope "user:<uuid>"), a table separate
		// from max_routes so the two cannot disturb each other. Unlike MaxRoutes,
		// omitted deletes the row like null (the platform default answers): it
		// is a managed-plan field, see below. A number is written literally, 0
		// included.
		MaxCustomDomains json.RawMessage `json:"maxCustomDomains,omitempty"`
		// TrafficCeilingGB is where the tenant's free traffic ends (decimal GB,
		// 10^9) and TrafficBillingEnabled whether they have agreed to be charged
		// past it. Core does not enforce either - the store owns the money and
		// does the stopping. They are stored so the PANEL can warn the tenant
		// while they can still act on it, which is the whole point of a ceiling
		// that stops things rather than billing them.
		// TrafficLimits is the managed pool: at most the one ("*", edge) row of
		// "user:<uuid>" in traffic_limits, any other row is refused. Omitted,
		// null and [] all delete that row; a one-row array replaces it. The
		// other user rows (an operator's per-region overrides) are never touched.
		TrafficLimits json.RawMessage `json:"trafficLimits,omitempty"`
		// TrafficCeilingGB is unread, kept so the field stays documented.
		TrafficCeilingGB      *int64 `json:"trafficCeilingGb,omitempty"`
		TrafficBillingEnabled *bool  `json:"trafficBillingEnabled,omitempty"`
		// BackupBillingEnabled is the SEPARATE consent for backup storage beyond
		// what the purchase includes. Its own flag: agreeing to pay for player
		// traffic is not agreeing to pay for stored backups.
		BackupBillingEnabled *bool `json:"backupBillingEnabled,omitempty"`
		// DataBillingEnabled: consent to pay for DATA traffic overage (beam +
		// custom tabs). Absent = unchanged; never sent = follows the player one.
		DataBillingEnabled *bool `json:"dataBillingEnabled,omitempty"`
		// EntitlementEnded, on suspend only: true when the store's suspend ENDS
		// the entitlement (the last plan or grant ended, unlink, account deleted),
		// absent or false for a traffic cutoff of a tenant who still pays. Only
		// then do the managed-only rows go. An older store never sends it, and
		// an older Core ignores it (the decoder does not refuse unknown fields).
		EntitlementEnded *bool `json:"entitlementEnded,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.UUID == "" {
		httpx.SendJSONError(w, "Invalid request", http.StatusBadRequest)
		return
	}

	user, err := h.d.Store.GetUserByID(req.UUID)
	if err != nil && !store.IsNoSuchRow(err) {
		// A JSON 404 makes the store drop the push for good; a 503 keeps it
		// pending and retried.
		log.Printf("store: provision %s: %v", req.UUID, err)
		httpx.SendJSONError(w, "Database unavailable", http.StatusServiceUnavailable)
		return
	}
	if user == nil {
		httpx.SendJSONError(w, "User not found", http.StatusNotFound)
		return
	}

	switch req.Action {
	case "activate":
		// New fields are validated before the first write, so a bad one cannot
		// leave a half-applied provision behind.
		trafficRows, setTraffic, terr := parseTrafficLimits(req.TrafficLimits)
		routesUnlimited, uerr := isUnlimited(req.MaxRoutes)
		domainsUnlimited, uerr2 := isUnlimited(req.MaxCustomDomains)
		if terr != nil || uerr != nil || uerr2 != nil {
			httpx.SendJSONError(w, "Invalid entitlement", http.StatusBadRequest)
			return
		}
		// The store owns only the ("*", edge) row (website managedEntitlement
		// sends nothing else); every other user row is an operator's override,
		// which the replace below leaves alone and the store must not write.
		for _, r := range trafficRows {
			if !storeOwnedTrafficRow(storeclient.UserRouteScope(req.UUID), r.Region, r.Kind) {
				httpx.SendJSONError(w, "Invalid entitlement: trafficLimits may only hold the region \"*\" edge row", http.StatusBadRequest)
				return
			}
		}
		// A suspension an operator imposed stays: paying, renewing or toggling a
		// billing option on the store is not a review of why they were cut off.
		// Reactivate records the payment underneath the hold instead, so lifting
		// it later finds the account paid up - and the entitlement below still
		// follows the purchase.
		if err := h.d.Billing.Reactivate(req.UUID); err != nil {
			httpx.SendJSONError(w, "Failed to activate billing", http.StatusInternalServerError)
			return
		}
		nodes, setNodes, nerr := parseEntitlement(req.MaxNodes)
		links, setLinks, lerr := parseEntitlement(req.MaxLinks)
		if nerr != nil || lerr != nil {
			httpx.SendJSONError(w, "Invalid entitlement", http.StatusBadRequest)
			return
		}
		if setNodes || setLinks {
			if err := h.d.Store.SetUserPurchasedEntitlement(req.UUID, nodes, setNodes, links, setLinks); err != nil {
				httpx.SendJSONError(w, "Activated but failed to apply entitlement", http.StatusInternalServerError)
				return
			}
			// A purchase RETIRES the manual grant for what was bought. The grant
			// is how somebody is given the product before they pay for it, so the
			// moment they do, it has done its job - and leaving it behind means
			// the account reads as "plan and grant" forever, shows a deadline
			// that decides nothing, and quietly stays entitled for the rest of
			// the grant if the subscription is later cancelled.
			//
			// Only a POSITIVE purchase retires it. The store also pushes zero,
			// which is a cancellation, and clearing the grant on that would take
			// away the thing an admin had granted separately.
			h.retireGrantsCoveredByPurchase(req.UUID, nodes, setNodes, links, setLinks)
		}
		// The consent flags, each on its own. This used to require the ceiling to
		// be present alongside the traffic flag - "both or neither", which was
		// right while the store computed the ceiling and became silently wrong
		// the day it stopped sending one: the condition never fired again, so a
		// tenant who switched metered billing ON stayed recorded as having
		// refused it, and the guard kept them stopped instead of billed.
		if req.TrafficBillingEnabled != nil || req.BackupBillingEnabled != nil {
			if err := h.d.Store.SetUserBillingConsent(req.UUID, req.TrafficBillingEnabled, req.BackupBillingEnabled); err != nil {
				httpx.SendJSONError(w, "Activated but failed to record the billing consent", http.StatusInternalServerError)
				return
			}
		}
		if req.DataBillingEnabled != nil {
			if err := h.d.Store.SetUserDataBillingEnabled(req.UUID, *req.DataBillingEnabled); err != nil {
				httpx.SendJSONError(w, "Activated but failed to record the data billing consent", http.StatusInternalServerError)
				return
			}
		}
		routes, setRoutes, rerr := parseRoutePool(unlimitedAsAbsent(req.MaxRoutes, routesUnlimited))
		if rerr != nil {
			httpx.SendJSONError(w, "Invalid entitlement", http.StatusBadRequest)
			return
		}
		if routesUnlimited {
			// "unlimited" is a decided no-cap row (NULL), not the absent row
			// that null writes: the user scope answers and the walk stops.
			if err := h.d.Store.SetGatewayRouteLimit(storeclient.UserRouteScope(req.UUID), nil); err != nil {
				httpx.SendJSONError(w, "Activated but failed to apply the route pool", http.StatusInternalServerError)
				return
			}
		}
		if setRoutes {
			// Only an explicit NULL means "fall back to the user_default/global
			// scope", which is what deleting the per-user row does. A zero is a
			// number the store meant: this tenant gets no addresses on our
			// domains, which is what a 0 in this table already says.
			if routes == nil {
				if err := h.d.Store.DeleteGatewayRouteLimit(storeclient.UserRouteScope(req.UUID)); err != nil {
					httpx.SendJSONError(w, "Activated but failed to clear the route pool", http.StatusInternalServerError)
					return
				}
			} else {
				n := int(*routes)
				if err := h.d.Store.SetGatewayRouteLimit(storeclient.UserRouteScope(req.UUID), &n); err != nil {
					httpx.SendJSONError(w, "Activated but failed to apply the route pool", http.StatusInternalServerError)
					return
				}
			}
		}
		domains, _, derr := parseRoutePool(unlimitedAsAbsent(req.MaxCustomDomains, domainsUnlimited))
		if derr != nil {
			httpx.SendJSONError(w, "Invalid entitlement", http.StatusBadRequest)
			return
		}
		// The user custom-domain row and the user "*" edge traffic row exist only
		// for a managed plan, and the store is their only writer. Every activate
		// carries the account's whole derived state, so one that names neither
		// says the managed plan is not held: omitted clears them like null. Without
		// that, a plan that ended on "suspend" (unlink, cancel with nothing beside
		// it) left them behind for whatever cheaper plan activated the user next.
		// A bare suspend leaves them: a traffic cutoff suspends a managed tenant
		// who is still paying, and the store bills that pool from the "*" row.
		// A suspend with entitlementEnded removes them (case "suspend").
		scope := storeclient.UserRouteScope(req.UUID)
		var derr2 error
		// The User* variants also keep custom_domain_cap_since in step: removing an
		// existing row marks the end of the managed plan, which is what lets the
		// over-limit sweep count own-domain routes for that account only.
		switch {
		case domainsUnlimited:
			derr2 = h.d.Store.SetUserCustomDomainLimit(req.UUID, nil)
		case domains == nil:
			derr2 = h.d.Store.ClearUserCustomDomainLimit(req.UUID)
		default:
			derr2 = h.d.Store.SetUserCustomDomainLimit(req.UUID, domains)
		}
		if derr2 != nil {
			httpx.SendJSONError(w, "Activated but failed to apply the custom-domain cap", http.StatusInternalServerError)
			return
		}
		var terr2 error
		if setTraffic {
			terr2 = h.d.Store.ReplaceTrafficLimits(scope, trafficRows)
		} else {
			// Only the managed row: other user rows are an operator's per-region
			// overrides (the admin handler refuses this one shape).
			terr2 = h.d.Store.DeleteTrafficLimit(scope, services.TrafficRegionAny, services.TrafficKindEdge)
		}
		if terr2 != nil {
			httpx.SendJSONError(w, "Activated but failed to apply the traffic limits", http.StatusInternalServerError)
			return
		}
	case "past_due":
		// Dunning never lifts a suspension. A failed payment retry reaching a
		// tenant already cut off used to put them back into grace, with
		// everything running again, on every retry Stripe made.
		if err := h.d.Billing.EnterPastDueUnlessSuspended(req.UUID); err != nil {
			httpx.SendJSONError(w, "Failed to set past_due", http.StatusInternalServerError)
			return
		}
	case "suspend":
		if err := h.d.Billing.Suspend(r.Context(), req.UUID); err != nil {
			httpx.SendJSONError(w, "Failed to suspend", http.StatusInternalServerError)
			return
		}
		// Run even when Suspend was a no-op: a plan that ends while a traffic
		// cutoff already suspended the account arrives on a suspended account.
		// The same two deletes as an activate without managed; a resend is
		// harmless (the cap_since stamp is set only when a row was removed).
		if req.EntitlementEnded != nil && *req.EntitlementEnded {
			if err := h.d.Store.ClearUserCustomDomainLimit(req.UUID); err != nil {
				httpx.SendJSONError(w, "Suspended but failed to clear the custom-domain cap", http.StatusInternalServerError)
				return
			}
			if err := h.d.Store.DeleteTrafficLimit(storeclient.UserRouteScope(req.UUID), services.TrafficRegionAny, services.TrafficKindEdge); err != nil {
				httpx.SendJSONError(w, "Suspended but failed to clear the traffic limits", http.StatusInternalServerError)
				return
			}
		}
	default:
		httpx.SendJSONError(w, "Unknown action", http.StatusBadRequest)
		return
	}
	// A plan change can add or remove the managed product, a suspension can
	// cut the owner off; either changes their beam issuer records.
	h.d.publishBeamIssuers(r.Context(), req.UUID)

	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "action": req.Action})
}

// Status GET /api/store/status — authed panel user. Reads the link status from
// dylaris.com on demand (single-owned link: the store holds the join, Core does
// not). Drives the account-settings "Connect Store" / "Linked" UI.
func (h *StoreHandler) Status(w http.ResponseWriter, r *http.Request) {
	if !h.d.StoreEnabled {
		json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "enabled": false, "linked": false})
		return
	}
	userID, _ := r.Context().Value("userID").(string)
	if userID == "" {
		httpx.SendJSONError(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	linked, email := h.fetchLinkStatus(r.Context(), userID)
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":  true,
		"enabled":  true,
		"linked":   linked,
		"email":    email,
		"storeUrl": h.d.StoreURL,
	})
}

// fetchLinkStatus asks dylaris.com whether this Core UUID is linked. Best-effort:
// on any store-side error it reports "not linked" rather than failing the panel.
func (h *StoreHandler) fetchLinkStatus(ctx context.Context, uuid string) (bool, string) {
	linked, email, err := h.probeLinkStatus(ctx, uuid)
	if err != nil {
		// Still fail soft for the customer - a store outage must not break the
		// panel - but say so somewhere. Every one of these used to return a bare
		// false, so a wrong STORE_SHARED_KEY, an unreachable storefront and a
		// genuinely unlinked account produced the identical "Connect Store"
		// button. The one state that needs an operator was indistinguishable
		// from the two that do not.
		log.Printf("store: link-status lookup failed for %s: %v", uuid, err)
		return false, ""
	}
	return linked, email
}

// probeLinkStatus is fetchLinkStatus with the error kept, so the health check can
// report WHAT is wrong with the storefront integration instead of the panel
// silently rendering "not linked".
func (h *StoreHandler) probeLinkStatus(ctx context.Context, uuid string) (bool, string, error) {
	return storeclient.Client{URL: h.d.StoreURL, SharedKey: h.d.StoreSharedKey}.ProbeLink(ctx, uuid)
}

// BackupDefaults GET /api/store/backup-defaults - store-key. What ONE purchased
// unit brings in backup storage, and how much more may be booked on top.
//
// It exists so the public pricing page can print a real number without keeping
// a copy of it. The allowance is edited on a Core settings screen; a second copy
// in the store would be a second thing to change, and the one that gets
// forgotten is the one customers read. That is not hypothetical here - the
// pricing page promised a traffic allowance nothing enforced for exactly that
// reason, from exactly that shape.
//
// Per UNIT, not per tenant: this endpoint has no tenant. The store multiplies by
// what a plan sells.
func (h *StoreHandler) BackupDefaults(w http.ResponseWriter, r *http.Request) {
	// Documented as store-key and was open to anyone; the store sends the key.
	if !h.requireStoreKey(w, r) {
		return
	}
	if h.d.Store == nil {
		httpx.SendJSONError(w, "Database not connected", 503)
		return
	}
	// A nil billing row means "no purchase", which is what per-unit asks for:
	// the setting itself, unmultiplied.
	one := &store.UserBilling{MaxNodes: ptrInt64(1)}
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":           true,
		"includedGbPerUnit": services.R2IncludedGB(h.d.Store, one),
		"bookableGbPerUnit": services.R2BookableGB(h.d.Store, one),
	})
}

func ptrInt64(n int64) *int64 { return &n }

// retireGrantsCoveredByPurchase ends the manual grant for each kind the store
// has just sold, so the account is on its subscription from that moment on.
//
// Best-effort and logged rather than fatal: the purchase itself has already
// been recorded, and failing the provision call after that would have the store
// retry a purchase Core has already applied. A grant left behind is untidy;
// a double-applied purchase is not.
func (h *StoreHandler) retireGrantsCoveredByPurchase(userID string, nodes *int64, setNodes bool, links *int64, setLinks bool) {
	bought := func(v *int64, set bool) bool { return set && v != nil && *v > 0 }
	for _, c := range []struct {
		kind   string
		bought bool
	}{
		{services.EntitlementByon, bought(nodes, setNodes)},
		{services.EntitlementRouteOnly, bought(links, setLinks)},
	} {
		if !c.bought {
			continue
		}
		if err := h.d.Store.SetUserManualEntitlementKind(userID, c.kind, nil, ""); err != nil {
			log.Printf("provision: purchased %s for %s but could not retire the manual grant: %v", c.kind, userID, err)
		}
	}
}
