package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"dylaris-core/models"
	"dylaris-core/pkg/netguard"
	backupstorage "dylaris-core/storage/backup"
	"dylaris-pkg/queue"
)

// Document F, the scheduler's half: what a dispatched backup command carries on
// object storage, the version gate in front of it, and the three places an
// upload that will never complete is aborted.

func (f *transferFakeStore) GetNodeByID(id int) (*models.Node, error) {
	switch id {
	case 5:
		return &models.Node{ID: 5, Token: "node-hosting"}, nil
	case 6:
		return &models.Node{ID: 6, Token: "node-other"}, nil
	}
	return nil, errors.New("no such node")
}

func (f *transferFakeStore) ListAbandonedBackupRuns(time.Time, int) ([]models.BackupRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []models.BackupRun
	for _, r := range f.runs {
		if r.Status == "running" {
			out = append(out, *r)
		}
	}
	return out, nil
}

func (f *transferFakeStore) CreateBackupRun(r *models.BackupRun) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := *r
	cp.ID = 2
	f.runs[2] = &cp
	return 2, nil
}

func (f *transferFakeStore) ListDueBackupJobs(time.Time) ([]models.BackupJob, error) {
	return f.due, nil
}

func (f *transferFakeStore) SetBackupJobScheduled(_ *models.BackupJob, _ time.Time, next *time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.advanced++
	f.next = next
	return nil
}

func (f *transferFakeStore) SetBackupJobSkipped(_ *models.BackupJob, _ time.Time, reason string, next *time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.skipped++
	f.skipReason = reason
	f.next = next
	return nil
}

func (f *transferFakeStore) StartBackupRunIfIdle(r *models.BackupRun) (int, bool, error) {
	if f.busy {
		return 0, false, nil
	}
	id, err := f.CreateBackupRun(r)
	return id, err == nil, err
}

// ListBackupRuns answers only the newest run of a job, as the scheduler asks.
func (f *transferFakeStore) ListBackupRuns(jobID, _ int) ([]models.BackupRun, error) {
	if f.busy && !f.busyOther {
		return []models.BackupRun{{JobID: jobID, Status: "running"}}, nil
	}
	return []models.BackupRun{{JobID: jobID, Status: "success"}}, nil
}

func (f *transferFakeStore) SetBackupRunManifest(int, string) error        { return nil }
func (f *transferFakeStore) ListServerModSubServers(int) ([]string, error) { return nil, nil }
func (f *transferFakeStore) GetSubServerInstall(int, string) (*models.SubServerInstall, error) {
	return nil, nil
}
func (f *transferFakeStore) ListServerMods(int, string) ([]models.ServerMod, error) { return nil, nil }

// Not node-local mode, so the per-server node-local cap stays out of the way.
func (f *transferFakeStore) GetSetting(key string) (string, error) {
	switch key {
	case "backup.mode":
		return "s3", nil
	case SettingBackupDefaultUserQuota:
		return f.quotaGB, nil
	case "backup.share_quota_with_server":
		if f.shareErr != nil {
			return "", f.shareErr
		}
		return fmt.Sprintf("%t", f.shareQuota), nil
	}
	return "", nil
}

func (f *transferFakeStore) aborts(prov *fakeMultipartStorage) []string {
	prov.mu.Lock()
	defer prov.mu.Unlock()
	return append([]string(nil), prov.aborted...)
}

func transferScheduler(st *transferFakeStore, prov *fakeMultipartStorage, rdb *redis.Client) *BackupScheduler {
	b := &BackupScheduler{store: st, redis: rdb}
	if rdb != nil {
		b.queue = NewQueueService(rdb)
	}
	b.SetConnection(func(int, string) (backupstorage.Storage, error) { return prov, nil })
	return b
}

// dispatchedCommands returns the raw JSON of every command queued for a node.
func dispatchedCommands(t *testing.T, rdb *redis.Client, token string) []string {
	t.Helper()
	msgs, err := rdb.XRange(context.Background(), "dylaris:node:"+token+":cmds", "-", "+").Result()
	if err != nil {
		t.Fatalf("read command stream: %v", err)
	}
	var out []string
	for _, m := range msgs {
		out = append(out, m.Values["data"].(string))
	}
	return out
}

