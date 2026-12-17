package auth

import (
	"context"
	"crypto/sha256"
	"database/sql" // Import Models
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"dylaris-core/authz"
	"dylaris-core/handlers/access"
	"dylaris-core/handlers/audit"
	"dylaris-core/handlers/httpx"
	"dylaris-core/handlers/reqctx"
	"dylaris-core/models"
	"dylaris-core/services"
	"dylaris-core/services/demo"
	"dylaris-core/store"
	"dylaris-pkg/validate"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"
)

type AuthHandler struct {
	d      Deps
	jwtKey []byte
}

func NewAuthHandler(d Deps, jwtSecret string) *AuthHandler {
	return &AuthHandler{d: d, jwtKey: []byte(jwtSecret)}
}

// IssueToken signs a standard session JWT for the given user. Extracted
// from the login handler so other handlers (the setup wizard, future
// admin-impersonation flows) can mint tokens without duplicating the signing
// + claim shape.
// pwdHash is the caller's stored password hash, which binds the session to it
// (see passwordFingerprint). Callers that genuinely have no hash to bind to -
// the demo account short-circuit - pass "", and such a session is simply not
// password-bound; there is nothing for a reset to invalidate.
// Lifetime and sliding: session_lifetime.go.
func (h *AuthHandler) IssueToken(username string, isAdmin bool, pwdHash string) (string, error) {
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, newSessionClaims(username, isAdmin, pwdHash))
	return token.SignedString(h.jwtKey)
}

// IssueTabProxyTicket signs a short-lived, tab-proxy-scoped JWT. The caller
// (ProxyHandler.MintTicket, on the panel's own origin) has already run this
// request through AuthMiddleware plus the tabs.read capability for this exact
// server/tab, so the ticket just carries that already-verified identity +
// scope forward: username/isAdmin, the server+tab it is valid for, and
// whether the underlying session is read-only (demo account). It is signed
// with the same key as a normal session token but is rejected by
// AuthMiddleware everywhere else (Purpose == "tab_proxy" is 403'd, see
// below) - it can never stand in for the real session token.
//
// sessionID is the minting session's id, so signing that session out ends the
// ticket too (ParseTabProxyTicket).
func (h *AuthHandler) IssueTabProxyTicket(sessionID, username string, isAdmin bool, serverID, tabID int, readOnly bool) (string, error) {
	expiresAt := time.Now().Add(reqctx.TabProxyTicketTTL)
	claims := &Claims{
		Username:         username,
		IsAdmin:          isAdmin,
		Purpose:          "tab_proxy",
		ServerID:         serverID,
		TabID:            tabID,
		ReadOnly:         readOnly,
		RegisteredClaims: jwt.RegisteredClaims{ID: sessionID, ExpiresAt: jwt.NewNumericDate(expiresAt)},
	}
	// Only TabTicketHolder reads it. A failed read leaves it empty, which that
	// refuses: the ticket still opens the tab, its streams end at the recheck.
	if h.d.Store != nil {
		if u, err := h.d.Store.GetUserByUsername(username); err == nil {
			claims.PwdFp = passwordFingerprint(sessionKey(u))
		}
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(h.jwtKey)
}

// TabTicketHolder is the account a tab-proxy ticket was minted for, nil once
// the minting session was signed out, the password changed or the account is
// gone. It takes the claims rather than the ticket because the stream it is
// asked about outlives the ticket's five minutes.
func (h *AuthHandler) TabTicketHolder(username, sessionID, pwdFp string) *models.User {
	if sessionRevoked(context.Background(), h.d.Store, h.d.Redis, sessionID) {
		return nil
	}
	u, err := h.d.Store.GetUserByUsername(username)
	if err != nil || u == nil || pwdFp != passwordFingerprint(sessionKey(u)) {
		return nil
	}
	return u
}

// ParseTabProxyTicket validates a tab-proxy ticket string: signature, not
// expired, and Purpose == "tab_proxy". It deliberately does NOT check the
// server/tab-id claims against a request URL - the caller (tab_proxy.go)
// does that, since only it knows which {id}/{tabId} the request is for.
func (h *AuthHandler) ParseTabProxyTicket(tokenString string) (*Claims, error) {
	claims := &Claims{}
	token, err := jwt.ParseWithClaims(tokenString, claims, func(t *jwt.Token) (interface{}, error) {
		return h.jwtKey, nil
	}, jwt.WithValidMethods([]string{"HS256"}))
	if err != nil || !token.Valid {
		return nil, errors.New("invalid token")
	}
	if claims.Purpose != "tab_proxy" {
		return nil, errors.New("wrong token purpose")
	}
	// A ticket from before tickets carried the session has no id and lapses
	// within its five minutes.
	if sessionRevoked(context.Background(), h.d.Store, h.d.Redis, claims.ID) {
		return nil, errors.New("session ended")
	}
	return claims, nil
}

// DemoStatus GET /api/auth/demo-login — public, rate-limited. Answers only
// whether a demo account exists, minting nothing.
//
// It exists so a caller can decide whether to OFFER the demo before triggering
// it. Without it the only way to find out was to POST, which mints a session as
// a side effect of asking a question - so anything wanting to render a "try the
// demo" button either created sessions nobody used or advertised a button that
// 404s. The answer leaks nothing the button itself would not.
func (h *AuthHandler) DemoStatus(w http.ResponseWriter, r *http.Request) {
	available := false
	if h.d.StoreEnabled && h.d.Store != nil {
		if uuid, _ := h.d.Store.GetSetting(demo.AccountUUIDSetting); uuid != "" {
			if u, err := h.d.Store.GetUserByID(uuid); err == nil && u != nil {
				available = true
			}
		}
	}
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "available": available})
}

// DemoLogin POST /api/auth/demo-login — public, rate-limited.
// Issues a normal session for the designated read-only demo account, so the
// website/panel can offer a one-click "View demo" with no credentials. The
// account is forced GET-only by AuthMiddleware, so the session can only view.
// Returns 404 when no demo account is configured (feature off).
func (h *AuthHandler) DemoLogin(w http.ResponseWriter, r *http.Request) {
	if !h.d.StoreEnabled {
		httpx.SendJSONError(w, "Demo is not enabled", http.StatusNotFound)
		return
	}
	if h.d.Store == nil {
		httpx.SendJSONError(w, "Database not connected", http.StatusServiceUnavailable)
		return
	}
	uuid, _ := h.d.Store.GetSetting(demo.AccountUUIDSetting)
	if uuid == "" {
		httpx.SendJSONError(w, "Demo is not enabled", http.StatusNotFound)
		return
	}
	u, err := h.d.Store.GetUserByID(uuid)
	if err != nil || u == nil {
		httpx.SendJSONError(w, "Demo account unavailable", http.StatusNotFound)
		return
	}
	// Checked again here and not only when the account was designated: it can
	// be given an admin flag or a staff role afterwards, and every public demo
	// session would then hold it.
	if caps, ok := access.StrictPanelCaps(h.d.Store, u.ID); u.IsAdmin || !ok || len(caps) > 0 {
		log.Printf("demo login: the demo account %s holds staff rights, refusing", u.Username)
		httpx.SendJSONError(w, "Demo account unavailable", http.StatusNotFound)
		return
	}
	// The setting above may come from the cached snapshot. Clearing the demo
	// account ends its sessions, so one signed from a stale setting right after
	// would be a public session that is no longer read-only.
	if current, _ := store.FreshSettings(h.d.Store)(demo.AccountUUIDSetting); current != u.ID {
		httpx.SendJSONError(w, "Demo is not enabled", http.StatusNotFound)
		return
	}
	token, err := h.IssueToken(u.Username, false, sessionKey(u))
	if err != nil {
		httpx.SendJSONError(w, "Failed to issue token", http.StatusInternalServerError)
		return
	}
	setSessionCookie(w, r, token, int(sessionTTL.Seconds()))
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "token": token, "username": u.Username})
}

