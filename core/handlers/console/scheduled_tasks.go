package console

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"dylaris-core/authz"
	"dylaris-core/handlers/httpx"
	"dylaris-core/models"
	"dylaris-core/services"

	"github.com/gorilla/mux"
)

// ScheduledTasksHandler exposes per-server cron task CRUD. Access is enforced
// by the RequireCap chokepoint in routes.go (schedule.read/write/delete).

type ScheduledTasksHandler struct {
	d Deps
}

func NewScheduledTasksHandler(d Deps) *ScheduledTasksHandler {
	return &ScheduledTasksHandler{d: d}
}

type scheduledTaskRequest struct {
	Name         string `json:"name"`
	TaskType     string `json:"taskType"`
	ScheduleCron string `json:"scheduleCron"`
	Payload      string `json:"payload"`
	Enabled      *bool  `json:"enabled,omitempty"`
	// Timezone: IANA zone the schedule is read in. Empty on create means the
	// server's zone; empty on a patch keeps the task's.
	Timezone string `json:"timezone,omitempty"`
}

// Task types pinned to restart + say. RCON-via-cron was considered but kept
// out: external API keys + the panel RCON tab already cover scheduled-RCON use
// cases without a third execution path.
var validTaskTypes = map[string]bool{"restart": true, "say": true}

const (
	scheduledTaskMaxName    = 128
	scheduledTaskMaxPayload = 512
)

// capForTaskType names the capability a task's EXECUTION needs, which is not
// the same thing as the capability to manage the schedule.
//
// A "restart" task restarts the server and a "say" task writes a command on its
// console, so schedule.write on its own was power.restart and console.send
// under another name. Measured on production: an account refused
// POST /power {"action":"restart"} and POST /console/command with 403 saved a
// minutely restart task, the server restarted a minute later with the run
// recorded "ok", and the same account's "say" task reached the live console.
//
// An unknown type returns "": validateTaskFields already refuses those, and a
// new type with no entry here would otherwise be refused for everyone.
func capForTaskType(taskType string) string {
	switch taskType {
	case "restart":
		return "power.restart"
	case "say":
		return "console.send"
	}
	return ""
}

// refuseWithoutTaskCap answers the request when the caller may edit the
// schedule but not run this kind of task, and reports whether it did. The
// resulting task type is what matters, so Update calls it with the patched
// value rather than the request's.
//
// Fails CLOSED with no resolver: this is an authorization check, and Core
// always has one.
func (h *ScheduledTasksHandler) refuseWithoutTaskCap(w http.ResponseWriter, r *http.Request, serverID int, taskType string) bool {
	capID := capForTaskType(taskType)
	if capID == "" {
		return false
	}
	if h.d.Authz == nil {
		httpx.SendJSONError(w, "Authorization check failed", http.StatusInternalServerError)
		return true
	}
	res, err := h.d.Authz.Resolve(authz.IdentityFromContext(r.Context()), serverID)
	if err != nil || !res.HasCap(capID) {
		httpx.SendJSONError(w, "This task needs "+capID+", which you do not hold on this server",
			http.StatusForbidden)
		return true
	}
	return false
}

// normalizeTaskName and normalizeTaskPayload are the ONE place either field is
// cleaned. They exist because Create did all of this inline and Update did none
// of it - it only TrimSpace'd the payload - so a PATCH could store what a POST
// refuses.
//
// The payload becomes "say " + payload on the server's stdin queue, so an
// embedded newline is a second console command. Today the log-shipper strips
// CR/LF again before writing to the JVM's stdin, which is what kept the PATCH
// gap from being a live console-command injection for anyone holding
// schedule.write but not console.send. That is one line in a different service
// standing between a stored payload and command execution; the value must not
// carry a newline in the first place.
func normalizeTaskPayload(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r", ""), "\n", "")
	return strings.TrimSpace(s)
}

func normalizeTaskName(s string) string {
	return strings.TrimSpace(s)
}

