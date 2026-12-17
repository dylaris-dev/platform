package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"dylaris-core/services/corestorage"

	"github.com/gorilla/mux"

	"dylaris-core/handlers/httpx"
	"dylaris-core/models"
	"dylaris-core/pkg/crypto"
	"dylaris-core/services"
	"dylaris-core/storage"
	backupstorage "dylaris-core/storage/backup"
	"dylaris-core/store"
)

// The platform's OWN backups, as opposed to a game server's.
//
// Every route here is settings.write, including the READ of a run's archive.
// That is not uniformity for its own sake: a platform bundle contains the whole
// database, and the database holds every node secret, every storage credential
// and every user row. Whoever holds the file and the passphrase holds the
// platform. settings.read is the capability for looking at configuration; it is
// not the capability for downloading the installation.
type PlatformBackupHandler struct {
	d Deps
}

func NewPlatformBackupHandler(d Deps) *PlatformBackupHandler {
	return &PlatformBackupHandler{d: d}
}

// ───────────── Jobs ─────────────

// ListJobs GET /api/platform-backups/jobs
func (h *PlatformBackupHandler) ListJobs(w http.ResponseWriter, r *http.Request) {
	jobs, err := h.d.Store.ListPlatformBackupJobs()
	if err != nil {
		httpx.SendJSONError(w, "Database error", 500)
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"success": true, "jobs": jobs})
}

type platformBackupJobRequest struct {
	Name           string                         `json:"name"`
	Schedule       string                         `json:"schedule"`
	Timezone       string                         `json:"timezone"`
	Selection      models.PlatformBackupSelection `json:"selection"`
	StorageID      *int                           `json:"storageId"`
	RetentionCount *int                           `json:"retentionCount"`
	Enabled        *bool                          `json:"enabled"`
}

// CreateJob POST /api/platform-backups/jobs
func (h *PlatformBackupHandler) CreateJob(w http.ResponseWriter, r *http.Request) {
	var req platformBackupJobRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.SendJSONError(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		httpx.SendJSONError(w, "A name is required", http.StatusBadRequest)
		return
	}
	if err := req.Selection.Validate(); err != nil {
		httpx.SendJSONError(w, err.Error(), http.StatusBadRequest)
		return
	}

	if h.isNodeLocal(req.StorageID) {
		httpx.SendJSONError(w, services.ErrNodeLocalPlatformBackup.Error(), http.StatusBadRequest)
		return
	}

	schedule := scheduleOrManual(req.Schedule)
	tz := strings.TrimSpace(req.Timezone)
	if tz == "" {
		tz = "UTC"
	}
	if err := services.CheckBackupSchedule(schedule, tz); err != nil {
		httpx.SendJSONError(w, err.Error(), http.StatusBadRequest)
		return
	}

	job := &models.PlatformBackupJob{
		Name:           strings.TrimSpace(req.Name),
		Schedule:       schedule,
		Timezone:       tz,
		Selection:      req.Selection,
		StorageID:      req.StorageID,
		RetentionCount: derefInt(req.RetentionCount, 3),
		Enabled:        derefBool(req.Enabled, true),
		// Armed here: the scheduler only ever re-arms a job it has run, so a job
		// stored without a next run was never picked up (production job 3).
		NextRunAt: services.ComputeBackupNextRun(schedule, tz, time.Now()),
	}
	id, err := h.d.Store.CreatePlatformBackupJob(job)
	if err != nil {
		httpx.SendJSONError(w, "Database error", 500)
		return
	}
	job.ID = id
	json.NewEncoder(w).Encode(map[string]any{"success": true, "job": job})
}

// isNodeLocal reports whether id names a node-local storage. An id it cannot
// read is left to the run, which resolves the storage again and refuses there.
func (h *PlatformBackupHandler) isNodeLocal(id *int) bool {
	if id == nil {
		return false
	}
	bs, err := h.d.Store.GetBackupStorage(*id)
	return err == nil && bs != nil && bs.Provider == "node-local"
}

