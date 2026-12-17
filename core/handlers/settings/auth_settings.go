package settings

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"unicode"

	"dylaris-core/handlers/httpx"
	"dylaris-core/mailer"
	"dylaris-core/services"
	"dylaris-core/store"
)

type AuthSettingsHandler struct {
	d Deps
}

func NewAuthSettingsHandler(d Deps) *AuthSettingsHandler {
	return &AuthSettingsHandler{d: d}
}

// GetAuthPolicy GET /api/admin/settings/auth - PANEL settings.read (RequireCap at the route).
func (h *AuthSettingsHandler) GetAuthPolicy(w http.ResponseWriter, r *http.Request) {
	// An unreadable policy shown as the defaults would be written back as the
	// policy by the next save.
	policy, err := services.LoadAuthPolicy(h.d.Store)
	if err != nil {
		log.Printf("auth-settings: %v", err)
		httpx.SendJSONError(w, "Could not read the authentication settings. Try again in a moment.", http.StatusServiceUnavailable)
		return
	}
	out := map[string]interface{}{
		"success": true,
		"policy":  policy,
	}
	// Whether mail can be sent AT ALL, answered by loading the transport the
	// real senders load rather than by inspecting settings keys. A second
	// "is it configured" rule beside the one that actually sends is how the two
	// drift, and the whole point here is that the screen must not be able to
	// disagree with reality.
	//
	// Every switch above it is a promise that a message will arrive:
	// emailVerifyRequired refuses a login until one does, the reset link IS the
	// message, and the inactive-account sweep warns before it deletes. With no
	// transport the first of those locks every new account out at the moment it
	// is switched on, and nothing anywhere says why - the reset endpoint answers
	// success either way, deliberately, so that an attacker cannot enumerate
	// accounts with it. That anti-enumeration is right and it is also why the
	// operator is the one who needs telling.
	//
	// Purpose "auth", because that is what the reset and verification senders
	// pass; a deployment may configure ticket mail and nothing else.
	if h.d.Store != nil {
		_, mailErr := mailer.Load(h.d.Store, "auth")
		out["mailConfigured"] = mailErr == nil
	}
	// How many accounts "Require during password reset" does not actually
	// cover. That toggle skips any user with no questions stored - deliberately,
	// so it cannot lock out accounts that predate it - and the screen says so.
	// What it could not say is the scale, which the moment it is switched on is
	// EVERY existing account. Measured on the testbed: with the policy on, an
	// account with none on file reset with no answers at all, and the
	// validate-token call did not even mention that answers were required.
	//
	// Best-effort: a count that cannot be read is not a reason to fail the
	// settings screen, it just means the hint is omitted.
	if h.d.Store != nil {
		if missing, total, err := h.d.Store.CountUsersMissingSecurityQuestions(); err == nil {
			out["accountsMissingSecurityQuestions"] = missing
			out["accountsTotal"] = total
		} else {
			log.Printf("auth-settings: could not count accounts without security questions: %v", err)
		}
	}
	json.NewEncoder(w).Encode(out)
}

