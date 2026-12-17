package servers

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/gorilla/mux"

	"dylaris-core/handlers/httpx"
	"dylaris-core/handlers/nodeops"
)

// RCON handlers. Two surfaces:
//   * Panel-internal: POST /api/servers/{id}/rcon (auth via session JWT)
//   * External:       POST /api/external/rcon/{uuid}/exec (auth via API key)
//
// Both funnel into a single helper that resolves the server, loads the
// stored RCON config, then dispatches the command via gRPC to the node.
// Permission gates differ — internal uses the existing server-access matrix
// (power-class action); external uses the API key's scope.

type RconHandler struct {
	d Deps
	// applyProps writes the RCON keys into the active sub-server's
	// server.properties on the node. A field (not a direct method call) so the
	// SetConfig unit tests can inject a fake instead of a live node/gRPC
	// registry. Defaults to the real applyRconToServerProperties.
	applyProps func(nodeID int, serverUUID, activeSubServer string, enabled bool, port int, password string) error
}

func NewRconHandler(state Deps) *RconHandler {
	h := &RconHandler{d: state}
	h.applyProps = h.applyRconToServerProperties
	return h
}

// ExecForUser POST /api/servers/{id}/rcon — panel-side entry. Gated by the
// existing "power"-class permission (owner / admin / member-with-power).
func (h *RconHandler) ExecForUser(w http.ResponseWriter, r *http.Request) {
	serverID, _ := strconv.Atoi(mux.Vars(r)["id"])
	srv, err := h.d.Store.GetServerByID(serverID)
	if err != nil {
		httpx.SendJSONError(w, "Server not found", http.StatusNotFound)
		return
	}
	var req nodeops.RconRequest
	r.Body = http.MaxBytesReader(w, r.Body, nodeops.CommandMaxBody)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.SendJSONError(w, "Invalid JSON", http.StatusBadRequest)
		return
	}
	resp := nodeops.ExecRcon(r.Context(), h.d.Store, h.d.GRPCRegistry, srv.ID, srv.UUID, srv.NodeID, req)
	nodeops.WriteRconResponse(w, resp)
}

// ExecExternal POST /api/external/rcon/{uuid}/exec — automation entry.
// Auth + scope check happen in the middleware before we land here; once we
// hit this handler the key is already valid and scoped to the server UUID
// from the URL.
func (h *RconHandler) ExecExternal(w http.ResponseWriter, r *http.Request) {
	serverUUID := mux.Vars(r)["uuid"]
	srv, err := h.d.Store.GetServerByUUID(serverUUID)
	if err != nil {
		httpx.SendJSONError(w, "Server not found", http.StatusNotFound)
		return
	}
	var req nodeops.RconRequest
	r.Body = http.MaxBytesReader(w, r.Body, nodeops.CommandMaxBody)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.SendJSONError(w, "Invalid JSON", http.StatusBadRequest)
		return
	}
	resp := nodeops.ExecRcon(r.Context(), h.d.Store, h.d.GRPCRegistry, srv.ID, srv.UUID, srv.NodeID, req)
	nodeops.WriteRconResponse(w, resp)
}

// --- RCON config CRUD (Network sub-tab support) ---

type rconConfigRequest struct {
	Enabled    bool   `json:"enabled"`
	Port       int    `json:"port"`
	Password   string `json:"password,omitempty"`
	Regenerate bool   `json:"regenerate,omitempty"`
	// HideLogNoise drops Minecraft's per-RCON-connection thread lines from the
	// console. A POINTER so an old client that omits the field keeps the stored
	// value: a plain bool would default to false and silently turn the filter off
	// on every unrelated RCON config save.
	HideLogNoise *bool `json:"hideLogNoise,omitempty"`
}

