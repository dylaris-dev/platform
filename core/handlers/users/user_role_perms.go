package users

import (
	"encoding/json"
	"net/http"

	"dylaris-core/handlers/access"
	"dylaris-core/handlers/audit"
	"dylaris-core/handlers/reauth"
	"dylaris-core/services/beamaccess"
	"dylaris-core/services/demo"

	"dylaris-core/handlers/httpx"
	"dylaris-core/handlers/reqctx"
	"dylaris-core/store"
)

// These endpoints live on UserHandler alongside the existing user CRUD —
// kept in a separate file so the additions don't bloat users.go.

type setRoleRequest struct {
	Role string `json:"role"`
	reauth.AdminReauthRequest
}

// SetUserRole PUT /api/admin/users/{id}/role
// Valid roles: "user", "support", "admin". Admins cannot demote themselves
// — prevents the last-admin-locks-themselves-out scenario.
func (h *UserHandler) SetUserRoleHandler(w http.ResponseWriter, r *http.Request) {
	if h.d.Store == nil {
		httpx.SendJSONError(w, "Database not connected", 503)
		return
	}
	id, ok := httpx.ParseUserID(w, r)
	if !ok {
		return
	}
	var req setRoleRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.SendJSONError(w, "Invalid JSON", 400)
		return
	}
	if req.Role != "user" && req.Role != "support" && req.Role != "admin" {
		httpx.SendJSONError(w, "Invalid role (must be user, support, or admin)", 400)
		return
	}
	target, err := h.d.Store.GetUserByID(id)
	if err != nil || target == nil {
		httpx.SendJSONError(w, "User not found", 404)
		return
	}
	previousRole := target.Role
	if previousRole == "" {
		previousRole = "user"
	}
	// users.write is delegatable; promoting someone - yourself included - is not
	// something a delegated right can do. "support" too: the boot backfill turns
	// role 'support' into the seeded support PANEL role for any account without
	// one, which hands a sock-puppet rights the caller never held. The role it
	// already has is not a promotion: the panel re-sends it on every save.
	if req.Role != "user" && req.Role != previousRole && !reqctx.IsAdmin(r) {
		httpx.SendJSONError(w, "Only an admin can give someone the admin or support role", http.StatusForbidden)
		return
	}

	if req.Role != "user" && !h.notTheDemoAccount(w, id) {
		return
	}

	// Self-demotion guard: an admin demoting themselves is fine as long as
	// at least one other admin remains. Otherwise refuse — the operator
	// would lock themselves out of /admin/* immediately.
	actorID, _ := r.Context().Value("userID").(string)
	if actorID == id && req.Role != "admin" {
		users, _ := h.d.Store.ListUsers()
		adminCount := 0
		for _, u := range users {
			if u.IsAdmin && u.ID != id {
				adminCount++
			}
		}
		if adminCount == 0 {
			httpx.SendJSONError(w, "Cannot demote the last admin — promote someone else first", 409)
			return
		}
	}

	if !access.MayManageAccount(h.d.Store, h.d.Authz, r, target) {
		httpx.SendJSONError(w, "You cannot change the role of an account with more rights than yours", http.StatusForbidden)
		return
	}

	// A change of role hands out (or takes away) durable power, so the
	// administrator proves who they are. Last, after every cheap check that can
	// refuse on its own - a caller who is about to be told "last admin" or
	// "more rights than yours" should hear that, not a password prompt.
	//
	// Only a REAL change asks: the panel re-sends the current role on every
	// save, which is the same reason the promotion guard above compares against
	// previousRole.
	if req.Role != previousRole && !reauth.RequireAdminReauth(w, r, h.d.Store, h.d.ReauthCodes, req.AdminReauthRequest) {
		return
	}

	// What the account reaches under its OLD role - every server, for an
	// administrator - is listed now and stamped once the change is committed,
	// so a ticket minted as the old role does not outlive it.
	var reach []string
	if req.Role != previousRole {
		reach = beamaccess.ReachOf(h.d.Store, h.d.Redis, id)
	}
	if err := h.d.Store.SetUserRole(id, req.Role); err != nil {
		httpx.SendJSONError(w, "Failed to update role", 500)
		return
	}
	beamaccess.StampUUIDs(r.Context(), h.d.Redis, reach)

	audit.LogIdentity(h.d.Store, r, audit.AuditEventUserRoleChanged, actorID, id, map[string]interface{}{
		"from": previousRole,
		"to":   req.Role,
	})

	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"role":    req.Role,
	})
}

