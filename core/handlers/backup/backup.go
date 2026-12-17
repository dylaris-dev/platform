package backup

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"dylaris-core/handlers/guard"
	"dylaris-core/handlers/nodeops"

	"dylaris-core/authz"
	"dylaris-core/handlers/httpx"
	"dylaris-core/models"
	"dylaris-core/services"
	backupstorage "dylaris-core/storage/backup"
	"dylaris-core/store"

	"dylaris-pkg/validate"
	pbNode "dylaris-proto/node"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
)

// validSubServer rejects a backup job's sub-server name that is not a plain
// directory name.
//
// The value reaches the Node as-is and is filepath.Join'ed onto the server's
// data directory there, and Join CLEANS rather than confines: a "../.." walks
// out of the server root, so an unchecked name turns a backup into an archive
// of whatever the node process can read, and a restore into a write outside the
// server. The name is decoded straight from the request body into models.BackupJob
// (only ID/ServerID/schedule are forced), so it is caller-controlled.
// validate.IsSubServerName is the same rule the console handlers already apply
// to this exact parameter.
func validSubServer(w http.ResponseWriter, sub *string) bool {
	if sub == nil || *sub == "" {
		return true // NULL / empty means the whole container, which is a valid job
	}
	if !validate.IsSubServerName(*sub) {
		httpx.SendJSONError(w, "Invalid sub-server name", http.StatusBadRequest)
		return false
	}
	return true
}

// errBackupQuotaReached marks the two quota refusals in startBackupRun so the
// HTTP layer can answer 409 instead of 500. Sentinel rather than a string
// match on the message, since both messages embed live figures.
var errBackupQuotaReached = errors.New("backup quota reached")

// errBackupAlreadyRunning refuses a trigger while a backup of the server is in
// progress.
var errBackupAlreadyRunning = errors.New("a backup of this server is already running")

// errServerMoving refuses a trigger while the server is being moved; also 409.
var errServerMoving = errors.New("the server is being moved; back it up once the move has finished")

// backupQuotaRefusal renders one of the two quota refusals.
//
// A cap of ZERO is a different situation from a quota that filled up, and the
// generic wording is unfollowable there: deleting old backups frees nothing
// when the allowance is none. It is also a state an install reaches without
// meaning to - the limit convention made 0 a real cap where it used to mean
// unlimited - and the old message rendered it as "(0 / 0 GB used) - delete old
// backups", which reads as a fault rather than as a setting somebody can
// change. MEASURED in production: a stored platform quota of 0 refused every
// backup for every tenant holding no entitlement, with that message.
//
// scope names whose budget it is (the R2 one is the tenant's, the node-local
// one is this server's); raise says where the number lives.
func backupQuotaRefusal(usedBytes, quotaBytes int64, scope, raise string) error {
	const gb = 1024 * 1024 * 1024
	if quotaBytes == 0 {
		return fmt.Errorf("%w - the backup storage allowance%s is 0 GB, so no backup can be stored: %s",
			errBackupQuotaReached, scope, raise)
	}
	return fmt.Errorf("%w (%.1f / %.1f GB used%s) - delete old backups or %s",
		errBackupQuotaReached, float64(usedBytes)/gb, float64(quotaBytes)/gb, scope, raise)
}

type BackupHandler struct {
	d Deps
}

func NewBackupHandler(d Deps) *BackupHandler {
	return &BackupHandler{d: d}
}

// ───────────── Storages (PANEL settings.read/write) ─────────────
// Platform-shared storage-provider configs; gated at the route via RequireCap
// (routes.go), not in-handler. Admin still passes via the resolver's admin
// short-circuit; a panel-role holder of settings.* also passes.

// ListStorages GET /api/backup-storages - every configured backup target, with
// the S3 secret stripped from each row so a settings.read holder cannot
// harvest backup credentials out of a list.
func (h *BackupHandler) ListStorages(w http.ResponseWriter, r *http.Request) {
	storages, err := h.d.Store.ListBackupStorages()
	if err != nil {
		httpx.SendJSONError(w, "Database error", 500)
		return
	}
	if storages == nil {
		storages = []models.BackupStorage{}
	}
	// Never return the s3 secret. A settings.read holder could otherwise
	// harvest every backup credential straight from this list.
	for i := range storages {
		storages[i] = redactBackupStorageSecret(storages[i])
	}
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "storages": storages})
}

// validBackupProvider mirrors the switch in storage/backup/factory.go:Open.
// Adding a provider requires a conscious change in BOTH places. Without this
// allowlist a typo persists to backup_storages and only fails much later at
// backup.Open, which is exactly what would make "core-storage" and
// "corestorage" indistinguishable to an operator.
//
// NOTE: this is an input allowlist, not an authorization boundary.
// BackupConfig.Mode governs what the PANEL offers; the API accepts any
// allowlisted provider regardless of Mode, exactly as it does today for the
// existing three.
func validBackupProvider(p string) bool {
	switch p {
	case "local", "shared", "s3", "node-local", "core-storage", "connection":
		return true
	}
	return false
}

// CreateStorage POST /api/backup-storages - adds a backup target. The provider
// must be one of shared, s3, node-local, core-storage or connection, and a
// duplicate name is 409.
func (h *BackupHandler) CreateStorage(w http.ResponseWriter, r *http.Request) {
	var req models.BackupStorage
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.SendJSONError(w, "Invalid JSON", 400)
		return
	}
	if req.Name == "" || req.Provider == "" {
		httpx.SendJSONError(w, "name and provider are required", 400)
		return
	}
	// A platform storage: an ownerId in the body would file it into a tenant's
	// account, with a provider the tenant guard does not cover.
	req.OwnerID = nil
	if !validBackupProvider(req.Provider) {
		httpx.SendJSONError(w, "invalid provider (expected shared, s3, node-local, core-storage or connection)", 400)
		return
	}
	if err := validateBackupStorageEndpoint(req); err != nil {
		httpx.SendJSONError(w, err.Error(), 400)
		return
	}
	id, err := h.d.Store.CreateBackupStorage(&req)
	if err != nil {
		if errors.Is(err, store.ErrNameTaken) {
			httpx.SendJSONError(w, "A backup storage with that name already exists", 409)
			return
		}
		httpx.SendJSONError(w, err.Error(), 500)
		return
	}
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "id": id})
}

// UpdateStorage PATCH /api/backup-storages/{id} - edits a backup target; an
// unknown id is 404.
func (h *BackupHandler) UpdateStorage(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(mux.Vars(r)["id"])
	if err != nil {
		httpx.SendJSONError(w, "Invalid ID", 400)
		return
	}
	var req models.BackupStorage
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.SendJSONError(w, "Invalid JSON", 400)
		return
	}
	req.ID = id
	existing, ok := h.platformStorage(w, id)
	if !ok {
		return
	}
	if !validBackupProvider(req.Provider) {
		httpx.SendJSONError(w, "invalid provider (expected shared, s3, node-local, core-storage or connection)", 400)
		return
	}
	if err := validateBackupStorageEndpoint(req); err != nil {
		httpx.SendJSONError(w, err.Error(), 400)
		return
	}
	// The panel edits with the secret redacted, so an update normally carries no
	// secret. Backfill the stored one unless a new value was submitted, or the
	// edit would silently wipe the credential - but only while the edit leaves
	// the secret pointed at the same endpoint, bucket and access key. Changing
	// any of those without supplying a secret is refused rather than merged; see
	// mergeBackupStorageSecret.
	merged, merr := mergeBackupStorageSecret(req, existing)
	if merr != nil {
		httpx.SendJSONError(w, merr.Error(), 400)
		return
	}
	req = merged
	if h.refuseInUseLocationMove(w, req, existing) {
		return
	}
	// A platform row stays one: the body's ownerId would otherwise move it, and
	// a nil one is what clearOtherDefaults reads as "the platform's default".
	req.OwnerID = nil
	if err := h.d.Store.UpdateBackupStorage(&req); err != nil {
		switch {
		case errors.Is(err, store.ErrNameTaken):
			httpx.SendJSONError(w, "A backup storage with that name already exists", 409)
		case errors.Is(err, sql.ErrNoRows):
			httpx.SendJSONError(w, "Backup storage not found", 404)
		default:
			httpx.SendJSONError(w, err.Error(), 500)
		}
		return
	}
	json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