// A tenant-owned connection row, so the platform allowance does not apply.
func ownedConnectionStorage() *models.BackupStorage {
	owner := "alice"
	return &models.BackupStorage{ID: 3, Name: "R2", Provider: "connection", OwnerID: &owner,
		Config: json.RawMessage(`{"connectionId":1,"prefix":"backups","accessKeyId":"AKIA_LEAK","secretAccessKey":"leak-secret"}`)}
}

// The dispatched command on object storage: "upload":"multipart", the storage
// key, and nothing a node could use without Core - no URL, no credential.
func TestDispatch_ObjectStorageCommandCarriesNoSecretAndNoURL(t *testing.T) {
	st := newTransferFakeStore()
	st.storage = ownedConnectionStorage()
	st.servers[100].UUID = "srv-uuid"
	rdb := heartbeatRedis(t, map[string]string{"node-hosting": presignedMultipartSince})
	b := transferScheduler(st, &fakeMultipartStorage{}, rdb)

	if err := b.dispatch(context.Background(), models.BackupJob{ID: 10, ServerID: 100, Schedule: "every 1d"}); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	cmds := dispatchedCommands(t, rdb, "node-hosting")
	if len(cmds) != 1 {
		t.Fatalf("commands = %d, want 1", len(cmds))
	}
	raw := cmds[0]
	var cmd map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &cmd); err != nil {
		t.Fatalf("decode command: %v", err)
	}
	if cmd["upload"] != "multipart" {
		t.Errorf("upload = %v, want multipart", cmd["upload"])
	}
	if key, _ := cmd["storageKey"].(string); !strings.HasPrefix(key, "backups/srv-uuid/job-10/") {
		t.Errorf("storageKey = %q", key)
	}
	for _, forbidden := range []string{"presignedPutUrl", "presignedGetUrl", "X-Amz-", "http://", "https://", "AKIA_LEAK", "leak-secret", "accessKeyId", "secretAccessKey"} {
		if strings.Contains(raw, forbidden) {
			t.Errorf("command contains %q: %s", forbidden, raw)
		}
	}
	if storage, _ := cmd["storage"].(map[string]interface{}); storage == nil || len(storage["config"].(map[string]interface{})) != 0 {
		t.Errorf("storage = %v, want the row with an empty config", cmd["storage"])
	}
}

// An old or unknown node is not sent the command at all, and the run says why.
func TestDispatch_RefusesANodeTooOldAndFailsTheRun(t *testing.T) {
	for name, versions := range map[string]map[string]string{
		"older release": {"node-hosting": "2026.09.14"},
		"garbage":       {"node-hosting": "dev"},
		"no heartbeat":  {},
	} {
		t.Run(name, func(t *testing.T) {
			st := newTransferFakeStore()
			st.storage = ownedConnectionStorage()
			rdb := heartbeatRedis(t, versions)
			b := transferScheduler(st, &fakeMultipartStorage{}, rdb)

			err := b.dispatch(context.Background(), models.BackupJob{ID: 10, ServerID: 100, Schedule: "every 1d"})
			if !errors.Is(err, ErrNodeUpdateRequired) {
				t.Fatalf("err = %v, want ErrNodeUpdateRequired", err)
			}
			if cmds := dispatchedCommands(t, rdb, "node-hosting"); len(cmds) != 0 {
				t.Fatalf("a command reached the node: %v", cmds)
			}
			if len(st.updates) != 1 || st.updates[0].id != 2 || st.updates[0].status != "failed" ||
				!strings.Contains(st.updates[0].message, "must be updated") {
				t.Fatalf("updates = %+v, want run 2 failed with the update message", st.updates)
			}
		})
	}
}

// A failed report for a run with an upload aborts that upload, through the real
// subscription the node publishes on.
func TestConsumeResults_AbortsTheUploadOfAFailedRun(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { rdb.Close() })

	st := newTransferFakeStore()
	st.runs[1].UploadID, st.runs[1].PartSize = "upload-live", backupPartSize
	prov := &fakeMultipartStorage{}
	b := transferScheduler(st, prov, nil)
	b.redis = rdb

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go b.consumeResults(ctx)

	data, _ := json.Marshal(map[string]interface{}{"runId": 1, "status": "failed", "error": "upload failed: put status 500"})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(st.aborts(prov)) == 0 {
		rdb.Publish(ctx, queue.BackupResultsChannel("node-hosting"), data)
		time.Sleep(20 * time.Millisecond)
	}
	if got := st.aborts(prov); len(got) == 0 || got[0] != "upload-live" {
		t.Fatalf("aborted = %v, want upload-live", got)
	}
	// The abort and the delete are one step; the delete follows it.
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && len(prov.deletes()) == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if got := prov.deletes(); len(got) == 0 || got[0] != st.runs[1].StorageKey {
		t.Fatalf("deleted = %v, want the run's own key %s: an archive Core completed before the failure report must not stay", got, st.runs[1].StorageKey)
	}
}