// SaveAuthPolicy PUT /api/admin/settings/auth - PANEL settings.write (RequireCap at the route).
func (h *AuthSettingsHandler) SaveAuthPolicy(w http.ResponseWriter, r *http.Request) {
	var p services.AuthPolicy
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		httpx.SendJSONError(w, "Invalid JSON", http.StatusBadRequest)
		return
	}
	if p.PasswordMinLength < 4 {
		p.PasswordMinLength = 4
	}
	if p.PasswordMinLength > 128 {
		p.PasswordMinLength = 128
	}
	if p.PasswordResetLinkTTLMinutes < 5 {
		p.PasswordResetLinkTTLMinutes = 5
	}
	if p.PasswordResetLinkTTLMinutes > 24*60 {
		p.PasswordResetLinkTTLMinutes = 24 * 60
	}
	if p.SecurityQuestionsCount < 1 {
		p.SecurityQuestionsCount = 1
	}
	if p.SecurityQuestionsCount > 10 {
		p.SecurityQuestionsCount = 10
	}
	if p.InactiveDaysBeforeDelete < 7 {
		p.InactiveDaysBeforeDelete = 7
	}
	if p.InactiveDaysBeforeDelete > 3650 {
		p.InactiveDaysBeforeDelete = 3650
	}
	if p.HistoryGraceExtraDays < 0 {
		p.HistoryGraceExtraDays = 0
	}
	if p.HistoryGraceExtraDays > 3650 {
		p.HistoryGraceExtraDays = 3650
	}
	if p.DeleteEmailWarningDays < 0 {
		p.DeleteEmailWarningDays = 0
	}
	if p.DeleteEmailWarningDays > 30 {
		p.DeleteEmailWarningDays = 30
	}
	if p.DeletionMode != "hard_delete" && p.DeletionMode != "anonymize" {
		p.DeletionMode = "anonymize"
	}

	actorID, _ := r.Context().Value("userID").(string)
	pairs := []store.SettingPair{
		{Key: "auth.registration_enabled", Value: fmt.Sprintf("%t", p.RegistrationEnabled)},
		{Key: "auth.email_verify_required", Value: fmt.Sprintf("%t", p.EmailVerifyRequired)},
		{Key: "auth.password_min_length", Value: fmt.Sprintf("%d", p.PasswordMinLength)},
		{Key: "auth.require_2fa_for_admins", Value: fmt.Sprintf("%t", p.Require2FAForAdmins)},
		{Key: "auth.require_2fa_for_all_users", Value: fmt.Sprintf("%t", p.Require2FAForAllUsers)},
		{Key: "auth.password_reset_link_ttl_minutes", Value: fmt.Sprintf("%d", p.PasswordResetLinkTTLMinutes)},
		{Key: "auth.security_questions_enabled", Value: fmt.Sprintf("%t", p.SecurityQuestionsEnabled)},
		{Key: "auth.security_questions_required_at_signup", Value: fmt.Sprintf("%t", p.SecurityQuestionsRequiredAtSignup)},
		{Key: "auth.security_questions_required_at_reset", Value: fmt.Sprintf("%t", p.SecurityQuestionsRequiredAtReset)},
		{Key: "auth.security_questions_count", Value: fmt.Sprintf("%d", p.SecurityQuestionsCount)},
		{Key: "auth.inactive_delete_enabled", Value: fmt.Sprintf("%t", p.InactiveDeleteEnabled)},
		{Key: "auth.inactive_days_before_delete", Value: fmt.Sprintf("%d", p.InactiveDaysBeforeDelete)},
		{Key: "auth.history_grace_extra_days", Value: fmt.Sprintf("%d", p.HistoryGraceExtraDays)},
		{Key: "auth.delete_email_warning_days", Value: fmt.Sprintf("%d", p.DeleteEmailWarningDays)},
		{Key: "auth.deletion_mode", Value: p.DeletionMode},
	}
	if err := h.d.Store.SetSettingsBy(pairs, actorID); err != nil {
		log.Printf("auth-settings: save failed: %v", err)
		httpx.SendJSONError(w, "Failed to save the authentication settings", http.StatusInternalServerError)
		return
	}
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "policy": p})
}

// SMTPConfigDTO is what crosses the wire. Password is *write*-only — never
// emitted in GET (so it can't leak via the admin UI). On save, an empty
// password is treated as "keep the existing one" so a re-save without
// re-typing the password doesn't wipe it.
type SMTPConfigDTO struct {
	// Provider selects the transport: "smtp" (default) or "resend". The From
	// identity below is shared by both, because it is a property of the mail
	// configuration rather than of the wire protocol - switching provider should
	// not ask an operator to retype their own address.
	//
	// A POINTER, for the same reason BeamSettings.ManualOverride is one: absent
	// and empty are different instructions. Treating an omitted field as "smtp"
	// meant any client that predated this field - a tab opened before the deploy,
	// a script, an IaC caller - silently flipped a working Resend setup back to
	// an SMTP profile nobody had configured, and every verification mail, reset
	// and dunning notice stopped with a success response on screen.
	Provider   *string `json:"provider"`
	Host       string  `json:"host"`
	Port       int     `json:"port"`
	Username   string  `json:"username"`
	Password   string  `json:"password,omitempty"` // write-only
	FromEmail  string  `json:"fromEmail"`
	FromName   string  `json:"fromName"`
	Encryption string  `json:"encryption"`
	// PasswordSet is set by the GET handler so the UI can show
	// "(saved — leave blank to keep)" placeholder.
	PasswordSet bool `json:"passwordSet,omitempty"`

	// ResendAPIKey follows the same write-only rule as the SMTP password, and
	// for the same reason: it is a credential that can send mail as the
	// operator's domain, which is the domain their password-reset links come
	// from. Stored encrypted at rest (store.settingsSecretKeys).
	ResendAPIKey    string `json:"resendApiKey,omitempty"` // write-only
	ResendAPIKeySet bool   `json:"resendApiKeySet,omitempty"`
}

// GetSMTPConfig GET /api/admin/settings/smtp - PANEL settings.read (RequireCap at the route).
func (h *AuthSettingsHandler) GetSMTPConfig(w http.ResponseWriter, r *http.Request) {
	dto := loadSMTPConfigForUI(h.d.Store, "default")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"config":  dto,
	})
}

