package services

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"dylaris-core/models"
	"dylaris-core/store"

	"github.com/redis/go-redis/v9"
)

// trafficFakeStore embeds store.Store (nil) so it satisfies the full
// interface at compile time; only the methods TrafficAggregator touches are
// overridden. Any other call would panic - the tests never make one.
type trafficMail struct{ userID, subject, body string }

type trafficFakeStore struct {
	mails []trafficMail
	// seen is the marker table; AddTrafficTick moves it with the usage, as the
	// real transaction does.
	seen        map[string]int64
	loadSeenErr error
	pruneCalls  []time.Time
	store.Store

	owners    map[string]string
	ownersErr error

	routes    []store.CoreLinkRoute
	routesErr error
	voice     []store.LinkRouteVoice

	backupBytes    map[string]int64
	backupBytesErr error

	settings map[string]string

	addUsageCalls   []trafficUsageCall
	addUsageErrFor  map[string]error
	addRegionCalls  []trafficRegionCall
	addRegionErrFor map[string]error
	addVoiceCalls   []trafficRegionCall
	addVoiceErrFor  map[string]error
	addBedrockCalls []trafficRegionCall
	tickAttempts    int
	dataUsage       map[string][]store.RegionUsage
	dataLimit       *models.TrafficLimit
	dataConsent     map[string]bool
	notifications   []string
	noteBodies      []string
	setBackupCalls  []trafficBackupCall
	setBackupErrFor map[string]error

	// Managed gateway: issuer keys, the user "*" edge row, totals, billing.
	issuerKeys   []models.BeamIssuerKey
	managedLimit map[string]*models.TrafficLimit
	usage        map[string]*store.TrafficUsage
	billing      map[string]*store.UserBilling
	// settingErr fails every settings read.
	settingErr error
}

type trafficUsageCall struct {
	tenant           string
	period           time.Time
	edge, relayBytes int64
}
type trafficRegionCall struct {
	tenant  string
	period  time.Time
	region  string
	kind    string
	product string
	bytes   int64
}
type trafficBackupCall struct {
	tenant string
	period time.Time
	bytes  int64
}

func (f *trafficFakeStore) TenantServerOwners() (map[string]string, error) {
	return f.owners, f.ownersErr
}

// Route-only addresses have no server row, so their counters are keyed on the
// owner and this is where the aggregator learns those owners exist.
func (f *trafficFakeStore) ListCoreLinkRoutes() ([]store.CoreLinkRoute, error) {
	return f.routes, f.routesErr
}

func (f *trafficFakeStore) TenantBackupBytes() (map[string]int64, error) {
	return f.backupBytes, f.backupBytesErr
}

func (f *trafficFakeStore) AddTrafficUsageRegion(userID string, period time.Time, region, kind, product string, bytes int64) error {
	f.addRegionCalls = append(f.addRegionCalls, trafficRegionCall{userID, period, region, kind, product, bytes})
	if f.addRegionErrFor != nil {
		return f.addRegionErrFor[region]
	}
	return nil
}

func (f *trafficFakeStore) AddTrafficUsageRegionVoice(userID string, period time.Time, region, kind, product string, bytes int64) error {
	f.addVoiceCalls = append(f.addVoiceCalls, trafficRegionCall{userID, period, region, kind, product, bytes})
	if f.addVoiceErrFor != nil {
		return f.addVoiceErrFor[region]
	}
	return nil
}

func (f *trafficFakeStore) AddTrafficUsage(userID string, period time.Time, edgeBytes, relayBytes int64) error {
	f.addUsageCalls = append(f.addUsageCalls, trafficUsageCall{userID, period, edgeBytes, relayBytes})
	if f.addUsageErrFor != nil {
		return f.addUsageErrFor[userID]
	}
	return nil
}

// AddTrafficTick is the real store's transaction: any part failing writes
// nothing, which is what the aggregator's retry relies on. Calls are recorded
// only for a tick that landed.
func (f *trafficFakeStore) AddTrafficTick(userID string, period time.Time, edge, relay int64, cells []store.TrafficTickCell, seen []store.TrafficSeen) error {
	f.tickAttempts++
	if err := f.addUsageErrFor[userID]; err != nil {
		return err
	}
	for _, c := range cells {
		if c.Bytes > 0 && f.addRegionErrFor[c.Region] != nil {
			return f.addRegionErrFor[c.Region]
		}
		if c.Voice > 0 && f.addVoiceErrFor[c.Region] != nil {
			return f.addVoiceErrFor[c.Region]
		}
	}
	f.addUsageCalls = append(f.addUsageCalls, trafficUsageCall{userID, period, edge, relay})
	for _, c := range cells {
		if c.Bytes > 0 {
			f.addRegionCalls = append(f.addRegionCalls, trafficRegionCall{userID, period, c.Region, c.Kind, c.Product, c.Bytes})
		}
		if c.Voice > 0 {
			f.addVoiceCalls = append(f.addVoiceCalls, trafficRegionCall{userID, period, c.Region, c.Kind, c.Product, c.Voice})
		}
		if c.Bedrock > 0 {
			f.addBedrockCalls = append(f.addBedrockCalls, trafficRegionCall{userID, period, c.Region, c.Kind, c.Product, c.Bedrock})
		}
	}
	if f.seen == nil {
		f.seen = map[string]int64{}
	}
	for _, m := range seen {
		f.seen[m.Key] = m.Val
	}
	return nil
}

func (f *trafficFakeStore) LoadTrafficSeen() (map[string]int64, error) {
	if f.loadSeenErr != nil {
		return nil, f.loadSeenErr
	}
	out := make(map[string]int64, len(f.seen))
	for k, v := range f.seen {
		out[k] = v
	}
	return out, nil
}

func (f *trafficFakeStore) SetTrafficSeen(key string, val int64) error {
	if f.seen == nil {
		f.seen = map[string]int64{}
	}
	f.seen[key] = val
	return nil
}

func (f *trafficFakeStore) PruneTrafficSeen(olderThan time.Time) (int64, error) {
	f.pruneCalls = append(f.pruneCalls, olderThan)
	return 0, nil
}

func (f *trafficFakeStore) SetTrafficBackupBytes(userID string, period time.Time, backupBytes int64) error {
	f.setBackupCalls = append(f.setBackupCalls, trafficBackupCall{userID, period, backupBytes})
	if f.setBackupErrFor != nil {
		return f.setBackupErrFor[userID]
	}
	return nil
}

func (f *trafficFakeStore) GetSetting(key string) (string, error) {
	if f.settingErr != nil {
		return "", f.settingErr
	}
	v, ok := f.settings[key]
	if !ok {
		return "", sql.ErrNoRows
	}
	return v, nil
}

func newTrafficAggregatorTest(t *testing.T, fs *trafficFakeStore, byonEnabled bool) (*TrafficAggregator, *redis.Client) {
	t.Helper()
	rdb := newQueueTestRedis(t)
	if fs.settings == nil {
		fs.settings = map[string]string{}
	}
	fs.settings["feature_byon_enabled"] = "false"
	if byonEnabled {
		fs.settings["feature_byon_enabled"] = "true"
	}
	flags := NewFeatureFlags(fs)
	agg := NewTrafficAggregator(fs, rdb, flags)
	// The real sender looks the user up and loads the mail settings; the fake
	// store has neither.
	agg.mail = func(userID, subject, body string) {
		fs.mails = append(fs.mails, trafficMail{userID, subject, body})
	}
	return agg, rdb
}

func mustHSet(t *testing.T, rdb *redis.Client, key string, fields map[string]interface{}) {
	t.Helper()
	if err := rdb.HSet(context.Background(), key, fields).Err(); err != nil {
		t.Fatalf("HSet %s: %v", key, err)
	}
}

func mustSet(t *testing.T, rdb *redis.Client, key, value string) {
	t.Helper()
	if err := rdb.Set(context.Background(), key, value, 0).Err(); err != nil {
		t.Fatalf("Set %s: %v", key, err)
	}
}

func assertRedisString(t *testing.T, rdb *redis.Client, key, want string) {
	t.Helper()
	got, err := rdb.Get(context.Background(), key).Result()
	if err != nil {
		t.Fatalf("Get %s: %v", key, err)
	}
	if got != want {
		t.Errorf("%s = %q, want %q", key, got, want)
	}
}

func TestTrafficAggregator_BYONDisabled_BillsNothing(t *testing.T) {
	fs := &trafficFakeStore{owners: map[string]string{"srv-1": "tenant-a"}}
	agg, _ := newTrafficAggregatorTest(t, fs, false)

	agg.runOnce(context.Background())

	if len(fs.addUsageCalls) != 0 {
		t.Errorf("expected no AddTrafficUsage calls, got %+v", fs.addUsageCalls)
	}
	if len(fs.setBackupCalls) != 0 {
		t.Errorf("expected no SetTrafficBackupBytes calls, got %+v", fs.setBackupCalls)
	}
}

func TestTrafficAggregator_NoTenants_NoOp(t *testing.T) {
	fs := &trafficFakeStore{owners: map[string]string{}}
	agg, _ := newTrafficAggregatorTest(t, fs, true)

	agg.runOnce(context.Background())

	if len(fs.addUsageCalls) != 0 {
		t.Errorf("expected no AddTrafficUsage calls with zero tenants, got %+v", fs.addUsageCalls)
	}
	if len(fs.setBackupCalls) != 0 {
		t.Errorf("expected no SetTrafficBackupBytes calls with zero tenants, got %+v", fs.setBackupCalls)
	}
}

