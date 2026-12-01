package tabs

// ProxyHandler serves the custom-tab reverse proxy: it streams a server
// container's HTTP/WebSocket through Core over the existing gRPC mesh, so the
// browser talks to Core and never to the container.
//
// This file is the shared plumbing - serve/serveHTTP/serveWS, the share-token
// lookup, and the ticket check. The entry points live in tab_proxy_host.go,
// because a tab is served on its OWN host now rather than under a path on the
// panel's.
//
// Auth on the content plane is cookie-only, and deliberately nothing else: the
// dyl_tabproxy ticket, and never a session by header or query. Two consequences
// worth keeping in mind while reading:
//
//   - The ticket is not a hint about access, it IS the access. Nothing
//     downstream re-checks who the viewer is.
//   - Exactly one function parses one, ParseTabProxyTicket, so there is one
//     place where a ticket's signature and claims are judged.
//
// Where a ticket comes from is in tab_proxy_host.go: MintTicket decides on the
// panel's origin, HostMint stores it on the tab's.

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"dylaris-core/handlers/reqctx"

	pb "dylaris-proto/node"

	nodegrpc "dylaris-core/grpc"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

const proxyCookieName = "dyl_tabproxy"

// tabsReadCap is the capability that means "may see this server's tabs, and
// what is inside them". Both mint endpoints hold to it: the in-dashboard one
// through the route table (routes.go), the share-link one in MintPublicProxyAuth
// below. It used to be tabs.read there and overview.read here, which reproduced
// the exact split the route table's own comment describes - a member refused
// when asking WHICH tabs exist could still mint a ticket for one and read it,
// just through the other door. Measured live: 403 listing the tabs, 403 for a
// dashboard ticket, 204 + 200 for the same tab's content via a share link.
const tabsReadCap = "tabs.read"
const proxyMaxRequestBody = 1 << 20 // 1 MB inline request-body cap

// coreHopByHop lists headers dropped in both directions (RFC 7230 6.1).
var coreHopByHop = map[string]bool{
	"connection":          true,
	"keep-alive":          true,
	"proxy-authenticate":  true,
	"proxy-authorization": true,
	"te":                  true,
	"trailer":             true,
	"transfer-encoding":   true,
	"upgrade":             true,
}

// coreResponseStrip lists headers dropped ONLY from the container's response
// on its way back to the browser (WS5 final-review hardening) - never
// applied to forwardRequestHeaders' outbound direction. The proxied response
// is served under the panel's own origin, so a container that emitted
// Set-Cookie/Set-Cookie2 could set or clobber a cookie in the visitor's
// browser on that origin (cookie-bomb/fixation surface, worse on the public
// share path - Public can serve a tab anonymously). The map/plugin web UIs
// this proxy serves (BlueMap/squaremap/Dynmap) use localStorage, not
// cookies, so nothing legitimate depends on this passing through.
//
// Cache-Control/Expires/Pragma are stripped for a second reason: serveHTTP
// stamps its own authoritative Cache-Control (browserCacheControl, derived
// from the container's but never "public") on this per-user/per-ticket
// response via Set, and relaying the container's own Cache-Control (e.g.
// "public, max-age=3600") through afterwards via Add would put TWO values on
// the wire - a lenient shared cache could honor the container's permissive
// one and cache per-user content on the shared panel origin. Stripping them
// here (the single chokepoint every container header passes through)
// guarantees Core's value stays the sole, authoritative one.
var coreResponseStrip = map[string]bool{
	"set-cookie":    true,
	"set-cookie2":   true,
	"cache-control": true,
	"expires":       true,
	"pragma":        true,
	// Applies to the whole registrable domain: a tab's page could sign its
	// viewer out of the panel.
	"clear-site-data": true,
}

type ProxyHandler struct {
	d       Deps
	tickets Tickets
}

func NewProxyHandler(d Deps, tickets Tickets) *ProxyHandler {
	return &ProxyHandler{d: d, tickets: tickets}
}

