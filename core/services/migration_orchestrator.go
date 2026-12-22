package services

import (
	"context"
	"crypto/rand"
	beamauth "dylaris-pkg/beam/auth"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"dylaris-core/database"
	"dylaris-core/models"
	"dylaris-core/pkg/leader"
	"dylaris-core/services/redisacl"
	backupstorage "dylaris-core/storage/backup"
	"dylaris-core/store"

	"dylaris-pkg/migration"
	"dylaris-pkg/queue"

	"github.com/redis/go-redis/v9"
)

// MigrationOrchestrator drives node-to-node server migrations (auto-move). It is
// leader-gated: only the elected Core consumes the request queue and runs the
// step machine, so manual moves and (Wave 4) rebalance moves share one executor
// and survive the requesting Core restarting.
//
// v1 limitations (acceptable, noted deliberately):
//   - Migrations are processed SEQUENTIALLY, one at a time. Safe and simple;
//     throughput is not a concern for an admin-triggered / rebalance flow.
//   - If the leader dies mid-migration the queue redelivers the request to the
//     next leader, which waits out the dead leader's per-server lock and re-runs
//     the move (holdMigrationLock). We never delete source data before cutover,
//     so no data loss.
type MigrationOrchestrator struct {
	// onMoving, when set, republishes file access at once when a server starts
	// or stops moving (SFTP goes read-only for the move).
	onMoving      func()
	store         store.Store
	redis         *redis.Client
	queue         *QueueService
	gateway       GatewayProvider
	leader        leader.Election
	clusterSecret string
	// cpuPinning re-resolves a server's CPU pinning for the TARGET node at
	// cutover (auto recomputed, manual reset when the hardware differs). nil-safe.
	cpuPinning *CPUPinningService
	// connection opens a saved storage connection, for a default backup
	// storage of provider "connection". Same builder the backup scheduler
	// gets; without it such a storage cannot carry a cross-LAN transfer.
	connection func(connectionID int, prefix string) (backupstorage.Storage, error)
	// portsRehome moves a server's extra ports to the node it now runs on and
	// republishes them (the servers handler's syncPortsToStart). Atomic: it is
	// wired once the handlers exist, after Start. nil = not wired, skipped.
	portsRehome atomic.Pointer[func(srv *models.Server)]
	// movedBackups closes the backup runs the source node can no longer finish
	// (BackupScheduler.CloseRunsOfMovedServer). Atomic for the same reason.
	movedBackups atomic.Pointer[func(ctx context.Context, serverID int)]
	// bedrock resets own Geyser routes of a server that left a BYON node.
	// nil = not wired, skipped.
	bedrock *BedrockService
}

// SetBedrock wires the Bedrock service. Call once at boot.
func (o *MigrationOrchestrator) SetBedrock(b *BedrockService) { o.bedrock = b }

// resetOwnEditions: own Geyser is only admitted on a BYON node, and a platform
// node would start the customer's forwarder. Best-effort: the move has
// happened, and the rows no longer read own once saved, so Reconcile cannot
// bring it back.
func (o *MigrationOrchestrator) resetOwnEditions(ctx context.Context, srv *models.Server, targetNode *models.Node) {
	if o.bedrock == nil || targetNode.OwnerID != nil {
		return
	}
	if err := o.bedrock.ResetOwnToEdge(ctx, srv.ID); err != nil {
		log.Printf("migration %s: resetting own Geyser routes to the edge: %v", srv.UUID, err)
	}
}

// SetPortsRehome wires the extra-port re-home a cutover runs for the target.
func (o *MigrationOrchestrator) SetPortsRehome(fn func(srv *models.Server)) {
	o.portsRehome.Store(&fn)
}

// SetMovedBackups wires what closes a moved server's running backup runs.
func (o *MigrationOrchestrator) SetMovedBackups(fn func(ctx context.Context, serverID int)) {
	o.movedBackups.Store(&fn)
}

// SetConnection wires the storage-connection builder. Call once at boot.
func (o *MigrationOrchestrator) SetConnection(fn func(connectionID int, prefix string) (backupstorage.Storage, error)) {
	o.connection = fn
}

// openTransferStorage opens the platform's default backup storage as the
// carrier of a cross-LAN transfer. Any provider that can presign is fit, which
// is s3 and a storage connection (an S3 credential set the panel manages).
// Accepting only "s3" refused every move of a BYON server across LANs once the
// default storage was set up as a connection - although it is the same R2
// bucket the backups of that very server were going to.
func openTransferStorage(ctx context.Context, bs *models.BackupStorage, connection func(int, string) (backupstorage.Storage, error)) (backupstorage.Storage, error) {
	if bs == nil {
		return nil, refused("cross-LAN BYON transfer requires an S3/R2 backup storage (none configured)")
	}
	switch bs.Provider {
	case "s3", "connection":
	default:
		return nil, refused("cross-LAN BYON transfer requires an S3/R2 backup storage (the default storage is %q)", bs.Provider)
	}
	prov, err := backupstorage.Open(ctx, bs, backupstorage.Deps{Connection: connection})
	if err != nil {
		return nil, fmt.Errorf("open backup storage: %w", err)
	}
	return prov, nil
}

// SetCPUPinning wires the CPU-pinning service. Call once at boot (optional).
func (o *MigrationOrchestrator) SetCPUPinning(c *CPUPinningService) { o.cpuPinning = c }

// migrationStreamKey is the durable Redis Stream the manual endpoint (and the
// rebalance worker) publish requests onto; the elected leader consumes them via
// a consumer group. New suffix avoids a WRONGTYPE collision with the old
// `dylaris:migration:queue` list.
const migrationStreamKey = "dylaris:migration:stream"

// migrationGroup / migrationConsumer name the single logical consumer. The
// consumer name is fixed (not per-instance) so when leadership moves to another
// Core, that Core's consumer recovers the previous leader's pending entries.
const (
	migrationGroup    = "migration"
	migrationConsumer = "migration-worker"
)

// MigrationRequest is the JSON payload on the migration queue.
type MigrationRequest struct {
	ServerID     int `json:"serverID"`
	TargetNodeID int `json:"targetNodeID"`
	// SourceNodeID is the node the server was on when the move was decided.
	// Every check behind a request - who may move it, onto which node - was
	// made against that placement, and a request waiting in the queue could
	// run after the server had moved (a customer's transfer ahead of a
	// rebalance pulled it back onto the platform). 0 on requests from an older
	// Core: not checked.
	SourceNodeID int `json:"sourceNodeID,omitempty"`
	// PreStatus is the server's status when the move was decided. A re-run
	// after a Core crash or handover reads "migrating" from the database,
	// which made a rollback write "migrating" back and a successful move lose
	// a suspension.
	PreStatus   string `json:"preStatus,omitempty"`
	Reason      string `json:"reason"`      // "manual" | "rebalance"
	RequestedBy string `json:"requestedBy"` // user ID or "system"
}

// orchestrationStatus is the orchestrator-owned progress record, written to
// dylaris:migration:<uuid>:orchestration so the panel (Wave 5) can poll. It is
// distinct from the node-owned :status / :meta keys — we never clobber those.
type orchestrationStatus struct {
	Phase        string `json:"phase"`
	Error        string `json:"error,omitempty"`
	SourceNodeID int    `json:"sourceNodeID"`
	TargetNodeID int    `json:"targetNodeID"`
	Reason       string `json:"reason"`
	StartedAt    int64  `json:"startedAt"` // unix seconds
	UpdatedAt    int64  `json:"updatedAt"` // unix seconds
}

const (
	// migrationLockTTL is how long the per-server migration lock survives
	// WITHOUT a refresh - that is, how long a crashed Core's lock lingers. It is
	// NOT a bound on how long a migration may run: holdMigrationLock refreshes
	// it at a third of this for as long as the work lasts. It has to be short,
	// because a stale lock is waited out synchronously (migrationLockWait).
	migrationLockTTL = 60 * time.Second
	// migrationLockWait is how long one delivery waits for a held lock before
	// giving up. It MUST exceed migrationLockTTL so a dead Core's leftover lock
	// is always outlived; a lock still held after this belongs to a migration
	// that is genuinely alive elsewhere.
	migrationLockWait      = 90 * time.Second
	migrationLockPoll      = 1 * time.Second
	orchestrationStatusTTL = time.Hour
	migrationStopTimeout   = 90 * time.Second
	// migrationStageTimeout is the stage wait with no word from the source; each
	// report of the archive growing restarts it, up to migrationProgressMaxWait.
	// The transfer waits below work the same way, each capped on its own.
	migrationStageTimeout    = 5 * time.Minute
	migrationProgressMaxWait = 6 * time.Hour
	migrationTransferTimeout = 30 * time.Minute // multi-GB transfer to target
	// migrationR2PhaseTimeout bounds each leg (upload, then download) of the
	// cross-LAN BYON R2 fallback while the node reports no progress (a node
	// older than the report never does). Longer than the LAN/overlay transfer
	// because a BYON home uplink is slow. Each leg's URLs are signed for
	// migrationTransferTTL as it starts.
	migrationR2PhaseTimeout    = 1 * time.Hour
	migrationPollInterval      = 2 * time.Second
	migrationTokenTTL          = migrationProgressMaxWait // checked on every pull attempt, so it must last the whole wait
	migrationQueueBlockTimeout = 5 * time.Second          // BLPOP timeout; not a hot spin
)

func NewMigrationOrchestrator(s store.Store, r *redis.Client, q *QueueService, g GatewayProvider, clusterSecret string) *MigrationOrchestrator {
	return &MigrationOrchestrator{
		store:         s,
		redis:         r,
		queue:         q,
		gateway:       g,
		clusterSecret: clusterSecret,
	}
}

// SetLeader wires the leader-election gate. The queue consumer only runs on the
// elected Core; followers idle.
func (o *MigrationOrchestrator) SetLeader(l leader.Election) { o.leader = l }

// Start launches the queue-consumer goroutine. Returns immediately.
func (o *MigrationOrchestrator) Start(ctx context.Context) {
	log.Println("Migration Orchestrator started")
	go o.consume(ctx)
	go o.sweepR2TransfersLoop(ctx)
}

