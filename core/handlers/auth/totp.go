package auth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"dylaris-core/handlers/access"
	"dylaris-core/handlers/audit"
	"dylaris-core/handlers/httpx"
	"dylaris-core/handlers/reauth"
	"dylaris-core/handlers/reqctx"
	"dylaris-core/models"
	"dylaris-core/services"
	"dylaris-core/services/beamaccess"

	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/bcrypt"
)

// totpIssuer appears in the user's Authenticator app entry.
const totpIssuer = "Dylaris"

const (
	// totpReplayTTL is how long a spent step is remembered. It only has to
	// outlive the window in which the code is still acceptable, which is the
	// skew on both sides of the step; the rest is margin.
	totpReplayTTL = 3 * reauth.TOTPStepSeconds * time.Second
)

// claimTOTPStep takes one time step for one account and reports whether it was
// still free. A step yields exactly one code, so claiming the step spends the
// code.
//
// A time-based one-time password is one-time or it is not a one-time password.
// This check did not exist: measured on production, the same six digits logged
// the same account in repeatedly, and the neighbouring steps worked too, so a
// code seen once was good for roughly 90 seconds and for as many sessions as
// the holder wanted. The backup codes two branches down have always been
// destructive on use, and RFC 6238 asks for the same of these - the password is
// still required either way, which is exactly why the second factor has to be
// the part that cannot be replayed.
//
// A legitimate user who needs a code twice inside one step waits for the next
// one, which their authenticator already shows.
//
// FAILS OPEN when Redis cannot answer, and logs it. Redis being down means Core
// is degraded in ways this is the least of; refusing every second factor would
// lock out every account including the operator's, to stop a replay that needs
// the password as well.
func claimTOTPStep(d Deps, userID string, step int64) bool {
	if d.Redis == nil {
		return true
	}
	key := fmt.Sprintf("dylaris:totp:used:%s:%d", userID, step)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	free, err := d.Redis.SetNX(ctx, key, "1", totpReplayTTL).Result()
	if err != nil {
		log.Printf("totp: could not claim the one-time step for user %s, accepting the code without replay protection: %v", userID, err)
		return true
	}
	return free
}

// The second factor at login is limited per ACCOUNT, not only per address.
// The per-IP limiter alone let anyone holding the password guess codes from as
// many addresses as they had - three codes are valid at any moment, so a few
// hundred thousand guesses find one - and nothing noticed. Reaching this needs
// the password first, so a stranger cannot use it to lock the owner out.
const (
	wrongCodeLimit  = 10
	wrongCodeWindow = 15 * time.Minute
)

func wrongCodeKey(userID string) string { return "auth:2fa_wrong:" + userID }

// Re-authentication's password check is limited per account the same way. It
// guards the actions that make a borrowed session durable, and the session it
// is asked over is exactly what such an attacker already holds.
const wrongPasswordReauthLimit = 10

func wrongPasswordReauthKey(userID string) string { return "auth:reauth_pw_wrong:" + userID }

// ownPasswordOK checks the caller's own password for the handlers that do not
// go through reauth.RequireReauth, on the same per-account count: a password
// guessed here is the one that opens everything behind that check. It writes
// the refusal. 403, not 401: the panel reads a 401 as an expired session and
// signs the user out instead of showing it.
func (h *AuthHandler) ownPasswordOK(w http.ResponseWriter, user *models.User, password, wrong string) bool {
	limit := ReauthCodeVerifier(h.d)
	if !limit.ReservePassword(user.ID) {
		httpx.SendJSONError(w, "Too many wrong passwords. Try again in 15 minutes.", http.StatusTooManyRequests)
		return false
	}
	if bcrypt.CompareHashAndPassword([]byte(user.Password), []byte(password)) != nil {
		httpx.SendJSONError(w, wrong, http.StatusForbidden)
		return false
	}
	limit.ClearPassword(user.ID)
	return true
}

// codeCheckFailed answers a code check that could not be made.
func codeCheckFailed(w http.ResponseWriter, err error) {
	if errors.Is(err, reauth.ErrTooManyCodes) {
		httpx.SendJSONError(w, "Too many wrong codes. Try again in 15 minutes.", http.StatusTooManyRequests)
		return
	}
	httpx.SendJSONError(w, "Verification failed", http.StatusInternalServerError)
}

