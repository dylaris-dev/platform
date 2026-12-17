package services

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"dylaris-core/models"
	"dylaris-core/store"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/redis/go-redis/v9"
)

// The settings a node reads out of Redis are owned by the database and only
// distributed through Redis. They were written once at Core startup (the mode
// keys) and once per admin save (the placement keys), with no TTL and nothing
// re-asserting them, in a Redis that runs without persistence.
//
// The node's 30s re-read does not cover that: loadModesFromRedis overwrites a
// mode only on a successful non-empty GET, so a lost key leaves a running node
// on its last value and a restarting node on its compiled defaults - ip_port
// routing on a gateway-routed platform, with nothing in the logs.

// settingsStub serves GetSetting from a map; every other Store method is
// unreachable in these tests.
type settingsStub struct {
	store.Store
	values map[string]string
	errs   map[string]error // GetSetting fails with this for the key
	nodes  []models.Node
}

func (s *settingsStub) ListNodes() ([]models.Node, error) { return s.nodes, nil }

func (s *settingsStub) SetSetting(key, value string) error {
	if s.values == nil {
		s.values = map[string]string{}
	}
	s.values[key] = value
	return nil
}

func (s *settingsStub) GetSetting(key string) (string, error) {
	if err := s.errs[key]; err != nil {
		return "", err
	}
	v, ok := s.values[key]
	if !ok {
		return "", sql.ErrNoRows // what the real store answers for a missing row
	}
	return v, nil
}

func TestNodeModePublisherRepublishesAfterRedisLostTheKeys(t *testing.T) {
	rdb := newQueueTestRedis(t)
	ctx := context.Background()
	st := &settingsStub{values: map[string]string{
		"routing_mode":             "gateway",
		"file_access_mode":         "beam",
		"placement.port_mode":      "random",
		"placement.container_port": "25577",
	}}
	p := NewNodeModePublisher(st, rdb)

	p.Publish(ctx)
	if err := rdb.FlushAll(ctx).Err(); err != nil { // what a Redis restart does
		t.Fatalf("flush: %v", err)
	}
	p.Publish(ctx) // the ticker's next tick

	want := map[string]string{
		"dylaris:routing_mode":             "gateway",
		"dylaris:file_access_mode":         "beam",
		"dylaris:placement:port_mode":      "random",
		"dylaris:placement:container_port": "25577",
	}
	for key, exp := range want {
		got, err := rdb.Get(ctx, key).Result()
		if err != nil {
			t.Errorf("%s absent after republish (%v): a node restarting now would use its compiled default", key, err)
			continue
		}
		if got != exp {
			t.Errorf("%s: got %q, want %q", key, got, exp)
		}
	}
}

// The two mode keys are written even when the database has nothing, so a value
// left behind by a previous install cannot survive. That was the reason the
// original startup write gave, and it has to keep holding.
func TestNodeModePublisherWritesModeDefaultsOverStaleValues(t *testing.T) {
	rdb := newQueueTestRedis(t)
	ctx := context.Background()

	if err := rdb.Set(ctx, "dylaris:routing_mode", "gateway", 0).Err(); err != nil {
		t.Fatalf("seed stale value: %v", err)
	}
	NewNodeModePublisher(&settingsStub{values: map[string]string{}}, rdb).Publish(ctx)

	if v, _ := rdb.Get(ctx, "dylaris:routing_mode").Result(); v != "ip_port" {
		t.Errorf("stale routing_mode survived: got %q, want ip_port", v)
	}
	if v, _ := rdb.Get(ctx, "dylaris:file_access_mode").Result(); v != "sftp" {
		t.Errorf("file_access_mode: got %q, want sftp", v)
	}
}