func loadSMTPConfigForUI(st store.Store, purpose string) SMTPConfigDTO {
	get := func(field string) string {
		v, _ := st.GetSetting("smtp." + purpose + "." + field)
		return v
	}
	port := 0
	if v := get("port"); v != "" {
		fmt.Sscanf(v, "%d", &port)
	}
	pw := get("password")
	provider, _ := st.GetSetting(mailer.SettingKeyProvider)
	if strings.TrimSpace(provider) == "" {
		provider = mailer.ProviderSMTP
	}
	resendKey, _ := st.GetSetting(mailer.SettingKeyResendAPIKey)
	return SMTPConfigDTO{
		Provider:        &provider,
		Host:            get("host"),
		Port:            port,
		Username:        get("username"),
		FromEmail:       get("from_email"),
		FromName:        get("from_name"),
		Encryption:      get("encryption"),
		PasswordSet:     pw != "",
		ResendAPIKeySet: strings.TrimSpace(resendKey) != "",
	}
}

// smtpCredentialRebound reports whether this save would send the STORED SMTP
// password to a different server than the one it was entered for, without the
// caller having supplied a new one.
//
// The fourth copy of a guard core storage, backup storages and modpack storage
// already carry (mergeCoreStorageCandidate, mergeBackupStorageSecret,
// modpackS3SecretRebound), and the one where it matters most. Those three
// protect an S3 secret, which SigV4 signs with and never transmits; rebinding
// them redirects signed requests. SMTP transmits the credential itself:
// smtp.PlainAuth hands the operator's username and password to whatever host
// mailer.Send dials.
//
// settings.write is a delegatable panel capability and GetSMTPConfig returns
// only passwordSet, so a holder who cannot READ the password could point the
// host at a server they control - with a certificate genuinely valid for their
// own name, which is all the stdlib checks - and collect it. TestSendSMTP makes
// that synchronous: no need to wait for a real mail event.
//
// Port and username are in the comparison for the same reasons as the S3 trio:
// the port is half the destination, and a new username silently paired with the
// old password is an auth failure with nothing pointing at the edit.
//
// A submitted password is a genuine rotation and is always allowed; with no
// stored password there is nothing to rebind.
func smtpCredentialRebound(dto SMTPConfigDTO, purpose string, get func(string) string) bool {
	if dto.Password != "" || get("smtp."+purpose+".password") == "" {
		return false
	}
	return strings.TrimSpace(dto.Host) != get("smtp."+purpose+".host") ||
		fmt.Sprintf("%d", dto.Port) != get("smtp."+purpose+".port") ||
		strings.TrimSpace(dto.Username) != get("smtp."+purpose+".username")
}

// hasControl reports a control character in any of the values. Postgres text
// refuses a NUL, so one such field used to fail a save half way.
func hasControl(vals ...string) bool {
	for _, v := range vals {
		if strings.IndexFunc(v, unicode.IsControl) >= 0 {
			return true
		}
	}
	return false
}

// settingsReader reads several settings from one fresh snapshot, with the first
// failed read kept apart from a key that was never saved: to a rebind guard the
// two looked the same, "no stored password", and it stood aside.
func settingsReader(st store.Store) (get func(string) string, readErr func() error) {
	read := store.FreshSettings(st)
	var failed error
	get = func(k string) string {
		v, err := read(k)
		if err != nil && !errors.Is(err, sql.ErrNoRows) && !errors.Is(err, store.ErrSettingNull) && failed == nil {
			failed = fmt.Errorf("read %s: %w", k, err)
		}
		return v
	}
	return get, func() error { return failed }
}