// refuseInUseLocationMove answers 409 when next moves where existing keeps its
// archives while runs or jobs still name it, the rule a delete already follows.
// A changed prefix or bucket made every recorded backup unfindable: downloads
// and restores failed, and retention "deleted" keys that were not there (a
// missing key deletes as success) while the real objects stayed under the old
// location, billed, with nothing left that names them. Admin and tenant edits
// both go through here.
func (h *BackupHandler) refuseInUseLocationMove(w http.ResponseWriter, next models.BackupStorage, existing *models.BackupStorage) bool {
	if backupStorageLocation(next) == backupStorageLocation(*existing) {
		return false
	}
	inUse, err := h.d.Store.BackupStorageInUse(existing.ID)
	if err != nil {
		httpx.SendJSONError(w, "Could not check what uses this storage", 500)
		return true
	}
	if inUse {
		httpx.SendJSONError(w, "Backups or schedules still use this storage, so where it stores them cannot change. Add a new storage for the new location and point the schedules at it.", http.StatusConflict)
		return true
	}
	return false
}

// backupStorageLocation is what decides where a storage's archives are: the
// provider and the location fields of its config. Credentials and display
// fields may change freely.
func backupStorageLocation(s models.BackupStorage) string {
	var c struct {
		Endpoint     string `json:"endpoint"`
		Bucket       string `json:"bucket"`
		Prefix       string `json:"prefix"`
		BasePath     string `json:"basePath"`
		ConnectionID int    `json:"connectionId"`
	}
	_ = json.Unmarshal(s.Config, &c)
	return fmt.Sprintf("%s|%s|%s|%s|%s|%d", s.Provider, strings.TrimRight(c.Endpoint, "/"), c.Bucket, strings.Trim(c.Prefix, "/"), c.BasePath, c.ConnectionID)
}

// DeleteStorage DELETE /api/backup-storages/{id} - removes a backup target.
func (h *BackupHandler) DeleteStorage(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(mux.Vars(r)["id"])
	if err != nil {
		httpx.SendJSONError(w, "Invalid ID", 400)
		return
	}
	if _, ok := h.platformStorage(w, id); !ok {
		return
	}
	if err := h.d.Store.DeleteBackupStorage(id); err != nil {
		if errors.Is(err, store.ErrStorageInUse) {
			httpx.SendJSONError(w, "Backups or backup schedules still use this storage. Move the schedules to another storage first; it can be deleted once the backups stored on it are deleted or have aged out under retention.", 409)
			return
		}
		httpx.SendJSONError(w, err.Error(), 500)
		return
	}
	json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

// platformStorage loads a PLATFORM storage for the admin routes. A tenant's
// own row answers 404 here exactly as an unknown id does: ListStorages never
// shows one, and editing it from here could turn it into a provider the
// tenant guard does not cover or clear the platform default.
func (h *BackupHandler) platformStorage(w http.ResponseWriter, id int) (*models.BackupStorage, bool) {
	bs, err := h.d.Store.GetBackupStorage(id)
	if err != nil || bs == nil || bs.OwnerID != nil {
		httpx.SendJSONError(w, "Backup storage not found", 404)
		return nil, false
	}
	return bs, true
}

// TestStorage POST /api/backup-storages/{id}/test — round-trip put/get/delete
// a tiny object to confirm credentials and bucket access, then, on object
// storage, a multipart upload through presigned part URLs, the way nodes upload.
func (h *BackupHandler) TestStorage(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(mux.Vars(r)["id"])
	if err != nil {
		httpx.SendJSONError(w, "Invalid ID", 400)
		return
	}
	storage, ok := h.platformStorage(w, id)
	if !ok {
		return
	}
	// Does the endpoint answer at all, before anything is signed. Without this
	// step a wrong endpoint and a wrong secret arrive as the same failure, and
	// the secret is what an operator retypes first - see services/conncheck.go.
	//
	// Skipped for a tenant's own bucket: this dial is unguarded, and the
	// endpoint is one a tenant typed. Open dials it through netguard below.
	if host, port, ok := services.HostPortFromEndpoint(backupStorageEndpoint(*storage)); ok && !backupstorage.TenantEndpoint(storage) {
		if reach := services.Reachable(r.Context(), host, port); !reach.OK {
			json.NewEncoder(w).Encode(map[string]interface{}{
				"success": false, "stage": reach.Stage, "message": reach.Message,
			})
			return
		}
	}
	provider, err := backupstorage.Open(r.Context(), storage, h.backupDeps())
	if err != nil {
		check := services.ClassifyStorageFailure(err.Error())
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false, "stage": check.Stage, "message": check.Message,
		})
		return
	}
	// Round-trip put/read-back/delete: a backend that accepts a write but hands
	// back different or no bytes is broken, and put-then-delete alone reported it
	// as green.
	if ok, msg := probeBackupStorage(r.Context(), provider); !ok {
		check := services.ClassifyStorageFailure(msg)
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false, "stage": check.Stage, "message": check.Message,
		})
		return
	}
	// Not passed through ClassifyStorageFailure: the round trip above has just
	// succeeded with the same credentials, so a 403 here is not a wrong key, and
	// that function would say it is.
	probeClient := multipartProbeClient
	if backupstorage.TenantEndpoint(storage) {
		probeClient = tenantMultipartProbeClient
	}
	multipart := probeBackupMultipart(r.Context(), provider, probeClient)
	if multipart.applicable && multipart.failedStep != "" {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false, "stage": services.StageRejected, "message": multipart.message(),
		})
		return
	}
	// A local/shared path on the container's own filesystem passes every probe
	// yet loses every archive on the next container recreation. Report that as a
	// warning riding along with success, never as a plain green result.
	if warning := backupStorageEphemeralWarning(storage); warning != "" {
		json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "warning": warning})
		return
	}
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true, "message": "Connection OK: write, read and delete all succeeded. " + multipart.message(),
	})
}

// ───────────── Jobs ─────────────

// ListJobs GET /api/servers/{id}/backup-jobs - the backup schedules configured
// for one server.
func (h *BackupHandler) ListJobs(w http.ResponseWriter, r *http.Request) {
	serverID, srv, ok := h.resolveServer(w, r)
	if !ok {
		return
	}
	_ = srv
	jobs, err := h.d.Store.ListBackupJobs(serverID)
	if err != nil {
		httpx.SendJSONError(w, "Database error", 500)
		return
	}
	kept, err := h.d.Store.BackupKeptByJob(serverID)
	if err != nil {
		httpx.SendJSONError(w, "Database error", 500)
		return
	}
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "jobs": backupJobViews(jobs, kept)})
}