// reserveCodeAttempt counts an attempt BEFORE the code is checked and reports
// whether it is within the limit. Reserving first is what makes it a limit:
// read-then-count let a burst of parallel logins all read the old count. A
// right code clears the count (clearCodeAttempts), so only misses add up.
//
// Fails open without Redis, like the TOTP replay check: the per-IP limiter
// still stands, and refusing every login would be worse.
func reserveCodeAttempt(ctx context.Context, d Deps, userID string) bool {
	return reserveAttempt(ctx, d, wrongCodeKey(userID), wrongCodeLimit, wrongCodeWindow)
}

// reserveAttempt is the counter behind reserveCodeAttempt, for any per-account
// secret check that must not be guessable from many addresses.
func reserveAttempt(ctx context.Context, d Deps, key string, limit int64, window time.Duration) bool {
	if d.Redis == nil {
		return true
	}
	n, err := d.Redis.Incr(ctx, key).Result()
	if err != nil {
		log.Printf("auth: could not count an attempt on %s: %v", key, err)
		return true
	}
	// The window starts at the first attempt and is not extended by later
	// ones. Checked by TTL rather than n == 1, so a key whose expiry was lost
	// gets one instead of locking the account for good.
	if ttl, terr := d.Redis.TTL(ctx, key).Result(); terr == nil && ttl < 0 {
		d.Redis.Expire(ctx, key, window)
	}
	return n <= limit
}

func clearCodeAttempts(ctx context.Context, d Deps, userID string) {
	if d.Redis != nil {
		d.Redis.Del(ctx, wrongCodeKey(userID))
	}
}

// backupCodeCount is the number of single-use codes generated when 2FA is set up.
const backupCodeCount = 10

// newBackupCodes makes a set of single-use codes (16 hex chars, ~64 bits each)
// and their bcrypt hashes as the JSON the column stores. Cost 10 is light enough
// for ten hashes per request and enough for codes of that entropy.
func newBackupCodes() (plain []string, hashedJSON string, err error) {
	plain = make([]string, backupCodeCount)
	hashed := make([]string, backupCodeCount)
	for i := range plain {
		b := make([]byte, 8)
		if _, err := rand.Read(b); err != nil {
			return nil, "", err
		}
		plain[i] = hex.EncodeToString(b)
		h, err := bcrypt.GenerateFromPassword([]byte(plain[i]), 10)
		if err != nil {
			return nil, "", err
		}
		hashed[i] = string(h)
	}
	j, err := json.Marshal(hashed)
	return plain, string(j), err
}

// SetupTOTPRequest is the empty body of /auth/2fa/setup — auth is via JWT.
type SetupTOTPResponse struct {
	Success bool   `json:"success"`
	Secret  string `json:"secret"`     // base32, raw — the user types/scans this
	OTPAuth string `json:"otpAuthURL"` // otpauth://... — frontend renders as QR
	Issuer  string `json:"issuer"`
	Account string `json:"account"`
}

// SetupTOTPHandler — POST /api/auth/2fa/setup
// Generates a fresh TOTP secret + otpauth URI for the authenticated user.
// The secret is NOT yet persisted — frontend must call /verify with a code
// derived from the same secret to confirm possession.
func (h *AuthHandler) SetupTOTPHandler(w http.ResponseWriter, r *http.Request) {
	if h.d.Store == nil {
		httpx.SendJSONError(w, "Database not connected", http.StatusServiceUnavailable)
		return
	}
	username, _ := r.Context().Value("username").(string)
	user, err := h.d.Store.GetUserByUsername(username)
	if err != nil {
		httpx.SendJSONError(w, "User not found", http.StatusNotFound)
		return
	}

	key, err := totp.Generate(totp.GenerateOpts{
		Issuer:      totpIssuer,
		AccountName: user.Username,
	})
	if err != nil {
		httpx.SendJSONError(w, "Failed to generate secret", http.StatusInternalServerError)
		return
	}

	json.NewEncoder(w).Encode(SetupTOTPResponse{
		Success: true,
		Secret:  key.Secret(),
		OTPAuth: key.URL(),
		Issuer:  totpIssuer,
		Account: user.Username,
	})
}

type VerifyTOTPRequest struct {
	Secret string `json:"secret"`
	Code   string `json:"code"`
	// Password re-authenticates the account holder before 2FA is switched on.
	// Disable and RegenerateBackupCodes have always asked for it; enrolment did
	// not, which was the wrong way round - see VerifyTOTPHandler.
	Password string `json:"password"`
}

type VerifyTOTPResponse struct {
	Success     bool     `json:"success"`
	BackupCodes []string `json:"backupCodes"` // shown ONCE, never returned again
	Message     string   `json:"message,omitempty"`
}