type proxyTab struct {
	ID           int
	ServerID     int
	ServerUUID   string
	NodeID       int
	Mode         string
	TargetPort   int
	TargetPath   string
	Surface      string
	Visibility   string
	ShareExpires sql.NullTime
	Enabled      bool
	// ShareToken is present only once the tab has been published as a link. In
	// host mode it is what separates "public" from "public and actually shared",
	// which is not the same question now that every proxied tab has a host.
	ShareToken sql.NullString
	// ProxyHostLabel is the subdomain this tab is served on. NULL for a direct
	// tab, which has no content host and needs none.
	ProxyHostLabel sql.NullString
	// SubServerName pins the tab to one sub-server; "" is every sub-server.
	// ActiveSubServer is what the container is running right now. They are read
	// together because the tab addresses a PORT, and the port belongs to
	// whichever sub-server is up - serving a tab pinned to one world while
	// another is running would proxy into the wrong thing under the right name.
	SubServerName   string
	ActiveSubServer string
}

func (h *ProxyHandler) rawDB() *sql.DB {
	if h.d.Store == nil {
		return nil
	}
	provider, ok := h.d.Store.(sparkDBProvider)
	if !ok {
		return nil
	}
	return provider.RawDB()
}

// proxyUpstreamError answers a failed proxy hop without repeating what the node
// said.
//
// The node's message names its own internals. Measured on production: an
// anonymous visitor with a PUBLIC share link, on a tab whose server happened to
// be stopped, was handed
// "mc_<server-uuid> has no network IP (is it running?)" - so the link told a
// stranger the server's UUID, its container name, and whether it was running.
// Nothing about a proxied third-party page needs any of that, and this is a
// content host: everything that reaches it is either a share visitor or a
// browser rendering someone's page, never an operator reading a console.
//
// The real message goes to the log with the tab and server that produced it,
// which is where an operator looks anyway.
func proxyUpstreamError(w http.ResponseWriter, tab *proxyTab, code int, detail string) {
	// An upstream that answers something that is not an HTTP status must not
	// become one: WriteHeader panics below 100 and above 999.
	if code < 400 || code > 599 {
		code = http.StatusBadGateway
	}
	if tab != nil {
		log.Printf("tab proxy: tab %d (server %s, node %d) failed with %d: %s",
			tab.ID, tab.ServerUUID, tab.NodeID, code, detail)
	}
	http.Error(w, "The page could not be loaded.", code)
}

// serve branches to the WS bridge (Task 10) or the HTTP path.
func (h *ProxyHandler) serve(w http.ResponseWriter, r *http.Request, tab *proxyTab, subPath string) {
	if isWebSocketUpgrade(r) {
		h.serveWS(w, r, tab)
		return
	}
	h.serveHTTP(w, r, tab, subPath)
}