func TestTrafficAggregator_ComputesDeltaAcrossEdgeAndRelay(t *testing.T) {
	fs := &trafficFakeStore{
		owners: map[string]string{
			"srv-uuid-1": "tenant-a",
			"srv-uuid-2": "tenant-b",
		},
		backupBytes: map[string]int64{},
	}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	ctx := context.Background()

	mustHSet(t, rdb, "dylaris:traffic:edge:srv-uuid-1", map[string]interface{}{"rx": "1000", "tx": "2000"}) // current 3000
	mustSet(t, rdb, "dylaris:traffic:agg:seen:edge:srv-uuid-1", "1000")                                     // seen 1000 -> delta 2000

	mustHSet(t, rdb, "dylaris:traffic:edge:srv-uuid-2", map[string]interface{}{"rx": "500"}) // current 500, no seen -> delta 500

	mustHSet(t, rdb, "dylaris:traffic:relay:srv-uuid-1", map[string]interface{}{"up": "100", "down": "200"}) // current 300, no seen -> delta 300

	// Not in owners -> must not be billed to anyone.
	mustHSet(t, rdb, "dylaris:traffic:edge:unknown-uuid", map[string]interface{}{"rx": "999"})

	agg.runOnce(ctx)

	byTenant := map[string]trafficUsageCall{}
	for _, c := range fs.addUsageCalls {
		byTenant[c.tenant] = c
	}
	if len(byTenant) != 2 {
		t.Fatalf("addUsageCalls = %+v, want exactly tenant-a and tenant-b", fs.addUsageCalls)
	}
	if a := byTenant["tenant-a"]; a.edge != 2000 || a.relayBytes != 300 {
		t.Errorf("tenant-a usage = %+v, want edge=2000 relay=300", a)
	}
	if b := byTenant["tenant-b"]; b.edge != 500 || b.relayBytes != 0 {
		t.Errorf("tenant-b usage = %+v, want edge=500 relay=0", b)
	}

	wantPeriod := monthStartUTC(time.Now())
	if !byTenant["tenant-a"].period.Equal(wantPeriod) {
		t.Errorf("period = %v, want %v", byTenant["tenant-a"].period, wantPeriod)
	}

	// Seen keys advance to the new "current" totals so the same bytes are not re-billed.
	assertRedisString(t, rdb, "dylaris:traffic:agg:seen:edge:srv-uuid-1", "3000")
	assertRedisString(t, rdb, "dylaris:traffic:agg:seen:edge:srv-uuid-2", "500")
	assertRedisString(t, rdb, "dylaris:traffic:agg:seen:relay:srv-uuid-1", "300")
}

func TestTrafficAggregator_NegativeDeltaTreatedAsCounterReset(t *testing.T) {
	fs := &trafficFakeStore{
		owners:      map[string]string{"srv-uuid-1": "tenant-a"},
		backupBytes: map[string]int64{},
	}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	ctx := context.Background()

	// seen (5000) > current (200): the counter key must have expired and been
	// recreated from zero - the whole current value is billed, not a negative delta.
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-uuid-1", map[string]interface{}{"rx": "200"})
	mustSet(t, rdb, "dylaris:traffic:agg:seen:edge:srv-uuid-1", "5000")

	agg.runOnce(ctx)

	if len(fs.addUsageCalls) != 1 || fs.addUsageCalls[0].edge != 200 {
		t.Fatalf("addUsageCalls = %+v, want a single call with edge=200", fs.addUsageCalls)
	}
}

func TestTrafficAggregator_ZeroDeltaSkipped(t *testing.T) {
	fs := &trafficFakeStore{
		owners:      map[string]string{"srv-uuid-1": "tenant-a"},
		backupBytes: map[string]int64{},
	}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	ctx := context.Background()

	mustHSet(t, rdb, "dylaris:traffic:edge:srv-uuid-1", map[string]interface{}{"rx": "500"})
	mustSet(t, rdb, "dylaris:traffic:agg:seen:edge:srv-uuid-1", "500") // delta = 0

	agg.runOnce(ctx)

	if len(fs.addUsageCalls) != 0 {
		t.Errorf("expected no billing call for a zero delta, got %+v", fs.addUsageCalls)
	}
}

func TestTrafficAggregator_AddTrafficUsageError_LeavesSeenUntouchedForRetry(t *testing.T) {
	fs := &trafficFakeStore{
		owners:         map[string]string{"srv-uuid-1": "tenant-a"},
		backupBytes:    map[string]int64{},
		addUsageErrFor: map[string]error{"tenant-a": errors.New("db down")},
	}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	ctx := context.Background()

	mustHSet(t, rdb, "dylaris:traffic:edge:srv-uuid-1", map[string]interface{}{"rx": "1000"})
	mustSet(t, rdb, "dylaris:traffic:agg:seen:edge:srv-uuid-1", "200") // delta 800, but the DB write will fail

	agg.runOnce(ctx)

	if fs.tickAttempts != 1 || len(fs.addUsageCalls) != 0 {
		t.Fatalf("expected exactly one attempted, unwritten tick, got %d attempts and %+v", fs.tickAttempts, fs.addUsageCalls)
	}
	// seen must remain at the pre-tick value so the same 800-byte delta is retried next tick.
	assertRedisString(t, rdb, "dylaris:traffic:agg:seen:edge:srv-uuid-1", "200")
}

func TestTrafficAggregator_SnapshotBackupStorage_UnionOfOwnersAndBackupTenants(t *testing.T) {
	fs := &trafficFakeStore{
		owners:      map[string]string{"srv-1": "tenant-a"},
		backupBytes: map[string]int64{"tenant-a": 500, "tenant-b": 999}, // tenant-b kept backups after deleting all servers
	}
	agg, _ := newTrafficAggregatorTest(t, fs, true)

	agg.runOnce(context.Background())

	byTenant := map[string]int64{}
	for _, c := range fs.setBackupCalls {
		byTenant[c.tenant] = c.bytes
	}
	if len(byTenant) != 2 {
		t.Fatalf("setBackupCalls = %+v, want both tenant-a and tenant-b", fs.setBackupCalls)
	}
	if byTenant["tenant-a"] != 500 || byTenant["tenant-b"] != 999 {
		t.Errorf("backup snapshot = %+v, want tenant-a=500 tenant-b=999", byTenant)
	}
}

func TestTrafficAggregator_TenantBackupBytesError_DoesNotBlockTrafficBilling(t *testing.T) {
	fs := &trafficFakeStore{
		owners:         map[string]string{"srv-uuid-1": "tenant-a"},
		backupBytesErr: errors.New("db down"),
	}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	ctx := context.Background()
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-uuid-1", map[string]interface{}{"rx": "1000"})

	agg.runOnce(ctx)

	if len(fs.addUsageCalls) != 1 {
		t.Errorf("traffic billing must proceed even when the backup-bytes lookup fails, got %+v", fs.addUsageCalls)
	}
	if len(fs.setBackupCalls) != 0 {
		t.Errorf("expected no backup-snapshot calls when TenantBackupBytes errors, got %+v", fs.setBackupCalls)
	}
}

func TestSumByteFields(t *testing.T) {
	cases := []struct {
		name   string
		fields map[string]string
		want   int64
	}{
		{"empty", map[string]string{}, 0},
		{"single field", map[string]string{"rx": "100"}, 100},
		{"multiple fields summed", map[string]string{"rx": "100", "tx": "250"}, 350},
		{"unparseable field ignored", map[string]string{"rx": "100", "label": "not-a-number"}, 100},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := sumByteFields(c.fields); got != c.want {
				t.Errorf("sumByteFields(%v) = %d, want %d", c.fields, got, c.want)
			}
		})
	}
}

func TestMonthStartUTC(t *testing.T) {
	loc := time.FixedZone("UTC+9", 9*60*60)
	in := time.Date(2026, 7, 15, 23, 30, 0, 0, loc) // 2026-07-15 14:30 UTC
	want := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	if got := monthStartUTC(in); !got.Equal(want) {
		t.Errorf("monthStartUTC(%v) = %v, want %v", in, got, want)
	}
}

// A route-only address carries player traffic and has NO server behind it:
// Core writes server_uuid:"" for every one, so the edge meters it under
// "owner:<userID>" instead. This is the Core half of that - without it the
// counter exists in Redis and matches no tenant, which collect skips silently.
func TestTrafficAggregator_RouteOnlyBilledToItsOwner(t *testing.T) {
	fs := &trafficFakeStore{
		owners: map[string]string{},
		routes: []store.CoreLinkRoute{
			{Domain: "a.eu.dylaris.com", OwnerID: "tenant-r"},
		},
	}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	mustHSet(t, rdb, "dylaris:traffic:edge:owner:tenant-r", map[string]interface{}{"rx": 400, "tx": 600})

	agg.runOnce(context.Background())

	if len(fs.addUsageCalls) != 1 {
		t.Fatalf("want exactly one usage row, got %+v", fs.addUsageCalls)
	}
	c := fs.addUsageCalls[0]
	if c.tenant != "tenant-r" || c.edge != 1000 {
		t.Errorf("got tenant=%q edge=%d, want tenant-r / 1000", c.tenant, c.edge)
	}
	// The seen marker has to carry the full subject, or the next tick re-bills
	// the same bytes against a marker written for a different key.
	assertRedisString(t, rdb, "dylaris:traffic:agg:seen:edge:owner:tenant-r", "1000")
}

// A tenant who bought ONLY route-only owns no server, so TenantServerOwners is
// empty for them. runOnce used to return on that emptiness, which meant the one
// product whose traffic was unmetered was also the one the aggregator refused
// to run for. Both halves had to change.
func TestTrafficAggregator_RouteOnlyTenantWithNoServers(t *testing.T) {
	fs := &trafficFakeStore{
		owners: map[string]string{},
		routes: []store.CoreLinkRoute{{Domain: "solo.eu.dylaris.com", OwnerID: "tenant-solo"}},
	}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	mustHSet(t, rdb, "dylaris:traffic:edge:owner:tenant-solo", map[string]interface{}{"rx": 7, "tx": 3})

	agg.runOnce(context.Background())

	if len(fs.addUsageCalls) != 1 || fs.addUsageCalls[0].tenant != "tenant-solo" {
		t.Fatalf("route-only-only tenant was not billed: %+v", fs.addUsageCalls)
	}
}

// A counter whose route has been deleted must not invent a row. Same rule the
// server side already had: resolve or skip, never guess the tenant from the key.
func TestTrafficAggregator_UnknownOwnerSubjectSkipped(t *testing.T) {
	fs := &trafficFakeStore{
		owners: map[string]string{"srv-1": "tenant-a"},
		routes: nil,
	}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	mustHSet(t, rdb, "dylaris:traffic:edge:owner:tenant-gone", map[string]interface{}{"rx": 5, "tx": 5})

	agg.runOnce(context.Background())

	for _, c := range fs.addUsageCalls {
		if c.tenant == "tenant-gone" {
			t.Fatalf("billed a subject with no route behind it: %+v", c)
		}
	}
}