// ... Structs LoginRequest, Claims, UpdateRequest etc. kept as-is ...
// Claims.Purpose distinguishes normal sessions ("" / "session") from
// short-lived special-purpose tokens. "2fa_setup" is a token issued at
// login when the policy demands 2FA and the user hasn't configured it
// yet — accepted only by /auth/2fa/setup and /auth/2fa/verify so the
// user can finish enrollment, nothing else.
type Claims struct {
	Username string `json:"username"`
	IsAdmin  bool   `json:"isAdmin"`
	Purpose  string `json:"purpose,omitempty"`
	// ServerID, TabID and ReadOnly are only set when Purpose == "tab_proxy":
	// the server + tab this ticket authorizes, and whether the underlying
	// session was read-only (demo account) at mint time.
	ServerID int  `json:"serverId,omitempty"`
	TabID    int  `json:"tabId,omitempty"`
	ReadOnly bool `json:"readOnly,omitempty"`
	// PwdFp marks the password hash this session was issued against, so
	// changing the password ends every session that predates it. See
	// passwordFingerprint and the check in AuthMiddleware.
	PwdFp string `json:"pfp,omitempty"`
	// LoginAt is when the password was typed (unix seconds). Sliding keeps it,
	// so the absolute cap counts from the real login.
	LoginAt int64 `json:"lat,omitempty"`
	jwt.RegisteredClaims
}

// passwordFingerprint reduces a bcrypt hash to a short, non-reversible marker.
//
// A session is a stateless JWT: nothing on the server can retract one, so an
// account whose password was reset BECAUSE it was compromised kept the
// attacker's session alive for the rest of its 24 hours. Measured on a live
// stack: an admin reset the password through the break-glass route, the old
// password stopped working, the new one worked - and the session token minted
// before the reset still answered 200.
//
// Deriving the marker from the stored hash rather than adding a
// password_changed_at column is what makes it cover every write path at once:
// the self-service profile change writes through UpdateUser, the admin reset
// and the emailed reset write through UpdateUserPassword, and a fourth path
// added later is covered without anyone remembering to stamp a column - which
// is precisely how this codebase loses guards.
//
// The row is already loaded on every request (below, to decide whether the
// account still exists), so this costs one SHA-256 over a 60-byte string, not
// a second query. Not the hash itself: the token is handed to the client, and
// a bcrypt hash inside it would be an offline cracking target.
func passwordFingerprint(hash string) string {
	if hash == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(hash))
	return hex.EncodeToString(sum[:8])
}

// sessionKey is what a session is bound to: the password hash, plus the
// account's session epoch once that has been bumped. passwordFingerprint of it
// goes into every session and SSE ticket and is compared on every request, so
// bumping the epoch ends every session of the account at once - "sign out
// everywhere", turning 2FA on or off, an admin's 2FA reset. Before it, only a
// password change could end a session early: logging out cleared one cookie,
// and a session taken from the account kept working for the rest of its 24
// hours whatever its owner did about 2FA.
//
// Epoch 0 is the bare hash, so every session issued before this existed stays
// valid.
func sessionKey(u *models.User) string {
	if u == nil {
		return ""
	}
	if u.SessionEpoch == 0 {
		return u.Password
	}
	return u.Password + "#" + strconv.Itoa(u.SessionEpoch)
}

// purposes whitelisted for setup-token JWTs. Anything else gets 403'd
// by AuthMiddleware so the bearer of a setup token can't access regular
// endpoints just because they have a valid signature.
//
// Path AND method. It used to be the path alone, which let a setup token PUT
// /api/auth/profile - and a password change there (to the same password)
// hands back a full session: everything "2FA required" was meant to withhold,
// for anyone holding the password of an account that had not enrolled yet.
var setupTokenAllowedPaths = map[string]string{
	"/api/auth/2fa/setup":  http.MethodPost,
	"/api/auth/2fa/verify": http.MethodPost,
	// Used by the forced-setup page to load the user's username.
	"/api/auth/profile": http.MethodGet,
}

type LoginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	TOTPCode string `json:"totpCode,omitempty"` // 6-digit TOTP or 8-char backup code
}
type UpdateRequest struct {
	OldPassword       string  `json:"oldPassword"`
	NewUsername       *string `json:"newUsername,omitempty"`
	NewPassword       *string `json:"newPassword,omitempty"`
	MinecraftUsername *string `json:"minecraftUsername,omitempty"`
	Email             *string `json:"email,omitempty"`
	// TOTPCode is required, when the account has 2FA, to change the email or
	// the password: both decide who can get back in.
	TOTPCode string `json:"totpCode,omitempty"`
	// Note: 2FA is NOT toggled via this endpoint — use /auth/2fa/setup + /auth/2fa/verify
	// (or /auth/2fa/disable) so the user must prove possession of the secret.
}