// A settings read that fails (database or pgbouncer down) is not "never
// saved": publishing the defaults then would flip a gateway+beam fleet to
// ip_port + sftp for the length of the outage. The last good value must stand.
func TestNodeModePublisherKeepsModesOnReadError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want map[string]string
	}{
		{"read error keeps last value", errors.New("pgbouncer: connection refused"),
			map[string]string{"dylaris:routing_mode": "gateway", "dylaris:file_access_mode": "beam"}},
		{"NULL row is never saved", store.ErrSettingNull,
			map[string]string{"dylaris:routing_mode": "ip_port", "dylaris:file_access_mode": "sftp"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rdb := newQueueTestRedis(t)
			ctx := context.Background()
			rdb.Set(ctx, "dylaris:routing_mode", "gateway", 0)
			rdb.Set(ctx, "dylaris:file_access_mode", "beam", 0)
			st := &settingsStub{errs: map[string]error{"routing_mode": tc.err, "file_access_mode": tc.err}}
			NewNodeModePublisher(st, rdb).Publish(ctx)
			for key, exp := range tc.want {
				if got, _ := rdb.Get(ctx, key).Result(); got != exp {
					t.Errorf("%s: got %q, want %q", key, got, exp)
				}
			}
		})
	}
}

// An unsaved placement setting must NOT be published: the node's compiled
// default is the intended value, and writing one here would be a second copy of
// the defaults, free to drift from handlers.defaultPlacementSettings.
func TestNodeModePublisherLeavesUnsetPlacementSettingsAlone(t *testing.T) {
	rdb := newQueueTestRedis(t)
	ctx := context.Background()

	NewNodeModePublisher(&settingsStub{values: map[string]string{}}, rdb).Publish(ctx)

	for _, key := range []string{
		"dylaris:placement:port_mode",
		"dylaris:placement:container_port",
		"dylaris:placement:pids_limit",
		"dylaris:placement:io_weight",
	} {
		if n, _ := rdb.Exists(ctx, key).Result(); n != 0 {
			v, _ := rdb.Get(ctx, key).Result()
			t.Errorf("%s published as %q although no admin ever saved it", key, v)
		}
	}
}

// Start has to publish before its first tick, or a Core restart leaves the
// modes missing for a whole interval.
func TestNodeModePublisherStartPublishesImmediately(t *testing.T) {
	rdb := newQueueTestRedis(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	st := &settingsStub{values: map[string]string{"routing_mode": "gateway"}}
	NewNodeModePublisher(st, rdb).Start(ctx)

	v, err := rdb.Get(ctx, "dylaris:routing_mode").Result()
	if err != nil {
		t.Fatalf("routing_mode absent right after Start (%v): nodes would wait a full interval", err)
	}
	if v != "gateway" {
		t.Fatalf("routing_mode: got %q, want gateway", v)
	}
}

// The republish cadence must not be slower than the node's own read loop, or a
// node can sit on a stale value longer than the interval suggests.
func TestNodeModePublishIntervalMatchesTheNodeReadLoop(t *testing.T) {
	if nodeModePublishInterval > 30*time.Second {
		t.Fatalf("publish interval %v is slower than the node's 30s loadModesFromRedis loop", nodeModePublishInterval)
	}
}

// An unsaved Link setting must not be published either, for the same reason the
// placement keys are not: the node compiles in auto_idle / 15, which is what
// handlers.GetLinkUpdateSettings reports for an unset value.
func TestNodeModePublisherLeavesUnsetLinkUpdateSettingsAlone(t *testing.T) {
	rdb := newQueueTestRedis(t)
	ctx := context.Background()

	NewNodeModePublisher(&settingsStub{values: map[string]string{}}, rdb).Publish(ctx)

	for _, key := range []string{"dylaris:link_update_policy", "dylaris:link_update_interval_min"} {
		if n, _ := rdb.Exists(ctx, key).Result(); n != 0 {
			v, _ := rdb.Get(ctx, key).Result()
			t.Errorf("%s published as %q although no admin ever saved it", key, v)
		}
	}
}

// alwaysSetStore answers every GetSetting, so Publish writes every key it knows
// about and the assertion below is about the SET of keys, not their values.
type alwaysSetStore struct{ store.Store }

func (alwaysSetStore) GetSetting(string) (string, error) { return "x", nil }

// mirroredKeyPattern finds the Redis keys a handler writes on an admin save.
// Only string literals: a key built from a helper (the storage-placement pair)
// is saved and re-asserted by its own pair of functions
// (SaveNodePlacement / PublishStoragePlacements).
var mirroredKeyPattern = regexp.MustCompile(`Redis\.Set\([^,]+, "(dylaris:[^"]+)"`)

// Every setting a handler mirrors into Redis has to be one this publisher
// re-asserts, or it survives only until Redis restarts - and Redis here runs
// with save "" and appendonly no, so that is a matter of when.
//
// The check reads the handlers rather than a list kept next to it, because a
// list is the thing that was already out of date: six settings were mirrored
// and re-asserted, two more were added to the save path alone, and nothing
// anywhere reported the difference.
func TestEverySettingMirroredIntoRedisIsRepublished(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "handlers", "*.go"))
	if err != nil || len(files) == 0 {
		t.Fatalf("glob handlers: %v (%d files)", err, len(files))
	}
	// and the handlers/<domain> subpackages split out of it
	sub, err := filepath.Glob(filepath.Join("..", "handlers", "*", "*.go"))
	if err != nil {
		t.Fatalf("glob handlers subpackages: %v", err)
	}
	files = append(files, sub...)

	mirrored := map[string]string{} // key -> file that writes it
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		for _, m := range mirroredKeyPattern.FindAllStringSubmatch(string(src), -1) {
			mirrored[m[1]] = filepath.Base(f)
		}
	}
	if len(mirrored) == 0 {
		t.Fatal("found no mirrored keys at all - the pattern stopped matching, so this test is no longer checking anything")
	}

	rdb := newQueueTestRedis(t)
	ctx := context.Background()
	NewNodeModePublisher(alwaysSetStore{}, rdb).Publish(ctx)

	var missing []string
	for key, file := range mirrored {
		if n, _ := rdb.Exists(ctx, key).Result(); n == 0 {
			missing = append(missing, key+" (written by "+file+")")
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("mirrored into Redis on save but never re-asserted, so lost for good on a Redis restart:\n  %s",
			strings.Join(missing, "\n  "))
	}
}

