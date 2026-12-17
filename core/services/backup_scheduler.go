package services

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"strings"
	"time"

	nodegrpc "dylaris-core/grpc"
	"dylaris-core/models"
	"dylaris-core/pkg/leader"
	backupstorage "dylaris-core/storage/backup"
	"dylaris-core/store"

	"dylaris-pkg/queue"

	"github.com/redis/go-redis/v9"
)

// BackupScheduler is leader-gated: it ticks every minute, lists due backup
// jobs, dispatches them to nodes via Redis, and advances next_run_at. It
// pushes commands directly to Redis (mirroring handlers.startBackupRun
// without the HTTP-specific bits) to avoid an import cycle with handlers.
type BackupScheduler struct {
	// restoreNodeSeen is when the reaper first saw a node reachable, per node,
	// while it held a restore past the deadline (see reapAbandonedRestores).
	restoreNodeSeen map[int]time.Time
	// restoreSeenPass is when that map was last brought up to date; a map older
	// than a couple of passes (this replica was not the leader) is not trusted.
	restoreSeenPass time.Time
	store           store.Store
	redis           *redis.Client
	queue           *QueueService      // publishes backup_run to the node's :cmds stream (BC1)
	registry        *nodegrpc.Registry // optional — required only for node-local retention deletes
	// nodeConnected overrides registry.IsConnected, for tests.
	nodeConnected func(nodeID int) bool
	leader        leader.Election
	// coreStorage opens the shared Core file storage as a backup backend.
	// Optional; required only for jobs whose storage row is "core-storage".
	coreStorage func(subPrefix string) (backupstorage.Storage, error)
	// connection opens a saved storage connection as a backup backend.
	// Optional; required only for jobs whose storage row is "connection".
	connection func(connectionID int, prefix string) (backupstorage.Storage, error)
	// storeEnabled mirrors config.StoreEnabled and reaches the backup
	// allowance, which has to tell "no billing plane exists" from "this owner
	// holds no entitlement" - the same distinction BillingLifecycleService
	// already carries for the over-limit sweep. Zero value false means
	// self-host, where the operator's Settings, Backups allowance is the answer.
	storeEnabled bool
	// releaseVersion goes into each run's manifest, as on the manual path.
	releaseVersion string
	// flags decides whether a run may go to the owner's own storage. Nil keeps
	// the behaviour from before the own-storage switch.
	flags *FeatureFlags
}

// SetFeatureFlags wires the own-storage switch into scheduled runs, so they
// pick the same storage the manual path does.
func (b *BackupScheduler) SetFeatureFlags(f *FeatureFlags) { b.flags = f }

// SetReleaseVersion records the release written into scheduled runs' manifests.
func (b *BackupScheduler) SetReleaseVersion(v string) { b.releaseVersion = v }

// SetStoreEnabled mirrors config.StoreEnabled into the scheduler. Without it the
// cron path would resolve a different allowance from the manual path for the
// same server, which is exactly the split this rebuild removes.
func (b *BackupScheduler) SetStoreEnabled(v bool) { b.storeEnabled = v }

func NewBackupScheduler(s store.Store, r *redis.Client, q *QueueService) *BackupScheduler {
	return &BackupScheduler{store: s, redis: r, queue: q}
}

// SetRegistry wires the gRPC mesh registry so the retention sweep can call
// into Nodes to delete node-local backups. Optional: a scheduler running
// without a registry simply logs and skips node-local deletes (the Node-side
// retention pass still trims its own folder).
func (b *BackupScheduler) SetRegistry(reg *nodegrpc.Registry) {
	b.registry = reg
}

// SetCoreStorage wires the builder that opens the shared Core file storage as
// a backup backend. Without it, backupstorage.Open refuses every job whose
// storage row is "core-storage", so the reaper's probe could never reach one:
// it reported "could not be determined" for the whole provider rather than
// present-or-absent, which is the answer the reaper exists to give.
//
// Supplied from main.go, which owns the AppState the builder needs. Optional,
// like SetRegistry: a scheduler without it still reaps, it just cannot inspect
// core-storage-backed archives.
func (b *BackupScheduler) SetCoreStorage(fn func(subPrefix string) (backupstorage.Storage, error)) {
	b.coreStorage = fn
}

// SetConnection wires the builder that opens a saved storage connection as a
// backup backend. Same shape and same reason as SetCoreStorage: without it,
// backupstorage.Open refuses every job whose storage row is "connection", which
// covers dispatch, the retention delete and the reaper's probe alike.
func (b *BackupScheduler) SetConnection(fn func(connectionID int, prefix string) (backupstorage.Storage, error)) {
	b.connection = fn
}

// SetLeader wires the leader-election gate. Without it the scheduler ticks
// + processes Pub/Sub messages on every Core (single-instance dev mode).
// With it, only the elected Core does the work — followers still subscribe
// to Pub/Sub but ignore the messages, which keeps the message shape on the
// node side unchanged. Conversion to XReadGroup for true competing-consumer
// semantics is a follow-up.
func (b *BackupScheduler) SetLeader(l leader.Election) { b.leader = l }

// Start runs the scheduler tick loop until ctx is cancelled. Polls every
// 60s — backup work isn't latency-sensitive and frequent polling would just
// hammer the DB. Also subscribes to backup result messages from nodes.
func (b *BackupScheduler) Start(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(60 * time.Second)
		defer ticker.Stop()
		if b.leader == nil || b.leader.IsLeader() {
			b.tick(ctx) // immediate first run only on the leader
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if b.leader != nil && !b.leader.IsLeader() {
					continue
				}
				b.tick(ctx)
			}
		}
	}()
	go b.consumeResults(ctx)
	go b.consumeRestoreResults(ctx)
}

// reporterMatchesServer reports whether the node that published on channel is
// the node that actually hosts serverID.
//
// This is the Core-side half of the per-node channel scoping (see
// queue.BackupResultsChannel). Redis already refuses a cross-node PUBLISH
// through the node's ACL, so reaching a mismatch here means either an ACL that
// was never applied or a credential with wider reach than a node's - both of
// which are exactly the cases a second, independent check is for.
//
// A channel the pattern matched but that carries no token, or a server/node this
// Core cannot load, is UNATTRIBUTABLE and returns false. Failing closed loses a
// result, which the reaper later closes as an unverified run; failing open lets
// an unattributable message write another tenant's backup_runs row.
func (b *BackupScheduler) reporterMatchesServer(channel string, serverID int, what string) bool {
	token, ok := queue.NodeTokenFromBackupChannel(channel)
	if !ok {
		log.Printf("%s: dropping a message on unattributable channel %q", what, channel)
		return false
	}
	srv, err := b.store.GetServerByID(serverID)
	if err != nil || srv == nil {
		logErrf("backup-scheduler", "%s: dropping a message from node %q: server %d could not be loaded: %v", what, token, serverID, err)
		return false
	}
	node, err := b.store.GetNodeByID(srv.NodeID)
	if err != nil || node == nil {
		logErrf("backup-scheduler", "%s: dropping a message from node %q: node %d could not be loaded: %v", what, token, srv.NodeID, err)
		return false
	}
	if node.Token != token {
		log.Printf("%s: DROPPED a message from node %q for server %d, which is hosted by a different node - a node may only report on its own runs",
			what, token, serverID)
		return false
	}
	return true
}

// consumeRestoreResults listens on every node's own restore channel and updates
// the backup_restores row with the outcome reported by the node that hosts the
// server. Pattern subscription, so the channel name identifies the publisher;
// see queue.BackupRestoresChannel.
func (b *BackupScheduler) consumeRestoreResults(ctx context.Context) {
	pubsub := b.redis.PSubscribe(ctx, queue.BackupRestoresPattern)
	defer pubsub.Close()
	ch := pubsub.Channel()
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-ch:
			if !ok {
				return
			}
			// Leader-gate: Pub/Sub broadcasts to every
			// subscriber, so without this guard each Core writes the
			// same backup_restores row N times. Only the leader updates.
			if b.leader != nil && !b.leader.IsLeader() {
				continue
			}
			b.handleRestoreResult(ctx, msg.Channel, msg.Payload)
		}
	}
}