// migrationR2SweepKey holds the R2 transfer objects to delete once more after
// their pre-signed URLs expired, scored by that time (unix seconds).
const migrationR2SweepKey = "dylaris:migration:r2sweep"

// migrationR2SweepUploadsKey maps a transfer object's key to its multipart
// upload while that upload is neither completed nor aborted. Beside the ZSET
// rather than in its members, so an older Core still reads those as keys.
const migrationR2SweepUploadsKey = "dylaris:migration:r2sweep:uploads"

// sweepR2TransfersLoop runs the sweep on the leader every quarter hour.
func (o *MigrationOrchestrator) sweepR2TransfersLoop(ctx context.Context) {
	t := time.NewTicker(15 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if o.leader != nil && !o.leader.IsLeader() {
				continue
			}
			o.sweepR2Transfers(ctx, time.Now(), o.deleteTransferObject)
		}
	}
}

// sweepR2Transfers deletes every recorded transfer object whose URLs have
// expired, and forgets it only once the delete succeeded.
func (o *MigrationOrchestrator) sweepR2Transfers(ctx context.Context, now time.Time, del func(ctx context.Context, key, uploadID string) error) {
	due, err := o.redis.ZRangeByScoreWithScores(ctx, migrationR2SweepKey, &redis.ZRangeBy{
		Min: "-inf", Max: strconv.FormatInt(now.Unix(), 10),
	}).Result()
	if err != nil {
		log.Printf("migration: R2 transfer object sweep could not read its list: %v", err)
		return
	}
	for _, z := range due {
		key, _ := z.Member.(string)
		uploadID, _ := o.redis.HGet(ctx, migrationR2SweepUploadsKey, key).Result()
		if err := del(ctx, key, uploadID); err != nil {
			// A storage that went away (switched off S3, deleted bucket) will
			// not come back for this key; a week of retries is enough.
			if now.Sub(time.Unix(int64(z.Score), 0)) > 7*24*time.Hour {
				o.redis.ZRem(ctx, migrationR2SweepKey, key)
				o.redis.HDel(ctx, migrationR2SweepUploadsKey, key)
			}
			log.Printf("migration: R2 transfer object sweep failed (%s): %v", key, err)
			continue
		}
		o.redis.ZRem(ctx, migrationR2SweepKey, key)
		o.redis.HDel(ctx, migrationR2SweepUploadsKey, key)
	}
}

func (o *MigrationOrchestrator) deleteTransferObject(ctx context.Context, key, uploadID string) error {
	bs, err := o.store.GetDefaultBackupStorage()
	if err != nil {
		return fmt.Errorf("no S3/R2 backup storage to sweep: %w", err)
	}
	prov, err := openTransferStorage(ctx, bs, o.connection)
	if err != nil {
		return err
	}
	if err := prov.Delete(ctx, key); err != nil {
		return err
	}
	// Deleting the key leaves a pending upload's parts stored.
	if uploadID != "" {
		return prov.AbortMultipart(ctx, key, uploadID)
	}
	return nil
}

// EnqueueMigration pushes a migration request onto the queue. Callable from any
// Core (the manual endpoint, the Wave 4 worker); the leader executes it.
//
// One request per server at a time: the queue runs one migration at a time
// for the whole platform, and a request against a node that never answers
// holds it for minutes - so a customer looping transfers of one server held
// every other move, and the stream's length cap dropped older requests.
// ErrMigrationQueued when one is already queued or running.
func (o *MigrationOrchestrator) EnqueueMigration(ctx context.Context, serverID, targetNodeID int, reason, requestedBy string) error {
	srv, err := o.store.GetServerByID(serverID)
	if err != nil || srv == nil {
		return fmt.Errorf("load server %d: %w", serverID, err)
	}
	marked, err := o.redis.SetNX(ctx, migrationQueuedKey(serverID), reason, migrationQueuedTTL).Result()
	if err != nil {
		return fmt.Errorf("mark migration queued: %w", err)
	}
	if !marked {
		return ErrMigrationQueued
	}
	req := MigrationRequest{
		ServerID:     serverID,
		TargetNodeID: targetNodeID,
		SourceNodeID: srv.NodeID,
		PreStatus:    srv.Status,
		Reason:       reason,
		RequestedBy:  requestedBy,
	}
	data, err := json.Marshal(req)
	if err == nil {
		_, err = queue.Publish(ctx, o.redis, migrationStreamKey, data)
	}
	if err != nil {
		o.redis.Del(context.Background(), migrationQueuedKey(serverID))
		return fmt.Errorf("enqueue migration request: %w", err)
	}
	return nil
}

// ErrMigrationQueued refuses a second request for a server that has one.
var ErrMigrationQueued = errors.New("a move of this server is already queued or running")

// migrationQueuedTTL outlives the longest migration (the stop, staging, the
// migrate_in wait and two R2 legs, each grown by progress up to its cap), so
// the marker cannot lapse under a live one; a Core that died with it set frees
// it at the latest then.
const migrationQueuedTTL = 20 * time.Hour

// migrationAttemptSince is the node release that reports move progress per
// attempt. Moves were broken before it in any case: Core named the source by
// an id it never published under.
const migrationAttemptSince = "2026.10.04.8"

// migrationTargetSince is the node release that drops the node files a moved
// server arrives with. An older target starts the server from the archived
// .node_config.json, which a customer's source node wrote as it liked: image,
// memory, CPU and command on our host.
const migrationTargetSince = "2026.10.05.2"

// DefaultJvmFlags are always injected into the start command but not stored in
// extra_jvm_flags.
const DefaultJvmFlags = "-Dterminal.ansi=true -Djline.terminal=jline.UnsupportedTerminal"

func newMigrationAttempt() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// migrationQueuedKey is by server ID, which every request carries: Migrate
// releases it on every return, including the ones before the server loaded.
func migrationQueuedKey(serverID int) string {
	return fmt.Sprintf("dylaris:migration:queued:%d", serverID)
}

// migrationStoppedKey records that a move stopped a running server. The stop
// writes desired_state=stopped and "stopping" long before "migrating", so a
// Core killed in between left nothing that said the server had been running:
// the re-run read "stopped", moved it and left it down.
func migrationStoppedKey(serverID int) string {
	return fmt.Sprintf("dylaris:migration:stopped:%d", serverID)
}

// migrationStartTimeout bounds the best-effort online confirm after a move. A
// var so tests of a running server's move need not sit it out.
var migrationStartTimeout = 90 * time.Second

// migrationStoppedTTL outlives the longest move a re-run can still resume.
const migrationStoppedTTL = 24 * time.Hour

type migrationStopped struct {
	PreStatus string `json:"preStatus"`
	Source    int    `json:"source"`
	Target    int    `json:"target"`
}

// stoppedByThisMove returns the status the server had before req's own stop,
// when that stop is recorded and the server still reads as stopped by it.
func (o *MigrationOrchestrator) stoppedByThisMove(ctx context.Context, req MigrationRequest, status string) (string, bool) {
	if status != "stopping" && status != "stopped" && status != "migrating" {
		return "", false
	}
	raw, err := o.redis.Get(ctx, migrationStoppedKey(req.ServerID)).Result()
	if err != nil {
		return "", false
	}
	var m migrationStopped
	if json.Unmarshal([]byte(raw), &m) != nil || m.Source != req.SourceNodeID || m.Target != req.TargetNodeID {
		return "", false
	}
	return m.PreStatus, true
}

// stopServerForMove records the stop before sending it, so a re-run after a
// crash knows the server was running.
func (o *MigrationOrchestrator) stopServerForMove(ctx context.Context, req MigrationRequest, srv *models.Server, node *models.Node, preStatus string) error {
	b, _ := json.Marshal(migrationStopped{PreStatus: preStatus, Source: req.SourceNodeID, Target: req.TargetNodeID})
	if err := o.redis.Set(ctx, migrationStoppedKey(req.ServerID), b, migrationStoppedTTL).Err(); err != nil {
		return fmt.Errorf("record the stop: %w", err)
	}
	return o.stopServer(ctx, srv, node)
}