// backupJobView is a job plus what it currently keeps, so the backups page can
// show count and size without listing every run.
type backupJobView struct {
	models.BackupJob
	store.BackupJobKept
}

func backupJobViews(jobs []models.BackupJob, kept map[int]store.BackupJobKept) []backupJobView {
	out := make([]backupJobView, 0, len(jobs))
	for _, j := range jobs {
		out = append(out, backupJobView{BackupJob: j, BackupJobKept: kept[j.ID]})
	}
	return out
}

// CreateJob POST /api/servers/{id}/backup-jobs - adds a backup schedule and
// computes its first run from the cron expression.
func (h *BackupHandler) CreateJob(w http.ResponseWriter, r *http.Request) {
	serverID, _, ok := h.resolveServer(w, r)
	if !ok {
		return
	}
	var req models.BackupJob
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.SendJSONError(w, "Invalid JSON", 400)
		return
	}
	if !validSubServer(w, req.SubServer) {
		return
	}
	req.ServerID = serverID
	if req.RetentionCount <= 0 {
		req.RetentionCount = 3
	}
	req.Schedule = strings.TrimSpace(req.Schedule)
	if req.Schedule == "" {
		req.Schedule = "manual"
	}
	// The parser was never wrong about "banana": it returned nil, meaning "I
	// cannot schedule this", and this handler stored the job anyway. The result
	// is a job that is listed, enabled, and never runs - which you find out
	// when you need the backup. Measured on a live stack: banana, every 0h,
	// every -3h, every 6m, "* * * * *", every 6H, Every 6h, every6h and daily
	// were all accepted with 200 and left with no next run. Scheduled TASKS
	// have refused an unparseable cron with a 400 all along; this is the
	// sibling that did not.
	// The panel sends the viewer's zone; an API caller that sends none gets UTC.
	req.Timezone = strings.TrimSpace(req.Timezone)
	if req.Timezone == "" {
		req.Timezone = "UTC"
	}
	if err := services.CheckBackupSchedule(req.Schedule, req.Timezone); err != nil {
		httpx.SendJSONError(w, err.Error(), 400)
		return
	}
	if h.refuseUnusableStorage(w, r, serverID, req.StorageID, nil) {
		return
	}
	req.NextRunAt = services.ComputeBackupNextRun(req.Schedule, req.Timezone, time.Now())
	id, err := h.d.Store.CreateBackupJob(&req)
	if err != nil {
		log.Printf("create backup job for server %d: %v", serverID, err)
		httpx.SendJSONError(w, "Failed to create the backup job", 500)
		return
	}
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "id": id})
}