// validateTaskFields runs the checks both Create and Update need, against the
// already-normalized values. Returns "" when the task is acceptable.
func validateTaskFields(name, taskType, payload string) string {
	if len(name) > scheduledTaskMaxName {
		return "Name too long (max 128 characters)"
	}
	if len(payload) > scheduledTaskMaxPayload {
		return "Payload too long (max 512 characters)"
	}
	if !validTaskTypes[taskType] {
		return "Unsupported task type"
	}
	// A task flipped to "say" with nothing to say errors on every tick forever.
	// Create refuses it; Update could reach it by changing only the type.
	if taskType == "say" && payload == "" {
		return "Payload (message) required for 'say' task"
	}
	return ""
}

// List GET /api/servers/{id}/scheduled-tasks - the cron tasks configured on
// one server.
func (h *ScheduledTasksHandler) List(w http.ResponseWriter, r *http.Request) {
	serverID, _ := strconv.Atoi(mux.Vars(r)["id"])
	tasks, err := h.d.Store.ListScheduledTasksByServer(serverID)
	if err != nil {
		httpx.SendJSONError(w, "Failed to load tasks", http.StatusInternalServerError)
		return
	}
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"tasks":   tasks,
	})
}

// Create POST /api/servers/{id}/scheduled-tasks - adds a cron task. The server
// is resolved first so an unknown id is 404: left to the insert, the server_id
// foreign key would surface as a 500 for what is plainly a missing server.
func (h *ScheduledTasksHandler) Create(w http.ResponseWriter, r *http.Request) {
	serverID, _ := strconv.Atoi(mux.Vars(r)["id"])
	// Without this the INSERT is what rejects an unknown server, via the
	// server_id foreign key, and the caller gets a 500 "Failed to create task"
	// for what is plainly a 404. Update and Delete already resolve the task
	// first, so Create was the only entry point left without the check; the
	// sibling handlers (tabs, backup jobs, members) all answer 404 here.
	srv, err := h.d.Store.GetServerByID(serverID)
	if err != nil {
		httpx.SendJSONError(w, "Server not found", http.StatusNotFound)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, httpx.SmallJSONBodyLimit)
	var req scheduledTaskRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.SendJSONError(w, "Invalid JSON", http.StatusBadRequest)
		return
	}
	req.Name = normalizeTaskName(req.Name)
	req.ScheduleCron = strings.TrimSpace(req.ScheduleCron)
	req.Payload = normalizeTaskPayload(req.Payload)
	if msg := validateTaskFields(req.Name, req.TaskType, req.Payload); msg != "" {
		httpx.SendJSONError(w, msg, http.StatusBadRequest)
		return
	}
	if h.refuseWithoutTaskCap(w, r, serverID, req.TaskType) {
		return
	}
	tz := strings.TrimSpace(req.Timezone)
	if tz == "" {
		tz = srv.Timezone
	}
	if tz == "" {
		tz = "UTC"
	}
	if !services.ValidTimezone(tz) {
		httpx.SendJSONError(w, "Unknown time zone", http.StatusBadRequest)
		return
	}
	next, err := services.ComputeNextRunIn(req.ScheduleCron, tz, time.Now().UTC())
	if err != nil {
		httpx.SendJSONError(w, "Invalid cron expression", http.StatusBadRequest)
		return
	}
	if h.refuseIfScheduledTaskLimitReached(w, serverID) {
		return
	}

	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	userID, _ := r.Context().Value("userID").(string)
	var createdBy *string
	if userID != "" {
		v := userID
		createdBy = &v
	}

	t := &models.ScheduledTask{
		ServerID:     serverID,
		Name:         req.Name,
		TaskType:     req.TaskType,
		ScheduleCron: req.ScheduleCron,
		Timezone:     tz,
		Payload:      req.Payload,
		Enabled:      enabled,
		NextRun:      &next,
		CreatedBy:    createdBy,
	}
	id, err := h.d.Store.CreateScheduledTask(t)
	if err != nil {
		httpx.SendJSONError(w, "Failed to create task", http.StatusInternalServerError)
		return
	}
	created, _ := h.d.Store.GetScheduledTask(id)
	if created == nil {
		t.ID = id
		created = t
	}

	h.d.Events.Publish(r.Context(), "scheduled_tasks.changed", nil)

	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"task":    created,
	})
}

