package database

import (
	"testing"

	"dylaris-core/store"
)

func TestIntegrationManagedRouteClaims(t *testing.T) {
	db, st := integrationDB(t)
	if err := applyManagedRouteClaims(db); err != nil {
		t.Fatalf("second run of the phase: %v", err)
	}
	a, b := newFixture(t, st), newFixture(t, st)
	domain, unknown := uniqueName("d-")+".example.test", uniqueName("u-")+".example.test"

	record := func(uuid, token string) {
		t.Helper()
		if err := st.RecordManagedRoutes([]store.ManagedRouteSeen{
			{Domain: domain, ServerUUID: uuid, LinkToken: token},
			{Domain: unknown, ServerUUID: "no-such-server", LinkToken: "x"},
		}); err != nil {
			t.Fatalf("RecordManagedRoutes: %v", err)
		}
	}
	want := func(domain string, serverID int, token string) {
		t.Helper()
		c, err := st.GetManagedRouteClaim(domain)
		if err != nil {
			t.Fatalf("GetManagedRouteClaim: %v", err)
		}
		if serverID == 0 {
			if c != nil {
				t.Fatalf("claim on %s = %+v, want none", domain, c)
			}
			return
		}
		if c == nil || c.ServerID != serverID || c.LinkToken != token || c.Age < 0 || c.Age.Minutes() > 1 {
			t.Fatalf("claim on %s = %+v, want server %d token %s, fresh", domain, c, serverID, token)
		}
	}

	record(a.server.UUID, "t1")
	want(domain, a.server.ID, "t1")
	want(unknown, 0, "")

	// Moved to another server: at once, not only when the row is stale.
	record(b.server.UUID, "t2")
	want(domain, b.server.ID, "t2")

	if _, err := db.Exec(`UPDATE managed_route_claims SET seen_at = NOW() - INTERVAL '1 hour' WHERE domain = $1`, domain); err != nil {
		t.Fatal(err)
	}
	record(b.server.UUID, "t2")
	want(domain, b.server.ID, "t2")

	if err := st.DeleteManagedRouteClaim(domain); err != nil {
		t.Fatal(err)
	}
	want(domain, 0, "")

	// A deleted server lets its domains go.
	record(a.server.UUID, "t1")
	if err := st.DeleteServer(a.server.ID); err != nil {
		t.Fatal(err)
	}
	want(domain, 0, "")
}

func TestIntegrationEnrollReportsTheEvictedPeersRegion(t *testing.T) {
	_, st := integrationDB(t)
	nodeID := uniqueName("node-")
	if _, err := st.CreateWarpAPIKey(store.WarpAPIKey{Name: "k", KeyHash: uniqueName("h_"), Policy: "general",
		MaxConns: 1, OnNewConn: "kill_old", NodeID: nodeID}); err != nil {
		t.Fatal(err)
	}
	k, err := st.GetWarpAPIKeyByNodeID(nodeID)
	if err != nil {
		t.Fatal(err)
	}
	enroll := func(pub, region string) (string, string) {
		t.Helper()
		_, evicted, from, err := st.EnrollPeerTx(k.ID, 1, "kill_old", pub, "", region,
			func(map[string]bool) (string, error) { return uniqueName("ip-"), nil })
		if err != nil {
			t.Fatalf("EnrollPeerTx: %v", err)
		}
		return evicted, from
	}
	first, second := uniqueName("p1_"), uniqueName("p2_")
	t.Cleanup(func() { _ = st.DeleteWarpPeerByPubkey(second) })
	if evicted, from := enroll(first, "region-a"); evicted != "" || from != "" {
		t.Fatalf("first enroll evicted %q from %q", evicted, from)
	}
	if evicted, from := enroll(second, "region-b"); evicted != first || from != "region-a" {
		t.Fatalf("evicted %q from %q, want %q from region-a", evicted, from, first)
	}
}
