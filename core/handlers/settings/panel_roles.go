package settings

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"

	"github.com/gorilla/mux"

	"dylaris-core/handlers/access"
	"dylaris-core/handlers/audit"
	"dylaris-core/handlers/httpx"
	"dylaris-core/handlers/reauth"
	"dylaris-core/store"
)

// PanelRolesHandler serves the level-1 (staff) panel-role admin surface. Every
// endpoint is gated at the route with
// RequireCap("panelroles.read"/"panelroles.write"/"panelroles.delete");
// admin short-circuits every PANEL cap.
type PanelRolesHandler struct {
	d Deps
}

func NewPanelRolesHandler(d Deps) *PanelRolesHandler {
	return &PanelRolesHandler{d: d}
}

type panelRoleView struct {
	ID           int      `json:"id"`
	Name         string   `json:"name"`
	Capabilities []string `json:"capabilities"`
	IsSystem     bool     `json:"isSystem"`
}

func toPanelRoleView(pr store.PanelRole) panelRoleView {
	return panelRoleView{ID: pr.ID, Name: pr.Name, Capabilities: access.CatalogCaps(pr.Capabilities), IsSystem: pr.IsSystem}
}

func parsePanelRoleID(w http.ResponseWriter, r *http.Request) (int, bool) {
	id, err := strconv.Atoi(mux.Vars(r)["id"])
	if err != nil || id <= 0 {
		httpx.SendJSONError(w, "Invalid role ID", http.StatusBadRequest)
		return 0, false
	}
	return id, true
}

type panelRoleRequest struct {
	Name         string   `json:"name"`
	Capabilities []string `json:"capabilities"`
	// Read by the update only: a new role is held by nobody.
	reauth.AdminReauthRequest
}

// ListPanelRoles GET /api/admin/panel-roles - the level-1 staff roles and
// their capabilities.
func (h *PanelRolesHandler) ListPanelRoles(w http.ResponseWriter, r *http.Request) {
	if h.d.Store == nil {
		httpx.SendJSONError(w, "Database not connected", 503)
		return
	}
	roles, err := h.d.Store.ListPanelRoles()
	if err != nil {
		httpx.SendJSONError(w, "Failed to list panel roles", 500)
		return
	}
	views := make([]panelRoleView, 0, len(roles))
	for _, pr := range roles {
		views = append(views, toPanelRoleView(pr))
	}
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "roles": views})
}

type panelAssignmentView struct {
	UserID      string   `json:"userId"`
	PanelRoleID *int     `json:"panelRoleId"`
	GrantCaps   []string `json:"grantCaps"`
	DenyCaps    []string `json:"denyCaps"`
}

// ListPanelAssignments GET /api/admin/panel-roles/assignments - who holds a
// panel role or a per-user override, all of them at once.
//
// It exists because the only way to read this was one user at a time, so the
// Roles screen could show a person's panel role only after somebody clicked
// them. It listed the LEGACY role in that column instead, which is a different
// concept - the button beside it edited the panel role, and the two disagreed
// on every staff member.
//
// Under panelroles.read rather than hung off /users deliberately. /users runs
// under users.read, and who has which privileges is a different question from
// who has an account: a reader allowed to list people should not learn the
// privilege map for free. It returns ids only, so it cannot be used to
// enumerate accounts either.
func (h *PanelRolesHandler) ListPanelAssignments(w http.ResponseWriter, r *http.Request) {
	if h.d.Store == nil {
		httpx.SendJSONError(w, "Database not connected", 503)
		return
	}
	assignments, err := h.d.Store.ListUserPanelAssignments()
	if err != nil {
		httpx.SendJSONError(w, "Failed to list panel role assignments", 500)
		return
	}
	views := make([]panelAssignmentView, 0, len(assignments))
	for _, a := range assignments {
		views = append(views, panelAssignmentView{
			UserID:      a.UserID,
			PanelRoleID: a.PanelRoleID,
			GrantCaps:   access.CatalogCaps(a.CapOverrides.Grant),
			DenyCaps:    access.CatalogCaps(a.CapOverrides.Deny),
		})
	}
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "assignments": views})
}