// UpdateJob PATCH /api/platform-backups/jobs/{id}
func (h *PlatformBackupHandler) UpdateJob(w http.ResponseWriter, r *http.Request) {
	job, ok := h.loadJob(w, r)
	if !ok {
		return
	}
	var req platformBackupJobRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.SendJSONError(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.Name) != "" {
		job.Name = strings.TrimSpace(req.Name)
	}
	prevSchedule, prevZone, prevEnabled := job.Schedule, job.Timezone, job.Enabled
	if tz := strings.TrimSpace(req.Timezone); tz != "" {
		job.Timezone = tz
	}
	if req.Schedule != "" {
		job.Schedule = scheduleOrManual(req.Schedule)
	}
	if job.Schedule != prevSchedule || job.Timezone != prevZone {
		if err := services.CheckBackupSchedule(job.Schedule, job.Timezone); err != nil {
			httpx.SendJSONError(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	// A selection is replaced wholesale rather than merged: the components are
	// booleans, and a merge could never express "stop including the modpacks".
	if err := req.Selection.Validate(); err != nil {
		httpx.SendJSONError(w, err.Error(), http.StatusBadRequest)
		return
	}
	job.Selection = req.Selection
	// Only a changed destination is refused: a job stored with one before this
	// check must still be editable, and its runs fail with the same reason.
	if (job.StorageID == nil || req.StorageID == nil || *job.StorageID != *req.StorageID) && h.isNodeLocal(req.StorageID) {
		httpx.SendJSONError(w, services.ErrNodeLocalPlatformBackup.Error(), http.StatusBadRequest)
		return
	}
	job.StorageID = req.StorageID
	if req.RetentionCount != nil {
		job.RetentionCount = *req.RetentionCount
	}
	if req.Enabled != nil {
		job.Enabled = *req.Enabled
	}
	// Re-armed only when the timing changed. Recomputing on every edit would let
	// a daily rename push the next backup back a day, forever; a stale time left
	// from before a job was re-enabled would fire it on the next tick.
	if job.Schedule != prevSchedule || job.Timezone != prevZone || (job.Enabled && !prevEnabled) {
		job.NextRunAt = services.ComputeBackupNextRun(job.Schedule, job.Timezone, time.Now())
	}

	if err := h.d.Store.UpdatePlatformBackupJob(job); err != nil {
		httpx.SendJSONError(w, "Database error", 500)
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"success": true, "job": job})
}

// DeleteJob DELETE /api/platform-backups/jobs/{id} - deletes the job's bundles
// from their storage, then its runs, then the job. 409 while a run of the job is
// running. A bundle that cannot be deleted keeps the job and answers 502, so
// the delete can be retried.
func (h *PlatformBackupHandler) DeleteJob(w http.ResponseWriter, r *http.Request) {
	job, ok := h.loadJob(w, r)
	if !ok {
		return
	}
	if err := services.DeletePlatformBackupJob(r.Context(), h.d.Store, job.ID, h.DeleteRunArchive); err != nil {
		if errors.Is(err, services.ErrPlatformBackupRunning) {
			httpx.SendJSONError(w, "A backup of this job is running; try again when it finishes", http.StatusConflict)
			return
		}
		httpx.SendJSONError(w, err.Error(), http.StatusBadGateway)
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"success": true})
}

// RunJob POST /api/platform-backups/jobs/{id}/run
//
// Synchronous on purpose, for now: a platform run is started by a person who is
// looking at the screen, and the components it covers are the database and the
// storage areas rather than every world. The servers it selects are handed to
// their own jobs, which are the asynchronous part.
func (h *PlatformBackupHandler) RunJob(w http.ResponseWriter, r *http.Request) {
	job, ok := h.loadJob(w, r)
	if !ok {
		return
	}
	runner, err := h.runner()
	if err != nil {
		httpx.SendJSONError(w, err.Error(), 500)
		return
	}
	// Not on the request's context: a closed tab or a proxy timeout cancelled
	// it, killing pg_dump or the upload, and the run was recorded failed.
	runCtx, cancelRun := context.WithTimeout(context.WithoutCancel(r.Context()), platformRunBudget)
	defer cancelRun()
	runID, rerr := runner.Run(runCtx, job.ID)
	if runID != 0 {
		// A run was opened, so the job ran: record it, and arm a job that has
		// no next run, but keep a planned slot. A refusal before any run (no
		// passphrase, empty selection) leaves both untouched.
		if err := h.d.Store.SetPlatformBackupJobRanByHand(job.ID, services.ComputeBackupNextRun(job.Schedule, job.Timezone, time.Now())); err != nil {
			log.Printf("platform backup: job %d: recording the manual run: %v", job.ID, err)
		}
	}
	if rerr != nil {
		status := 500
		if errors.Is(rerr, services.ErrNoBackupPassphrase) ||
			errors.Is(rerr, services.ErrNoBackupStorage) ||
			errors.Is(rerr, services.ErrNodeLocalPlatformBackup) ||
			errors.Is(rerr, models.ErrEmptyPlatformBackupSelection) ||
			errors.Is(rerr, store.ErrPlatformRunInProgress) {
			// A refusal by policy is the system working. Answering 500 puts it
			// in the same bucket as a broken queue, which is what alerting and
			// any API client key off.
			status = http.StatusConflict
		}
		// WriteHeader BEFORE the body. Writing the body sends 200 by itself, so
		// the call the other way round arrived too late and every failed run -
		// including the refusal by policy this block exists to distinguish -
		// answered 200 with success:false. Measured on production.
		//
		// The run id is returned even on failure when one was opened, so the
		// screen can show WHICH run to look at rather than only that something
		// went wrong.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": false, "message": rerr.Error(), "runId": runID,
		})
		return
	}
	// Pruned here as well as on the scheduled path: retention that only applied
	// to automatic runs would let a job run by hand every day keep every bundle
	// it ever wrote.
	h.scheduler().Prune(r.Context(), job.ID)
	json.NewEncoder(w).Encode(map[string]any{"success": true, "runId": runID})
}

