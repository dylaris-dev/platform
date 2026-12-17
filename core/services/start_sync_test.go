package services

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"dylaris-core/models"
	"dylaris-core/store"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// slowNodeStore is two online servers of two tenants on two nodes, safe for
// the goroutine each of them gets.
type slowNodeStore struct {
	store.Store
	mu      sync.Mutex
	due     []models.ScheduledTask
	status  map[int]string
	records map[int]string // task id -> outcome
}

func (f *slowNodeStore) server(id int) *models.Server {
	f.mu.Lock()
	defer f.mu.Unlock()
	return &models.Server{ID: id, UUID: map[int]string{1: "slow", 2: "fine"}[id], NodeID: id, OwnerID: "o",
		Status: f.status[id], MemoryGuardAction: models.MemoryGuardRestart}
}
func (f *slowNodeStore) GetServerByID(id int) (*models.Server, error) { return f.server(id), nil }
func (f *slowNodeStore) GetServerByUUID(uuid string) (*models.Server, error) {
	return f.server(map[string]int{"slow": 1, "fine": 2}[uuid]), nil
}
func (f *slowNodeStore) GetNodeByID(id int) (*models.Node, error) {
	return &models.Node{ID: id, Token: map[int]string{1: "node-slow", 2: "node-fine"}[id]}, nil
}
func (f *slowNodeStore) GetUserBilling(string) (*store.UserBilling, error) {
	return &store.UserBilling{Status: "active"}, nil
}
func (f *slowNodeStore) ListDueScheduledTasks(time.Time, int) ([]models.ScheduledTask, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	due := f.due
	f.due = nil // claimed: next_run moves on
	return due, nil
}
func (f *slowNodeStore) ClaimScheduledTaskRun(int, time.Time, time.Time) (bool, error) {
	return true, nil
}
func (f *slowNodeStore) RecordScheduledTaskRun(id int, _ time.Time, status, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.records[id] = status
	return nil
}
func (f *slowNodeStore) UpdateServerStatus(id int, status string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status[id] = status
	return nil
}
func (f *slowNodeStore) UpdateServerDesiredState(int, string) error { return nil }
func (f *slowNodeStore) InsertNotification(*models.Notification) (int64, error) {
	return 1, nil
}
func (f *slowNodeStore) GetServerAuditState(int) (bool, bool, int, error) {
	return false, false, 0, nil
}

func newSlowNodeTest(t *testing.T, wait time.Duration) (*slowNodeStore, *redis.Client, func(context.Context, *models.Server)) {
	t.Helper()
	old := startSyncWait
	startSyncWait = wait
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	hang := make(chan struct{})
	t.Cleanup(func() { close(hang); rdb.Close(); startSyncWait = old })
	st := &slowNodeStore{status: map[int]string{1: "online", 2: "online"}, records: map[int]string{}}
	return st, rdb, func(_ context.Context, srv *models.Server) {
		if srv.UUID == "slow" {
			<-hang // a read the node never answers
		}
	}
}

// waitForCommand reports whether the node was sent something within d.
func waitForCommand(rdb *redis.Client, node string, d time.Duration) bool {
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if rdb.XLen(context.Background(), "dylaris:node:"+node+":cmds").Val() > 0 {
			return true
		}
	}
	return false
}