func (h *AuthHandler) AuthMiddleware(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		authHeader := r.Header.Get("Authorization")
		// SSE auth ticket: EventSource cannot set an Authorization header, so
		// the panel mints a short-lived random ticket (POST /api/sse-ticket)
		// and carries it in the URL instead of the session JWT — the JWT must
		// never appear in URLs (access logs / Referer). Confined to GET. A
		// valid ticket resolves to a username in Redis, and we re-derive the
		// full identity (incl. isAdmin) from the DB so nothing here is
		// client-supplied. The ticket TTL is refreshed on every accepted
		// request, giving a sliding window so native EventSource reconnects
		// keep working with the same ?ticket=.
		if authHeader == "" && r.Method == http.MethodGet && h.d.Redis != nil && sseTicketPaths.MatchString(r.URL.Path) {
			if ticket := r.URL.Query().Get("ticket"); ticket != "" {
				key := "sse:ticket:" + ticket
				if stored, err := h.d.Redis.Get(r.Context(), key).Result(); err == nil && stored != "" {
					username, ticketFp, ticketSID, legacy := parseSSETicket(stored)
					w.Header().Set("Referrer-Policy", "no-referrer")
					w.Header().Set("Cache-Control", "no-store")
					// Beam opens these streams straight against Core: its asset
					// server hands the webview a response only once it is
					// complete, so a stream proxied through it never arrives.
					// That makes them cross-origin reads, allowed for the
					// webview's origin only and without credentials - the ticket
					// in the URL is the whole authorization, as it already was.
					if origin := r.Header.Get("Origin"); origin != "" && isWailsWebviewOrigin(origin) {
						w.Header().Set("Access-Control-Allow-Origin", origin)
						w.Header().Add("Vary", "Origin")
					}
					// Checked before the slide: a stream reconnecting every few
					// minutes kept a signed-out session's ticket alive for good.
					if sessionRevoked(r.Context(), h.d.Store, h.d.Redis, ticketSID) {
						h.d.Redis.Del(r.Context(), key)
						httpx.SendJSONError(w, "Your session has ended - please sign in again", http.StatusUnauthorized)
						return
					}
					// Sliding window: keep long-lived streams alive.
					if !legacy {
						h.d.Redis.Expire(r.Context(), key, sseTicketTTL)
					}

					// FAIL CLOSED, same rule as the Bearer path below.
					//
					// This used to swallow the lookup error and continue with
					// isAdmin=false and NO userID in the context - the exact
					// shape the Bearer path was fixed out of. It survived here
					// because the branch is GET-only, which looks like it bounds
					// the damage, and it does not: ListLinkRoutes is a GET that
					// reads userID with a bare .(string), so a nil value panics
					// the request rather than filtering to nothing.
					//
					// The reachable case needs no outage. The ticket outlives the
					// account, and its TTL is refreshed on every accepted request
					// (the sliding window just above), so a deleted user's
					// EventSource keeps its own ticket alive indefinitely. The
					// ticket is dropped rather than left to slide; a rename lands
					// here too, since the ticket stores the name, and re-minting
					// after a 401 is what the panel already does.
					isAdmin := false
					userID := ""
					var ticketUser *models.User
					if h.d.Store != nil {
						user, uerr := h.d.Store.GetUserByUsername(username)
						if errors.Is(uerr, sql.ErrNoRows) || (uerr == nil && user == nil) {
							h.d.Redis.Del(r.Context(), key)
							httpx.SendJSONError(w, "Account no longer exists", http.StatusUnauthorized)
							return
						}
						if uerr != nil {
							log.Printf("auth: could not resolve SSE ticket holder %q: %v", username, uerr)
							httpx.SendJSONError(w, "Could not verify account", http.StatusServiceUnavailable)
							return
						}
						// The same rule the session token follows: a ticket minted
						// under an older password is over.
						if ticketFp != "" && ticketFp != passwordFingerprint(sessionKey(user)) {
							h.d.Redis.Del(r.Context(), key)
							httpx.SendJSONError(w, "Your session has ended - please sign in again", http.StatusUnauthorized)
							return
						}
						isAdmin = user.IsAdmin
						userID = user.ID
						ticketUser = user
					}
					ctx := context.WithValue(r.Context(), "username", username)
					ctx = context.WithValue(ctx, "isAdmin", isAdmin)
					if userID != "" {
						ctx = context.WithValue(ctx, "userID", userID)
						ctx = authz.WithUser(ctx, ticketUser)
					}
					next(w, r.WithContext(ctx))
					return
				}
				// Invalid/expired ticket: fall through to the logic below,
				// which 401s (no Authorization header, no ?token=).
			}
		}
		// Fallback: EventSource (SSE) cannot send custom headers, so accept a
		// ?token= query param. Confine it to GET (SSE + downloads) — a mutating
		// verb never legitimately authenticates via the URL — and when used,
		// stop the token from leaking onward: no-referrer keeps it out of the
		// Referer header if the page navigates away, no-store keeps it out of
		// shared caches/proxies.
		if authHeader == "" {
			if qToken := r.URL.Query().Get("token"); qToken != "" && r.Method == http.MethodGet {
				authHeader = "Bearer " + qToken
				w.Header().Set("Referrer-Policy", "no-referrer")
				w.Header().Set("Cache-Control", "no-store")
			}
		}
		// The session cookie: same JWT, different transport. Last, so an
		// explicit Authorization header always wins - ambient authority must
		// never override something the caller stated.
		//
		// The CSRF gate applies ONLY here. A request that named its own
		// credential cannot be triggered by a page somebody else wrote.
		cookieAuth := false
		if authHeader == "" {
			if tok := sessionTokenFromCookie(r); tok != "" {
				if !requireSameOriginForCookieAuth(r, h.d.FrontendURL) {
					httpx.SendJSONError(w, "Cross-origin request refused", http.StatusForbidden)
					return
				}
				authHeader = "Bearer " + tok
				cookieAuth = true
			}
		}
		if authHeader == "" {
			httpx.SendJSONError(w, "Missing Authorization Header", http.StatusUnauthorized)
			return
		}
		tokenString := strings.TrimPrefix(authHeader, "Bearer ")
		claims := &Claims{}
		token, err := jwt.ParseWithClaims(tokenString, claims, func(token *jwt.Token) (interface{}, error) {
			return h.jwtKey, nil
		}, jwt.WithValidMethods([]string{"HS256"}))
		if err != nil || !token.Valid {
			// A dead cookie is removed rather than left to be resent on every
			// request until it expires: the browser keeps sending it, and
			// each rejection looks to the panel like a server fault rather than
			// a signed-out state.
			if cookieAuth {
				clearSessionCookie(w, r)
			}
			httpx.SendJSONError(w, "Invalid Token", http.StatusUnauthorized)
			return
		}
		// Signed out on this device. Same answer as a dead token: to the panel
		// both mean "sign in again".
		withSessionID(claims, tokenString)
		if sessionRevoked(r.Context(), h.d.Store, h.d.Redis, claims.ID) {
			if cookieAuth {
				clearSessionCookie(w, r)
			}
			httpx.SendJSONError(w, "Your session has ended - please sign in again", http.StatusUnauthorized)
			return
		}

		// Setup tokens are scoped to a tiny allowlist. Any other endpoint
		// must reject them with 403 - bearer doesn't have a full session yet.
		if claims.Purpose == "2fa_setup" {
			if m, ok := setupTokenAllowedPaths[r.URL.Path]; !ok || m != r.Method {
				httpx.SendJSONError(w, "Token is restricted to 2FA setup - finish enrollment first", http.StatusForbidden)
				return
			}
		}

		// tab_proxy tickets are validated exclusively by the tab-proxy
		// handler's own cookie parsing (root router, not behind
		// AuthMiddleware) - they must never authenticate a normal /api call,
		// even though they share the session signing key.
		if claims.Purpose == "tab_proxy" {
			httpx.SendJSONError(w, "Token is restricted to the tab proxy", http.StatusForbidden)
			return
		}

		// Everything above is a DENYLIST, and it named the two token types that
		// existed when it was written. A third one already did not appear in it:
		// the BEAM TICKET.
		//
		// A beam ticket is HS256-signed with this exact key (BEAM_JWT_SECRET is
		// wired to JWT_SECRET in both compose files, deliberately - see the
		// README), carries a "username" claim under the same JSON name a session
		// uses, and carries no purpose at all. It therefore fell through to the
		// session path below, and since authorization is then re-read from the
		// user ROW, the bearer got that user's full session for the ticket's 30
		// minutes.
		//
		// Who holds one: the ticket travels to the beam desktop app, through the
		// gateway beam-relay (a separate repo and deployment), and to the NODE -
		// which for BYON is the customer's own machine. So a BYON operator who
		// receives an admin's beam ticket could replay it here as that admin.
		//
		// The rule is an ALLOWLIST by construction rather than a third name on
		// the list: every token this middleware should accept comes from
		// IssueToken / the login handler, and none of them sets an issuer. Any
		// future token type minted with this key the way the beam ticket was -
		// with its own issuer, for its own audience - is refused here without
		// anyone having to remember to extend a list.
		if claims.Issuer != "" {
			httpx.SendJSONError(w, "Token was not issued for the panel API", http.StatusForbidden)
			return
		}

		ctx := context.WithValue(r.Context(), "username", claims.Username)
		ctx = context.WithValue(ctx, "isAdmin", claims.IsAdmin)
		// Handlers that re-authenticate need to know WHICH kind of token this is.
		// A 2fa_setup token is minted only by a successful password login, lives
		// 15 minutes and reaches three paths, so the password is already proven
		// for its bearer; a normal session token is long-lived and stealable and
		// proves nothing about who is holding it right now.
		ctx = reqctx.WithTokenPurpose(ctx, claims.Purpose)
		ctx = reqctx.WithSessionClaims(ctx, claims)

		// Resolve userID from DB for invite checks.
		//
		// FAIL CLOSED on a failed lookup. Everything below used to sit inside
		// `if err == nil`, so an error silently produced a session that was
		// authenticated but had NO userID and had skipped the demo read-only
		// gate entirely. Two consequences: handlers that scope by owner
		// (gateway link routes) asserted a missing value and panicked, and the
		// demo gate fixed one level down in 2b0b6d5 never ran at all.
		//
		// A missing row means the account was deleted while its token was still
		// valid, which is a 401 - the token names someone who no longer exists.
		// Any other error is infrastructure, and must not read as "your login is
		// bad": that would log everyone out during a database blip and hide the
		// outage.
		if h.d.Store != nil {
			// Before the read, so anything that commits after this moment
			// is newer than the identity this request acts on.
			ctx = reqctx.WithIdentityLoadedAt(ctx, time.Now())
			user, err := h.d.Store.GetUserByUsername(claims.Username)
			if errors.Is(err, sql.ErrNoRows) || (err == nil && user == nil) {
				httpx.SendJSONError(w, "Account no longer exists", http.StatusUnauthorized)
				return
			}
			if err != nil {
				log.Printf("auth: could not resolve %q: %v", claims.Username, err)
				httpx.SendJSONError(w, "Could not verify account", http.StatusServiceUnavailable)
				return
			}

			// A password change ends the sessions that predate it. Same rule as
			// the row-over-claim one below, applied to the credential itself:
			// the claim says which password this session was issued against,
			// the row says which one is current, and until now nothing
			// compared them - so resetting a password because the account was
			// compromised left the attacker's session alive for the rest of
			// its 24 hours.
			//
			// The comparison is exact, an EMPTY claim included. It used to let
			// an empty claim through for tokens minted before fingerprints
			// existed, and those aged out long ago - but the exception meant a
			// token signed by hand with the key, carrying just a username,
			// passed as that user. An account with no password at all has an
			// empty fingerprint on both sides and still matches.
			if claims.ExpiresAt == nil || claims.PwdFp != passwordFingerprint(sessionKey(user)) {
				httpx.SendJSONError(w, "Your session has ended - please sign in again", http.StatusUnauthorized)
				return
			}

			ctx = context.WithValue(ctx, "userID", user.ID)
			// The row itself, for handlers in this request that need more of it
			// than the id (profile, usage). Request-scoped: never reused across
			// requests.
			ctx = authz.WithUser(ctx, user)

			// Authorization comes from the ROW, never from the claim.
			//
			// The claim was signed at login and the session lasts 24 hours, so
			// PUT /admin/users/{id}/role took a full day to take effect on the
			// person it was aimed at. SetUserRole writes users.is_admin
			// immediately, but a demoted admin's token still said isAdmin:true,
			// and that is what landed in the context - which authz.Resolve
			// short-circuits on to grant EVERY capability. The demotion did not
			// merely lag: the window was long enough, and carried users.write
			// and panelroles.write, for the demoted account to simply promote
			// itself back.
			//
			// The row is right here already; it is fetched a few lines up to
			// decide whether the account still exists at all. The SSE-ticket
			// branch near the top of this function has always re-derived
			// identity from the database for exactly this reason ("so nothing
			// here is client-supplied") - this is the same rule applied to the
			// path that carries every other request.
			//
			// Promotions land immediately too, which is the harmless direction.
			// One deliberate gap remains: IsAdminToken, which the maintenance
			// gate calls BEFORE any of this, still reads the claim because it
			// runs without a database. A just-demoted admin can therefore still
			// pass a maintenance window for the rest of their token's life - and
			// then arrives here, gets a non-admin identity, and is refused by
			// every admin route.
			ctx = context.WithValue(ctx, "isAdmin", user.IsAdmin)

			// The demo account is read-only: reject every mutating verb so a
			// public demo session can only ever view, never change anything.
			// One central gate covers all write endpoints (power, files, RCON,
			// profile, server-create, ...) without per-handler checks.
			if !user.IsAdmin &&
				r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
				// Refuse when the answer is UNKNOWN, not just when it is
				// "yes". The lookup's error used to be discarded, and its
				// zero value said "not the demo account" - so a failed
				// settings read silently lifted the read-only gate.
				demo, derr := demo.IsAccountChecked(h.d.Store, h.d.StoreEnabled, user.ID)
				if derr != nil {
					httpx.SendJSONError(w, "Could not verify account restrictions", http.StatusServiceUnavailable)
					return
				}
				if demo {
					httpx.SendJSONError(w, "The demo account is read-only", http.StatusForbidden)
					return
				}
			}

			// Only a full panel session in a cookie slides; a bearer copy has
			// no jar to receive the new one.
			if cookieAuth && claims.Purpose == "" {
				h.slideSession(w, r, claims)
			}
		}

		next(w, r.WithContext(ctx))
	}
}

