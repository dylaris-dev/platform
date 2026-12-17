package services

// Landing the node's memory guard events (node/memory_guard.go).

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dylaris-core/models"
	"dylaris-core/pkg/leader"

	"github.com/redis/go-redis/v9"
)

// The node appends JSON events to dylaris:server:<uuid>:memory_events, a list
// under the per-server prefix its Redis ACL already covers. A node that
// predates this writes nothing; a Core that predates it leaves the list to
// expire (the node caps and expires it).
const (
	memoryEventsPattern = "dylaris:server:*:memory_events"

	MemoryEventWarning  = "memory_warning"
	MemoryEventCritical = "memory_critical"
	MemoryEventOOM      = "oom_killed"

	// ServerAuditEventMemoryGuard is the audit row for every action taken here.
	ServerAuditEventMemoryGuard = "memory_guard"
	// NotifyTypeServerMemory is the notification type for all three events.
	NotifyTypeServerMemory = "server_memory"

	// A warning repeats every 5 minutes on the node while memory stays high;
	// the owner hears about it at most this often.
	memoryWarnNotifyEvery = 6 * time.Hour
	// An OOM loop (the log-shipper restarts Java up to three times) is one
	// incident, not three notifications. The crash is recorded every time.
	memoryOOMNotifyEvery = 30 * time.Minute
	// memory_critical repeats once memory drops and climbs again, and with
	// 'restart' that can be every few minutes.
	memoryCriticalNotifyEvery = 6 * time.Hour
	// memoryEventMaxAge is the node's TTL on the event list: no real event
	// can be older than this when it is drained.
	memoryEventMaxAge = time.Hour
)

// errPowerNotLanded marks a power() failure before desired_state was written:
// nothing changed, so the event is worth retrying.
var errPowerNotLanded = errors.New("power action not landed")

// memoryEvent mirrors the node's struct.
type memoryEvent struct {
	Event   string `json:"event"`
	At      int64  `json:"at"`
	UsedMB  int64  `json:"usedMB"`
	LimitMB int64  `json:"limitMB"`
	// QueuedAt is Core's own clock at the first requeue; the node never sets
	// it. A requeue resets the list TTL, so this is what bounds the event's age.
	QueuedAt int64 `json:"queuedAt,omitempty"`
}

// memoryGuardStore is the slice of store.Store this needs.
type memoryGuardStore interface {
	GetServerByUUID(uuid string) (*models.Server, error)
	GetNodeByID(id int) (*models.Node, error)
	UpdateServerStatus(id int, status string) error
	UpdateServerDesiredState(id int, desiredState string) error
	SetServerLastCrash(id int, reason string, at time.Time) error
	InsertNotification(n *models.Notification) (int64, error)
	GetServerAuditState(serverID int) (enabled, forceOn bool, count int, err error)
	InsertServerAudit(ev *models.ServerAuditEvent) error
}

type nodeCommander interface {
	SendCommand(ctx context.Context, nodeToken string, action string, config interface{}, installer interface{}) error
}

type MemoryGuardService struct {
	store  memoryGuardStore
	redis  *redis.Client
	queue  nodeCommander
	events *SystemEventsPublisher
	leader leader.Election
	// startSync is ScheduledTaskService's: what a restart writes first.
	startSync func(ctx context.Context, srv *models.Server)
	// running: the servers whose events are being acted on.
	running perServer[string]
}

func NewMemoryGuardService(s memoryGuardStore, r *redis.Client, q nodeCommander, ev *SystemEventsPublisher) *MemoryGuardService {
	return &MemoryGuardService{store: s, redis: r, queue: q, events: ev}
}

func (m *MemoryGuardService) SetLeader(l leader.Election) { m.leader = l }

// SetStartSync wires the boot preparation of the panel's restart into the
// guard's. Call before Start.
func (m *MemoryGuardService) SetStartSync(sync func(ctx context.Context, srv *models.Server)) {
	m.startSync = sync
}