// handleRestoreResult applies one result delivered on a node's restore channel.
func (b *BackupScheduler) handleRestoreResult(ctx context.Context, channel, payload string) {
	var result restoreResult
	if err := json.Unmarshal([]byte(payload), &result); err != nil {
		logErrf("backup-scheduler", "restore result: decode failed: %v", err)
		return
	}
	if result.RestoreID == 0 {
		return
	}
	// The restore row names the server directly, so the reporting node is
	// checked against it before anything is written.
	restore, err := b.store.GetBackupRestore(result.RestoreID)
	if err != nil || restore == nil {
		log.Printf("restore result: restore %d not found", result.RestoreID)
		return
	}
	if !b.reporterMatchesServer(channel, restore.ServerID, "restore result") {
		return
	}
	// serverUuid comes only from a node that also keeps the result
	// (RestoreResultKey); an older node keeps nothing the tick could race for.
	if result.ServerUUID == "" {
		b.applyRestoreResult(restore, result, true)
		return
	}
	// The node SETs before it PUBLISHes, so the tick can read the key too; the
	// row decides which of the two reconciles (applyRestoreResult). A key that
	// is gone was deleted after its row was written.
	key := queue.RestoreResultKey(result.ServerUUID, result.RestoreID)
	_, pttl, err := b.keptRestoreResult(ctx, key)
	if err == redis.Nil {
		return
	}
	if err != nil {
		logErrf("backup-scheduler", "restore result: reading %d failed, the next tick applies it: %v", result.RestoreID, err)
		return
	}
	if late := b.applyKeptRestoreResult(ctx, key, pttl, restore, result); late != "" {
		log.Printf("backup-scheduler: restore %d: applied its result as status only (%s); install, mod and sub-server rows were NOT reconciled", restore.ID, late)
	}
}

// restoreResult is what a node reports for a restore, on its channel and, from
// nodes that keep it, under queue.RestoreResultKey.
type restoreResult struct {
	RestoreID  int    `json:"restoreId"`
	Status     string `json:"status"`
	Error      string `json:"error"`
	ServerUUID string `json:"serverUuid"`
	Timestamp  int64  `json:"timestamp"` // Unix seconds, the node's clock: for logs only
}

// keptRestoreResultFresh bounds how old a kept result may be and still
// reconcile the install, mod and sub-server rows, measured on the Redis clock
// (see keptRestoreResult). The tick reads kept results
// every minute and a new leader ticks at once, so a result lost in a leader gap
// (lease 30s) is normally read well inside it; an older one was kept through a
// longer outage, and the customer may have changed the server since.
const keptRestoreResultFresh = 2 * time.Minute

// applyRestoreResult writes a node's result to restore's row and, on success,
// brings the install, mod and sub-server rows in line with the archive. The
// live consumer and the reaper both go through here, so a result the reaper
// finds kept is applied exactly as a delivered one would have been. Reports
// whether the row now holds the result. reconcile false writes only the row.
func (b *BackupScheduler) applyRestoreResult(restore *models.BackupRestore, result restoreResult, reconcile bool) bool {
	// Already final: a duplicate report must not re-run the installs
	// and mods below, nor overwrite the row.
	if restore.Status == "success" {
		return true
	}
	completed := time.Time{}
	if result.Status == "success" || result.Status == "failed" {
		completed = time.Now()
	}
	changed, err := b.store.UpdateBackupRestoreStatus(restore.ID, result.Status, result.Error, completed)
	if err != nil {
		logErrf("backup-scheduler", "restore result: update failed for id=%d: %v", restore.ID, err)
		return false
	}
	// Only the caller whose write changed the row: the tick and the live
	// consumer can both hold one kept result, and reconciling twice would
	// follow the archive twice and overwrite what the customer changed in
	// between.
	if changed && result.Status == "success" && reconcile {
		b.restoreInstalls(restore.RunID, restore.ServerID, restore.Overlay)
		b.restoreMods(restore.RunID, restore.ServerID, restore.Overlay)
		b.forgetSubServersRestoredAway(restore.RunID, restore.ServerID, restore.Overlay)
	}
	return true
}

// appliedKeptRestoreResult applies the result the node kept for r, if there is
// one, and reports whether r is settled by it (or cannot be judged now).
// The key lives under the server's namespace, which the node's ACL grants only
// for the servers it hosts, so it stands in for the channel attribution.
func (b *BackupScheduler) appliedKeptRestoreResult(ctx context.Context, r models.AbandonedBackupRestore) bool {
	key := queue.RestoreResultKey(r.ServerUUID, r.ID)
	raw, pttl, err := b.keptRestoreResult(ctx, key)
	if err == redis.Nil {
		return false
	}
	if err != nil {
		return true
	}
	var result restoreResult
	if err := json.Unmarshal([]byte(raw), &result); err != nil || result.RestoreID != r.ID ||
		(result.Status != "success" && result.Status != "failed") {
		return false
	}
	restore, err := b.store.GetBackupRestore(r.ID)
	if err != nil || restore == nil {
		return true
	}
	if restore.Status != "queued" && restore.Status != "running" {
		b.redis.Del(ctx, key)
		return true
	}
	if late := b.applyKeptRestoreResult(ctx, key, pttl, restore, result); late != "" {
		log.Printf("backup-scheduler: restore %d: applied the result the node kept as status only (%s); install, mod and sub-server rows were NOT reconciled", r.ID, late)
	} else {
		log.Printf("backup-scheduler: restore %d: applied the result the node kept, its report never arrived", r.ID)
	}
	return true
}

// keptRestoreResult reads the result kept under key (redis.Nil: none) and the
// key's remaining TTL from the same transaction: the age RestoreResultTTL-pttl
// is on the Redis clock, which a skewed node clock cannot move the way it moves
// the payload's timestamp. It leaves the key; applyKeptRestoreResult deletes it
// once the row holds the result.
func (b *BackupScheduler) keptRestoreResult(ctx context.Context, key string) (string, time.Duration, error) {
	var ttl *redis.DurationCmd
	var get *redis.StringCmd
	_, err := b.redis.TxPipelined(ctx, func(p redis.Pipeliner) error {
		ttl = p.PTTL(ctx, key)
		get = p.Get(ctx, key)
		return nil
	})
	if get != nil && get.Err() == redis.Nil {
		return "", 0, redis.Nil
	}
	if err != nil {
		return "", 0, err
	}
	return get.Val(), ttl.Val(), nil
}

// applyKeptRestoreResult applies a kept result to restore and returns why the
// reconciliation was skipped ("" = it may run; it does for the caller whose
// write changed the row). The archive's rows are reconciled against the
// database as it is NOW, so a result that is not fresh, or one a later restore
// has overtaken, would rewrite whatever the customer changed since; it only
// closes the row. The key goes only once the row holds the result: deleted
// first, a Core exit in between lost a restore that had replaced the world
// (R50-01). A failed write leaves it for the next tick.
func (b *BackupScheduler) applyKeptRestoreResult(ctx context.Context, key string, pttl time.Duration, restore *models.BackupRestore, result restoreResult) string {
	late := ""
	// No TTL (-1) or more than the node sets is no age at all.
	if pttl <= 0 || pttl > queue.RestoreResultTTL || queue.RestoreResultTTL-pttl > keptRestoreResultFresh {
		late = fmt.Sprintf("it is not fresh: %s left of its %s TTL, node clock said %s",
			pttl, queue.RestoreResultTTL, time.Unix(result.Timestamp, 0).UTC().Format(time.RFC3339))
	} else if b.newerRestoreFinished(restore) {
		late = "a later restore of the server has finished"
	}
	if b.applyRestoreResult(restore, result, late == "") {
		b.redis.Del(ctx, key)
	}
	return late
}

