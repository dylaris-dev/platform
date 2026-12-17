package services

import (
	"context"
	nodegrpc "dylaris-core/grpc"
	"dylaris-core/mailer"
	"dylaris-core/models"
	"dylaris-core/pkg/leader"
	backupstorage "dylaris-core/storage/backup"
	"dylaris-core/store"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	beamauth "dylaris-pkg/beam/auth"
)

// Settings keys + built-in defaults for the BYON non-payment lifecycle. All are
// payment-provider-agnostic: status is set by the admin endpoint today (or a
// webhook later) and this worker progresses it.
const (
	BillingGracePeriodKey   = "billing.grace_period"
	BillingR2RetentionKey   = "billing.r2_retention"
	BillingNodeRetentionKey = "billing.node_retention"
	BillingPaymentURLKey    = "billing.payment_url"

	// BillingR2IncludedKey is the backup storage one purchased UNIT brings, in
	// GB. Multiplied by what the tenant holds, the same way every other
	// allowance on this platform is - a customer with three BYON units gets
	// three times the addresses and three times the traffic, and backup storage
	// had no reason to be the one thing that did not scale with the purchase.
	BillingR2IncludedKey = "billing.r2_included_gb"
	// BillingR2BookableKey is how much MORE a tenant may take on top, once they
	// have agreed to be charged for it. Zero means the included amount is the
	// end of it, whatever they agree to.
	BillingR2BookableKey = "billing.r2_bookable_gb"

	DefaultR2IncludedGB = 50
	DefaultR2BookableGB = 500

	DefaultGracePeriod = "3d"
	// DefaultR2Retention is how long a SUSPENDED tenant's backups stay on our
	// storage before they are deleted. One week, deliberately short: the window
	// exists so somebody who fixes their payment finds their data intact, not so
	// we store it indefinitely for free. Their servers and backups stay readable
	// throughout - suspension stops servers, it does not gate the backup routes.
	//
	// Backups on a storage the TENANT connected are never touched by this at any
	// deadline; see deleteTenantBackups.
	DefaultR2Retention   = "1w"
	DefaultNodeRetention = "2w"
)

// R2IncludedGB is the backup storage a tenant's entitlement brings, before
// anything they have agreed to be charged for. Zero when they hold no NODE -
// route-only brings none, see backupUnits.
//
// "Entitlement", not "purchase": a live administrator grant is worth one unit of
// its kind, so a comped tenant gets the same allowance a single BYON purchase
// includes rather than none.
func R2IncludedGB(st settingReader, b *store.UserBilling) int64 {
	return settingInt(st, BillingR2IncludedKey, DefaultR2IncludedGB) * backupUnits(b, time.Now())
}

// R2BookableGB is how much a tenant MAY take beyond the included amount once
// metered backup billing is on. Also per unit: the cap on what they can spend
// scales with what they hold, like the allowance it sits on top of.
func R2BookableGB(st settingReader, b *store.UserBilling) int64 {
	return R2BookablePerUnit(st) * backupUnits(b, time.Now())
}

// R2BookablePerUnit is the stored setting on its own, before any tenant's units
// are applied. The operator screen edits this number, and the notification that
// goes out when it changes is written against it.
func R2BookablePerUnit(st settingReader) int64 {
	return settingInt(st, BillingR2BookableKey, DefaultR2BookableGB)
}

// entitledR2QuotaGB is the hard stop for a tenant who holds a node, bought or
// granted: their included allowance, plus the bookable extra ONLY if they agreed
// to pay for it.
//
// nil when they hold no node, so an account with no backup-bearing product -
// including a route-only-only customer - falls through to the operator's
// allowance rather than being handed a quota of zero, which would stop backups
// on every self-hosted install the moment this shipped. That fallthrough is why
// a grant has to count as a unit: a comped tenant took this path and landed on
// the platform setting, which is unset by default and means no cap.
func entitledR2QuotaGB(st settingReader, b *store.UserBilling) *int64 {
	if backupUnits(b, time.Now()) == 0 {
		return nil
	}
	total := R2IncludedGB(st, b)
	if b != nil && b.BackupBillingEnabled {
		total += R2BookableGB(st, b)
	}
	return &total
}

// backupUnits counts the products a tenant holds RIGHT NOW that BRING BACKUP
// STORAGE, whether they bought them or an administrator granted them. nil and 0
// both mean none: the store clears the override rather than writing 0, so a
// stored zero is not a quantity it ever meant.
//
// Nodes only. A route-only location is a route: we carry traffic to a server the
// customer runs themselves, and the one door that entitlement opens is minting a
// link kit (handlers/warp.go). There is no server of theirs on this platform and
// therefore nothing of theirs to back up, so counting it handed out storage for
// a product that cannot use it - a customer holding one node and one route-only
// location was given twice a node's allowance.
//
// This is the one place the two kinds differ, and deliberately so. Traffic
// allowances stay per unit of EITHER kind, because a route-only location really
// does carry traffic; see TrafficLimitsTab, which says exactly that.
//
// It counts a live grant because this number is what the per-unit allowance is
// multiplied by, and a grant that conveys access but no allowance produces the
// wrong answer at both ends. It used to count purchases only, so a granted
// tenant had ZERO units: their included backup storage worked out to nothing,
// the entitlement step returned "no answer", and the resolution fell through to
// the platform allowance - which is unset by default and means NO CAP. The
// tenant an administrator comped was the one tenant with unlimited backup
// storage.
//
// Built on grantedCap so the "a purchase wins over a grant" rule stays in one
// place: a grant is worth one machine of its kind, and only while it is live, so
// the allowance lapses on its own with nothing to clean up. An administrator who
// wants a different number sets the per-user override (b.R2QuotaGB), which
// BackupAllowanceGB reads first.
func backupUnits(b *store.UserBilling, now time.Time) int64 {
	if b == nil {
		return 0
	}
	if c := grantedCap(b.MaxNodes, b.ManualByonExpiresAt, now); c != nil && *c > 0 {
		return *c
	}
	return 0
}

// settingReader is the whole store surface the backup allowances need. Narrow
// rather than store.Store so BackupAllowanceGB can hand its own narrow
// interface straight through - every real caller still passes the full store.
type settingReader interface {
	GetSetting(key string) (string, error)
}

func settingInt(st settingReader, key string, fallback int64) int64 {
	if v, _ := st.GetSetting(key); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
			return n
		}
	}
	return fallback
}

