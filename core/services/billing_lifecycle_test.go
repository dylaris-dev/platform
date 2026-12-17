package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"dylaris-core/models"
	"dylaris-core/store"
)

// billingFakeStore embeds store.Store (nil) so it satisfies the full interface
// at compile time; only the methods the billing lifecycle touches are
// overridden. Any other call would panic - these tests never make one.
//
// GetUserByID defaults to an error so sendDunningEmail/sendSuspendedEmail
// always short-circuit before touching the mailer - email delivery is
// best-effort side-plumbing, not the lifecycle decision logic under test here.
type overLimitStamp struct {
	userID string
	at     *time.Time
}

type billingFakeStore struct {
	allBilling      []store.UserBilling
	overLimitStamps []overLimitStamp
	overLimitErr    error

	store.Store

	holds []bool

	billing    *store.UserBilling
	billingErr error

	planID    *int
	planIDErr error
	plan      *store.Plan
	planErr   error
	def       *store.Plan

	settings map[string]string

	backupBytes int64
	backupErr   error

	user *models.User

	pastDue   []store.UserBilling
	suspended []store.UserBilling

	statusCalls []statusCall
	statusErr   error

	listServersCalls []string
	servers          map[string][]models.Server

	listBackupsCalls []string
	backupRuns       map[string][]store.BackupRunRef

	warpKeys      []store.WarpAPIKey
	warpKeysErr   error
	warpKeyOwners []string

	nodes map[int]*models.Node

	statusFrom   [][]string // the from of each SetUserBillingStatusIf, in order
	ownerNodes   []models.Node
	linksMarked  int
	linksCleared int
}

func (f *billingFakeStore) GetNodeByID(id int) (*models.Node, error) {
	if n, ok := f.nodes[id]; ok {
		return n, nil
	}
	return nil, errors.New("no such node")
}

type statusCall struct {
	userID      string
	status      string
	graceUntil  *time.Time
	suspendedAt *time.Time
}

// GetUserBilling answers f.billing when a test set it (the row as it is now),
// otherwise the listed row of that tenant, as the real store would.
func (f *billingFakeStore) GetUserBilling(id string) (*store.UserBilling, error) {
	if f.billing != nil || f.billingErr != nil {
		return f.billing, f.billingErr
	}
	for _, list := range [][]store.UserBilling{f.suspended, f.pastDue, f.allBilling} {
		for i := range list {
			if list[i].UserID == id {
				b := list[i]
				return &b, nil
			}
		}
	}
	return nil, nil
}
func (f *billingFakeStore) GetUserPlanID(string) (*int, error)    { return f.planID, f.planIDErr }
func (f *billingFakeStore) GetPlan(int) (*store.Plan, error)      { return f.plan, f.planErr }
func (f *billingFakeStore) GetDefaultPlan() (*store.Plan, error)  { return f.def, nil }
func (f *billingFakeStore) GetSetting(key string) (string, error) { return f.settings[key], nil }
func (f *billingFakeStore) BackupBytesByOwner(string) (int64, error) {
	return f.backupBytes, f.backupErr
}

func (f *billingFakeStore) ListUserBillingByStatus(status string) ([]store.UserBilling, error) {
	switch status {
	case "past_due":
		return f.pastDue, nil
	case "suspended":
		return f.suspended, nil
	}
	return nil, nil
}

// The over-limit sweep runs in the same pass. These fakes keep it inert for the
// payment tests: no rows means nothing to check, which is what those tests are
// about. The over-limit behaviour has its own tests.
func (f *billingFakeStore) ListUserBilling() ([]store.UserBilling, error) {
	return f.allBilling, nil
}

func (f *billingFakeStore) SetUserOverLimitSince(userID string, at *time.Time) error {
	f.overLimitStamps = append(f.overLimitStamps, overLimitStamp{userID, at})
	return f.overLimitErr
}

func (f *billingFakeStore) SetUserBillingStatus(userID, status string, graceUntil, suspendedAt *time.Time) error {
	_, err := f.SetUserBillingStatusIf(userID, status, graceUntil, suspendedAt, nil)
	return err
}

// SetUserBillingStatusIf records every call, and writes only when the payment
// status of f.billing (when set) is one of from - the condition the real
// statement puts in its WHERE.
func (f *billingFakeStore) SetUserBillingStatusIf(userID, status string, graceUntil, suspendedAt *time.Time, from []string) (bool, error) {
	f.statusCalls = append(f.statusCalls, statusCall{userID, status, graceUntil, suspendedAt})
	f.statusFrom = append(f.statusFrom, from)
	if f.statusErr != nil {
		return false, f.statusErr
	}
	if from != nil && f.billing != nil {
		ok := false
		for _, s := range from {
			ok = ok || f.billing.PaymentStatus() == s
		}
		if !ok {
			return false, nil
		}
	}
	return true, nil
}