// newerRestoreFinished reports whether a restore of the same server requested
// after restore has already succeeded. Only a success counts: a failed restore
// never swaps the world in (early refusals touch nothing, later failures drop
// the stage or roll the swap back), so it has not overtaken the archive's rows.
// A lookup error counts as yes: skipping the reconciliation is the safe side.
func (b *BackupScheduler) newerRestoreFinished(restore *models.BackupRestore) bool {
	others, err := b.store.ListBackupRestores(restore.ServerID, 25)
	if err != nil {
		return true
	}
	for _, o := range others {
		if o.ID > restore.ID && o.Status == "success" {
			return true
		}
	}
	return false
}

// consumeResults listens on every node's own results channel and updates the
// backup_runs row when the node that hosts the server finishes (success or
// failure). Also prunes old runs from storage when retention limits are
// exceeded - which is why the attribution check below is not merely tidy: a
// forged "success" on a foreign run fires enforceRetention and DELETES that
// job's older archives.
func (b *BackupScheduler) consumeResults(ctx context.Context) {
	pubsub := b.redis.PSubscribe(ctx, queue.BackupResultsPattern)
	defer pubsub.Close()
	ch := pubsub.Channel()
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-ch:
			if !ok {
				return
			}
			// Leader-gate: same Pub/Sub broadcast issue as in
			// consumeRestoreResults — only the leader processes results.
			if b.leader != nil && !b.leader.IsLeader() {
				continue
			}
			var result struct {
				RunID     int    `json:"runId"`
				Status    string `json:"status"`
				Error     string `json:"error"`
				SizeBytes int64  `json:"sizeBytes"`
			}
			if err := json.Unmarshal([]byte(msg.Payload), &result); err != nil {
				logErrf("backup-scheduler", "backup result: decode failed: %v", err)
				continue
			}
			run, err := b.store.GetBackupRun(result.RunID)
			if err != nil {
				log.Printf("backup result: run %d not found", result.RunID)
				continue
			}
			// Attribution BEFORE the write, and before the retention prune the
			// write can trigger. The run points at a job, the job at a server, the
			// server at the node that is allowed to report on it.
			job, err := b.store.GetBackupJob(run.JobID)
			if err != nil || job == nil {
				log.Printf("backup result: job %d for run %d not found", run.JobID, result.RunID)
				continue
			}
			if !b.reporterMatchesServer(msg.Channel, job.ServerID, "backup result") {
				continue
			}
			apply, completed := applyBackupReport(result.Status, run.Status, time.Now())
			if !apply {
				continue
			}
			status, message, size := result.Status, result.Error, max(result.SizeBytes, 0)
			if status != "running" {
				objectStorage, err := b.runOnObjectStorage(run, job)
				if err != nil {
					logErrf("backup-scheduler", "backup result: run %d: cannot tell where its archive went, dropping the report: %v", run.ID, err)
					continue
				}
				if objectStorage {
					if apply, status, message, size = settleObjectStorageReport(status, message, run); !apply {
						continue
					}
				}
			}
			b.store.UpdateBackupRunStatus(result.RunID, status, message, size, run.StorageKey, completed)
			// Progress is activity too. Only an object-storage part request
			// counted, so a node-local or shared run reporting every few seconds
			// still read as abandoned after six hours and was closed failed.
			// Forward progress only: the node reports every few seconds whether
			// or not anything moved, and a hung run must still age out.
			if status == "running" && size > run.SizeBytes {
				if err := b.store.TouchBackupRunTransfer(result.RunID); err != nil {
					logErrf("backup-scheduler", "backup result: run %d: recording its progress as activity: %v", result.RunID, err)
				}
			}
			if status == "success" {
				b.snapshotInstalls(result.RunID, job)
				b.enforceRetention(ctx, run.JobID)
			}
			if status == "failed" {
				b.discardRunUpload(ctx, run.ID, job)
			}
		}
	}
}

// applyBackupReport decides what an incoming result message does to the row:
// whether to write it at all, and what completed_at it implies.
//
// A "running" report is PROGRESS, not an outcome - the node publishes the
// archived byte count every few seconds so a backup in flight can show how far
// it has got. Two things follow, and both are the reason this is a function
// rather than an inline condition:
//
//   - Pub/Sub orders nothing, so a progress message can arrive after the
//     terminal one. Writing it would put a finished run back into progress and
//     replace its error message with an empty string. Refusing it here is also
//     what lets the node keep its ticker running instead of having to stop it
//     before every one of RunBackup's exits.
//   - completed_at must stay NULL while the run is going. The store writes NULL
//     for a zero time, so a zero time is what "not finished" looks like.
//
// A run that SUCCEEDED stays succeeded. A node reports success only after Core
// completed its upload, so a later report for the same run comes from a
// redelivered command running the backup again: Core refuses it part URLs, the
// run no longer being running, and the node reports that as a failure. Writing
// it would mark a good archive failed.
func applyBackupReport(reportStatus, rowStatus string, now time.Time) (apply bool, completed time.Time) {
	if rowStatus == "success" {
		return false, time.Time{}
	}
	if reportStatus == "running" {
		if rowStatus != "running" {
			return false, time.Time{}
		}
		return true, time.Time{}
	}
	return true, now
}

// runOnObjectStorage reports whether a run's archive goes to object storage,
// where Core owns the upload and the node's report of it is only a claim.
func (b *BackupScheduler) runOnObjectStorage(run *models.BackupRun, job *models.BackupJob) (bool, error) {
	if run.UploadID != "" || run.PartSize > 0 {
		return true, nil
	}
	bs, err := ResolveRunStorage(b.store, run, job.StorageID, BackupJobOwner(b.store, job.ServerID))
	if err != nil {
		return false, err
	}
	return !NodeResolvesProvider(bs.Provider), nil
}

// settleObjectStorageReport decides what a node's terminal report writes to a
// run on object storage. The node is not trusted with the outcome: Core
// completed the upload itself and recorded the size it measured, so
//
//   - success is written only for an upload Core completed, with Core's size;
//     a node reporting a size of one byte for hundreds of GiB is thereby
//     reporting nothing at all;
//   - an upload Core completed is a success with Core's size whatever the
//     node reports: every node path after a completion reports success, so a
//     failure then comes from a rerun of the same run (the node was restarted
//     while waiting for the completion and the command was redelivered), and
//     failing the run would delete the archive Core just verified;
//   - anything else is a failure of size 0, and the caller discards the upload;
//   - a run that is no longer running is left alone. Whoever closed it (the
//     reaper, a refused completion) already discarded its upload, so a late
//     success would point at an archive that is gone.
func settleObjectStorageReport(status, message string, run *models.BackupRun) (apply bool, _ string, _ string, size int64) {
	if run.Status != "running" {
		return false, "", "", 0
	}
	if run.UploadedBytes != nil {
		return true, "success", "", *run.UploadedBytes
	}
	if status != "success" {
		return true, "failed", message, 0
	}
	return true, "failed", "The node reported success, but Core never completed its upload.", 0
}

// enforceRetention deletes successful runs that exceed the job's retention
// count, both from the DB and from the underlying storage provider.
func (b *BackupScheduler) enforceRetention(ctx context.Context, jobID int) {
	job, err := b.store.GetBackupJob(jobID)
	if err != nil {
		return
	}
	pruned, err := b.store.PruneOldBackupRuns(jobID, job.RetentionCount)
	if err != nil || len(pruned) == 0 {
		return
	}
	// A nil StorageID means the platform default, not "no storage". Reading it as
	// the latter left `storage` nil and returned HERE - after PruneOldBackupRuns
	// above had already deleted the rows. So on a job using the panel's default
	// storage option, every retention cycle dropped the records and left the
	// archives behind, permanently and without a log line. That is the failure
	// mode with no ceiling: it repeats on every prune, for every such job, and
	// nothing afterwards knows those objects exist.
	owner := BackupJobOwner(b.store, job.ServerID)
	// Best-effort delete from storage — DB rows are already gone. That ordering
	// is pre-existing: PruneOldBackupRuns both prunes and reports, so a failure
	// here still orphans that one archive. Resolving the storage correctly turns
	// "always orphans" into "orphans on a transient fault", which is the part
	// worth fixing without restructuring the store call.
	//
	// Resolved PER RUN, not once for the job: a job whose storage was changed
	// has older archives sitting somewhere else, and deleting them from the
	// job's current storage would delete nothing while reporting success.
	for _, run := range pruned {
		storage, err := ResolveRunStorage(b.store, &run, job.StorageID, owner)
		if err != nil {
			logErrf("backup-scheduler", "retention prune: job %d — cannot resolve storage for run %d: %v; the archive is now untracked",
				jobID, run.ID, err)
			continue
		}
		if err := b.deleteStorageObject(ctx, storage, run.StorageKey); err != nil {
			logErrf("backup-scheduler", "retention prune: %s delete failed: %v", run.StorageKey, err)
		}
	}
}