// Start drains the event lists every 5 seconds on the leader. Leader-only
// because a drain is a read-and-delete: two Cores would split one server's
// events between them and both act.
func (m *MemoryGuardService) Start(ctx context.Context) {
	go func() {
		t := time.NewTicker(5 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if m.leader != nil && !m.leader.IsLeader() {
					continue
				}
				m.startScan(ctx)
			}
		}
	}()
}

// startScan lands every pending event beside the caller, one goroutine per
// server: a restart asks the server's node first, and one node that does not
// answer must not hold back the stop that saves another server's world. A
// server still being worked on keeps its events for a later tick, so they stay
// in order. The returned channel yields once all have landed: whether a server
// row changed.
func (m *MemoryGuardService) startScan(ctx context.Context) <-chan bool {
	// Collected first, as SCAN may name a key twice.
	uuids := map[string]string{}
	var cursor uint64
	for {
		keys, next, err := m.redis.Scan(ctx, cursor, memoryEventsPattern, 100).Result()
		if err != nil {
			break
		}
		for _, key := range keys {
			if parts := strings.Split(key, ":"); len(parts) == 4 {
				uuids[key] = parts[2]
			}
		}
		if cursor = next; cursor == 0 {
			break
		}
	}

	var wg sync.WaitGroup
	var changed atomic.Bool
	for key, uuid := range uuids {
		if !m.running.enter(uuid) {
			continue
		}
		wg.Go(func() {
			defer m.running.leave(uuid)
			for _, ev := range m.drain(ctx, key) {
				acted, retry := m.handle(ctx, uuid, ev)
				if acted {
					changed.Store(true)
				}
				if retry {
					m.requeue(ctx, key, ev)
				}
			}
		})
	}
	done := make(chan bool, 1)
	go func() {
		wg.Wait()
		if changed.Load() {
			m.events.Publish(ctx, "servers.changed", nil)
		}
		done <- changed.Load()
	}()
	return done
}

// drain reads and removes the list in one transaction, so an event the node
// appends in between is either read now or left for the next tick.
func (m *MemoryGuardService) drain(ctx context.Context, key string) []memoryEvent {
	pipe := m.redis.TxPipeline()
	rng := pipe.LRange(ctx, key, 0, -1)
	pipe.Del(ctx, key)
	if _, err := pipe.Exec(ctx); err != nil {
		return nil
	}
	var out []memoryEvent
	for _, raw := range rng.Val() {
		var ev memoryEvent
		if json.Unmarshal([]byte(raw), &ev) == nil {
			out = append(out, ev)
		}
	}
	return out
}

// requeue puts an event back after a database error. drain already deleted
// it, and the node fires memory_critical once per climb (re-armed only below
// 93%), so dropping it lost the configured stop for that whole run.
func (m *MemoryGuardService) requeue(ctx context.Context, key string, ev memoryEvent) {
	if ev.QueuedAt == 0 {
		ev.QueuedAt = time.Now().Unix()
	}
	data, _ := json.Marshal(ev)
	pipe := m.redis.TxPipeline()
	pipe.RPush(ctx, key, string(data))
	pipe.Expire(ctx, key, memoryEventMaxAge)
	if _, err := pipe.Exec(ctx); err != nil {
		log.Printf("memory guard: put back %s for %s: %v", ev.Event, key, err)
	}
}

