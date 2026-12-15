package services

import (
	"context"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

// desiredFlowStore records the desired state on top of flowStore.
type desiredFlowStore struct {
	*flowStore
	desired string
}

func (f *desiredFlowStore) UpdateServerDesiredState(_ int, desired string) error {
	f.mu.Lock()
	f.desired = desired
	f.mu.Unlock()
	return nil
}

// C2-166: a Core killed between sending the stop and writing "migrating" left
// nothing that said the move had stopped the server. The re-run read "stopped"
// and left it down, although it had been running with players.
func TestARerunAfterACrashInTheStopPhaseKeepsTheServerRunning(t *testing.T) {
	ctx := context.Background()
	prev := migrationStartTimeout
	migrationStartTimeout = 100 * time.Millisecond
	t.Cleanup(func() { migrationStartTimeout = prev })
	req := MigrationRequest{ServerID: 5, TargetNodeID: 2, SourceNodeID: 1, PreStatus: "online", Reason: "manual"}
	// crash leaves what a process killed during the stop leaves: the writes
	// and the stop command are out, and nothing after them ran, no rollback.
	crash := func(t *testing.T, landed string) (*MigrationOrchestrator, *desiredFlowStore, *simNodes, *redis.Client) {
		o, inner, sim, rdb := newFlow(t, "online")
		fs := &desiredFlowStore{flowStore: inner}
		o.store = fs
		srv, _ := fs.GetServerByID(5)
		src, _ := fs.GetNodeByID(1)
		if err := o.stopServerForMove(ctx, req, srv, src, "online"); err != nil {
			t.Fatal(err)
		}
		fs.UpdateServerStatus(5, landed)
		return o, fs, sim, rdb
	}
	marker := func(rdb *redis.Client) int64 {
		n, _ := rdb.Exists(ctx, "dylaris:migration:stopped:5").Result()
		return n
	}

	t.Run("the stop had landed", func(t *testing.T) {
		o, fs, sim, rdb := crash(t, "stopped")
		o.Migrate(ctx, req)
		if got := fs.status(); len(fs.cutovers) != 1 || got != "starting" || fs.desired != "online" {
			t.Fatalf("cutovers %v, status %q, desired %q; want it moved and started", fs.cutovers, got, fs.desired)
		}
		if n := len(sim.commands(flowSourceToken, "stop")); n != 1 {
			t.Fatalf("stop sent %d times, want only the first attempt's", n)
		}
		if marker(rdb) != 0 {
			t.Fatal("the marker outlived the move")
		}
	})
	t.Run("still stopping: waited for, not archived under a live JVM", func(t *testing.T) {
		o, fs, sim, _ := crash(t, "stopping")
		early := make(chan bool, 1)
		go func() {
			time.Sleep(time.Second)
			early <- len(sim.commands(flowSourceToken, "migrate_out")) != 0
			fs.UpdateServerStatus(5, "stopped")
		}()
		o.Migrate(ctx, req)
		if <-early {
			t.Error("archived while the server was still stopping")
		}
		if got := fs.status(); len(fs.cutovers) != 1 || got != "starting" {
			t.Fatalf("cutovers %v, status %q", fs.cutovers, got)
		}
	})
	for _, landed := range []string{"stopped", "migrating", "stopping"} {
		t.Run("a re-run that is refused starts it again, from "+landed, func(t *testing.T) {
			o, fs, sim, rdb := crash(t, landed)
			fs.nodes[2].Status = "offline"
			o.Migrate(ctx, req)
			deadline := time.Now().Add(2 * time.Second)
			for len(sim.commands(flowSourceToken, "start")) == 0 && time.Now().Before(deadline) {
				time.Sleep(20 * time.Millisecond)
			}
			if got := fs.status(); got != "starting" || fs.desired != "online" || len(sim.commands(flowSourceToken, "start")) != 1 {
				t.Fatalf("status %q, desired %q, starts %d; want it running again", got, fs.desired, len(sim.commands(flowSourceToken, "start")))
			}
			if marker(rdb) != 0 {
				t.Fatal("the marker outlived the move")
			}
		})
	}
	t.Run("a suspension since then stands", func(t *testing.T) {
		o, fs, sim, _ := crash(t, "suspended")
		fs.nodes[2].Status = "offline"
		o.Migrate(ctx, req)
		if got := fs.status(); got != "suspended" || fs.desired != "stopped" || len(sim.commands(flowSourceToken, "start")) != 0 {
			t.Fatalf("status %q, desired %q", got, fs.desired)
		}
	})
	t.Run("another move's marker is not this one's", func(t *testing.T) {
		o, fs, _, _ := crash(t, "stopped")
		fs.nodes[3] = fs.nodes[2]
		o.Migrate(ctx, MigrationRequest{ServerID: 5, TargetNodeID: 3, SourceNodeID: 1, Reason: "manual"})
		if got := fs.status(); got != "stopped" {
			t.Fatalf("status %q, want stopped", got)
		}
	})
	t.Run("a rollback clears it", func(t *testing.T) {
		o, fs, sim, rdb := crash(t, "stopped")
		sim.targetFails = true
		o.Migrate(ctx, req)
		if got := fs.status(); got != "starting" || marker(rdb) != 0 {
			t.Fatalf("status %q, marker %d", got, marker(rdb))
		}
	})
	t.Run("a re-run past the cutover", func(t *testing.T) {
		o, fs, _, rdb := crash(t, "migrating")
		fs.srv.NodeID = 2
		o.Migrate(ctx, MigrationRequest{ServerID: 5, TargetNodeID: 2, SourceNodeID: 1, PreStatus: "stopped", Reason: "manual"})
		if got := fs.status(); got != "starting" || marker(rdb) != 0 {
			t.Fatalf("status %q, marker %d; want it started on the target", got, marker(rdb))
		}
	})
}