// consume is the leader-gated durable-queue loop. When not leader it idles on a
// short timer so a follower that becomes leader picks up pending requests
// quickly without hot-spinning. When leader it runs a consumer-group reader
// (Concurrency 1 = one migration at a time) until leadership is lost.
//
// Durability: a request is ACKed only after Migrate returns, so a leader crash
// mid-migration leaves the request pending; the next leader recovers it (same
// fixed consumer name) and re-runs Migrate. Source data is never deleted before
// cutover, so there is no data-loss window.
//
// That recovery runs straight into the dead leader's leftover per-server lock,
// and this handler ACKs whatever Migrate does — so Migrate must not treat a held
// lock as a reason to return. holdMigrationLock waits it out instead; see the
// "TOO LONG" half of its comment.
func (o *MigrationOrchestrator) consume(ctx context.Context) {
	consumer := queue.NewConsumer(o.redis, migrationStreamKey, migrationGroup, migrationConsumer)
	consumer.Concurrency = 1 // migrations are serialized

	handler := func(hctx context.Context, data []byte) error {
		var req MigrationRequest
		if err := json.Unmarshal(data, &req); err != nil {
			log.Printf("migration: bad request payload, dropping: %v", err)
			return nil // ack + drop malformed
		}
		o.Migrate(hctx, req)
		return nil // ack: Migrate records its own status/rollback
	}

	backoff := time.Duration(0)
	for {
		if ctx.Err() != nil {
			return
		}
		// Only the elected leader consumes; followers idle.
		if o.leader != nil && !o.leader.IsLeader() {
			select {
			case <-ctx.Done():
				return
			case <-time.After(migrationQueueBlockTimeout):
			}
			continue
		}
		// Run until this Core loses leadership (leaderCtx cancelled) or shutdown.
		leaderCtx, cancel := context.WithCancel(ctx)
		go o.watchLeadership(leaderCtx, cancel)
		err := consumer.Run(leaderCtx, handler)
		cancel()

		// Run never returns nil: it returns either a setup failure or the
		// context error it stopped on. A cancellation is this loop working as
		// designed - shutdown, or leadership handed over - so it resets the
		// backoff and goes straight back round, where the leader check parks it.
		if isContextError(err) {
			backoff = 0
			continue
		}

		// Anything else means Run could not get as far as its own read loop,
		// which in practice means EnsureGroup could not reach Redis. That
		// returns immediately, and without a delay here the loop simply went
		// straight back round, spawning a watchLeadership goroutine per turn
		// and never widening the gap however long the outage lasted.
		//
		// Worth being accurate about the severity: this was not a CPU-burning
		// spin. A refused dial costs about 2.1s against the configured client,
		// because go-redis retries it internally before returning (measured,
		// not assumed), so the loop turned every couple of seconds. The reason
		// to fix it is the unbounded retry rate and the goroutine per turn,
		// not a pegged core.
		backoff = nextMigrationBackoff(backoff)
		// Say plainly when waiting cannot help. A rejected credential or a
		// missing ACL grant produces the same steady retry line as a Redis
		// restart, and an operator watching the log has no way to tell that one
		// of them is waiting for them.
		if failure := database.ClassifyRedisError(err); failure.NeedsOperator() {
			log.Printf("migration: queue consumer cannot reach the queue and this will NOT clear on its own (%s): %v - retrying in %s", failure.Slug(), err, backoff)
		} else {
			log.Printf("migration: queue consumer stopped (%v), retrying in %s", err, backoff)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
	}
}

// Migration consumer retry bounds. These are no longer tied to the per-server
// lock TTL: recovering an interrupted migration used to depend on the queue
// resuming AFTER the stale lock had expired, which is a race the backoff cannot
// win and, lost, dropped the request. holdMigrationLock waits the lock out
// instead, so the recovery is correct whenever the queue comes back. What is
// left here is only how fast a consumer retries a Redis it cannot reach.
const (
	migrationRetryInitial = 1 * time.Second
	migrationRetryMax     = 30 * time.Second
)

// nextMigrationBackoff doubles up to the ceiling, starting at the initial delay.
func nextMigrationBackoff(current time.Duration) time.Duration {
	if current <= 0 {
		return migrationRetryInitial
	}
	next := current * 2
	if next > migrationRetryMax {
		return migrationRetryMax
	}
	return next
}

// isContextError reports whether err is a context cancellation or deadline,
// including one wrapped by a caller.
func isContextError(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// watchLeadership cancels leaderCtx as soon as this Core stops being the leader,
// so the migration consumer stops reading (only the leader migrates). A nil
// leader (single-Core dev mode) means run unconditionally.
func (o *MigrationOrchestrator) watchLeadership(ctx context.Context, cancel context.CancelFunc) {
	if o.leader == nil {
		return
	}
	t := time.NewTicker(migrationQueueBlockTimeout)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if !o.leader.IsLeader() {
				cancel()
				return
			}
		}
	}
}

