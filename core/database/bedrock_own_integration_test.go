package database

import (
	"bytes"
	"testing"
)

// Phase 73 is additive: an old-style insert (a replica that predates the
// columns) lands as edge mode, and the CHECK refuses anything else.
// Skipped without DYLARIS_TEST_DB_HOST.
func TestIntegrationBedrockOwnColumnsAreAdditive(t *testing.T) {
	db, st := integrationDB(t)
	if err := applyBedrockOwnGeyser(db); err != nil { // InitDB ran it once already
		t.Fatalf("second apply: %v", err)
	}
	f := newFixture(t, st)
	domain := uniqueName("own_") + ".eu.example.test"
	if _, err := db.Exec(`INSERT INTO route_editions (domain, server_id, java, bedrock) VALUES ($1, $2, true, true)`, domain, f.server.ID); err != nil {
		t.Fatalf("old-style insert: %v", err)
	}
	t.Cleanup(func() { db.Exec(`DELETE FROM route_editions WHERE domain = $1`, domain) })
	list, err := st.ListRouteEditions(f.server.ID)
	if err != nil || len(list) != 1 || list[0].Mode != "edge" || list[0].GeyserTarget != "" || list[0].MediaKey != nil {
		t.Fatalf("read back: %+v, %v (want mode edge)", list, err)
	}
	if _, err := db.Exec(`UPDATE route_editions SET bedrock_mode = 'x' WHERE domain = $1`, domain); err == nil {
		t.Fatal("bedrock_mode 'x' was accepted")
	}
	rt := linkRoute(t, st)
	if _, err := db.Exec(`INSERT INTO link_route_editions (domain, java, bedrock, floodgate_key_enc) VALUES ($1, true, false, 'x')`, rt.Domain); err != nil {
		t.Fatalf("old-style link insert: %v", err)
	}
	if _, err := db.Exec(`UPDATE link_route_editions SET bedrock_mode = 'x' WHERE domain = $1`, rt.Domain); err == nil {
		t.Fatal("link bedrock_mode 'x' was accepted")
	}
}

// own -> edge -> own keeps the first media key; edge clears the target.
func TestIntegrationSetEditionOwnThenEdgeKeepsMediaKey(t *testing.T) {
	_, st := integrationDB(t)
	st.SetBedrockEncryptionKey("cluster-secret-a")
	first := bytes.Repeat([]byte{0x11}, 32)

	f := newFixture(t, st)
	domain := uniqueName("own_") + ".eu.example.test"
	get := func() (target, mode string, key []byte) {
		t.Helper()
		list, err := st.ListRouteEditions(f.server.ID)
		if err != nil || len(list) != 1 {
			t.Fatalf("list: %+v, %v", list, err)
		}
		return list[0].GeyserTarget, list[0].Mode, list[0].MediaKey
	}
	if err := st.SetRouteEditionOwn(f.server.ID, domain, true, "10.0.0.5:19132", first); err != nil {
		t.Fatal(err)
	}
	if list, _ := st.ListRouteEditions(f.server.ID); len(list) != 1 || list[0].Bedrock {
		t.Fatalf("own row must store bedrock=false: %+v", list)
	}
	if tg, m, k := get(); tg != "10.0.0.5:19132" || m != "own" || !bytes.Equal(k, first) {
		t.Fatalf("own: %q %q %x", tg, m, k)
	}
	if err := st.SetRouteEdition(f.server.ID, domain, true, true); err != nil {
		t.Fatal(err)
	}
	if tg, m, k := get(); tg != "" || m != "edge" || !bytes.Equal(k, first) {
		t.Fatalf("edge: %q %q %x", tg, m, k)
	}
	if err := st.SetRouteEditionOwn(f.server.ID, domain, true, "10.0.0.6:19132", bytes.Repeat([]byte{0x22}, 32)); err != nil {
		t.Fatal(err)
	}
	if tg, m, k := get(); tg != "10.0.0.6:19132" || m != "own" || !bytes.Equal(k, first) {
		t.Fatalf("own again: %q %q %x", tg, m, k)
	}

	// Route-only address: a new own row has no Floodgate key, and a later
	// edge write must give it one.
	rt := linkRoute(t, st)
	if err := st.SetLinkRouteEditionOwn(rt.Domain, true, "h:19132", first); err != nil {
		t.Fatal(err)
	}
	e, err := st.GetLinkRouteEdition(rt.Domain)
	if err != nil || e == nil || e.Mode != "own" || e.Bedrock || e.Key != nil || !bytes.Equal(e.MediaKey, first) {
		t.Fatalf("link own: %+v, %v", e, err)
	}
	fg := bytes.Repeat([]byte{0x33}, 16)
	if err := st.SetLinkRouteEdition(rt.Domain, true, true, fg); err != nil {
		t.Fatal(err)
	}
	e, err = st.GetLinkRouteEdition(rt.Domain)
	if err != nil || e.Mode != "edge" || e.GeyserTarget != "" || !bytes.Equal(e.Key, fg) || !bytes.Equal(e.MediaKey, first) {
		t.Fatalf("link edge: %+v, %v", e, err)
	}
	if err := st.SetLinkRouteEditionOwn(rt.Domain, true, "h2:19132", bytes.Repeat([]byte{0x44}, 32)); err != nil {
		t.Fatal(err)
	}
	e, _ = st.GetLinkRouteEdition(rt.Domain)
	if e.Mode != "own" || e.GeyserTarget != "h2:19132" || !bytes.Equal(e.MediaKey, first) || !bytes.Equal(e.Key, fg) {
		t.Fatalf("link own again: %+v", e)
	}
}