// VerifyTOTPHandler — POST /api/auth/2fa/verify
// Validates the user's 6-digit code against the freshly-generated secret.
// On success: persists secret, generates + hashes backup codes, enables 2FA.
// Backup codes are returned in cleartext exactly once — never retrievable later.
func (h *AuthHandler) VerifyTOTPHandler(w http.ResponseWriter, r *http.Request) {
	if h.d.Store == nil {
		httpx.SendJSONError(w, "Database not connected", http.StatusServiceUnavailable)
		return
	}
	username, _ := r.Context().Value("username").(string)
	user, err := h.d.Store.GetUserByUsername(username)
	if err != nil {
		httpx.SendJSONError(w, "User not found", http.StatusNotFound)
		return
	}

	var req VerifyTOTPRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.SendJSONError(w, "Invalid JSON", http.StatusBadRequest)
		return
	}
	req.Code = strings.TrimSpace(req.Code)
	req.Secret = strings.TrimSpace(req.Secret)

	if req.Secret == "" || req.Code == "" {
		httpx.SendJSONError(w, "Secret and code required", http.StatusBadRequest)
		return
	}
	// Enrolment while 2FA is on replaced the authenticator and the backup codes
	// on the password alone - the one step that decides who owns the second
	// factor was the one that did not ask for it. Switching authenticators
	// goes through disable, which asks for a current code.
	if user.Is2FAEnabled {
		httpx.SendJSONError(w, "Two-factor authentication is already on. Turn it off first to switch authenticators.", http.StatusConflict)
		return
	}

	// Re-authenticate before enabling. Without this, a session token alone was
	// enough to enrol 2FA: the caller supplies the secret, so a stolen or
	// borrowed session could bind the ATTACKER's authenticator to the account,
	// collect the one-time backup codes, and lock the real owner out - turning a
	// temporary session compromise into durable account takeover, using the
	// security feature as the lock.
	//
	// The sibling operations already worked this way (DisableTOTPHandler,
	// RegenerateBackupCodesHandler both compare the password first); enrolment
	// was the one that did not, which is backwards - it is the step that decides
	// who owns the second factor from then on.
	// Exception: a 2fa_setup token. AuthMiddleware only ever sees one because
	// the login handler minted it moments earlier for THIS user after checking
	// the password, it expires in 15 minutes and it reaches only three paths. The
	// password is already proven for its bearer, and asking again would block the
	// forced-enrolment flow behind a prompt the user just answered.
	if reqctx.TokenPurpose(r) != "2fa_setup" {
		if !h.ownPasswordOK(w, user, req.Password, "Invalid password") {
			return
		}
	}

	if _, ok := reauth.MatchTOTPStep(req.Code, req.Secret, time.Now()); !ok {
		// Say WHY in the log. "Invalid code" alone left clock skew and a stale
		// authenticator entry indistinguishable, and both are common enough that
		// diagnosing them meant guessing. The response stays generic; only the
		// operator's log gets the detail, and it never contains the secret or the
		// code.
		log.Printf("2fa setup: rejected code for user %s: %s", user.Username, diagnoseRejectedTOTP(req.Secret, req.Code, time.Now()))
		httpx.SendJSONError(w, "Invalid code", http.StatusForbidden)
		return
	}

	plainCodes, hashedJSON, err := newBackupCodes()
	if err != nil {
		httpx.SendJSONError(w, "Failed to generate backup codes", http.StatusInternalServerError)
		return
	}

	if err := h.d.Store.SetUserTOTP(user.ID, req.Secret, hashedJSON, true); err != nil {
		httpx.SendJSONError(w, "Failed to enable 2FA", http.StatusInternalServerError)
		return
	}

	audit.LogIdentity(h.d.Store, r, audit.AuditEvent2FASetupCompleted, user.ID, user.ID, map[string]interface{}{
		"backup_codes_generated": backupCodeCount,
	})
	// A session that predates the second factor was never asked for it. End
	// them all; the caller keeps working on a fresh one. A setup token has no
	// session to replace - the forced-enrolment page signs in afterwards.
	user.Is2FAEnabled = true
	endSessionsAfter(h.d.Store, user, "2FA turned on")
	if reqctx.TokenPurpose(r) != "2fa_setup" {
		h.reissueOwnSession(w, r, user)
	}

	w.Header().Set("Cache-Control", "no-store") // the backup codes, shown once
	json.NewEncoder(w).Encode(VerifyTOTPResponse{
		Success:     true,
		BackupCodes: plainCodes,
	})
}