// CreatePanelRole POST /api/admin/panel-roles - adds a staff role. A duplicate
// name answers 409 with that reason rather than a bare 500.
func (h *PanelRolesHandler) CreatePanelRole(w http.ResponseWriter, r *http.Request) {
	if h.d.Store == nil {
		httpx.SendJSONError(w, "Database not connected", 503)
		return
	}
	var req panelRoleRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.SendJSONError(w, "Invalid JSON", 400)
		return
	}
	if req.Name == "" {
		httpx.SendJSONError(w, "Name is required", 400)
		return
	}
	if err := access.ValidatePanelCaps(req.Capabilities); err != nil {
		httpx.SendJSONError(w, err.Error(), 400)
		return
	}
	actorID, _ := r.Context().Value("userID").(string)
	var createdBy *string
	if actorID != "" {
		createdBy = &actorID
	}
	id, err := h.d.Store.CreatePanelRole(req.Name, req.Capabilities, createdBy)
	if err != nil {
		// The dominant failure is the UNIQUE(name) violation; surface it as a
		// conflict with a clear message rather than a bare 500.
		httpx.SendJSONError(w, "Failed to create panel role (the name may already be in use)", 409)
		return
	}
	audit.LogIdentity(h.d.Store, r, audit.AuditEventPanelRoleCreated, actorID, "", map[string]interface{}{
		"role_id": id, "name": req.Name, "capabilities": access.NormalizeCaps(req.Capabilities),
	})
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"role":    panelRoleView{ID: id, Name: req.Name, Capabilities: access.NormalizeCaps(req.Capabilities), IsSystem: false},
	})
}

// UpdatePanelRole PATCH /api/admin/panel-roles/{id} - renames a staff role and
// replaces its capability set.
func (h *PanelRolesHandler) UpdatePanelRole(w http.ResponseWriter, r *http.Request) {
	if h.d.Store == nil {
		httpx.SendJSONError(w, "Database not connected", 503)
		return
	}
	id, ok := parsePanelRoleID(w, r)
	if !ok {
		return
	}
	var req panelRoleRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.SendJSONError(w, "Invalid JSON", 400)
		return
	}
	if req.Name == "" {
		httpx.SendJSONError(w, "Name is required", 400)
		return
	}
	if err := access.ValidatePanelCaps(req.Capabilities); err != nil {
		httpx.SendJSONError(w, err.Error(), 400)
		return
	}
	existing, err := h.d.Store.GetPanelRole(id)
	if err != nil || existing == nil {
		httpx.SendJSONError(w, "Panel role not found", 404)
		return
	}
	if existing.IsSystem {
		httpx.SendJSONError(w, "System roles cannot be edited", 403)
		return
	}
	// An added capability reaches everybody who holds the role at once, which is
	// the grant SetUserPanelRoleHandler asks the password for. A rename or a
	// removal grants nothing.
	for _, c := range req.Capabilities {
		if slices.Contains(existing.Capabilities, c) {
			continue
		}
		if !reauth.RequireAdminReauth(w, r, h.d.Store, h.d.ReauthCodes, req.AdminReauthRequest) {
			return
		}
		break
	}
	if err := h.d.Store.UpdatePanelRole(id, req.Name, req.Capabilities); err != nil {
		httpx.SendJSONError(w, "Failed to update panel role", 500)
		return
	}
	actorID, _ := r.Context().Value("userID").(string)
	audit.LogIdentity(h.d.Store, r, audit.AuditEventPanelRoleUpdated, actorID, "", map[string]interface{}{
		"role_id": id, "name": req.Name, "previous_name": existing.Name,
		"capabilities": access.NormalizeCaps(req.Capabilities), "previous_capabilities": access.NormalizeCaps(existing.Capabilities),
	})
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"role":    panelRoleView{ID: id, Name: req.Name, Capabilities: access.NormalizeCaps(req.Capabilities), IsSystem: false},
	})
}

// DeletePanelRole DELETE /api/admin/panel-roles/{id} - deletes a staff role.
// System roles are refused with 403; an unknown id is 404.
func (h *PanelRolesHandler) DeletePanelRole(w http.ResponseWriter, r *http.Request) {
	if h.d.Store == nil {
		httpx.SendJSONError(w, "Database not connected", 503)
		return
	}
	id, ok := parsePanelRoleID(w, r)
	if !ok {
		return
	}
	existing, err := h.d.Store.GetPanelRole(id)
	if err != nil || existing == nil {
		httpx.SendJSONError(w, "Panel role not found", 404)
		return
	}
	if existing.IsSystem {
		httpx.SendJSONError(w, "System roles cannot be deleted", 403)
		return
	}
	if err := h.d.Store.DeletePanelRole(id); err != nil {
		httpx.SendJSONError(w, "Failed to delete panel role", 500)
		return
	}
	actorID, _ := r.Context().Value("userID").(string)
	audit.LogIdentity(h.d.Store, r, audit.AuditEventPanelRoleDeleted, actorID, "", map[string]interface{}{
		"role_id": id, "name": existing.Name, "capabilities": access.NormalizeCaps(existing.Capabilities),
	})
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true})
}