type rconConfigResponse struct {
	Success   bool   `json:"success"`
	Enabled   bool   `json:"enabled"`
	Port      int    `json:"port"`
	HasSecret bool   `json:"hasSecret"`
	Password  string `json:"password,omitempty"` // populated only when regenerated
	Message   string `json:"message,omitempty"`
	// RestartRequired is true whenever this call actually rewrote
	// server.properties (srv.ActiveSubServer != ""), and otherwise repeats a
	// restart an earlier save left pending. MC only opens/re-reads the
	// RCON listener at JVM start, so the change is inert until the server
	// restarts - this lets the panel render that state deterministically
	// instead of inferring it from a later connection-refused error. Set
	// regardless of enabled/disabled direction: disabling also rewrites the
	// file and is equally inert until restart. No auto-restart happens here.
	RestartRequired bool `json:"restartRequired"`
	// HideLogNoise mirrors servers.rcon_log_filter. Applies live - the
	// log-shipper re-reads it from Redis on a timer, no restart involved, which
	// is why it is deliberately NOT part of RestartRequired above.
	HideLogNoise bool `json:"hideLogNoise"`
}

// GetConfig GET /api/servers/{id}/rcon/config — returns enabled/port +
// whether a password is set. Password value is never returned.
func (h *RconHandler) GetConfig(w http.ResponseWriter, r *http.Request) {
	serverID, _ := strconv.Atoi(mux.Vars(r)["id"])
	if _, err := h.d.Store.GetServerByID(serverID); err != nil {
		httpx.SendJSONError(w, "Server not found", http.StatusNotFound)
		return
	}
	enabled, port, password, err := h.d.Store.GetServerRconConfig(serverID)
	if err != nil {
		httpx.SendJSONError(w, "Failed to load rcon config", http.StatusInternalServerError)
		return
	}
	// Surface the persisted "restart required" flag so a panel reload restores
	// the banner and keeps the RCON-dependent Players tabs locked. Non-fatal:
	// the column is NOT NULL DEFAULT FALSE, so a read error means a full DB
	// outage that GetServerRconConfig above would already have caught; fall back
	// to false rather than blanking the whole config card.
	needsRestart, _ := h.d.Store.GetServerRconNeedsRestart(serverID)
	// Same non-fatal treatment: NOT NULL DEFAULT FALSE, so a read error means a
	// DB outage the config read above already surfaced.
	hideNoise, _ := h.d.Store.GetServerRconLogFilter(serverID)
	json.NewEncoder(w).Encode(rconConfigResponse{
		Success:         true,
		Enabled:         enabled,
		Port:            port,
		HasSecret:       password != "",
		RestartRequired: needsRestart,
		HideLogNoise:    hideNoise,
	})
}