// RegenerateBackupCodesHandler — POST /api/auth/2fa/regenerate-backup-codes
// Issues a fresh set of 10 backup codes for a user who has 2FA already enabled.
// Same defence-in-depth as DisableTOTP: requires current password + a valid
// TOTP/backup code. Returns the new codes in cleartext exactly once.
func (h *AuthHandler) RegenerateBackupCodesHandler(w http.ResponseWriter, r *http.Request) {
	if h.d.Store == nil {
		httpx.SendJSONError(w, "Database not connected", http.StatusServiceUnavailable)
		return
	}
	username, _ := r.Context().Value("username").(string)
	user, err := h.d.Store.GetUserByUsername(username)
	if err != nil {
		httpx.SendJSONError(w, "User not found", http.StatusNotFound)
		return
	}
	if !user.Is2FAEnabled {
		httpx.SendJSONError(w, "2FA is not enabled — set it up first", http.StatusBadRequest)
		return
	}

	var req DisableTOTPRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.SendJSONError(w, "Invalid JSON", http.StatusBadRequest)
		return
	}
	if !h.ownPasswordOK(w, user, req.Password, "Invalid password") {
		return
	}
	ok, err := h.verifyTOTPOrBackup(user, req.Code)
	if err != nil {
		codeCheckFailed(w, err)
		return
	}
	if !ok {
		httpx.SendJSONError(w, "Invalid code", http.StatusForbidden)
		return
	}

	plainCodes, hashedJSON, err := newBackupCodes()
	if err != nil {
		httpx.SendJSONError(w, "Failed to generate backup codes", http.StatusInternalServerError)
		return
	}
	if err := h.d.Store.SetUserTOTPBackupCodes(user.ID, hashedJSON); err != nil {
		httpx.SendJSONError(w, "Failed to persist new codes", http.StatusInternalServerError)
		return
	}

	audit.LogIdentity(h.d.Store, r, audit.AuditEvent2FABackupRegenerated, user.ID, user.ID, map[string]interface{}{
		"count": backupCodeCount,
	})

	w.Header().Set("Cache-Control", "no-store") // the backup codes, shown once
	json.NewEncoder(w).Encode(VerifyTOTPResponse{
		Success:     true,
		BackupCodes: plainCodes,
	})
}

// Get2FAStatusHandler — GET /api/auth/2fa/status
// Returns whether 2FA is enabled and the count of unconsumed backup codes.
// Never returns the codes themselves — only the count, so users can tell
// when they're running low (single-digit) and regenerate proactively.
func (h *AuthHandler) Get2FAStatusHandler(w http.ResponseWriter, r *http.Request) {
	if h.d.Store == nil {
		httpx.SendJSONError(w, "Database not connected", http.StatusServiceUnavailable)
		return
	}
	username, _ := r.Context().Value("username").(string)
	user, err := h.d.Store.GetUserByUsername(username)
	if err != nil {
		httpx.SendJSONError(w, "User not found", http.StatusNotFound)
		return
	}

	remaining := 0
	if user.TOTPBackupCodes != "" && user.TOTPBackupCodes != "[]" {
		var hashed []string
		if err := json.Unmarshal([]byte(user.TOTPBackupCodes), &hashed); err == nil {
			remaining = len(hashed)
		}
	}

	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":              true,
		"enabled":              user.Is2FAEnabled,
		"remainingBackupCodes": remaining,
	})
}

type DisableTOTPRequest struct {
	Password string `json:"password"`
	Code     string `json:"code"` // current TOTP or backup code (defence in depth)
}