// A run that succeeded stays succeeded: the failure a redelivered command
// reports afterwards must neither overwrite it nor abort anything.
func TestApplyBackupReport_ASucceededRunStaysSucceeded(t *testing.T) {
	for _, report := range []string{"failed", "running", "success"} {
		if apply, _ := applyBackupReport(report, "success", time.Now()); apply {
			t.Errorf("a %q report was applied to a succeeded run", report)
		}
	}
}

func TestReapAbandonedRuns_AbortsTheUpload(t *testing.T) {
	st := newTransferFakeStore()
	st.runs[1].StartedAt = time.Now().Add(-8 * time.Hour)
	st.runs[1].UploadID, st.runs[1].PartSize = "upload-stale", backupPartSize
	prov := &fakeMultipartStorage{}

	transferScheduler(st, prov, nil).reapAbandonedRuns(context.Background(), time.Now())

	if len(st.updates) != 1 || st.updates[0].status != "failed" {
		t.Fatalf("updates = %+v, want the run closed as failed", st.updates)
	}
	if got := st.aborts(prov); len(got) != 1 || got[0] != "upload-stale" {
		t.Fatalf("aborted = %v, want upload-stale", got)
	}
	if got := prov.deletes(); len(got) != 1 || got[0] != st.runs[1].StorageKey {
		t.Fatalf("deleted = %v, want exactly the run's own key", got)
	}
	if st.updates[0].size != 0 || !strings.Contains(st.updates[0].message, "are deleted") {
		t.Errorf("update = %+v, want size 0 and a message saying the upload was discarded", st.updates[0])
	}
}

func TestReapAbandonedRuns_NoUploadNoAbort(t *testing.T) {
	st := newTransferFakeStore()
	st.runs[1].StartedAt = time.Now().Add(-8 * time.Hour)
	prov := &fakeMultipartStorage{}

	transferScheduler(st, prov, nil).reapAbandonedRuns(context.Background(), time.Now())

	if got := st.aborts(prov); len(got) != 0 {
		t.Fatalf("aborted = %v for a run that never started an upload", got)
	}
}

// The reaper lists a batch and works through it with storage calls in between.
// A listed run whose upload Core completes (or whose node reports success) in
// that window was closed as failed anyway, and its finished archive deleted.
func TestReapAbandonedRuns_LeavesARunThatFinishedMeanwhile(t *testing.T) {
	for _, tc := range []struct {
		name   string
		finish func(r *models.BackupRun)
	}{
		{"core completed the upload", func(r *models.BackupRun) { n := int64(42); r.UploadedBytes = &n }},
		{"the node reported success", func(r *models.BackupRun) { r.Status = "success" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := newTransferFakeStore()
			st.runs[1].StartedAt = time.Now().Add(-8 * time.Hour)
			st.runs[1].UploadID, st.runs[1].PartSize = "upload-late", backupPartSize
			st.beforeUpdate = tc.finish
			prov := &fakeMultipartStorage{}

			transferScheduler(st, prov, nil).reapAbandonedRuns(context.Background(), time.Now())

			if st.runs[1].Status == "failed" {
				t.Fatalf("a run that finished meanwhile was closed as failed")
			}
			if got := prov.deletes(); len(got) != 0 {
				t.Fatalf("deleted = %v, the finished archive is gone", got)
			}
			if got := st.aborts(prov); len(got) != 0 {
				t.Fatalf("aborted = %v for a finished upload", got)
			}
		})
	}
}