// The beam throttle and upload caps fail open when their key is missing, and
// the admin save was their only writer: a Redis restart lifted an upload cap of
// 0 until someone saved the Beam page again.
func TestNodeModePublisherRepublishesTheBeamLimits(t *testing.T) {
	rdb := newQueueTestRedis(t)
	ctx := context.Background()
	st := &settingsStub{values: map[string]string{
		"beam.bw_limit":           "5000",
		"beam.bw_up_external":     "7000",
		"beam.max_upload_bytes":   "0",
		"beam.daily_upload_bytes": LimitUnlimited,
	}}
	// A stale cap from before the operator chose "no cap" must go.
	rdb.Set(ctx, "beam:daily_upload_bytes", "100", 0)

	NewNodeModePublisher(st, rdb).Publish(ctx)

	for key, exp := range map[string]string{
		"beam:bw_limit":         "5000",
		"beam:bw_up_external":   "7000",
		"beam:max_upload_bytes": "0",
	} {
		if got, err := rdb.Get(ctx, key).Result(); err != nil || got != exp {
			t.Errorf("%s = %q (%v), want %q", key, got, err, exp)
		}
	}
	if n, _ := rdb.Exists(ctx, "beam:daily_upload_bytes").Result(); n != 0 {
		t.Error("beam:daily_upload_bytes survived a no-cap setting")
	}
	if n, _ := rdb.Exists(ctx, "beam:bw_down_internal").Result(); n != 0 {
		t.Error("a never-saved throttle was published")
	}
}