// IsAdminToken reports whether the request carries a valid token whose claims
// mark an admin. Used by middleware that runs before AuthMiddleware (the
// maintenance gate) to honor the admin bypass without a full auth pass.
func (h *AuthHandler) IsAdminToken(r *http.Request) bool {
	authHeader := r.Header.Get("Authorization")
	if authHeader == "" {
		if q := r.URL.Query().Get("token"); q != "" {
			authHeader = "Bearer " + q
		}
	}
	tokenString := strings.TrimPrefix(authHeader, "Bearer ")
	// The panel sends only the session cookie, so without this no browser
	// admin passes a maintenance window, not even to switch it off. Same
	// precedence as AuthMiddleware: a stated credential wins over the cookie.
	// No CSRF check here: passing this gate grants nothing, AuthMiddleware
	// still runs its own cookie checks behind it.
	if tokenString == "" {
		tokenString = sessionTokenFromCookie(r)
	}
	if tokenString == "" {
		return false
	}
	claims := &Claims{}
	token, err := jwt.ParseWithClaims(tokenString, claims, func(t *jwt.Token) (interface{}, error) {
		return h.jwtKey, nil
	}, jwt.WithValidMethods([]string{"HS256"}))
	if err != nil || !token.Valid {
		return false
	}
	// Same shape AuthMiddleware demands of a session (hasSessionShape); the
	// maintenance bypass must not be cheaper to forge than a session.
	return claims.IsAdmin && hasSessionShape(claims)
}

// hasSessionShape reports whether a token carries what every session and
// 2fa_setup token Core mints carries: an expiry and a password fingerprint.
// Without them a token is one somebody signed by hand with the key, which an
// HS256 verifier (the beam relay, until 2026.10.25.8) also held.
func hasSessionShape(c *Claims) bool {
	return c.ExpiresAt != nil && c.PwdFp != ""
}

// invalidLoginMessage is returned for BOTH an unknown username and a wrong
// password, so a failed login says nothing about which of the two it was.
const invalidLoginMessage = "Invalid username or password"

