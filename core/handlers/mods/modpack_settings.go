package mods

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"

	"dylaris-core/handlers/httpx"
	"dylaris-core/handlers/validate"
	"dylaris-core/services"
	"dylaris-core/services/corestorage"
	"dylaris-core/store"
)

type ModpackSettingsHandler struct {
	d Deps
}

func NewModpackSettingsHandler(d Deps) *ModpackSettingsHandler {
	return &ModpackSettingsHandler{d: d}
}

// modpackSettings is the wire shape used by GET + PUT. The s3 secret is
// write-only from the panel's perspective: GET omits it (returns the empty
// string) so it never lands in the panel state or browser devtools.
type modpackSettings struct {
	FeatureEnabled           bool     `json:"featureEnabled"`
	Provider                 string   `json:"provider"` // "local" | "s3"
	Paths                    []string `json:"paths"`    // local: absolute paths
	S3Endpoint               string   `json:"s3Endpoint"`
	S3Bucket                 string   `json:"s3Bucket"`
	S3Region                 string   `json:"s3Region"`
	S3AccessKey              string   `json:"s3AccessKey"`
	S3SecretKey              string   `json:"s3SecretKey,omitempty"` // write-only
	UpdateCheckIntervalHours int      `json:"updateCheckIntervalHours"`
	// CorePublicURL is Core's own public origin. A node installing a panel-built
	// pack downloads it from {CorePublicURL}/mirror/ (modpackMirrorBase), and
	// isSnapshotFetchHostAllowed derives its SSRF allowlist from the same value -
	// so an unset one is not cosmetic: a pack install fails to start and the
	// mirror host drops off the allowlist.
	CorePublicURL string `json:"corePublicUrl"`
	// ConnectionID references a saved storage connection. When non-zero, modpack
	// storage is built from that connection (buildModpackStorageProvider) and the
	// inline s3 fields are ignored. 0 = use the inline config.
	ConnectionID int `json:"connectionId"`

	// DetectedCorePublicURL is the origin THIS request arrived on. Offered as a
	// one-click suggestion for CorePublicURL, which an admin otherwise has to
	// retype from memory even though the browser just used it.
	//
	// A SUGGESTION, never an auto-save: the Host header is client-controlled, and
	// an admin reaching Core over an internal address (localhost, a service name,
	// a LAN IP) would otherwise silently persist an origin no launcher on the
	// internet can resolve. Displaying it to an authenticated admin who has to
	// accept it costs nothing and cannot be poisoned into the DB.
	DetectedCorePublicURL string `json:"detectedCorePublicUrl,omitempty"`
}

// requestOrigin reconstructs the scheme://host this request arrived on, honoring
// the usual reverse-proxy headers (Core runs behind one in every real deploy, so
// r.TLS is nil and r.Host alone would lose the scheme). Returns "" if there is no
// usable host.
func requestOrigin(r *http.Request) string {
	host := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
	if host == "" {
		host = strings.TrimSpace(r.Host)
	}
	// A comma-joined list means it passed several proxies; the first entry is the
	// origin the client actually used.
	if i := strings.IndexByte(host, ','); i >= 0 {
		host = strings.TrimSpace(host[:i])
	}
	if host == "" {
		return ""
	}
	scheme := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto"))
	if i := strings.IndexByte(scheme, ','); i >= 0 {
		scheme = strings.TrimSpace(scheme[:i])
	}
	if scheme != "http" && scheme != "https" {
		scheme = "http"
		if r.TLS != nil {
			scheme = "https"
		}
	}
	return scheme + "://" + host
}