// One node that never answers froze the scheduled tasks and the memory guard
// of every tenant. Others go out while it hangs, and its own restart follows
// without the settings once the short wait is over.
func TestASlowNodeHoldsUpOnlyItself(t *testing.T) {
	restart := func(id, server int) models.ScheduledTask {
		return models.ScheduledTask{ID: id, ServerID: server, TaskType: "restart", ScheduleCron: "@hourly"}
	}
	event, _ := json.Marshal(memoryEvent{Event: MemoryEventCritical, UsedMB: 99, LimitMB: 100})
	for name, start := range map[string]func(*slowNodeStore, *redis.Client, func(context.Context, *models.Server)) (tick func()){
		"scheduled restart": func(st *slowNodeStore, rdb *redis.Client, sync func(context.Context, *models.Server)) func() {
			st.due = []models.ScheduledTask{restart(10, 1), restart(20, 2)}
			s := &ScheduledTaskService{store: st, redis: rdb, queue: NewQueueService(rdb), startSync: sync}
			return func() { s.startDue(context.Background()) }
		},
		"memory guard": func(st *slowNodeStore, rdb *redis.Client, sync func(context.Context, *models.Server)) func() {
			for _, uuid := range []string{"slow", "fine"} {
				rdb.RPush(context.Background(), "dylaris:server:"+uuid+":memory_events", string(event))
			}
			m := NewMemoryGuardService(st, rdb, NewQueueService(rdb), nil)
			m.SetStartSync(sync)
			return func() { m.startScan(context.Background()) }
		},
	} {
		t.Run(name, func(t *testing.T) {
			st, rdb, sync := newSlowNodeTest(t, 700*time.Millisecond)
			tick := start(st, rdb, sync)
			returned := make(chan struct{})
			go func() { tick(); close(returned) }()
			select {
			case <-returned:
			case <-time.After(500 * time.Millisecond):
				t.Error("the tick waits for the slow node")
			}
			if !waitForCommand(rdb, "node-fine", 500*time.Millisecond) {
				t.Error("the other tenant's restart waits for the slow node")
			}
			if !waitForCommand(rdb, "node-slow", 3*time.Second) {
				t.Error("the slow node's own restart never went out")
			}
		})
	}
}

// While a server's batch waits for its node, what comes due for it next is
// recorded as skipped instead of running beside it or piling up.
func TestAServersTasksNeverRunBesideEachOther(t *testing.T) {
	st, rdb, hang := newSlowNodeTest(t, 300*time.Millisecond)
	s := &ScheduledTaskService{store: st, redis: rdb, queue: NewQueueService(rdb), startSync: hang}
	ctx := context.Background()
	st.due = []models.ScheduledTask{{ID: 10, ServerID: 1, TaskType: "restart", ScheduleCron: "@hourly"}}
	first := s.startDue(ctx)
	st.due = []models.ScheduledTask{{ID: 11, ServerID: 1, TaskType: "restart", ScheduleCron: "@hourly"}}
	<-s.startDue(ctx)
	<-first
	if st.records[10] != "ok" || st.records[11] != "skipped" || rdb.XLen(ctx, "dylaris:node:node-slow:cmds").Val() != 1 {
		t.Fatalf("records %v, want the first carried out, the second skipped, one command", st.records)
	}
	// And the server is free again.
	st.status[1] = "online"
	st.due = []models.ScheduledTask{{ID: 12, ServerID: 1, TaskType: "restart", ScheduleCron: "@hourly"}}
	if <-s.startDue(ctx); st.records[12] != "ok" {
		t.Fatalf("records %v, want the next batch carried out", st.records)
	}
}

// A server still being worked on keeps its memory events for a later tick.
func TestMemoryEventsOfABusyServerWait(t *testing.T) {
	st, rdb, hang := newSlowNodeTest(t, 300*time.Millisecond)
	ctx := context.Background()
	const key = "dylaris:server:slow:memory_events"
	critical, _ := json.Marshal(memoryEvent{Event: MemoryEventCritical, UsedMB: 99, LimitMB: 100})
	m := NewMemoryGuardService(st, rdb, NewQueueService(rdb), nil)
	m.SetStartSync(hang)
	rdb.RPush(ctx, key, string(critical))
	first := m.startScan(ctx)
	for rdb.Exists(ctx, key).Val() != 0 {
		time.Sleep(time.Millisecond)
	}
	rdb.RPush(ctx, key, string(critical))
	if <-m.startScan(ctx); rdb.LLen(ctx, key).Val() != 1 {
		t.Fatal("the second event was taken while the first was being acted on")
	}
	<-first
	if <-m.startScan(ctx); rdb.Exists(ctx, key).Val() != 0 {
		t.Fatal("the event was never taken")
	}
}

func (f *slowNodeStore) SetServerLastCrash(int, string, time.Time) error  { return nil }
func (f *slowNodeStore) InsertServerAudit(*models.ServerAuditEvent) error { return nil }