// backupQuotaStore is the allowance surface plus the one usage figure.
type backupQuotaStore interface {
	backupAllowanceStore
	BackupBytesByOwner(ownerID string) (int64, error)
	GetNodeByID(id int) (*models.Node, error)
}

// BackupAllowanceExceeded reports whether a server owner may store one more
// byte of backup on OUR storage. It is a CREATE gate, so it answers at-or-over:
// sitting exactly on the allowance means the next backup does not fit.
//
// ownerID is the SERVER's owner, never the caller - see BackupAllowanceGB.
//
// quotaBytes is 0 when there is no cap, and both callers only read the numbers
// on the exceeded path, so that overload never reaches a message.
//
// `dest` is the storage the run has already resolved, and it takes the
// parameter rather than leaving the check to its callers on purpose: a run
// headed for a storage the TENANT connected must not meet our ceiling at all.
// Those bytes are already excluded from BackupBytesByOwner (bst.owner_id IS
// NULL) and deleteTenantBackups already refuses to touch them at any retention
// deadline, so the gate was the single place that did not take the distinction
// - a customer with their own bucket, once at our ceiling, could never back up
// again although they were no longer using our storage. Folding it in here
// leaves no version of this question a caller can ask without it.
//
// nodeID is the node the server sits on: a node-local archive on a node a
// tenant owns lies on their own disk and is not measured either.
func BackupAllowanceExceeded(st backupQuotaStore, ownerID string, nodeID int, storeEnabled bool, dest *models.BackupStorage) (exceeded bool, usedBytes, quotaBytes int64) {
	if dest != nil && dest.OwnerID != nil {
		return false, 0, 0
	}
	if dest != nil && dest.Provider == "node-local" {
		// Open on a failed read, as for the usage below.
		if n, err := st.GetNodeByID(nodeID); err != nil || (n != nil && n.OwnerID != nil) {
			return false, 0, 0
		}
	}
	quota := BackupAllowanceGB(st, ownerID, storeEnabled)
	if quota == nil {
		return false, 0, 0
	}
	quotaBytes = *quota * 1024 * 1024 * 1024
	used, err := st.BackupBytesByOwner(ownerID)
	if err != nil {
		return false, 0, quotaBytes
	}
	return used >= quotaBytes, used, quotaBytes
}

// BillingLifecycleService runs the non-payment lifecycle: past_due (grace, all
// running) -> suspended (services stopped, read access kept) -> retention cleanup
// (next chunk removes node connection + R2 backups after their windows). It NEVER
// deletes a user or their DB rows. Leader-gated so only one Core acts.
type BillingLifecycleService struct {
	store         store.Store
	queue         *QueueService
	registry      *nodegrpc.Registry // for backupstorage.Deps (node-local deletes)
	frontendURL   string
	leader        leader.Election
	gatewayRemote func() (remote, known bool)
	interval      time.Duration
	// storeEnabled mirrors config.StoreEnabled and reaches the over-limit sweep,
	// which has to tell "no billing plane exists" from "this tenant holds no
	// entitlement". Zero value false means self-host, where the sweep grants
	// everything - the safe direction if this is ever left unwired.
	storeEnabled bool

	// Route-only link teardown/restore deps (SetLinkACL). Nil in solo/hoster
	// mode, where there are no link kits.
	gateway GatewayProvider
	redis   *redis.Client

	// warpPeers drops a tenant's warp tunnels at the hard cutoff. Wired after the
	// warp service exists (SetWarpPeers); nil where there is no overlay, in which
	// case there is no tunnel to drop either.
	warpPeers WarpPeerDisconnector

	// suspendGrace defers the hard cutoff until suspended_at + suspendGrace has
	// elapsed (see enforceSuspensions). Threaded from cfg.SuspendGrace at
	// construction, like frontendURL.
	suspendGrace time.Duration

	// templateFiles deletes one template's files on our storage, for retention.
	// Wired from handlers (SetTemplateRetention), which knows where they live;
	// nil leaves templates alone.
	templateFiles func(ctx context.Context, t *models.Template) error
}

// WarpPeerDisconnector is the narrow slice of WarpService its users need: remove
// every WireGuard peer enrolled under one key, at every leader of its region,
// and delete the rows.
//
// Exported because the API layer holds one too (AppState.WarpPeers, for the
// account delete), and an unexported type there would mean no test could inject
// a stand-in - which is exactly how a wiring line goes missing unnoticed.
type WarpPeerDisconnector interface {
	DisconnectKeyPeers(ctx context.Context, keyID int) int
}

func NewBillingLifecycleService(s store.Store, q *QueueService, registry *nodegrpc.Registry, frontendURL string, suspendGrace time.Duration, storeEnabled bool) *BillingLifecycleService {
	return &BillingLifecycleService{store: s, queue: q, registry: registry, frontendURL: frontendURL, interval: time.Hour, suspendGrace: suspendGrace, storeEnabled: storeEnabled}
}

func (s *BillingLifecycleService) SetLeader(l leader.Election) { s.leader = l }

// SetGatewayRemote wires the gateway provider mode: unless it is known and
// local, the gateway work idles (there is no local gateway state to read).
func (s *BillingLifecycleService) SetGatewayRemote(fn func() (remote, known bool)) {
	s.gatewayRemote = fn
}

// SetTemplateRetention wires the template file delete retention needs.
func (s *BillingLifecycleService) SetTemplateRetention(drop func(ctx context.Context, t *models.Template) error) {
	s.templateFiles = drop
}

// SetWarpPeers wires the tunnel teardown used at the hard cutoff. Called once at
// startup after the warp service exists. Without it, enforcement still stops
// servers and drops link credentials - it just leaves the tunnel up.
func (s *BillingLifecycleService) SetWarpPeers(w WarpPeerDisconnector) { s.warpPeers = w }

// SetLinkACL wires the route-only link teardown/restore hooks. Called once at
// startup after the gateway exists. When either dependency is nil (solo/hoster
// mode) Suspend/Reactivate skip the link steps. The name is older than the
// route-only link losing its Redis login; it wires the tunnel keys now.
func (s *BillingLifecycleService) SetLinkACL(gw GatewayProvider, rdb *redis.Client) {
	s.gateway = gw
	s.redis = rdb
}