// Migrate runs the full step machine for one request. Errors are logged and
// surfaced via the orchestration status key; we never return them to a caller
// (this runs async on the leader).
func (o *MigrationOrchestrator) Migrate(ctx context.Context, req MigrationRequest) {
	// The request is done with when this returns - except on a leadership
	// handover, where it stays pending for the next leader, and when another
	// Core is running it right now.
	keepMarker := false
	defer func() {
		if ctx.Err() != nil || keepMarker {
			return
		}
		o.redis.Del(context.Background(), migrationQueuedKey(req.ServerID))
		cur, err := o.store.GetServerByID(req.ServerID)
		// A re-run that gave up before the cutover, after an earlier attempt of
		// this move had stopped the server: it was running, so start it again
		// where it still is. After a cutover the server is on the target and
		// finishCutover already decided.
		if err == nil && cur != nil && cur.NodeID == req.SourceNodeID {
			if pre, ok := o.stoppedByThisMove(context.Background(), req, cur.Status); ok && movesAsRunning(pre) {
				if node, nerr := o.store.GetNodeByID(cur.NodeID); nerr == nil {
					o.restartOnSource(cur, node)
					cur.Status = "starting"
				}
			}
		}
		// Whatever this run was, the move it recorded is over: one request per
		// server, so a marker it did not match is stale.
		o.redis.Del(context.Background(), migrationStoppedKey(req.ServerID))
		// Nothing but this function ends "migrating", and the status watcher
		// leaves it alone. A return that did not set a status - a check that
		// failed on a re-run after a crash - put the one it had back.
		if err == nil && cur != nil && cur.Status == "migrating" {
			back := req.PreStatus
			if back == "" || back == "migrating" {
				back = "stopped"
			}
			o.store.UpdateServerStatus(req.ServerID, back)
		}
	}()

	// --- (a) Load + validate ---
	srv, err := o.store.GetServerByID(req.ServerID)
	if err != nil {
		log.Printf("migration: server %d not found: %v", req.ServerID, err)
		return
	}
	sourceNode, err := o.store.GetNodeByID(srv.NodeID)
	if err != nil {
		log.Printf("migration %s: source node %d not found: %v", srv.UUID, srv.NodeID, err)
		o.writeStatus(ctx, srv.UUID, "failed", "source node not found", srv.NodeID, req.TargetNodeID, req.Reason, time.Now())
		return
	}
	targetNode, err := o.store.GetNodeByID(req.TargetNodeID)
	if err != nil {
		log.Printf("migration %s: target node %d not found: %v", srv.UUID, req.TargetNodeID, err)
		o.writeStatus(ctx, srv.UUID, "failed", "target node not found", srv.NodeID, req.TargetNodeID, req.Reason, time.Now())
		return
	}

	startedAt := time.Now()
	writeStatus := func(phase, errMsg string) {
		o.writeStatus(ctx, srv.UUID, phase, errMsg, sourceNode.ID, targetNode.ID, req.Reason, startedAt)
	}
	if req.SourceNodeID != 0 && srv.NodeID != req.SourceNodeID && srv.NodeID == req.TargetNodeID {
		o.resumeAfterCutover(ctx, req, srv, targetNode, &keepMarker)
		return
	}
	if req.SourceNodeID != 0 && srv.NodeID != req.SourceNodeID {
		log.Printf("migration %s: server moved from node %d to %d since the request was queued, refusing", srv.UUID, req.SourceNodeID, srv.NodeID)
		writeStatus("failed", "server was moved since this request was queued")
		return
	}
	// Before anything is stopped: a source that is not there cannot stage, and
	// waiting for it held the platform's one migration slot for minutes while
	// its server sat stopped.
	if sourceNode.Status != "online" {
		log.Printf("migration %s: source node %d not online (%s)", srv.UUID, sourceNode.ID, sourceNode.Status)
		writeStatus("failed", "source node not online")
		return
	}
	// Both ends must report progress per attempt (queue.MigrationProgressID).
	// An older node reports under the bare uuid, which this Core no longer
	// reads, so its move would only time out - after the server was stopped.
	for _, n := range []*models.Node{sourceNode, targetNode} {
		if !nodeAtLeast(ctx, o.redis, n.Token, migrationAttemptSince) {
			log.Printf("migration %s: node %d is older than %s", srv.UUID, n.ID, migrationAttemptSince)
			writeStatus("failed", fmt.Sprintf("node %d must be updated before it can take part in a move", n.ID))
			return
		}
	}
	if !nodeAtLeast(ctx, o.redis, targetNode.Token, migrationTargetSince) {
		log.Printf("migration %s: target node %d is older than %s", srv.UUID, targetNode.ID, migrationTargetSince)
		writeStatus("failed", fmt.Sprintf("node %d must be updated before it can take part in a move", targetNode.ID))
		return
	}
	attempt := newMigrationAttempt()
	progress := queue.MigrationProgressID(srv.UUID, attempt)

	// Without the gateway a server simply takes its new node's address; what
	// that cannot carry is refused here, before anything is stopped.
	if problem := DirectMoveProblem(o.store, srv); problem != "" {
		log.Printf("migration %s: refused in direct mode: %s", srv.UUID, problem)
		writeStatus("failed", problem)
		return
	}
	if targetNode.ID == sourceNode.ID {
		log.Printf("migration %s: target == source (%d), refusing", srv.UUID, targetNode.ID)
		writeStatus("failed", "target node equals source node")
		return
	}
	if targetNode.Status != "online" {
		log.Printf("migration %s: target node %d not online (%s)", srv.UUID, targetNode.ID, targetNode.Status)
		writeStatus("failed", "target node not online")
		return
	}

	// --- (b) Acquire per-server lock ---
	releaseLock, ok := o.lockMigration(ctx, srv.UUID, req, &keepMarker, writeStatus)
	if !ok {
		return
	}
	defer releaseLock()
	// Always clear any admin cancel flag when the migration ends, so a too-late
	// cancel (arrived post-cutover and ignored) never lingers into a future move.
	defer o.redis.Del(context.Background(), migrationCancelKey(srv.UUID))

	// Progress the nodes reported for an EARLIER attempt lives for an hour. Read
	// as this attempt's, a leftover "staged" and "transferred" cut the server
	// over onto the first attempt's copy and had the source's current data
	// deleted. Cleared before this attempt sends anything.
	o.redis.Del(ctx,
		queue.MigrationStatusKey(sourceNode.Token, srv.UUID), queue.MigrationMetaKey(sourceNode.Token, srv.UUID),
		queue.MigrationStatusKey(targetNode.Token, srv.UUID), queue.MigrationMetaKey(targetNode.Token, srv.UUID))

	// Not while the node installs, updates, copies or restores this server: the
	// archive would hold half of it, and the source is deleted after cutover.
	// Checked here as well as at enqueue, because the rebalancer queues too and
	// a job can start in between.
	if busy, _ := o.redis.Exists(ctx, NodeBusyKey(srv.UUID)).Result(); busy > 0 || srv.Status == "installing" {
		log.Printf("migration %s: the node is working on the server, not moving it", srv.UUID)
		writeStatus("failed", "the node is working on this server (install, update or restore); move it when that has finished")
		return
	}

	// --- (c) Starting ---
	writeStatus("starting", "")
	preStatus := srv.Status
	if preStatus == "migrating" && req.PreStatus != "" {
		preStatus = req.PreStatus
	}
	// An earlier attempt of this move stopped it and the Core died before the
	// move ended: it is "stopping", "stopped" or "migrating" because of us.
	stoppedEarlier := false
	if pre, ok := o.stoppedByThisMove(ctx, req, srv.Status); ok {
		preStatus, stoppedEarlier = pre, true
	}
	wasRunning := movesAsRunning(preStatus)

	// --- (d) Rebalance player gate (manual moves skip — admin chose to move) ---
	if req.Reason == "rebalance" && wasRunning {
		if players := o.currentPlayerCount(ctx, srv.UUID); players > 0 {
			log.Printf("migration %s: aborting rebalance, %d players online", srv.UUID, players)
			writeStatus("aborted_players", fmt.Sprintf("%d players online", players))
			return
		}
	}

	// --- (e) Stop the running server ---
	if wasRunning {
		writeStatus("migrating", "")
		if !stoppedEarlier {
			if err := o.stopServerForMove(ctx, req, srv, sourceNode, preStatus); err != nil {
				log.Printf("migration %s: stop failed: %v", srv.UUID, err)
				o.rollbackPreCutover(ctx, srv, sourceNode, targetNode, attempt, wasRunning, preStatus, writeStatus, "stop failed")
				return
			}
		}
		// A JVM still "stopping" from the earlier attempt is waited for, never
		// archived; "migrating" was written only after it had stopped.
		if !(stoppedEarlier && srv.Status == "migrating") && !o.waitForStopped(ctx, srv.ID, migrationStopTimeout) {
			log.Printf("migration %s: stop timed out", srv.UUID)
			o.rollbackPreCutover(ctx, srv, sourceNode, targetNode, attempt, wasRunning, preStatus, writeStatus, "stop timed out")
			return
		}
	}

	// --- (f) migrate_out (source stages archive) ---
	o.store.UpdateServerStatus(srv.ID, "migrating")
	// Open Beam sessions end here and reconnect read-only (a ticket minted
	// while the server moves carries no write), and end again when the move
	// does, so they come back with their rights wherever the server landed.
	o.bumpBeamAccess(srv.UUID)
	defer o.bumpBeamAccess(srv.UUID)
	writeStatus("migrating", "")
	if err := o.queue.SendMigrateOutCommand(ctx, sourceNode.Token, srv.UUID, attempt); err != nil {
		log.Printf("migration %s: migrate_out queue failed: %v", srv.UUID, err)
		o.rollbackPreCutover(ctx, srv, sourceNode, targetNode, attempt, wasRunning, preStatus, writeStatus, "migrate_out queue failed")
		return
	}
	if phase, nerr := o.waitForNodePhase(ctx, sourceNode.Token, progress, "staged", migrationStageTimeout); phase != "staged" {
		log.Printf("migration %s: staging failed (phase=%s, err=%s)", srv.UUID, phase, nerr)
		o.rollbackPreCutover(ctx, srv, sourceNode, targetNode, attempt, wasRunning, preStatus, writeStatus, "staging failed: "+nerr)
		return
	}

	// --- (g) migrate_in (target pulls + verifies) ---
	meta, err := o.readMeta(ctx, sourceNode.Token, progress)
	if err != nil {
		log.Printf("migration %s: cannot read meta: %v", srv.UUID, err)
		o.rollbackPreCutover(ctx, srv, sourceNode, targetNode, attempt, wasRunning, preStatus, writeStatus, "meta read failed")
		return
	}
	// Key the pull token with the SOURCE node's per-node secret so a stolen token is
	// scoped to that one node, not the whole cluster.
	secret, ok, serr := redisacl.LoadNodeSecret(o.store, o.clusterSecret, sourceNode.ID)
	if serr != nil || !ok {
		log.Printf("migration %s: source node secret unavailable: %v", srv.UUID, serr)
		o.rollbackPreCutover(ctx, srv, sourceNode, targetNode, attempt, wasRunning, preStatus, writeStatus, "source node secret unavailable")
		return
	}
	migKey := string(secret)
	token, err := migration.MintToken(migKey, srv.UUID, sourceNode.Token, migrationTokenTTL)
	if err != nil {
		log.Printf("migration %s: mint token failed: %v", srv.UUID, err)
		o.rollbackPreCutover(ctx, srv, sourceNode, targetNode, attempt, wasRunning, preStatus, writeStatus, "token mint failed")
		return
	}
	// The source is named by its TOKEN: that is the id the node publishes its
	// pull endpoint under (dylaris:migration:endpoint:<token>, the only one its
	// Redis ACL lets it write). This passed the numeric database id, under which
	// nothing is ever published - so every move failed with "source endpoint
	// unavailable", after the server had been stopped and archived.
	// See migrationSourceLANIPs for who is handed the source's LAN addresses.
	sourcePrivateIPs := migrationSourceLANIPs(sourceNode, targetNode)
	if err := o.queue.SendMigrateInCommand(ctx, targetNode.Token, srv.UUID, attempt, sourceNode.Token, token, meta.SHA256, meta.Size, sourcePrivateIPs, srv.DiskLimit, movedDiskGrace(ctx, o.redis, sourceNode, targetNode, srv.UUID)); err != nil {
		log.Printf("migration %s: migrate_in queue failed: %v", srv.UUID, err)
		o.rollbackPreCutover(ctx, srv, sourceNode, targetNode, attempt, wasRunning, preStatus, writeStatus, "migrate_in queue failed")
		return
	}
	// migrate_in reports "transferred" on success, or "need_remote" when this is
	// a BYON move and the target cannot reach the source over the LAN. In the
	// latter case we transfer through R2 (node-direct, no warp hairpin) instead.
	phase, nerr := o.waitForNodePhaseAny(ctx, targetNode.Token, progress, map[string]bool{"transferred": true, "need_remote": true}, migrationTransferTimeout)
	if phase == "need_remote" {
		log.Printf("migration %s: source LAN unreachable, falling back to R2 transfer", srv.UUID)
		if err := o.transferViaR2(ctx, srv, sourceNode, targetNode, attempt, meta.SHA256, meta.Size); err != nil {
			// Still pre-cutover: node_id unchanged, source authoritative — roll back.
			log.Printf("migration %s: R2 transfer failed: %v", srv.UUID, err)
			o.rollbackPreCutover(ctx, srv, sourceNode, targetNode, attempt, wasRunning, preStatus, writeStatus, migrationTransferReason(err))
			return
		}
		// R2 transfer verified the archive on the target — fall through to cutover.
	} else if phase != "transferred" {
		// Target self-cleans its partial (Wave 2b). node_id is NOT yet changed,
		// so the source remains authoritative — safe to roll back.
		log.Printf("migration %s: transfer failed (phase=%s, err=%s)", srv.UUID, phase, nerr)
		o.rollbackPreCutover(ctx, srv, sourceNode, targetNode, attempt, wasRunning, preStatus, writeStatus, "transfer failed: "+nerr)
		return
	}

	// Final pre-cutover cancel check: if an admin requested cancellation while the
	// last transfer wait was completing, roll back now (still pre-cutover, the
	// source is authoritative) instead of cutting over.
	if o.cancelRequested(ctx, srv.UUID) {
		log.Printf("migration %s: cancelled by admin before cutover", srv.UUID)
		o.rollbackPreCutover(ctx, srv, sourceNode, targetNode, attempt, wasRunning, preStatus, writeStatus, "cancelled before cutover")
		return
	}

	// Read before the cutover: after it the server counts as one of the
	// target's own and its port as taken there.
	keptPort := o.keptHostPort(ctx, srv, targetNode)

	// From here the server's traffic is billed to the target's owner. Its
	// counters hold the unbilled platform era; with no marker the first tick
	// would charge all of it, so the move does not happen without the seed.
	if sourceNode.OwnerID == nil && targetNode.OwnerID != nil {
		if err := SeedTrafficMarkers(ctx, o.store, o.redis, srv.UUID); err != nil {
			log.Printf("migration %s: seeding traffic markers: %v", srv.UUID, err)
			o.rollbackPreCutover(ctx, srv, sourceNode, targetNode, attempt, wasRunning, preStatus, writeStatus, "traffic markers could not be written")
			return
		}
	}

	// --- (h) CUTOVER: flip node_id + re-point route. Target now authoritative. ---
	if err := o.store.UpdateServerNode(srv.ID, targetNode.ID); err != nil {
		log.Printf("migration %s: UpdateServerNode failed: %v", srv.UUID, err)
		// Pre-cutover from the data POV (node_id flip failed, source still owns
		// data), so roll back like the earlier steps.
		o.rollbackPreCutover(ctx, srv, sourceNode, targetNode, attempt, wasRunning, preStatus, writeStatus, "node reassign failed")
		return
	}
	// Direct mode has no route: players reach the server at its new node's
	// address, and a managed domain follows on the next DNS reconcile.
	if !o.gatewayEnabled() {
		// nothing to re-point
	} else if err := o.gateway.MigrateServerRoutes(uint(srv.ID), uint(targetNode.ID)); err != nil {
		log.Printf("migration %s: MigrateServerRoutes failed post node-flip: %v", srv.UUID, err)
		// The route still names the source, which still holds the data and has
		// not been told to clean up: undo the flip and roll back. Stopping here
		// with node_id on the target left the target without a config and the
		// source copy uncleaned, which its reconciler restarted once the staged
		// archive aged out - reachable through the old route, managed by no one.
		if rerr := o.store.UpdateServerNode(srv.ID, sourceNode.ID); rerr == nil {
			// The failed push may still have landed; say where it lives again.
			if perr := o.gateway.MigrateServerRoutes(uint(srv.ID), uint(sourceNode.ID)); perr != nil {
				log.Printf("migration %s: re-pointing the route back at the source failed: %v", srv.UUID, perr)
			}
			o.rollbackPreCutover(ctx, srv, sourceNode, targetNode, attempt, wasRunning, preStatus, writeStatus, "route re-point failed: "+err.Error())
			return
		} else {
			// Both writes failing is the database down; the stale-copy case
			// remains for that, as before.
			log.Printf("migration %s: reverting the node flip failed: %v", srv.UUID, rerr)
		}
		// Not left on "migrating": nothing but the orchestrator ends that
		// status, and the server is on the target now, stopped.
		o.store.UpdateServerStatus(srv.ID, "stopped")
		o.store.UpdateServerDesiredState(srv.ID, "stopped")
		writeStatus("failed_post_cutover", "route re-point failed: "+err.Error())
		return
	}

	o.finishCutover(ctx, srv, sourceNode, targetNode, keptPort, wasRunning, preStatus, writeStatus)
	log.Printf("migration %s: done (node %d -> %d, reason=%s)", srv.UUID, sourceNode.ID, targetNode.ID, req.Reason)
}