// Another replica's tick must not republish its one-second settings snapshot
// over a Beam save that just landed: an old "no cap" there DELeted the upload
// cap the admin had just set, failing open until the next tick.
func TestNodeModePublisherReadsPastTheSettingsSnapshot(t *testing.T) {
	rdb := newQueueTestRedis(t)
	ctx := context.Background()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	st := store.NewPostgresStore(db)
	q := regexp.QuoteMeta(`SELECT key, value FROM settings`)
	// This replica's snapshot, loaded just before the other replica's save.
	mock.ExpectQuery(q).WillReturnRows(sqlmock.NewRows([]string{"key", "value"}).
		AddRow("beam.max_upload_bytes", LimitUnlimited).AddRow("beam.bw_limit", "100"))
	if _, err := st.GetSetting("beam.max_upload_bytes"); err != nil {
		t.Fatal(err)
	}
	// The other replica saved a cap of 0 and a new throttle, then mirrored them.
	rdb.Set(ctx, "beam:max_upload_bytes", "0", 0)
	rdb.Set(ctx, "beam:bw_limit", "5000", 0)
	mock.ExpectQuery(q).WillReturnRows(sqlmock.NewRows([]string{"key", "value"}).
		AddRow("beam.max_upload_bytes", "0").AddRow("beam.bw_limit", "5000"))

	NewNodeModePublisher(st, rdb).Publish(ctx)

	for key, exp := range map[string]string{"beam:max_upload_bytes": "0", "beam:bw_limit": "5000"} {
		if got, err := rdb.Get(ctx, key).Result(); err != nil || got != exp {
			t.Errorf("%s = %q (%v), want %q: the stale snapshot was republished", key, got, err, exp)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// savingStub plays an admin save that commits and mirrors while a Publish tick
// is between reading the database and writing Redis: the tick read `key` from
// before the commit, then the save landed in full.
type savingStub struct {
	*settingsStub
	rdb      *redis.Client
	key      string // the setting whose read the save overlaps
	saved    string // the value the save commits
	redisKey string
	mirror   string // what the save mirrors to redisKey
	done     bool
}

func (s *savingStub) GetSetting(key string) (string, error) {
	v, err := s.settingsStub.GetSetting(key)
	if key == s.key && !s.done {
		s.done = true
		ctx := context.Background()
		s.settingsStub.values[key] = s.saved
		MarkNodeModeSave(ctx, s.rdb)
		s.rdb.Set(ctx, s.redisKey, s.mirror, 0)
	}
	return v, err
}

// R57-05: an unconditional Publish that read before a save committed undid the
// save's mirror (a just-saved Beam cap DELeted, a mode flipped back) for up to
// a tick. The save must win; the next tick republishes the database anyway.
func TestNodeModePublisherDoesNotUndoAnOverlappingSave(t *testing.T) {
	cases := []struct {
		name, key, old, saved, redisKey, mirror string
	}{
		{"beam cap set from unlimited", "beam.max_upload_bytes", LimitUnlimited, "0", "beam:max_upload_bytes", "0"},
		{"daily quota set", "beam.daily_upload_bytes", LimitUnlimited, "1000", "beam:daily_upload_bytes", "1000"},
		{"routing mode switched", "routing_mode", "ip_port", "gateway", "dylaris:routing_mode", "gateway"},
		{"bandwidth throttle changed", "beam.bw_limit", "100", "50", "beam:bw_limit", "50"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rdb := newQueueTestRedis(t)
			ctx := context.Background()
			st := &savingStub{
				settingsStub: &settingsStub{values: map[string]string{tc.key: tc.old}},
				rdb:          rdb, key: tc.key, saved: tc.saved, redisKey: tc.redisKey, mirror: tc.mirror,
			}
			NewNodeModePublisher(st, rdb).Publish(ctx)

			got, err := rdb.Get(ctx, tc.redisKey).Result()
			if err != nil || got != tc.mirror {
				t.Fatalf("%s after an overlapping save: got %q (%v), want the saved %q", tc.redisKey, got, err, tc.mirror)
			}

			// The skipped tick is not lost: the next one publishes the database.
			NewNodeModePublisher(st, rdb).Publish(ctx)
			if got, _ := rdb.Get(ctx, tc.redisKey).Result(); got != tc.mirror {
				t.Fatalf("%s after the next tick: got %q, want %q", tc.redisKey, got, tc.mirror)
			}
		})
	}
}

// R58-02/03/06/07: the backup policy and storage placement publishers ride the
// same tick and overwrite Redis the same way, so a save that lands between
// their read and their write must win there too.
func TestPublisherTickDoesNotUndoAnOverlappingSave(t *testing.T) {
	node := models.Node{ID: 1, Token: "tok-a"}
	cases := []struct {
		name, key, old, saved, redisKey string
		next                            string // what the next tick's value contains
	}{
		{"backup share mode switched", "backup.share_quota_with_server", "true", "false", NodeBackupPolicyKey(node.Token), `"shareQuotaWithServer":false`},
		{"backup headroom changed", SettingBackupThrottleHeadroomPct, "30", "60", NodeBackupPolicyKey(node.Token), `"headroomPct":60`},
		{"node backup pacing changed", NodeBackupThrottleSetting(node.ID), `{"uplinkMbit":100}`, `{"uplinkMbit":900}`, NodeBackupPolicyKey(node.Token), `"uplinkMbit":900`},
		{"fleet placement saved", FleetPlacementSetting, `{"mode":"manual","order":["/mnt/a"]}`, `{"mode":"manual","order":["/mnt/b"]}`, FleetPlacementKey, `["/mnt/b"]`},
		{"node placement saved", NodePlacementSetting(node.ID), `{"mode":"manual","order":["/mnt/a"]}`, `{"mode":"manual","order":["/mnt/b"]}`, NodePlacementKey(node.Token), `["/mnt/b"]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rdb := newQueueTestRedis(t)
			ctx := context.Background()
			st := &savingStub{
				settingsStub: &settingsStub{values: map[string]string{tc.key: tc.old}, nodes: []models.Node{node}},
				rdb:          rdb, key: tc.key, saved: tc.saved, redisKey: tc.redisKey, mirror: "the save's mirror",
			}
			NewNodeModePublisher(st, rdb).tick(ctx)

			if got, err := rdb.Get(ctx, tc.redisKey).Result(); err != nil || got != "the save's mirror" {
				t.Fatalf("%s after an overlapping save: got %q (%v), want the save's mirror", tc.redisKey, got, err)
			}
			// The skipped tick is not lost: the next one publishes the database.
			NewNodeModePublisher(st, rdb).tick(ctx)
			got, _ := rdb.Get(ctx, tc.redisKey).Result()
			if !strings.Contains(got, tc.next) {
				t.Fatalf("%s after the next tick: got %q, want it to contain %s", tc.redisKey, got, tc.next)
			}
		})
	}
}

// Every save that mirrors a key a tick writes must bump the generation the
// tick WATCHes, or the WATCH never sees it.
func TestSavesBumpTheSaveGeneration(t *testing.T) {
	ctx := context.Background()
	node := models.Node{ID: 1, Token: "tok-a"}
	cases := []struct {
		name string
		save func(st *settingsStub, rdb *redis.Client)
	}{
		{"backup config save", func(st *settingsStub, rdb *redis.Client) { PublishBackupPolicies(ctx, st, rdb) }},
		{"node backup throttle save", func(st *settingsStub, rdb *redis.Client) { _ = PublishBackupPolicy(ctx, st, rdb, node) }},
		{"fleet placement save", func(st *settingsStub, rdb *redis.Client) { _ = SaveFleetPlacement(ctx, st, rdb, NodePlacement{}) }},
		{"node placement save", func(st *settingsStub, rdb *redis.Client) { _ = SaveNodePlacement(ctx, st, rdb, node, NodePlacement{}) }},
		{"node delete", func(st *settingsStub, rdb *redis.Client) { RemoveNodeRedisState(ctx, rdb, nil, node.Token) }},
	}
	for _, tc := range cases {
		rdb := newQueueTestRedis(t)
		tc.save(&settingsStub{values: map[string]string{}, nodes: []models.Node{node}}, rdb)
		if gen, _ := rdb.Get(ctx, nodeModeSaveGenKey).Int(); gen != 1 {
			t.Errorf("%s: save generation = %d, want 1", tc.name, gen)
		}
	}
}

// The warp leaders poll their port allowlist from Redis and keep their
// compiled default while it is missing. It was written at boot and on save
// only, so after a Redis restart a restarted leader reopened ports the operator
// had closed.
func TestNodeModePublisherRepublishesTheWarpFirewall(t *testing.T) {
	for _, tc := range []struct {
		name   string
		st     *settingsStub
		seeded string
		want   string
	}{
		{"saved list", &settingsStub{values: map[string]string{"warp_spoke_allowed_ports": "6379"}}, "", "6379"},
		{"never saved", &settingsStub{}, "1234", DefaultWarpSpokeAllowedPorts},
		{"unreadable keeps the published list", &settingsStub{errs: map[string]error{"warp_spoke_allowed_ports": errors.New("down")}}, "6379", "6379"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rdb := newQueueTestRedis(t)
			if tc.seeded != "" {
				rdb.Set(context.Background(), WarpFirewallRedisKey, tc.seeded, 0)
			}
			NewNodeModePublisher(tc.st, rdb).Publish(context.Background())
			if got, _ := rdb.Get(context.Background(), WarpFirewallRedisKey).Result(); got != tc.want {
				t.Errorf("allowlist %q, want %q", got, tc.want)
			}
		})
	}
}