func (f *billingFakeStore) PlaceAdminHold(userID string, at time.Time) error {
	f.holds = append(f.holds, true)
	f.statusCalls = append(f.statusCalls, statusCall{userID, "suspended", nil, &at})
	return f.statusErr
}

func (f *billingFakeStore) ListNodesByOwner(string) ([]models.Node, error) { return f.ownerNodes, nil }
func (f *billingFakeStore) MarkNodeLinksOff(string) (bool, error) {
	f.linksMarked++
	return true, nil
}
func (f *billingFakeStore) ClearNodeLinksOff(string) error {
	f.linksCleared++
	return nil
}

func (f *billingFakeStore) ListServersByOwner(ownerID string) ([]models.Server, error) {
	f.listServersCalls = append(f.listServersCalls, ownerID)
	return f.servers[ownerID], nil
}

func (f *billingFakeStore) ListBackupRunsByOwner(ownerID string) ([]store.BackupRunRef, error) {
	f.listBackupsCalls = append(f.listBackupsCalls, ownerID)
	return f.backupRuns[ownerID], nil
}

func (f *billingFakeStore) GetUserByID(string) (*models.User, error) {
	// Answers only where a test set one. The error is deliberate elsewhere: the
	// allowance treats a failed lookup as "not known to be an admin" and falls
	// through, so every case that does not set a user still exercises the
	// customer path.
	if f.user != nil {
		return f.user, nil
	}
	return nil, errors.New("no user: email lookups are out of scope for lifecycle decision tests")
}

func timePtr(t time.Time) *time.Time { return &t }

// --- BackupAllowanceExceeded: administrator > override > entitlement > setting ---
//
// These follow the platform limit convention: absent is the only thing that
// defers to the next scope, and 0 is a real cap of none. This table used to
// assert the opposite for a stored zero, which is how the defect survived - the
// test named the bug and then guarded it.