// finishCutover is the move from the node flip on: the target's config, its
// start, the source's cleanup and the final status.
func (o *MigrationOrchestrator) finishCutover(ctx context.Context, srv *models.Server, sourceNode, targetNode *models.Node, keptPort int, wasRunning bool, preStatus string, writeStatus func(phase, errMsg string)) {
	// The machine the server left could read its voice key; a new one ends
	// that. Best-effort: a failure leaves voice on the old key, as before.
	// Before anything slow: a run left "running" refuses every backup of the
	// server on its new node.
	if fn := o.movedBackups.Load(); fn != nil {
		(*fn)(context.Background(), srv.ID)
	}
	o.resetOwnEditions(context.Background(), srv, targetNode)
	if err := RotateVoiceKey(ctx, o.store, o.redis, srv.ID); err != nil {
		log.Printf("migration %s: rotating the voice key failed: %v", srv.UUID, err)
	}

	// Re-resolve CPU pinning for the target host. Different hardware (fewer cores,
	// different P/E or X3D layout) means the source cpuset is no longer valid or
	// meaningful: auto is recomputed on the target, manual is reset to shared
	// unless the target is identical hardware. Persisted here, and sent with the
	// config below.
	effCpuset, _ := o.reResolvePinningForTarget(ctx, srv, sourceNode, targetNode)

	// The target holds no config for this server: it drops the one the archive
	// carried (migrationTargetSince). Core's values become the saved config the
	// target's reconciler starts from, in either run state. Sent before the
	// desired state turns online, and the reconciler cannot start the server
	// without it anyway.
	//
	// Past the cutover the move has happened, so what follows is no longer this
	// leader's to abandon: on the leader's context, a handover between the node
	// flip and these sends left the server on the target with no config, and the
	// retry refuses a server that is no longer on its source.
	postCutover := context.Background()
	docker := map[string]interface{}{
		"image":         srv.GameImage,
		"ram":           srv.Memory,
		"ramPaddingMB":  EffectiveRAMPaddingMB(o.store, srv.RAMPaddingMB, targetNode.RAMPaddingMB),
		"cpuLimit":      srv.CPULimit,
		"cpusetCpus":    effCpuset,
		"timezone":      srv.Timezone,
		"extraJvmFlags": strings.TrimSpace(DefaultJvmFlags + " " + srv.ExtraJvmFlags),
	}
	if keptPort > 0 {
		docker["hostPort"] = keptPort
	}
	// The archived config held the admin-set container port, and the target
	// drops that file: without it the target binds its own default.
	if srv.ContainerPort > 0 {
		docker["containerPort"] = srv.ContainerPort
	}
	// The extra ports follow the server before the target builds its
	// container: their rows still named the source node and its host ports, so
	// the target published the source's numbers - outside its range, or one
	// another server there holds - while its free-port pick, reading those
	// rows as the source's, could hand the same number out again.
	if fn := o.portsRehome.Load(); fn != nil {
		moved := *srv
		moved.NodeID = targetNode.ID
		(*fn)(&moved)
	}
	confErr := o.queue.SendCommand(postCutover, targetNode.Token, "reconfigure", map[string]interface{}{
		"uuid":            srv.UUID,
		"ownerId":         srv.OwnerID,
		"activeSubServer": srv.ActiveSubServer,
		"docker":          docker,
	}, nil)

	// --- (i) Start on target if it was running (best-effort) ---
	// An operator's suspension moves with the server. Writing "stopped"
	// lifted it: the power gate refuses only a "suspended" server.
	final := "stopped"
	if preStatus == "suspended" {
		final = "suspended"
	}
	switch {
	case confErr != nil:
		// Data is safe on the target, but it holds no config to start from, so
		// online would only read as a start that never comes.
		log.Printf("migration %s: config for target queue failed: %v", srv.UUID, confErr)
		o.store.UpdateServerStatus(srv.ID, final)
		o.store.UpdateServerDesiredState(srv.ID, "stopped")
		writeStatus("failed_post_cutover", "sending the config to the target failed: "+confErr.Error())
		// Still send cleanup: the move itself succeeded.
	case wasRunning:
		// No start command: the target has no container, and "start" only
		// restarts an existing one. The reconciler creates it from the config
		// sent above once the desired state reads online.
		o.store.UpdateServerStatus(srv.ID, "starting")
		o.store.UpdateServerDesiredState(srv.ID, "online")
		// Orchestration phase "finalizing" (not "starting") marks POST-cutover: it
		// disambiguates from the pre-cutover "starting" phase so the cancel endpoint
		// only offers cancellation while still pre-cutover.
		writeStatus("finalizing", "")
		// Best-effort confirm; do not fail the migration if start is slow.
		o.waitForOnline(ctx, srv.ID, migrationStartTimeout)
	default:
		o.store.UpdateServerStatus(srv.ID, final)
		o.store.UpdateServerDesiredState(srv.ID, "stopped")
	}

	// --- (j) Cleanup source copy ---
	if err := o.queue.SendMigrateCleanupCommand(postCutover, sourceNode.Token, srv.UUID); err != nil {
		// Non-fatal: the move succeeded, this just leaves a stale copy on the
		// source that an operator / orphan sweep can reclaim.
		log.Printf("migration %s: cleanup queue failed (stale copy left on source %d): %v", srv.UUID, sourceNode.ID, err)
	}

	// --- (k) Final status ---
	// The server's status was already set in step (i): "starting" if it was
	// running (StatusWatcher will flip it to "online") or "stopped" otherwise.
	// A failure step (i) recorded stays the last word.
	if confErr == nil {
		writeStatus("done", "")
	}
}

// resumeAfterCutover finishes a move whose Core was lost after the node flip:
// the re-run finds the server on its target already. Refused as "moved", it
// sent no migrate_cleanup, and the source's reconciler restarted its stopped
// copy on stale data once the staged archive aged out - two live instances.
// What it sends repeats safely: a re-sent config recreates the target's
// container in its run state, and a cleanup that already ran finds nothing.
func (o *MigrationOrchestrator) resumeAfterCutover(ctx context.Context, req MigrationRequest, srv *models.Server, targetNode *models.Node, keepMarker *bool) {
	startedAt := time.Now()
	writeStatus := func(phase, errMsg string) {
		o.writeStatus(ctx, srv.UUID, phase, errMsg, req.SourceNodeID, targetNode.ID, req.Reason, startedAt)
	}
	sourceNode, err := o.store.GetNodeByID(req.SourceNodeID)
	if err != nil {
		log.Printf("migration %s: source node %d not found: %v", srv.UUID, req.SourceNodeID, err)
		writeStatus("failed_post_cutover", "source node not found")
		return
	}
	releaseLock, ok := o.lockMigration(ctx, srv.UUID, req, keepMarker, writeStatus)
	if !ok {
		return
	}
	defer releaseLock()
	defer o.redis.Del(context.Background(), migrationCancelKey(srv.UUID))
	log.Printf("migration %s: already on node %d, finishing a move cut over before a restart", srv.UUID, targetNode.ID)

	preStatus := srv.Status
	if preStatus == "migrating" && req.PreStatus != "" {
		preStatus = req.PreStatus
	}
	if pre, ok := o.stoppedByThisMove(ctx, req, srv.Status); ok {
		preStatus = pre
	}
	// The flip may have landed without the route following it.
	if o.gatewayEnabled() {
		if err := o.gateway.MigrateServerRoutes(uint(srv.ID), uint(targetNode.ID)); err != nil {
			log.Printf("migration %s: re-pointing the route at the target failed: %v", srv.UUID, err)
		}
	}
	// No kept port: the server counts as the target's own now, so its port
	// reads as taken there. Without one the target keeps the port its
	// container has, or picks one and reports it.
	o.finishCutover(ctx, srv, sourceNode, targetNode, 0, movesAsRunning(preStatus), preStatus, writeStatus)
}

// lockMigration takes the per-server lock for Migrate, or reports why not and
// returns ok=false.
func (o *MigrationOrchestrator) lockMigration(ctx context.Context, serverUUID string, req MigrationRequest, keepMarker *bool, writeStatus func(phase, errMsg string)) (func(), bool) {
	release, err := o.holdMigrationLock(ctx, serverUUID, req.RequestedBy,
		migrationLockTTL, migrationLockWait, migrationLockPoll)
	if errors.Is(err, errMigrationLockHeld) {
		// Still held after the full wait, so it is not a dead Core's leftover:
		// another Core owns this migration and will finish it.
		log.Printf("migration %s: still locked after %s, another Core is migrating it - skipping", serverUUID, migrationLockWait)
		*keepMarker = true
		return nil, false
	}
	if isContextError(err) {
		// Leadership handover or shutdown while waiting out the lock. This is
		// NOT a failure of this migration: the handler's ACK runs on the same
		// cancelled context and fails too, so the request stays pending and the
		// next leader re-runs it. Returning through the branch below would
		// depend on writeStatus quietly no-opping for the same reason - true
		// today, and not something to leave resting on.
		log.Printf("migration %s: stopped while waiting for the lock (%v) - left pending for the next leader", serverUUID, err)
		return nil, false
	}
	if err != nil {
		log.Printf("migration %s: lock error: %v", serverUUID, err)
		writeStatus("failed", "lock error")
		return nil, false
	}
	return release, true
}

// errMigrationLockHeld means another Core holds this server's migration lock and
// kept holding it for the whole wait, so the work is genuinely alive elsewhere.
// Distinct from a lock ERROR, which is this Core failing to talk to Redis.
var errMigrationLockHeld = errors.New("migration lock held by another core")