// Both kinds in one tick land on one row for the same tenant, because the
// allowance is sold per ACCOUNT, not per subject.
func TestTrafficAggregator_ServerAndRouteOnlySumIntoOneRow(t *testing.T) {
	fs := &trafficFakeStore{
		owners: map[string]string{"srv-1": "tenant-a"},
		routes: []store.CoreLinkRoute{{Domain: "a.eu.dylaris.com", OwnerID: "tenant-a"}},
	}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-1", map[string]interface{}{"rx": 100, "tx": 100})
	mustHSet(t, rdb, "dylaris:traffic:edge:owner:tenant-a", map[string]interface{}{"rx": 50, "tx": 50})

	agg.runOnce(context.Background())

	if len(fs.addUsageCalls) != 1 {
		t.Fatalf("want one row for the tenant, got %+v", fs.addUsageCalls)
	}
	if got := fs.addUsageCalls[0].edge; got != 300 {
		t.Errorf("edge bytes = %d, want 300 (200 server + 100 route-only)", got)
	}
}

// regionBytes is the whole breakdown in one function: whatever it returns must
// sum to what sumByteFields returns, or the split does not add up to the bill.
func TestRegionBytes(t *testing.T) {
	tests := []struct {
		name   string
		fields map[string]string
		want   map[string]int64
	}{
		{
			name:   "tagged fields split by region",
			fields: map[string]string{"rx:eu-central": "100", "tx:eu-central": "200", "rx:ap-southeast": "5"},
			want:   map[string]int64{"eu-central": 300, "ap-southeast": 5},
		},
		{
			// An edge that predates region tagging. Its bytes are real and are
			// in the total, so they must appear in the breakdown too.
			name:   "untagged fields land in unknown",
			fields: map[string]string{"rx": "10", "tx": "20"},
			want:   map[string]int64{"unknown": 30},
		},
		{
			// What a rolling edge upgrade looks like: one edge tagged, one not,
			// writing into the same subject's hash.
			name:   "mixed shapes coexist",
			fields: map[string]string{"rx": "10", "rx:eu-central": "40", "tx:eu-central": "60"},
			want:   map[string]int64{"unknown": 10, "eu-central": 100},
		},
		{
			name:   "unparseable fields are ignored, not counted as zero regions",
			fields: map[string]string{"rx:eu-central": "7", "note": "hello"},
			want:   map[string]int64{"eu-central": 7},
		},
		{
			name:   "empty region falls back to unknown",
			fields: map[string]string{"rx:": "9"},
			want:   map[string]int64{"unknown": 9},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := regionBytes(tt.fields)
			if len(got) != len(tt.want) {
				t.Fatalf("regionBytes = %v, want %v", got, tt.want)
			}
			var sum int64
			for r, v := range tt.want {
				if got[r] != v {
					t.Errorf("region %q = %d, want %d", r, got[r], v)
				}
				sum += v
			}
			// The invariant the breakdown rests on.
			if total := sumByteFields(tt.fields); total != sum {
				t.Errorf("breakdown sums to %d but sumByteFields says %d - the split would not match the bill", sum, total)
			}
		})
	}
}

func TestTrafficAggregator_SplitsEdgeBytesByRegion(t *testing.T) {
	fs := &trafficFakeStore{owners: map[string]string{"srv-1": "tenant-a"}}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-1", map[string]interface{}{
		"rx:eu-central": 100, "tx:eu-central": 300, "rx:ap-southeast": 600,
	})

	agg.runOnce(context.Background())

	if len(fs.addUsageCalls) != 1 || fs.addUsageCalls[0].edge != 1000 {
		t.Fatalf("total row wrong: %+v", fs.addUsageCalls)
	}
	got := map[string]int64{}
	for _, c := range fs.addRegionCalls {
		got[c.region] += c.bytes
	}
	if got["eu-central"] != 400 || got["ap-southeast"] != 600 {
		t.Fatalf("region rows = %v, want eu-central 400 / ap-southeast 600", got)
	}
	var sum int64
	for _, v := range got {
		sum += v
	}
	if sum != fs.addUsageCalls[0].edge {
		t.Errorf("region rows sum to %d but the billed total is %d", sum, fs.addUsageCalls[0].edge)
	}
}

// The upgrade case, and the one that would have been a real defect: a subject
// already being counted has a total seen marker but no region markers yet.
// Treating the missing markers as deltas would post its entire historical
// counter into the breakdown on the first tick, so the split would claim
// hundreds of GB in a month whose bill moved by a few MB.
func TestTrafficAggregator_ExistingSubjectSeedsRegionsWithoutBilling(t *testing.T) {
	fs := &trafficFakeStore{owners: map[string]string{"srv-1": "tenant-a"}}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-1", map[string]interface{}{"rx:eu-central": 900, "tx:eu-central": 100})
	// This Core has billed this subject before, up to 950 bytes.
	mustSet(t, rdb, "dylaris:traffic:agg:seen:edge:srv-1", "950")

	agg.runOnce(context.Background())

	if len(fs.addUsageCalls) != 1 || fs.addUsageCalls[0].edge != 50 {
		t.Fatalf("total should have moved by 50, got %+v", fs.addUsageCalls)
	}
	if len(fs.addRegionCalls) != 0 {
		t.Fatalf("first tick must seed the region marker, not bill it: %+v", fs.addRegionCalls)
	}
	assertRedisString(t, rdb, "dylaris:traffic:agg:seen:edge:srv-1#eu-central", "1000")

	// Second tick: now it accumulates normally from the seeded point.
	fs.addRegionCalls = nil
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-1", map[string]interface{}{"rx:eu-central": 1200})
	agg.runOnce(context.Background())
	if len(fs.addRegionCalls) != 1 || fs.addRegionCalls[0].bytes != 300 {
		t.Fatalf("second tick should bill the 300 new bytes to the region, got %+v", fs.addRegionCalls)
	}
}

// A brand-new subject has no total marker either, so it must NOT be seeded -
// its first region delta is its full counter, exactly as the total does.
func TestTrafficAggregator_NewSubjectBillsRegionsImmediately(t *testing.T) {
	fs := &trafficFakeStore{owners: map[string]string{"srv-new": "tenant-a"}}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-new", map[string]interface{}{"rx:eu-central": 40, "tx:eu-central": 60})

	agg.runOnce(context.Background())

	if len(fs.addRegionCalls) != 1 || fs.addRegionCalls[0].region != "eu-central" || fs.addRegionCalls[0].bytes != 100 {
		t.Fatalf("new subject should bill its regions at once, got %+v", fs.addRegionCalls)
	}
}

// Overage is billed off the region cells, so a cell that cannot be written is
// a bill that cannot be written: the whole tick waits, markers included, and
// the next tick bills the delta exactly once.
func TestTrafficAggregator_RegionWriteFailureRetriesTheWholeTick(t *testing.T) {
	fs := &trafficFakeStore{
		owners:          map[string]string{"srv-1": "tenant-a"},
		addRegionErrFor: map[string]error{"eu-central": errors.New("boom")},
	}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-1", map[string]interface{}{"rx:eu-central": 500})

	agg.runOnce(context.Background())
	if fs.tickAttempts != 1 || len(fs.addUsageCalls) != 0 {
		t.Fatalf("a failed tick wrote %+v", fs.addUsageCalls)
	}
	if n, _ := rdb.Exists(context.Background(), "dylaris:traffic:agg:seen:edge:srv-1").Result(); n != 0 {
		t.Fatal("markers advanced for a tick that was not written; those bytes are never billed")
	}

	fs.addRegionErrFor = nil
	agg.runOnce(context.Background())
	agg.runOnce(context.Background())
	if len(fs.addUsageCalls) != 1 || fs.addUsageCalls[0].edge != 500 || len(fs.addRegionCalls) != 1 || fs.addRegionCalls[0].bytes != 500 {
		t.Fatalf("after recovery: totals %+v regions %+v, want 500 billed once to both", fs.addUsageCalls, fs.addRegionCalls)
	}
}

// The case that made the kind column necessary. A customer whose players
// connect through a US edge still has their file transfers carried by a relay
// near the node, and every relay is in eu-central today. One account, two
// regions, two costs - and before the split the second one had nowhere to land.
func TestTrafficAggregator_PlayerAndDataTrafficLandInDifferentRegions(t *testing.T) {
	fs := &trafficFakeStore{owners: map[string]string{"srv-1": "tenant-a"}}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-1", map[string]interface{}{"rx:us-east": 200, "tx:us-east": 800})
	mustHSet(t, rdb, "dylaris:traffic:relay:srv-1", map[string]interface{}{"up:eu-central": 30, "down:eu-central": 70})

	agg.runOnce(context.Background())

	if len(fs.addUsageCalls) != 1 {
		t.Fatalf("want one total row, got %+v", fs.addUsageCalls)
	}
	if got := fs.addUsageCalls[0]; got.edge != 1000 || got.relayBytes != 100 {
		t.Fatalf("total row = edge %d / relay %d, want 1000 / 100", got.edge, got.relayBytes)
	}

	type cell struct{ region, kind string }
	got := map[cell]int64{}
	for _, c := range fs.addRegionCalls {
		got[cell{c.region, c.kind}] += c.bytes
	}
	if got[cell{"us-east", "edge"}] != 1000 {
		t.Errorf("player traffic did not land in us-east: %v", got)
	}
	if got[cell{"eu-central", "relay"}] != 100 {
		t.Errorf("data traffic did not land in eu-central: %v", got)
	}
	if len(got) != 2 {
		t.Errorf("want exactly two cells, got %v", got)
	}
}