func TestBackupAllowanceExceeded(t *testing.T) {
	const GB = int64(1024 * 1024 * 1024)

	cases := []struct {
		name          string
		store         *billingFakeStore
		storeDisabled bool
		dest          *models.BackupStorage
		wantExceeded  bool
		wantUsed      int64
		wantQuotaGB   int64
	}{
		{
			name: "per-user override under quota",
			store: &billingFakeStore{
				billing:     &store.UserBilling{R2QuotaGB: ptr(10)},
				backupBytes: 5 * GB,
			},
			wantExceeded: false,
			wantUsed:     5 * GB,
			wantQuotaGB:  10,
		},
		{
			name: "per-user override at quota is exceeded (>=)",
			store: &billingFakeStore{
				billing:     &store.UserBilling{R2QuotaGB: ptr(10)},
				backupBytes: 10 * GB,
			},
			wantExceeded: true,
			wantUsed:     10 * GB,
			wantQuotaGB:  10,
		},
		{
			// The inversion this fixes. An admin who types 0 into the panel's
			// limit control is saying "none"; this read it as "no limit at all",
			// so the one number meaning none was the number that switched the
			// check off. Fourth instance of that shape in this codebase.
			name: "per-user override explicit 0 is a cap of NONE, not unlimited",
			store: &billingFakeStore{
				billing:     &store.UserBilling{R2QuotaGB: ptr(0)},
				backupBytes: 999 * GB,
			},
			wantExceeded: true,
			wantUsed:     999 * GB,
			wantQuotaGB:  0,
		},
		{
			// ...and a cap of none with nothing stored still blocks the first
			// byte, which is what a create gate has to answer.
			name: "a cap of none blocks the first backup",
			store: &billingFakeStore{
				billing: &store.UserBilling{R2QuotaGB: ptr(0)},
			},
			wantExceeded: true,
			wantQuotaGB:  0,
		},
		{
			// The platform setting answers the same way: it is set, so it decides.
			name: "platform setting of 0 is a cap of none",
			store: &billingFakeStore{
				billing:     &store.UserBilling{},
				settings:    map[string]string{SettingBackupDefaultUserQuota: "0"},
				backupBytes: 1 * GB,
			},
			wantExceeded: true,
			wantUsed:     1 * GB,
			wantQuotaGB:  0,
		},
		{
			// An override of 0 still wins over a permissive platform setting.
			// If it deferred, "none for this one tenant" would be unsayable.
			name: "an override of 0 beats a platform setting that allows more",
			store: &billingFakeStore{
				billing:     &store.UserBilling{R2QuotaGB: ptr(0)},
				settings:    map[string]string{SettingBackupDefaultUserQuota: "100"},
				backupBytes: 1 * GB,
			},
			wantExceeded: true,
			wantUsed:     1 * GB,
			wantQuotaGB:  0,
		},
		{
			// Plans used to sit between the override and this setting. With them
			// gone the platform setting is the only fallback left.
			name: "no override falls back to the platform setting",
			store: &billingFakeStore{
				billing:     &store.UserBilling{},
				settings:    map[string]string{SettingBackupDefaultUserQuota: "1"},
				backupBytes: 2 * GB,
			},
			wantExceeded: true,
			wantUsed:     2 * GB,
			wantQuotaGB:  1,
		},
		{
			name: "nothing set anywhere means no cap",
			store: &billingFakeStore{
				billing:     &store.UserBilling{},
				backupBytes: 999 * GB,
			},
			wantExceeded: false,
			wantQuotaGB:  0,
		},
		{
			name: "GetUserBilling error fails safe (never blocks)",
			store: &billingFakeStore{
				billingErr: errors.New("db down"),
			},
			wantExceeded: false,
			wantQuotaGB:  0,
		},
		{
			name: "BackupBytesByOwner error still reports the quota but never blocks",
			store: &billingFakeStore{
				billing:   &store.UserBilling{R2QuotaGB: ptr(10)},
				backupErr: errors.New("r2 down"),
			},
			wantExceeded: false,
			wantUsed:     0,
			wantQuotaGB:  10,
		},
		{
			// The operator is not a customer. Without this the owner of a
			// hosted install cannot back up their own servers until they have
			// sold themselves a subscription - and EffectiveEntitlement has
			// opened with exactly this check all along.
			name: "an administrator owner has no ceiling at all",
			store: &billingFakeStore{
				user:        &models.User{IsAdmin: true},
				billing:     &store.UserBilling{R2QuotaGB: ptr(1)},
				settings:    map[string]string{SettingBackupDefaultUserQuota: "1"},
				backupBytes: 900 * GB,
			},
			wantExceeded: false,
			wantUsed:     0,
			wantQuotaGB:  0,
		},
		{
			// Self-host: nothing was ever bought, so the entitlement step has
			// nothing to say and the operator's own allowance answers.
			name:          "without a store the entitlement step is skipped",
			storeDisabled: true,
			store: &billingFakeStore{
				// Two units, which WOULD resolve to 100 GB with a store.
				billing:     &store.UserBilling{MaxNodes: ptr(1), MaxLinks: ptr(1)},
				settings:    map[string]string{SettingBackupDefaultUserQuota: "5"},
				backupBytes: 6 * GB,
			},
			wantExceeded: true,
			wantUsed:     6 * GB,
			wantQuotaGB:  5,
		},
		{
			// The route-only location brings nothing here: it is a route to a
			// server the customer runs themselves, so there is nothing of
			// theirs on this platform to back up. One node, one node's
			// allowance.
			name: "with a store the same tenant is judged by their node alone",
			store: &billingFakeStore{
				billing:     &store.UserBilling{MaxNodes: ptr(1), MaxLinks: ptr(1)},
				settings:    map[string]string{SettingBackupDefaultUserQuota: "5"},
				backupBytes: 6 * GB,
			},
			wantExceeded: false,
			wantUsed:     6 * GB,
			wantQuotaGB:  50, // 50 included x ONE node; the route-only location adds none
		},
		{
			// Holding ONLY a route-only location is holding no backup-bearing
			// product at all, so the operator's allowance answers - not a
			// node's worth of storage for a product that cannot use it.
			name: "route-only alone falls through to the operator allowance",
			store: &billingFakeStore{
				billing:     &store.UserBilling{MaxLinks: ptr(1)},
				settings:    map[string]string{SettingBackupDefaultUserQuota: "5"},
				backupBytes: 6 * GB,
			},
			wantExceeded: true,
			wantUsed:     6 * GB,
			wantQuotaGB:  5,
		},
		{
			// Bytes on a bucket the tenant connected are not ours: they are not
			// counted by BackupBytesByOwner and retention never touches them,
			// so charging them against our ceiling refused a backup that cost
			// us nothing.
			name: "a storage the tenant owns is not measured against our ceiling",
			dest: &models.BackupStorage{OwnerID: strPtr("owner-1")},
			store: &billingFakeStore{
				billing:     &store.UserBilling{R2QuotaGB: ptr(1)},
				backupBytes: 900 * GB,
			},
			wantExceeded: false,
			wantUsed:     0,
			wantQuotaGB:  0,
		},
		{
			name: "a platform storage still is",
			dest: &models.BackupStorage{},
			store: &billingFakeStore{
				billing:     &store.UserBilling{R2QuotaGB: ptr(1)},
				backupBytes: 900 * GB,
			},
			wantExceeded: true,
			wantUsed:     900 * GB,
			wantQuotaGB:  1,
		},
		{
			name: "node-local on the customer's own node is their disk",
			dest: &models.BackupStorage{Provider: "node-local"},
			store: &billingFakeStore{
				billing:     &store.UserBilling{R2QuotaGB: ptr(1)},
				backupBytes: 900 * GB,
				nodes:       map[int]*models.Node{3: {ID: 3, OwnerID: strPtr("owner-1")}},
			},
		},
		{
			name: "node-local on a platform node is ours",
			dest: &models.BackupStorage{Provider: "node-local"},
			store: &billingFakeStore{
				billing:     &store.UserBilling{R2QuotaGB: ptr(1)},
				backupBytes: 900 * GB,
				nodes:       map[int]*models.Node{3: {ID: 3}},
			},
			wantExceeded: true,
			wantUsed:     900 * GB,
			wantQuotaGB:  1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exceeded, used, quotaBytes := BackupAllowanceExceeded(tc.store, "owner-1", 3, !tc.storeDisabled, tc.dest)
			if exceeded != tc.wantExceeded {
				t.Errorf("exceeded = %v, want %v", exceeded, tc.wantExceeded)
			}
			if used != tc.wantUsed {
				t.Errorf("used = %d, want %d", used, tc.wantUsed)
			}
			wantQuotaBytes := tc.wantQuotaGB * GB
			if quotaBytes != wantQuotaBytes {
				t.Errorf("quotaBytes = %d, want %d", quotaBytes, wantQuotaBytes)
			}
		})
	}
}