// scheduler is the same object main.go starts, built here for its Prune only.
func (h *PlatformBackupHandler) scheduler() *services.PlatformBackupScheduler {
	return services.NewPlatformBackupScheduler(h.d.Store, nil, h.Runner, h.DeleteRunArchive)
}

// ListRuns GET /api/platform-backups/jobs/{id}/runs
func (h *PlatformBackupHandler) ListRuns(w http.ResponseWriter, r *http.Request) {
	job, ok := h.loadJob(w, r)
	if !ok {
		return
	}
	runs, err := h.d.Store.ListPlatformBackupRuns(job.ID, 50)
	if err != nil {
		httpx.SendJSONError(w, "Database error", 500)
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"success": true, "runs": runs})
}

// DownloadRun GET /api/platform-backups/runs/{id}/download
//
// Streamed through Core rather than redirected to a presigned URL. A presigned
// link to a platform bundle is a bearer token for the whole installation that
// outlives the session and travels in a URL - through browser history, a proxy
// log and anything that records one.
func (h *PlatformBackupHandler) DownloadRun(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(mux.Vars(r)["id"])
	if err != nil {
		httpx.SendJSONError(w, "Invalid run id", http.StatusBadRequest)
		return
	}
	run, err := h.d.Store.GetPlatformBackupRun(id)
	if err != nil || run == nil {
		httpx.SendJSONError(w, "Run not found", http.StatusNotFound)
		return
	}
	if run.Status != "success" || run.StorageKey == "" {
		httpx.SendJSONError(w, "This run produced no archive", http.StatusConflict)
		return
	}
	bs, err := services.ResolveJobStorage(h.d.Store, run.StorageID, "")
	if err != nil {
		httpx.SendJSONError(w, "The storage this run wrote to is not available", http.StatusConflict)
		return
	}
	store, err := backupstorage.Open(r.Context(), bs, NewBackupHandler(h.d).backupDeps())
	if err != nil {
		httpx.SendJSONError(w, "Could not open the storage", 500)
		return
	}
	rc, err := store.Get(r.Context(), run.StorageKey)
	if err != nil {
		httpx.SendJSONError(w, "The archive could not be read", 500)
		return
	}
	defer rc.Close()

	name := fmt.Sprintf("dylaris-platform-%d-%s.dylaris-bundle", run.ID, run.StartedAt.UTC().Format("20060102-150405"))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	if run.SizeBytes > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(run.SizeBytes, 10))
	}
	io.Copy(w, rc)
}

// ListTargets GET /api/platform-backups/targets
//
// What the selection screen offers. The BYON flag travels with each row because
// the panel filters on it, and "all BYON servers" is only a meaningful choice on
// a store-connected platform - a self-hoster has no BYON tenants to tell apart.
func (h *PlatformBackupHandler) ListTargets(w http.ResponseWriter, r *http.Request) {
	targets, err := h.d.Store.ListBackupTargetServers()
	if err != nil {
		httpx.SendJSONError(w, "Database error", 500)
		return
	}
	json.NewEncoder(w).Encode(map[string]any{
		"success":     true,
		"targets":     targets,
		"byonOffered": h.d.StoreEnabled,
	})
}

// ───────────── Passphrase ─────────────

// PassphraseStatus GET /api/platform-backups/passphrase - whether one is set,
// never what it is.
func (h *PlatformBackupHandler) PassphraseStatus(w http.ResponseWriter, r *http.Request) {
	v, err := settingOrUnset(h.d.Store, services.PlatformBackupPassphraseSetting)
	if err != nil {
		httpx.SendJSONError(w, "Database error", 500)
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"success": true, "isSet": v != ""})
}