// notTheDemoAccount refuses to give staff rights to the demo account, and
// answers the request itself. Anyone can open a demo session; the checks at
// designation and at demo login miss the sessions already open, which would
// hold the new rights at once.
func (h *UserHandler) notTheDemoAccount(w http.ResponseWriter, id string) bool {
	isDemo, err := demo.IsAccountChecked(h.d.Store, h.d.StoreEnabled, id)
	if err != nil {
		httpx.SendJSONError(w, "Could not check the demo account setting. Try again in a moment.", http.StatusServiceUnavailable)
		return false
	}
	if isDemo {
		httpx.SendJSONError(w, "This is the public demo account. Choose another demo account in the settings before giving it staff rights.", http.StatusConflict)
		return false
	}
	return true
}

type setPermissionsRequest struct {
	CanDeleteServers   bool   `json:"canDeleteServers"`
	CanChangeResources bool   `json:"canChangeResources"`
	SupportTeam        string `json:"supportTeam"`
	reauth.AdminReauthRequest
}

// SetUserPermissions PUT /api/admin/users/{id}/permissions
// Sets per-user capability flags. Admin overrides still apply at the
// EffectivePermissions level — these flags only ever matter for non-admins.
func (h *UserHandler) SetUserPermissionsHandler(w http.ResponseWriter, r *http.Request) {
	if h.d.Store == nil {
		httpx.SendJSONError(w, "Database not connected", 503)
		return
	}
	id, ok := httpx.ParseUserID(w, r)
	if !ok {
		return
	}
	var req setPermissionsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.SendJSONError(w, "Invalid JSON", 400)
		return
	}

	// Deleting servers follows the ROLE, so it is never stored true for a
	// non-admin. Forced here rather than rejected: the screen no longer offers
	// the switch, so a request carrying it is a stale client or a direct API
	// call, and neither is a reason to fail an otherwise valid save.
	//
	// Without this the row would keep claiming a right that
	// ComputeEffectivePermissions no longer grants - a stored value nothing
	// reads, which is how a permissions screen starts lying.
	// A lookup that fails forces it false rather than refusing the save. The
	// conservative direction is the one that grants nothing, and an operator
	// editing the OTHER flags must not be blocked because one read hiccuped -
	// this endpoint used to need no read at all.
	target, terr := h.d.Store.GetUserByID(id)
	if terr != nil || target == nil || !(target.IsAdmin || target.Role == "admin") {
		req.CanDeleteServers = false
	}
	if !reqctx.IsAdmin(r) && (terr != nil || target == nil || !access.MayManageAccount(h.d.Store, h.d.Authz, r, target)) {
		httpx.SendJSONError(w, "You cannot change the permissions of an account with more rights than yours", http.StatusForbidden)
		return
	}
	// mayManageAccount passes on yourself, and the support team decides which
	// tickets a staff member sees: a staff member could move themselves into
	// any team, or through all of them, past the cross-team visibility setting.
	if !reqctx.IsAdmin(r) && reqctx.ActingOnSelf(r, id) {
		httpx.SendJSONError(w, "Your own permissions and support team are set by another administrator", http.StatusForbidden)
		return
	}
	// mayManageAccount compares the team the target is in, not the one asked
	// for: staff could take over a colleague, move them into another team and
	// read that team's tickets as them. Staff place someone only in their own.
	if !reqctx.IsAdmin(r) && req.SupportTeam != "" && req.SupportTeam != target.SupportTeam {
		actorID, _ := r.Context().Value("userID").(string)
		me, err := h.d.Store.GetUserByID(actorID)
		if err != nil || me == nil || me.SupportTeam != req.SupportTeam {
			httpx.SendJSONError(w, "You can only place someone in your own support team", http.StatusForbidden)
			return
		}
	}
	// Resource changes are a right of their own; a delegated users.write must
	// not hand it out, to someone else or to the caller themselves. Only a
	// change from off to on hands it out: the panel re-sends the current value.
	if req.CanChangeResources && !reqctx.IsAdmin(r) && !target.CanChangeResources {
		actorID, _ := r.Context().Value("userID").(string)
		if !access.LoadEffectivePermissions(h.d.Store, h.d.Authz, actorID).CanChangeResources {
			httpx.SendJSONError(w, "You cannot grant resource changes you do not hold", http.StatusForbidden)
			return
		}
	}

	// Only a real change asks for the password: the panel re-sends the current
	// values on every save, and a save that grants nothing is not the thing
	// this guard is for. A target that could not be read counts as changed -
	// the conservative direction, since the alternative is writing flags
	// without proving who asked.
	changed := target == nil ||
		target.CanDeleteServers != req.CanDeleteServers ||
		target.CanChangeResources != req.CanChangeResources ||
		target.SupportTeam != req.SupportTeam
	if changed && !reauth.RequireAdminReauth(w, r, h.d.Store, h.d.ReauthCodes, req.AdminReauthRequest) {
		return
	}

	if err := h.d.Store.SetUserPermissionFlags(id, req.CanDeleteServers, req.CanChangeResources, req.SupportTeam); err != nil {
		httpx.SendJSONError(w, "Failed to update permissions", 500)
		return
	}

	actorID, _ := r.Context().Value("userID").(string)
	audit.LogIdentity(h.d.Store, r, audit.AuditEventUserPermissionsChanged, actorID, id, map[string]interface{}{
		"can_delete_servers":   req.CanDeleteServers,
		"can_change_resources": req.CanChangeResources,
		"support_team":         req.SupportTeam,
	})

	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":            true,
		"canDeleteServers":   req.CanDeleteServers,
		"canChangeResources": req.CanChangeResources,
		"supportTeam":        req.SupportTeam,
	})
}