// LoginHandler POST /api/auth/login - issues the session JWT. A wrong password
// and an unknown username answer identically, so the form cannot be turned
// into a username oracle, and a database outage answers 503 rather than 401 so
// it does not read as bad credentials.
func (h *AuthHandler) LoginHandler(w http.ResponseWriter, r *http.Request) {
	if h.d.Store == nil {
		httpx.SendJSONError(w, "Database not connected", http.StatusServiceUnavailable)
		return
	}

	var req LoginRequest
	json.NewDecoder(r.Body).Decode(&req)

	// STORE REFACTOR: No more raw SQL queries!
	user, err := h.d.Store.GetUserByUsername(req.Username)

	if err == sql.ErrNoRows {
		// Same wording as the wrong-password branch below, deliberately: a
		// distinct "user not found" turns the login form into a username oracle.
		httpx.SendJSONError(w, invalidLoginMessage, http.StatusUnauthorized)
		return
	} else if err != nil {
		if dbUnavailable(err) {
			httpx.SendJSONError(w, "The database is currently unavailable — please try again in a moment.", http.StatusServiceUnavailable)
			return
		}
		httpx.SendJSONError(w, "Database Error", http.StatusInternalServerError)
		return
	}

	if err := bcrypt.CompareHashAndPassword([]byte(user.Password), []byte(req.Password)); err != nil {
		httpx.SendJSONError(w, invalidLoginMessage, http.StatusUnauthorized)
		return
	}

	// Email-verify gate: if the server requires verification and
	// this user hasn't verified yet, block login with a distinctive flag so
	// the UI can offer a "resend verification email" button instead of a
	// generic auth error. Admins still get to log in even when unverified —
	// otherwise a misconfigured SMTP would lock everyone out.
	policy, ok := enforcedPolicy(w, h.d.Store)
	if !ok {
		return
	}
	if policy.EmailVerifyRequired && !user.IsAdmin && user.EmailVerifiedAt == nil {
		w.WriteHeader(http.StatusForbidden)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success":              false,
			"requiresVerification": true,
			"email":                user.Email,
			"message":              "Please verify your email address before signing in.",
		})
		return
	}

	// 2FA enforcement gate: if the policy requires 2FA for this
	// user (admin or everyone) and they haven't enrolled, issue a *setup token*
	// — a short-lived JWT scoped exclusively to the 2FA setup endpoints —
	// instead of a normal session. Forces enrollment before they can use the
	// panel. Admins enforcing 2FA on themselves still works: they get the
	// setup token like anyone else.
	if !user.Is2FAEnabled {
		if policy.Requires2FA(user.IsAdmin) {
			setupExp := time.Now().Add(15 * time.Minute)
			setupClaims := &Claims{
				Username:         user.Username,
				IsAdmin:          user.IsAdmin,
				Purpose:          "2fa_setup",
				PwdFp:            passwordFingerprint(sessionKey(user)),
				RegisteredClaims: jwt.RegisteredClaims{ExpiresAt: jwt.NewNumericDate(setupExp)},
			}
			tok := jwt.NewWithClaims(jwt.SigningMethodHS256, setupClaims)
			setupTokenString, _ := tok.SignedString(h.jwtKey)
			w.WriteHeader(http.StatusForbidden)
			json.NewEncoder(w).Encode(map[string]interface{}{
				"success":           false,
				"requires2FASetup":  true,
				"setupToken":        setupTokenString,
				"setupTokenExpires": setupExp.Unix(),
				"message":           "Two-factor authentication is required for this account. Finish enrollment to continue.",
			})
			return
		}
	}

	// 2FA gate: if the user has 2FA enabled, require a valid TOTP or backup code.
	if user.Is2FAEnabled {
		if req.TOTPCode == "" {
			// Signal to the frontend that a code is needed without leaking
			// whether the password was correct (it was — but we still
			// expose this fact since 2FA is the user's chosen second factor).
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]interface{}{
				"success":     false,
				"requires2FA": true,
				"message":     "2FA code required",
			})
			return
		}
		ok, err := h.verifyTOTPOrBackup(user, req.TOTPCode)
		if err != nil {
			codeCheckFailed(w, err)
			return
		}
		if !ok {
			httpx.SendJSONError(w, "Invalid 2FA code", http.StatusUnauthorized)
			return
		}
	}

	// Bound to the password it was issued against; the cookie's Max-Age is the
	// same window as the token.
	tokenString, err := h.IssueToken(user.Username, user.IsAdmin, sessionKey(user))
	if err != nil {
		httpx.SendJSONError(w, "Failed to issue token", http.StatusInternalServerError)
		return
	}

	// Best-effort last-login stamp. Auto-delete reads this to distinguish
	// active vs dormant users — a stale value here is harmless.
	if err := h.d.Store.UpdateLastLoginAt(user.ID); err != nil {
		// Non-fatal — log and continue so a slow DB write never blocks login.
		log.Printf("login: UpdateLastLoginAt for userID=%s failed: %v", user.ID, err)
	}

	// Auto-rescue: if the user was already in pending_deletion
	// state, cancel the scheduled deletion silently. The fact that they
	// logged in is the strongest possible signal that the account is alive.
	if user.DeletionStatus == "pending_deletion" {
		if err := h.d.Store.CancelUserDeletion(user.ID); err == nil {
			audit.LogIdentity(h.d.Store, r, audit.AuditEventDeletionCancelledAtLogin, user.ID, user.ID, nil)
		}
	}

	// The session goes out as an HttpOnly cookie. It is still in the body too,
	// and that is not redundancy for its own sake: the Beam desktop client and
	// anything else driving this API programmatically read it from there, and
	// the panel is the only caller that has a cookie jar to put it in.
	//
	// What CHANGED is that the panel no longer stores what it reads. That is
	// where the win is - a token in localStorage is readable by any script that
	// manages to run on the page.
	setSessionCookie(w, r, tokenString, int(sessionTTL.Seconds()))
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"token":   tokenString,
		"isAdmin": user.IsAdmin,
	})
}

// dbUnavailable reports whether err looks like the database being
// unreachable or not yet ready, rather than a genuine query failure.
// Both the connection being down and the schema not being rebuilt yet
// (the schema-heal loop recreates it) are transient — the right
// user-facing response is "try again shortly", not a hard 500.
func dbUnavailable(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, n := range []string{
		"connection refused", "dial tcp", "no such host",
		"bad connection", "connection reset", "broken pipe",
		"i/o timeout", "server closed the connection",
		"the database system is", // starting up / shutting down / in recovery
		"does not exist",         // schema not rebuilt yet
	} {
		if strings.Contains(msg, n) {
			return true
		}
	}
	return false
}

// GetProfileHandler GET /api/auth/profile - the calling user's own row, with
// the password hash cleared before it is written out.
func (h *AuthHandler) GetProfileHandler(w http.ResponseWriter, r *http.Request) {
	if h.d.Store == nil {
		return
	}
	username := r.Context().Value("username").(string)

	// The row AuthMiddleware loaded for this request, else a fresh read.
	user := authz.UserFromContext(r.Context())
	if user == nil || user.Username != username {
		var err error
		if user, err = h.d.Store.GetUserByUsername(username); err != nil {
			httpx.SendJSONError(w, "User not found", http.StatusNotFound)
			return
		}
	}

	// Clear password before sending
	user.Password = ""
	// The ticket pages gate on what Core decides, not on users.role: a supporter
	// made through the panel-role screen keeps role "user".
	perms := access.EffectivePermissionsOf(user, h.d.Authz)
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "user": struct {
		*models.User
		IsSupport        bool `json:"isSupport"`
		CanManageTickets bool `json:"canManageTickets"`
	}{user, perms.IsSupport, perms.CanManageTickets}})
}