// Per kind, the breakdown must sum to the number that kind is billed on.
// Anything else means an allowance checked against the split would disagree
// with the invoice built from the total.
func TestTrafficAggregator_BreakdownSumsToTheTotalPerKind(t *testing.T) {
	fs := &trafficFakeStore{owners: map[string]string{"srv-1": "tenant-a", "srv-2": "tenant-a"}}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-1", map[string]interface{}{"rx:eu-central": 10, "tx:ap-southeast": 90})
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-2", map[string]interface{}{"rx": 400}) // untagged producer
	mustHSet(t, rdb, "dylaris:traffic:relay:srv-1", map[string]interface{}{"up:eu-central": 25})

	agg.runOnce(context.Background())

	perKind := map[string]int64{}
	for _, c := range fs.addRegionCalls {
		perKind[c.kind] += c.bytes
	}
	total := fs.addUsageCalls[0]
	if perKind["edge"] != total.edge {
		t.Errorf("edge breakdown sums to %d, billed total is %d", perKind["edge"], total.edge)
	}
	if perKind["relay"] != total.relayBytes {
		t.Errorf("relay breakdown sums to %d, billed total is %d", perKind["relay"], total.relayBytes)
	}
	// The untagged producer's bytes must be present, under "unknown".
	var unknown int64
	for _, c := range fs.addRegionCalls {
		if c.region == "unknown" {
			unknown += c.bytes
		}
	}
	if unknown != 400 {
		t.Errorf("untagged bytes = %d, want 400 under region \"unknown\"", unknown)
	}
}

// Same server, same region, both kinds. The seen marker has to carry the KIND
// as well as the subject and the region, or the relay's marker overwrites the
// edge's and the next tick recomputes both deltas against the wrong number -
// silently re-billing traffic that was already counted, or losing it.
func TestTrafficAggregator_SeenMarkersDoNotCollideAcrossKinds(t *testing.T) {
	fs := &trafficFakeStore{owners: map[string]string{"srv-1": "tenant-a"}}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-1", map[string]interface{}{"rx:eu-central": 1000})
	mustHSet(t, rdb, "dylaris:traffic:relay:srv-1", map[string]interface{}{"up:eu-central": 7})

	agg.runOnce(context.Background())

	first := map[string]int64{}
	for _, c := range fs.addRegionCalls {
		first[c.kind] += c.bytes
	}
	if first["edge"] != 1000 || first["relay"] != 7 {
		t.Fatalf("first tick = %v, want edge 1000 / relay 7", first)
	}

	// Second tick WITH movement. A collided marker only shows up here: with the
	// counters unchanged the total delta is zero and the regions are never
	// re-examined, so the collision hides behind the short-circuit.
	fs.addRegionCalls = nil
	fs.addUsageCalls = nil
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-1", map[string]interface{}{"rx:eu-central": 1500})
	mustHSet(t, rdb, "dylaris:traffic:relay:srv-1", map[string]interface{}{"up:eu-central": 9})

	agg.runOnce(context.Background())

	second := map[string]int64{}
	for _, c := range fs.addRegionCalls {
		second[c.kind] += c.bytes
	}
	total := fs.addUsageCalls[0]
	if second["edge"] != total.edge || second["relay"] != total.relayBytes {
		t.Fatalf("breakdown %v disagrees with the billed totals edge=%d relay=%d - the markers collided",
			second, total.edge, total.relayBytes)
	}
	if second["edge"] != 500 || second["relay"] != 2 {
		t.Errorf("second tick = %v, want edge 500 / relay 2", second)
	}
}

// A region that starts carrying traffic on a subject that was ALREADY being
// counted. Its marker is missing for the ordinary reason - the traffic is new -
// and it must be billed, not seeded away.
//
// This used to ask a per-SUBJECT question ("was this counted before regions?")
// once per region, so every region that appeared later lost its first delta and
// the breakdown fell permanently short of the total it breaks down.
func TestTrafficAggregator_ARegionAppearingLaterIsBilled(t *testing.T) {
	fs := &trafficFakeStore{owners: map[string]string{"srv-1": "tenant-a"}}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-1", map[string]interface{}{"rx:eu-central": 1000})
	agg.runOnce(context.Background())

	fs.addUsageCalls = nil
	fs.addRegionCalls = nil
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-1", map[string]interface{}{"rx:ap-southeast": 500})
	agg.runOnce(context.Background())

	if len(fs.addUsageCalls) != 1 || fs.addUsageCalls[0].edge != 500 {
		t.Fatalf("total should have moved by 500: %+v", fs.addUsageCalls)
	}
	var regionSum int64
	for _, c := range fs.addRegionCalls {
		regionSum += c.bytes
		if c.region != "ap-southeast" {
			t.Errorf("unexpected region billed: %+v", c)
		}
	}
	if regionSum != fs.addUsageCalls[0].edge {
		t.Errorf("breakdown = %d but the billed total moved by %d", regionSum, fs.addUsageCalls[0].edge)
	}
}

// A region that goes quiet while another keeps the counter hash alive must not
// lose its marker: the hash outlives the 30-day marker TTL only because the
// other region keeps writing, and an expired marker read as zero bills the
// quiet region's whole lifetime again - per region, which is what overage is
// charged on. The fix renews every marker the tick reads; this ages them and
// checks that one tick of traffic elsewhere puts them back to the full TTL.
func TestTrafficAggregator_QuietRegionKeepsItsMarkers(t *testing.T) {
	ctx := context.Background()
	fs := &trafficFakeStore{owners: map[string]string{"srv-1": "tenant-a"}}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-1", map[string]interface{}{"rx:eu-central": 1000, "rx:us-east": 100})
	agg.runOnce(ctx)

	quiet := "dylaris:traffic:agg:seen:edge:srv-1#eu-central"
	initKey := trafficRegionInitPrefix + store.TrafficKindEdge + ":srv-1"
	for _, k := range []string{quiet, initKey} {
		if err := rdb.Expire(ctx, k, time.Hour).Err(); err != nil {
			t.Fatal(err)
		}
	}
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-1", map[string]interface{}{"rx:us-east": 200}) // only us-east moves
	fs.addUsageCalls, fs.addRegionCalls = nil, nil
	agg.runOnce(ctx)

	for _, k := range []string{quiet, initKey} {
		if ttl := rdb.TTL(ctx, k).Val(); ttl < trafficSeenTTL-time.Minute {
			t.Errorf("%s TTL = %v after a tick that read it, want renewed to %v", k, ttl, trafficSeenTTL)
		}
	}
	for _, c := range fs.addRegionCalls {
		if c.region == "eu-central" {
			t.Errorf("the quiet region was billed: %+v", c)
		}
	}
}

// The seeding it replaces still has to happen exactly once, for a subject the
// aggregator was already counting before it knew about regions.
func TestTrafficAggregator_SeedsOnlyOnce(t *testing.T) {
	fs := &trafficFakeStore{owners: map[string]string{"srv-1": "tenant-a"}}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-1", map[string]interface{}{"rx:eu-central": 1000})
	mustSet(t, rdb, "dylaris:traffic:agg:seen:edge:srv-1", "950") // counted before regions existed

	agg.runOnce(context.Background())
	if len(fs.addRegionCalls) != 0 {
		t.Fatalf("the historical counter must be seeded, not billed: %+v", fs.addRegionCalls)
	}

	// From here on the subject is initialised, so a NEW region bills normally.
	fs.addUsageCalls = nil
	fs.addRegionCalls = nil
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-1", map[string]interface{}{"rx:us-east": 300})
	agg.runOnce(context.Background())
	if len(fs.addRegionCalls) != 1 || fs.addRegionCalls[0].region != "us-east" || fs.addRegionCalls[0].bytes != 300 {
		t.Fatalf("a region appearing after seeding must be billed: %+v", fs.addRegionCalls)
	}
}

// Which product moved the bytes, read off the counter subject.
//
// Nothing on the wire carries it: Core writes an "owner:<id>" subject for a
// route-only address because such a tenant has no server of ours to key on, and
// a bare server UUID for a server on a machine they own. That difference is the
// whole signal, which is why it is derived here and no producer changed.
func TestTrafficProductComesFromTheSubject(t *testing.T) {
	cases := []struct{ subject, want string }{
		{"owner:11111111-1111-1111-1111-111111111111", store.TrafficProductRoute},
		{"3f2b9c7e-0000-4444-8888-aaaaaaaaaaaa", store.TrafficProductBYON},
		{"", store.TrafficProductUnknown},
	}
	for _, c := range cases {
		if got := trafficProductOf(c.subject); got != c.want {
			t.Errorf("trafficProductOf(%q) = %q, want %q", c.subject, got, c.want)
		}
	}
}

// The breakdown row has to carry the product, and the two products must not
// collapse into one another.
//
// They share a (region, kind) cell - both are player traffic at the same edge -
// so before the product joined the cell key the upsert folded whichever arrived
// second onto the first row. That is not a missing split but a WRONG one: one
// product's bytes reported as the other's.
func TestTheBreakdownSeparatesTheTwoProducts(t *testing.T) {
	const owner = "11111111-1111-1111-1111-111111111111"
	fs := &trafficFakeStore{
		owners: map[string]string{"srv-a": owner},
		routes: []store.CoreLinkRoute{{Domain: "mine.example", OwnerID: owner}},
	}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-a", map[string]interface{}{"rx:eu-central": "5000000000"})
	mustHSet(t, rdb, "dylaris:traffic:edge:owner:"+owner, map[string]interface{}{"rx:eu-central": "3000000000"})

	agg.runOnce(context.Background())

	got := map[string]int64{}
	for _, c := range fs.addRegionCalls {
		if c.region != "eu-central" || c.kind != store.TrafficKindEdge {
			t.Fatalf("unexpected cell %s/%s", c.region, c.kind)
		}
		got[c.product] += c.bytes
	}
	want := map[string]int64{store.TrafficProductBYON: 5000000000, store.TrafficProductRoute: 3000000000}
	for product, wantBytes := range want {
		if got[product] != wantBytes {
			t.Errorf("product %q got %d bytes, want %d (rows: %+v)", product, got[product], wantBytes, fs.addRegionCalls)
		}
	}
	// And the bill still sees the sum of both, unchanged by the split.
	if len(fs.addUsageCalls) != 1 || fs.addUsageCalls[0].edge != 8000000000 {
		t.Errorf("the billing total is %+v, want one call of 8000000000 edge bytes", fs.addUsageCalls)
	}
}