// Update PATCH /api/servers/{id}/scheduled-tasks/{taskId} - edits a cron task
// belonging to the server in the path.
func (h *ScheduledTasksHandler) Update(w http.ResponseWriter, r *http.Request) {
	serverID, _ := strconv.Atoi(mux.Vars(r)["id"])
	taskID, _ := strconv.Atoi(mux.Vars(r)["taskId"])
	existing, err := h.d.Store.GetScheduledTask(taskID)
	if err != nil || existing == nil || existing.ServerID != serverID {
		httpx.SendJSONError(w, "Task not found", http.StatusNotFound)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, httpx.SmallJSONBodyLimit)
	var req scheduledTaskRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.SendJSONError(w, "Invalid JSON", http.StatusBadRequest)
		return
	}
	// Create trims the schedule and Update did not, so a PATCH stored one with
	// padding a POST would have cleaned.
	req.ScheduleCron = strings.TrimSpace(req.ScheduleCron)
	// A patch that only switches the task OFF carries out nothing, so it does
	// not need the right to perform the task's action. Without this, a delegate
	// holding schedule.write but not power.restart could not pause the owner's
	// restart task, only delete it (and only with schedule.delete).
	onlyDisabling := req.Enabled != nil && !*req.Enabled &&
		req.Name == "" && req.TaskType == "" && req.Payload == "" && req.ScheduleCron == "" && req.Timezone == ""
	// Apply the patch onto a copy first, then validate the RESULT with the same
	// rules Create uses. Validating the request alone would miss the combination
	// that only a patch can reach - changing taskType to "say" while leaving the
	// existing empty payload in place.
	if req.Name != "" {
		existing.Name = normalizeTaskName(req.Name)
	}
	if req.TaskType != "" {
		existing.TaskType = req.TaskType
	}
	if req.Payload != "" {
		existing.Payload = normalizeTaskPayload(req.Payload)
	}
	if msg := validateTaskFields(existing.Name, existing.TaskType, existing.Payload); msg != "" {
		httpx.SendJSONError(w, msg, http.StatusBadRequest)
		return
	}
	// The PATCHED type, not the request's: changing a "say" task into a
	// "restart" one is how schedule.write would otherwise still reach a power
	// action, and a patch that leaves the type alone must still not let someone
	// who lost the capability re-enable the task.
	if !onlyDisabling && h.refuseWithoutTaskCap(w, r, serverID, existing.TaskType) {
		return
	}
	wasEnabled := existing.Enabled
	if req.Enabled != nil {
		existing.Enabled = *req.Enabled
	}
	// next_run is written only when this PATCH changes when the task runs. The
	// executor claims a due run by moving next_run on; writing back the value
	// read above would undo that claim and fire the task a second time.
	nextRunChanged := false
	tz := strings.TrimSpace(req.Timezone)
	if tz != "" && !services.ValidTimezone(tz) {
		httpx.SendJSONError(w, "Unknown time zone", http.StatusBadRequest)
		return
	}
	if (req.ScheduleCron != "" && req.ScheduleCron != existing.ScheduleCron) || (tz != "" && tz != existing.Timezone) {
		if req.ScheduleCron != "" {
			existing.ScheduleCron = req.ScheduleCron
		}
		if tz != "" {
			existing.Timezone = tz
		}
		next, err := services.ComputeNextRunIn(existing.ScheduleCron, existing.Timezone, time.Now().UTC())
		if err != nil {
			httpx.SendJSONError(w, "Invalid cron expression", http.StatusBadRequest)
			return
		}
		existing.NextRun = &next
		nextRunChanged = true
	}
	// Re-enabling always computes afresh: a row disabled by an older Core can
	// still hold a past next_run and would fire the moment it was switched on.
	if existing.Enabled && !nextRunChanged && (!wasEnabled || existing.NextRun == nil) {
		next, err := services.ComputeNextRunIn(existing.ScheduleCron, existing.Timezone, time.Now().UTC())
		if err != nil {
			// One an older Core stored that can never run: the executor would
			// only switch it off again.
			httpx.SendJSONError(w, "Invalid cron expression", http.StatusBadRequest)
			return
		}
		existing.NextRun = &next
		nextRunChanged = true
	}
	if !existing.Enabled {
		existing.NextRun = nil
		nextRunChanged = true
	}
	if err := h.d.Store.UpdateScheduledTask(existing, nextRunChanged); err != nil {
		httpx.SendJSONError(w, "Failed to save task", http.StatusInternalServerError)
		return
	}

	h.d.Events.Publish(r.Context(), "scheduled_tasks.changed", nil)

	updated, _ := h.d.Store.GetScheduledTask(taskID)
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"task":    updated,
	})
}