// UpdateProfileHandler PUT /api/auth/profile - updates the calling user's own
// profile. A password change requires the current one (401). A username change
// is the expensive path: it honours the admin-set toggle (403), the rename
// cooldown (429) and uniqueness (409), and records a history row.
func (h *AuthHandler) UpdateProfileHandler(w http.ResponseWriter, r *http.Request) {
	if h.d.Store == nil {
		return
	}
	username := r.Context().Value("username").(string)
	isAdmin, _ := r.Context().Value("isAdmin").(bool)

	var req UpdateRequest
	json.NewDecoder(r.Body).Decode(&req)

	user, err := h.d.Store.GetUserByUsername(username)
	if err != nil {
		httpx.SendJSONError(w, "User not found", 404)
		return
	}

	if !h.ownPasswordOK(w, user, req.OldPassword, "Invalid current password") {
		return
	}
	policy, ok := enforcedPolicy(w, h.d.Store)
	if !ok {
		return
	}

	// The address, decided BEFORE anything is written. The rename below commits
	// on its own, so a refusal found after it would report failure for a save
	// that had half happened.
	//
	// This door used to write any address straight through UpdateUser: no
	// uniqueness check, the verified badge kept, no mail. The admin door has had
	// all three for a reason its own comment gives - the address is where a
	// password reset goes - and with registration answering "account created"
	// for an address that is already taken, an account could claim a stranger's
	// address and that stranger could then never register.
	emailChanged, newEmail := false, ""
	if req.Email != nil {
		newEmail = strings.ToLower(strings.TrimSpace(*req.Email))
		if !strings.EqualFold(strings.TrimSpace(user.Email), newEmail) {
			if newEmail == "" {
				// Removing the address would lock the account out at its next
				// sign-in with nowhere to send the confirmation it then needs.
				if policy.EmailVerifyRequired && !isAdmin {
					httpx.SendJSONError(w, "An email address is required on this platform", http.StatusBadRequest)
					return
				}
			} else {
				if !validate.IsEmail(newEmail) {
					httpx.SendJSONError(w, "Invalid email address", http.StatusBadRequest)
					return
				}
				// There is no unique index on users.email; this check is the only
				// thing between two accounts and one reset mailbox. Same answer
				// the admin door gives.
				if existing, eerr := h.d.Store.GetUserByEmail(newEmail); eerr == nil && existing != nil && existing.ID != user.ID {
					httpx.SendJSONError(w, "That email address is already in use", http.StatusConflict)
					return
				}
			}
			// One address change per verification-mail window. Each change
			// mails the new address, and switching between two strangers'
			// addresses in a loop sent them mail from this domain without end.
			if !verificationResendAllowed(user.EmailVerificationSentAt, time.Now(), resendVerificationCooldown) {
				httpx.SendJSONError(w, "Please wait a minute before changing your address again", http.StatusTooManyRequests)
				return
			}
			emailChanged = true
		}
	}

	// The address and the password decide who can get back into the account:
	// a reset goes to the one, and the other is what ends every other
	// session. With 2FA on they asked for the password alone, so a taken
	// session plus a phished password locked the owner out of an account
	// protected by a second factor. Asked here, before anything is written.
	// Everything that can refuse the save without writing is decided here,
	// BEFORE the second-factor check below: a check that failed after it had
	// already spent the code (a backup code is gone, a TOTP step is claimed)
	// and, for the rename, had already committed half the save.
	renaming := req.NewUsername != nil && strings.TrimSpace(*req.NewUsername) != user.Username
	newName := ""
	if renaming {
		newName = strings.TrimSpace(*req.NewUsername)
		if newName == "" {
			httpx.SendJSONError(w, "Username cannot be empty", http.StatusBadRequest)
			return
		}
		// The rename path historically skipped the charset regex the register/
		// setup paths apply. A username is interpolated into Redis keys (e.g. the
		// beam daily-upload counter dylaris:beam:daily:<username>:<date>), so a ':'
		// or space here lets a user collide/hijack another user's key namespace.
		if !validate.IsUsername(newName) {
			httpx.SendJSONError(w, "Invalid username: 3-32 characters, must start with a letter or digit, then letters, digits, '.', '_' or '-'", http.StatusBadRequest)
			return
		}
		allow, cooldownDays, err := h.d.Store.GetUserAccountPolicy()
		if err != nil {
			httpx.SendJSONError(w, "Could not read the username policy; try again", http.StatusInternalServerError)
			return
		}
		if !allow && !isAdmin {
			httpx.SendJSONError(w, "Username changes are disabled by the admin", http.StatusForbidden)
			return
		}
		if !isAdmin && user.LastUsernameChange != nil {
			earliest := user.LastUsernameChange.Add(time.Duration(cooldownDays) * 24 * time.Hour)
			if time.Now().Before(earliest) {
				w.Header().Set("Retry-After", earliest.UTC().Format(time.RFC3339))
				httpx.SendJSONError(w, "Username cooldown active; try again on "+earliest.Format("2006-01-02"), http.StatusTooManyRequests)
				return
			}
		}
		// Case-INSENSITIVE; the unique index on LOWER(username) is the real guard.
		if taken, _ := h.d.Store.UsernameTaken(newName, user.ID); taken {
			httpx.SendJSONError(w, "Username already taken", http.StatusConflict)
			return
		}
	}
	if req.NewPassword != nil && *req.NewPassword != "" {
		// Enforce the same length policy the register + reset paths apply; this
		// self-service field previously accepted any non-empty password.
		if min := policy.PasswordMinLength; len(*req.NewPassword) < min {
			httpx.SendJSONError(w, fmt.Sprintf("Password must be at least %d characters", min), http.StatusBadRequest)
			return
		}
	}
	if req.MinecraftUsername != nil {
		if mc := strings.TrimSpace(*req.MinecraftUsername); mc != "" && !validate.IsMinecraftUsername(mc) {
			httpx.SendJSONError(w, "Invalid Minecraft username: 3-16 characters, letters, digits or _", http.StatusBadRequest)
			return
		}
	}

	// Same per-account limit as the login's code step (inside the check).
	passwordRequested := req.NewPassword != nil && *req.NewPassword != ""
	if user.Is2FAEnabled && (emailChanged || passwordRequested) {
		if strings.TrimSpace(req.TOTPCode) == "" {
			w.WriteHeader(http.StatusForbidden)
			json.NewEncoder(w).Encode(map[string]interface{}{
				"success": false, "requires2FA": true,
				"message": "Enter a code from your authenticator to change your email or password",
			})
			return
		}
		ok, verr := h.verifyTOTPOrBackup(user, req.TOTPCode)
		if verr != nil {
			codeCheckFailed(w, verr)
			return
		}
		if !ok {
			httpx.SendJSONError(w, "Invalid 2FA code", http.StatusForbidden)
			return
		}
	}
	oldEmail := user.Email

	// With verification required, a new address waits for its confirmation and
	// the current one stays in force. Decided and mailed here, before the rename
	// and the password are written: a mail that cannot go out refuses the save
	// whole, rather than after half of it. Swapped at once, the account was locked out
	// at its next sign-in by any typo, with the link on its way to a mailbox
	// nobody reads and only an admin able to help.
	pendingSet := false
	if emailChanged && newEmail != "" && policy.EmailVerifyRequired {
		token, terr := randomToken(32)
		if terr != nil {
			httpx.SendJSONError(w, "Update failed", 500)
			return
		}
		if err := h.d.Store.SetPendingEmail(user.ID, newEmail, token); err != nil {
			httpx.SendJSONError(w, "Update failed", 500)
			return
		}
		audit.LogIdentity(h.d.Store, r, "user_email_change_requested", user.ID, user.ID, nil)
		if err := sendEmailChangeConfirmation(h.d.Store, h.d.FrontendURL, newEmail, user.Username, token); err != nil {
			services.ReportOperatorError("profile-email-change", "verification mail to %s failed: %v", newEmail, err)
			// Withdrawn: a pending address nobody was told about would only read
			// as "waiting for confirmation" with nothing on its way.
			if cerr := h.d.Store.SetPendingEmail(user.ID, "", ""); cerr != nil {
				log.Printf("profile: could not withdraw the pending address of %s: %v", user.Username, cerr)
			}
			httpx.SendJSONError(w, "Your current address is unchanged: the confirmation mail to the new one could not be sent", http.StatusBadGateway)
			return
		}
		pendingSet = true
		emailChanged = false
	}

	// Username change: route through RenameUser with policy + cooldown + uniqueness guards.
	// RenameUser writes user_username_history and bumps last_username_change in one tx, so
	// we MUST NOT also write the username column in the generic UpdateUser call below.
	if renaming {
		if err := h.d.Store.RenameUser(user.ID, newName, user.ID); err != nil {
			// The pre-check above is best-effort UX; the username UNIQUE
			// constraint is the real guard against a concurrent rename race.
			if errors.Is(err, store.ErrUsernameTaken) {
				httpx.SendJSONError(w, "Username already taken", http.StatusConflict)
				return
			}
			httpx.SendJSONError(w, "Rename failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		h.d.Events.Publish(r.Context(), "users.changed", map[string]interface{}{"userId": user.ID})
		user.Username = newName
	}

	// Update Fields in Struct (non-username fields)
	passwordChanged := false
	if req.NewPassword != nil && *req.NewPassword != "" {
		hashed, herr := bcrypt.GenerateFromPassword([]byte(*req.NewPassword), bcrypt.DefaultCost)
		if herr != nil {
			httpx.SendJSONError(w, "Update failed", 500)
			return
		}
		user.Password = string(hashed)
		passwordChanged = true
	}
	if emailChanged {
		user.Email = newEmail
	}
	if req.MinecraftUsername != nil {
		user.MinecraftUsername = strings.TrimSpace(*req.MinecraftUsername)
	}

	// An address change still waiting may have been asked for by whoever knew
	// the old password; its link needs no session and would hand the account
	// back to them. Withdrawn first, as in the admin reset, so a failure is
	// retried with the password. One asked for in this very save stays.
	pendingWithdrawn := passwordChanged && !pendingSet && user.PendingEmail != ""
	if pendingWithdrawn {
		if err := h.d.Store.SetPendingEmail(user.ID, "", ""); err != nil {
			httpx.SendJSONError(w, "Failed to withdraw the pending email change; the password was not changed", 500)
			return
		}
	}

	// Each field the form owns gets its own write; the username went through
	// RenameUser above and the email goes through SetUserEmail below. This
	// used to be one whole-row save from the row read before the bcrypt check,
	// which wrote back is_admin, the 2FA state, the password and the
	// permissions as they were then: a demotion, a password reset or a 2FA
	// reset an admin made in that gap was undone, and a demoted admin looping
	// their own profile save could get is_admin back.
	if passwordChanged {
		if err := h.d.Store.UpdateUserPassword(user.ID, user.Password); err != nil {
			httpx.SendJSONError(w, "Update failed", 500)
			return
		}
	}
	if req.MinecraftUsername != nil {
		if err := h.d.Store.SetUserMinecraftUsername(user.ID, user.MinecraftUsername); err != nil {
			httpx.SendJSONError(w, "Update failed", 500)
			return
		}
	}

	// A new address is unproven, exactly as when an admin types one: the badge
	// goes, and a confirmation goes out when the policy asks for one.
	emailVerifySent := false
	if emailChanged {
		if err := h.d.Store.SetUserEmail(user.ID, newEmail); err != nil {
			httpx.SendJSONError(w, "Update failed", 500)
			return
		}
		audit.LogIdentity(h.d.Store, r, audit.AuditEventUserEmailChanged, user.ID, user.ID, nil)
		notifyAddressChanged(h.d.Store, h.d.FrontendURL, oldEmail, newEmail, user.Username)
		emailVerifySent = policy.EmailVerifyRequired && sendChangedEmailVerification(h.d.Store, h.d.FrontendURL, user.ID, newEmail, user.Username, "profile-email-change")
	}
	if passwordChanged {
		// To the address the account had BEFORE this save: when one save
		// changes both, the new address is the one that cannot be trusted
		// to tell the owner anything.
		NotifyPasswordChanged(h.d.Store, h.d.FrontendURL, oldEmail, user.Username)
	}

	// A password change invalidates every session issued against the old one -
	// including the caller's own, which they are holding right now. Hand back a
	// replacement so changing your password in settings does not read as being
	// thrown out of the panel. Everyone ELSE holding a session for this account
	// still loses it, which is the point.
	out := map[string]string{"success": "true", "message": "Profile updated!"}
	if pendingSet {
		out["message"] = "We sent a confirmation link to " + newEmail + ". Your current address stays in use until you open it."
		out["pendingEmail"] = newEmail
	} else if emailVerifySent {
		// Said here because it decides the next sign-in: with the policy on, the
		// account stays usable now and asks for the confirmation at next login.
		out["message"] = "Profile updated. We sent a link to your new address - confirm it before you next sign in."
	} else if pendingWithdrawn && !emailChanged {
		out["message"] = "Profile updated. The email change that was waiting for confirmation was cancelled; enter the address again if you still want it."
	}
	if passwordChanged {
		if !h.mayHoldSession(user) {
			out["message"] = "Password changed. Sign in again to set up two-factor authentication, which this platform requires."
		} else if fresh, terr := h.IssueToken(user.Username, user.IsAdmin, sessionKey(user)); terr == nil {
			out["token"] = fresh
			// The cookie has to be replaced too, or the caller keeps sending
			// the one their own password change just invalidated and is thrown
			// out on the next request.
			setSessionCookie(w, r, fresh, int(sessionTTL.Seconds()))
		} else {
			log.Printf("profile: could not re-issue a session after a password change for %s: %v", user.Username, terr)
		}
	} else if renaming {
		// The caller's token names the OLD username, which the next request
		// resolves to no account. A copy of the same session under the new
		// name keeps the id, so the cap and a sign-out still reach it.
		caller, _ := reqctx.SessionClaims(r).(*Claims)
		if fresh, terr := h.copyOfSession(caller, user.Username, user.IsAdmin, sessionKey(user)); terr == nil {
			out["token"] = fresh
			setSessionCookie(w, r, fresh, int(sessionTTL.Seconds()))
		} else {
			log.Printf("profile: could not re-issue a session after a rename for %s: %v", user.Username, terr)
		}
	}
	json.NewEncoder(w).Encode(out)
}

// MinecraftEulaStatusHandler GET /api/auth/minecraft-eula - whether the
// caller has accepted the Minecraft EULA. Setup asks before the first install.
func (h *AuthHandler) MinecraftEulaStatusHandler(w http.ResponseWriter, r *http.Request) {
	if h.d.Store == nil {
		httpx.SendJSONError(w, "Database not connected", http.StatusServiceUnavailable)
		return
	}
	userID, _ := r.Context().Value("userID").(string)
	accepted, err := h.d.Store.MinecraftEulaAccepted(userID)
	if err != nil {
		httpx.SendJSONError(w, "Could not read the Minecraft EULA acceptance", http.StatusInternalServerError)
		return
	}
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "accepted": accepted})
}