// holdMigrationLock takes the per-server migration lock and keeps it alive for
// as long as the migration runs. Returns a release func, or an error.
//
// Four places read this key as "this server is migrating right now": the cancel
// endpoint ("in progress iff the lock is held"), the migration-status endpoint's
// cancellable flag, the rebalance worker's skip check, and this function. A
// one-shot SETNX with a fixed TTL cannot make that true, and got it wrong in
// both directions:
//
//   - TOO SHORT. The orchestrator's own budgets below allow 90s stop + 5m
//     staging + 30m transfer on the LAN path, and an hour per leg on the BYON R2
//     path. The lock lapsed under a migration that was still running, after
//     which Cancel answered "No migration is in progress" with a 409 and the
//     panel hid the button - for exactly the long migrations someone would want
//     to cancel - and the rebalance worker stopped skipping the server. So the
//     lock is refreshed while the work lasts.
//
//   - TOO LONG. A Core that dies mid-migration leaves the lock behind for the
//     rest of its TTL, and the queue redelivers the request as soon as the
//     process is back (Consumer.Run recovers its own pending entries before
//     taking new work) - well inside that window. Bailing there was not a pause
//     but a drop: the handler returns nil, so the entry is ACKed and
//     dedup-marked and nothing ever retries it, leaving the server stopped with
//     desired_state=stopped so the node reconciler will not bring it back. So a
//     held lock is waited out, and only a lock that survives the whole wait is
//     treated as somebody else's live work.
//
// ttl, wait and poll are parameters only so the tests can drive the loop; the
// single caller passes the migrationLock* constants.
func (o *MigrationOrchestrator) holdMigrationLock(ctx context.Context, uuid, requestedBy string, ttl, wait, poll time.Duration) (func(), error) {
	lockKey := fmt.Sprintf("dylaris:server:%s:migration", uuid)
	deadline := time.Now().Add(wait)
	for {
		acquired, err := o.redis.SetNX(ctx, lockKey, requestedBy, ttl).Result()
		if err != nil {
			return nil, fmt.Errorf("migration lock SETNX: %w", err)
		}
		if acquired {
			break
		}
		if !time.Now().Before(deadline) {
			return nil, errMigrationLockHeld
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(poll):
		}
	}

	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		t := time.NewTicker(ttl / 3)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				// SET, not EXPIRE: if the key did lapse - a Redis outage longer
				// than the TTL - EXPIRE on a missing key is a no-op and the lock
				// would stay gone for the rest of the migration.
				o.redis.Set(context.Background(), lockKey, requestedBy, ttl)
			}
		}
	}()
	return func() {
		close(done)
		// Wait for the refresher to be gone before deleting, or a tick already
		// in flight puts the lock straight back after the migration ended.
		<-stopped
		o.redis.Del(context.Background(), lockKey)
	}, nil
}

// rollbackPreCutover restores the server's DB status to its pre-migration value
// and, if it was running and we stopped it, re-starts it on the SOURCE node.
// Never deletes source data — by definition this is called before cutover, so
// the source is still authoritative. Writes orchestration phase "failed".
func (o *MigrationOrchestrator) rollbackPreCutover(ctx context.Context, srv *models.Server, sourceNode, targetNode *models.Node, attempt string, wasRunning bool, preStatus string, writeStatus func(string, string), reason string) {
	// The staged archive is a full copy of the server outside its quota, and
	// only a successful move's cleanup removed it: every failed attempt left
	// one behind, past even the server's deletion. Best-effort; an older node
	// ignores the command.
	//
	// Every send here is on context.Background(): a rollback reached through a
	// Core shutdown or lost leadership runs on a cancelled ctx, and the abort
	// and restart it could not send left the server down for hours.
	if err := o.queue.SendCommand(context.Background(), sourceNode.Token, "migrate_abort", map[string]interface{}{"uuid": srv.UUID}, nil); err != nil {
		log.Printf("migration %s: could not tell the source to drop its staged archive: %v", srv.UUID, err)
	}
	// The target may hold a whole copy by now - a pull that finished after Core
	// gave up, or one cancelled midway - outside any quota, with nothing that
	// would ever remove it; a later delete of the server goes to the source
	// only. Sent only here, before cutover, so the target is never where the
	// server lives. Best-effort; an older node ignores it.
	if targetNode != nil && attempt != "" {
		if err := o.queue.SendMigrateDiscardCommand(context.Background(), targetNode.Token, srv.UUID, attempt); err != nil {
			log.Printf("migration %s: could not tell the target to drop its copy: %v", srv.UUID, err)
		}
	}
	if wasRunning {
		o.restartOnSource(srv, sourceNode)
	} else {
		o.store.UpdateServerStatus(srv.ID, preStatus)
	}
	// If this rollback was triggered by an admin cancel, record it as the terminal
	// "cancelled" phase the panel recognises rather than a generic failure.
	if o.cancelRequested(ctx, srv.UUID) {
		writeStatus("cancelled", "migration cancelled by admin")
		return
	}
	writeStatus("failed", reason)
}

// restartOnSource undoes the stop a move sent: the server was running.
func (o *MigrationOrchestrator) restartOnSource(srv *models.Server, sourceNode *models.Node) {
	o.store.UpdateServerDesiredState(srv.ID, "online")
	o.store.UpdateServerStatus(srv.ID, "starting")
	if err := o.queue.SendCommand(context.Background(), sourceNode.Token, "start", map[string]interface{}{"uuid": srv.UUID}, nil); err != nil {
		log.Printf("migration %s: rollback restart on source failed: %v", srv.UUID, err)
	}
}

// --- Helpers ---

// SetOnMoving wires the immediate SFTP republish (SFTPSyncService.SyncSoon).
func (o *MigrationOrchestrator) SetOnMoving(fn func()) { o.onMoving = fn }

func (o *MigrationOrchestrator) bumpBeamAccess(uuid string) {
	if o.onMoving != nil {
		o.onMoving()
	}
	if o.redis == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := beamauth.BumpAccessEpoch(ctx, o.redis, uuid); err != nil {
		log.Printf("migration %s: beam access stamp: %v", uuid, err)
	}
}

// DirectMoveProblem says why srv cannot move between nodes under the current
// routing mode, or "" when it can. Without the gateway a proxy reaches its
// backends on its own node's network (servers_proxy.go), so moving either half
// cuts them apart. Whether a Swarm overlay lifts that is still to be tested.
func DirectMoveProblem(st interface {
	GetSetting(key string) (string, error)
}, srv *models.Server) string {
	if GatewayRoutingEnabled(st) {
		return ""
	}
	if srv.ServerType == "proxy" || srv.ProxyID != nil {
		return "Proxies and the servers behind them cannot move between nodes without gateway routing yet."
	}
	return ""
}

// keptHostPort is the host port to pin on the target in direct mode: the one
// the server has, if it lies in the target's game port range and Core knows no
// server holding it there. 0 lets the target allocate. The range rule is what
// keeps a home setup working that forwards one port range per machine: a port
// from the old machine's range is forwarded to the old machine.
func (o *MigrationOrchestrator) keptHostPort(ctx context.Context, srv *models.Server, target *models.Node) int {
	if o.gatewayEnabled() || srv.HostPort <= 0 {
		return 0
	}
	hb := LoadHeartbeat(ctx, o.redis, target.Token)
	if hb == nil || !InPortRange(srv.HostPort, hb.PortRange) {
		return 0
	}
	used, err := o.store.GetUsedHostPortsOnNode(target.ID)
	if err != nil {
		return 0
	}
	for _, p := range used {
		if p == srv.HostPort {
			return 0
		}
	}
	return srv.HostPort
}

func (o *MigrationOrchestrator) gatewayEnabled() bool {
	mode, _ := o.store.GetSetting("routing_mode")
	if mode == "" {
		mode = "ip_port"
	}
	return mode == "gateway" || mode == "both"
}

// migrationCancelKey is the admin cancel flag for an in-flight migration. The
// cancel endpoint SETs it; the pre-cutover poll loops and the pre-cutover guard
// check it and roll the migration back to the (still authoritative) source. It
// has no effect once node_id has flipped at cutover.
func migrationCancelKey(serverUUID string) string {
	return fmt.Sprintf("dylaris:server:%s:migration:cancel", serverUUID)
}

// cancelRequested reports whether an admin has requested cancellation of this
// server's in-flight migration. Best-effort: a Redis error reads as "not
// cancelled" so a transient blip (or a cancelled ctx on leadership loss) never
// aborts a healthy migration by itself.
func (o *MigrationOrchestrator) cancelRequested(ctx context.Context, serverUUID string) bool {
	n, err := o.redis.Exists(ctx, migrationCancelKey(serverUUID)).Result()
	return err == nil && n > 0
}

// stopServer sends a stop and sets desired_state=stopped so the node reconciler
// doesn't fight the stop by restarting the container.
// movesAsRunning reports whether a move must stop the server first and start
// it again after. A server that is starting or restarting has a JVM up, or on
// its way up: only "online" counted, so a move during a boot archived the
// directory of a live JVM and then deleted the running source container. Since
// the node reports "starting" for the whole boot, that window is minutes.
func movesAsRunning(status string) bool {
	switch status {
	case "online", "starting", "restarting":
		return true
	}
	return false
}

func (o *MigrationOrchestrator) stopServer(ctx context.Context, srv *models.Server, node *models.Node) error {
	o.store.UpdateServerDesiredState(srv.ID, "stopped")
	o.store.UpdateServerStatus(srv.ID, "stopping")
	return o.queue.SendCommand(ctx, node.Token, "stop", map[string]interface{}{"uuid": srv.UUID}, nil)
}

// waitForStopped polls the DB status (synced from Redis by StatusWatcher) until
// the server reports stopped/offline or the timeout elapses.
func (o *MigrationOrchestrator) waitForStopped(ctx context.Context, serverID int, timeout time.Duration) bool {
	return o.pollDBStatus(ctx, serverID, timeout, func(status string) bool {
		return status == "stopped" || status == "offline"
	})
}

// waitForOnline polls the DB status until "online" or the timeout. Best-effort.
func (o *MigrationOrchestrator) waitForOnline(ctx context.Context, serverID int, timeout time.Duration) bool {
	return o.pollDBStatus(ctx, serverID, timeout, func(status string) bool {
		return status == "online"
	})
}