// --- effectiveSpec: per-user override > platform setting > built-in default ---

func TestEffectiveSpec(t *testing.T) {
	cases := []struct {
		name     string
		override string
		setting  string
		def      string
		want     string
	}{
		{"valid override wins over everything", "7d", "1m", "3d", "7d"},
		{"invalid override falls back to the platform setting", "bogus", "2w", "3d", "2w"},
		{"invalid override and invalid setting fall back to the default", "bogus", "also-bogus", "3d", "3d"},
		{"empty override and empty setting fall back to the default", "", "", "3d", "3d"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fs := &billingFakeStore{settings: map[string]string{BillingR2RetentionKey: tc.setting}}
			svc := &BillingLifecycleService{store: fs}
			if got := svc.effectiveSpec(tc.override, BillingR2RetentionKey, tc.def); got != tc.want {
				t.Errorf("effectiveSpec = %q, want %q", got, tc.want)
			}
		})
	}
}

// --- EnterPastDue: grace-window computation + state transition ---

func TestEnterPastDue(t *testing.T) {
	t.Run("uses the per-user grace override", func(t *testing.T) {
		fs := &billingFakeStore{billing: &store.UserBilling{UserID: "u1", GracePeriod: "10d"}}
		svc := &BillingLifecycleService{store: fs}
		before := time.Now()

		if err := svc.EnterPastDue("u1"); err != nil {
			t.Fatalf("EnterPastDue: %v", err)
		}
		if len(fs.statusCalls) != 1 {
			t.Fatalf("expected 1 status call, got %d", len(fs.statusCalls))
		}
		call := fs.statusCalls[0]
		if call.userID != "u1" || call.status != "past_due" {
			t.Fatalf("call = %+v, want userID=u1 status=past_due", call)
		}
		if call.suspendedAt != nil {
			t.Fatalf("suspendedAt must stay nil on EnterPastDue, got %v", call.suspendedAt)
		}
		if call.graceUntil == nil {
			t.Fatalf("graceUntil is nil")
		}
		want := before.AddDate(0, 0, 10)
		if diff := call.graceUntil.Sub(want); diff < -time.Minute || diff > time.Minute {
			t.Fatalf("graceUntil = %v, want ~%v", call.graceUntil, want)
		}
	})

	t.Run("falls back to the built-in default grace period", func(t *testing.T) {
		fs := &billingFakeStore{billing: &store.UserBilling{UserID: "u1"}}
		svc := &BillingLifecycleService{store: fs}
		before := time.Now()

		if err := svc.EnterPastDue("u1"); err != nil {
			t.Fatalf("EnterPastDue: %v", err)
		}
		call := fs.statusCalls[0]
		want := before.AddDate(0, 0, 3) // DefaultGracePeriod = "3d"
		if diff := call.graceUntil.Sub(want); diff < -time.Minute || diff > time.Minute {
			t.Fatalf("graceUntil = %v, want ~%v", call.graceUntil, want)
		}
	})

	t.Run("a store read error propagates and nothing is written", func(t *testing.T) {
		fs := &billingFakeStore{billingErr: errors.New("db down")}
		svc := &BillingLifecycleService{store: fs}

		if err := svc.EnterPastDue("u1"); err == nil {
			t.Fatalf("expected an error")
		}
		if len(fs.statusCalls) != 0 {
			t.Fatalf("expected no status call on error, got %d", len(fs.statusCalls))
		}
	})
}

// Stripe retries a failed payment several times, and each retry arrives as
// another past_due. Resetting the window on each one meant a customer who never
// paid was never suspended.
func TestEnterPastDueKeepsTheDeadlineAlreadyGiven(t *testing.T) {
	given := time.Now().Add(time.Hour)
	fs := &billingFakeStore{billing: &store.UserBilling{UserID: "u1", Status: "past_due", GraceUntil: &given}}
	svc := &BillingLifecycleService{store: fs}
	if err := svc.EnterPastDue("u1"); err != nil {
		t.Fatalf("EnterPastDue: %v", err)
	}
	if len(fs.statusCalls) != 0 {
		t.Fatalf("a repeated past_due rewrote the billing row: %+v", fs.statusCalls)
	}
}