// handle acts on one event. acted is true when the server row changed; retry
// is true when a database error kept the event from landing.
func (m *MemoryGuardService) handle(ctx context.Context, uuid string, ev memoryEvent) (acted, retry bool) {
	// Checked before any DB call so a stale event is dropped even while the
	// database is still down; acting on it would stop or restart a server
	// that has long since recovered.
	if ev.QueuedAt > 0 && time.Since(time.Unix(ev.QueuedAt, 0)) > memoryEventMaxAge {
		log.Printf("memory guard: dropping %s for %s, held back since %s", ev.Event, uuid, time.Unix(ev.QueuedAt, 0).UTC().Format(time.RFC3339))
		return false, false
	}
	srv, err := m.store.GetServerByUUID(uuid)
	if err != nil || srv == nil {
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			log.Printf("memory guard: load server %s for %s: %v", uuid, ev.Event, err)
			return false, true
		}
		return false, false
	}
	switch ev.Event {
	case MemoryEventWarning:
		if !m.once(ctx, uuid, "memory_warning_notified", memoryWarnNotifyEvery) {
			return false, false
		}
		m.notify(srv, "Server "+srv.Name+" is close to its memory limit",
			fmt.Sprintf("Memory reached %s of its limit, so the world was saved as a precaution. "+
				"If this keeps happening, give it more RAM or RAM headroom.", memPct(ev)))
		return false, false

	case MemoryEventCritical:
		action := srv.MemoryGuardAction
		if !models.ValidMemoryGuardAction(action) {
			action = models.MemoryGuardOff
		}
		taken := action
		// Only a running server. Anything else is already on its way down or
		// is being worked on (install, move), and a stop or restart would undo
		// or interrupt that. "starting" is a running JVM the node has not
		// pinged yet, and the node does not repeat the event while memory stays
		// high, so refusing it there dropped the action for that whole run.
		if action != models.MemoryGuardOff && srv.Status != "online" && srv.Status != "starting" {
			taken = "none"
		}
		if taken == models.MemoryGuardStop || taken == models.MemoryGuardRestart {
			if err := m.power(ctx, srv, taken); err != nil {
				log.Printf("memory guard: %s on server %s failed: %v", taken, uuid, err)
				if errors.Is(err, errPowerNotLanded) {
					return false, true
				}
				taken = "failed"
			}
		}
		log.Printf("memory guard: server %s held at %s of its memory limit, action %s (configured %s)", uuid, memPct(ev), taken, action)
		m.audit(srv.ID, ev, map[string]interface{}{"action": action, "taken": taken})
		acted := taken == models.MemoryGuardStop || taken == models.MemoryGuardRestart
		// The action runs every time; the owner hears about it once per window,
		// or a server that hits the wall after every restart floods the inbox.
		if !m.once(ctx, uuid, "memory_critical_notified", memoryCriticalNotifyEvery) {
			return acted, false
		}
		switch taken {
		case models.MemoryGuardStop:
			m.notify(srv, "Server "+srv.Name+" was stopped to save the world",
				fmt.Sprintf("Server %s was stopped to save the world: memory reached %s of its limit. "+
					"Give it more RAM or headroom.", srv.Name, memPct(ev)))
		case models.MemoryGuardRestart:
			m.notify(srv, "Server "+srv.Name+" was restarted to save the world",
				fmt.Sprintf("Server %s was restarted to save the world: memory reached %s of its limit. "+
					"Give it more RAM or headroom.", srv.Name, memPct(ev)))
		default:
			m.notify(srv, "Server "+srv.Name+" is about to run out of memory",
				fmt.Sprintf("Server %s has been at %s of its memory limit for 30 seconds and may be killed "+
					"without saving. Give it more RAM or headroom.", srv.Name, memPct(ev)))
		}
		return acted, false

	case MemoryEventOOM:
		// ev.At is the node host's clock, unchecked on BYON hardware. Core
		// drains within seconds of the kill, so a time in the future or older
		// than the list could hold is skew, and Core's clock is the better one:
		// a fast node clock kept the panel's OOM banner hidden.
		now := time.Now()
		at := time.Unix(ev.At, 0)
		if ev.At <= 0 || at.After(now) || at.Before(now.Add(-memoryEventMaxAge)) {
			at = now
		}
		if err := m.store.SetServerLastCrash(srv.ID, models.CrashReasonOOMKilled, at); err != nil {
			log.Printf("memory guard: record OOM kill of %s: %v", uuid, err)
			return false, true
		}
		log.Printf("memory guard: server %s was OOM-killed", uuid)
		m.audit(srv.ID, ev, nil)
		if m.once(ctx, uuid, "oom_notified", memoryOOMNotifyEvery) {
			m.notify(srv, "Server "+srv.Name+" was killed: out of memory",
				fmt.Sprintf("Server %s was killed: out of memory. It needs more RAM or RAM headroom.", srv.Name))
		}
		return true, false
	}
	return false, false
}