// Only a missing marker is zero. A marker that could not be read was taken as
// 0, which billed the counter's whole life into this month a second time.
func TestTrafficAggregator_UnreadableSeenIsNotZero(t *testing.T) {
	fs := &trafficFakeStore{
		owners:      map[string]string{"srv-uuid-1": "tenant-a"},
		backupBytes: map[string]int64{},
	}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	ctx := context.Background()

	mustHSet(t, rdb, "dylaris:traffic:edge:srv-uuid-1", map[string]interface{}{"rx": "900000"})
	// A read that fails: the marker is not a string.
	mustHSet(t, rdb, "dylaris:traffic:agg:seen:edge:srv-uuid-1", map[string]interface{}{"x": "1"})

	agg.runOnce(ctx)

	if len(fs.addUsageCalls) != 0 {
		t.Fatalf("billed %+v from a marker that could not be read", fs.addUsageCalls)
	}
}

// A marker that is not a count says nothing about what was billed. Skipping it
// every tick billed the subject never again; it starts over from the counter.
func TestTrafficAggregator_ACorruptSeenStartsOver(t *testing.T) {
	fs := &trafficFakeStore{
		owners:      map[string]string{"srv-uuid-1": "tenant-a"},
		backupBytes: map[string]int64{},
	}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	ctx := context.Background()

	mustHSet(t, rdb, "dylaris:traffic:edge:srv-uuid-1", map[string]interface{}{"rx": "900000"})
	mustSet(t, rdb, "dylaris:traffic:agg:seen:edge:srv-uuid-1", "not-a-number")
	agg.runOnce(ctx)
	if len(fs.addUsageCalls) != 0 {
		t.Fatalf("billed %+v from a corrupt marker", fs.addUsageCalls)
	}

	mustHSet(t, rdb, "dylaris:traffic:edge:srv-uuid-1", map[string]interface{}{"rx": "900100"})
	agg.runOnce(ctx)
	if len(fs.addUsageCalls) != 1 || fs.addUsageCalls[0].edge != 100 {
		t.Fatalf("addUsageCalls = %+v, want the 100 bytes since", fs.addUsageCalls)
	}
}

func TestVoiceIsInTheBillAndInTheSubset(t *testing.T) {
	fs := &trafficFakeStore{owners: map[string]string{"srv-1": "tenant-a"}}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-1", map[string]interface{}{
		"rx:eu": 1000, "tx:eu": 1000, "vrx:eu": 200, "vtx:eu": 100,
	})

	agg.runOnce(context.Background())

	if len(fs.addUsageCalls) != 1 || fs.addUsageCalls[0].edge != 2300 {
		t.Fatalf("the bill must keep voice in edge bytes: %+v", fs.addUsageCalls)
	}
	if len(fs.addRegionCalls) != 1 || fs.addRegionCalls[0].region != "eu" || fs.addRegionCalls[0].kind != store.TrafficKindEdge || fs.addRegionCalls[0].bytes != 2300 {
		t.Fatalf("region cell must keep voice in its bytes: %+v", fs.addRegionCalls)
	}
	if len(fs.addVoiceCalls) != 1 || fs.addVoiceCalls[0].region != "eu" || fs.addVoiceCalls[0].kind != store.TrafficKindEdge || fs.addVoiceCalls[0].bytes != 300 {
		t.Fatalf("voice subset = %+v, want eu/edge 300", fs.addVoiceCalls)
	}
	assertRedisString(t, rdb, "dylaris:traffic:agg:seen:voice:srv-1#eu", "300")

	// Nothing new: no second subset write.
	fs.addVoiceCalls = nil
	agg.runOnce(context.Background())
	if len(fs.addVoiceCalls) != 0 {
		t.Fatalf("an unchanged counter wrote a voice subset: %+v", fs.addVoiceCalls)
	}
}

// A subject being seeded bills its region 0 this tick. Its voice marker is
// missing too (and bills in full by rule), so only the cap keeps the subset
// from claiming 300 bytes of a cell that grew by nothing.
func TestVoiceSubsetNeverExceedsTheRegionDelta(t *testing.T) {
	fs := &trafficFakeStore{owners: map[string]string{"srv-1": "tenant-a"}}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-1", map[string]interface{}{
		"rx:eu": 1000, "tx:eu": 1000, "vrx:eu": 200, "vtx:eu": 100,
	})
	mustSet(t, rdb, "dylaris:traffic:agg:seen:edge:srv-1", "2250")

	agg.runOnce(context.Background())
	if len(fs.addRegionCalls) != 0 || len(fs.addVoiceCalls) != 0 {
		t.Fatalf("tick 1 must seed: regions %+v voice %+v", fs.addRegionCalls, fs.addVoiceCalls)
	}
	assertRedisString(t, rdb, "dylaris:traffic:agg:seen:voice:srv-1#eu", "300")

	fs.addRegionCalls, fs.addVoiceCalls = nil, nil
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-1", map[string]interface{}{"rx:eu": 1050, "vrx:eu": 250})
	agg.runOnce(context.Background())
	if len(fs.addRegionCalls) != 1 || fs.addRegionCalls[0].bytes != 100 {
		t.Fatalf("tick 2 region = %+v, want 100", fs.addRegionCalls)
	}
	if len(fs.addVoiceCalls) != 1 || fs.addVoiceCalls[0].bytes != 50 {
		t.Fatalf("tick 2 voice = %+v, want 50", fs.addVoiceCalls)
	}
}

// A region cell that could not be written takes its voice subset with it (one
// transaction), so voice_bytes never runs ahead of the bytes it is part of.
func TestVoiceSubsetSkippedWhenItsRegionCellFailed(t *testing.T) {
	fs := &trafficFakeStore{
		owners:          map[string]string{"srv-1": "tenant-a"},
		addRegionErrFor: map[string]error{"eu": errors.New("db down")},
	}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-1", map[string]interface{}{"rx:eu": 1000, "vrx:eu": 200})

	agg.runOnce(context.Background())
	if len(fs.addVoiceCalls) != 0 || len(fs.addUsageCalls) != 0 {
		t.Fatalf("written for a failed region cell: totals %+v voice %+v", fs.addUsageCalls, fs.addVoiceCalls)
	}
	// Nothing written, nothing marked: the next tick retries all of it.
	if n, _ := rdb.Exists(context.Background(), "dylaris:traffic:agg:seen:voice:srv-1#eu").Result(); n != 0 {
		t.Fatal("the voice marker advanced for a tick that was not written")
	}
}

func TestVoiceCounterResetCountsCurrent(t *testing.T) {
	fs := &trafficFakeStore{owners: map[string]string{"srv-1": "tenant-a"}}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-1", map[string]interface{}{"rx:eu": 100, "vrx:eu": 40})
	mustSet(t, rdb, "dylaris:traffic:agg:seen:edge:srv-1", "5000")
	mustSet(t, rdb, "dylaris:traffic:agg:rinit:edge:srv-1", "1")
	mustSet(t, rdb, "dylaris:traffic:agg:seen:edge:srv-1#eu", "5000")
	mustSet(t, rdb, "dylaris:traffic:agg:seen:voice:srv-1#eu", "900")

	agg.runOnce(context.Background())

	if len(fs.addVoiceCalls) != 1 || fs.addVoiceCalls[0].bytes != 40 {
		t.Fatalf("voice after reset = %+v, want 40", fs.addVoiceCalls)
	}
	assertRedisString(t, rdb, "dylaris:traffic:agg:seen:voice:srv-1#eu", "40")
}

func TestRegionBytesStillCountsVoiceFields(t *testing.T) {
	fields := map[string]string{"rx:eu": "1000", "vrx:eu": "200", "vtx:eu": "100", "vrx:us": "7"}
	got := regionBytes(fields)
	if got["eu"] != 1300 || got["us"] != 7 {
		t.Fatalf("regionBytes = %v: voice must stay inside the region bytes", got)
	}
	v := voiceRegionBytes(fields)
	if len(v) != 2 || v["eu"] != 300 || v["us"] != 7 {
		t.Fatalf("voiceRegionBytes = %v, want eu 300 / us 7", v)
	}
}

// Player bytes moving while voice stays flat must still renew the voice marker,
// or it expires under a counter that does not and the next tick re-adds the
// lifetime voice bytes to the subset.
func TestVoiceMarkerRenewedWhileVoiceIsFlat(t *testing.T) {
	fs := &trafficFakeStore{owners: map[string]string{"srv-1": "tenant-a"}}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	ctx := context.Background()
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-1", map[string]interface{}{"rx:eu": 1100, "vrx:eu": 200, "vtx:eu": 100})
	mustSet(t, rdb, "dylaris:traffic:agg:seen:edge:srv-1", "1300")
	mustSet(t, rdb, "dylaris:traffic:agg:rinit:edge:srv-1", "1")
	mustSet(t, rdb, "dylaris:traffic:agg:seen:edge:srv-1#eu", "1300")
	const voiceKey = "dylaris:traffic:agg:seen:voice:srv-1#eu"
	if err := rdb.Set(ctx, voiceKey, "300", time.Hour).Err(); err != nil {
		t.Fatal(err)
	}

	agg.runOnce(ctx)

	if len(fs.addVoiceCalls) != 0 {
		t.Fatalf("flat voice wrote a subset: %+v", fs.addVoiceCalls)
	}
	if ttl := rdb.TTL(ctx, voiceKey).Val(); ttl <= time.Hour {
		t.Fatalf("voice marker TTL = %v, want renewed to %v", ttl, trafficSeenTTL)
	}
}

// The voice subset is written in the same tick: a failure holds the tick back
// whole, and the retry writes the subset with the bytes it belongs to.
func TestVoiceSubsetWriteFailureRetriesTheWholeTick(t *testing.T) {
	fs := &trafficFakeStore{
		owners:         map[string]string{"srv-1": "tenant-a"},
		addVoiceErrFor: map[string]error{"eu": errors.New("db down")},
	}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-1", map[string]interface{}{"rx:eu": 1000, "vrx:eu": 200})

	agg.runOnce(context.Background())
	if fs.tickAttempts != 1 || len(fs.addUsageCalls)+len(fs.addVoiceCalls) != 0 {
		t.Fatalf("a failed tick wrote totals %+v voice %+v", fs.addUsageCalls, fs.addVoiceCalls)
	}
	fs.addVoiceErrFor = nil
	agg.runOnce(context.Background())
	if len(fs.addVoiceCalls) != 1 || fs.addVoiceCalls[0].bytes != 200 {
		t.Fatalf("voice after recovery: %+v", fs.addVoiceCalls)
	}
	assertRedisString(t, rdb, "dylaris:traffic:agg:seen:edge:srv-1", "1200")
	assertRedisString(t, rdb, "dylaris:traffic:agg:seen:edge:srv-1#eu", "1200")
	assertRedisString(t, rdb, "dylaris:traffic:agg:seen:voice:srv-1#eu", "200")
}