// SetConfig PUT /api/servers/{id}/rcon/config — enable/disable, set port +
// password. If `regenerate`=true the panel asks the backend to mint a fresh
// random password instead of supplying one. Newly minted passwords are
// returned ONCE in the response so the user can copy them.
func (h *RconHandler) SetConfig(w http.ResponseWriter, r *http.Request) {
	serverID, _ := strconv.Atoi(mux.Vars(r)["id"])
	srv, err := h.d.Store.GetServerByID(serverID)
	if err != nil {
		httpx.SendJSONError(w, "Server not found", http.StatusNotFound)
		return
	}
	var req rconConfigRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.SendJSONError(w, "Invalid JSON", http.StatusBadRequest)
		return
	}
	if req.Port < 0 || req.Port > 65535 {
		httpx.SendJSONError(w, "Invalid port", http.StatusBadRequest)
		return
	}

	existingEnabled, existingPort, existingPassword, err := h.d.Store.GetServerRconConfig(serverID)
	if err != nil {
		// Read as "nothing configured", this minted a new password over the one
		// the server is running with.
		httpx.SendJSONError(w, "Failed to load rcon config", http.StatusInternalServerError)
		return
	}
	if existingPort == 0 {
		// Never configured. The panel shows and sends back the default.
		existingPort = nodeops.DefaultRconPort
	}
	password := existingPassword
	exposeNew := ""
	if req.Regenerate || (req.Enabled && password == "") {
		newPw, err := generateRconPassword(24)
		if err != nil {
			httpx.SendJSONError(w, "Failed to generate password", http.StatusInternalServerError)
			return
		}
		password = newPw
		exposeNew = newPw
	} else if req.Password != "" {
		password = req.Password
	}
	port := req.Port
	if port == 0 {
		port = existingPort
	}

	// Enabling RCON is only meaningful once the server has an installed,
	// active sub-server whose server.properties we can write.
	if req.Enabled && srv.ActiveSubServer == "" {
		httpx.SendJSONError(w, "Install or start the server before enabling RCON", http.StatusConflict)
		return
	}

	// The panel sends the whole config when only the console filter is flipped.
	// Nothing about RCON changes then: no file to write, no node needed, and no
	// restart owed beyond one an earlier save left pending.
	unchanged := req.Enabled == existingEnabled && port == existingPort && password == existingPassword

	// Write server.properties BEFORE flipping the DB flag so the DB and the file
	// never diverge: DB rcon_enabled is what the exec + Players gates read, but
	// MC only listens if enable-rcon lives in server.properties. On a node/file
	// failure we return an error and touch NEITHER, so a transient failure can't
	// leave the DB saying "enabled" while MC never opened the port. Skipped only
	// when disabling a not-yet-installed server (no file, nothing listening).
	if !unchanged && srv.ActiveSubServer != "" {
		if err := h.applyProps(srv.NodeID, srv.UUID, srv.ActiveSubServer, req.Enabled, port, password); err != nil {
			httpx.SendJSONError(w, fmt.Sprintf("Failed to apply RCON to server.properties: %v", err), http.StatusBadGateway)
			return
		}
	}

	if !unchanged {
		if err := h.d.Store.SetServerRconConfig(serverID, req.Enabled, port, password); err != nil {
			httpx.SendJSONError(w, "Failed to save rcon config", http.StatusInternalServerError)
			return
		}
	}
	// Persist whether this write left the running server stale: server.properties
	// was actually rewritten (ActiveSubServer != "") and MC only re-reads it at
	// start, so a restart is pending. Persisting it keeps the panel banner + the
	// RCON-dependent Players-tab lock across a reload; the flag clears when the
	// server (re)starts.
	needsRestart := srv.ActiveSubServer != ""
	message := "RCON config saved and written to server.properties. Restart the server to apply."
	if unchanged {
		// Non-fatal, as in GetConfig.
		needsRestart, _ = h.d.Store.GetServerRconNeedsRestart(serverID)
		message = "RCON config saved."
	} else if err := h.d.Store.SetServerRconNeedsRestart(serverID, needsRestart); err != nil {
		httpx.SendJSONError(w, "Failed to save rcon config", http.StatusInternalServerError)
		return
	}
	// Console filter. Independent of everything above: it never touches
	// server.properties and takes effect without a restart, so it is applied even
	// when the RCON write path did nothing.
	hideNoise, _ := h.d.Store.GetServerRconLogFilter(serverID)
	if req.HideLogNoise != nil && *req.HideLogNoise != hideNoise {
		hideNoise = *req.HideLogNoise
		if err := h.d.Store.SetServerRconLogFilter(serverID, hideNoise); err != nil {
			httpx.SendJSONError(w, "Failed to save console filter", http.StatusInternalServerError)
			return
		}
		// Publish immediately so a running server picks it up on its next poll
		// rather than waiting for the status watcher's republish tick.
		if h.d.Redis != nil {
			v := "false"
			if hideNoise {
				v = "true"
			}
			h.d.Redis.Set(r.Context(), fmt.Sprintf("dylaris:server:%s:log_filter_rcon", srv.UUID), v, 60*time.Second)
		}
	}

	json.NewEncoder(w).Encode(rconConfigResponse{
		Success:         true,
		Enabled:         req.Enabled,
		Port:            port,
		HasSecret:       password != "",
		Password:        exposeNew,
		Message:         message,
		RestartRequired: needsRestart,
		HideLogNoise:    hideNoise,
	})
}

// generateRconPassword returns a hex-encoded random password of `nBytes`*2
// characters. Hex (not base64) so it survives copy-paste into terminals and
// server.properties without escaping.
func generateRconPassword(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
