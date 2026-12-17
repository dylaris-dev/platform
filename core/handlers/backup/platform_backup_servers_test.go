package backup

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"dylaris-core/models"
)

// oneAtATimeStore refuses a run while another job of the server has one, as the
// real StartBackupRunIfIdle does.
type oneAtATimeStore struct {
	*presignedOnlyStore
	jobs    []models.BackupJob
	running int // the job whose run is in progress, 0 for none
	queued  []int
}

func (f *oneAtATimeStore) ListBackupJobs(int) ([]models.BackupJob, error) { return f.jobs, nil }
func (f *oneAtATimeStore) StartBackupRunIfIdle(r *models.BackupRun) (int, bool, error) {
	if f.running != 0 {
		return 0, false, nil
	}
	f.running = r.JobID
	return 2, true, nil
}
func (f *oneAtATimeStore) ListBackupRuns(jobID, _ int) ([]models.BackupRun, error) {
	if jobID == f.running {
		return []models.BackupRun{{ID: 2, JobID: jobID, Status: "running"}}, nil
	}
	return nil, nil
}
func (f *oneAtATimeStore) QueueBackupJob(id int, _ time.Time) error {
	f.queued = append(f.queued, id)
	return nil
}

// A server backs up one job at a time, so the second job of a server was
// refused the moment the first had started, and the whole server was reported
// as failed on every platform run.
func TestAPlatformBackupCoversEveryJobOfAServer(t *testing.T) {
	for _, tc := range []struct {
		name    string
		running int
		queued  string
		want    string
	}{
		{"idle server", 0, "[12]", "run 2, job \"world\" queued"},
		{"its first job is already running", 11, "[12]", "run 2 (already in progress), job \"world\" queued"},
		{"another job is already running", 99, "[11 12]", "job \"full\" queued, job \"world\" queued"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, base, _, _ := presignedOnlyHandler(t, "9999.01.01", models.BackupRun{})
			st := &oneAtATimeStore{presignedOnlyStore: base, running: tc.running, jobs: []models.BackupJob{
				{ID: 11, ServerID: 100, Name: "full", Schedule: "manual", Enabled: true},
				{ID: 12, ServerID: 100, Name: "world", Schedule: "manual", Enabled: true},
				{ID: 13, ServerID: 100, Name: "off", Schedule: "manual"},
			}}
			d := h.d
			d.Store = st
			ref, err := (&PlatformBackupHandler{d: d}).triggerServerBackup(context.Background(), 100)
			if err != nil || ref != tc.want {
				t.Errorf("ref = %q, err = %v; want %q", ref, err, tc.want)
			}
			if got := fmt.Sprint(st.queued); got != tc.queued {
				t.Errorf("queued = %s, want %s", got, tc.queued)
			}
		})
	}
}

func (f *platformScheduleStore) GetBackupStorage(id int) (*models.BackupStorage, error) {
	if id == 7 {
		return &models.BackupStorage{ID: 7, Provider: "node-local"}, nil
	}
	return &models.BackupStorage{ID: id, Provider: "s3"}, nil
}

// A platform bundle belongs to no server, so node-local storage cannot hold it.
func TestAPlatformBackupJobCannotNameANodeLocalStorage(t *testing.T) {
	nodeLocal := 7
	for _, tc := range []struct {
		name   string
		job    *models.PlatformBackupJob // nil creates
		body   string
		status int
	}{
		{"create", nil, `{"name":"n","selection":{"database":true},"storageId":7}`, http.StatusBadRequest},
		{"create on object storage", nil, `{"name":"n","selection":{"database":true},"storageId":4}`, http.StatusOK},
		{"update to it", &models.PlatformBackupJob{ID: 3}, `{"selection":{"database":true},"storageId":7}`, http.StatusBadRequest},
		// A job stored before this check can still be switched off.
		{"disable a job already on it", &models.PlatformBackupJob{ID: 3, StorageID: &nodeLocal}, `{"enabled":false,"selection":{"database":true},"storageId":7}`, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := &platformScheduleStore{job: tc.job}
			h := &PlatformBackupHandler{d: testDeps(Deps{Store: st})}
			rec := httptest.NewRecorder()
			if tc.job == nil {
				h.CreateJob(rec, pbReq(http.MethodPost, tc.body, nil))
			} else {
				h.UpdateJob(rec, pbReq(http.MethodPatch, tc.body, map[string]string{"id": "3"}))
			}
			if rec.Code != tc.status {
				t.Errorf("status = %d, want %d: %s", rec.Code, tc.status, rec.Body.String())
			}
		})
	}
}

// Runs recorded as successes before node-local was refused stored nothing. They
// must not keep their job from ever being pruned or deleted.
func TestDeletingANodeLocalPlatformRunHasNothingToRemove(t *testing.T) {
	id := 7
	h := &PlatformBackupHandler{d: testDeps(Deps{Store: &platformScheduleStore{}})}
	if err := h.DeleteRunArchive(context.Background(), &models.PlatformBackupRun{ID: 1, StorageID: &id, StorageKey: "platform-backups/3/a.dylaris-bundle"}); err != nil {
		t.Errorf("DeleteRunArchive: %v", err)
	}
}