// storageDeps is the single place the scheduler's backup-storage dependencies
// are assembled, so a provider that needs one of them cannot work on one code
// path and be refused on another. That is what happened to core-storage: the
// retention delete and the reaper each built their own Deps literal without a
// CoreStorage builder — and then again to "connection", which had no builder
// here at all, so retention could never delete an expired archive from a saved
// storage connection.
func (b *BackupScheduler) storageDeps() backupstorage.Deps {
	return backupstorage.Deps{
		Registry:    b.registry,
		NodeStore:   b.store,
		CoreStorage: b.coreStorage,
		Connection:  b.connection,
	}
}

// deleteStorageObject opens the configured backend and deletes a single
// object. Used by the retention pass after a successful run.
func (b *BackupScheduler) deleteStorageObject(ctx context.Context, bs *models.BackupStorage, key string) error {
	deps := b.storageDeps()
	provider, err := backupstorage.Open(ctx, bs, deps)
	if err != nil {
		return err
	}
	return provider.Delete(ctx, key)
}

func (b *BackupScheduler) tick(ctx context.Context) {
	if b.store == nil || b.redis == nil {
		return
	}
	now := time.Now()
	if !b.dispatchDue(ctx, now) {
		return
	}

	// Runs whose result never came back. Deliberately AFTER dispatch: reaping
	// is cleanup and must never delay this tick's real work.
	b.reapAbandonedRuns(ctx, now)
	b.reapAbandonedRestores(ctx, now)
}

// dispatchDue starts every due job, and reports false when the due list could
// not be read.
func (b *BackupScheduler) dispatchDue(ctx context.Context, now time.Time) bool {
	jobs, err := b.store.ListDueBackupJobs(now)
	if err != nil {
		logErrf("backup-scheduler", "ListDueBackupJobs error: %v", err)
		return false
	}
	for _, listed := range jobs {
		// Read again: the jobs before it in the list can take minutes, and one
		// edited, switched off or deleted meanwhile must not run as it was.
		job, err := b.store.GetBackupJob(listed.ID)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			logErrf("backup-scheduler", "job %d: reading it again failed: %v", listed.ID, err)
			continue
		}
		if !job.Enabled || job.NextRunAt == nil || job.NextRunAt.After(now) {
			continue
		}
		if err := b.dispatch(ctx, *job); err != nil {
			logErrf("backup-scheduler", "job %d dispatch failed: %v", job.ID, err)
		}
	}
	return true
}

// reapAbandonedRestores fails restores whose result never arrived. Only the
// node's Pub/Sub result closed a restore, so one published while Core had no
// leader, or never published because the node was gone, stayed "queued" for
// good: the panel showed it waiting forever.
//
// Six hours, like the runs, and only for a node that is CONNECTED and does not
// hold the server's busy key (a restore refreshes it every ten seconds for as
// long as it runs), and whose command stream no longer holds it un-ACKed
// (restoreHeldInStream): only then was the result lost. A node that is offline still holds the command and runs it when it
// returns - from node-local or filesystem storage without asking Core first -
// so closing that row would show "failed" and then replace the world anyway;
// it stays queued, and the panel says it resumes (restore_stall.go).
func (b *BackupScheduler) reapAbandonedRestores(ctx context.Context, now time.Time) {
	// Every open restore, not only the overdue ones nor only the close batch
	// below: a kept result is read on the first tick after a leader gap, not
	// once 25 older open restores have closed (R50-02).
	open, err := b.store.ListOpenBackupRestores()
	if err != nil {
		logErrf("backup-scheduler", "listing open restores failed: %v", err)
		return
	}
	settled := map[int]bool{}
	for _, r := range open {
		// A kept result is the node's own answer, whether or not the node
		// is reachable now.
		if b.appliedKeptRestoreResult(ctx, r) {
			settled[r.ID] = true
		}
	}
	restores, err := b.store.ListAbandonedBackupRestores(now, backupReapBatchSize)
	if err != nil {
		logErrf("backup-scheduler", "listing abandoned restores failed: %v", err)
		return
	}
	// Rebuilt each pass, keeping only nodes that hold an overdue restore and
	// are reachable now: an entry left from an earlier stretch (a restore since
	// closed, a leadership that moved away and back) would make a node that
	// has only just reconnected look settled.
	prev := b.restoreNodeSeen
	if now.Sub(b.restoreSeenPass) > restoreReapSettle/2 {
		prev = nil
	}
	b.restoreSeenPass = now
	b.restoreNodeSeen = map[int]time.Time{}
	for _, r := range restores {
		if settled[r.ID] {
			continue
		}
		if now.Sub(r.RequestedAt) < backupRunAbandonedAfter {
			continue
		}
		if !b.nodeReachable(r.NodeID, r.NodeStatus, false) {
			continue
		}
		if t, ok := prev[r.NodeID]; ok {
			if _, kept := b.restoreNodeSeen[r.NodeID]; !kept {
				b.restoreNodeSeen[r.NodeID] = t
			}
		}
		// A node that has just reconnected has not read its queue yet, so no
		// busy key says it is restoring: closing the restore then told the
		// customer "failed, restore again" while the node went on to replace
		// the world. It has to stay reachable for a few minutes first.
		seen, ok := b.restoreNodeSeen[r.NodeID]
		if !ok {
			b.restoreNodeSeen[r.NodeID] = now
			continue
		}
		if now.Sub(seen) < restoreReapSettle {
			continue
		}
		busy, err := b.redis.Exists(ctx, fmt.Sprintf("dylaris:server:%s:node_busy", r.ServerUUID)).Result()
		if err != nil || busy > 0 {
			continue
		}
		if held, err := restoreHeldInStream(ctx, b.redis, r.NodeToken, r.ID); err != nil || held {
			continue
		}
		age := now.Sub(r.RequestedAt).Round(time.Minute)
		message := fmt.Sprintf("No result was received from the node within %s. It is connected and not restoring this server, so the result was lost; check the server and restore again if needed.", age)
		closed, err := b.store.CloseAbandonedBackupRestore(r.ID, message, now)
		if err != nil {
			logErrf("backup-scheduler", "could not close abandoned restore %d: %v", r.ID, err)
			continue
		}
		if closed {
			log.Printf("backup-scheduler: closed abandoned restore %d (requested %s ago)", r.ID, age)
		}
	}
}

// restoreHeldInStream reports whether the node's command stream still holds
// restore restoreID un-ACKed: not read yet, or read and not finished. A node
// whose command workers are all busy stops reading its stream, so a restore
// queued behind eight long backups has no busy key and is not lost either - it
// runs once a slot frees, and from node-local or filesystem storage without
// asking Core first.
func restoreHeldInStream(ctx context.Context, rdb *redis.Client, nodeToken string, restoreID int) (bool, error) {
	if nodeToken == "" {
		return false, nil
	}
	stream := nodeCmdStream(nodeToken)
	groups, err := rdb.XInfoGroups(ctx, stream).Result()
	if err != nil {
		if strings.Contains(err.Error(), "no such key") {
			return false, nil
		}
		return false, err
	}
	// No group yet: the node has read nothing, so every entry is undelivered.
	lastDelivered := "0-0"
	for _, g := range groups {
		if g.Name == nodeCmdGroup {
			lastDelivered = g.LastDeliveredID
		}
	}
	unread, err := rdb.XRangeN(ctx, stream, lastDelivered, "+", queue.DefaultMaxLen).Result()
	if err != nil {
		return false, err
	}
	entries := make([]redis.XMessage, 0, len(unread))
	for _, m := range unread {
		// XRANGE's start is inclusive; that entry was delivered, and is
		// checked below if it is still pending.
		if m.ID != lastDelivered {
			entries = append(entries, m)
		}
	}
	if lastDelivered != "0-0" {
		pending, err := rdb.XPendingExt(ctx, &redis.XPendingExtArgs{Stream: stream, Group: nodeCmdGroup, Start: "-", End: "+", Count: queue.DefaultMaxLen}).Result()
		if err != nil {
			return false, err
		}
		for _, p := range pending {
			ms, err := rdb.XRange(ctx, stream, p.ID, p.ID).Result()
			if err != nil {
				return false, err
			}
			entries = append(entries, ms...)
		}
	}
	for _, m := range entries {
		data, _ := m.Values["data"].(string)
		var cmd struct {
			Action    string `json:"action"`
			RestoreID int    `json:"restoreId"`
		}
		if json.Unmarshal([]byte(data), &cmd) == nil && cmd.Action == "backup_restore" && cmd.RestoreID == restoreID {
			return true, nil
		}
	}
	return false, nil
}