// SaveSMTPConfig PUT /api/admin/settings/smtp - PANEL settings.write (RequireCap at the route).
func (h *AuthSettingsHandler) SaveSMTPConfig(w http.ResponseWriter, r *http.Request) {
	var dto SMTPConfigDTO
	if err := json.NewDecoder(r.Body).Decode(&dto); err != nil {
		httpx.SendJSONError(w, "Invalid JSON", http.StatusBadRequest)
		return
	}
	enc := strings.ToLower(strings.TrimSpace(dto.Encryption))
	if enc != "none" && enc != "starttls" && enc != "tls" {
		enc = "starttls"
	}

	// Absent means "leave it alone"; an unknown VALUE is coerced to SMTP, since
	// the only way to send one is a client out of step with this build and a 400
	// there is not something an operator can act on.
	provider := ""
	if dto.Provider != nil {
		provider = strings.ToLower(strings.TrimSpace(*dto.Provider))
		if provider != mailer.ProviderResend {
			provider = mailer.ProviderSMTP
		}
	}

	actorID, _ := r.Context().Value("userID").(string)
	purpose := "default"
	if hasControl(dto.Host, dto.Username, dto.FromEmail, dto.FromName) {
		httpx.SendJSONError(w, "Host, username and sender must not contain control characters", http.StatusBadRequest)
		return
	}
	get, readErr := settingsReader(h.d.Store)
	rebound := smtpCredentialRebound(dto, purpose, get)
	if err := readErr(); err != nil {
		log.Printf("smtp settings: %v", err)
		httpx.SendJSONError(w, "Could not read the stored mail settings. Try again in a moment.", http.StatusServiceUnavailable)
		return
	}
	if rebound {
		httpx.SendJSONError(w, "the SMTP host, port or username changed, so the stored password cannot be reused - re-enter the password with this change", http.StatusBadRequest)
		return
	}
	pairs := []store.SettingPair{}
	if provider != "" {
		pairs = append(pairs, store.SettingPair{Key: mailer.SettingKeyProvider, Value: provider})
	}
	pairs = append(pairs, []store.SettingPair{
		{Key: "smtp." + purpose + ".host", Value: strings.TrimSpace(dto.Host)},
		{Key: "smtp." + purpose + ".port", Value: fmt.Sprintf("%d", dto.Port)},
		{Key: "smtp." + purpose + ".username", Value: strings.TrimSpace(dto.Username)},
		{Key: "smtp." + purpose + ".from_email", Value: strings.TrimSpace(dto.FromEmail)},
		{Key: "smtp." + purpose + ".from_name", Value: strings.TrimSpace(dto.FromName)},
		{Key: "smtp." + purpose + ".encryption", Value: enc},
	}...)
	// Empty password on save means "leave it as-is" — avoids accidentally
	// wiping the secret when an admin re-opens the form to flip from_name.
	if dto.Password != "" {
		pairs = append(pairs, store.SettingPair{Key: "smtp." + purpose + ".password", Value: dto.Password})
	}
	// Same rule for the Resend key: blank means keep. Switching provider back
	// and forth must not cost the credential.
	if strings.TrimSpace(dto.ResendAPIKey) != "" {
		pairs = append(pairs, store.SettingPair{Key: mailer.SettingKeyResendAPIKey, Value: strings.TrimSpace(dto.ResendAPIKey)})
	}
	// All or nothing: written one by one, a save that failed after the host and
	// before the password left the new host beside the OLD password, and the
	// next mail sent it there - the rebind refused above.
	if err := h.d.Store.SetSettingsBy(pairs, actorID); err != nil {
		log.Printf("smtp settings: save failed: %v", err)
		httpx.SendJSONError(w, "Failed to save the mail settings", http.StatusInternalServerError)
		return
	}

	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"config":  loadSMTPConfigForUI(h.d.Store, purpose),
	})
}

// TestSendRequest tells the test endpoint which address to send to.
// Defaults to the caller's own email when omitted.
type testSendRequest struct {
	To string `json:"to"`
}

// TestSendSMTP POST /api/admin/settings/smtp/test — sends a fixed body so
// admins can verify their config works without leaking real verification tokens.
// PANEL settings.write (RequireCap at the route).
func (h *AuthSettingsHandler) TestSendSMTP(w http.ResponseWriter, r *http.Request) {
	var req testSendRequest
	_ = json.NewDecoder(r.Body).Decode(&req)
	to := strings.TrimSpace(req.To)
	if to == "" {
		// Default to the admin's own email so a misclick on Test Send doesn't
		// reach a real user mailbox.
		actorID, _ := r.Context().Value("userID").(string)
		if u, err := h.d.Store.GetUserByID(actorID); err == nil {
			to = u.Email
		}
	}
	if to == "" {
		httpx.SendJSONError(w, "No recipient — provide 'to' or set your account email first", http.StatusBadRequest)
		return
	}

	transport, err := mailer.Load(h.d.Store, "default")
	if err != nil {
		httpx.SendJSONError(w, "Mail not configured: "+err.Error(), http.StatusBadRequest)
		return
	}
	err = transport.Send(mailer.Message{
		To:      to,
		Subject: "Dylaris — mail test",
		Body: "If you can read this, your Dylaris mail configuration is working.\n\n" +
			"Sent via " + transport.Describe() + ".\n" +
			"Triggered from Settings -> User settings -> Email.",
	})
	if err != nil {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"message": "Send failed: " + err.Error(),
		})
		return
	}
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"message": "Test email sent to " + to,
	})
}
