package settings

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"dylaris-core/handlers/httpx"
	"dylaris-core/services"
	"dylaris-core/store"
)

// Where the Modrinth metadata cache lives.
//
// It defaults to the Redis Core already has, and that default is correct for
// almost every install: Redis is mandatory here, so the cache always has a home
// and nothing has to be configured before mods or modpacks can be used.
//
// The reason a second endpoint is offered at all is measured, not theoretical:
// one Modrinth version list runs 290 KB to 1.2 MB, the proxy keys them per
// filter combination for an hour, and the shipped Redis runs with no maxmemory.
// The per-response cap in the proxy is the first answer to that; pointing the
// cache somewhere else entirely is the second, for an operator who would rather
// their control plane never share memory with a cache at all.
//
// It is deliberately NOT a precondition for using mods or modpacks. A gate on
// something the whole system already requires can never fail, and would only add
// a screen every operator has to visit to be told to keep what they have.

const (
	settingModCacheAddr     = "mod_cache_redis_addr"
	settingModCacheUsername = "mod_cache_redis_username"
	settingModCachePassword = "mod_cache_redis_password" // encrypted at rest
	settingModCacheDB       = "mod_cache_redis_db"
	settingModCacheTLS      = "mod_cache_redis_tls"
)

type ModCacheSettingsHandler struct {
	d Deps
}

func NewModCacheSettingsHandler(d Deps) *ModCacheSettingsHandler {
	return &ModCacheSettingsHandler{d: d}
}

type modCacheSettings struct {
	Addr     string `json:"addr"`
	Username string `json:"username"`
	DB       int    `json:"db"`
	TLS      bool   `json:"tls"`
	// PasswordSet reports that a password is stored without returning it. The
	// password itself never leaves the server, the same rule the SMTP and DNS
	// credentials follow.
	PasswordSet bool `json:"passwordSet"`
	// Password is write-only: a blank value on save keeps the stored one.
	Password string `json:"password,omitempty"`

	Status services.CacheStatus `json:"status"`
}

// CacheConfigFromSettings reads the stored cache endpoint. Returns a zero config
// when none is set, which the cache reads as "use the Redis Core already has".
func CacheConfigFromSettings(st store.Store) services.CacheConfig {
	cfg, _ := readCacheConfig(st)
	return cfg
}

// readCacheConfig is CacheConfigFromSettings that also reports a failed read,
// as opposed to a key that was never saved.
func readCacheConfig(st store.Store) (services.CacheConfig, error) {
	get, readErr := settingsReader(st)
	db, _ := strconv.Atoi(get(settingModCacheDB))
	cfg := services.CacheConfig{
		Addr:     strings.TrimSpace(get(settingModCacheAddr)),
		Username: get(settingModCacheUsername),
		Password: get(settingModCachePassword),
		DB:       db,
		TLS:      get(settingModCacheTLS) == "true",
	}
	return cfg, readErr()
}

// ApplyCacheSettings points the cache at whatever the settings say, at BOOT.
//
// It adopts rather than reconfigures, so a stored dedicated endpoint that is not
// answering yet stays the target instead of falling back to the control-plane
// Redis - the one thing configuring it was meant to prevent. The error is worth
// logging and is not a reason to refuse the setting. The save path is the
// opposite and validates before storing; see Cache.Adopt and Cache.Reconfigure.
func ApplyCacheSettings(ctx context.Context, cache *services.Cache, st store.Store) error {
	if cache == nil {
		return nil
	}
	return cache.Adopt(ctx, CacheConfigFromSettings(st))
}

// cacheSettingsSyncInterval bounds how long a replica that did not serve a save
// keeps caching into the old endpoint.
const cacheSettingsSyncInterval = 30 * time.Second

// WatchCacheSettings re-adopts the stored endpoint on this replica whenever it
// differs from the one in use. A save reconfigures only the replica that served
// it; Core runs two, and nothing else re-reads the setting after boot.
func WatchCacheSettings(ctx context.Context, cache *services.Cache, st store.Store) {
	if cache == nil {
		return
	}
	go func() {
		t := time.NewTicker(cacheSettingsSyncInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				syncCacheSettings(ctx, cache, st)
			}
		}
	}()
}

func syncCacheSettings(ctx context.Context, cache *services.Cache, st store.Store) {
	cfg, err := readCacheConfig(st)
	if err != nil {
		// Not "no endpoint": that would put the cache back on the control-plane
		// Redis for the length of a database outage.
		log.Printf("mod cache settings: %v (keeping the current endpoint)", err)
		return
	}
	if cfg == cache.Config() {
		return
	}
	if err := cache.Adopt(ctx, cfg); err != nil {
		log.Printf("mod cache settings: adopted the stored endpoint, not answering yet: %v", err)
	}
}

// Get GET /api/admin/settings/mod-cache
func (h *ModCacheSettingsHandler) Get(w http.ResponseWriter, r *http.Request) {
	cfg := CacheConfigFromSettings(h.d.Store)
	out := modCacheSettings{
		Addr:        cfg.Addr,
		Username:    cfg.Username,
		DB:          cfg.DB,
		TLS:         cfg.TLS,
		PasswordSet: cfg.Password != "",
	}
	if h.d.Cache != nil {
		out.Status = h.d.Cache.Status(r.Context())
	}
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "settings": out})
}