// Get GET /api/admin/settings/modpacks - PANEL settings.read (RequireCap at the route).
func (h *ModpackSettingsHandler) Get(w http.ResponseWriter, r *http.Request) {
	get := func(k string) string {
		v, _ := h.d.Store.GetSetting(k)
		return v
	}
	out := modpackSettings{
		FeatureEnabled: get("feature_modpacks_enabled") == "true",
		Provider:       get("modpack_storage_provider"),
		S3Endpoint:     get("modpack_storage_s3_endpoint"),
		S3Bucket:       get("modpack_storage_s3_bucket"),
		S3Region:       get("modpack_storage_s3_region"),
		S3AccessKey:    get("modpack_storage_s3_access_key"),
		// Secret intentionally omitted on GET.
	}
	if out.Provider == "" {
		out.Provider = "local"
	}
	rawPaths := get("modpack_storage_paths")
	if rawPaths != "" {
		_ = json.Unmarshal([]byte(rawPaths), &out.Paths)
	}
	if out.Paths == nil {
		out.Paths = []string{}
	}
	interval := 24
	if v := get("modpack_update_check_interval_hours"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			interval = n
		}
	}
	out.UpdateCheckIntervalHours = interval
	out.ConnectionID, _ = strconv.Atoi(get(corestorage.KeyModpackConnectionID)) // "" or bad -> 0 = none
	if out.ConnectionID != 0 {
		// A selected connection wins over the stored provider
		// (BuildModpackProvider), so show the one really in use.
		out.Provider = "s3"
	}
	out.CorePublicURL = get("core_public_url")
	out.DetectedCorePublicURL = requestOrigin(r)
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":  true,
		"settings": out,
		// secretSet tells the panel whether to render "(unchanged — leave
		// empty)" vs "(not set yet)" without ever exposing the value.
		"secretSet": get("modpack_storage_s3_secret_key") != "",
	})
}

// validModpackProvider mirrors the switch in storage/modpack/factory.go's
// NewProviderFromSettings. Without this allowlist a typo (or an
// aspirationally-named future backend) would persist to
// modpack_storage_provider and only fail much later when a pack is actually
// read or written.
//
// NOTE: this is an input allowlist, not an authorization boundary, same as
// validBackupProvider in backup.go.
func validModpackProvider(p string) bool {
	switch p {
	case "local", "s3", "core-storage":
		return true
	}
	return false
}

// modpackS3SecretRebound reports whether this save would point the STORED s3
// secret somewhere else without the caller having supplied a new one.
//
// The third copy of a guard core storage has always had
// (mergeCoreStorageCandidate) and backup storages gained later
// (mergeBackupStorageSecret), comparing the same trio - endpoint, bucket,
// access key - for the same two reasons:
//
//   - Security. settings.write is a delegatable panel capability, and Get
//     deliberately omits the secret on every read. A holder who cannot READ it
//     could point it at an endpoint and bucket of their choosing merely by
//     submitting those fields with the secret left blank. SigV4 signs with the
//     secret rather than sending it, so this is not a plaintext leak - it is
//     credential rebinding: an attacker-chosen host receives validly signed
//     requests carrying every pack the operator has published.
//   - Usability. Changing only the access key while leaving the secret blank
//     (because the form never shows it) would otherwise persist a NEW access
//     key paired with the OLD secret. Every pack read against that target then
//     fails a signature check with nothing pointing at the edit that caused it.
//
// A submitted secret is a genuine rotation and is always allowed; with no
// stored secret there is nothing to rebind.
func modpackS3SecretRebound(req modpackSettings, get func(string) string) bool {
	if strings.TrimSpace(req.S3SecretKey) != "" || get("modpack_storage_s3_secret_key") == "" {
		return false
	}
	return req.S3Endpoint != get("modpack_storage_s3_endpoint") ||
		req.S3Bucket != get("modpack_storage_s3_bucket") ||
		req.S3AccessKey != get("modpack_storage_s3_access_key")
}