// UpdateMinecraftUsernameHandler PUT /api/auth/profile/minecraft - sets or
// clears (empty string) the caller's own Minecraft username. No current
// password: the name is unverified and only picks the avatar head, so it
// grants nothing the session does not already have.
func (h *AuthHandler) UpdateMinecraftUsernameHandler(w http.ResponseWriter, r *http.Request) {
	if h.d.Store == nil {
		return
	}
	username := r.Context().Value("username").(string)

	var req struct {
		MinecraftUsername *string `json:"minecraftUsername"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.MinecraftUsername == nil {
		httpx.SendJSONError(w, "minecraftUsername is required", http.StatusBadRequest)
		return
	}
	mc := strings.TrimSpace(*req.MinecraftUsername)
	if mc != "" && !validate.IsMinecraftUsername(mc) {
		httpx.SendJSONError(w, "Invalid Minecraft username: 3-16 characters, letters, digits or _", http.StatusBadRequest)
		return
	}

	user, err := h.d.Store.GetUserByUsername(username)
	if err != nil || user == nil {
		httpx.SendJSONError(w, "User not found", 404)
		return
	}
	if err := h.d.Store.SetUserMinecraftUsername(user.ID, mc); err != nil {
		httpx.SendJSONError(w, "Update failed", 500)
		return
	}
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "minecraftUsername": mc})
}

// Logout POST /api/auth/logout - drops the session cookie.
//
// There was no such endpoint before, and there did not need to be: the session
// lived in localStorage, so signing out was the panel deleting its own copy.
// An HttpOnly cookie is the point and it is also the reason - the panel cannot
// delete what it cannot read, so the server has to be asked.
//
// Unauthenticated on purpose. It only ever CLEARS, so the worst a stranger can
// do by calling it is sign themselves out; requiring a valid session would mean
// an expired or corrupted one could never be cleared, which is exactly the state
// somebody trying to log out is most likely in.
//
// The session named by the cookie is ended server-side (revokeSession), and
// with it every copy that shares its id, Beam's bearer included.
func (h *AuthHandler) Logout(w http.ResponseWriter, r *http.Request) {
	// The session itself ends too, not only this browser's cookie: with a
	// 30-day sliding session a copy of the cookie would otherwise outlive the
	// sign-out by a month. Only a validly signed token is listed, so nobody can
	// fill the list by posting garbage here.
	// Same-origin only for the server-side half: a page on another site may
	// still clear the cookie, as before, but not end the session.
	if tok := sessionTokenFromCookie(r); tok != "" && requireSameOriginForCookieAuth(r, h.d.FrontendURL) {
		claims := &Claims{}
		if t, err := jwt.ParseWithClaims(tok, claims, func(*jwt.Token) (interface{}, error) {
			return h.jwtKey, nil
		}, jwt.WithValidMethods([]string{"HS256"})); err == nil && t.Valid && claims.Purpose == "" {
			withSessionID(claims, tok)
			if err := revokeSession(r.Context(), h.d.Store, h.d.Redis, claims); err != nil {
				log.Printf("auth: could not end the session of %s on sign-out: %v", claims.Username, err)
			}
		}
	}
	clearSessionCookie(w, r)
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true})
}

// LogoutEverywhere POST /api/auth/logout-everywhere - ends every session of
// the account, on every device, and hands the caller a fresh one.
//
// Logout above can only clear the cookie it is sent; a session copied
// elsewhere lived out its 24 hours. This bumps the account's session epoch,
// which every session is bound to (sessionKey), so all of them stop at their
// next request. Beam access is re-stamped the same way the other
// account-security changes do it.
func (h *AuthHandler) LogoutEverywhere(w http.ResponseWriter, r *http.Request) {
	username, _ := r.Context().Value("username").(string)
	if username == "" || h.d.Store == nil {
		httpx.SendJSONError(w, "Unauthenticated", http.StatusUnauthorized)
		return
	}
	user, err := h.d.Store.GetUserByUsername(username)
	if err != nil || user == nil {
		httpx.SendJSONError(w, "Account no longer exists", http.StatusUnauthorized)
		return
	}
	if err := endAllSessions(h.d.Store, user); err != nil {
		log.Printf("auth: could not end the sessions of %s: %v", user.Username, err)
		httpx.SendJSONError(w, "Could not end your other sessions", http.StatusInternalServerError)
		return
	}
	audit.LogIdentity(h.d.Store, r, audit.AuditEventSessionsRevoked, user.ID, user.ID, nil)
	h.reissueOwnSession(w, r, user)
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true})
}

// endAllSessions bumps the account's session epoch and updates user to match,
// so a session issued from it afterwards is a valid one.
//
// Panel sessions only. Beam access is stamped per SERVER, so stamping it here
// would end every member's Beam session on every server this account can
// reach - for a self-service button, a way to disconnect other people. Beam
// tickets are short-lived and the Beam app's own session token is a panel
// session, which this does end.
func endAllSessions(st store.Store, user *models.User) error {
	epoch, err := st.BumpSessionEpoch(user.ID)
	if err != nil {
		return err
	}
	user.SessionEpoch = epoch
	return nil
}

// endSessionsAfter is endAllSessions for a change that has already been
// written: failing the request now would report a change that happened as one
// that did not, and leave whatever follows it undone. The failure is logged.
func endSessionsAfter(st store.Store, user *models.User, what string) {
	if err := endAllSessions(st, user); err != nil {
		log.Printf("auth: %s for %s, but its sessions could not be ended: %v", what, user.Username, err)
	}
}

// reissueOwnSession replaces the caller's session cookie after their own
// change ended every session, theirs included - the same courtesy a password
// change in settings gives. A failure is logged, not answered: the change
// itself has happened, and signing in again recovers.
func (h *AuthHandler) reissueOwnSession(w http.ResponseWriter, r *http.Request, user *models.User) {
	if !h.mayHoldSession(user) {
		return
	}
	fresh, err := h.IssueToken(user.Username, user.IsAdmin, sessionKey(user))
	if err != nil {
		log.Printf("auth: could not re-issue a session for %s: %v", user.Username, err)
		return
	}
	setSessionCookie(w, r, fresh, int(sessionTTL.Seconds()))
}

// mayHoldSession reports whether the login would give this account a session
// as it stands now, for the handlers that replace the caller's. The 2FA policy
// is enforced at login only, so a session handed out past it lasted up to 90
// days without a second factor. Without one the caller signs in again and is
// taken through the enrolment there.
func (h *AuthHandler) mayHoldSession(user *models.User) bool {
	if user.Is2FAEnabled {
		return true
	}
	policy, err := services.LoadAuthPolicy(h.d.Store)
	if err != nil {
		log.Printf("auth: no new session for %s, the policy could not be read: %v", user.Username, err)
		return false
	}
	return !policy.Requires2FA(user.IsAdmin)
}

// enforcedPolicy loads the policy for a handler that enforces it, answering
// 503 when it could not be read rather than deciding with the defaults.
func enforcedPolicy(w http.ResponseWriter, st store.Store) (services.AuthPolicy, bool) {
	policy, err := services.LoadAuthPolicy(st)
	if err != nil {
		log.Printf("auth: refusing, the auth policy could not be read: %v", err)
		httpx.SendJSONError(w, "The sign-in settings could not be read. Try again in a moment.", http.StatusServiceUnavailable)
		return policy, false
	}
	return policy, true
}

// SessionToken POST /api/auth/session-token - hands the caller a bearer copy of
// their own session, and ONLY inside the Beam desktop client.
//
// This exists because one consumer genuinely cannot use the cookie. Beam runs
// the panel in a webview and its NATIVE side calls Core directly, with no cookie
// jar and no browser; it needs a real bearer and it needs a long-lived one,
// because the app stays open.
//
// It is also, read plainly, a way to turn an HttpOnly cookie back into a
// readable token - which is the one thing HttpOnly is for. An XSS on the panel
// can already ACT with the cookie; what it cannot do is take the credential
// away and use it elsewhere, later, from another machine. An unrestricted
// endpoint here would hand that back.
//
// So it is restricted to the origin that has the problem. A page in a normal
// browser cannot claim to be the Beam webview: the browser sets Origin itself.
// Everyone else keeps a session they can use and cannot copy.
//
// The Origin alone, not the Host as well: Beam rewrites the Host to the real
// panel's on the way out (beam/app/proxy.go), so a Host check refused the one
// caller this exists for, every time. A non-browser caller can forge the Origin,
// but one holding the cookie already holds the session it would be copying.
//
// No new token type and no new lifetime: it re-issues the ordinary session for
// the authenticated user, so every rule that ends a session early - the password
// fingerprint, the deleted account, the row-derived authorization - applies to
// it unchanged.
func (h *AuthHandler) SessionToken(w http.ResponseWriter, r *http.Request) {
	if !isWailsWebviewOrigin(strings.TrimSpace(r.Header.Get("Origin"))) {
		// Deliberately not "forbidden for you": the endpoint should read as
		// absent from anywhere it does not apply, so nothing invites a caller
		// to go looking for a way in.
		httpx.SendJSONError(w, "Not found", http.StatusNotFound)
		return
	}
	username, _ := r.Context().Value("username").(string)
	if username == "" || h.d.Store == nil {
		httpx.SendJSONError(w, "Unauthenticated", http.StatusUnauthorized)
		return
	}
	user, err := h.d.Store.GetUserByUsername(username)
	if err != nil || user == nil {
		httpx.SendJSONError(w, "Account no longer exists", http.StatusUnauthorized)
		return
	}
	// A copy of THIS session, not a new one: signing out in the webview then
	// ends the bearer too, and it cannot be renewed past the 90-day cap.
	caller, _ := reqctx.SessionClaims(r).(*Claims)
	token, err := h.copyOfSession(caller, user.Username, user.IsAdmin, sessionKey(user))
	if err != nil {
		httpx.SendJSONError(w, "Failed to issue token", http.StatusInternalServerError)
		return
	}
	// Never cached, never referred onward: this response body IS a credential.
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "token": token})
}

// StatusHandler GET /api/status - liveness for the login page. needsSetup is
// always false and the panel ignores it; the first-run wizard is gated by
// /api/setup instead.
func (h *AuthHandler) StatusHandler(w http.ResponseWriter, r *http.Request) {
	// Setup is removed. If the API is reachable, the system is "Ready".
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":    true,
		"needsSetup": false, // Always false, frontend ignores setup
		"message":    "Ready",
	})
}