// serveHTTP dispatches one HTTP request over the mesh and streams the response.
//
// Everything streams, including text/html. It did not use to: html was buffered
// whole so a <base href> could be injected, capped at 10 MB to keep one large
// page from eating memory, with a degraded no-injection path past the cap. All
// of that existed to make relative urls resolve under a path prefix. There is no
// prefix any more - a tab is served at the root of its own host - so the buffer,
// the cap and the branch it guarded are gone with it.
func (h *ProxyHandler) serveHTTP(w http.ResponseWriter, r *http.Request, tab *proxyTab, subPath string) {
	target := singleJoin(tab.TargetPath, subPath)
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	// Security invariant #2: normalize to a safe origin-form path before it
	// crosses the mesh boundary. tab.TargetPath is DB-validated at tab
	// creation/update (must start with "/"), but subPath is the raw,
	// client-controlled request path off the content host - sanitize the JOINED result
	// so a request like .../proxy/@evil.com/x or .../proxy//evil.com/x can
	// never be turned into something that re-targets the host on the node
	// side, however the node ends up building/parsing the outbound URL.
	target = sanitizeProxyPath(target)
	var body []byte
	if r.Body != nil {
		b, _ := io.ReadAll(io.LimitReader(r.Body, proxyMaxRequestBody+1))
		if len(b) > proxyMaxRequestBody {
			http.Error(w, "Request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		body = b
	}
	// Custom tab traffic is data traffic: counted, and paced while the tenant
	// is throttled (owner decision 2026-10-24).
	h.d.DataLimiter.Wait(r.Context(), tab.ServerUUID, len(body))
	var down int64
	defer func() { h.d.TabMeter.Add(tab.ServerUUID, tab.NodeID, int64(len(body)), down) }()
	headers := h.forwardRequestHeaders(r)
	// An explicit Accept-Encoding stops the node's Go transport from asking
	// for gzip itself and transparently decompressing, so the compressed body
	// and its Content-Encoding/Content-Length reach the browser as the
	// container sent them. Measured on BlueMap 5.12: a hi-res tile is 46 KB
	// this way and 820 KB decompressed, and a BYON/External node sits on a
	// customer's uplink, not on a local hop.
	if acceptsGzip(r.Header.Values("Accept-Encoding")) {
		headers = append(headers, &pb.HttpHeader{Key: "Accept-Encoding", Value: "gzip"})
	}
	reqID := uuid.NewString()
	msg := &pb.NodeMessage{
		RequestId:  reqID,
		ServerUuid: tab.ServerUUID,
		Payload: &pb.NodeMessage_HttpProxyReq{HttpProxyReq: &pb.HttpProxyReq{
			// Security invariant #1: the port sent to the node is ALWAYS the
			// DB-stored value fetched via getTabByID - never anything derived
			// from the request or the client. This is what closes the SSRF
			// containment: the node dials whatever port Core asks for, so
			// Core must never let a client choose it.
			TargetPort: int32(tab.TargetPort),
			Method:     r.Method,
			Path:       target,
			Headers:    headers,
			Body:       body,
		}},
	}
	ch, err := h.d.GRPCRegistry.SendRequestStreaming(tab.NodeID, msg)
	if err != nil {
		proxyUpstreamError(w, tab, http.StatusBadGateway, "dispatch: "+err.Error())
		return
	}
	defer h.d.GRPCRegistry.CleanupRequest(tab.NodeID, reqID)

	headerWritten := false
	flusher, canFlush := w.(http.Flusher)
	complete := false
	defer func() {
		// A page cut short must not read as the whole page.
		if !complete && headerWritten {
			panic(http.ErrAbortHandler)
		}
	}()

	for {
		// The node stops only on the Cancel the deferred CleanupRequest sends,
		// and an endless response (SSE, a live map) never idles out there, so
		// a viewer who left must end this loop.
		var resp *pb.NodeMessage
		select {
		case <-r.Context().Done():
			return
		case m, ok := <-ch:
			if !ok {
				return
			}
			resp = m
		}
		if nodegrpc.IsFinalTransferDone(resp) {
			complete = true
		}
		if e := resp.GetError(); e != nil {
			if !headerWritten {
				proxyUpstreamError(w, tab, int(e.Code), e.Message)
			}
			return
		}
		if hd := resp.GetHttpProxyRespHead(); hd != nil {
			// The proxied page is per-user/per-ticket - never let a shared
			// cache in front of Core keep it; only the viewer's own browser
			// may, and only as long as the container itself allows.
			// This stays the SOLE Cache-Control value: coreResponseStrip
			// drops any container-supplied Cache-Control/Expires/Pragma
			// before writeProxyHeaders relays the rest, so a later Add can
			// never append a second, more permissive value.
			// A 304 without its own Cache-Control keeps the stored entry's;
			// stamping no-store on it would make the browser drop the copy it
			// just revalidated.
			cc := headerValue(hd.Headers, "Cache-Control")
			if hd.StatusCode != http.StatusNotModified || cc != "" {
				w.Header().Set("Cache-Control", browserCacheControl(cc))
			}
			// Content-Length is relayed unchanged now that nothing rewrites the
			// body. That is not a detail: a container streaming a chunked
			// response and one declaring a length both arrive intact, and the
			// browser gets the same bytes the container sent.
			writeProxyHeaders(w, hd.Headers, false)
			// A status outside the HTTP range made WriteHeader panic.
			status := int(hd.StatusCode)
			if status < 100 || status > 599 {
				status = http.StatusBadGateway
			}
			w.WriteHeader(status)
			headerWritten = true
			continue
		}
		chunk := resp.GetChunk()
		if chunk == nil {
			continue
		}
		if !headerWritten {
			w.WriteHeader(http.StatusOK)
			headerWritten = true
		}
		h.d.DataLimiter.Wait(r.Context(), tab.ServerUUID, len(chunk.Data))
		down += int64(len(chunk.Data))
		w.Write(chunk.Data)
		if canFlush {
			flusher.Flush()
		}
	}
}

// forwardRequestHeaders converts the browser request headers into the wire
// slice, dropping hop-by-hop and the panel session cookie/Authorization (never
// forwarded to the container - security invariant #6).
//
// The browser's Accept-Encoding is dropped here; serveHTTP adds back exactly
// "gzip" when the browser accepts it (see acceptsGzip). The WebSocket open
// shares this function and keeps no Accept-Encoding at all.
func (h *ProxyHandler) forwardRequestHeaders(r *http.Request) []*pb.HttpHeader {
	out := []*pb.HttpHeader{}
	for k, vals := range r.Header {
		lk := strings.ToLower(k)
		if coreHopByHop[lk] || lk == "authorization" || lk == "cookie" || lk == "accept-encoding" {
			continue
		}
		for _, v := range vals {
			out = append(out, &pb.HttpHeader{Key: k, Value: v})
		}
	}
	return out
}

// --- pure helpers ---

// acceptsGzip reports whether the browser's Accept-Encoding values list gzip
// with a non-zero q. Only an explicit gzip counts; "*" is not worth trusting
// for the one encoding forwarded, and every browser names gzip anyway.
func acceptsGzip(values []string) bool {
	for _, v := range values {
		for _, part := range strings.Split(v, ",") {
			name, params, _ := strings.Cut(part, ";")
			if !strings.EqualFold(strings.TrimSpace(name), "gzip") {
				continue
			}
			q := 1.0
			for _, p := range strings.Split(params, ";") {
				k, val, ok := strings.Cut(strings.TrimSpace(p), "=")
				if ok && strings.EqualFold(strings.TrimSpace(k), "q") {
					f, err := strconv.ParseFloat(strings.TrimSpace(val), 64)
					if err != nil {
						f = 0
					}
					q = f
				}
			}
			return q > 0
		}
	}
	return false
}

// tabProxyMaxBrowserCache caps how long a viewer's browser may keep a proxied
// response: a cached copy is served without asking the gate, so a revoked
// ticket or an unpublished link leaves it readable until it expires. Held to
// the ticket's own lifetime, so revocation still takes effect as fast as it
// did when nothing was cached (owner decision 2026-10-10).
const tabProxyMaxBrowserCache = int(reqctx.TabProxyTicketTTL / time.Second)

// browserCacheControl turns the container's Cache-Control into the single
// value Core sends. It is always private (the content sits behind a per-user
// ticket on a shared origin), never longer than tabProxyMaxBrowserCache, and
// no-store whenever the container did not clearly allow caching.
func browserCacheControl(container string) string {
	var noStore, noCache, private bool
	maxAge := -1
	for _, d := range strings.Split(container, ",") {
		name, val, _ := strings.Cut(strings.TrimSpace(d), "=")
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "no-store":
			noStore = true
		case "no-cache":
			noCache = true
		case "private":
			private = true
		case "max-age":
			if n, err := strconv.Atoi(strings.Trim(strings.TrimSpace(val), `"`)); err == nil {
				maxAge = n
			}
		}
	}
	switch {
	case noStore:
		return "no-store"
	case noCache:
		return "private, no-cache"
	case maxAge > 0 && !private:
		return "private, max-age=" + strconv.Itoa(min(maxAge, tabProxyMaxBrowserCache))
	}
	return "no-store"
}

// headerValue joins every value of one header in a wire slice, so a directive
// list split over several header lines is read as one.
func headerValue(hs []*pb.HttpHeader, key string) string {
	var vals []string
	for _, h := range hs {
		if strings.EqualFold(h.Key, key) {
			vals = append(vals, h.Value)
		}
	}
	return strings.Join(vals, ", ")
}

// coreStripHopByHop drops both the true hop-by-hop headers (coreHopByHop) and
// the response-only strip set (coreResponseStrip, e.g. Set-Cookie) - the
// single chokepoint writeProxyHeaders relies on before anything from a
// container response reaches the browser on the panel origin.
func coreStripHopByHop(hs []*pb.HttpHeader) []*pb.HttpHeader {
	out := make([]*pb.HttpHeader, 0, len(hs))
	for _, h := range hs {
		lk := strings.ToLower(h.Key)
		if coreHopByHop[lk] || coreResponseStrip[lk] {
			continue
		}
		out = append(out, h)
	}
	return out
}

// writeProxyHeaders is the single chokepoint both InDashboard and Public
// relay a container's response headers through (via serve -> serveHTTP), so
// every response-side header rule lives here exactly once.
func writeProxyHeaders(w http.ResponseWriter, hs []*pb.HttpHeader, dropContentLength bool) {
	for _, h := range coreStripHopByHop(hs) {
		if dropContentLength && strings.EqualFold(h.Key, "Content-Length") {
			continue
		}
		w.Header().Add(h.Key, h.Value)
	}
	// WS5 final-review hardening: Set (not Add) so this always wins over any
	// container-supplied value - defense-in-depth against MIME-sniffing of
	// content relayed onto the panel origin.
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

// isWebSocketUpgrade reports whether the request is a WebSocket handshake.
func isWebSocketUpgrade(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket") &&
		strings.Contains(strings.ToLower(r.Header.Get("Connection")), "upgrade")
}

// singleJoin joins a base path and a forwarded sub-path without doubling or
// dropping the separating slash.
func singleJoin(base, sub string) string {
	if sub == "" {
		return base
	}
	if strings.HasSuffix(base, "/") && strings.HasPrefix(sub, "/") {
		return base + sub[1:]
	}
	if !strings.HasSuffix(base, "/") && !strings.HasPrefix(sub, "/") {
		return base + "/" + sub
	}
	return base + sub
}

// sanitizeProxyPath hardens the origin-form path (+ query) Core forwards to
// the node in HttpProxyReq.Path (security invariant #2, carried forward from
// earlier task reviews).
//
// This is load-bearing, not defence in depth. The node builds the outbound URL
// by plain string concatenation ("http://"+addr+path, see
// node/grpc_tabproxy.go), and concatenation does NOT keep the host fixed the
// way this comment used to claim: net/url reads "http://10.0.0.5:8080@evil.com/x"
// as host evil.com with the container address demoted to USERINFO. Guaranteeing
// the leading "/" below is what makes the concatenation safe, so the node's
// private-IP guard (resolveMCAddr) is never simply bypassed. Verified against
// http.NewRequest, which returns host="evil.com" for exactly that input.
//
// Three rules, applied to the JOINED path so the client-controlled {rest:.*}
// capture is covered as well as the DB-stored target_path:
//   - strips raw control characters (CR/LF, etc.) that could otherwise enable
//     request-line/header injection when concatenated into a raw URL string.
//   - collapses a leading run of slashes to exactly one, so a value like
//     "//evil.com/x" (scheme-relative in some URL parsers/consumers) can
//     never be mistaken for a different authority.
//   - guarantees the result starts with "/" (origin-form).
func sanitizeProxyPath(p string) string {
	var b strings.Builder
	b.Grow(len(p))
	for _, r := range p {
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	p = b.String()
	if p == "" || p[0] != '/' {
		p = "/" + p
	}
	for len(p) > 1 && p[1] == '/' {
		p = p[1:]
	}
	return p
}

// --- Task 9: public share-token endpoint ---

// getTabByShareToken resolves a share-token slug to its proxied tab + owning
// server, mirroring getTabByID's query shape but keyed on the public slug
// the standalone page has instead of a server+tab id pair.
func (h *ProxyHandler) getTabByShareToken(token string) (*proxyTab, error) {
	db := h.rawDB()
	if db == nil {
		return nil, fmt.Errorf("db unavailable")
	}
	var t proxyTab
	err := db.QueryRow(`SELECT t.id, t.server_id, s.uuid, s.node_id, t.mode,
		COALESCE(t.target_port,0), t.target_path, t.surface, t.visibility, t.share_expires_at,
		t.enabled, t.share_token, t.proxy_host_label,
		COALESCE(t.sub_server_name,''), COALESCE(s.active_sub_server,'')
		FROM server_tabs t JOIN servers s ON s.id = t.server_id
		WHERE t.share_token=$1`, token).Scan(
		&t.ID, &t.ServerID, &t.ServerUUID, &t.NodeID, &t.Mode,
		&t.TargetPort, &t.TargetPath, &t.Surface, &t.Visibility, &t.ShareExpires,
		&t.Enabled, &t.ShareToken, &t.ProxyHostLabel,
		&t.SubServerName, &t.ActiveSubServer)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// decideProxyAccess resolves the visibility gate for a share-token request.
// public + allowed serves anyone (even anon); public + disabled hides (404);
// private requires a valid tab-proxy ticket (401 if none/invalid) scoped to
// this exact tab (403 if the ticket is valid but minted for a different tab).
func decideProxyAccess(visibility string, allowPublic, authed, hasAccess bool) (allow bool, status int) {
	if visibility == "public" {
		if allowPublic {
			return true, http.StatusOK
		}
		return false, http.StatusNotFound
	}
	if !authed {
		return false, http.StatusUnauthorized
	}
	if !hasAccess {
		return false, http.StatusForbidden
	}
	return true, http.StatusOK
}

// shareTokenExpired reports whether an optional expiry is in the past (an
// expiry is "used up" the instant it's reached, not the instant after -
// hence !now.Before(expires.Time) rather than a strict After).
func shareTokenExpired(expires sql.NullTime, now time.Time) bool {
	return expires.Valid && !now.Before(expires.Time)
}

// resolvePublicTicket validates the dyl_tabproxy cookie against an
// already-resolved share-token tab, mirroring resolveProxyTicket for
// InDashboard. authed reports whether a valid (signature + Purpose ==
// "tab_proxy" + unexpired) ticket was present at all; a grant additionally
// requires the ticket's server-id + tab-id claims to match THIS tab - a
// ticket that is valid but was minted for a different tab is
// authed-but-no-access, which decideProxyAccess turns into 403 rather than
// the 401 a missing/invalid cookie gets. grant is the matching ticket, nil
// without access; its ReadOnly claim (set at mint from the demo-account
// check) drives the read-only method gate.
func (h *ProxyHandler) resolvePublicTicket(r *http.Request, tab *proxyTab) (authed bool, grant *TabTicket) {
	// Every cookie of that name, not the first: a page on another tab's host
	// can set one for the shared parent domain, and as the first one sent it
	// locked the viewer out of every other tab. Parent-domain cookies are
	// still not trusted for anything - each is checked against THIS tab.
	for _, c := range r.Cookies() {
		if c.Name != proxyCookieName || c.Value == "" {
			continue
		}
		claims, err := h.tickets.ParseTabProxyTicket(c.Value)
		if err != nil {
			continue
		}
		authed = true
		if claims.ServerID == tab.ServerID && claims.TabID == tab.ID {
			return true, &claims
		}
	}
	return authed, nil
}

const coreWSFragmentSize = 60 * 1024

// maxWSMessageBytes caps one reassembled container->browser application
// message (see the container->browser loop in serveWS below). Without it, a
// container/node pair streaming endless Fin=false fragments (or one huge
// message) grows rxBuf here until Core OOMs, which takes the mesh-facing
// side down for EVERY tab-proxy session, not just this one - the same DoS
// shape the node side already closes for its own Core->container
// reassembly. This value MUST mirror the node's own maxWSMessageBytes
// (node/grpc_tabproxy_ws.go) since both sides are bounding the same
// conceptual message size, just in opposite directions.
const maxWSMessageBytes = 8 * 1024 * 1024 // 8 MiB

// wsReassemblyExceeded reports whether appending add bytes to a reassembly
// buffer that already holds cur bytes would push it past max. Pulled out as
// a pure helper (mirroring the shape of the node's wsBridge.appendInbound
// check) so the cap logic is table-testable without standing up a full
// WS/gRPC bridge.
func wsReassemblyExceeded(cur, add, max int) bool {
	return cur+add > max
}

// splitProxyBytes splits data into <=max fragments (reassembled on the far
// side); an empty message yields one empty fragment. Keeps a WsFrame under
// Core's 128KB gRPC receive cap.
func splitProxyBytes(data []byte, max int) [][]byte {
	if max <= 0 {
		max = coreWSFragmentSize
	}
	if len(data) == 0 {
		return [][]byte{{}}
	}
	var out [][]byte
	for off := 0; off < len(data); off += max {
		end := off + max
		if end > len(data) {
			end = len(data)
		}
		out = append(out, data[off:end])
	}
	return out
}

// upgrader is the tab proxy's browser-facing WebSocket upgrader. It used to
// live in handlers/node_grpc.go (the legacy, unauthenticated /node/connect
// endpoint, now deleted) and was shared with it, which is why its old comment
// argued about node-to-node connections. This is its only caller.
//
// The origin check is what stops cross-site WebSocket hijacking here, and it
// matters more than it would elsewhere because this endpoint authenticates with
// a COOKIE (dyl_tabproxy), which a browser attaches to a cross-site WS handshake
// automatically. A page on another origin gets ITS origin sent and is rejected.
// The empty case is allowed because a browser always sends Origin on a WS
// handshake, so "" means a non-browser client - which has no victim cookie to
// carry. Both schemes are compared because Core is reached over plain http on a
// LAN or localhost as often as over https behind a proxy, and r.Host is the host
// the client actually addressed - which for a tab is its OWN content host.
//
// That last part got stronger when each tab moved to its own hostname. All tabs
// used to share one origin, so a page inside tab A could open a WebSocket to
// tab B's proxy and the check would pass. Now they are different origins and it
// does not.
var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool {
		origin := r.Header.Get("Origin")
		return origin == "" || origin == "http://"+r.Host || origin == "https://"+r.Host
	},
}

// wsUpgradeHeader names the first subprotocol the browser offered in the 101.
// A browser that offered one fails a handshake that names none, and the browser
// is upgraded before the node dials the container, so the container's own
// choice is not known yet. The offer still reaches the container (the header is
// forwarded), and an app offering one protocol - the usual case - gets exactly
// the one it will accept.
func wsUpgradeHeader(r *http.Request) http.Header {
	protos := websocket.Subprotocols(r)
	if len(protos) == 0 {
		return nil
	}
	return http.Header{"Sec-Websocket-Protocol": {protos[0]}}
}

// serveWS upgrades the browser connection and bridges it to the container WS
// over the mesh: WsOpen, then WsFrame/WsClose in both directions. Application
// messages are fragmented at coreWSFragmentSize and reassembled on the far side
// via the WsFrame.fin flag. V1 does not append the forwarded sub-path (the
// live-WS endpoint sits at the app base path in target_path).
//
// Concurrency/teardown mirrors the node-side bridge (node/grpc_tabproxy_ws.go):
// exactly one reader goroutine (browser->container, below) and exactly one
// writer (the container->browser loop, which is this function's own
// goroutine - the http.Handler call itself), so gorilla's single-reader/
// single-writer requirement on bconn is never violated. Teardown is
// exactly-once via closeOnce/done regardless of which side triggers it: the
// browser closing/erroring, the container sending WsClose/an error, or the
// node connection dying (registry.Unregister closes every pending channel,
// so ch is closed and the `!ok` branch fires here). CleanupRequest is
// deferred so the registry's pending-request map never leaks an entry past
// this handler's return, matching the SendRequestStreaming contract used by
// every other mesh caller (see serveHTTP above).
func (h *ProxyHandler) serveWS(w http.ResponseWriter, r *http.Request, tab *proxyTab) {
	bconn, err := upgrader.Upgrade(w, r, wsUpgradeHeader(r))
	if err != nil {
		return
	}
	defer bconn.Close()

	target := tab.TargetPath
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	// Security invariant #2 (see serveHTTP): normalize to a safe origin-form
	// path/query the same way before it crosses the mesh boundary, so the WS
	// path is never less sanitized than the HTTP one.
	target = sanitizeProxyPath(target)
	// A fresh, unique request_id per WS open (never reused) - the registry
	// keys the node-side bridge and pending-response channel by this id, so a
	// collision with any other in-flight request (a concurrent WS, or an
	// HTTP proxy call) would let one overwrite the other's bridge/channel.
	reqID := uuid.NewString()
	openMsg := &pb.NodeMessage{
		RequestId:  reqID,
		ServerUuid: tab.ServerUUID,
		Payload: &pb.NodeMessage_WsOpen{WsOpen: &pb.WsOpen{
			TargetPort: int32(tab.TargetPort),
			Path:       target,
			Headers:    h.forwardRequestHeaders(r),
		}},
	}
	ch, err := h.d.GRPCRegistry.SendRequestStreaming(tab.NodeID, openMsg)
	if err != nil {
		return
	}
	defer h.d.GRPCRegistry.CleanupRequest(tab.NodeID, reqID)

	done := make(chan struct{})
	var closeOnce sync.Once
	closeAll := func() {
		closeOnce.Do(func() {
			// Best-effort: if the node/connection is already gone this send
			// simply fails and is ignored - there is nothing left to notify.
			h.d.GRPCRegistry.SendOnStream(tab.NodeID, &pb.NodeMessage{
				RequestId:  reqID,
				ServerUuid: tab.ServerUUID,
				Payload:    &pb.NodeMessage_WsClose{WsClose: &pb.WsClose{Code: 1000}},
			})
			close(done)
			bconn.Close()
		})
	}

	// Access lost while the bridge is open (watchAccess). Closing the socket
	// also frees a write stuck on a slow browser.
	defer context.AfterFunc(r.Context(), closeAll)()

	// browser -> container (sole reader of bconn). Bounded like the other
	// direction: a message is read whole into memory, and one multi-gigabyte
	// message from a tab's page took a Core replica down.
	bconn.SetReadLimit(maxWSMessageBytes)
	go func() {
		defer closeAll()
		for {
			mt, data, rerr := bconn.ReadMessage()
			if rerr != nil {
				return
			}
			h.d.DataLimiter.Wait(r.Context(), tab.ServerUUID, len(data))
			h.d.TabMeter.Add(tab.ServerUUID, tab.NodeID, int64(len(data)), 0)
			frags := splitProxyBytes(data, coreWSFragmentSize)
			for i, f := range frags {
				if serr := h.d.GRPCRegistry.SendOnStream(tab.NodeID, &pb.NodeMessage{
					RequestId:  reqID,
					ServerUuid: tab.ServerUUID,
					Payload: &pb.NodeMessage_WsFrame{WsFrame: &pb.WsFrame{
						Opcode: int32(mt), Data: f, Fin: i == len(frags)-1,
					}},
				}); serr != nil {
					return
				}
			}
		}
	}()

	// container -> browser (sole writer of bconn)
	var rxBuf []byte
	rxOpcode := websocket.TextMessage
	for {
		select {
		case <-done:
			return
		case resp, ok := <-ch:
			if !ok {
				// Node/connection died: registry.Unregister closed ch.
				closeAll()
				return
			}
			if resp.GetWsClose() != nil || resp.GetError() != nil {
				closeAll()
				return
			}
			fr := resp.GetWsFrame()
			if fr == nil {
				continue
			}
			// DoS-mirror fix: cap the reassembled message the same way the
			// node side caps its own Core->container reassembly. Past the
			// cap, stop reassembling and tear the bridge down via the
			// existing teardown path instead of growing rxBuf unboundedly.
			if wsReassemblyExceeded(len(rxBuf), len(fr.Data), maxWSMessageBytes) {
				closeAll()
				return
			}
			rxBuf = append(rxBuf, fr.Data...)
			if fr.Opcode != 0 {
				rxOpcode = int(fr.Opcode)
			}
			if !fr.Fin {
				continue
			}
			h.d.DataLimiter.Wait(r.Context(), tab.ServerUUID, len(rxBuf))
			h.d.TabMeter.Add(tab.ServerUUID, tab.NodeID, 0, int64(len(rxBuf)))
			if werr := bconn.WriteMessage(rxOpcode, rxBuf); werr != nil {
				closeAll()
				return
			}
			rxBuf = nil
		}
	}
}