// restoreReapSettle is how long a node must stay reachable before a restore it
// holds past the deadline is closed as lost.
const restoreReapSettle = 5 * time.Minute

// How long a run may sit at "running" before it is treated as abandoned.
//
// Generous on purpose. The window has to clear the slowest legitimate backup -
// archiving tens of GB on a busy node and uploading it over a home BYON uplink -
// because the cost of being wrong is a scary "failed" against a backup that
// was actually still working.
//
// On object storage the window is measured from the node's latest part-URL
// request or completion rather than from the start (ListAbandonedBackupRuns),
// so an archive still uploading over a slow link is not closed while it is
// visibly moving. Being wrong there is NOT recoverable: the reaper discards the
// upload and anything it completed, and a result arriving afterwards is
// ignored (settleObjectStorageReport).
//
// On a filesystem target a late result still overwrites the verdict with the
// truth, retention included: consumeResults applies it to a failed row.
const backupRunAbandonedAfter = 6 * time.Hour

// How many abandoned runs one tick will close. Each one may open a storage
// connection, and the first sweep after this ships can meet a backlog that has
// been accumulating since the deployment was installed.
const backupReapBatchSize = 25

// reapAbandonedRuns closes runs whose result never arrived.
//
// It resolves them to "failed" and never to "success", even when the archive
// turns out to be sitting in storage. Core has no confirmation from the node -
// no reported size, no completion signal - so calling such a run successful
// would present an unverified archive as a backup somebody can rely on. That is
// the one error in this whole path that actually hurts, because it is only
// discovered during a restore. The message says what was found instead, and an
// operator can act on that.
//
// Nothing is deleted here for the same reason: an archive that may be a
// complete backup is not something a cleanup routine should remove on a guess.
//
// A run on object storage is decided by Core's own record instead of a guess.
// If Core completed the upload, it validated every part and measured the
// archive, which is everything a node's success report would have added - so a
// report lost on the way (a Core rolling deploy drops Pub/Sub messages) must not
// cost a good backup: the run is closed as a success with Core's size. If Core
// never completed it, its parts and any archive are discarded (discardRunUpload),
// because they are bytes no quota counts.
func (b *BackupScheduler) reapAbandonedRuns(ctx context.Context, now time.Time) {
	runs, err := b.store.ListAbandonedBackupRuns(now.Add(-backupRunAbandonedAfter), backupReapBatchSize)
	if err != nil {
		logErrf("backup-scheduler", "listing abandoned runs failed: %v", err)
		return
	}
	for _, run := range runs {
		if run.UploadID != "" && run.UploadedBytes != nil {
			b.closeCompletedUnreportedRun(ctx, run, now)
			continue
		}
		// A node that is offline still holds the command and runs it when it
		// returns. Closing the run freed the server for the next one, so a node
		// away for days came back to a queue of them, worked off side by side.
		if !b.runNodeConnected(run) {
			continue
		}
		var size int64
		var detail string
		if run.UploadID != "" {
			// Core's upload, which nobody will complete now: Core completes only
			// a running run. Discarded below, together with an archive Core may
			// have completed for a node that then never reported.
			detail = fmt.Sprintf("Its upload was never confirmed, so the uploaded parts and any archive at %s are deleted.", run.StorageKey)
		} else {
			size, detail = b.describeAbandonedRun(ctx, run)
		}
		age := now.Sub(run.StartedAt).Round(time.Minute)
		message := fmt.Sprintf("No result was received from the node within %s. %s", age, detail)
		closed, err := b.store.FailAbandonedBackupRun(run.ID, message, size, now)
		if err != nil {
			logErrf("backup-scheduler", "could not close abandoned run %d: %v", run.ID, err)
			continue
		}
		if !closed {
			// The node finished it, or Core completed its upload, while this
			// batch was being worked through. Its archive is not ours to delete;
			// a completed upload is closed by the next sweep.
			continue
		}
		log.Printf("backup-scheduler: closed abandoned run %d (job %d, started %s ago): %s", run.ID, run.JobID, age, detail)
		if job, err := b.store.GetBackupJob(run.JobID); err == nil && job != nil {
			b.discardRunUpload(ctx, run.ID, job)
		}
	}
}

// nodeReachable reports whether a node is consuming its command stream: its
// own heartbeat, which discovery turns into status for the whole cluster, or
// a stream to this replica. The registry alone knows only the nodes connected
// to the replica that happens to lead. unknown answers when there is no
// registry to ask.
func (b *BackupScheduler) nodeReachable(nodeID int, status string, unknown bool) bool {
	if b.nodeConnected != nil {
		return b.nodeConnected(nodeID)
	}
	if status == "online" {
		return true
	}
	if b.registry == nil {
		return unknown
	}
	return b.registry.IsConnected(nodeID)
}

// runNodeConnected reports whether the node of the run's server - where it
// is now, so a server moved off a dead node is not held by it - is reachable.
// Unknown counts as reachable: a run nobody may close blocks every backup of
// its server.
func (b *BackupScheduler) runNodeConnected(run models.BackupRun) bool {
	job, err := b.store.GetBackupJob(run.JobID)
	if err != nil || job == nil {
		return true
	}
	srv, err := b.store.GetServerByID(job.ServerID)
	if err != nil || srv == nil {
		return true
	}
	return b.nodeReachable(srv.NodeID, srv.NodeStatus, true)
}

// closeCompletedUnreportedRun closes an object-storage run whose upload Core
// completed and measured but whose result never arrived, as a success.
func (b *BackupScheduler) closeCompletedUnreportedRun(ctx context.Context, run models.BackupRun, now time.Time) {
	message := "The node's result never arrived, but Core had completed and verified the upload, so the backup is kept."
	if err := b.store.UpdateBackupRunStatus(run.ID, "success", message, *run.UploadedBytes, run.StorageKey, now); err != nil {
		logErrf("backup-scheduler", "could not close completed run %d: %v", run.ID, err)
		return
	}
	log.Printf("backup-scheduler: run %d (job %d) closed as success from Core's completed upload of %d bytes; the node's report never arrived", run.ID, run.JobID, *run.UploadedBytes)
	if job, err := b.store.GetBackupJob(run.JobID); err == nil && job != nil {
		b.snapshotInstalls(run.ID, job)
		b.enforceRetention(ctx, run.JobID)
	}
}