// The store re-sends its state after any hiccup. A fresh suspended_at on each
// push would move the hard cutoff back every time.
func TestSuspendKeepsTheFirstSuspension(t *testing.T) {
	first := time.Now().Add(-time.Hour)
	fs := &billingFakeStore{billing: &store.UserBilling{UserID: "u1", Status: "suspended", SuspendedAt: &first}}
	svc := &BillingLifecycleService{store: fs}
	if err := svc.Suspend(context.Background(), "u1"); err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	if len(fs.statusCalls) != 0 {
		t.Fatalf("a repeated suspend rewrote suspended_at: %+v", fs.statusCalls)
	}
}

// --- Suspend / SuspendNow / Reactivate: state transitions ---

func TestSuspend(t *testing.T) {
	fs := &billingFakeStore{}
	svc := &BillingLifecycleService{store: fs}
	before := time.Now()

	if err := svc.Suspend(context.Background(), "u1"); err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	if len(fs.statusCalls) != 1 {
		t.Fatalf("expected 1 status call, got %d", len(fs.statusCalls))
	}
	call := fs.statusCalls[0]
	if call.status != "suspended" || call.graceUntil != nil {
		t.Fatalf("call = %+v, want status=suspended graceUntil=nil", call)
	}
	if call.suspendedAt == nil || call.suspendedAt.Before(before) {
		t.Fatalf("suspendedAt = %v, want >= %v", call.suspendedAt, before)
	}
}

// TestSuspendNow_SoloMode_SkipsLinkRevocation: with no gateway/provisioner/redis
// wired (solo/hoster mode), SuspendNow must still stop the tenant's servers
// synchronously but must not attempt link revocation. If the nil-guard were
// missing this would panic on the nil GatewayProvider/redis.Client.
func TestSuspendNow_SoloMode_SkipsLinkRevocation(t *testing.T) {
	fs := &billingFakeStore{servers: map[string][]models.Server{}}
	svc := &BillingLifecycleService{store: fs}

	if err := svc.SuspendNow(context.Background(), "u1"); err != nil {
		t.Fatalf("SuspendNow: %v", err)
	}
	if len(fs.statusCalls) != 1 || fs.statusCalls[0].status != "suspended" {
		t.Fatalf("status calls = %+v", fs.statusCalls)
	}
	// An operator's suspension is held, so the store cannot lift it.
	if len(fs.holds) != 1 || !fs.holds[0] {
		t.Fatalf("holds = %v, want one set", fs.holds)
	}
	if len(fs.listServersCalls) != 1 || fs.listServersCalls[0] != "u1" {
		t.Fatalf("expected stopTenantServers to query servers for u1, got %v", fs.listServersCalls)
	}
}

func TestReactivate(t *testing.T) {
	fs := &billingFakeStore{}
	svc := &BillingLifecycleService{store: fs}

	if err := svc.Reactivate("u1"); err != nil {
		t.Fatalf("Reactivate: %v", err)
	}
	if len(fs.statusCalls) != 1 {
		t.Fatalf("expected 1 status call, got %d", len(fs.statusCalls))
	}
	call := fs.statusCalls[0]
	if call.status != "active" || call.graceUntil != nil || call.suspendedAt != nil {
		t.Fatalf("call = %+v, want status=active graceUntil=nil suspendedAt=nil", call)
	}
}

// --- enforceSuspensions: hard-cutoff boundary at suspended_at + suspendGrace ---
//
// This exercises the real time.Now() read inside enforceSuspensions (there is
// no injected clock). The boundary timestamps below are offset by minutes/hours
// from "now" captured at table-construction time, so the test stays
// deterministic: normal test execution never takes long enough to cross a
// minute-wide margin. "Enforced" is observed indirectly via
// stopTenantServers's ListServersByOwner call, since that is the first store
// read on the cutoff path.
func TestEnforceSuspensions_GraceBoundary(t *testing.T) {
	const grace = time.Hour
	cases := []struct {
		name         string
		suspendedAt  *time.Time
		wantEnforced bool
	}{
		{"nil suspended_at is never enforced", nil, false},
		{"well within grace", timePtr(time.Now().Add(-10 * time.Minute)), false},
		{"just before the deadline", timePtr(time.Now().Add(-grace + time.Minute)), false},
		{"just after the deadline", timePtr(time.Now().Add(-grace - time.Minute)), true},
		{"well past the deadline", timePtr(time.Now().Add(-24 * time.Hour)), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fs := &billingFakeStore{
				suspended: []store.UserBilling{{UserID: "u1", Status: "suspended", SuspendedAt: tc.suspendedAt}},
			}
			svc := &BillingLifecycleService{store: fs, suspendGrace: grace}

			svc.enforceSuspensions(context.Background())

			// At least one: the tunnel check reads the servers again.
			enforced := len(fs.listServersCalls) >= 1
			if enforced != tc.wantEnforced {
				t.Errorf("enforced = %v, want %v (listServersCalls=%v)", enforced, tc.wantEnforced, fs.listServersCalls)
			}
		})
	}
}