// DisableTOTPHandler — POST /api/auth/2fa/disable
// User-initiated 2FA disable. Requires both the current password and a valid
// TOTP/backup code to mitigate session-hijack risk.
func (h *AuthHandler) DisableTOTPHandler(w http.ResponseWriter, r *http.Request) {
	if h.d.Store == nil {
		httpx.SendJSONError(w, "Database not connected", http.StatusServiceUnavailable)
		return
	}
	username, _ := r.Context().Value("username").(string)
	user, err := h.d.Store.GetUserByUsername(username)
	if err != nil {
		httpx.SendJSONError(w, "User not found", http.StatusNotFound)
		return
	}
	if !user.Is2FAEnabled {
		httpx.SendJSONError(w, "2FA is not enabled", http.StatusBadRequest)
		return
	}

	var req DisableTOTPRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.SendJSONError(w, "Invalid JSON", http.StatusBadRequest)
		return
	}
	if !h.ownPasswordOK(w, user, req.Password, "Invalid password") {
		return
	}
	ok, err := h.verifyTOTPOrBackup(user, req.Code)
	if err != nil {
		codeCheckFailed(w, err)
		return
	}
	if !ok {
		httpx.SendJSONError(w, "Invalid code", http.StatusForbidden)
		return
	}

	if err := h.d.Store.DisableUserTOTP(user.ID); err != nil {
		httpx.SendJSONError(w, "Failed to disable 2FA", http.StatusInternalServerError)
		return
	}

	audit.LogIdentity(h.d.Store, r, audit.AuditEvent2FADisabled, user.ID, user.ID, nil)
	// Same as enabling: a change to the second factor ends every session of
	// the account; the caller gets a fresh one, unless the policy wants 2FA.
	user.Is2FAEnabled = false
	endSessionsAfter(h.d.Store, user, "2FA turned off")
	h.reissueOwnSession(w, r, user)

	json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

// AdminResetTOTPHandler — DELETE /api/users/{id}/2fa  (admin-only)
// Wipes a user's 2FA without their password — for the case when the user
// has lost both their authenticator AND their backup codes. After this
// the user logs in with just their password and can re-enable 2FA.
func (h *AuthHandler) AdminResetTOTPHandler(w http.ResponseWriter, r *http.Request) {
	if h.d.Store == nil {
		httpx.SendJSONError(w, "Database not connected", http.StatusServiceUnavailable)
		return
	}
	id, ok := httpx.ParseUserID(w, r)
	if !ok {
		return
	}
	target, terr := h.d.Store.GetUserByID(id)
	if terr != nil || target == nil {
		httpx.SendJSONError(w, "User not found", http.StatusNotFound)
		return
	}
	if !access.MayManageAccount(h.d.Store, h.d.Authz, r, target) {
		httpx.SendJSONError(w, "You cannot reset 2FA on an account with more rights than yours", http.StatusForbidden)
		return
	}
	// Taking somebody's second factor away leaves their password as the whole
	// credential, and the administrator's own session is not proof that the
	// administrator asked for it. A DELETE carrying a body is unusual and
	// deliberate: the alternative was a second method for the same action.
	var req reauth.AdminReauthRequest
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req) // an absent body fails the check below, with its own message
	}
	if !reauth.RequireAdminReauth(w, r, h.d.Store, ReauthCodeVerifier(h.d), req) {
		return
	}
	if err := h.d.Store.DisableUserTOTP(id); err != nil {
		httpx.SendJSONError(w, "Reset failed", http.StatusInternalServerError)
		return
	}

	actorID, _ := r.Context().Value("userID").(string)
	// A second factor is reset because the account is not in its owner's
	// hands; the API keys are a way in that needs neither factor.
	// The sessions go too: a 2FA reset is asked for because someone else may
	// be holding the account, and their session would otherwise outlive it.
	endSessionsAfter(h.d.Store, target, "2FA reset by an operator")
	revoked := services.RevokeAllAPIKeys(h.d.Store, id, "admin 2FA reset")
	beamaccess.StampForUser(r.Context(), h.d.Store, h.d.Redis, id)
	sshRevoked := services.RevokeAllSSHKeys(h.d.Store, id, "admin 2FA reset")
	audit.LogIdentity(h.d.Store, r, audit.AuditEvent2FAAdminReset, actorID, id, map[string]interface{}{"api_keys_revoked": revoked, "ssh_keys_removed": sshRevoked})

	json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

// verifyTOTPOrBackup checks `code` against the user's TOTP secret first
// (most common path for normal logins), then falls back to matching against
// any unconsumed backup code. A successful backup-code match is destructive:
// the matched code is removed and the updated list is persisted, ensuring
// it can't be reused.
func (h *AuthHandler) verifyTOTPOrBackup(user *models.User, code string) (bool, error) {
	return verifyTOTPOrBackupFor(h.d, user, code)
}

// verifyTOTPOrBackupFor is the same check without an AuthHandler, so the
// re-authentication helper can reach it from handlers that have only the
// AppState. Splitting it was the alternative to plumbing an AuthHandler into
// two more structs for one call each.
func verifyTOTPOrBackupFor(d Deps, user *models.User, code string) (bool, error) {
	return verifyTOTPOrBackupWith(d, user, code, true)
}