func (s *BillingLifecycleService) Start(ctx context.Context) {
	log.Println("Billing lifecycle service started")
	ticker := time.NewTicker(s.interval)
	go func() {
		defer ticker.Stop()
		// One pass immediately, then on the ticker. Without it a restart bought
		// every tenant up to a full interval of unenforced time - a grace window
		// that elapsed while Core was down was not acted on until an hour after it
		// came back. Every action here is already time-gated, so an early pass can
		// only do what was due anyway. Matches the ticket retention service.
		for {
			if s.leader == nil || s.leader.IsLeader() {
				s.runOnce(ctx)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

// runOnce progresses past_due tenants whose grace window has elapsed into
// suspended. Retention cleanup of suspended tenants is a separate pass added in
// the next chunk.
func (s *BillingLifecycleService) runOnce(ctx context.Context) {
	pastDue, err := s.store.ListUserBillingByStatus("past_due")
	if err != nil {
		log.Printf("billing lifecycle: list past_due: %v", err)
		return
	}
	now := time.Now()
	for _, b := range pastDue {
		if b.GraceUntil == nil || now.Before(*b.GraceUntil) {
			continue
		}
		// Only while still past_due: a payment landing after the list was read
		// moved them to active, and suspending them anyway cut off a customer
		// who had just paid - with nothing from the store to undo it.
		if err := s.suspend(b.UserID, []string{"past_due"}); err != nil {
			log.Printf("billing lifecycle: suspend %s: %v", b.UserID, err)
		}
	}

	// Deferred hard cutoff: enforce suspensions whose grace has elapsed. Separate
	// from the past_due->suspended promotion above so a tenant suspended this pass
	// still gets the full grace before anything is cut.
	s.enforceSuspensions(ctx)

	// Over-limit is a SEPARATE clock from non-payment: a tenant who downgraded is
	// paying perfectly well and still holding more than they bought. Runs after
	// the payment path so an already-suspended tenant is skipped rather than
	// warned about services that are not running.
	s.enforceEntitlementLimits(ctx)
	// After the over-limit pass: that pass is what clears overlimit_since, and
	// a tenant it just cleared must not wait another hour for their links.
	s.restoreNodeLinks(ctx)

	s.cleanupExpiredR2(ctx)
	// NOTE: node-connection retention teardown (drop the warp tunnel + revoke the
	// tenant's warp peers/keys after node_retention) is handled in the Warp
	// multi-hub track, which adds the tenant-scoped warp queries + remove_peer
	// command needed to disconnect a LIVE tunnel. Deleting enroll tokens alone
	// would not drop an active tunnel, so it is intentionally not done here.
}

// enforceSuspensions applies the hard cutoff to tenants whose suspension has
// persisted past the grace window (suspended_at + suspendGrace <= now): it stops
// their running servers and drops their route-only link ACLs. Suspend() only
// records the suspended state; the cutoff lands here so a transient billing fault
// cannot instantly kick a paying customer. Idempotent - stopping an already
// stopped server and DELUSER/DEL on absent keys are no-ops - so re-running every
// hour is harmless and needs no "enforced" flag. Leader-gated via runOnce.
func (s *BillingLifecycleService) enforceSuspensions(ctx context.Context) {
	suspended, err := s.store.ListUserBillingByStatus("suspended")
	if err != nil {
		log.Printf("billing lifecycle: list suspended for enforcement: %v", err)
		return
	}
	now := time.Now()
	for _, b := range suspended {
		// An operator's hold has no grace: SuspendNow cut the tenant off at
		// once, and anything that came back up afterwards - a start that passed
		// the billing check just before the hold, or an operator's own override -
		// ran for the full 48 hours this pass used to wait.
		if !b.AdminHold && (b.SuspendedAt == nil || now.Before(b.SuspendedAt.Add(s.suspendGrace))) {
			continue
		}
		cutoff := now
		if b.SuspendedAt != nil && !b.AdminHold {
			cutoff = b.SuspendedAt.Add(s.suspendGrace)
		} else if b.SuspendedAt != nil {
			cutoff = *b.SuspendedAt
		}
		if !s.cutOffNow(b.UserID) {
			continue
		}
		// One line per enforced tenant per pass. Suspended tenants are few, so the
		// hourly repeat is acceptable; no state is added just to silence it.
		log.Printf("billing lifecycle: enforcing suspension cutoff for %s (cutoff=%s, held=%v)",
			b.UserID, cutoff.UTC().Format(time.RFC3339), b.AdminHold)
		s.stopTenantServers(ctx, b.UserID)
		s.suspendTenantLinks(ctx, b.UserID)
		s.dropWarpPeersOnceStopped(ctx, b.UserID, cutoff, now)
	}
}

// cutOffNow re-reads the tenant's billing before a sweep acts on it. The
// sweep's list can be minutes old, and a payment landing meanwhile (possibly
// on another replica) must not still stop a paying customer's servers. An
// unreadable row acts on nothing; the next pass retries.
func (s *BillingLifecycleService) cutOffNow(userID string) bool {
	b, err := s.store.GetUserBilling(userID)
	return err == nil && store.OwnerCutOff(b, s.suspendGrace, OverLimitGrace, time.Now())
}

// maxStopDrain bounds how long past a cutoff a tenant's overlay tunnel is kept
// so the stop sent over it can land.
//
// ponytail: the sweep is hourly, so the tunnel goes at the second or third pass;
// a finer clock would need a timer of its own.
const maxStopDrain = 2 * time.Hour

// dropWarpPeersOnceStopped drops the tenant's overlay tunnel, but not while a
// server on their own machine is still running and the cutoff is recent.
//
// A BYON node reads its commands and its desired state through that tunnel.
// Dropping it in the same pass that queued the stop meant the node never read
// the stop: the containers kept running on the customer's hardware and the
// panel showed "stopping" forever. Only the control path lingers, and not past
// maxStopDrain, whatever the servers report.
//
// The node links go at the same moment, and for the same reason they wait: a
// route-only link loses its tunnel key in the cutoff pass (suspendTenantLinks),
// but a BYON node's own link sidecar is a discovered link in the Hub, and the
// Hub re-wrote its tunnel key and every route behind it on each sync - which
// any tenant's route change triggers. A customer who started their container
// again on their own machine served players through our edges, on our
// addresses, for as long as they liked. Switching the link off in the Hub drops
// its routes, so it serves nobody whatever the machine does.
func (s *BillingLifecycleService) dropWarpPeersOnceStopped(ctx context.Context, userID string, cutoff, now time.Time) {
	if now.Before(cutoff.Add(maxStopDrain)) && s.byonServersStillUp(userID) {
		log.Printf("billing lifecycle: %s: keeping the overlay until their own machines report their servers stopped (at most until %s)",
			userID, cutoff.Add(maxStopDrain).UTC().Format(time.RFC3339))
		return
	}
	s.suspendTenantWarpPeers(ctx, userID)
	s.setTenantNodeLinks(userID, false)
}

// setTenantNodeLinks switches the links of every node the tenant owns off or on
// in the Hub, and records it, so that switching on touches only links the
// cutoff switched off - never one an operator switched off in the Hub. The mark
// is written after the Hub was told, and cleared only once it was told again:
// a push that failed is retried by the next pass (restoreNodeLinks) rather than
// leaving a paying customer's routes down.
func (s *BillingLifecycleService) setTenantNodeLinks(userID string, enabled bool) {
	if s.gateway == nil || LocalGatewayErr(s.gatewayRemote) != nil {
		return
	}
	b, err := s.store.GetUserBilling(userID)
	if err != nil || b == nil || b.NodeLinksOff != enabled {
		return // unreadable, or already where it should be
	}
	// Asked of THIS read, not of the list the caller worked from: a payment
	// landing on another replica after the pass listed the tenant found the
	// links still on, and switching them off now would leave a paying
	// customer's players out until the next pass.
	if cutOff := b.Status == "suspended" || store.OwnerCutOff(b, s.suspendGrace, OverLimitGrace, time.Now()); cutOff == enabled {
		return
	}
	nodes, err := s.store.ListNodesByOwner(userID)
	if err != nil {
		log.Printf("billing lifecycle: %s: list nodes for their links: %v", userID, err)
		return
	}
	for _, n := range nodes {
		// Both links a node can have: the derived one its sidecar runs as, and
		// a self-enrolled one (n.LinkToken). With only the one its routes follow
		// switched off, the other stayed on and the node link learner moved
		// the routes onto it. The Hub ignores a token with no link.
		tokens := []string{s.gateway.LinkToken(n.Token)}
		if n.LinkToken != "" && n.LinkToken != tokens[0] {
			tokens = append(tokens, n.LinkToken)
		}
		for _, token := range tokens {
			if err := s.gateway.SetNodeLinkEnabled(token, enabled); err != nil {
				log.Printf("billing lifecycle: %s: switch node %d's link (enabled=%v): %v", userID, n.ID, enabled, err)
				return
			}
		}
	}
	if enabled {
		err = s.store.ClearNodeLinksOff(userID)
	} else {
		_, err = s.store.MarkNodeLinksOff(userID)
	}
	if err != nil {
		log.Printf("billing lifecycle: %s: record node links enabled=%v: %v", userID, enabled, err)
	}
}

// HoldLifted moves an account whose operator hold was just lifted on from the
// payment status the hold remembered (LiftAdminHold already wrote it): paid up
// gets its links back, past_due keeps the grace it had - or gets one, when the
// dunning arrived during the hold - and suspended stays cut off.
func (s *BillingLifecycleService) HoldLifted(userID, prior string) error {
	switch prior {
	case "active":
		return s.Reactivate(userID)
	case "past_due":
		if err := s.EnterPastDue(userID); err != nil {
			return err
		}
		s.setTenantNodeLinks(userID, true)
	case "suspended":
		// The hold's email said the backups are kept, and a suspension that
		// arrived during the hold sent none: from here the retention clock runs.
		s.sendSuspendedEmail(userID, false)
	}
	return nil
}

// restoreNodeLinks switches node links back on for every tenant the cutoff
// switched off and who is no longer cut off. Reactivate does it at once; this
// catches a push that failed there.
func (s *BillingLifecycleService) restoreNodeLinks(ctx context.Context) {
	all, err := s.store.ListUserBilling()
	if err != nil {
		return
	}
	now := time.Now()
	for i := range all {
		b := &all[i]
		if b.NodeLinksOff && b.Status != "suspended" && !store.OwnerCutOff(b, s.suspendGrace, OverLimitGrace, now) {
			s.setTenantNodeLinks(b.UserID, true)
		}
	}
}

// byonServersStillUp reports whether any of the tenant's servers on a machine
// they own is not stopped yet. A failed read answers false, which drops the
// tunnel: toward the cutoff, not away from it.
func (s *BillingLifecycleService) byonServersStillUp(userID string) bool {
	servers, err := s.store.ListServersByOwner(userID)
	if err != nil {
		return false
	}
	for _, srv := range servers {
		switch srv.Status {
		case "online", "starting", "stopping", "restarting":
		default:
			continue
		}
		if n, err := s.store.GetNodeByID(srv.NodeID); err == nil && n != nil && n.OwnerID != nil && *n.OwnerID != "" {
			return true
		}
	}
	return false
}

// suspendTenantWarpPeers drops the tenant's warp tunnels once the grace has
// elapsed. Until this ran, a hard-suspended tenant kept a live overlay tunnel
// indefinitely: suspendTenantLinks takes away what the tunnel CARRIES, and
// stopTenantServers stops the servers, but neither touches the tunnel itself,
// and the warp client happily keeps a working peer forever.
//
// The peer is removed at every leader of its region and its row deleted, so the
// tunnel drops within a handshake interval rather than at the client's next
// re-enroll. The enroll gate in handlers/warp.go is what keeps it down - without
// it the client would re-enroll within minutes and this pass would fight it
// every hour.
//
// Idempotent: a key with no peers removes nothing, so the hourly repeat is a
// no-op once the tenant is cut off. Reactivation needs no counterpart - the
// client re-enrolls on its own once the gate opens (its handshake goes stale
// within ~3 minutes of losing the peer, and it re-enrolls on the 10 minute
// timer regardless).
func (s *BillingLifecycleService) suspendTenantWarpPeers(ctx context.Context, userID string) {
	if s.warpPeers == nil || LocalGatewayErr(s.gatewayRemote) != nil {
		return
	}
	// Revoked keys included: the admin's immediate suspension revokes the node
	// keys and drops their peers a moment later from memory, and a Core that
	// restarted in between left them up for good if this pass could not see
	// a revoked key. Dropping the peers of a revoked key is always right.
	keys, err := s.store.ListAllWarpAPIKeysByOwner(userID)
	if err != nil {
		log.Printf("billing lifecycle: list warp keys for %s: %v", userID, err)
		return
	}
	removed := 0
	for _, k := range keys {
		removed += s.warpPeers.DisconnectKeyPeers(ctx, k.ID)
	}
	if removed > 0 {
		log.Printf("billing lifecycle: dropped %d warp peer(s) for %s at the suspension cutoff", removed, userID)
	}
}

// cleanupExpiredR2 deletes the R2 backups of suspended tenants whose r2_retention
// window has elapsed (measured from suspended_at). The user account + server
// metadata are never touched — only the backup objects + their rows.
func (s *BillingLifecycleService) cleanupExpiredR2(ctx context.Context) {
	suspended, err := s.store.ListUserBillingByStatus("suspended")
	if err != nil {
		log.Printf("billing lifecycle: list suspended: %v", err)
		return
	}
	now := time.Now()
	for i := range suspended {
		if !s.retentionExpired(&suspended[i], now) || !s.retentionDueNow(suspended[i].UserID) {
			continue
		}
		s.deleteTenantBackups(ctx, suspended[i].UserID)
		s.deleteTenantTemplates(ctx, suspended[i].UserID)
	}
}

// retentionExpired reports whether b's retention window has run out.
func (s *BillingLifecycleService) retentionExpired(b *store.UserBilling, now time.Time) bool {
	// Nothing is deleted while an operator's hold lasts. The hold writes
	// "suspended" and its own suspended_at over whatever the payments say,
	// and a status change underneath it leaves that date alone, so the
	// clock would run from the hold: a paying customer held for a week of
	// investigation lost every backup while the panel and the hold email
	// promised they are kept.
	if b == nil || b.Status != "suspended" || b.SuspendedAt == nil || b.AdminHold {
		return false
	}
	spec := s.effectiveSpec(b.R2Retention, BillingR2RetentionKey, DefaultR2Retention)
	deadline, ok := AddRetention(*b.SuspendedAt, spec)
	return ok && !now.Before(deadline)
}

// retentionDueNow re-reads the tenant before each deletion: a pass over many
// archives takes minutes, and a tenant who pays meanwhile keeps what is left.
// An unreadable row deletes nothing.
func (s *BillingLifecycleService) retentionDueNow(userID string) bool {
	b, err := s.store.GetUserBilling(userID)
	return err == nil && s.retentionExpired(b, time.Now())
}

// deleteTenantTemplates removes the PERSONAL templates a tenant keeps on OUR storage,
// files first, the same way deleteTenantBackups treats archives: a failed file
// delete keeps the row, so nothing is orphaned and the next pass retries.
// A template on the tenant's own storage is theirs and stays, row and files.
func (s *BillingLifecycleService) deleteTenantTemplates(ctx context.Context, userID string) {
	if s.templateFiles == nil {
		return
	}
	ids, err := s.store.ListTemplateIDsByOwner(userID)
	if err != nil {
		logErrf("billing-lifecycle", "list templates of %s: %v", userID, err)
		return
	}
	for _, id := range ids {
		t, err := s.store.GetTemplate(id)
		if err != nil {
			logErrf("billing-lifecycle", "read template %d of %s: %v", id, userID, err)
			continue
		}
		// Admin and platform templates are platform assets, not the creator's
		// data; their creator's billing state never removes them.
		if t == nil || t.BackupStorageID != nil || t.Visibility != "personal" {
			continue
		}
		if !s.retentionDueNow(userID) {
			return
		}
		if err := s.templateFiles(ctx, t); err != nil {
			logErrf("billing-lifecycle", "template %d: delete files: %v - keeping the row so the next pass retries", id, err)
			continue
		}
		if err := s.store.DeleteTemplate(id); err != nil {
			logErrf("billing-lifecycle", "template %d: delete row: %v", id, err)
			continue
		}
		log.Printf("billing lifecycle: retention deleted template %d of %s", id, userID)
	}
}

// deleteTenantBackups is the part of retention that actually deletes data, so
// the two things it must never do are skip an object and forget an object.
//
// It used to do both. A run whose job has no storage_id had its object deletion
// skipped entirely and its row deleted anyway - and storage_id is NULL for every
// job created with the panel's FIRST dropdown option, "Default storage", so that
// was the common case, not an edge one. The archive then survives the retention
// window with nothing left pointing at it: the tenant's data is still there, the
// operator is still paying for it, and the record that would let either be found
// is gone. Same NULL-means-default confusion that made those backups
// unrestorable (fixed in 1c08ded); this site was missed.
//
// Second, a FAILED delete also dropped the row, which turns a transient fault
// into the same permanent orphan. The row is now kept whenever the object was not
// confirmed gone, and the hourly pass retries. That cannot spin forever on an
// already-deleted object: S3 maps NoSuchKey to nil and local ignores
// os.IsNotExist, so a missing object reports success and the row goes on the
// first pass. A node-local archive on an unreachable node does keep retrying,
// which is the correct answer - the data is still out there.
func (s *BillingLifecycleService) deleteTenantBackups(ctx context.Context, userID string) {
	refs, err := s.store.ListBackupRunsByOwner(userID)
	if err != nil {
		log.Printf("billing lifecycle: list backups for %s: %v", userID, err)
		return
	}
	deps := backupstorage.Deps{Registry: s.registry, NodeStore: s.store}
	for _, ref := range refs {
		// The empty owner is deliberate: retention only ever removes archives on
		// OUR storage, so the chain must not walk into the tenant's own default.
		// A ref with no storage id at all predates the column, and a run that
		// predates it went to the platform default.
		storage, err := ResolveJobStorage(s.store, ref.StorageID, "")
		if err != nil {
			logErrf("billing-lifecycle", "run %d (%s): cannot resolve storage: %v — keeping the row so the object is not orphaned",
				ref.RunID, ref.StorageKey, err)
			continue
		}
		// A bucket the tenant connected themselves is not ours to empty. We pay
		// nothing for it, so deleting frees us nothing, and it holds data they
		// are paying somebody else to keep. The row stays too: the archive is
		// still there and still theirs to restore.
		if storage.OwnerID != nil {
			continue
		}
		// Node-local on the customer's own machine is their disk, which the
		// suspension mail promises is never touched; it is not billed either.
		if storage.Provider == "node-local" && ref.OnOwnedNode {
			continue
		}
		provider, err := backupstorage.Open(ctx, storage, deps)
		if err != nil {
			logErrf("billing-lifecycle", "run %d (%s): cannot open storage %q: %v — keeping the row",
				ref.RunID, ref.StorageKey, storage.Name, err)
			continue
		}
		if !s.retentionDueNow(userID) {
			return
		}
		if err := provider.Delete(ctx, ref.StorageKey); err != nil {
			log.Printf("billing lifecycle: delete backup object %s: %v — keeping the row so the next pass retries",
				ref.StorageKey, err)
			continue
		}
		if err := s.store.DeleteBackupRun(ref.RunID); err != nil {
			log.Printf("billing lifecycle: delete backup run %d: %v", ref.RunID, err)
		}
	}
}

// effectiveSpec resolves a retention spec: per-user override wins, else the
// platform setting (if valid), else the built-in default.
func (s *BillingLifecycleService) effectiveSpec(override, settingKey, def string) string {
	if ValidRetentionSpec(override) {
		return override
	}
	if v, _ := s.store.GetSetting(settingKey); ValidRetentionSpec(v) {
		return v
	}
	return def
}

// EnterPastDue marks a tenant past_due, sets the grace deadline from the
// effective grace period, and sends the dunning email. Everything keeps running
// during grace.
//
// A tenant already past_due keeps the deadline they were given. Stripe retries a
// failed payment several times and every retry arrives here; resetting the
// window on each one meant a customer who never paid was never suspended.
func (s *BillingLifecycleService) EnterPastDue(userID string) error {
	return s.enterPastDue(userID, nil)
}

// EnterPastDueUnlessSuspended is EnterPastDue for dunning, which never lifts a
// suspension: a failed payment retry reaching a tenant already cut off used to
// put them back into grace, with everything running again. Decided in the
// write, so a suspension landing after a read is not undone either.
func (s *BillingLifecycleService) EnterPastDueUnlessSuspended(userID string) error {
	return s.enterPastDue(userID, []string{"active", "past_due"})
}

func (s *BillingLifecycleService) enterPastDue(userID string, from []string) error {
	b, err := s.store.GetUserBilling(userID)
	if err != nil {
		return err
	}
	if b.PaymentStatus() == "past_due" && (b.GraceUntil != nil || b.AdminHold) {
		return nil
	}
	grace := s.effectiveSpec(b.GracePeriod, BillingGracePeriodKey, DefaultGracePeriod)
	until, ok := AddRetention(time.Now(), grace)
	if !ok {
		until, _ = AddRetention(time.Now(), DefaultGracePeriod)
	}
	wrote, err := s.store.SetUserBillingStatusIf(userID, "past_due", &until, nil, from)
	if err != nil {
		return err
	}
	if wrote && !b.AdminHold {
		s.sendDunningEmail(userID, until)
	}
	return nil
}

// Reactivate clears the lifecycle back to active (e.g. after payment). Stopped
// servers are NOT auto-started; the owner starts them. The tenant's route-only
// links come back on their own once their ACL + tunnel key are restored - but
// ONLY links that were GRACED-suspended (ACL/tunnel key dropped by
// suspendTenantLinks, never revoked). A link that was DURABLY REVOKED by an
// admin's force-suspend (SuspendNow) stays revoked: reactivateTenantLinks only
// re-provisions non-revoked kits (linkKitsForUser reads
// ListWarpAPIKeysByOwner, which already excludes revoked_at IS NOT NULL rows),
// so a force-suspended tenant's links must be deliberately re-minted by an
// admin after reactivation. This is intentional: reactivation must not
// silently restore a nuked tenant's link infrastructure.
func (s *BillingLifecycleService) Reactivate(userID string) error {
	if err := s.store.SetUserBillingStatus(userID, "active", nil, nil); err != nil {
		return err
	}
	// Read AFTER the write: a hold placed in between took the write into
	// held_status, and nothing comes back for a held tenant.
	b, err := s.store.GetUserBilling(userID)
	if err != nil || b == nil {
		return nil
	}
	if b.AdminHold {
		log.Printf("billing lifecycle: %s is paid up but held by an operator, nothing comes back until the hold is lifted", userID)
		return nil
	}
	// Paying again does not hand the links back to a tenant who is ALSO past
	// their over-limit grace. The two enforcements have separate clocks, and the
	// link's next heartbeat would be refused and take the token down again - so
	// restoring it here would mean a valid token for five seconds and calling
	// it a reactivation.
	if b.OverLimitSince != nil && !time.Now().Before(b.OverLimitSince.Add(OverLimitGrace)) {
		log.Printf("billing lifecycle: %s is active again but still over its limits, links stay down", userID)
		return nil
	}
	s.reactivateTenantLinks(userID)
	s.setTenantNodeLinks(userID, true)
	return nil
}

// Suspend marks the tenant suspended and notifies them. Read access (file
// browser, backups) stays; the start path is gated elsewhere. No data is
// deleted. The hard cutoff (stop servers, drop link ACLs) is NOT synchronous
// here - see enforceSuspensions. Used by the AUTOMATIC non-payment lifecycle
// and the store webhook (handlers/store.go): a buggy webhook must not
// instant-kill a paying tenant. See SuspendNow for the ADMIN-manual immediate
// variant.
//
// Suspending a tenant who is already suspended changes nothing: the store
// re-sends its state after any hiccup, and a fresh suspended_at on each one
// would push the hard cutoff back every time.
func (s *BillingLifecycleService) Suspend(ctx context.Context, userID string) error {
	return s.suspend(userID, nil)
}

// suspend is Suspend, written only while the payment status is one of from
// (nil: any). Under an operator's hold the account already reads suspended, and
// this records what the payments say underneath it (held_status) - an early
// return on "already suspended" lost it, and lifting the hold then found an
// account that had stopped paying recorded as active.
func (s *BillingLifecycleService) suspend(userID string, from []string) error {
	b, err := s.store.GetUserBilling(userID)
	if err == nil && b != nil && b.PaymentStatus() == "suspended" && (b.SuspendedAt != nil || b.AdminHold) {
		return nil
	}
	now := time.Now()
	wrote, err := s.store.SetUserBillingStatusIf(userID, "suspended", nil, &now, from)
	if err != nil {
		return err
	}
	if !wrote || (b != nil && b.AdminHold) {
		return nil
	}
	// The hard cutoff (stop servers + drop route-only link ACLs) is deferred to the
	// enforcement pass in runOnce, which fires once suspended_at + suspendGrace has
	// elapsed. Recording state + notifying only here means a transient billing/DB
	// fault (or a buggy manual suspend) cannot instantly kick a paying customer, and
	// enforcement is single-sourced in the leader-gated ticker. ctx is retained for
	// the unchanged caller signature.
	s.sendSuspendedEmail(userID, false)
	return nil
}

// SuspendNow immediately, synchronously suspends a tenant for the ADMIN-manual
// path: unlike the graced Suspend (deferred cutoff via enforceSuspensions,
// used by the automatic non-payment lifecycle and the store webhook), this is
// a one-click hard kill for fraud/abuse. It records the suspended state +
// sends the same email as Suspend, stops the tenant's running servers
// synchronously, and DURABLY revokes every one of the tenant's route-only
// link kits via RevokeLinkKitTeardown (revoked_at first, then tunnel key,
// then routes - the same ordering RevokeLinkKit uses) so they are immediately
// and permanently down. No grace-window resurrection: a durably revoked key is
// refused by link-boot and the heartbeat alike. See Reactivate's doc comment
// for what happens to these links on reactivation.
func (s *BillingLifecycleService) SuspendNow(ctx context.Context, userID string) error {
	// One write: the hold, the suspension and what the payments said underneath
	// it, so a store "activate" cannot land between them.
	if err := s.store.PlaceAdminHold(userID, time.Now()); err != nil {
		return err
	}
	s.sendSuspendedEmail(userID, true)
	s.stopTenantServers(ctx, userID)
	s.revokeTenantNodeKeys(ctx, userID)
	// At once, unlike the graced cutoff: the Hub link carries only players, the
	// stop travels over the node's own overlay, which this does not touch.
	s.setTenantNodeLinks(userID, false)
	if s.gateway == nil || s.redis == nil {
		return nil // solo/hoster mode: no link kits to revoke
	}
	if err := LocalGatewayErr(s.gatewayRemote); err != nil {
		// Remote: the kits are the provider's. Unknown: nothing is guessed, but
		// a suspension that left kits up must be visible to the operator.
		if errors.Is(err, ErrGatewayProviderUnknown) {
			logErrf("billing-lifecycle", "suspend %s: link kits not revoked: %v", userID, err)
		}
		return nil
	}
	revokeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for _, linkID := range s.linkKitsForUser(userID) {
		if _, rerr := RevokeLinkKitTeardown(revokeCtx, s.store, s.gateway, s.redis, linkID, userID); rerr != nil {
			log.Printf("billing lifecycle: force-suspend %s: revoke link %s: %v", userID, linkID, rerr)
		}
	}
	return nil
}

// stopTenantServers is the cutoff both suspension paths rely on: the deferred
// one (enforceSuspensions) and the admin-immediate one (SuspendNow).
//
// It must flip desired_state to "stopped" BEFORE queueing the stop, not just
// queue it. The node runs a reconciler that restarts any container that is not
// running while its desired_state is "online", treating it as a crash. Queueing
// a bare stop therefore did not suspend anything: the container went down and
// came straight back, observed live as
//
//	13:35:52 Server <uuid> stopped
//	13:35:57 reconciler: restarting crashed container mc_<uuid> (attempt 1/5)
//
// so a non-paying tenant kept their servers with a five-second blip, and the
// panel still read "online" because nothing wrote the row either.
//
// This is the same rule the rest of the codebase already follows and states -
// PowerAction sets desired_state=stopped then sends "stop", the migration
// orchestrator's stopServer says so in its doc comment, and DeleteSubServer
// spells the race out in full. This path was the one place that only sent the
// command.
//
// The status write is "stopping", matching PowerAction: the node's own status
// publish moves it to "stopped" when the container is actually down. No
// "suspended" server status is introduced here - that value has no producer
// anywhere in the codebase and adding one is a UI-wide change, not a fix.
func (s *BillingLifecycleService) stopTenantServers(ctx context.Context, userID string) {
	servers, err := s.store.ListServersByOwner(userID)
	if err != nil {
		log.Printf("billing lifecycle: list servers for %s: %v", userID, err)
		return
	}
	for _, srv := range servers {
		// Every server, not only the running ones: a beam ticket reaches a
		// stopped server's FILES just as well, and a cut-off tenant holding one
		// kept that access until it expired. Stamped before the loop's own
		// early exits for exactly that reason - this is the one line here that
		// is about files rather than about containers.
		if err := beamauth.BumpAccessEpoch(ctx, s.redis, srv.UUID); err != nil {
			log.Printf("billing lifecycle: beam access stamp for %s: %v", srv.UUID, err)
		}
		// Every server meant to run, not only the ones whose status reads
		// "online" this instant. A server starting, restarting after a crash or
		// finishing an install kept desired_state "online", so the reconciler
		// or the end of the install brought it up again for a tenant who had
		// been cut off, until the next hourly pass.
		if srv.DesiredState != "online" && srv.Status != "online" {
			continue
		}
		node, err := s.store.GetNodeByID(srv.NodeID)
		if err != nil {
			continue
		}
		// Before the command: the reconciler reads desired_state, and losing the
		// race means the stop is undone rather than merely delayed.
		if err := s.store.UpdateServerDesiredState(srv.ID, "stopped"); err != nil {
			log.Printf("billing lifecycle: desired_state for %s: %v — NOT sending the stop, the node reconciler would restart it", srv.UUID, err)
			continue
		}
		PublishDesiredState(ctx, s.redis, srv.UUID, "stopped")
		// A stop only where a container can be running; the rest only needed
		// the desired state, which is what keeps them down.
		switch srv.Status {
		case "online", "starting", "restarting":
		default:
			continue
		}
		if err := s.store.UpdateServerStatus(srv.ID, "stopping"); err != nil {
			log.Printf("billing lifecycle: status for %s: %v", srv.UUID, err)
		}
		if err := s.queue.SendCommand(ctx, node.Token, "stop", map[string]interface{}{"uuid": srv.UUID}, nil); err != nil {
			log.Printf("billing lifecycle: stop %s: %v", srv.UUID, err)
		}
	}
}

// --- emails (best-effort; SMTP misconfig never blocks the lifecycle) ---

// PaymentURL is the configured payment link the panel banner + emails point at.
func (s *BillingLifecycleService) PaymentURL() string { return s.paymentURL() }

func (s *BillingLifecycleService) paymentURL() string {
	v, _ := s.store.GetSetting(BillingPaymentURLKey)
	if v != "" {
		return v
	}
	return strings.TrimRight(s.frontendURL, "/") + "/account/store"
}

// backupRetentionText is how long a suspended tenant's backups on our storage
// are kept, in words for an email: "1 week", "3 days".
func (s *BillingLifecycleService) backupRetentionText(userID string) string {
	override := ""
	if b, err := s.store.GetUserBilling(userID); err == nil && b != nil {
		override = b.R2Retention
	}
	n, unit, _ := parseRetentionSpec(s.effectiveSpec(override, BillingR2RetentionKey, DefaultR2Retention))
	word := map[byte]string{'d': "day", 'w': "week", 'm': "month"}[unit]
	if n != 1 {
		word += "s"
	}
	return fmt.Sprintf("%d %s", n, word)
}

func (s *BillingLifecycleService) sendDunningEmail(userID string, graceUntil time.Time) {
	u, err := s.store.GetUserByID(userID)
	if err != nil || u == nil || u.Email == "" {
		return
	}
	transport, err := mailer.Load(s.store, "auth")
	if err != nil {
		return
	}
	body := fmt.Sprintf(`Hi %s,

We could not process the payment for your Dylaris services.

Everything keeps running for now, but your services will be SUSPENDED on %s if payment is not completed.

Pay here to keep your services active:

%s

Nothing is deleted while you settle it. Files on your own machines are never touched; if the account is suspended, the backups we store for you are deleted %s after the suspension.

— Dylaris
`, u.Username, graceUntil.UTC().Format("2006-01-02 15:04 UTC"), s.paymentURL(), s.backupRetentionText(userID))
	if err := transport.Send(mailer.Message{To: u.Email, Subject: "Payment required — your Dylaris services", Body: body}); err != nil {
		logErrf("billing-lifecycle", "dunning mail to %s failed: %v", u.Email, err)
	}
}

// held is an operator's hold, which keeps the backups (see cleanupExpiredR2).
func (s *BillingLifecycleService) sendSuspendedEmail(userID string, held bool) {
	u, err := s.store.GetUserByID(userID)
	if err != nil || u == nil || u.Email == "" {
		return
	}
	transport, err := mailer.Load(s.store, "auth")
	if err != nil {
		return
	}
	backups := "The backups we store for you are kept."
	if !held {
		backups = fmt.Sprintf("The backups we store for you stay viewable for %s and are then deleted.", s.backupRetentionText(userID))
	}
	body := fmt.Sprintf(`Hi %s,

Your Dylaris account has been suspended: a payment did not go through, your subscription ended, or the account ran past its traffic allowance. Your servers and services will stop after a grace period if nothing changes. Files on your own machines are never touched. %s

Your account page says which it is and how to resume:

%s

— Dylaris
`, u.Username, backups, s.paymentURL())
	if err := transport.Send(mailer.Message{To: u.Email, Subject: "Your Dylaris services are suspended", Body: body}); err != nil {
		logErrf("billing-lifecycle", "suspended mail to %s failed: %v", u.Email, err)
	}
}

// linkKitsForUser returns the tenant's non-revoked route-only link identities.
// revokeTenantNodeKeys is the BYON half of the admin's hard kill, the same
// treatment its link kits get: every node key is revoked durably and its
// WireGuard peers dropped. Dropping the peers alone does nothing - the graced
// enrol gate is still open, so warp re-enrols within minutes and the tunnel was
// back for the whole grace window. Durable, so a reactivated tenant binds a new
// key to the machine, exactly as they re-mint a revoked link kit.
func (s *BillingLifecycleService) revokeTenantNodeKeys(ctx context.Context, userID string) {
	keys, err := s.store.ListWarpAPIKeysByOwner(userID)
	if err != nil {
		log.Printf("billing lifecycle: force-suspend %s: list node keys: %v", userID, err)
		return
	}
	for _, k := range keys {
		if !strings.HasPrefix(k.NodeID, "node-") {
			continue
		}
		if err := s.store.RevokeWarpAPIKeyByNodeID(k.NodeID); err != nil {
			log.Printf("billing lifecycle: force-suspend %s: revoke node key %s: %v", userID, k.NodeID, err)
			continue
		}
		if s.warpPeers != nil {
			go s.dropPeersAfter(context.WithoutCancel(ctx), userID, k.NodeID, k.ID, forceSuspendStopDrain)
		}
	}
}

// forceSuspendStopDrain is how long the admin's kill leaves a revoked node key's
// tunnel up, so the stop queued a moment earlier is read over it. The revoke is
// immediate - warp cannot re-enrol - and the node reads its commands within
// seconds; without the pause the stop never arrived and the containers kept
// running on the customer's machine.
var forceSuspendStopDrain = 2 * time.Minute

func (s *BillingLifecycleService) dropPeersAfter(ctx context.Context, userID, nodeID string, keyID int, wait time.Duration) {
	if wait > 0 {
		t := time.NewTimer(wait)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
	dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	n := s.warpPeers.DisconnectKeyPeers(dctx, keyID)
	log.Printf("billing lifecycle: force-suspend %s: dropped %d peer(s) of revoked node key %s", userID, n, nodeID)
}

func (s *BillingLifecycleService) linkKitsForUser(userID string) []string {
	keys, err := s.store.ListWarpAPIKeysByOwner(userID)
	if err != nil {
		log.Printf("billing lifecycle: list link kits for %s: %v", userID, err)
		return nil
	}
	var ids []string
	for _, k := range keys {
		if strings.HasPrefix(k.NodeID, "link-") {
			ids = append(ids, k.NodeID)
		}
	}
	return ids
}

// suspendTenantLinks drops each of the tenant's route-only links' tunnel keys,
// killing their live tunnels within the edges' 30s recheck. The link's
// heartbeat does not bring them back: Core refuses it while the owner is cut
// off. It does NOT revoke the key or delete routes, so Reactivate can bring the
// same links back.
func (s *BillingLifecycleService) suspendTenantLinks(ctx context.Context, userID string) {
	if s.gateway == nil || s.redis == nil || LocalGatewayErr(s.gatewayRemote) != nil {
		return
	}
	// The hourly ticker calls Suspend with context.Background(); a hung Redis call
	// would stall that goroutine indefinitely. Bound it, as reactivate already does.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for _, linkID := range s.linkKitsForUser(userID) {
		tunnelToken := s.gateway.LinkToken(linkID)
		if err := s.redis.Del(ctx, "link:"+tunnelToken, "online_link:"+tunnelToken).Err(); err != nil {
			log.Printf("billing lifecycle: suspend link %s: delete tunnel key: %v", linkID, err)
		}
	}
}

// reactivateTenantLinks re-adds each link's tunnel key, so the edge accepts the
// tunnel again within seconds rather than at the link's next heartbeat. No
// restart needed: the link's ConnectionManager retries on its own.
func (s *BillingLifecycleService) reactivateTenantLinks(userID string) {
	if s.gateway == nil || s.redis == nil || LocalGatewayErr(s.gatewayRemote) != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, linkID := range s.linkKitsForUser(userID) {
		tunnelToken := s.gateway.LinkToken(linkID)
		if err := s.redis.Set(ctx, "link:"+tunnelToken, "valid", 24*time.Hour).Err(); err != nil {
			log.Printf("billing lifecycle: reactivate link %s: set tunnel key: %v", linkID, err)
		}
	}
}