// --- cleanupExpiredR2: retention boundary measured from suspended_at ---
//
// Same real-clock-boundary technique as TestEnforceSuspensions_GraceBoundary.
// Uses a 1-day per-tenant override so the boundary math stays simple (the
// built-in default is 3 months).
func TestCleanupExpiredR2_RetentionBoundary(t *testing.T) {
	cases := []struct {
		name        string
		suspendedAt *time.Time
		wantCleaned bool
	}{
		{"nil suspended_at is never cleaned", nil, false},
		{"well within the 1d retention", timePtr(time.Now().Add(-1 * time.Hour)), false},
		{"just before the 1d deadline", timePtr(time.Now().Add(-24*time.Hour + time.Minute)), false},
		{"just after the 1d deadline", timePtr(time.Now().Add(-24*time.Hour - time.Minute)), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fs := &billingFakeStore{
				suspended: []store.UserBilling{{UserID: "u1", Status: "suspended", SuspendedAt: tc.suspendedAt, R2Retention: "1d"}},
			}
			svc := &BillingLifecycleService{store: fs}

			svc.cleanupExpiredR2(context.Background())

			cleaned := len(fs.listBackupsCalls) == 1
			if cleaned != tc.wantCleaned {
				t.Errorf("cleaned = %v, want %v (listBackupsCalls=%v)", cleaned, tc.wantCleaned, fs.listBackupsCalls)
			}
		})
	}
}

// --- runOnce: past_due -> suspended promotion at the grace deadline ---

func TestRunOnce_PastDueGraceBoundary(t *testing.T) {
	cases := []struct {
		name          string
		graceUntil    *time.Time
		wantSuspended bool
	}{
		{"nil grace_until is never promoted", nil, false},
		{"grace not yet elapsed", timePtr(time.Now().Add(time.Hour)), false},
		{"grace just elapsed", timePtr(time.Now().Add(-time.Minute)), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fs := &billingFakeStore{
				pastDue: []store.UserBilling{{UserID: "u1", GraceUntil: tc.graceUntil}},
			}
			svc := &BillingLifecycleService{store: fs}

			svc.runOnce(context.Background())

			gotSuspended := false
			for _, c := range fs.statusCalls {
				if c.userID == "u1" && c.status == "suspended" {
					gotSuspended = true
				}
			}
			if gotSuspended != tc.wantSuspended {
				t.Errorf("suspended = %v, want %v (statusCalls=%+v)", gotSuspended, tc.wantSuspended, fs.statusCalls)
			}
		})
	}
}

// --- warp tunnel teardown at the hard cutoff ---

type fakeWarpDisconnector struct {
	calls   []int
	removed int
}

func (f *fakeWarpDisconnector) DisconnectKeyPeers(_ context.Context, keyID int) int {
	f.calls = append(f.calls, keyID)
	return f.removed
}

func (f *billingFakeStore) ListWarpAPIKeysByOwner(owner string) ([]store.WarpAPIKey, error) {
	f.warpKeyOwners = append(f.warpKeyOwners, owner)
	return f.warpKeys, f.warpKeysErr
}

// The fake keeps no revoked state, so both listings answer the same keys.
func (f *billingFakeStore) ListAllWarpAPIKeysByOwner(owner string) ([]store.WarpAPIKey, error) {
	return f.ListWarpAPIKeysByOwner(owner)
}

// Taking away what the tunnel carries is not the same as taking away the
// tunnel: before this, a hard-suspended tenant kept a working overlay peer
// indefinitely, because nothing on the enforcement path touched warp.
func TestEnforceSuspensions_DropsWarpPeersPastGrace(t *testing.T) {
	const grace = time.Hour
	cases := []struct {
		name        string
		suspendedAt *time.Time
		wantKeys    []int
	}{
		{"within the grace the tunnel stays up", timePtr(time.Now().Add(-10 * time.Minute)), nil},
		{"past the grace every key of the tenant is disconnected", timePtr(time.Now().Add(-grace - time.Minute)), []int{7, 9}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fs := &billingFakeStore{
				suspended: []store.UserBilling{{UserID: "u1", Status: "suspended", SuspendedAt: tc.suspendedAt}},
				warpKeys:  []store.WarpAPIKey{{ID: 7}, {ID: 9}},
			}
			warp := &fakeWarpDisconnector{removed: 1}
			svc := &BillingLifecycleService{store: fs, suspendGrace: grace, warpPeers: warp}

			svc.enforceSuspensions(context.Background())

			if len(warp.calls) != len(tc.wantKeys) {
				t.Fatalf("disconnected keys %v, want %v", warp.calls, tc.wantKeys)
			}
			for i, want := range tc.wantKeys {
				if warp.calls[i] != want {
					t.Errorf("call %d = key %d, want %d", i, warp.calls[i], want)
				}
			}
		})
	}
}