// PreviewSchedule POST /api/backup-schedules/preview - the next runs of a
// schedule before it is saved, so the panel keeps no second copy of the grammar
// and its DST rule. A pure transform with no server scope: any signed-in user.
// Body: {schedule, timezone}. Response: {success, valid, error?, nextRuns}.
func (h *BackupHandler) PreviewSchedule(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Schedule string `json:"schedule"`
		Timezone string `json:"timezone"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.SendJSONError(w, "Invalid JSON", 400)
		return
	}
	tz := strings.TrimSpace(req.Timezone)
	if tz == "" {
		tz = "UTC"
	}
	if err := services.CheckBackupSchedule(req.Schedule, tz); err != nil {
		json.NewEncoder(w).Encode(map[string]any{"success": true, "valid": false, "error": err.Error()})
		return
	}
	json.NewEncoder(w).Encode(map[string]any{
		"success":  true,
		"valid":    true,
		"nextRuns": services.BackupNextRuns(req.Schedule, tz, time.Now(), 5),
	})
}

// refuseUnusableStorage answers the request when a job names a backup storage
// that cannot be used for this server, and reports whether it did.
//
// The check belongs here, at write time, and did not exist: the storage was
// resolved only when a run STARTED. So a job naming a storage that does not
// exist came back as the database's own foreign-key error, verbatim, with a
// 500 - table name, constraint name and SQLSTATE included - and a job naming
// another tenant's storage was accepted, listed, enabled, and failed every
// time it ran. That is the same shape as an unparseable schedule being stored:
// you find out when you need the backup.
//
// previous is the job's stored storage on an update, nil on create. Pointing a
// job at an own target is refused while own storage is off for the server's
// OWNER, unless it already pointed there: an old job stays editable, and its
// new runs go to platform storage anyway (ResolveNewRunStorage).
func (h *BackupHandler) refuseUnusableStorage(w http.ResponseWriter, r *http.Request, serverID int, storageID, previous *int) bool {
	if storageID == nil {
		return false // no choice made: the resolver picks the default at run time
	}
	owner := services.BackupJobOwner(h.d.Store, serverID)
	bs, err := services.ResolveJobStorage(h.d.Store, storageID, owner)
	if err != nil {
		switch {
		case errors.Is(err, services.ErrForeignBackupStorage):
			httpx.SendJSONError(w, "That backup storage belongs to another account", 400)
		// sql.ErrNoRows as well as the service's own sentinel: the store answers a
		// missing row with the driver error, and both mean the same thing to the
		// caller. Measured on production after the first cut of this check, which
		// sent a storage id that does not exist into the generic branch below.
		case errors.Is(err, services.ErrNoBackupStorage), errors.Is(err, sql.ErrNoRows):
			httpx.SendJSONError(w, "No such backup storage", 400)
		default:
			log.Printf("backup job storage %d for server %d: %v", *storageID, serverID, err)
			httpx.SendJSONError(w, "That backup storage could not be used", 400)
		}
		return true
	}
	unchanged := previous != nil && *previous == *storageID
	if bs.OwnerID != nil && !unchanged && !services.OwnStorageAllowedFor(r.Context(), h.d.FeatureFlags, h.d.Store, owner) {
		httpx.SendJSONErrorCode(w, "Own storage is turned off on this platform. Choose a platform storage.", "own_storage_disabled", http.StatusForbidden)
		return true
	}
	return false
}

// updateBackupJobRequest is a PATCH body: every field is a pointer, and nil
// means "the caller did not mention this, leave it alone".
//
// It used to decode straight into models.BackupJob and write the whole row, so
// a PATCH that sent only a schedule reset everything it omitted to the zero
// value. Measured on a live stack, `{"schedule":"every 6h"}` against a job
// named nightly-world on sub-server "creative" with patterns, storage 1 and
// enabled=true left: no name, no sub-server (so it backed up the whole
// container instead), no storage (so the archive went somewhere else), no
// patterns - and enabled FALSE. Changing how often a backup runs turned the
// backup off. Only retentionCount, schedule and serverID survived, because
// those three had explicit fallbacks; this gives the rest the same treatment.
//
// SubServer and StorageID are nullable in the model, and JSON null decodes to
// the same nil an absent field does, so an explicit "" / 0 is how a caller
// says "clear it" - the same convention the custom-tab share expiry uses.
type updateBackupJobRequest struct {
	Name            *string   `json:"name"`
	SubServer       *string   `json:"subServer"`
	Schedule        *string   `json:"schedule"`
	Timezone        *string   `json:"timezone"`
	IncludePatterns *[]string `json:"includePatterns"`
	ExcludePatterns *[]string `json:"excludePatterns"`
	RetentionCount  *int      `json:"retentionCount"`
	StorageID       *int      `json:"storageId"`
	Enabled         *bool     `json:"enabled"`
}

// UpdateJob PATCH /api/backup-jobs/{jobId} - edits a job and recomputes its
// next run. Gated on backups.create for the job's own server, not on the
// caller's access to some other one.
func (h *BackupHandler) UpdateJob(w http.ResponseWriter, r *http.Request) {
	jobID, job, ok := h.resolveJobWithAccess(w, r, "backups.create")
	if !ok {
		return
	}
	var req updateBackupJobRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.SendJSONError(w, "Invalid JSON", 400)
		return
	}

	// Start from what is stored and apply only what arrived.
	next := *job
	next.ID = jobID
	next.ServerID = job.ServerID

	if req.Name != nil {
		next.Name = strings.TrimSpace(*req.Name)
	}
	if req.SubServer != nil {
		if !validSubServer(w, req.SubServer) {
			return
		}
		if s := strings.TrimSpace(*req.SubServer); s == "" {
			next.SubServer = nil // back up the whole container
		} else {
			next.SubServer = &s
		}
		// A job's runs are restored into what the job covers, so what it covers
		// cannot move under runs it already has. A different scope is a new job.
		if deref(next.SubServer) != deref(job.SubServer) {
			if runs, err := h.d.Store.ListBackupRuns(jobID, 1); err != nil || len(runs) > 0 {
				httpx.SendJSONError(w, "This job already has backups, which restore into what it covers. Create a new job for a different sub-server.", http.StatusConflict)
				return
			}
		}
	}
	if req.IncludePatterns != nil {
		next.IncludePatterns = *req.IncludePatterns
	}
	if req.ExcludePatterns != nil {
		next.ExcludePatterns = *req.ExcludePatterns
	}
	if req.RetentionCount != nil && *req.RetentionCount > 0 {
		next.RetentionCount = *req.RetentionCount
	}
	if req.StorageID != nil {
		if *req.StorageID <= 0 {
			next.StorageID = nil // fall back to the default storage
		} else {
			v := *req.StorageID
			next.StorageID = &v
		}
	}
	if req.Enabled != nil {
		next.Enabled = *req.Enabled
	}
	// Only a schedule or zone that CHANGES is validated. An omitted or resent
	// one keeps the stored value untouched - including one of the broken values saved before
	// that check existed, which would otherwise make such a job impossible to
	// edit at all, even to rename it.
	if req.Timezone != nil {
		if tz := strings.TrimSpace(*req.Timezone); tz != "" {
			next.Timezone = tz
		}
	}
	if req.Schedule != nil {
		if s := strings.TrimSpace(*req.Schedule); s != "" {
			next.Schedule = s
		}
	}
	if next.Schedule != job.Schedule || next.Timezone != job.Timezone {
		if err := services.CheckBackupSchedule(next.Schedule, next.Timezone); err != nil {
			httpx.SendJSONError(w, err.Error(), 400)
			return
		}
	}
	if h.refuseUnusableStorage(w, r, next.ServerID, next.StorageID, job.StorageID) {
		return
	}
	// Re-armed only when WHEN it runs changed. Every edit used to restart the
	// interval from now, so a daily job renamed or given a new retention every
	// day never ran.
	if next.Schedule != job.Schedule || next.Timezone != job.Timezone || (next.Enabled && !job.Enabled) || job.NextRunAt == nil {
		next.NextRunAt = services.ComputeBackupNextRun(next.Schedule, next.Timezone, time.Now())
	}
	if err := h.d.Store.UpdateBackupJob(&next); err != nil {
		log.Printf("update backup job %d: %v", jobID, err)
		httpx.SendJSONError(w, "Failed to update the backup job", 500)
		return
	}
	json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

// DeleteJob DELETE /api/backup-jobs/{jobId} - removes a schedule, gated on
// backups.delete for the job's server.
func (h *BackupHandler) DeleteJob(w http.ResponseWriter, r *http.Request) {
	jobID, job, ok := h.resolveJobWithAccess(w, r, "backups.delete")
	if !ok {
		return
	}
	// Same rule as DeleteRun: a restore waiting on one of these archives has
	// usually stopped the server already, and the download would fail.
	if busy, err := h.d.Store.BackupJobRestoring(jobID); err != nil || busy {
		httpx.SendJSONError(w, "A backup of this schedule is being restored. Delete it once the restore has finished.", http.StatusConflict)
		return
	}
	// Only one run per server runs at a time, so a running one is the newest.
	latest, err := h.d.Store.ListBackupRuns(jobID, 1)
	if err != nil {
		httpx.SendJSONError(w, "Database error", 500)
		return
	}
	if len(latest) == 1 && h.nodeStillWriting(&latest[0], job) {
		httpx.SendJSONError(w, errNodeStillWriting, http.StatusConflict)
		return
	}
	// The runs cascade with the job and take their storage keys with them, so
	// the archives have to go first or nothing can ever name them again.
	h.d.CoreStorage.PurgeBackupArchivesForJob(jobID)
	if err := h.d.Store.DeleteBackupJob(jobID); err != nil {
		httpx.SendJSONError(w, err.Error(), 500)
		return
	}
	json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

// TriggerJob POST /api/backup-jobs/{jobId}/trigger - starts a run immediately.
// Hitting the backup quota answers 409, not 500: that is the system working
// rather than failing, and both operator alerting and API clients key off the
// difference.
func (h *BackupHandler) TriggerJob(w http.ResponseWriter, r *http.Request) {
	_, job, ok := h.resolveJobWithAccess(w, r, "backups.create")
	if !ok {
		return
	}
	// The SCHEDULE is deliberately left running for a suspended tenant: their
	// data keeps being protected for the retention window, which is what makes
	// a cutoff reversible. Asking for an extra run on demand is not that.
	if srv, err := h.d.Store.GetServerByID(job.ServerID); err == nil && guard.RefuseIfSuspended(w, r, h.d.Store, h.d.SuspendGrace, srv) {
		return
	}
	runID, err := h.startBackupRun(r.Context(), job)
	if err != nil {
		// A quota refusal is the system working, not failing. Answering 500 put
		// a policy decision in the same bucket as a broken queue, which is what
		// an operator's alerting and any API client both key off.
		if errors.Is(err, errBackupQuotaReached) || errors.Is(err, services.ErrNodeUpdateRequired) || errors.Is(err, errBackupAlreadyRunning) || errors.Is(err, errServerMoving) {
			httpx.SendJSONError(w, err.Error(), http.StatusConflict)
			return
		}
		httpx.SendJSONError(w, err.Error(), 500)
		return
	}
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "runId": runID})
}

// ───────────── Runs ─────────────

// ListRuns GET /api/backup-jobs/{jobId}/runs - the 50 most recent runs of one
// schedule.
func (h *BackupHandler) ListRuns(w http.ResponseWriter, r *http.Request) {
	jobID, job, ok := h.resolveJobWithAccess(w, r, "backups.read")
	if !ok {
		return
	}
	runs, err := h.d.Store.ListBackupRuns(jobID, 50)
	if err != nil {
		httpx.SendJSONError(w, "Database error", 500)
		return
	}
	if runs == nil {
		runs = []models.BackupRun{}
	}
	for i := range runs {
		p := services.PartialBackupRun(&runs[i], job)
		runs[i].Partial = &p
	}
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "runs": runs})
}

// DownloadRun GET /api/backup-runs/{runId}/download
// For S3-backed storage returns 302 to a pre-signed URL. For local storage
// streams the file directly through Core.
func (h *BackupHandler) DownloadRun(w http.ResponseWriter, r *http.Request) {
	runID, err := strconv.Atoi(mux.Vars(r)["runId"])
	if err != nil {
		httpx.SendJSONError(w, "Invalid run ID", 400)
		return
	}
	run, err := h.d.Store.GetBackupRun(runID)
	if err != nil {
		httpx.SendJSONError(w, "Run not found", 404)
		return
	}
	job, err := h.d.Store.GetBackupJob(run.JobID)
	if err != nil {
		httpx.SendJSONError(w, "Job not found", 404)
		return
	}
	if !h.hasServerAccess(r, job.ServerID, "backups.read") {
		httpx.SendJSONError(w, "Forbidden", 403)
		return
	}
	// Same resolution the run path uses: the archive's own storage, else the
	// job's, else the default. Refusing on a nil StorageID made every job
	// created with the panel's "Default storage" option undownloadable even
	// though its backup succeeded.
	bs, err := services.ResolveRunStorage(h.d.Store, run, job.StorageID,
		services.BackupJobOwner(h.d.Store, job.ServerID))
	if err != nil {
		if errors.Is(err, services.ErrNoBackupStorage) {
			httpx.SendJSONError(w, "No backup storage is configured", 400)
		} else {
			httpx.SendJSONError(w, "Storage not found", 404)
		}
		return
	}
	provider, err := backupstorage.Open(r.Context(), bs, h.backupDeps())
	if err != nil {
		httpx.SendJSONError(w, err.Error(), 500)
		return
	}

	// Prefer pre-signed URL when supported (S3) — keeps Core out of the data path.
	// Short-lived: the browser follows the redirect at once, and an hour let a
	// member whose backups access was just withdrawn keep downloading.
	if url, _ := provider.DownloadURL(r.Context(), run.StorageKey, backupDownloadURLTTL); url != "" {
		http.Redirect(w, r, url, http.StatusFound)
		return
	}

	// Local fallback: stream the file through Core with the right headers.
	reader, err := provider.Get(r.Context(), run.StorageKey)
	if err != nil {
		httpx.SendJSONError(w, "Object not found", 404)
		return
	}
	defer reader.Close()
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="backup-%d.tar.gz"`, run.ID))
	// A stream cut off mid-way (the node restarting under it) must not end the
	// chunked body cleanly: the browser would report a complete download of a
	// truncated archive. Aborting the connection makes it a failed one.
	if _, err := io.Copy(w, reader); err != nil {
		log.Printf("backup run %d: download stream failed: %v", run.ID, err)
		panic(http.ErrAbortHandler)
	}
}