func (o *MigrationOrchestrator) pollDBStatus(ctx context.Context, serverID int, timeout time.Duration, done func(string) bool) bool {
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(migrationPollInterval)
	defer ticker.Stop()
	for {
		srv, err := o.store.GetServerByID(serverID)
		if err == nil && done(srv.Status) {
			return true
		}
		// Admin cancel: return "not done" so the caller rolls back (pre-cutover
		// callers) or ends its best-effort wait (post-cutover waitForOnline).
		if err == nil && o.cancelRequested(ctx, srv.UUID) {
			return false
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
		}
	}
}

// waitForNodePhase polls the status key of the node it is WAITING ON until that
// node reaches wantPhase or "error", or the timeout elapses. Returns the last
// observed phase + any error message. A timeout returns the last phase seen
// (often "" if the node never wrote one).
//
// The key is named by nodeToken, so a phase can only come from the node that
// was asked for it. It used to be dylaris:migration:<uuid>:status, which every
// node in the fleet could write - and "transferred" here is what makes the
// caller flip node_id and delete the source copy. See queue.MigrationStatusKey.
func (o *MigrationOrchestrator) waitForNodePhase(ctx context.Context, nodeToken, progressID, wantPhase string, timeout time.Duration) (string, string) {
	return o.waitForNodePhaseAny(ctx, nodeToken, progressID, map[string]bool{wantPhase: true}, timeout)
}

// timeoutReason names the ONE cause an operator cannot guess: a node old enough
// to still report progress under the fleet-wide key nobody reads any more.
//
// The migration keys moved under the reporting node's own token so that Redis
// can refuse a forged phase (see queue.MigrationStatusKey). A node built before
// that writes the old name, this poll never sees it, and the move fails with a
// bare "timed out" that says nothing about what to do. The legacy key is used
// ONLY to tell those two apart - anything on the platform could have written it,
// so it never decides anything.
func (o *MigrationOrchestrator) timeoutReason(ctx context.Context, lastPhase, serverUUID string) string {
	if lastPhase != "" {
		return "timed out"
	}
	if n, err := o.redis.Exists(ctx, queue.LegacyMigrationStatusKey(serverUUID)).Result(); err == nil && n > 0 {
		return "timed out: a node in this move is too old to report progress securely - update it and try again"
	}
	return "timed out"
}

// waitForNodePhaseAny is waitForNodePhase for a SET of acceptable terminal
// phases. It returns as soon as the node reports any phase in `accept` (or
// "error", with its message), or the timeout elapses. Used by migrate_in, which
// can end in either "transferred" (got the copy) or "need_remote" (BYON LAN
// unreachable, use the R2 fallback).
func (o *MigrationOrchestrator) waitForNodePhaseAny(ctx context.Context, nodeToken, progressID string, accept map[string]bool, timeout time.Duration) (string, string) {
	key := queue.MigrationStatusKey(nodeToken, progressID)
	serverUUID := queue.MigrationProgressServer(progressID)
	start := time.Now()
	deadline := start.Add(timeout)
	ticker := time.NewTicker(migrationPollInterval)
	defer ticker.Stop()

	lastPhase := ""
	var lastBytes int64
	for {
		raw, err := o.redis.Get(ctx, key).Result()
		if err == nil && raw != "" {
			var st struct {
				Phase string `json:"phase"`
				Error string `json:"error,omitempty"`
				Bytes int64  `json:"bytes,omitempty"`
			}
			if json.Unmarshal([]byte(raw), &st) == nil {
				lastPhase = st.Phase
				// A node that reports work growing (an archive written, bytes
				// sent or received) gets the timeout again from now: a fixed
				// wait failed every move too large to stage or transfer in it.
				// Capped, so a customer's node counting up forever cannot hold
				// the serialized migration queue.
				// Changed, not grown: a node restarted mid-leg reruns the
				// redelivered command from 0.
				if st.Bytes != lastBytes {
					lastBytes = st.Bytes
					next := time.Now().Add(timeout)
					if limit := start.Add(migrationProgressMaxWait); next.After(limit) {
						next = limit
					}
					if next.After(deadline) {
						deadline = next
					}
				}
				if accept[st.Phase] {
					return st.Phase, ""
				}
				if st.Phase == "error" {
					return st.Phase, st.Error
				}
			}
		}
		if o.cancelRequested(ctx, serverUUID) {
			return lastPhase, "cancelled by admin"
		}
		if time.Now().After(deadline) {
			return lastPhase, o.timeoutReason(ctx, lastPhase, serverUUID)
		}
		select {
		case <-ctx.Done():
			return lastPhase, "context cancelled"
		case <-ticker.C:
		}
	}
}

// transferViaR2 is the cross-LAN BYON fallback transport. The source uploads its
// already-staged archive to a temporary R2 object (pre-signed PUT) and the target
// downloads it (pre-signed GET), verifies the sha256, and extracts — node-direct,
// $0 egress, no warp hairpin, and the two nodes never need to be reachable to
// each other. The transfer object is temporary (NOT a backup_run, so it never
// counts against the tenant's R2 quota) and is deleted when we're done, success
// or fail. On success the target has reported "transferred" exactly like
// migrate_in, so the caller proceeds to the normal cutover.
func (o *MigrationOrchestrator) transferViaR2(ctx context.Context, srv *models.Server, sourceNode, targetNode *models.Node, attempt, expectedSha256 string, expectedSize int64) error {
	progress := queue.MigrationProgressID(srv.UUID, attempt)
	bs, err := o.store.GetDefaultBackupStorage()
	if err != nil {
		return fmt.Errorf("resolve backup storage: %w", err)
	}
	prov, err := openTransferStorage(ctx, bs, o.connection)
	if err != nil {
		return err
	}

	// One key per attempt: the sweep below deletes it again after its URLs
	// expire, and must never reach the object of a later move of the server.
	key := fmt.Sprintf("migration-transfer/%s-%s.zip", srv.UUID, attempt)
	ttl := migrationTransferTTL(o.store)
	// The PUT URL outlives the delete below: the source - a customer's node on
	// this path - can upload again until it expires, and that object was left
	// for good. Recorded before the URL exists, so no URL is ever untracked.
	if err := o.redis.ZAdd(ctx, migrationR2SweepKey, redis.Z{
		Score: float64(time.Now().Add(ttl + time.Minute).Unix()), Member: key,
	}).Err(); err != nil {
		return fmt.Errorf("record transfer object for cleanup: %w", err)
	}
	putURL, err := prov.UploadURL(ctx, key, ttl)
	if err != nil || putURL == "" {
		return fmt.Errorf("presign put url: %v", err)
	}
	// Always remove the temporary transfer object — on success it's redundant once
	// the target has it, on failure we must not leak it. Background ctx so a
	// cancelled migration still cleans up.
	defer func() {
		if derr := prov.Delete(context.Background(), key); derr != nil {
			log.Printf("migration %s: R2 transfer object cleanup failed (%s): %v", srv.UUID, key, derr)
		}
	}()

	uploadID, partURLs, err := presignMigrationParts(ctx, prov, key, expectedSize, ttl)
	if err != nil {
		return err
	}
	completed := false
	if uploadID != "" {
		defer func() {
			if completed {
				return
			}
			if aerr := prov.AbortMultipart(context.Background(), key, uploadID); aerr != nil {
				log.Printf("migration %s: R2 transfer upload abort failed (%s): %v", srv.UUID, key, aerr)
				return
			}
			o.redis.HDel(context.Background(), migrationR2SweepUploadsKey, key)
		}()
		// This defer dies with the process, so a Core that goes away
		// mid-push leaves the upload to the sweep.
		if err := o.redis.HSet(ctx, migrationR2SweepUploadsKey, key, uploadID).Err(); err != nil {
			return fmt.Errorf("record transfer upload for cleanup: %w", err)
		}
	}

	// Source uploads its staged archive to R2.
	if err := o.queue.SendMigratePushR2Command(ctx, sourceNode.Token, srv.UUID, attempt, putURL, partURLs, backupPartSize); err != nil {
		return fmt.Errorf("queue migrate_push_r2: %w", err)
	}
	if phase, nerr := o.waitForNodePhase(ctx, sourceNode.Token, progress, "pushed", migrationR2PhaseTimeout); phase != "pushed" {
		return refused("source R2 upload failed (phase=%s): %s", phase, nerr)
	}
	if uploadID != "" {
		if _, err := prov.CompleteMultipart(ctx, key, uploadID, backupPartSize); err != nil {
			return fmt.Errorf("complete transfer upload: %w", err)
		}
		completed = true
		o.redis.HDel(context.Background(), migrationR2SweepUploadsKey, key)
	}

	// Signed only now: the upload may have taken up to its cap, and the
	// download gets the same. The sweep waits for this URL as well.
	if err := o.redis.ZAdd(ctx, migrationR2SweepKey, redis.Z{
		Score: float64(time.Now().Add(ttl + time.Minute).Unix()), Member: key,
	}).Err(); err != nil {
		return fmt.Errorf("record transfer object for cleanup: %w", err)
	}
	getURL, err := prov.DownloadURL(ctx, key, ttl)
	if err != nil || getURL == "" {
		return fmt.Errorf("presign get url: %v", err)
	}

	// Target downloads from R2, verifies the hash, extracts. Reports "transferred".
	if err := o.queue.SendMigratePullR2Command(ctx, targetNode.Token, srv.UUID, attempt, getURL, expectedSha256, expectedSize, srv.DiskLimit, movedDiskGrace(ctx, o.redis, sourceNode, targetNode, srv.UUID)); err != nil {
		return fmt.Errorf("queue migrate_pull_r2: %w", err)
	}
	if phase, nerr := o.waitForNodePhase(ctx, targetNode.Token, progress, "transferred", migrationR2PhaseTimeout); phase != "transferred" {
		return refused("target R2 download failed (phase=%s): %s", phase, nerr)
	}
	return nil
}

// migrationTransferReason is the move status for a failed R2 transfer. The
// status is served to the server's owner and sub-users, and a storage error
// carries the operator's endpoint, bucket and request ids: the caller has
// logged it, and only a reason built for the reader (refused) gets through,
// as on the backup path.
func migrationTransferReason(err error) string {
	return "r2 transfer failed: " + nodeMessage(err, "move the archive through transfer storage")
}