type setPassphraseRequest struct {
	Passphrase string `json:"passphrase"`
	// Replace must be sent when one is already set. Not a formality: bundles
	// already written keep the OLD passphrase, and nothing re-encrypts them.
	Replace bool `json:"replace"`
}

// SetPassphrase PUT /api/platform-backups/passphrase
func (h *PlatformBackupHandler) SetPassphrase(w http.ResponseWriter, r *http.Request) {
	var req setPassphraseRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.SendJSONError(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if len(req.Passphrase) < crypto.MinPassphraseLength {
		httpx.SendJSONError(w, fmt.Sprintf("The passphrase must be at least %d characters", crypto.MinPassphraseLength), http.StatusBadRequest)
		return
	}
	existing, err := settingOrUnset(h.d.Store, services.PlatformBackupPassphraseSetting)
	if err != nil {
		httpx.SendJSONError(w, "Database error", 500)
		return
	}
	if existing != "" && !req.Replace {
		// Refused rather than overwritten, because the consequence is invisible
		// at the moment of the change and only appears at a restore: every
		// bundle written under the old passphrase still needs the old one.
		httpx.SendJSONError(w,
			"A backup passphrase is already set. Replacing it does not re-encrypt bundles already written - those still need the old passphrase. Send replace: true to confirm.",
			http.StatusConflict)
		return
	}
	if err := h.d.Store.SetSetting(services.PlatformBackupPassphraseSetting, req.Passphrase); err != nil {
		httpx.SendJSONError(w, "Database error", 500)
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"success": true})
}

// ───────────── wiring ─────────────

// Runner exposes the same factory to the scheduler, which lives in package
// services and cannot reach the unexported provider builders here.
func (h *PlatformBackupHandler) Runner() (*services.PlatformBackupRunner, error) {
	return h.runner()
}

// DeleteRunArchive removes the bundle one run wrote.
//
// Resolved through the run's OWN recorded storage, not the job's current one: a
// job whose destination was changed must still be able to prune what it wrote
// to the old one.
func (h *PlatformBackupHandler) DeleteRunArchive(ctx context.Context, run *models.PlatformBackupRun) error {
	if run == nil || run.StorageKey == "" {
		return nil
	}
	bs, err := services.ResolveJobStorage(h.d.Store, run.StorageID, "")
	if err != nil {
		return err
	}
	if bs.Provider == "node-local" {
		// Recorded by a Core that still took node-local for a destination, which
		// stored nothing. An error here would keep the run and its job forever.
		return nil
	}
	st, err := backupstorage.Open(ctx, bs, NewBackupHandler(h.d).backupDeps())
	if err != nil {
		return err
	}
	return st.Delete(ctx, run.StorageKey)
}

// runner builds a PlatformBackupRunner from this Core's own configuration.
//
// Built per request rather than held: the destination, the core storage config
// and the database version can all change under a running Core, and every other
// provider in this codebase resolves per request too.
func (h *PlatformBackupHandler) runner() (*services.PlatformBackupRunner, error) {
	if h.d.PlatformDB.Name == "" {
		return nil, errors.New("this Core does not know how to reach its own database for a backup")
	}
	return &services.PlatformBackupRunner{
		Store:         h.d.Store,
		Release:       h.d.ReleaseVersion,
		ClusterSecret: h.d.ClusterSecret,
		WorkDir:       h.d.PlatformBackupWorkDir,
		DB:            h.d.PlatformDB,
		ServerMajor:   h.d.PlatformDBMajor,

		OpenDest: func(ctx context.Context, bs *models.BackupStorage) (services.BundleDestination, error) {
			return backupstorage.Open(ctx, bs, NewBackupHandler(h.d).backupDeps())
		},
		OpenCoreStorage: func(area string) (services.CoreStorageArea, error) {
			if area != "modpacks" {
				return nil, fmt.Errorf("unknown Core storage area %q", area)
			}
			prov, err := h.d.CoreStorage.BuildProvider(corestorage.PrefixModpacks)
			if err != nil {
				return nil, err
			}
			return &coreStorageArea{prov: prov}, nil
		},
		TriggerServerBackup: h.triggerServerBackup,
		MetricsConfigured: func() bool {
			return services.LoadMetricsDBTarget(h.d.Store).Configured()
		},
		DumpMetrics: func(ctx context.Context, dest io.Writer) (string, error) {
			return services.DumpMetricsDB(ctx, services.LoadMetricsDBTarget(h.d.Store), dest)
		},
	}, nil
}