// The data throttle evaluator reads these after every tick. dataUsage and
// dataLimit drive it; nothing set means no allowance, so nothing is throttled.
func (f *trafficFakeStore) GetTrafficUsageRegions(userID string, period time.Time) ([]store.RegionUsage, error) {
	return f.dataUsage[userID], nil
}
func (f *trafficFakeStore) GetTrafficLimit(scope, region, kind string) (*models.TrafficLimit, error) {
	if f.dataLimit != nil && kind == store.TrafficKindRelay && scope == "user_default" {
		return f.dataLimit, nil
	}
	if l := f.managedLimit[strings.TrimPrefix(scope, "user:")]; l != nil && region == TrafficRegionAny && kind == store.TrafficKindEdge {
		return l, nil
	}
	return nil, nil
}
func (f *trafficFakeStore) GetUserBilling(userID string) (*store.UserBilling, error) {
	if b := f.billing[userID]; b != nil {
		return b, nil
	}
	one := int64(1)
	return &store.UserBilling{UserID: userID, MaxNodes: &one}, nil
}
func (f *trafficFakeStore) GetUserDataBillingEnabled(userID string) (bool, error) {
	return f.dataConsent[userID], nil
}
func (f *trafficFakeStore) InsertNotification(n *models.Notification) (int64, error) {
	f.notifications = append(f.notifications, n.Title)
	f.noteBodies = append(f.noteBodies, n.Body)
	return 1, nil
}

func (f *trafficFakeStore) ListLinkRouteVoice() ([]store.LinkRouteVoice, error) { return f.voice, nil }

func (f *trafficFakeStore) ListBeamIssuerOwners() ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, k := range f.issuerKeys {
		if !seen[k.OwnerID] {
			seen[k.OwnerID] = true
			out = append(out, k.OwnerID)
		}
	}
	return out, nil
}
func (f *trafficFakeStore) ListBeamIssuerKeysByOwner(owner string) ([]models.BeamIssuerKey, error) {
	var out []models.BeamIssuerKey
	for _, k := range f.issuerKeys {
		if k.OwnerID == owner {
			out = append(out, k)
		}
	}
	return out, nil
}
func (f *trafficFakeStore) ListWarpAPIKeysByOwner(string) ([]store.WarpAPIKey, error) {
	return nil, nil
}
func (f *trafficFakeStore) GetTrafficUsage(userID string, period time.Time) (*store.TrafficUsage, error) {
	if u := f.usage[userID]; u != nil {
		return u, nil
	}
	return &store.TrafficUsage{UserID: userID, Period: period}, nil
}

// The grace pair mirrors the SQL: an UPDATE of an existing row, no-op otherwise.
func (f *trafficFakeStore) StartTrafficGrace(userID string, _ time.Time) (bool, error) {
	u := f.usage[userID]
	if u == nil || u.GraceSinceRelay != nil {
		return false, nil
	}
	since := u.ManagedRelayBytes
	u.GraceSinceRelay = &since
	return true, nil
}
func (f *trafficFakeStore) EndTrafficGrace(userID string, _ time.Time) (bool, error) {
	u := f.usage[userID]
	if u == nil || u.GraceSinceRelay == nil {
		return false, nil
	}
	u.GraceExcludedBytes += max(u.ManagedRelayBytes-*u.GraceSinceRelay, 0)
	u.GraceSinceRelay = nil
	return true, nil
}

// A route-only voice port meters under its own subject (LinkRouteVoiceSubject);
// those bytes are the route owner's route-only traffic like any other.
func TestTrafficAggregator_RouteVoiceBilledToTheRouteOwner(t *testing.T) {
	fs := &trafficFakeStore{
		owners: map[string]string{},
		routes: []store.CoreLinkRoute{{Domain: "a.eu.dylaris.com", OwnerID: "tenant-r"}},
		voice:  []store.LinkRouteVoice{{Domain: "a.eu.dylaris.com", OwnerID: "tenant-r"}},
	}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	subject := LinkRouteVoiceSubject("tenant-r", "a.eu.dylaris.com")
	mustHSet(t, rdb, "dylaris:traffic:edge:"+subject, map[string]interface{}{"vrx:eu-central": 400, "vtx:eu-central": 600})

	agg.runOnce(context.Background())

	if len(fs.addUsageCalls) != 1 || fs.addUsageCalls[0].tenant != "tenant-r" || fs.addUsageCalls[0].edge != 1000 {
		t.Fatalf("want one row tenant-r / 1000, got %+v", fs.addUsageCalls)
	}
	if got := trafficProductOf(subject); got != store.TrafficProductRoute {
		t.Errorf("product of %q = %q, want %q", subject, got, store.TrafficProductRoute)
	}
}

// Java, voice and Bedrock fields share one hash. The bill is the sum of all of
// them; each subset reads only its own pair.
func TestBedrockIsInTheBillAndInItsOwnSubset(t *testing.T) {
	fs := &trafficFakeStore{owners: map[string]string{"srv-1": "tenant-a"}}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-1", map[string]interface{}{
		"rx:eu": 1000, "tx:eu": 1000, "vrx:eu": 200, "vtx:eu": 100, "brx:eu": 40, "btx:eu": 60,
	})

	agg.runOnce(context.Background())

	if len(fs.addUsageCalls) != 1 || fs.addUsageCalls[0].edge != 2400 {
		t.Fatalf("the bill must be the sum of every field: %+v", fs.addUsageCalls)
	}
	if len(fs.addRegionCalls) != 1 || fs.addRegionCalls[0].bytes != 2400 {
		t.Fatalf("region cell must keep both subsets in its bytes: %+v", fs.addRegionCalls)
	}
	if len(fs.addVoiceCalls) != 1 || fs.addVoiceCalls[0].bytes != 300 {
		t.Fatalf("voice subset = %+v, want 300 (vrx+vtx only)", fs.addVoiceCalls)
	}
	if len(fs.addBedrockCalls) != 1 || fs.addBedrockCalls[0].region != "eu" || fs.addBedrockCalls[0].bytes != 100 {
		t.Fatalf("bedrock subset = %+v, want eu 100 (brx+btx only)", fs.addBedrockCalls)
	}
	assertRedisString(t, rdb, "dylaris:traffic:agg:seen:bedrock:srv-1#eu", "100")

	// A second tick with nothing new adds nothing; with 5 new bytes adds 5.
	fs.addBedrockCalls = nil
	agg.runOnce(context.Background())
	if len(fs.addBedrockCalls) != 0 {
		t.Fatalf("an unchanged counter wrote a bedrock subset: %+v", fs.addBedrockCalls)
	}
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-1", map[string]interface{}{"brx:eu": 45})
	agg.runOnce(context.Background())
	if len(fs.addBedrockCalls) != 1 || fs.addBedrockCalls[0].bytes != 5 {
		t.Fatalf("bedrock delta = %+v, want 5", fs.addBedrockCalls)
	}
}

// Bedrock marker renewed while Bedrock is flat and Java moves: the region-seen
// pitfall (a marker expiring under a hash another family keeps alive).
func TestBedrockMarkerRenewedWhileBedrockIsFlat(t *testing.T) {
	fs := &trafficFakeStore{owners: map[string]string{"srv-1": "tenant-a"}}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	ctx := context.Background()
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-1", map[string]interface{}{"rx:eu": 1000, "brx:eu": 50})
	agg.runOnce(ctx)
	const key = "dylaris:traffic:agg:seen:bedrock:srv-1#eu"
	if err := rdb.Expire(ctx, key, time.Hour).Err(); err != nil {
		t.Fatal(err)
	}
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-1", map[string]interface{}{"rx:eu": 2000})
	agg.runOnce(ctx)
	if ttl := rdb.TTL(ctx, key).Val(); ttl <= time.Hour {
		t.Fatalf("bedrock marker TTL = %v, want renewed", ttl)
	}
}

func TestBedrockRegionBytesSplit(t *testing.T) {
	fields := map[string]string{"rx:eu": "1000", "vrx:eu": "200", "brx:eu": "40", "btx:eu": "60", "btx:us": "7", "brx": "9", "brx:": "3"}
	got := bedrockRegionBytes(fields)
	if len(got) != 3 || got["eu"] != 100 || got["us"] != 7 || got[regionUnknown] != 3 {
		t.Fatalf("bedrockRegionBytes = %v, want eu 100 / us 7 / unknown 3", got)
	}
	if v := voiceRegionBytes(fields); len(v) != 1 || v["eu"] != 200 {
		t.Fatalf("voiceRegionBytes = %v, want eu 200 only", v)
	}
	if r := regionBytes(fields); r["eu"] != 1300 {
		t.Fatalf("regionBytes = %v: eu must keep every family", r)
	}
}