// Set PUT /api/admin/settings/modpacks
//
// Body: full modpackSettings. Empty S3SecretKey means "don't change", so the
// admin can update other fields without re-entering the secret - unless the
// save also moves where that secret would be used, which modpackS3SecretRebound
// refuses.
func (h *ModpackSettingsHandler) Set(w http.ResponseWriter, r *http.Request) {
	if !httpx.CapBody(w, r, httpx.SmallJSONBodyLimit) {
		return
	}
	var req modpackSettings
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.SendJSONError(w, "Invalid JSON", http.StatusBadRequest)
		return
	}
	if req.Provider == "" {
		req.Provider = "local"
	}
	if !validModpackProvider(req.Provider) {
		httpx.SendJSONError(w, "provider must be local, s3 or core-storage", http.StatusBadRequest)
		return
	}
	// The form keeps posting the connection id after another provider is
	// picked, and the connection would silently win over it.
	if req.Provider != "s3" {
		req.ConnectionID = 0
	}
	// Checked for every provider, not only "s3": the writes below persist the
	// endpoint whatever the provider is, Get echoes it back, and
	// modpackBackendLabel reads it straight out of the settings table. Gating
	// this on req.Provider == "s3" would leave a save with provider "local" as
	// an open path for the same credential.
	if err := corestorage.ValidateS3Endpoint("modpacks", req.S3Endpoint); err != nil {
		httpx.SendJSONError(w, err.Error(), http.StatusBadRequest)
		return
	}
	// One fresh read for everything below. A failed one is not "never saved":
	// to the rebind guard that looked like no stored secret, and it stood aside.
	read := store.FreshSettings(h.d.Store)
	var readErr error
	get := func(k string) string {
		v, err := read(k)
		if services.SettingReadFailed(err) && readErr == nil {
			readErr = err
		}
		return v
	}
	storedProvider := get("modpack_storage_provider")
	rebound := modpackS3SecretRebound(req, get)
	if readErr != nil {
		log.Printf("modpack settings: %v", readErr)
		httpx.SendJSONError(w, "Could not read the stored modpack settings. Try again in a moment.", http.StatusServiceUnavailable)
		return
	}
	if rebound {
		httpx.SendJSONError(w, "the s3 endpoint, bucket or access key changed, so the stored secret cannot be reused - re-enter the secret access key with this change",
			http.StatusBadRequest)
		return
	}
	// Validated whatever the provider is, for the same reason the S3 endpoint
	// above is: the write below persists it either way.
	req.CorePublicURL = strings.TrimSpace(req.CorePublicURL)
	if err := validate.ValidatePublicBaseURL("core public URL", req.CorePublicURL); err != nil {
		httpx.SendJSONError(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Normalize paths: strip empties + dedupe + MkdirAll so the provider
	// doesn't fail on first Put. We deliberately do NOT validate writability
	// (no Test-write here) — admin can verify out-of-band.
	cleaned := make([]string, 0, len(req.Paths))
	seen := map[string]bool{}
	for _, p := range req.Paths {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		cleaned = append(cleaned, p)
	}
	pathsJSON, _ := json.Marshal(cleaned)

	// A running storage migration copies from and switches the storage it read
	// at Start, then deletes that source; the storage half of this form stays
	// put until it ends. The rest of the form still saves.
	if storedProvider == "" {
		storedProvider = "local"
	}
	storageChanged := req.Provider != storedProvider ||
		string(pathsJSON) != get("modpack_storage_paths") && !(len(cleaned) == 0 && get("modpack_storage_paths") == "") ||
		req.S3Endpoint != get("modpack_storage_s3_endpoint") ||
		req.S3Bucket != get("modpack_storage_s3_bucket") ||
		req.S3Region != get("modpack_storage_s3_region") ||
		req.S3AccessKey != get("modpack_storage_s3_access_key") ||
		req.S3SecretKey != "" ||
		corestorage.ConnIDSetting(req.ConnectionID) != strings.TrimSpace(get(corestorage.KeyModpackConnectionID))
	if storageChanged {
		if running, err := services.StorageMigrationRunning(r.Context(), h.d.CoreStorage.Redis); err != nil {
			httpx.SendJSONError(w, "Could not check for a running storage migration", http.StatusServiceUnavailable)
			return
		} else if running {
			httpx.SendJSONError(w, "A storage migration is running. Wait for it to finish or cancel it before changing modpack storage.", http.StatusConflict)
			return
		}
	}
	for _, p := range cleaned {
		_ = os.MkdirAll(p, 0o755) // best-effort; surface failure on first Put
	}

	uch := req.UpdateCheckIntervalHours
	if uch <= 0 {
		uch = 24
	}

	// feature_modpacks_enabled is deliberately NOT written here. It used to be,
	// alongside Settings -> Features writing the same key, so the platform had one
	// switch behind two independent toggles: flipping either moved the other, and
	// with the authoring flag added, one of the two screens would always show a
	// half-truth. Features owns the flags, this screen owns storage.
	// The GET still returns featureEnabled so this tab can display the state.
	writes := []store.SettingPair{
		{Key: "modpack_storage_provider", Value: req.Provider},
		{Key: "modpack_storage_paths", Value: string(pathsJSON)},
		{Key: "modpack_storage_s3_endpoint", Value: req.S3Endpoint},
		{Key: "modpack_storage_s3_bucket", Value: req.S3Bucket},
		{Key: "modpack_storage_s3_region", Value: req.S3Region},
		{Key: "modpack_storage_s3_access_key", Value: req.S3AccessKey},
		{Key: "modpack_update_check_interval_hours", Value: strconv.Itoa(uch)},
		{Key: corestorage.KeyModpackConnectionID, Value: corestorage.ConnIDSetting(req.ConnectionID)},
		{Key: "core_public_url", Value: req.CorePublicURL},
	}
	if req.S3SecretKey != "" {
		writes = append(writes, store.SettingPair{Key: "modpack_storage_s3_secret_key", Value: req.S3SecretKey})
	}
	// All or nothing: a save that failed half way left the new endpoint beside
	// the OLD stored secret.
	if err := h.d.Store.SetSettingsBy(writes, ""); err != nil {
		httpx.SendJSONError(w, "Save failed: "+err.Error(), http.StatusInternalServerError)
		return
	}

	// Only modpack_settings.changed: features.changed belonged to the flag write
	// that moved to Settings -> Features, and publishing it from here would tell
	// every panel to re-render its gating over a value that did not change.
	// The cached "is storage configured" answer is now stale; the panel reads it
	// from /api/system/features and refreshes on exactly this event.
	h.d.CoreStorage.InvalidateModpack()
	h.d.Events.Publish(r.Context(), "modpack_settings.changed", nil)
	json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

// --- Per-user modpack flag ---

type modpackUserFlagRequest struct {
	CanCreate bool `json:"canCreate"`
}

// SetUserFlag PATCH /api/admin/users/{id}/modpack-flag - PANEL settings.write
// (RequireCap at the route).
func (h *ModpackSettingsHandler) SetUserFlag(w http.ResponseWriter, r *http.Request) {
	if !httpx.CapBody(w, r, httpx.SmallJSONBodyLimit) {
		return
	}
	userID, ok := httpx.ParseUserID(w, r)
	if !ok {
		return
	}
	var req modpackUserFlagRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.SendJSONError(w, "Invalid JSON", http.StatusBadRequest)
		return
	}
	// Marks the row manual as a side effect, so the platform authoring toggle's
	// bulk apply leaves this decision alone (see SetUserCanCreateModpacks).
	if err := h.d.Store.SetUserCanCreateModpacks(userID, req.CanCreate); err != nil {
		httpx.SendJSONError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.d.Events.Publish(r.Context(), "users.changed", map[string]interface{}{"userId": userID})
	json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

// ClearUserFlagOverride DELETE /api/admin/users/{id}/modpack-flag - PANEL
// settings.write (RequireCap at the route).
//
// Drops the manual marker so the user follows the platform authoring toggle
// again, without changing their current permission. This is the per-user escape
// hatch: the alternative is the Features screen's "also apply to users I set by
// hand" checkbox, which resets EVERY overridden user at once. Without it a row
// marked manual once would be pinned out of every later toggle forever.
func (h *ModpackSettingsHandler) ClearUserFlagOverride(w http.ResponseWriter, r *http.Request) {
	userID, ok := httpx.ParseUserID(w, r)
	if !ok {
		return
	}
	if err := h.d.Store.ClearUserCanCreateModpacksManual(userID); err != nil {
		httpx.SendJSONError(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.d.Events.Publish(r.Context(), "users.changed", map[string]interface{}{"userId": userID})
	json.NewEncoder(w).Encode(map[string]bool{"success": true})
}