// RestoreRun POST /api/backup-runs/{runId}/restore
// Dispatches a restore command to the node. The node stops the affected
// sub-server, streams the archive from storage, extracts in place and
// restarts the container. We don't block the HTTP request on the actual
// restore — it can take minutes for large worlds — the panel polls run
// status instead.
func (h *BackupHandler) RestoreRun(w http.ResponseWriter, r *http.Request) {
	runID, err := strconv.Atoi(mux.Vars(r)["runId"])
	if err != nil {
		httpx.SendJSONError(w, "Invalid run ID", 400)
		return
	}
	run, err := h.d.Store.GetBackupRun(runID)
	if err != nil {
		httpx.SendJSONError(w, "Run not found", 404)
		return
	}
	job, err := h.d.Store.GetBackupJob(run.JobID)
	if err != nil {
		httpx.SendJSONError(w, "Job not found", 404)
		return
	}
	// Authorization first, and only then what state the run is in. The other
	// way round answered a stranger with "cannot restore a run that did not
	// complete successfully" - which is a fact about somebody else's backup, so
	// run ids could be walked to learn which exist and which succeeded.
	if !h.hasServerAccess(r, job.ServerID, "backups.restore") {
		httpx.SendJSONError(w, "Forbidden", 403)
		return
	}
	if run.Status != "success" {
		httpx.SendJSONError(w, "Cannot restore a run that did not complete successfully", 400)
		return
	}
	srv, err := h.d.Store.GetServerByID(job.ServerID)
	if err != nil {
		httpx.SendJSONError(w, "Server not found", 404)
		return
	}
	if guard.RefuseIfSuspended(w, r, h.d.Store, h.d.SuspendGrace, srv) {
		return
	}
	// None while it moves: a restore during a move restarted the server on the
	// node it was leaving. Nor while the node installs, updates or copies it:
	// the restore renamed the directory the installer was writing into. Two
	// restores at once are refused by the node itself, which knows what is
	// running; a row here can outlive a result that a Core restart never
	// received, and would lock the server's restores for hours.
	// Refused even for an operator while it moves, as before; the busy check
	// below lets one through for a stuck move on every other path.
	if srv.Status == "migrating" {
		httpx.SendJSONError(w, "The server is being moved. Restore it once the move has finished.", http.StatusConflict)
		return
	}
	if guard.RefuseIfServerBusy(w, r, h.d.Redis, h.d.GRPCRegistry, srv) {
		return
	}
	node, err := h.d.Store.GetNodeByID(srv.NodeID)
	if err != nil {
		httpx.SendJSONError(w, "Node not found", 404)
		return
	}
	overlay, ok := h.refusePartialRestore(w, r, run, job, node)
	if !ok {
		return
	}
	// Same resolution the run path uses. This is the one that matters most: a
	// backup that cannot be restored is worse than no backup, because the
	// failure only shows up when someone is already recovering.
	storage, err := services.ResolveRunStorage(h.d.Store, run, job.StorageID, srv.OwnerID)
	if err != nil {
		if errors.Is(err, services.ErrNoBackupStorage) {
			httpx.SendJSONError(w, "No backup storage is configured", 400)
		} else {
			httpx.SendJSONError(w, "Storage not found", 404)
		}
		return
	}

	// Track the restore attempt in the DB so the panel can show history
	// even after the node finishes (or fails).
	username := r.Context().Value("username").(string)
	var requestedBy *string
	if user, _ := h.d.Store.GetUserByUsername(username); user != nil {
		v := user.ID
		requestedBy = &v
	}
	restoreID, err := h.d.Store.CreateBackupRestore(&models.BackupRestore{
		RunID:       run.ID,
		ServerID:    job.ServerID,
		RequestedBy: requestedBy,
		Status:      "queued",
		Overlay:     &overlay,
	})
	if err != nil {
		httpx.SendJSONError(w, "Failed to record restore: "+err.Error(), 500)
		return
	}

	if h.d.Queue == nil {
		h.d.Store.UpdateBackupRestoreStatus(restoreID, "failed", "queue unavailable", time.Now())
		httpx.SendJSONError(w, "Queue unavailable", 500)
		return
	}

	// Refuses a node too old for a presigned-only restore here, before the node
	// is told anything: a restore stops the server before it downloads.
	storageCfgJSON, objectStorage, err := services.PrepareNodeStorage(r.Context(), h.d.Redis, storage, node, h.backupDeps())
	if err != nil {
		h.d.Store.UpdateBackupRestoreStatus(restoreID, "failed", err.Error(), time.Now())
		status := 500
		if errors.Is(err, services.ErrNodeUpdateRequired) {
			status = http.StatusConflict
		}
		httpx.SendJSONError(w, err.Error(), status)
		return
	}
	// The sub-server the ARCHIVE covers, not the one the job names today. A job
	// can be re-pointed after it ran, and the node replaces the restore target
	// wholesale: a run of one sub-server restored as the whole container
	// replaced the server root with that sub-server and deleted the others.
	// Runs without a manifest predate this and come from a job whose scope
	// could not change once it had runs (UpdateJob), so the job still says it.
	subServer := deref(job.SubServer)
	if m, ok := services.DecodeBackupManifest(run.Manifest); ok {
		subServer = m.Scope
	}
	payload := map[string]interface{}{
		"action":     "backup_restore",
		"runId":      run.ID,
		"restoreId":  restoreID,
		"jobId":      job.ID,
		"serverUuid": srv.UUID,
		"subServer":  subServer,
		"storageKey": run.StorageKey,
		"storage":    json.RawMessage(storageCfgJSON),
	}
	if objectStorage {
		payload["download"] = services.BackupDownloadPresigned
	}
	if overlay {
		payload["overlay"] = true
	}
	// A tenant's own bucket: the presigned URLs point wherever they said, so
	// the node refuses non-public addresses for them. An older node ignores
	// the field.
	if backupstorage.TenantEndpoint(storage) {
		payload["guardedTransfer"] = true
		// The private networks the operator allowed for users' own storage
		// (STORAGE_PRIVATE_ALLOW); see PrivateAllowFor for who gets them.
		if allow := services.PrivateAllowFor(node); len(allow) > 0 {
			payload["allowPrivate"] = allow
		}
	}
	// Publish to the node's durable :cmds stream (BC1) instead of RPush to the
	// retired dylaris:node:<token>:queue list, which nothing reads anymore.
	if err := h.d.Queue.SendRawCommand(r.Context(), node.Token, payload); err != nil {
		h.d.Store.UpdateBackupRestoreStatus(restoreID, "failed", "queue push failed: "+err.Error(), time.Now())
		httpx.SendJSONError(w, "Failed to queue restore: "+err.Error(), 500)
		return
	}

	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "restoreId": restoreID})
}