// Skew: both subset markers are lost while the region marker survives, so each
// subset alone would claim more than the region billed this tick. Together they
// must not exceed it, and voice keeps its share first.
func TestSubsetsTogetherNeverExceedTheRegionDelta(t *testing.T) {
	fs := &trafficFakeStore{owners: map[string]string{"srv-1": "tenant-a"}}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	ctx := context.Background()
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-1", map[string]interface{}{"rx:eu": 1000, "vrx:eu": 90, "brx:eu": 80})
	agg.runOnce(ctx) // first tick bills in full and writes every marker
	if err := rdb.Del(ctx, "dylaris:traffic:agg:seen:voice:srv-1#eu", "dylaris:traffic:agg:seen:bedrock:srv-1#eu").Err(); err != nil {
		t.Fatal(err)
	}
	// The table holds the markers now, so that is where the skew has to be made.
	delete(fs.seen, "dylaris:traffic:agg:seen:voice:srv-1#eu")
	delete(fs.seen, "dylaris:traffic:agg:seen:bedrock:srv-1#eu")
	fs.addRegionCalls, fs.addVoiceCalls, fs.addBedrockCalls = nil, nil, nil

	mustHSet(t, rdb, "dylaris:traffic:edge:srv-1", map[string]interface{}{"rx:eu": 1060}) // +60 billed
	agg.runOnce(ctx)
	if len(fs.addRegionCalls) != 1 || fs.addRegionCalls[0].bytes != 60 {
		t.Fatalf("region = %+v, want 60", fs.addRegionCalls)
	}
	if len(fs.addVoiceCalls) != 1 || fs.addVoiceCalls[0].bytes != 60 {
		t.Fatalf("voice = %+v, want 60 (capped at the region delta)", fs.addVoiceCalls)
	}
	if len(fs.addBedrockCalls) != 0 {
		t.Fatalf("bedrock = %+v, want nothing: voice used the whole delta", fs.addBedrockCalls)
	}
}

func TestBedrockGetsWhatVoiceLeft(t *testing.T) {
	fs := &trafficFakeStore{owners: map[string]string{"srv-1": "tenant-a"}}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	ctx := context.Background()
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-1", map[string]interface{}{"rx:eu": 1000, "vrx:eu": 30, "brx:eu": 80})
	agg.runOnce(ctx)
	rdb.Del(ctx, "dylaris:traffic:agg:seen:voice:srv-1#eu", "dylaris:traffic:agg:seen:bedrock:srv-1#eu")
	// The table holds the markers now, so that is where the skew has to be made.
	delete(fs.seen, "dylaris:traffic:agg:seen:voice:srv-1#eu")
	delete(fs.seen, "dylaris:traffic:agg:seen:bedrock:srv-1#eu")
	fs.addRegionCalls, fs.addVoiceCalls, fs.addBedrockCalls = nil, nil, nil

	mustHSet(t, rdb, "dylaris:traffic:edge:srv-1", map[string]interface{}{"rx:eu": 1060})
	agg.runOnce(ctx)
	if len(fs.addVoiceCalls) != 1 || fs.addVoiceCalls[0].bytes != 30 || len(fs.addBedrockCalls) != 1 || fs.addBedrockCalls[0].bytes != 30 {
		t.Fatalf("voice %+v bedrock %+v, want 30 and 30 (60 minus voice)", fs.addVoiceCalls, fs.addBedrockCalls)
	}
}

// The gap-analysis reproduction (managed gateway stage 5, M1): 1,000 bytes in a
// counter, the Redis markers lost between two ticks, and the second tick used
// to commit the same 1,000 bytes again.
func TestTrafficAggregator_MarkerLostInRedisDoesNotRecount(t *testing.T) {
	fs := &trafficFakeStore{owners: map[string]string{"srv-uuid-1": "tenant-a"}, backupBytes: map[string]int64{}}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	ctx := context.Background()
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-uuid-1", map[string]interface{}{"rx:eu": "600", "tx:eu": "400"})

	agg.runOnce(ctx)
	keys, err := rdb.Keys(ctx, "dylaris:traffic:agg:*").Result()
	if err != nil || len(keys) == 0 {
		t.Fatalf("no legacy markers written to delete (%v)", err)
	}
	if err := rdb.Del(ctx, keys...).Err(); err != nil {
		t.Fatal(err)
	}
	agg.runOnce(ctx)

	var edge, region int64
	for _, c := range fs.addUsageCalls {
		edge += c.edge
	}
	for _, c := range fs.addRegionCalls {
		region += c.bytes
	}
	if edge != 1000 || region != 1000 {
		t.Fatalf("committed %d total and %d in region cells after the markers were lost, want 1000 each", edge, region)
	}
}

// The other way to the same defect: the usage is committed and Core dies
// before any Redis marker is written. The next leader starts with the same
// counter and no Redis markers at all.
func TestTrafficAggregator_CrashBetweenCommitAndMarkerDoesNotRecount(t *testing.T) {
	fs := &trafficFakeStore{owners: map[string]string{"srv-uuid-1": "tenant-a"}, backupBytes: map[string]int64{}}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	ctx := context.Background()
	counter := map[string]interface{}{"rx:eu": "1000"}
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-uuid-1", counter)
	agg.runOnce(ctx)

	next, rdb2 := newTrafficAggregatorTest(t, fs, true)
	mustHSet(t, rdb2, "dylaris:traffic:edge:srv-uuid-1", counter)
	next.runOnce(ctx)

	if len(fs.addUsageCalls) != 1 || fs.addUsageCalls[0].edge != 1000 {
		t.Fatalf("usage calls %+v, want the 1000 bytes once", fs.addUsageCalls)
	}
}

// A Core taking over from one that kept its markers in Redis finds an empty
// table. It must continue from the Redis markers: reading "not in the table"
// as "never billed" would bill every counter's whole life on the first tick.
func TestTrafficAggregator_SeenFallsBackToLegacyRedisMarker(t *testing.T) {
	fs := &trafficFakeStore{owners: map[string]string{"srv-uuid-1": "tenant-a"}, backupBytes: map[string]int64{}}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	ctx := context.Background()
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-uuid-1", map[string]interface{}{"rx:eu": "1000"})
	mustSet(t, rdb, "dylaris:traffic:agg:seen:edge:srv-uuid-1", "700")
	mustSet(t, rdb, "dylaris:traffic:agg:seen:edge:srv-uuid-1#eu", "700")
	mustSet(t, rdb, "dylaris:traffic:agg:rinit:edge:srv-uuid-1", "1")

	agg.runOnce(ctx)

	if len(fs.addUsageCalls) != 1 || fs.addUsageCalls[0].edge != 300 {
		t.Fatalf("usage calls %+v, want one of 300", fs.addUsageCalls)
	}
	if len(fs.addRegionCalls) != 1 || fs.addRegionCalls[0].bytes != 300 {
		t.Fatalf("region calls %+v, want one of 300 (a known subject is billed, not seeded)", fs.addRegionCalls)
	}
	for key, want := range map[string]int64{
		"dylaris:traffic:agg:seen:edge:srv-uuid-1":    1000,
		"dylaris:traffic:agg:seen:edge:srv-uuid-1#eu": 1000,
		"dylaris:traffic:agg:rinit:edge:srv-uuid-1":   1,
	} {
		if got, ok := fs.seen[key]; !ok || got != want {
			t.Errorf("table marker %s = %d (present %v), want %d", key, got, ok, want)
		}
	}
}

// A Core one release older reads only Redis. While one can still take over
// (a rollback, the other replica mid-deploy) the Redis copy has to be current.
func TestTrafficAggregator_TickStillWritesLegacyRedisMarkers(t *testing.T) {
	fs := &trafficFakeStore{owners: map[string]string{"srv-uuid-1": "tenant-a"}, backupBytes: map[string]int64{}}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-uuid-1", map[string]interface{}{"rx:eu": "1000"})

	agg.runOnce(context.Background())

	if len(fs.seen) == 0 {
		t.Fatal("no table markers written")
	}
	for key, val := range fs.seen {
		assertRedisString(t, rdb, key, strconv.FormatInt(val, 10))
	}
}

// Redis flushed, table kept: the counter starts again below its marker. That
// is a reset, and the new counter is billed once from zero.
func TestTrafficAggregator_RedisFlushCountsNewCounterOnce(t *testing.T) {
	fs := &trafficFakeStore{
		owners: map[string]string{"srv-uuid-1": "tenant-a"}, backupBytes: map[string]int64{},
		seen: map[string]int64{
			"dylaris:traffic:agg:seen:edge:srv-uuid-1":    1000,
			"dylaris:traffic:agg:seen:edge:srv-uuid-1#eu": 1000,
			"dylaris:traffic:agg:rinit:edge:srv-uuid-1":   1,
		},
	}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	ctx := context.Background()
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-uuid-1", map[string]interface{}{"rx:eu": "200"})

	agg.runOnce(ctx)
	agg.runOnce(ctx)

	if len(fs.addUsageCalls) != 1 || fs.addUsageCalls[0].edge != 200 {
		t.Fatalf("usage calls %+v, want the new counter's 200 once", fs.addUsageCalls)
	}
	if got := fs.seen["dylaris:traffic:agg:seen:edge:srv-uuid-1"]; got != 200 {
		t.Fatalf("marker = %d, want 200", got)
	}
}

// Markers that cannot be read are not markers that say zero.
func TestTrafficAggregator_UnreadableMarkerTableSkipsTheTick(t *testing.T) {
	fs := &trafficFakeStore{
		owners: map[string]string{"srv-uuid-1": "tenant-a"}, backupBytes: map[string]int64{},
		loadSeenErr: errors.New("db down"),
	}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-uuid-1", map[string]interface{}{"rx:eu": "1000"})

	agg.runOnce(context.Background())

	if fs.tickAttempts != 0 {
		t.Fatalf("%d ticks attempted without markers, want 0", fs.tickAttempts)
	}
}

// A failed tick moves neither copy of the markers.
func TestTrafficAggregator_FailedTickLeavesTableMarkers(t *testing.T) {
	fs := &trafficFakeStore{
		owners: map[string]string{"srv-uuid-1": "tenant-a"}, backupBytes: map[string]int64{},
		addUsageErrFor: map[string]error{"tenant-a": errors.New("db down")},
		seen:           map[string]int64{"dylaris:traffic:agg:seen:edge:srv-uuid-1": 200},
	}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-uuid-1", map[string]interface{}{"rx:eu": "1000"})

	agg.runOnce(context.Background())

	if got := fs.seen["dylaris:traffic:agg:seen:edge:srv-uuid-1"]; got != 200 || len(fs.seen) != 1 {
		t.Fatalf("table markers after a failed tick: %v, want only the old 200", fs.seen)
	}
}

