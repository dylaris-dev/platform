package database

import (
	"errors"
	"testing"
	"time"

	"dylaris-core/models"
	"dylaris-core/store"
)

// The reaper's close lands only on a run still running with no upload Core
// completed; a run finished in between keeps its state and its archive.
func TestIntegrationFailAbandonedBackupRunIsConditional(t *testing.T) {
	_, st := integrationDB(t)
	f := newFixture(t, st)
	jobID, err := st.CreateBackupJob(&models.BackupJob{ServerID: f.server.ID, Name: uniqueName("j_"), Schedule: "manual", RetentionCount: 3, Enabled: true})
	if err != nil {
		t.Fatalf("CreateBackupJob: %v", err)
	}
	t.Cleanup(func() { st.DeleteBackupJob(jobID) })
	newRun := func(key string) int {
		id, err := st.CreateBackupRun(&models.BackupRun{JobID: jobID, Status: "running", StorageKey: key})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	stale, completed, succeeded := newRun("stale"), newRun("completed"), newRun("succeeded")
	if ok, err := st.SetBackupRunUploaded(completed, 4096); err != nil || !ok {
		t.Fatalf("SetBackupRunUploaded = %v, %v", ok, err)
	}
	if err := st.UpdateBackupRunStatus(succeeded, "success", "", 1, "succeeded", time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id         int
		want       bool
		wantStatus string
	}{{stale, true, "failed"}, {completed, false, "running"}, {succeeded, false, "success"}} {
		got, err := st.FailAbandonedBackupRun(tc.id, "abandoned", 0, time.Now())
		if err != nil || got != tc.want {
			t.Fatalf("FailAbandonedBackupRun(%d) = %v, %v; want %v", tc.id, got, err, tc.want)
		}
		run, err := st.GetBackupRun(tc.id)
		if err != nil || run.Status != tc.wantStatus {
			t.Fatalf("run %d status = %v (%v), want %s", tc.id, run, err, tc.wantStatus)
		}
	}
}

// Anonymize keeps the row and its invites, so it must take the SFTP keys and
// the pending address with it.
func TestIntegrationAnonymizeUserRemovesSFTPKeys(t *testing.T) {
	db, st := integrationDB(t)
	f := newFixture(t, st)
	if _, err := st.AddSSHKey(&models.SSHKey{UserID: f.user.ID, Name: "k", PublicKey: "ssh-ed25519 AAAA", Fingerprint: uniqueName("fp_")}, 10); err != nil {
		t.Fatalf("AddSSHKey: %v", err)
	}
	if _, err := db.Exec(`UPDATE users SET pending_email = 'new@example.com' WHERE id = $1`, f.user.ID); err != nil {
		t.Fatal(err)
	}
	// An account that is not due (it signed in, or was made an admin, after the
	// sweep listed it) keeps everything, its keys included.
	notDue := func(why string) {
		t.Helper()
		if err := st.AnonymizeUser(f.user.ID); !errors.Is(err, store.ErrUserNotDue) {
			t.Fatalf("AnonymizeUser of an account %s = %v, want ErrUserNotDue", why, err)
		}
		if err := st.DeleteUserIfDue(f.user.ID); !errors.Is(err, store.ErrUserNotDue) {
			t.Fatalf("DeleteUserIfDue of an account %s = %v, want ErrUserNotDue", why, err)
		}
		if keys, err := st.ListSSHKeysByUser(f.user.ID); err != nil || len(keys) != 1 {
			t.Fatalf("ssh keys of an account %s = %d (%v), want 1", why, len(keys), err)
		}
	}
	notDue("that is active")
	if err := st.MarkUserPendingDeletion(f.user.ID, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE users SET is_admin = TRUE WHERE id = $1`, f.user.ID); err != nil {
		t.Fatal(err)
	}
	notDue("made an admin")
	if _, err := db.Exec(`UPDATE users SET is_admin = FALSE WHERE id = $1`, f.user.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.AnonymizeUser(f.user.ID); err != nil {
		t.Fatalf("AnonymizeUser: %v", err)
	}
	keys, err := st.ListSSHKeysByUser(f.user.ID)
	if err != nil || len(keys) != 0 {
		t.Fatalf("ssh keys after anonymize = %d (%v), want none", len(keys), err)
	}
	var pending *string
	if err := db.QueryRow(`SELECT pending_email FROM users WHERE id = $1`, f.user.ID).Scan(&pending); err != nil || pending != nil {
		t.Fatalf("pending_email after anonymize = %v (%v), want NULL", pending, err)
	}
}

// The whole-grant writer and the per-kind columns EffectiveEntitlement reads
// move together, so a revoke without a kind ends both.
func TestIntegrationRevokeWholeGrantClearsBothKinds(t *testing.T) {
	_, st := integrationDB(t)
	f := newFixture(t, st)
	exp := time.Now().Add(24 * time.Hour)
	for _, kind := range []string{"byon", "route_only"} {
		if err := st.SetUserManualEntitlementKind(f.user.ID, kind, &exp, ""); err != nil {
			t.Fatal(err)
		}
	}
	b, err := st.GetUserBilling(f.user.ID)
	if err != nil || b == nil || b.ManualByonExpiresAt == nil || b.ManualRouteExpiresAt == nil {
		t.Fatalf("after the grants: %+v (%v)", b, err)
	}
	if err := st.SetUserManualEntitlement(f.user.ID, "", nil, ""); err != nil {
		t.Fatal(err)
	}
	b, err = st.GetUserBilling(f.user.ID)
	if err != nil || b == nil || b.ManualByonExpiresAt != nil || b.ManualRouteExpiresAt != nil {
		t.Fatalf("after the revoke: %+v (%v), want both expiries cleared", b, err)
	}
}

// Node-local archives are the platform's storage on a platform node and the
// customer's own disk on a node they own.
func TestIntegrationNodeLocalBackupsFollowTheNodeOwner(t *testing.T) {
	_, st := integrationDB(t)
	f := newFixture(t, st)
	sid, err := st.CreateBackupStorage(&models.BackupStorage{Name: uniqueName("nl_"), Provider: "node-local", Config: []byte(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.DeleteBackupStorage(sid) })
	jobID, err := st.CreateBackupJob(&models.BackupJob{ServerID: f.server.ID, Name: uniqueName("j_"), Schedule: "manual", RetentionCount: 3, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.DeleteBackupJob(jobID) })
	runID, err := st.CreateBackupRun(&models.BackupRun{JobID: jobID, Status: "running", StorageKey: "k", StorageID: &sid})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateBackupRunStatus(runID, "success", "", 500, "k", time.Now()); err != nil {
		t.Fatal(err)
	}
	check := func(wantOurs, wantOwn int64, wantOwned bool) {
		t.Helper()
		ours, err := st.BackupBytesByOwner(f.user.ID)
		if err != nil || ours != wantOurs {
			t.Errorf("BackupBytesByOwner = %d (%v), want %d", ours, err, wantOurs)
		}
		own, err := st.BackupBytesByOwnerOnOwnStorage(f.user.ID)
		if err != nil || own != wantOwn {
			t.Errorf("BackupBytesByOwnerOnOwnStorage = %d (%v), want %d", own, err, wantOwn)
		}
		billed, err := st.TenantBackupBytes()
		if err != nil || billed[f.user.ID] != 0 {
			t.Errorf("TenantBackupBytes = %d (%v), want 0", billed[f.user.ID], err)
		}
		refs, err := st.ListBackupRunsByOwner(f.user.ID)
		if err != nil || len(refs) != 1 || refs[0].OnOwnedNode != wantOwned {
			t.Errorf("refs = %+v (%v), want one with OnOwnedNode=%v", refs, err, wantOwned)
		}
	}
	check(500, 0, false)
	if err := st.SetNodeOwner(f.node.ID, &f.user.ID); err != nil {
		t.Fatal(err)
	}
	check(0, 500, true)
}