// refusePartialRestore answers 409 for a run whose archive holds only part of
// its scope (a job with include or exclude patterns) unless the node says it
// restores one as an overlay. Every node replaces the restore target with the
// archive otherwise, so a world-only run deleted the jar, the plugins and every
// config, with no copy kept (R39-03). Refused before a restore row exists or
// anything reaches the node: the node stops the server before it downloads.
// overlay is true when the command must say so.
func (h *BackupHandler) refusePartialRestore(w http.ResponseWriter, r *http.Request, run *models.BackupRun, job *models.BackupJob, node *models.Node) (overlay, ok bool) {
	if !services.PartialBackupRun(run, job) {
		return false, true
	}
	if !services.NodeRestoresOverlay(r.Context(), h.d.Redis, node.Token) {
		httpx.SendJSONError(w, "This backup holds only the files its include/exclude patterns selected, and this node would delete every other file where it restores. Update the node, then restore again.", http.StatusConflict)
		return false, false
	}
	return true, true
}

// ListRestores GET /api/servers/{id}/backup-restores
// Recent restore history for a server, newest first.
func (h *BackupHandler) ListRestores(w http.ResponseWriter, r *http.Request) {
	serverID, srv, ok := h.resolveServer(w, r)
	if !ok {
		return
	}
	restores, err := h.d.Store.ListBackupRestores(serverID, 25)
	if err != nil {
		httpx.SendJSONError(w, "Database error", 500)
		return
	}
	if restores == nil {
		restores = []models.BackupRestore{}
	}
	// A restore left "queued" by a node that went away looks exactly like one
	// that is about to start. See restore_stall.go.
	if srv != nil && h.d.GRPCRegistry != nil {
		nodeops.AnnotateStalledRestores(r.Context(), h.d.Redis, h.d.GRPCRegistry.IsConnected, srv.NodeID, srv.UUID, restores)
	}
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "restores": restores})
}

// DeleteRun DELETE /api/backup-runs/{runId} - deletes the stored archive and
// then the run row. The object delete is best effort: if the storage is
// unreachable the row goes anyway, so the UI keeps no phantom entry, and the
// orphaned archive is logged.
func (h *BackupHandler) DeleteRun(w http.ResponseWriter, r *http.Request) {
	runID, err := strconv.Atoi(mux.Vars(r)["runId"])
	if err != nil {
		httpx.SendJSONError(w, "Invalid run ID", 400)
		return
	}
	run, err := h.d.Store.GetBackupRun(runID)
	if err != nil {
		httpx.SendJSONError(w, "Run not found", 404)
		return
	}
	job, err := h.d.Store.GetBackupJob(run.JobID)
	if err != nil {
		httpx.SendJSONError(w, "Job not found", 404)
		return
	}
	if !h.hasServerAccess(r, job.ServerID, "backups.delete") {
		httpx.SendJSONError(w, "Forbidden", 403)
		return
	}
	if busy, err := h.d.Store.BackupRunRestoring(runID); err != nil || busy {
		httpx.SendJSONError(w, "This backup is being restored. Delete it once the restore has finished.", http.StatusConflict)
		return
	}
	if h.nodeStillWriting(run, job) {
		httpx.SendJSONError(w, errNodeStillWriting, http.StatusConflict)
		return
	}
	// Best-effort object delete first; even if the storage is unreachable we
	// still remove the DB row so the UI doesn't keep a phantom entry.
	//
	// That trade is about an UNREACHABLE storage. It used to cover a second case
	// it was never meant to: `job.StorageID != nil` skipped the delete outright
	// for a job on the platform default, where storage_id is NULL and the storage
	// is perfectly reachable. Since the panel's storage dropdown offers "Default
	// storage" first, deleting a backup from the UI usually removed the row and
	// left the archive behind for good.
	if bs, sErr := services.ResolveRunStorage(h.d.Store, run, job.StorageID,
		services.BackupJobOwner(h.d.Store, job.ServerID)); sErr == nil {
		if provider, pErr := backupstorage.Open(r.Context(), bs, h.backupDeps()); pErr == nil {
			// A run still uploading holds parts that are not an archive yet, and
			// deleting the row leaves nothing that would ever complete or abort
			// them. The node's next part request is refused once the row is gone.
			if run.Status == "running" && run.UploadID != "" {
				if aErr := provider.AbortMultipart(r.Context(), run.StorageKey, run.UploadID); aErr != nil {
					log.Printf("DeleteBackupRun: run %d upload for %s not aborted: %v", runID, run.StorageKey, aErr)
				}
			}
			if dErr := provider.Delete(r.Context(), run.StorageKey); dErr != nil {
				log.Printf("DeleteBackupRun: run %d object %s not deleted: %v — the row is removed anyway, so this archive is now untracked",
					runID, run.StorageKey, dErr)
			}
		}
	}
	if err := h.d.Store.DeleteBackupRun(runID); err != nil {
		httpx.SendJSONError(w, err.Error(), 500)
		return
	}
	json.NewEncoder(w).Encode(map[string]bool{"success": true})
}

const errNodeStillWriting = "This backup is still running. Delete it once it has finished."