// The deploy the first version of the table markers got wrong: this Core
// bills, a Core one release older takes over and bills further (moving only
// the Redis marker), then this Core is back. Its own table marker is the older
// one now, and trusting it billed the older Core's bytes a second time.
func TestTrafficAggregator_OlderCoreBilledInBetween(t *testing.T) {
	fs := &trafficFakeStore{owners: map[string]string{"srv-uuid-1": "tenant-a"}, backupBytes: map[string]int64{}}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	ctx := context.Background()
	counter := "dylaris:traffic:edge:srv-uuid-1"
	mustHSet(t, rdb, counter, map[string]interface{}{"rx:eu": "1200"})
	agg.runOnce(ctx) // this Core: 1200

	// The older Core: counter at 1500, it bills 300 and moves Redis only.
	mustHSet(t, rdb, counter, map[string]interface{}{"rx:eu": "1500"})
	mustSet(t, rdb, "dylaris:traffic:agg:seen:edge:srv-uuid-1", "1500")
	mustSet(t, rdb, "dylaris:traffic:agg:seen:edge:srv-uuid-1#eu", "1500")

	mustHSet(t, rdb, counter, map[string]interface{}{"rx:eu": "1600"})
	fs.addUsageCalls, fs.addRegionCalls = nil, nil
	agg.runOnce(ctx)

	if len(fs.addUsageCalls) != 1 || fs.addUsageCalls[0].edge != 100 {
		t.Fatalf("usage calls %+v, want 100: the 300 in between were billed by the older Core", fs.addUsageCalls)
	}
	if len(fs.addRegionCalls) != 1 || fs.addRegionCalls[0].bytes != 100 {
		t.Fatalf("region calls %+v, want 100", fs.addRegionCalls)
	}
}

// The same handover across a counter reset: the older Core billed the new
// counter up to 200, so its marker is the LOWER one, and the table's 1000
// describes a counter that no longer exists.
func TestTrafficAggregator_OlderCoreBilledAfterACounterReset(t *testing.T) {
	fs := &trafficFakeStore{
		owners: map[string]string{"srv-uuid-1": "tenant-a"}, backupBytes: map[string]int64{},
		seen: map[string]int64{
			"dylaris:traffic:agg:seen:edge:srv-uuid-1":    1000,
			"dylaris:traffic:agg:seen:edge:srv-uuid-1#eu": 1000,
			"dylaris:traffic:agg:rinit:edge:srv-uuid-1":   1,
		},
	}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-uuid-1", map[string]interface{}{"rx:eu": "300"})
	mustSet(t, rdb, "dylaris:traffic:agg:seen:edge:srv-uuid-1", "200")
	mustSet(t, rdb, "dylaris:traffic:agg:seen:edge:srv-uuid-1#eu", "200")

	agg.runOnce(context.Background())

	if len(fs.addUsageCalls) != 1 || fs.addUsageCalls[0].edge != 100 {
		t.Fatalf("usage calls %+v, want 100 (300 minus the 200 the older Core billed)", fs.addUsageCalls)
	}
}

// A Redis mirror that is behind the table is a mirror write that failed: the
// table is the truth and nothing is billed again.
func TestTrafficAggregator_StaleRedisMirrorIsNotBelieved(t *testing.T) {
	fs := &trafficFakeStore{
		owners: map[string]string{"srv-uuid-1": "tenant-a"}, backupBytes: map[string]int64{},
		seen: map[string]int64{
			"dylaris:traffic:agg:seen:edge:srv-uuid-1":    1000,
			"dylaris:traffic:agg:seen:edge:srv-uuid-1#eu": 1000,
			"dylaris:traffic:agg:rinit:edge:srv-uuid-1":   1,
		},
	}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-uuid-1", map[string]interface{}{"rx:eu": "1000"})
	mustSet(t, rdb, "dylaris:traffic:agg:seen:edge:srv-uuid-1", "700")
	mustSet(t, rdb, "dylaris:traffic:agg:seen:edge:srv-uuid-1#eu", "700")

	agg.runOnce(context.Background())

	if len(fs.addUsageCalls) != 0 {
		t.Fatalf("usage calls %+v, want none: the table says all 1000 are billed", fs.addUsageCalls)
	}
}

// A region marker that is not a number starts over instead of leaving its
// region unbilled for good.
func TestTrafficAggregator_CorruptRegionMarkerStartsOver(t *testing.T) {
	fs := &trafficFakeStore{owners: map[string]string{"srv-uuid-1": "tenant-a"}, backupBytes: map[string]int64{}}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	ctx := context.Background()
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-uuid-1", map[string]interface{}{"rx:eu": "1000"})
	mustSet(t, rdb, "dylaris:traffic:agg:seen:edge:srv-uuid-1", "900")
	mustSet(t, rdb, "dylaris:traffic:agg:rinit:edge:srv-uuid-1", "1")
	mustSet(t, rdb, "dylaris:traffic:agg:seen:edge:srv-uuid-1#eu", "garbage")

	agg.runOnce(ctx)
	if got := fs.seen["dylaris:traffic:agg:seen:edge:srv-uuid-1#eu"]; got != 1000 {
		t.Fatalf("region marker = %d, want restarted at 1000", got)
	}
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-uuid-1", map[string]interface{}{"rx:eu": "1050"})
	fs.addRegionCalls = nil
	agg.runOnce(ctx)
	if len(fs.addRegionCalls) != 1 || fs.addRegionCalls[0].bytes != 50 {
		t.Fatalf("region calls %+v, want 50 after the restart", fs.addRegionCalls)
	}
}

// dupScanHook makes every SCAN page carry its keys twice, which Redis allows
// (a rehash between cursor calls).
type dupScanHook struct{}

func (dupScanHook) DialHook(next redis.DialHook) redis.DialHook { return next }
func (dupScanHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}
func (dupScanHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		err := next(ctx, cmd)
		if sc, ok := cmd.(*redis.ScanCmd); ok && err == nil {
			keys, cursor := sc.Val()
			sc.SetVal(append(keys, keys...), cursor)
		}
		return err
	}
}

// A key SCAN returns twice in one pass is billed once.
func TestTrafficAggregator_ScanDuplicatesBilledOnce(t *testing.T) {
	fs := &trafficFakeStore{owners: map[string]string{"srv-1": "tenant-a"}, backupBytes: map[string]int64{}}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	mustHSet(t, rdb, "dylaris:traffic:edge:srv-1", map[string]interface{}{"rx:eu": "1000"})
	rdb.AddHook(dupScanHook{})
	agg.runOnce(context.Background())
	if len(fs.addUsageCalls) != 1 || fs.addUsageCalls[0].edge != 1000 {
		t.Fatalf("usage = %+v, want one tick of 1000", fs.addUsageCalls)
	}
	for _, c := range fs.addRegionCalls {
		if c.bytes != 1000 {
			t.Errorf("region cell %+v, want 1000", c)
		}
	}
}

// A platform-hosted server moving onto its owner's machine starts billing
// from the move: its counters' platform-era bytes are seeded, not billed.
func TestSeedTrafficMarkersBillsOnlyTrafficAfterTheMove(t *testing.T) {
	fs := &trafficFakeStore{owners: map[string]string{}, backupBytes: map[string]int64{}}
	agg, rdb := newTrafficAggregatorTest(t, fs, true)
	ctx := context.Background()
	edge, relay := "dylaris:traffic:edge:srv-1", "dylaris:traffic:relay:srv-1"
	mustHSet(t, rdb, edge, map[string]interface{}{"rx:eu": "5000", "vrx:eu": "300", "brx:eu": "200"})
	mustHSet(t, rdb, relay, map[string]interface{}{"up:eu": "700"})

	if err := SeedTrafficMarkers(ctx, fs, rdb, "srv-1"); err != nil {
		t.Fatal(err)
	}
	fs.owners["srv-1"] = "tenant-a" // the cutover
	rdb.HIncrBy(ctx, edge, "rx:eu", 40)
	rdb.HIncrBy(ctx, edge, "vrx:eu", 10)
	rdb.HIncrBy(ctx, relay, "up:eu", 5)
	agg.runOnce(ctx)

	if len(fs.addUsageCalls) != 1 || fs.addUsageCalls[0].edge != 50 || fs.addUsageCalls[0].relayBytes != 5 {
		t.Fatalf("usage = %+v, want edge=50 relay=5", fs.addUsageCalls)
	}
	for _, c := range fs.addRegionCalls {
		if (c.kind == store.TrafficKindEdge && c.bytes != 50) || (c.kind == store.TrafficKindRelay && c.bytes != 5) {
			t.Errorf("region cell %+v billed platform-era bytes", c)
		}
	}
	for _, c := range fs.addVoiceCalls {
		if c.bytes != 10 {
			t.Errorf("voice cell %+v, want 10", c)
		}
	}
	if len(fs.addBedrockCalls) != 0 {
		t.Errorf("bedrock cells %+v, want none", fs.addBedrockCalls)
	}
}

// While tenancy is off nothing is billed, and switching it on does not charge
// what moved meanwhile. A flag that cannot be read is not "off": its bytes stay
// due.
func TestTrafficAggregator_TenancyOffIsNotBilledLater(t *testing.T) {
	for _, c := range []struct {
		name    string
		readErr bool
		want    int64
	}{
		{"off", false, 40},
		{"unreadable", true, 5040},
	} {
		t.Run(c.name, func(t *testing.T) {
			fs := &trafficFakeStore{owners: map[string]string{"srv-1": "tenant-a"}, backupBytes: map[string]int64{}}
			agg, rdb := newTrafficAggregatorTest(t, fs, false)
			edge := "dylaris:traffic:edge:srv-1"
			mustHSet(t, rdb, edge, map[string]interface{}{"rx:eu": "5000"})
			if c.readErr {
				fs.settingErr = errors.New("db down")
			}
			agg.runOnce(context.Background())
			if len(fs.addUsageCalls) != 0 {
				t.Fatalf("billed %+v while tenancy is off", fs.addUsageCalls)
			}
			fs.settingErr = nil
			fs.settings["feature_byon_enabled"] = "true"
			rdb.HIncrBy(context.Background(), edge, "rx:eu", 40)
			agg.runOnce(context.Background())
			if len(fs.addUsageCalls) != 1 || fs.addUsageCalls[0].edge != c.want {
				t.Errorf("usage = %+v, want edge=%d", fs.addUsageCalls, c.want)
			}
		})
	}
}