// power stops or restarts the server the way the panel's power buttons do.
// desired_state goes first: the node reconciler reads it, and a stop it does
// not know about is undone by a restart.
func (m *MemoryGuardService) power(ctx context.Context, srv *models.Server, action string) error {
	node, err := m.store.GetNodeByID(srv.NodeID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("node %d: %w: %w", srv.NodeID, errPowerNotLanded, err)
	}
	if node == nil {
		return fmt.Errorf("node %d: %v", srv.NodeID, err)
	}
	desired, status := "stopped", "stopping"
	if action == models.MemoryGuardRestart {
		desired, status = "online", "restarting"
	}
	if err := m.store.UpdateServerDesiredState(srv.ID, desired); err != nil {
		return fmt.Errorf("desired_state: %w: %w", errPowerNotLanded, err)
	}
	PublishDesiredState(ctx, m.redis, srv.UUID, desired)
	if action == models.MemoryGuardRestart {
		syncBeforeRestart(ctx, m.startSync, srv)
	}
	if err := m.store.UpdateServerStatus(srv.ID, status); err != nil {
		log.Printf("memory guard: status for %s: %v", srv.UUID, err)
	}
	return m.queue.SendCommand(ctx, node.Token, action, map[string]interface{}{
		"uuid": srv.UUID,
		// For the rebuilt container's zone and heap, as the power endpoint sends it.
		"docker": map[string]interface{}{"timezone": srv.Timezone, "ram": srv.Memory},
	}, nil)
}

// once reports whether this is the first call for (uuid, what) within every.
// A Redis error answers true: a duplicate notification beats a silent one.
func (m *MemoryGuardService) once(ctx context.Context, uuid, what string, every time.Duration) bool {
	ok, err := m.redis.SetNX(ctx, "dylaris:server:"+uuid+":"+what, "1", every).Result()
	return ok || err != nil
}

func (m *MemoryGuardService) notify(srv *models.Server, title, body string) {
	if srv.OwnerID == "" {
		return
	}
	if _, err := m.store.InsertNotification(&models.Notification{
		UserID: srv.OwnerID,
		Type:   NotifyTypeServerMemory,
		Title:  title,
		Body:   body,
		Link:   fmt.Sprintf("/servers/%d", srv.ID),
	}); err != nil {
		log.Printf("memory guard: notify owner of server %d: %v", srv.ID, err)
	}
}

// audit mirrors handlers.LogServerAudit's gate: rows only where audit is on.
func (m *MemoryGuardService) audit(serverID int, ev memoryEvent, extra map[string]interface{}) {
	enabled, force, _, err := m.store.GetServerAuditState(serverID)
	if err != nil || (!enabled && !force) {
		return
	}
	meta := map[string]interface{}{"event": ev.Event}
	if ev.LimitMB > 0 {
		meta["usedMB"], meta["limitMB"] = ev.UsedMB, ev.LimitMB
	}
	for k, v := range extra {
		meta[k] = v
	}
	if err := m.store.InsertServerAudit(&models.ServerAuditEvent{ServerID: serverID, EventType: ServerAuditEventMemoryGuard, Metadata: meta}); err != nil {
		log.Printf("memory guard: audit for server %d: %v", serverID, err)
	}
}

func memPct(ev memoryEvent) string {
	if ev.LimitMB <= 0 {
		return "the limit"
	}
	return fmt.Sprintf("%d%% (%d of %d MB)", ev.UsedMB*100/ev.LimitMB, ev.UsedMB, ev.LimitMB)
}