// nodeStillWriting reports whether the node is still writing run to a disk of
// its own. Deleted then, the archive existed only under a temporary name, so
// the node removed nothing, the row went, and the finished archive stayed on
// disk for good, counted against the quota and named by nothing. On object
// storage Core aborts the upload instead. A run that is stuck is closed by the
// reaper and can be deleted after that.
func (h *BackupHandler) nodeStillWriting(run *models.BackupRun, job *models.BackupJob) bool {
	if run.Status != "running" {
		return false
	}
	bs, err := services.ResolveRunStorage(h.d.Store, run, job.StorageID, services.BackupJobOwner(h.d.Store, job.ServerID))
	return err == nil && services.NodeResolvesProvider(bs.Provider)
}

// BackupUsage GET /api/servers/{id}/backup-usage
//
// Returns the on-disk bytes used by node-local backups for the given
// server, plus archive count. Available regardless of the active backup
// mode — for s3/shared the numbers come back zero, which the Overview
// tab uses to decide whether to render the split storage display.
func (h *BackupHandler) BackupUsage(w http.ResponseWriter, r *http.Request) {
	serverID, srv, ok := h.resolveServer(w, r)
	if !ok {
		return
	}
	_ = serverID

	if h.d.GRPCRegistry == nil {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success":   true,
			"usedBytes": 0,
			"count":     0,
		})
		return
	}

	reqID := uuid.NewString()
	msg := &pbNode.NodeMessage{
		RequestId:  reqID,
		ServerUuid: srv.UUID,
		Payload: &pbNode.NodeMessage_BackupUsageReq{
			BackupUsageReq: &pbNode.BackupUsageReq{},
		},
	}
	resp, err := h.d.GRPCRegistry.SendRequest(srv.NodeID, msg, 5*time.Second)
	if err != nil {
		// Node offline or RPC failure — return zeros so the Overview tab
		// degrades gracefully (no quota row instead of an error toast).
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success":   true,
			"usedBytes": 0,
			"count":     0,
			"degraded":  true,
		})
		return
	}
	usage := resp.GetBackupUsageResp()
	if usage == nil {
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success":   true,
			"usedBytes": 0,
			"count":     0,
		})
		return
	}
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":   true,
		"usedBytes": usage.UsedBytes,
		"count":     usage.Count,
	})
}

// ───────────── helpers ─────────────

// backupDeps assembles the runtime handles the storage factory passes to
// the node-local and core-storage providers. s3 / shared ignore all of it, so
// the same Deps can be reused everywhere a Storage is opened in this
// handler — keeps the call-sites uniform.
func (h *BackupHandler) backupDeps() backupstorage.Deps {
	return backupstorage.Deps{
		Registry:    h.d.GRPCRegistry,
		NodeStore:   h.d.Store,
		CoreStorage: h.d.CoreStorage.BackupBuilder(),
		Connection:  h.d.CoreStorage.ConnectionBackupBuilder(),
	}
}

// resolveServer parses the server ID from the URL and loads the row. Access
// is enforced at the route via RequireCap (routes.go) for every caller of
// this helper, so it only extracts data the handler needs, not authz.
func (h *BackupHandler) resolveServer(w http.ResponseWriter, r *http.Request) (int, *models.Server, bool) {
	id, err := strconv.Atoi(mux.Vars(r)["id"])
	if err != nil {
		httpx.SendJSONError(w, "Invalid server ID", 400)
		return 0, nil, false
	}
	srv, err := h.d.Store.GetServerByID(id)
	if err != nil {
		httpx.SendJSONError(w, "Server not found", 404)
		return 0, nil, false
	}
	return id, srv, true
}

// resolveJobWithAccess loads the job and checks capID against the job's
// server. The /backup-jobs/{jobId} family resolves its server from the job
// row rather than a path {id}/{uuid}, so RequireCap cannot gate it at the
// route (Rule R5) - this stays in-handler, routed through the same resolver.
func (h *BackupHandler) resolveJobWithAccess(w http.ResponseWriter, r *http.Request, capID string) (int, *models.BackupJob, bool) {
	jobID, err := strconv.Atoi(mux.Vars(r)["jobId"])
	if err != nil {
		httpx.SendJSONError(w, "Invalid job ID", 400)
		return 0, nil, false
	}
	job, err := h.d.Store.GetBackupJob(jobID)
	if err != nil {
		httpx.SendJSONError(w, "Job not found", 404)
		return 0, nil, false
	}
	if !h.hasServerAccess(r, job.ServerID, capID) {
		httpx.SendJSONError(w, "Forbidden", 403)
		return 0, nil, false
	}
	return jobID, job, true
}

// hasServerAccess routes through the same capability resolver every
// route-gated handler uses: owner short-circuit, or a direct/proxy/account
// grant holding capID.
func (h *BackupHandler) hasServerAccess(r *http.Request, serverID int, capID string) bool {
	username, _ := r.Context().Value("username").(string)
	isAdmin, _ := r.Context().Value("isAdmin").(bool)
	userID, _ := r.Context().Value("userID").(string)
	res, err := h.d.Authz.Resolve(authz.Identity{UserID: userID, Username: username, IsAdmin: isAdmin}, serverID)
	if err != nil || !res.HasCap(capID) {
		return false
	}
	// Hand the decision to the audit wrapper on the route. The /backup-jobs and
	// /backup-runs families name no server in their path - they resolve it from
	// the job row - so RequireCap never gates them and never recorded them
	// either. Measured on production: a delegate triggered a backup, RESTORED
	// the server from it and deleted the run, and the owner's audit trail showed
	// none of the three. Restoring overwrites the world, which makes it the most
	// destructive thing a delegated member can do.
	authz.StashServerWrite(r.Context(), serverID, capID)
	return true
}

// newRunStorage is where a new run of a job on ownerID's server goes. The
// own-storage switch is resolved for the OWNER, never for whoever pressed run:
// it is the owner's data and the owner's bucket.
func (h *BackupHandler) newRunStorage(ctx context.Context, storageID *int, ownerID string) (*models.BackupStorage, error) {
	return services.ResolveNewRunStorage(h.d.Store, storageID, ownerID,
		services.OwnStorageAllowedFor(ctx, h.d.FeatureFlags, h.d.Store, ownerID))
}