// CloseRunsOfMovedServer closes the running backup runs of a server that has
// just moved to another node. A spooled upload outlives the node's writer
// hold, so a move can cut over in the middle of it; Core then refuses the old
// node's part requests and drops its reports, and the run sat "running" until
// the reaper, refusing every backup of the server on its new node for hours.
func (b *BackupScheduler) CloseRunsOfMovedServer(ctx context.Context, serverID int) {
	jobs, err := b.store.ListBackupJobs(serverID)
	if err != nil {
		logErrf("backup-scheduler", "server %d moved: listing its backup jobs: %v", serverID, err)
		return
	}
	now := time.Now()
	for i := range jobs {
		job := &jobs[i]
		// No new run starts while one runs, so a running run is its job's newest.
		runs, err := b.store.ListBackupRuns(job.ID, 1)
		if err != nil {
			logErrf("backup-scheduler", "server %d moved: listing the runs of job %d: %v", serverID, job.ID, err)
			continue
		}
		for _, run := range runs {
			if run.Status != "running" {
				continue
			}
			if run.UploadID != "" && run.UploadedBytes != nil {
				b.closeCompletedUnreportedRun(ctx, run, now)
				continue
			}
			closed, err := b.store.FailAbandonedBackupRun(run.ID, "The server moved to another node while this backup was running, so it was stopped and its uploaded parts are deleted. The next backup runs on the new node.", 0, now)
			if err != nil {
				logErrf("backup-scheduler", "server %d moved: closing run %d: %v", serverID, run.ID, err)
				continue
			}
			if closed {
				log.Printf("backup-scheduler: closed run %d (job %d): server %d moved to another node during it", run.ID, job.ID, serverID)
				b.discardRunUpload(ctx, run.ID, job)
			}
		}
	}
}

// discardRunUpload aborts the multipart upload of a run that has just been
// closed without success, and deletes the archive at the run's own key. Core
// completes an upload before the node reports, so a node that reports failure
// afterwards, or never reports, would otherwise leave a complete archive that
// no successful run counts and retention never prunes.
//
// It reads the run again instead of taking the caller's copy. A node's first
// part-URL request can store an upload id between the caller's read and its
// write; SetBackupRunUpload refuses once the run is no longer running, so the
// row read after the write holds the last upload id the run will ever have.
//
// Best effort by design: the run's state is already written, a failure is
// logged, and the bucket's incomplete-upload expiry is the backstop for parts.
func (b *BackupScheduler) discardRunUpload(ctx context.Context, runID int, job *models.BackupJob) {
	run, err := b.store.GetBackupRun(runID)
	if err != nil || run == nil || run.UploadID == "" || run.Status == "success" {
		return
	}
	bs, err := ResolveRunStorage(b.store, run, job.StorageID, BackupJobOwner(b.store, job.ServerID))
	if err != nil {
		logErrf("backup-scheduler", "run %d: cannot resolve storage to discard its upload: %v", run.ID, err)
		return
	}
	actx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	provider, err := backupstorage.Open(actx, bs, b.storageDeps())
	if err != nil {
		logErrf("backup-scheduler", "run %d: cannot open storage to discard its upload: %v", run.ID, err)
		return
	}
	if err := provider.AbortMultipart(actx, run.StorageKey, run.UploadID); err != nil {
		logErrf("backup-scheduler", "run %d: abort of the upload for %s failed: %v", run.ID, run.StorageKey, err)
	}
	if err := provider.Delete(actx, run.StorageKey); err != nil {
		logErrf("backup-scheduler", "run %d: delete of %s failed: %v", run.ID, run.StorageKey, err)
	}
}

// describeAbandonedRun reports whether an archive turned up where the run was
// going to write one, and returns its size alongside a sentence for the run's
// error message.
//
// The size is recorded even though the run is failed, and it now counts toward
// the storage quota. The object is real bytes on the backend, so the quota
// queries (store/billing.go BackupBytesByOwner, store/traffic.go
// TenantBackupBytes) count any run with a nonzero size, not just successes. A
// node-failed run is always size 0, so this only ever picks up the archives the
// reaper actually found. It is also the most useful single number for deciding
// whether the archive is worth investigating.
func (b *BackupScheduler) describeAbandonedRun(ctx context.Context, run models.BackupRun) (int64, string) {
	if run.StorageKey == "" {
		return 0, "The run never recorded a storage key, so no archive was written."
	}

	obj, err := b.statBackupObject(ctx, run)
	switch {
	case err == nil:
		return obj.Size, fmt.Sprintf(
			"An archive of %d bytes is present at %s. The node never confirmed it, so it is UNVERIFIED - check it before relying on it. It is left in place and counts against the storage quota; delete this run to reclaim the space.",
			obj.Size, run.StorageKey)
	case errors.Is(err, fs.ErrNotExist):
		return 0, fmt.Sprintf("No archive was written to %s, so the backup did not complete.", run.StorageKey)
	default:
		// Storage itself could not answer. Saying "no archive exists" here
		// would be a claim the code cannot make.
		//
		// The error is LOGGED, not stored. This message is rendered to anyone
		// holding backups.read on the server - a tenant, not an operator -
		// while the backend's endpoint and bucket live behind settings.read.
		// A transport failure from the S3 SDK carries the full request URL, so
		// pasting %v here would hand an internal hostname, bucket name and
		// often an internal IP to exactly the audience the settings boundary
		// keeps them from. The storage key is already in the API response, so
		// naming it costs nothing.
		logErrf("backup-scheduler", "could not determine whether run %d wrote an archive at %s: %v", run.ID, run.StorageKey, err)
		return 0, fmt.Sprintf("Whether an archive exists at %s could not be determined. The Core log has the reason.", run.StorageKey)
	}
}

// statBackupObject opens the job's configured backend and stats the run's key.
func (b *BackupScheduler) statBackupObject(ctx context.Context, run models.BackupRun) (backupstorage.Object, error) {
	job, err := b.store.GetBackupJob(run.JobID)
	if err != nil {
		return backupstorage.Object{}, fmt.Errorf("load job: %w", err)
	}
	// Same resolution runJob uses a few lines below. Refusing on a nil
	// StorageID meant a job on the default storage could not even be checked
	// for whether its archive existed, so every one of its runs was reported
	// as UNVERIFIED.
	// The RUN's own storage where it has one: an archive written before the job
	// was pointed somewhere else is still where it was written, and statting the
	// job's current storage would report it missing.
	bs, err := ResolveRunStorage(b.store, &run, job.StorageID, BackupJobOwner(b.store, job.ServerID))
	if err != nil {
		return backupstorage.Object{}, fmt.Errorf("resolve storage: %w", err)
	}
	provider, err := backupstorage.Open(ctx, bs, b.storageDeps())
	if err != nil {
		return backupstorage.Object{}, fmt.Errorf("open storage: %w", err)
	}
	return provider.Stat(ctx, run.StorageKey)
}