// migrationTransferTTLMargin covers the last part that starts just before a
// leg's wait runs out, and the sweep that must not abort it.
const migrationTransferTTLMargin = 30 * time.Minute

// migrationTransferTTL signs the R2 move URLs and dates their sweep entry. A
// leg waits up to migrationProgressMaxWait while the node reports progress,
// and the node cannot ask for a fresh part URL on this path, so the operator's
// BYON presign TTL is only honoured where it is longer than that wait.
func migrationTransferTTL(st store.Store) time.Duration {
	return max(presignTTL(st, true), migrationProgressMaxWait+migrationTransferTTLMargin)
}

// migrationPutMaxSize is the S3/R2 single-PUT object limit. A staged archive
// above it goes up as a multipart upload in backupPartSize parts.
const migrationPutMaxSize int64 = 5 << 30

// presignMigrationParts starts a multipart upload for an archive too large for
// one PUT and signs a URL for every part, in part order. An archive that fits
// gets no upload: the single PUT is what every node, old or new, understands.
// ponytail: every URL rides in the one command (~1 KB each, ~500 for a 32 GB
// archive); ask for them as the upload goes, as backups do, if archives reach
// the hundreds of GB.
func presignMigrationParts(ctx context.Context, prov backupstorage.Storage, key string, size int64, ttl time.Duration) (string, []string, error) {
	if size <= migrationPutMaxSize {
		return "", nil, nil
	}
	parts := (size + backupPartSize - 1) / backupPartSize
	if parts > maxPartNumber {
		return "", nil, refused("staged archive of %d bytes is larger than transfer storage can take in %d parts", size, maxPartNumber)
	}
	uploadID, err := prov.CreateMultipart(ctx, key)
	if err != nil {
		return "", nil, fmt.Errorf("staged archive of %d bytes needs a multipart upload, which transfer storage refused: %w", size, err)
	}
	urls := make([]string, 0, parts)
	for p := int32(1); int64(p) <= parts; p++ {
		u, err := prov.UploadPartURL(ctx, key, uploadID, p, ttl)
		if err != nil {
			if aerr := prov.AbortMultipart(context.Background(), key, uploadID); aerr != nil {
				log.Printf("migration: transfer upload abort failed (%s): %v", key, aerr)
			}
			return "", nil, fmt.Errorf("presign transfer part %d: %w", p, err)
		}
		urls = append(urls, u)
	}
	return uploadID, urls, nil
}

// nodeMeta mirrors the node-owned dylaris:migration:<uuid>:meta JSON.
type nodeMeta struct {
	SHA256       string `json:"sha256"`
	Size         int64  `json:"size"`
	SourceNodeID string `json:"sourceNodeID"`
	StagedAt     int64  `json:"stagedAt"`
}

func (o *MigrationOrchestrator) readMeta(ctx context.Context, nodeToken, progressID string) (nodeMeta, error) {
	key := queue.MigrationMetaKey(nodeToken, progressID)
	raw, err := o.redis.Get(ctx, key).Result()
	if err != nil {
		return nodeMeta{}, err
	}
	var m nodeMeta
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nodeMeta{}, err
	}
	if m.SHA256 == "" {
		return nodeMeta{}, fmt.Errorf("meta missing sha256")
	}
	return m, nil
}

// currentPlayerCount reads the live player count for a server. Thin wrapper
// over playerCountFromStats so the orchestrator and the rebalance worker share
// one parser.
func (o *MigrationOrchestrator) currentPlayerCount(ctx context.Context, serverUUID string) int {
	return playerCountFromStats(ctx, o.redis, serverUUID)
}

// playerCountFromStats reads the latest entry of the per-server stats buffer
// stream and returns the player count, or 0 if unreadable. The buffer entry's
// "data" field is a JSON StatsPayload with a lowercase "players" field.
//
// An entry StatsSampleFresh rejects is 0 too, as in PlayersOnlineByServer: the
// stream outlives the container, so it is the count a stopped server had when
// it stopped, and it kept the rebalancer from ever picking that server.
func playerCountFromStats(ctx context.Context, rdb *redis.Client, serverUUID string) int {
	key := fmt.Sprintf("dylaris:server:%s:stats:buffer", serverUUID)
	msgs, err := rdb.XRevRangeN(ctx, key, "+", "-", 1).Result()
	if err != nil || len(msgs) == 0 {
		return 0
	}
	if at, ok := StatsEntryTime(msgs[0].ID); !ok || !StatsSampleFresh(at, time.Now()) {
		return 0
	}
	raw, ok := msgs[0].Values["data"].(string)
	if !ok || raw == "" {
		return 0
	}
	var p struct {
		Players int `json:"players"`
	}
	if json.Unmarshal([]byte(raw), &p) != nil {
		return 0
	}
	return p.Players
}

// writeStatus writes the orchestration progress record (best-effort).
// reResolvePinningForTarget re-evaluates a server's CPU pinning for the node it
// just moved to. auto is recomputed on the target topology; manual is kept only
// when the target hardware signature matches the source and the cpuset is still
// valid, otherwise it resets to shared so the operator re-pins intentionally on
// the new hardware. shared is unchanged. Returns the effective cpuset to apply
// and whether the server is pinned (so the caller recreates instead of plain start).
func (o *MigrationOrchestrator) reResolvePinningForTarget(ctx context.Context, srv *models.Server, source, target *models.Node) (string, bool) {
	if o.cpuPinning == nil {
		return target.CpusetCpus, false
	}
	switch srv.CPUPinningMode {
	case "auto":
		cs, _ := o.cpuPinning.AutoCpuset(ctx, target.Token, target.ID, srv.ID, srv.CPULimit, target.CpusetCpus)
		if err := o.store.UpdateServerCPUPinning(srv.ID, "auto", cs); err != nil {
			log.Printf("migration %s: persist recomputed auto cpuset failed: %v", srv.UUID, err)
		}
		srv.Cpuset = cs
		if cs == "" {
			return target.CpusetCpus, false // target has not reported a topology yet
		}
		log.Printf("migration %s: auto cpuset recomputed for target %s -> %s", srv.UUID, target.Name, cs)
		return cs, true
	case "manual":
		srcSig, _ := o.redis.Get(ctx, fmt.Sprintf("dylaris:node:%s:cpu:sig", source.Token)).Result()
		tgtSig, _ := o.redis.Get(ctx, fmt.Sprintf("dylaris:node:%s:cpu:sig", target.Token)).Result()
		sameHW := srcSig != "" && srcSig == tgtSig
		if sameHW && o.cpuPinning.ValidateCpuset(ctx, target.Token, srv.Cpuset, target.CpusetCpus) == nil {
			return srv.Cpuset, true // identical hardware -> keep the explicit pin
		}
		if err := o.store.UpdateServerCPUPinning(srv.ID, "shared", ""); err != nil {
			log.Printf("migration %s: reset manual pinning failed: %v", srv.UUID, err)
		}
		srv.CPUPinningMode = "shared"
		srv.Cpuset = ""
		log.Printf("migration %s: manual cpuset reset to shared (target %s hardware differs)", srv.UUID, target.Name)
		return target.CpusetCpus, false
	default: // shared / empty
		return target.CpusetCpus, false
	}
}

func (o *MigrationOrchestrator) writeStatus(ctx context.Context, serverUUID, phase, errMsg string, sourceNodeID, targetNodeID int, reason string, startedAt time.Time) {
	st := orchestrationStatus{
		Phase:        phase,
		Error:        errMsg,
		SourceNodeID: sourceNodeID,
		TargetNodeID: targetNodeID,
		Reason:       reason,
		StartedAt:    startedAt.Unix(),
		UpdatedAt:    time.Now().Unix(),
	}
	data, err := json.Marshal(st)
	if err != nil {
		return
	}
	key := fmt.Sprintf("dylaris:migration:%s:orchestration", serverUUID)
	if err := o.redis.Set(ctx, key, data, orchestrationStatusTTL).Err(); err != nil {
		log.Printf("migration %s: failed to write orchestration status: %v", serverUUID, err)
	}
}

// movedDiskGrace is the disk grace the source node holds for the server
// ("<limit> <ceiling>" in bytes, the node's own format), for the target to
// take over. The node-scoped key (node:<token>:server:<uuid>:disk_grace) is
// out of the target's Redis ACL, and the source forgets it on cleanup, so a
// server the owner decided warns rather than stops was stopped on arrival.
//
// Only from a node Core takes at its word. A customer's machine writes its
// own keys, and a grace it made up would hold disk on a node that is not
// theirs; between two of one customer's machines it is their own disk.
func movedDiskGrace(ctx context.Context, rdb *redis.Client, source, target *models.Node, serverUUID string) string {
	if rdb == nil || source == nil || target == nil {
		return ""
	}
	if source.Kind() == models.NodeKindBYON && (target.Kind() != models.NodeKindBYON || *target.OwnerID != *source.OwnerID) {
		return ""
	}
	v, err := rdb.Get(ctx, fmt.Sprintf("node:%s:server:%s:disk_grace", source.Token, serverUUID)).Result()
	if err != nil {
		return ""
	}
	return v
}

// migrationSourceLANIPs is what a migrate_in is told about the source's LAN.
//
// A move where either end sits outside the datacenter - a customer's machine
// (owned) or an External node - gets the source's LAN addresses, so a same-LAN
// move pulls directly and any other one answers need_remote and falls back to
// the object-storage transfer. Such a machine is reached only through a
// WireGuard spoke, and the overlay endpoint the node publishes for the pull is
// not reachable across it: with an empty list the target would try that
// endpoint, fail, and the move would roll back every time.
//
// Platform to platform stays overlay-only (nil). IsExternal reads a tag the node
// reports itself, which is acceptable here: it only chooses a transport, and a
// wrong answer costs a failed move, never access.
func migrationSourceLANIPs(source, target *models.Node) []string {
	if source.OwnerID != nil || target.OwnerID != nil || source.IsExternal() || target.IsExternal() {
		return source.PrivateIPs
	}
	return nil
}