// triggerServerBackup runs a server's OWN backup jobs.
//
// Its own jobs, not a fresh archive taken by Core: the archive then lands under
// that server owner's quota, retention and destination and stays individually
// restorable, and no world travels through Core. A server with no job at all is
// an error rather than a silent success - the operator selected it, and
// pretending it was covered is the one answer that gets someone hurt later.
func (h *PlatformBackupHandler) triggerServerBackup(ctx context.Context, serverID int) (string, error) {
	jobs, err := h.d.Store.ListBackupJobs(serverID)
	if err != nil {
		return "", fmt.Errorf("reading the server's backup jobs: %w", err)
	}
	var refs []string
	failed := false
	for i := range jobs {
		if !jobs[i].Enabled {
			continue
		}
		ref, err := h.startOrQueueForPlatform(ctx, &jobs[i])
		if err != nil {
			// The other jobs are still started, and named beside the failure.
			failed = true
			ref = fmt.Sprintf("job %q: %v", jobs[i].Name, err)
		}
		refs = append(refs, ref)
	}
	if len(refs) == 0 {
		return "", errors.New("this server has no enabled backup job, so a platform run cannot cover it")
	}
	if failed {
		return "", errors.New(strings.Join(refs, ", "))
	}
	return strings.Join(refs, ", "), nil
}

// startOrQueueForPlatform starts one job of a server, or hands it to the backup
// scheduler when another job of the server is running: a server backs up one
// job at a time, so every job after the first met that refusal. The scheduler
// waits for the running one and then starts it. For an "every <n>h" job the
// interval counts from that run on.
func (h *PlatformBackupHandler) startOrQueueForPlatform(ctx context.Context, job *models.BackupJob) (string, error) {
	runID, err := h.startBackupRunForPlatform(ctx, job)
	if err == nil {
		return fmt.Sprintf("run %d", runID), nil
	}
	if !errors.Is(err, errBackupAlreadyRunning) {
		return "", err
	}
	runs, err := h.d.Store.ListBackupRuns(job.ID, 1)
	if err != nil {
		return "", fmt.Errorf("reading its last run: %w", err)
	}
	if len(runs) > 0 && runs[0].Status == "running" {
		return fmt.Sprintf("run %d (already in progress)", runs[0].ID), nil
	}
	if err := h.d.Store.QueueBackupJob(job.ID, time.Now()); err != nil {
		return "", fmt.Errorf("queueing it: %w", err)
	}
	return fmt.Sprintf("job %q queued", job.Name), nil
}

// startBackupRunForPlatform dispatches one server backup job through the same
// path the manual trigger uses, so quota, storage resolution and the run record
// behave identically.
func (h *PlatformBackupHandler) startBackupRunForPlatform(ctx context.Context, job *models.BackupJob) (int, error) {
	return NewBackupHandler(h.d).startBackupRun(ctx, job)
}

// coreStorageArea adapts a scoped Core storage provider to what the runner
// needs: enumerate, and open one object.
type coreStorageArea struct {
	prov storage.StorageProvider
}

func (a *coreStorageArea) Walk(ctx context.Context) ([]services.BundleFile, error) {
	// ListFiles returns ONE directory level on every backend, so the full key
	// space needs the recursive walk rather than a single listing.
	files, err := storage.WalkProvider(ctx, a.prov, "")
	if err != nil {
		return nil, err
	}
	out := make([]services.BundleFile, 0, len(files))
	for _, f := range files {
		out = append(out, services.BundleFile{Key: f.Key, Size: f.Size})
	}
	return out, nil
}

func (a *coreStorageArea) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	return a.prov.GetFile(ctx, key)
}

func scheduleOrManual(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "manual"
	}
	return s
}

func derefInt(v *int, fallback int) int {
	if v == nil {
		return fallback
	}
	return *v
}

func derefBool(v *bool, fallback bool) bool {
	if v == nil {
		return fallback
	}
	return *v
}

func (h *PlatformBackupHandler) loadJob(w http.ResponseWriter, r *http.Request) (*models.PlatformBackupJob, bool) {
	id, err := strconv.Atoi(mux.Vars(r)["id"])
	if err != nil {
		httpx.SendJSONError(w, "Invalid job id", http.StatusBadRequest)
		return nil, false
	}
	job, err := h.d.Store.GetPlatformBackupJob(id)
	if err != nil || job == nil {
		httpx.SendJSONError(w, "Job not found", http.StatusNotFound)
		return nil, false
	}
	return job, true
}

// platformRunBudget bounds a platform backup or restore started by hand, now
// that it outlives the request: under the six hours after which a run still
// "running" is taken for one a stopped Core left behind.
const platformRunBudget = 3 * time.Hour