func (b *BackupScheduler) dispatch(ctx context.Context, job models.BackupJob) error {
	srv, err := b.store.GetServerByID(job.ServerID)
	if err != nil {
		return fmt.Errorf("server lookup: %w", err)
	}
	// The source node still holds the server until cutover, and the move's
	// cleanup there deletes the tree a node-local archive lands in.
	if srv.Status == "migrating" {
		b.skipRun(job, "The server was being moved to another node.")
		return nil
	}
	node, err := b.store.GetNodeByID(srv.NodeID)
	if err != nil {
		return fmt.Errorf("node lookup: %w", err)
	}

	// Resolve storage through the one chain: job -> the owner's own default ->
	// the platform default. This used to hand-roll two of the three steps, so a
	// tenant who had connected their own bucket had every SCHEDULED backup
	// written to ours anyway - the manual path honoured their choice and the
	// cron path did not, which is the sort of difference nobody notices until
	// the bill or the restore.
	storage, err := ResolveNewRunStorage(b.store, job.StorageID, srv.OwnerID,
		OwnStorageAllowedFor(ctx, b.flags, b.store, srv.OwnerID))
	// These two do not heal by themselves (the server changed owner, the storage
	// was deleted): returning the error kept next_run_at in the past, so the job
	// was retried every tick forever with no run and no reason in the panel.
	// Anything else (a DB blip) is still retried on the next tick.
	switch {
	case errors.Is(err, ErrForeignBackupStorage):
		log.Printf("backup-scheduler: job %d skipped: %v", job.ID, err)
		b.skipRun(job, "The backup storage this job uses belongs to another account. Choose another storage for this job.")
		return nil
	case errors.Is(err, ErrNoBackupStorage):
		log.Printf("backup-scheduler: job %d skipped: %v", job.ID, err)
		b.skipRun(job, "No backup storage is available: the one this job uses no longer exists, or none is configured. Choose another storage for this job.")
		return nil
	case err != nil:
		return fmt.Errorf("resolve storage: %w", err)
	}

	// Platform backup allowance: skip the scheduled run once the owner is at or
	// over it. The next_run is still advanced so we don't re-check on a tight
	// loop; the run resumes when usage drops or the allowance rises.
	//
	// Skipped entirely when the archive is headed for a storage the TENANT
	// connected: those bytes are theirs, they are not counted by
	// BackupBytesByOwner, and deleteTenantBackups already refuses to touch them
	// at any retention deadline. Charging them against our ceiling was the one
	// place that did not take that distinction.
	if exceeded, used, quota := BackupAllowanceExceeded(b.store, srv.OwnerID, srv.NodeID, b.storeEnabled, storage); exceeded {
		log.Printf("backup-scheduler: job %d skipped — quota reached (%d/%d GB)", job.ID, used/(1<<30), quota/(1<<30))
		b.skipRun(job, fmt.Sprintf("Backup storage allowance reached (%d of %d GB used).", used/(1<<30), quota/(1<<30)))
		return nil
	}
	// Per-server node-local cap - the same gate startBackupRun takes. Cron is
	// the path that actually fills a disk: nobody is watching it, and it runs
	// again every interval forever.
	// No administrator exemption here, deliberately, unlike the allowance above:
	// this one bounds a real disk on the MC host, and a full disk takes every
	// server on that host down with it, including other people's.
	if exceeded, used, quota := NodeLocalBackupQuotaExceeded(b.store, b.registry, srv, storage); exceeded {
		log.Printf("backup-scheduler: job %d skipped — per-server backup quota reached (%.1f/%.1f GB)",
			job.ID, float64(used)/(1<<30), float64(quota)/(1<<30))
		b.skipRun(job, fmt.Sprintf("Per-server backup quota reached (%.1f of %.1f GB used).", float64(used)/(1<<30), float64(quota)/(1<<30)))
		return nil
	}

	storageKey := NewBackupStorageKey(srv.UUID, job.ID, time.Now())
	// The same gate the manual trigger takes. A plain create started a second
	// run of a job whose last one was still packing (an hourly job on a large
	// world, or a manual run in progress): two archive passes of one server,
	// and the first to finish switched saving back on under the second.
	runID, started, err := b.store.StartBackupRunIfIdle(&models.BackupRun{
		JobID:  job.ID,
		Status: "running",
		// Recorded now, from the storage this dispatch actually resolved, so the
		// archive stays findable if the job is pointed elsewhere later.
		StorageID:  &storage.ID,
		StorageKey: storageKey,
	})
	if err != nil {
		return fmt.Errorf("create run: %w", err)
	}
	if !started {
		// Another job of this server is running: tried again next tick. Two jobs
		// due together would otherwise always lose to the same one, and the
		// loser never ran.
		if runs, err := b.store.ListBackupRuns(job.ID, 1); err != nil || len(runs) == 0 || runs[0].Status != "running" {
			log.Printf("backup-scheduler: job %d waits, another backup of its server is in progress", job.ID)
			return nil
		}
		b.skipRun(job, "The previous run of this job was still in progress.")
		log.Printf("backup-scheduler: job %d skipped, its previous run is still in progress", job.ID)
		return nil
	}
	// Whatever happens to this run from here, the job is not due again until
	// its next interval. Only a node too old for the storage advanced it
	// before; any other lasting failure - a bucket that does not exist, a
	// connection deleted under the job - made a new failed run every minute,
	// and the 50-row run list pushed the good backups out of the panel.
	defer b.advanceSchedule(job)

	if b.queue == nil {
		b.store.UpdateBackupRunStatus(runID, "failed", "queue unavailable", 0, "", time.Now())
		return fmt.Errorf("queue unavailable")
	}

	storageCfgJSON, objectStorage, err := PrepareNodeStorage(ctx, b.redis, storage, node, b.storageDeps())
	if err != nil {
		// A target Core could not open, or a node too old for a presigned-only
		// upload. Failing here names the reason; dispatching anyway would
		// surface as the node's opaque "unknown provider" two hops later.
		b.store.UpdateBackupRunStatus(runID, "failed", err.Error(), 0, "", time.Now())
		return err
	}
	subServer := ""
	if job.SubServer != nil {
		subServer = *job.SubServer
	}
	// Scheduled runs wrote no manifest, so restoring one left the install and
	// mod rows as they were and could not say which sub-server it covered.
	// Same bytes on the row and in the archive, as on the manual path.
	m := BuildBackupManifest(b.store, srv.ID, subServer, b.releaseVersion)
	RecordBackupManifestPartial(m, &job)
	manifest := EncodeBackupManifest(m)
	if len(manifest) > 0 {
		if err := b.store.SetBackupRunManifest(runID, string(manifest)); err != nil {
			log.Printf("backup manifest: run %d: %v", runID, err)
		}
	}
	payload := map[string]interface{}{
		"action":          "backup_run",
		"runId":           runID,
		"jobId":           job.ID,
		"serverUuid":      srv.UUID,
		"subServer":       subServer,
		"includePatterns": job.IncludePatterns,
		"excludePatterns": job.ExcludePatterns,
		"storageKey":      storageKey,
		"storage":         json.RawMessage(storageCfgJSON),
	}
	if objectStorage {
		payload["upload"] = BackupUploadMultipart
	}
	// Platform-wide, so sent on every run, not only node-local ones: the node
	// keeps the last value for its disk accounting. Sent as false too: the node
	// reads an absent field as an older Core and keeps charging the archives to
	// the server. Left out only when the setting is unreadable, so the node
	// keeps its mode. An older node ignores it.
	if on := BackupShareQuotaMode(b.store); on != nil {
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
		if allow := PrivateAllowFor(node); len(allow) > 0 {
			payload["allowPrivate"] = allow
		}
	}
	if len(manifest) > 0 {
		payload["manifest"] = json.RawMessage(manifest)
	}
	// Publish to the node's durable :cmds stream (BC1) instead of RPush to the
	// retired dylaris:node:<token>:queue list, which nothing reads anymore.
	if err := b.queue.SendRawCommand(ctx, node.Token, payload); err != nil {
		b.store.UpdateBackupRunStatus(runID, "failed", "queue push: "+err.Error(), 0, "", time.Now())
		return err
	}

	return nil
}

// advanceSchedule moves the job's next_run_at past now, so the next tick does
// not dispatch it again.
func (b *BackupScheduler) advanceSchedule(job models.BackupJob) {
	now := time.Now()
	// nil disarms the job: a manual one that was queued for a single run, or a
	// schedule nothing can parse.
	next := nextScheduledRun(job.Schedule, job.Timezone, job.NextRunAt, now)
	if err := b.store.SetBackupJobScheduled(&job, now, next); err != nil {
		logErrf("backup-scheduler", "job %d: recording the run failed: %v", job.ID, err)
	}
}

// skipRun records a due slot that was NOT run and moves next_run_at on.
// last_run_at is left alone: stamping it made the panel show "last run 2m ago"
// for a backup that never happened.
func (b *BackupScheduler) skipRun(job models.BackupJob, reason string) {
	now := time.Now()
	next := nextScheduledRun(job.Schedule, job.Timezone, job.NextRunAt, now)
	if err := b.store.SetBackupJobSkipped(&job, now, reason, next); err != nil {
		logErrf("backup-scheduler", "job %d: recording the skipped run failed: %v", job.ID, err)
	}
}

// nextScheduledRun computes the next slot from the PLANNED one rather than from
// dispatch time: the tick runs once a minute, so "now + interval" drifted every
// run by however late the tick was. A planned slot more than one interval in the
// past (Core was down, the job was just re-enabled) is not caught up on; the
// schedule restarts from now instead.
func nextScheduledRun(schedule, tz string, planned *time.Time, now time.Time) *time.Time {
	next := ComputeBackupNextRun(schedule, tz, now)
	if next == nil || planned == nil || planned.IsZero() {
		return next
	}
	interval := next.Sub(now)
	if now.Sub(*planned) >= interval {
		return next
	}
	fromPlan := ComputeBackupNextRun(schedule, tz, *planned)
	if !fromPlan.After(now) {
		return next
	}
	return fromPlan
}