// ReauthCodeVerifier is the second-factor check re-authentication runs:
// verifyTOTPOrBackupWith without spending the step (see there for why). It
// lives here because the check needs the replay and wrong-code limits, the
// backup-code store and the identity audit, none of which belong to the
// reauth package.
func ReauthCodeVerifier(d Deps) reauth.CodeVerifier {
	return reauth.CodeVerifier{
		Code: func(user *models.User, code string) (bool, error) {
			return verifyTOTPOrBackupWith(d, user, code, false)
		},
		ReservePassword: func(userID string) bool {
			return reserveAttempt(context.Background(), d, wrongPasswordReauthKey(userID), wrongPasswordReauthLimit, wrongCodeWindow)
		},
		ClearPassword: func(userID string) {
			if d.Redis != nil {
				d.Redis.Del(context.Background(), wrongPasswordReauthKey(userID))
			}
		},
	}
}

// verifyTOTPOrBackupWith is the same check with the one-time claim as a
// choice. claimStep=false verifies a TOTP code without spending its step; a
// backup code is still consumed either way, since that is the code itself
// being used up rather than a window.
//
// Only re-authentication passes false, and the reason is the attack each path
// faces. At LOGIN a code plus a phished password is the whole credential, so a
// replay is the attack and the step has to be spent. At re-authentication the
// caller has already proved the password over a session they already hold -
// somebody able to replay a code there could simply sign in. What false buys
// is that one prompt can cover the two writes a single save makes: the panel's
// "role and permissions" button calls two endpoints, and the second would
// otherwise be refused as a replay of the code the operator had just typed.
func verifyTOTPOrBackupWith(d Deps, user *models.User, code string, claimStep bool) (ok bool, err error) {
	code = strings.TrimSpace(code)
	if code == "" || user == nil {
		return false, nil
	}
	// Every code check counts against the account, here where they all pass:
	// limiting only the login left 2FA disable, backup-code regeneration and
	// re-authentication open to unlimited guessing from many addresses - and
	// turning 2FA off is the step before changing the address without a code.
	// Reserved BEFORE the check, so a right code past the limit is not spent.
	if !reserveCodeAttempt(context.Background(), d, user.ID) {
		return false, reauth.ErrTooManyCodes
	}
	defer func() {
		if ok {
			clearCodeAttempts(context.Background(), d, user.ID)
		}
	}()

	// 1) TOTP — fast path for the regular case, and single-use like the backup
	// codes below.
	if user.TOTPSecret != "" {
		if step, ok := reauth.MatchTOTPStep(code, user.TOTPSecret, time.Now()); ok {
			if !claimStep || claimTOTPStep(d, user.ID, step) {
				return true, nil
			}
			// A code that was already spent is simply not a valid code. Falling
			// through to the backup branch costs one bcrypt per stored code and
			// cannot match, so refuse here.
			return false, nil
		}
	}

	// 2) Backup codes — bcrypt-compare each, drop the matched one on success
	if user.TOTPBackupCodes == "" || user.TOTPBackupCodes == "[]" {
		return false, nil
	}
	var hashed []string
	if err := json.Unmarshal([]byte(user.TOTPBackupCodes), &hashed); err != nil {
		return false, err
	}
	for i, hashedCode := range hashed {
		if bcrypt.CompareHashAndPassword([]byte(hashedCode), []byte(code)) == nil {
			// Match — drop this code and persist the new list so it
			// can't be reused.
			remaining := append(hashed[:i], hashed[i+1:]...)
			out, _ := json.Marshal(remaining)
			// Spent only if the list is still the one read above: the
			// write used to replace the whole row, so two logins could spend
			// one code, a code spent concurrently came back, and a 2FA reset
			// racing a login was undone.
			spent, err := d.Store.ConsumeTOTPBackupCode(user.ID, user.TOTPBackupCodes, string(out))
			if err != nil {
				return false, err
			}
			if !spent {
				return false, nil
			}
			// Audit the consumption so admins can spot recovery-code abuse
			// — multiple consumptions on one account, or from unfamiliar IPs,
			// are a strong signal that codes leaked. The handler caller
			// owns the request so we can't grab it here; we log via the
			// nil-request path which still captures actor/target IDs.
			audit.LogIdentity(d.Store, nil, audit.AuditEvent2FABackupCodeConsumed, user.ID, user.ID, map[string]interface{}{
				"remaining": len(remaining),
			})
			return true, nil
		}
	}
	return false, nil
}