// A run whose upload Core completed and measured, and whose node report was
// lost (a Core rolling deploy drops Pub/Sub messages), is a good backup. The
// reaper closes it as a success with Core's size and deletes nothing.
func TestReapAbandonedRuns_KeepsAnUploadCoreCompleted(t *testing.T) {
	st := newTransferFakeStore()
	st.runs[1].StartedAt = time.Now().Add(-8 * time.Hour)
	st.runs[1].UploadID, st.runs[1].PartSize = "upload-done", backupPartSize
	size := int64(3 << 30)
	st.runs[1].UploadedBytes = &size
	prov := &fakeMultipartStorage{}

	transferScheduler(st, prov, nil).reapAbandonedRuns(context.Background(), time.Now())

	if len(st.updates) != 1 || st.updates[0].status != "success" || st.updates[0].size != size {
		t.Fatalf("updates = %+v, want the run closed as success with Core's size", st.updates)
	}
	if got := st.aborts(prov); len(got) != 0 {
		t.Errorf("aborted = %v: a completed upload was aborted", got)
	}
	if got := prov.deletes(); len(got) != 0 {
		t.Errorf("deleted = %v: a completed backup was deleted", got)
	}
}

// A tenant's own s3 bucket is presigned against the endpoint they typed, so
// the node is told to refuse non-public addresses for its transfers. A row on
// a platform-managed connection is not, the operator chose that endpoint.
func TestDispatch_ATenantBucketAsksTheNodeToGuardItsTransfers(t *testing.T) {
	owner := "alice"
	netguard.SetPrivateAllow([]netip.Prefix{netip.MustParsePrefix("192.168.1.0/24")})
	t.Cleanup(func() { netguard.SetPrivateAllow(nil) })
	for _, tc := range []struct {
		name    string
		storage *models.BackupStorage
		want    bool
	}{
		{"own s3 bucket", &models.BackupStorage{ID: 3, Name: "mine", Provider: "s3", OwnerID: &owner,
			Config: json.RawMessage(`{"endpoint":"https://s3.example.com","bucket":"b","accessKeyId":"k","secretAccessKey":"s"}`)}, true},
		{"platform connection", ownedConnectionStorage(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := newTransferFakeStore()
			st.storage = tc.storage
			st.servers[100].UUID = "srv-uuid"
			rdb := heartbeatRedis(t, map[string]string{"node-hosting": presignedMultipartSince})
			b := transferScheduler(st, &fakeMultipartStorage{}, rdb)
			if err := b.dispatch(context.Background(), models.BackupJob{ID: 10, ServerID: 100, Schedule: "every 1d"}); err != nil {
				t.Fatalf("dispatch: %v", err)
			}
			cmds := dispatchedCommands(t, rdb, "node-hosting")
			if len(cmds) != 1 {
				t.Fatalf("commands = %d, want 1", len(cmds))
			}
			var cmd map[string]interface{}
			if err := json.Unmarshal([]byte(cmds[0]), &cmd); err != nil {
				t.Fatal(err)
			}
			if got := cmd["guardedTransfer"] == true; got != tc.want {
				t.Fatalf("guardedTransfer = %v, want %v: %s", cmd["guardedTransfer"], tc.want, cmds[0])
			}
			// The operator's allow list rides along with a guarded transfer
			// only; an unguarded one has nothing to widen.
			if _, got := cmd["allowPrivate"]; got != tc.want {
				t.Fatalf("allowPrivate present = %v, want %v: %s", got, tc.want, cmds[0])
			}
		})
	}
}

// B06: the node counts its node-local backup folder toward the server's disk
// limit only when the platform shares the quota, so every run tells it. Sent
// on any storage: the setting is platform-wide and the node keeps the last
// value. Sent as false too: an absent field is an older Core, which the node
// must keep charging to the server.
func TestDispatch_TellsTheNodeWhetherBackupsShareTheServerQuota(t *testing.T) {
	for _, share := range []bool{false, true} {
		t.Run(fmt.Sprintf("share=%t", share), func(t *testing.T) {
			st := newTransferFakeStore()
			st.storage = ownedConnectionStorage()
			st.shareQuota = share
			st.servers[100].UUID = "srv-uuid"
			rdb := heartbeatRedis(t, map[string]string{"node-hosting": presignedMultipartSince})
			b := transferScheduler(st, &fakeMultipartStorage{}, rdb)
			if err := b.dispatch(context.Background(), models.BackupJob{ID: 10, ServerID: 100, Schedule: "every 1d"}); err != nil {
				t.Fatalf("dispatch: %v", err)
			}
			cmds := dispatchedCommands(t, rdb, "node-hosting")
			if len(cmds) != 1 {
				t.Fatalf("commands = %d, want 1", len(cmds))
			}
			var cmd map[string]interface{}
			if err := json.Unmarshal([]byte(cmds[0]), &cmd); err != nil {
				t.Fatal(err)
			}
			if got, ok := cmd["shareQuotaWithServer"].(bool); !ok || got != share {
				t.Fatalf("shareQuotaWithServer = %v, want %v: %s", cmd["shareQuotaWithServer"], share, cmds[0])
			}
		})
	}
}