// Delete DELETE /api/servers/{id}/scheduled-tasks/{taskId} - removes a cron
// task belonging to the server in the path.
func (h *ScheduledTasksHandler) Delete(w http.ResponseWriter, r *http.Request) {
	serverID, _ := strconv.Atoi(mux.Vars(r)["id"])
	taskID, _ := strconv.Atoi(mux.Vars(r)["taskId"])
	existing, err := h.d.Store.GetScheduledTask(taskID)
	if err != nil || existing == nil || existing.ServerID != serverID {
		httpx.SendJSONError(w, "Task not found", http.StatusNotFound)
		return
	}
	if err := h.d.Store.DeleteScheduledTask(taskID); err != nil {
		httpx.SendJSONError(w, "Failed to delete", http.StatusInternalServerError)
		return
	}

	h.d.Events.Publish(r.Context(), "scheduled_tasks.changed", nil)

	json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

// ValidateCron POST /api/scheduled-tasks/validate — used by the panel to
// preview the next-run timestamp for a cron string before the user saves.
// No server scope here — the cron preview is a pure transform with no
// side effects. Body: {scheduleCron}. Response: {success, valid, nextRun}.
func (h *ScheduledTasksHandler) ValidateCron(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ScheduleCron string `json:"scheduleCron"`
		Timezone     string `json:"timezone"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, httpx.SmallJSONBodyLimit)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.SendJSONError(w, "Invalid JSON", http.StatusBadRequest)
		return
	}
	tz := strings.TrimSpace(req.Timezone)
	if tz == "" {
		tz = "UTC"
	}
	next, err := services.ComputeNextRunIn(strings.TrimSpace(req.ScheduleCron), tz, time.Now().UTC())
	if err != nil {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": true,
			"valid":   false,
			"error":   err.Error(),
		})
		return
	}
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"valid":   true,
		"nextRun": next,
	})
}

// refuseIfScheduledTaskLimitReached answers the request when the server already
// holds as many tasks as it may, and reports whether it did. Checked on create
// only: lowering the cap disables nothing, the tasks over it keep running.
func (h *ScheduledTasksHandler) refuseIfScheduledTaskLimitReached(w http.ResponseWriter, serverID int) bool {
	limit := services.ScheduledTaskLimit(h.d.Store)
	if limit == nil {
		return false
	}
	existing, err := h.d.Store.ListScheduledTasksByServer(serverID)
	if err != nil {
		// A cap nobody can evaluate must not quietly pass.
		httpx.SendJSONError(w, "Could not count this server's scheduled tasks", http.StatusInternalServerError)
		return true
	}
	if !services.AtOrOver(limit, int64(len(existing))) {
		return false
	}
	httpx.SendJSONError(w, fmt.Sprintf("Scheduled task limit reached (%d per server). Remove a task, or change the limit in Settings → Servers.", *limit),
		http.StatusBadRequest)
	return true
}