// modCacheCredentialRebound reports whether this save would send the STORED
// Redis password to a different endpoint than the one it was entered for,
// without the caller having supplied a new one.
//
// Same guard as smtpCredentialRebound and the three storage configs before it,
// and it is on the same side of the line as SMTP: RESP AUTH sends the password
// to the server, so moving the address moves the credential. Set does not even
// wait for a later use - Reconfigure dials and authenticates inside this
// request, before anything is stored, so a rebound save delivers the password
// whether or not it ends up being saved.
//
// The username is compared for the same reason it is on the SMTP path: a new
// username paired with the old password is an auth failure nothing points at.
// TLS is deliberately NOT compared - turning it off exposes the credential on
// the wire, but to the same party, which is a downgrade rather than a rebind.
//
// A submitted password is a rotation and is always allowed; clearing the
// address drops the credential outright and so cannot rebind it.
func modCacheCredentialRebound(req modCacheSettings, stored func(string) string) bool {
	if strings.TrimSpace(req.Password) != "" || strings.TrimSpace(req.Addr) == "" || stored(settingModCachePassword) == "" {
		return false
	}
	return strings.TrimSpace(req.Addr) != strings.TrimSpace(stored(settingModCacheAddr)) ||
		req.Username != stored(settingModCacheUsername)
}

// Set PUT /api/admin/settings/mod-cache
func (h *ModCacheSettingsHandler) Set(w http.ResponseWriter, r *http.Request) {
	var req modCacheSettings
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.SendJSONError(w, "Invalid JSON", http.StatusBadRequest)
		return
	}
	req.Addr = strings.TrimSpace(req.Addr)
	if req.DB < 0 || req.DB > 15 {
		httpx.SendJSONError(w, "db must be between 0 and 15", http.StatusBadRequest)
		return
	}

	if hasControl(req.Addr, req.Username) {
		httpx.SendJSONError(w, "The address and the username must not contain control characters", http.StatusBadRequest)
		return
	}

	stored, readErr := settingsReader(h.d.Store)
	storedPassword := stored(settingModCachePassword)
	rebound := modCacheCredentialRebound(req, stored)
	if err := readErr(); err != nil {
		log.Printf("mod cache settings: %v", err)
		httpx.SendJSONError(w, "Could not read the stored cache settings. Try again in a moment.", http.StatusServiceUnavailable)
		return
	}
	if rebound {
		httpx.SendJSONError(w, "the Redis address or username changed, so the stored password cannot be reused - re-enter the password with this change", http.StatusBadRequest)
		return
	}

	// A blank password on save keeps the stored one, so an operator editing the
	// host does not have to retype a credential the form never showed them.
	password := strings.TrimSpace(req.Password)
	if password == "" {
		password = storedPassword
	}
	// Clearing the address clears the whole endpoint, credential included: a
	// password left behind for a host that is no longer used is a secret kept
	// for no reason.
	if req.Addr == "" {
		password = ""
		req.Username = ""
		req.DB = 0
		req.TLS = false
	}

	candidate := services.CacheConfig{
		Addr:     req.Addr,
		Username: req.Username,
		Password: password,
		DB:       req.DB,
		TLS:      req.TLS,
	}
	// Prove the endpoint works BEFORE storing it. Storing first would leave the
	// cache pointed at something unreachable, and because a cache failure is a
	// silent miss rather than an error, the only symptom would be a panel that
	// got slower.
	var previous services.CacheConfig
	if h.d.Cache != nil {
		previous = h.d.Cache.Config()
		if err := h.d.Cache.Reconfigure(r.Context(), candidate); err != nil {
			httpx.SendJSONError(w, "Could not reach that Redis: "+err.Error(), http.StatusBadGateway)
			return
		}
	}

	// All or nothing: every replica adopts what is stored within 30 s, so a new
	// address stored without its password sent the OLD one to the new host.
	if err := h.d.Store.SetSettingsBy([]store.SettingPair{
		{Key: settingModCacheAddr, Value: req.Addr},
		{Key: settingModCacheUsername, Value: req.Username},
		{Key: settingModCachePassword, Value: password},
		{Key: settingModCacheDB, Value: strconv.Itoa(req.DB)},
		{Key: settingModCacheTLS, Value: strconv.FormatBool(req.TLS)},
	}, ""); err != nil {
		log.Printf("mod cache settings: save failed: %v", err)
		// Back to where this replica was: an endpoint that is not stored would
		// be dropped at the next restart and never reach the other replica.
		if h.d.Cache != nil {
			_ = h.d.Cache.Adopt(r.Context(), previous)
		}
		httpx.SendJSONError(w, "Failed to save the cache settings, please save again", http.StatusInternalServerError)
		return
	}

	h.d.Events.Publish(r.Context(), "settings.changed", map[string]interface{}{"section": "mod-cache"})
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"message": cacheSavedMessage(req.Addr),
		"status":  h.d.Cache.Status(r.Context()),
	})
}

func cacheSavedMessage(addr string) string {
	if addr == "" {
		return "Mod metadata is cached in the Redis this panel already uses."
	}
	return "Mod metadata is now cached in " + addr + "."
}