// R54-03: a failed settings read is not "separate budget". The node takes an
// explicit false as a mode change and re-tags every backup folder off the
// server quota, so an unreadable setting sends no field: the node keeps its
// mode.
func TestDispatch_UnreadableShareSettingSendsNoField(t *testing.T) {
	st := newTransferFakeStore()
	st.storage = ownedConnectionStorage()
	st.shareErr = errors.New("settings snapshot: timeout")
	st.servers[100].UUID = "srv-uuid"
	rdb := heartbeatRedis(t, map[string]string{"node-hosting": presignedMultipartSince})
	b := transferScheduler(st, &fakeMultipartStorage{}, rdb)
	if err := b.dispatch(context.Background(), models.BackupJob{ID: 10, ServerID: 100, Schedule: "every 1d"}); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	cmds := dispatchedCommands(t, rdb, "node-hosting")
	if len(cmds) != 1 {
		t.Fatalf("commands = %d, want 1", len(cmds))
	}
	var cmd map[string]interface{}
	if err := json.Unmarshal([]byte(cmds[0]), &cmd); err != nil {
		t.Fatal(err)
	}
	if v, ok := cmd["shareQuotaWithServer"]; ok {
		t.Fatalf("shareQuotaWithServer = %v sent on a read error: %s", v, cmds[0])
	}
}

// The operator's allow list describes the operator's network: a platform node
// gets it, a BYON node (in its customer's network) never does.
func TestPrivateAllowFor(t *testing.T) {
	netguard.SetPrivateAllow([]netip.Prefix{netip.MustParsePrefix("192.168.1.10/32")})
	t.Cleanup(func() { netguard.SetPrivateAllow(nil) })
	customer, empty := "bob", ""
	for _, tc := range []struct {
		name string
		node *models.Node
		want bool
	}{
		{"platform node", &models.Node{ID: 1}, true},
		{"external platform node", &models.Node{ID: 2, Tags: "external"}, true},
		{"empty owner reads as platform", &models.Node{ID: 3, OwnerID: &empty}, true},
		{"BYON node", &models.Node{ID: 4, OwnerID: &customer}, false},
		{"no node", nil, false},
	} {
		if got := PrivateAllowFor(tc.node) != nil; got != tc.want {
			t.Errorf("%s: list sent = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A job whose storage no longer resolves is skipped with the reason, so
// next_run_at moves on and the panel says why. Returning the error left the job
// due on every tick forever, with nothing but a log line.
func TestDispatch_AStorageThatNoLongerResolvesSkipsTheRun(t *testing.T) {
	bob := "bob"
	for _, tc := range []struct {
		name    string
		storage *models.BackupStorage
		want    string
	}{
		{"another account's storage", &models.BackupStorage{ID: 3, Name: "theirs", Provider: "s3", OwnerID: &bob}, "another account"},
		{"storage gone", nil, "no longer exists"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := newTransferFakeStore()
			st.storage = tc.storage
			rdb := heartbeatRedis(t, map[string]string{"node-hosting": presignedMultipartSince})
			b := transferScheduler(st, &fakeMultipartStorage{}, rdb)
			sid := 3
			if err := b.dispatch(context.Background(), models.BackupJob{ID: 10, ServerID: 100, Schedule: "every 1d", StorageID: &sid}); err != nil {
				t.Fatalf("dispatch: %v", err)
			}
			if st.skipped != 1 || !strings.Contains(st.skipReason, tc.want) {
				t.Fatalf("skipped = %d, reason %q, want one skip naming %q", st.skipped, st.skipReason, tc.want)
			}
			if cmds := dispatchedCommands(t, rdb, "node-hosting"); len(cmds) != 0 {
				t.Fatalf("a command reached the node: %v", cmds)
			}
		})
	}
}