// NewBackupStorageKey names the archive of a new run, for the manual and the
// scheduled path alike.
//
// The random suffix is what keeps two runs of one job started in the same second
// (a double click, a manual run beside the scheduled one) off one key. A run
// that fails deletes the object at its key, and node-local storage keeps only
// the file name, so a shared key let one run destroy or overwrite the other's
// archive. Nothing parses a key: every reader takes it from the run row, so
// existing keys without the suffix keep working.
func NewBackupStorageKey(serverUUID string, jobID int, now time.Time) string {
	var suffix [4]byte
	_, _ = rand.Read(suffix[:]) // crypto/rand.Read never fails
	return fmt.Sprintf("backups/%s/job-%d/%s-%s.tar.gz", serverUUID, jobID, now.UTC().Format("20060102-150405"), hex.EncodeToString(suffix[:]))
}

// snapshotInstalls records how the archived sub-servers were installed.
//
// A backup captures files and says nothing about the install, so without this a
// restore left the records describing whatever was installed LAST: restore an
// archive taken under modpack version 3 while the record says 5, and the setup
// screen confidently shows the wrong pack and treats re-picking version 3 as a
// change.
//
// A job with no sub-server backs up the whole container, so every record for the
// server is captured; a scoped job captures the one it archives.
//
// Best-effort: the backup has already succeeded and must not be marked failed
// because a convenience snapshot could not be written.
func (b *BackupScheduler) snapshotInstalls(runID int, job *models.BackupJob) {
	var records []models.SubServerInstall
	if job.SubServer != nil && *job.SubServer != "" {
		rec, err := b.store.GetSubServerInstall(job.ServerID, *job.SubServer)
		if err != nil || rec == nil {
			return
		}
		records = []models.SubServerInstall{*rec}
	} else {
		all, err := b.store.ListSubServerInstalls(job.ServerID)
		if err != nil || len(all) == 0 {
			return
		}
		records = all
	}
	blob, err := json.Marshal(records)
	if err != nil {
		log.Printf("backup snapshot: marshal for run %d: %v", runID, err)
		return
	}
	if err := b.store.SetBackupRunInstallSnapshot(runID, string(blob)); err != nil {
		log.Printf("backup snapshot: run %d: %v", runID, err)
	}
}

// restoreMods puts the archived mod rows back after a restore.
//
// The files have just been replaced wholesale by an atomic directory swap, and
// until this ran the DATABASE kept describing whatever was installed last.
// Measured both ways before it existed: back up, install a mod, restore - the
// jar is gone and the row stays, so the panel lists a mod that is not there.
// Install a mod, back up, uninstall it, restore - the jar is back and the row is
// gone, so the mod runs and nothing in the panel knows about it. The second is
// the worse one, because a jar the panel cannot name is a jar nobody updates.
//
// A run with no manifest changes nothing, and that is not a gap to close later:
// every archive written before manifests existed has none, and clearing a
// server's mod list on the strength of a description that does not exist would
// replace a list that might be stale with no list at all.
//
// Scope matters. An entry with an EMPTY mod list still clears its sub-server -
// that is the archive saying "there were none" - while a sub-server the manifest
// does not mention is left alone, because the archive says nothing about it.
// Those two must not collapse into each other.
func (b *BackupScheduler) restoreMods(runID, serverID int, overlay *bool) {
	run, err := b.store.GetBackupRun(runID)
	if err != nil || run == nil {
		return
	}
	if b.overlaidRun(run, overlay) {
		return
	}
	m, ok := DecodeBackupManifest(run.Manifest)
	if !ok {
		return
	}
	for _, entry := range m.Mods {
		rows := ManifestModRows(entry.Mods)
		// serverID comes from the RESTORE, never from the archive: an archive can
		// be restored onto a different server, and an id read out of it would
		// rewrite whatever the backup was taken from. Same rule restoreInstalls
		// applies, for the same reason.
		if err := b.store.ReplaceServerMods(serverID, entry.SubServer, rows); err != nil {
			logErrf("backup-scheduler", "restore mods: server %d/%s: %v", serverID, entry.SubServer, err)
		}
	}
}

// forgetSubServersRestoredAway removes the rows of the sub-servers a full
// whole-server restore deleted. The node replaces the whole server root with the
// archive, so a sub-server created after the backup is gone from disk, and its
// mod rows, install record and modpack snapshot would otherwise outlive it the
// way DeleteSubServer exists to prevent (R44-03). Only a whole-server manifest
// says which sub-servers the archive held, and only a Complete one says it of
// the ones it leaves out; without that nothing is removed. The active
// sub-server is kept: the node refuses a restore whose archive lacks it.
func (b *BackupScheduler) forgetSubServersRestoredAway(runID, serverID int, overlay *bool) {
	run, err := b.store.GetBackupRun(runID)
	if err != nil || run == nil {
		return
	}
	if b.overlaidRun(run, overlay) {
		return
	}
	m, ok := DecodeBackupManifest(run.Manifest)
	if !ok || m.Scope != "" {
		return
	}
	if !m.Complete {
		log.Printf("restore run %d: manifest sub-server list incomplete or legacy, keeping rows of sub-servers it does not name", runID)
		return
	}
	srv, err := b.store.GetServerByID(serverID)
	if err != nil || srv == nil {
		return
	}
	archived := map[string]bool{srv.ActiveSubServer: true}
	for _, rec := range m.Installs {
		archived[rec.SubServerName] = true
	}
	for _, entry := range m.Mods {
		archived[entry.SubServer] = true
	}
	// A failed live read only lists fewer sub-servers, so it removes less.
	live, _ := manifestScopeSubServers(b.store, serverID, "")
	for _, sub := range live {
		if !archived[sub] {
			RemoveCopyTargetRows(b.store, srv, sub)
		}
	}
}

// overlaidRun reports whether run was restored as an overlay (a selective
// run): the files its patterns left out are the live ones, so the rows that
// describe them stay as they are. recorded is the decision the restore sent to
// the node, and when present it is the answer: the job's patterns can be edited
// while the restore runs (R41-04). Only a restore from before that was recorded
// is judged again; a job that cannot be read is judged by the manifest alone.
func (b *BackupScheduler) overlaidRun(run *models.BackupRun, recorded *bool) bool {
	if recorded != nil {
		return *recorded
	}
	job, _ := b.store.GetBackupJob(run.JobID)
	return PartialBackupRun(run, job)
}

// restoreInstalls puts the archived install records back after a restore.
//
// Nothing to put back is the common case and NOT an error: every run from before
// this was captured has an empty snapshot, and the honest answer there is to
// leave the existing records alone rather than clear them. A restore that
// silently emptied them would trade a record that might be stale for no record
// at all, which reads on screen as "we never wrote this down".
//
// The manifest is read first: it is built at dispatch from the rows the archive
// is packed under, while the snapshot is read at the success report, which on
// a spooled run comes after an upload of hours - long enough for a version
// update to land in between and be restored over the older files. The snapshot
// is only the fallback for runs from before manifests.
func (b *BackupScheduler) restoreInstalls(runID, serverID int, overlay *bool) {
	run, err := b.store.GetBackupRun(runID)
	if err != nil || run == nil {
		return
	}
	if b.overlaidRun(run, overlay) {
		return
	}
	var records []models.SubServerInstall
	if m, ok := DecodeBackupManifest(run.Manifest); ok {
		records = m.Installs
	} else if run.InstallSnapshot == "" {
		return
	} else if err := json.Unmarshal([]byte(run.InstallSnapshot), &records); err != nil {
		log.Printf("restore installs: run %d snapshot is unreadable: %v", runID, err)
		return
	}
	for _, rec := range records {
		// The server ID comes from the RESTORE, not from the snapshot: an archive
		// can be restored onto a different server, and writing the recorded id
		// back would attach the record to whatever the backup came from.
		rec.ServerID = serverID
		if err := b.store.UpsertSubServerInstall(rec); err != nil {
			log.Printf("restore installs: server %d/%s: %v", serverID, rec.SubServerName, err)
		}
	}
}