type setPanelRoleRequest struct {
	PanelRoleID *int     `json:"panelRoleId"`
	GrantCaps   []string `json:"grantCaps"`
	DenyCaps    []string `json:"denyCaps"`
	reauth.AdminReauthRequest
}

// SetUserPanelRoleHandler PUT /api/admin/users/{id}/panel-role
// Assigns (panelRoleId) or clears (panelRoleId=null) the user's level-1 panel
// role and their per-user panel cap grant/deny overrides. Gated at the route
// with RequireCap("panelroles.write"); admin short-circuits. Every override
// cap must be a real PANEL-scope capability, and a non-null panelRoleId must
// reference an existing role. The legacy role/is_admin path is untouched.
func (h *UserHandler) SetUserPanelRoleHandler(w http.ResponseWriter, r *http.Request) {
	if h.d.Store == nil {
		httpx.SendJSONError(w, "Database not connected", 503)
		return
	}
	id, ok := httpx.ParseUserID(w, r)
	if !ok {
		return
	}
	var req setPanelRoleRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.SendJSONError(w, "Invalid JSON", 400)
		return
	}
	// Override caps must be real PANEL-scope caps (validatePanelCaps lives in
	// panel_roles.go, same package).
	if err := access.ValidatePanelCaps(req.GrantCaps); err != nil {
		httpx.SendJSONError(w, err.Error(), 400)
		return
	}
	if err := access.ValidatePanelCaps(req.DenyCaps); err != nil {
		httpx.SendJSONError(w, err.Error(), 400)
		return
	}
	if req.PanelRoleID != nil {
		role, err := h.d.Store.GetPanelRole(*req.PanelRoleID)
		if err != nil || role == nil {
			httpx.SendJSONError(w, "Panel role not found", 404)
			return
		}
	}
	if (req.PanelRoleID != nil || len(req.GrantCaps) > 0) && !h.notTheDemoAccount(w, id) {
		return
	}
	// A panel role is the level-1 grant - panelroles.write alone is effectively
	// full admin - so this asks every time rather than comparing against the
	// current assignment. Unlike the role and flags above, nothing here is
	// re-sent by an unrelated save: this endpoint is called to CHANGE the
	// assignment, and the read it would take to tell a no-op apart is not worth
	// a branch on the one action that hands out panel power.
	if !reauth.RequireAdminReauth(w, r, h.d.Store, h.d.ReauthCodes, req.AdminReauthRequest) {
		return
	}

	if err := h.d.Store.SetUserPanelRole(id, req.PanelRoleID); err != nil {
		httpx.SendJSONError(w, "Failed to set panel role", 500)
		return
	}
	ov := store.CapOverrides{Grant: req.GrantCaps, Deny: req.DenyCaps}
	if err := h.d.Store.SetUserPanelCapOverrides(id, ov); err != nil {
		httpx.SendJSONError(w, "Failed to set overrides", 500)
		return
	}

	actorID, _ := r.Context().Value("userID").(string)
	audit.LogIdentity(h.d.Store, r, audit.AuditEventUserPanelRoleChanged, actorID, id, map[string]interface{}{
		"panel_role_id": req.PanelRoleID,
		"grant_caps":    req.GrantCaps,
		"deny_caps":     req.DenyCaps,
	})

	json.NewEncoder(w).Encode(map[string]interface{}{"success": true})
}

// GetUserPanelRoleHandler GET /api/admin/users/{id}/panel-role
// Reads the user's level-1 panel role id + per-user override caps, symmetric
// with the PUT. Gated at the route with RequireCap("panelroles.read"); admin
// short-circuits. Lets the RolesTab pre-fill the assignment editor.
func (h *UserHandler) GetUserPanelRoleHandler(w http.ResponseWriter, r *http.Request) {
	if h.d.Store == nil {
		httpx.SendJSONError(w, "Database not connected", 503)
		return
	}
	id, ok := httpx.ParseUserID(w, r)
	if !ok {
		return
	}
	roleID, ov, err := h.d.Store.GetUserPanelAuthz(id)
	if err != nil {
		httpx.SendJSONError(w, "User not found", 404)
		return
	}
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":     true,
		"panelRoleId": roleID,
		"grantCaps":   access.CatalogCaps(ov.Grant),
		"denyCaps":    access.CatalogCaps(ov.Deny),
	})
}
