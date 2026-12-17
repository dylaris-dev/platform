package services

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"dylaris-core/store"
)

// Disabling a leader does not stop its process, and it keeps every peer it
// was given until it is told otherwise.
func TestARevokeReachesADisabledLeader(t *testing.T) {
	svc, fs, mr := twoLeaderService(t)
	for i := range fs.leaders {
		fs.leaders[i].Enabled = false
	}
	p := storePeer(7, "pubA", "10.0.99.2")
	p.AssignedLeader = "leader-01"
	fs.InsertWarpPeer(p)
	svc.DisconnectKeyPeers(context.Background(), 7)
	for _, l := range []string{"leader-01", "leader-02"} {
		if got := queued(t, mr, l); !slices.Equal(got, []string{"remove_peer:pubA"}) {
			t.Errorf("%s queue = %v, want the remove", l, got)
		}
	}
}

// A resync asked for by a disabled leader carries the peers still homed there
// (none once they were moved), so it drops every other one it holds.
func TestADisabledLeaderGetsItsResync(t *testing.T) {
	svc, fs, mr := twoLeaderService(t)
	fs.leaders[1].Enabled = false
	for pub, home := range map[string]string{"pub1": "leader-01", "pub2": "leader-02"} {
		p := storePeer(1, pub, "10.0.99."+pub[3:])
		p.AssignedLeader = home
		fs.InsertWarpPeer(p)
	}
	if err := svc.RequestResync(context.Background(), "leader-02"); err != nil {
		t.Fatal(err)
	}
	if err := svc.processResync(context.Background()); err != nil {
		t.Fatal(err)
	}
	vals, _ := mr.List("dylaris:warp:leader-02:queue")
	if len(vals) != 1 {
		t.Fatalf("queue = %v, want one resync", vals)
	}
	var cmd struct {
		Type  string
		Peers []struct{ Pubkey string }
	}
	if err := json.Unmarshal([]byte(vals[0]), &cmd); err != nil || cmd.Type != "resync" || len(cmd.Peers) != 1 || cmd.Peers[0].Pubkey != "pub2" {
		t.Fatalf("command %s (%v), want a resync with pub2 only", vals[0], err)
	}
}

// kill_old evicts the key's oldest peer wherever it lives. The remove went to
// the region the NEW peer got, so the evicted one kept its tunnel, and no row
// was left for a later revoke to find.
func TestEnroll_EvictedPeerIsRemovedFromItsOwnRegion(t *testing.T) {
	svc, fs, mr := enrollTestService(t)
	fs.regions = append(fs.regions, store.WarpRegion{Region: "region-b", Subnet: "10.0.98.0/24", Enabled: true})
	fs.leaders = append(fs.leaders, store.WarpLeader{LeaderID: "leader-b", Region: "region-b", Endpoint: "b:51820", Enabled: true})
	setAlive(t, mr, "leader-b")
	fs.InsertWarpPeer(storePeer(7, "old", "10.0.99.2"))

	key := store.WarpAPIKey{ID: 7, Policy: "fixed", MaxConns: 1, OnNewConn: "kill_old"}
	res, err := svc.Enroll(context.Background(), key, "new", nil)
	if err != nil || res.Region != "region-b" {
		t.Fatalf("enroll = %+v, %v; the fixture must place the new peer in region-b", res, err)
	}
	if got := queued(t, mr, "leader-01"); !slices.Contains(got, "remove_peer:old") {
		t.Errorf("leader-01 queue = %v, want the evicted peer's remove", got)
	}
}