// A deployment with no overlay has no tunnel to drop, and must not panic trying.
func TestEnforceSuspensions_WithoutWarpWiring(t *testing.T) {
	fs := &billingFakeStore{
		suspended: []store.UserBilling{{UserID: "u1", Status: "suspended", SuspendedAt: timePtr(time.Now().Add(-24 * time.Hour))}},
		warpKeys:  []store.WarpAPIKey{{ID: 1}},
	}
	svc := &BillingLifecycleService{store: fs, suspendGrace: time.Hour}

	svc.enforceSuspensions(context.Background())

	if len(fs.warpKeyOwners) != 0 {
		t.Errorf("looked up warp keys with no disconnector wired: %v", fs.warpKeyOwners)
	}
}

// The pass runs hourly and a cut-off tenant stays cut off, so it re-runs against
// the same tenant forever. It has to stay a no-op rather than log or act again.
func TestEnforceSuspensions_WarpTeardownIsIdempotent(t *testing.T) {
	fs := &billingFakeStore{
		suspended: []store.UserBilling{{UserID: "u1", Status: "suspended", SuspendedAt: timePtr(time.Now().Add(-24 * time.Hour))}},
		warpKeys:  []store.WarpAPIKey{{ID: 3}},
	}
	warp := &fakeWarpDisconnector{removed: 0} // already disconnected: nothing left to remove
	svc := &BillingLifecycleService{store: fs, suspendGrace: time.Hour, warpPeers: warp}

	svc.enforceSuspensions(context.Background())
	svc.enforceSuspensions(context.Background())

	if len(warp.calls) != 2 {
		t.Fatalf("expected one call per pass, got %v", warp.calls)
	}
}

// A comped tenant was the one tenant with unlimited backup storage.
//
// The included allowance is perUnit * units, and units counted PURCHASES only -
// so a grant produced zero, entitledR2QuotaGB answered "nothing to say", and
// r2QuotaGB fell through to the flat platform setting, which is unset by default
// and means no cap. The account an administrator comped, the one nobody is
// billing, was the only one that could store without limit.
//
// A live grant is now worth one unit of its kind, which is the same thing
// grantedCap already says about the node count, so the default allowance is
// exactly what one BYON purchase includes. An administrator who wants a
// different number sets the per-user override, which r2QuotaGB reads first.
func TestALiveGrantBringsTheSameBackupAllowanceAsOneUnit(t *testing.T) {
	future := time.Now().Add(24 * time.Hour)
	past := time.Now().Add(-24 * time.Hour)
	perUnit := int64(50)
	st := &billingFakeStore{settings: map[string]string{
		BillingR2IncludedKey: "50",
		// The flat platform quota is deliberately UNSET, which is the state that
		// made this unlimited. Setting it here would hide the defect.
	}}

	cases := []struct {
		name string
		b    *store.UserBilling
		want *int64
		why  string
	}{
		{
			name: "a live BYON grant",
			b:    &store.UserBilling{ManualByonExpiresAt: &future},
			want: &perUnit,
			why:  "a comped tenant with no cap can store as much as they like on our storage",
		},
		{
			name: "an expired grant",
			b:    &store.UserBilling{ManualByonExpiresAt: &past},
			want: nil,
			why:  "an allowance must lapse with the grant that brought it, on its own",
		},
		{
			name: "no entitlement at all",
			b:    &store.UserBilling{},
			want: nil,
			why:  "an account holding nothing falls through to the platform setting, which is what keeps self-host working",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := entitledR2QuotaGB(st, c.b)
			switch {
			case c.want == nil && got != nil:
				t.Errorf("got a quota of %d, expected none: %s", *got, c.why)
			case c.want != nil && got == nil:
				t.Errorf("got no quota, expected %d: %s", *c.want, c.why)
			case c.want != nil && got != nil && *got != *c.want:
				t.Errorf("got %d, want %d: %s", *got, *c.want, c.why)
			}
		})
	}
}

// A purchase still wins over a grant, so a paying tenant's allowance is not
// quietly inflated by a grant an administrator left running underneath it.
func TestAPurchaseWinsOverAGrantForTheBackupAllowance(t *testing.T) {
	future := time.Now().Add(24 * time.Hour)
	three := int64(3)
	st := &billingFakeStore{settings: map[string]string{BillingR2IncludedKey: "50"}}

	b := &store.UserBilling{MaxNodes: &three, ManualByonExpiresAt: &future}
	if got := R2IncludedGB(st, b); got != 150 {
		t.Errorf("R2IncludedGB = %d, want 150 (three purchased units, the grant adding nothing on top)", got)
	}
}

type revokingFakeStore struct {
	*billingFakeStore
	revoked []string
}

func (f *revokingFakeStore) RevokeWarpAPIKeyByNodeID(nodeID string) error {
	f.revoked = append(f.revoked, nodeID)
	return nil
}