// startBackupRun creates a backup_run row, dispatches a node command, and
// returns the new run-id. The actual heavy lifting happens on the node; this
// function returns immediately so the HTTP request stays snappy.
func (h *BackupHandler) startBackupRun(ctx context.Context, job *models.BackupJob) (int, error) {
	// The server first, because who owns it decides which storage answers.
	srv, err := h.d.Store.GetServerByID(job.ServerID)
	if err != nil {
		return 0, fmt.Errorf("server not found: %w", err)
	}
	// Refused like a restore: the move's cleanup deletes the tree a node-local
	// archive lands in, and the run would stay recorded as a success.
	if srv.Status == "migrating" {
		return 0, errServerMoving
	}
	// One chain, the same one the scheduler walks: the job's storage, else the
	// owner's own default, else the platform's. This used to hand-roll two of
	// the three steps and skip the owner entirely, so a tenant who had connected
	// their own bucket had it honoured on some paths and ignored on this one.
	storage, err := h.newRunStorage(ctx, job.StorageID, srv.OwnerID)
	if err != nil {
		if errors.Is(err, services.ErrNoBackupStorage) {
			return 0, fmt.Errorf("no storage configured - set a default in Settings, Backups first")
		}
		return 0, fmt.Errorf("storage not found: %w", err)
	}
	// Platform backup allowance for the SERVER'S OWNER, not for whoever pressed
	// the button - an administrator running a backup on a customer's server has
	// to meet the customer's ceiling, or the ceiling means nothing. Skipped
	// where `storage` is one the tenant connected themselves; see
	// BackupAllowanceExceeded.
	if exceeded, used, quota := services.BackupAllowanceExceeded(h.d.Store, srv.OwnerID, srv.NodeID, h.d.StoreEnabled, storage); exceeded {
		return 0, backupQuotaRefusal(used, quota, "", "raise the limit in Settings, Backups")
	}
	// Per-server node-local cap. Separate budget from the allowance above: that
	// counts a tenant's object-storage bytes, this counts the .dylaris-backups/
	// folder on the MC host, and only one of the two modes is ever active.
	//
	// No administrator exemption here, unlike the allowance: this bounds a real
	// disk, and a full one takes down every server on the host including other
	// people's.
	if exceeded, used, quota := services.NodeLocalBackupQuotaExceeded(h.d.Store, h.d.GRPCRegistry, srv, storage); exceeded {
		return 0, backupQuotaRefusal(used, quota, " on this server", "raise the per-server limit in Settings, Backups")
	}
	node, err := h.d.Store.GetNodeByID(srv.NodeID)
	if err != nil {
		return 0, fmt.Errorf("node not found: %w", err)
	}

	storageKey := services.NewBackupStorageKey(srv.UUID, job.ID, time.Now())
	// One run per job at a time. A manual trigger used to start another run
	// beside one already in progress, every time - a loop through the API ran
	// as many archive-and-upload passes of one server in parallel as it liked,
	// on a node that works through eight commands at once for every tenant.
	runID, started, err := h.d.Store.StartBackupRunIfIdle(&models.BackupRun{
		JobID:  job.ID,
		Status: "running",
		// Recorded from the storage this dispatch resolved, so the archive stays
		// findable if the job is pointed elsewhere later.
		StorageID:  &storage.ID,
		StorageKey: storageKey,
	})
	if err != nil {
		return 0, err
	}
	if !started {
		return 0, errBackupAlreadyRunning
	}

	// A manual run is recorded but leaves the planned slot alone: it used to
	// move the schedule to click time plus the interval.
	now := time.Now()
	if err := h.d.Store.SetBackupJobRanByHand(job.ID, now, services.ComputeBackupNextRun(job.Schedule, job.Timezone, now)); err != nil {
		log.Printf("backup: job %d: recording the manual run: %v", job.ID, err)
	}

	if h.d.Queue == nil {
		return runID, fmt.Errorf("queue unavailable")
	}
	// No node receives bucket credentials or a URL here: on object storage the
	// node asks Core for part URLs as it uploads. See services/backup_transfer.go.
	storageCfgJSON, objectStorage, err := services.PrepareNodeStorage(ctx, h.d.Redis, storage, node, h.backupDeps())
	if err != nil {
		h.d.Store.UpdateBackupRunStatus(runID, "failed", err.Error(), 0, "", time.Now())
		return runID, err
	}
	// What this archive contains, described. The SAME bytes go to the node (to
	// be written into the archive as its first entry) and onto the run row, so a
	// downloaded archive describes itself on a foreign platform while a
	// same-instance restore reads the row and fetches nothing. Built here rather
	// than when the node reports back, so it describes the moment the archive
	// was taken and not the moment the report arrived.
	//
	// Best-effort: a description that could not be written is not a reason to
	// refuse a backup. The restore side already treats an absent manifest as
	// "this archive says nothing" and leaves the rows alone.
	m := services.BuildBackupManifest(h.d.Store, srv.ID, deref(job.SubServer), h.d.ReleaseVersion)
	services.RecordBackupManifestPartial(m, job)
	manifest := services.EncodeBackupManifest(m)
	if len(manifest) > 0 {
		if err := h.d.Store.SetBackupRunManifest(runID, string(manifest)); err != nil {
			log.Printf("backup manifest: run %d: %v", runID, err)
		}
	}
	payload := map[string]interface{}{
		"action":          "backup_run",
		"runId":           runID,
		"jobId":           job.ID,
		"serverUuid":      srv.UUID,
		"subServer":       deref(job.SubServer),
		"includePatterns": job.IncludePatterns,
		"excludePatterns": job.ExcludePatterns,
		"storageKey":      storageKey,
		"storage":         json.RawMessage(storageCfgJSON),
	}
	if objectStorage {
		payload["upload"] = services.BackupUploadMultipart
	}
	// Platform-wide, so sent on every run, not only node-local ones: the node
	// keeps the last value for its disk accounting. Sent as false too: the node
	// reads an absent field as an older Core and keeps charging the archives to
	// the server. Left out only when the setting is unreadable, so the node
	// keeps its mode. An older node ignores it.
	if on := services.BackupShareQuotaMode(h.d.Store); on != nil {
		payload["shareQuotaWithServer"] = *on
	}
	// The storage's own cap, applied by the node to every byte it sends there,
	// players or not. An older node ignores the field.
	if storage.UploadCapMbit != nil {
		payload["uploadCapMbit"] = *storage.UploadCapMbit
	}
	// A tenant's own bucket: the presigned URLs point wherever they said, so
	// the node refuses non-public addresses for them. An older node ignores
	// the field.
	if backupstorage.TenantEndpoint(storage) {
		payload["guardedTransfer"] = true
		// The private networks the operator allowed for users' own storage
		// (STORAGE_PRIVATE_ALLOW); see PrivateAllowFor for who gets them.
		if allow := services.PrivateAllowFor(node); len(allow) > 0 {
			payload["allowPrivate"] = allow
		}
	}
	// Publish to the node's durable :cmds stream (BC1) instead of RPush to the
	// retired dylaris:node:<token>:queue list, which nothing reads anymore.
	// Only when there IS one: json.RawMessage(nil) marshals to the four bytes
	// "null", and the node writes what it is given without parsing it - so an
	// absent manifest would reach the archive as a file containing "null".
	if len(manifest) > 0 {
		payload["manifest"] = json.RawMessage(manifest)
	}
	if err := h.d.Queue.SendRawCommand(ctx, node.Token, payload); err != nil {
		h.d.Store.UpdateBackupRunStatus(runID, "failed", "queue push failed: "+err.Error(), 0, "", time.Now())
		return runID, err
	}
	return runID, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// strReader is a tiny helper used by the TestStorage probe.
//
// Deliberately NOT strings.NewReader, and not to be "tidied" into one. This
// returns a bare io.Reader: no Seek, no Len. That is what a real backup body
// looks like - an archive streams out of an io.Pipe while it is still being
// written - and it is what makes the probe exercise the same S3 request shape
// a real upload takes.
//
// It has already earned that once. The core-storage probe next door DOES use
// strings.NewReader, so it stayed green against Cloudflare R2 while every
// backup write to the same bucket failed with BadDigest, because a seekable
// body let the SDK put its checksum in a header instead of an aws-chunked
// trailer. A probe that is easier on the backend than the real path is a probe
// that reports success for a thing that does not work.
func strReader(s string) io.Reader {
	return &stringReader{s: s}
}

type stringReader struct {
	s   string
	off int
}

func (r *stringReader) Read(p []byte) (int, error) {
	if r.off >= len(r.s) {
		return 0, io.EOF
	}
	n := copy(p, r.s[r.off:])
	r.off += n
	return n, nil
}

// backupDownloadURLTTL is how long a presigned backup download link works.
const backupDownloadURLTTL = 5 * time.Minute