// The admin's hard kill takes a BYON tunnel down at once, the way it already
// did a route-only kit. Dropping the peers alone was not enough: the graced
// enrol gate was still open, so warp re-enrolled within minutes and the
// tunnel stayed for the whole grace window.
func TestSuspendNow_RevokesNodeKeysAndDropsTheirPeers(t *testing.T) {
	fs := &revokingFakeStore{billingFakeStore: &billingFakeStore{
		servers:  map[string][]models.Server{},
		warpKeys: []store.WarpAPIKey{{ID: 4, NodeID: "node-a"}, {ID: 5, NodeID: "link-b"}},
	}}
	warp := &syncWarpDisconnector{dropped: make(chan int, 4)}
	svc := &BillingLifecycleService{store: fs, warpPeers: warp}
	old := forceSuspendStopDrain
	forceSuspendStopDrain = 0
	t.Cleanup(func() { forceSuspendStopDrain = old })

	if err := svc.SuspendNow(context.Background(), "u1"); err != nil {
		t.Fatalf("SuspendNow: %v", err)
	}
	if len(fs.revoked) != 1 || fs.revoked[0] != "node-a" {
		t.Errorf("revoked %v, want only the node key", fs.revoked)
	}
	select {
	case id := <-warp.dropped:
		if id != 4 {
			t.Errorf("peers dropped for key %d, want 4", id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the revoked node key's peers were never dropped")
	}
}

type syncWarpDisconnector struct{ dropped chan int }

func (d *syncWarpDisconnector) DisconnectKeyPeers(_ context.Context, keyID int) int {
	d.dropped <- keyID
	return 1
}

// The payment cutoff queues the stop and then keeps the overlay while a server
// on the tenant's own machine still runs: the node reads its commands through
// that tunnel. Dropping both in one pass left the containers running on the
// customer's hardware and the panel on "stopping" forever. Bounded, so a node
// that never reports cannot keep its tunnel.
func TestEnforceSuspensions_KeepsTheOverlayUntilTheStopLands(t *testing.T) {
	const grace = time.Hour
	owner := "u1"
	cases := []struct {
		name        string
		suspendedAt time.Time
		status      string
		wantDropped bool
	}{
		{"a server on their machine is still stopping", time.Now().Add(-grace - time.Minute), "stopping", false},
		{"their servers report stopped", time.Now().Add(-grace - time.Minute), "stopped", true},
		{"past the drain window whatever it reports", time.Now().Add(-grace - maxStopDrain - time.Minute), "stopping", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			at := tc.suspendedAt
			fs := &billingFakeStore{
				suspended: []store.UserBilling{{UserID: owner, Status: "suspended", SuspendedAt: &at}},
				warpKeys:  []store.WarpAPIKey{{ID: 7}},
				servers:   map[string][]models.Server{owner: {{ID: 1, NodeID: 3, Status: tc.status}}},
				nodes:     map[int]*models.Node{3: {ID: 3, OwnerID: &owner}},
			}
			warp := &fakeWarpDisconnector{}
			svc := &BillingLifecycleService{store: fs, suspendGrace: grace, warpPeers: warp}

			svc.enforceSuspensions(context.Background())

			if dropped := len(warp.calls) > 0; dropped != tc.wantDropped {
				t.Errorf("overlay dropped = %v, want %v", dropped, tc.wantDropped)
			}
		})
	}
}

func (f *billingFakeStore) SetUserBillingAdminHold(_ string, hold bool) error {
	f.holds = append(f.holds, hold)
	return nil
}

// The hourly sweeps act on the row as it is when they act, not on the list
// read at the start of the pass: a payment landing meanwhile (Reactivate,
// possibly on another replica) must not still stop servers or delete backups.
func TestSuspensionSweepsRereadBeforeActing(t *testing.T) {
	old := timePtr(time.Now().Add(-30 * 24 * time.Hour))
	listed := store.UserBilling{UserID: "u1", Status: "suspended", SuspendedAt: old, R2Retention: "1d"}
	for _, c := range []struct {
		name    string
		now     *store.UserBilling
		nowErr  error
		wantAct bool
	}{
		{"still suspended", &listed, nil, true},
		{"paid meanwhile", &store.UserBilling{UserID: "u1", Status: "active"}, nil, false},
		{"re-read failed", nil, errors.New("db down"), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			fs := &billingFakeStore{suspended: []store.UserBilling{listed}, billing: c.now, billingErr: c.nowErr}
			svc := &BillingLifecycleService{store: fs, suspendGrace: time.Hour}
			svc.enforceSuspensions(context.Background())
			if got := len(fs.listServersCalls) > 0; got != c.wantAct {
				t.Errorf("cutoff acted = %v, want %v", got, c.wantAct)
			}
			svc.cleanupExpiredR2(context.Background())
			if got := len(fs.listBackupsCalls) > 0; got != c.wantAct {
				t.Errorf("retention acted = %v, want %v", got, c.wantAct)
			}
		})
	}
}
