package services

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/redis/go-redis/v9"

	"dylaris-core/models"
	"dylaris-core/store"
	"dylaris-pkg/queue"
)

func platformSwitch(on bool, err error) func(context.Context) (bool, error) {
	return func(context.Context) (bool, error) { return on, err }
}

// autoServerOff is a server in auto mode whose forwarding a command switched
// off, behind a link that can write the header.
func autoServerOff(t *testing.T) (*proxyAutoFake, *redis.Client) {
	t.Helper()
	rdb := newQueueTestRedis(t)
	ctx := context.Background()
	rdb.SAdd(ctx, "sys:index:routes", "a.eu.example")
	rdb.Set(ctx, "route:a.eu.example", `{"tunnel_id":"link-ok","server_uuid":"u-1"}`, 0)
	rdb.Set(ctx, "online_link:link-ok", `{"caps":["client-addr"]}`, 0)
	return &proxyAutoFake{applied: map[int]bool{}, servers: []store.ProxyAutoServer{
		{ID: 7, UUID: "u-1", Status: "online", ActiveSub: "main"},
	}}, rdb
}

// gateway-2: one settings read that failed counted as "switched off", and the
// tick switched forwarding off for every auto server.
func TestProxyAutoTickSkipsAnUnreadablePlatformSwitch(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
		want int // servers changed
	}{
		{"unreadable", errors.New("connection refused"), 0},
		{"off", nil, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			st, rdb := autoServerOff(t)
			st.servers[0].Active = true
			rdb.Set(context.Background(), ServerProxyReadyKey("u-1"), "1", 0)
			proxyAutoTick(context.Background(), st, rdb, &proxyHubFake{sent: map[string]bool{}}, platformSwitch(false, c.err))
			if len(st.applied) != c.want {
				t.Errorf("applied %v, want %d change(s)", st.applied, c.want)
			}
		})
	}
}

func TestReadProxyProtocolEnabled(t *testing.T) {
	for _, c := range []struct {
		name     string
		r        *flagReader
		on, fail bool
	}{
		{"on", &flagReader{v: "true"}, true, false},
		{"off", &flagReader{v: "false"}, false, false},
		{"never saved", &flagReader{err: sql.ErrNoRows}, false, false},
		{"unreadable", &flagReader{err: errors.New("connection refused")}, false, true},
	} {
		on, err := NewFeatureFlags(c.r).ReadProxyProtocolEnabled(context.Background())
		if on != c.on || (err != nil) != c.fail {
			t.Errorf("%s: %v, %v; want %v, error %v", c.name, on, err, c.on, c.fail)
		}
	}
}

// gateway-1: forwarding comes back for the sub-server that still runs, and any
// doubt about what it expects changes nothing.
func TestProxyForwardingRestore(t *testing.T) {
	ctx := context.Background()
	type env struct {
		st       *proxyAutoFake
		rdb      *redis.Client
		platform func(context.Context) (bool, error)
		remote   func() (bool, bool)
	}
	for _, c := range []struct {
		name   string
		change func(*env)
		want   bool
	}{
		{"as dispatched", func(*env) {}, true},
		{"still installing, the failed one's status", func(e *env) { e.st.servers[0].Status = "installing" }, true},
		{"the node answered that it expects it", func(e *env) { e.rdb.Set(ctx, ServerProxyReadyKey("u-1"), "1", 0) }, true},
		{"the node answered that it does not", func(e *env) { e.rdb.Set(ctx, ServerProxyReadyKey("u-1"), "0", 0) }, false},
		{"the owner left auto mode", func(e *env) { e.st.servers = nil }, false},
		{"on another sub-server now", func(e *env) { e.st.servers[0].ActiveSub = "lobby" }, false},
		{"a newer switch is pending", func(e *env) {
			e.rdb.Set(ctx, SwitchUndoKey("u-1"), `{"target":"lobby","previous":"main"}`, 0)
		}, false},
		{"a newer install is on its way", func(e *env) {
			e.st.servers[0].Status = "installing"
			e.rdb.Set(ctx, setupBeforeKey("u-1"), `{"Target":"main"}`, 0)
		}, false},
		{"a link cannot write the header", func(e *env) { e.rdb.Set(ctx, "online_link:link-ok", `{"caps":[]}`, 0) }, false},
		{"its link is not heard from", func(e *env) { e.rdb.Del(ctx, "online_link:link-ok") }, false},
		{"platform switch off", func(e *env) { e.platform = platformSwitch(false, nil) }, false},
		{"platform switch unreadable", func(e *env) { e.platform = platformSwitch(true, errors.New("db down")) }, false},
		{"managed gateway", func(e *env) { e.remote = func() (bool, bool) { return true, true } }, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := &env{platform: platformSwitch(true, nil)}
			e.st, e.rdb = autoServerOff(t)
			c.change(e)
			hub := &proxyHubFake{sent: map[string]bool{}}
			NewProxyForwardingRestore(e.st, e.rdb, hub, e.platform, e.remote)(ctx, 7, "main")
			if e.st.applied[7] != c.want || hub.sent["u-1"] != c.want || len(e.st.applied) > 0 != c.want {
				t.Errorf("applied %v, hub %v; want on = %v", e.st.applied, hub.sent, c.want)
			}
			vouched, _ := ProxyProtocolSubConfigured(ctx, e.rdb, "u-1", "main")
			if vouched != c.want {
				t.Errorf("main recorded as expecting the header = %v, want %v", vouched, c.want)
			}
		})
	}
}

// With two Cores the other one can dispatch a switch while this one restores:
// it read forwarding as off and left it, so the restore takes it back.
type switchMeanwhile struct {
	*proxyAutoFake
	rdb *redis.Client
}

func (f switchMeanwhile) SetServerProxyProtocol(id int, enabled bool) error {
	if enabled {
		f.rdb.Set(context.Background(), SwitchUndoKey("u-1"), `{"target":"lobby","previous":"main"}`, 0)
	}
	return f.proxyAutoFake.SetServerProxyProtocol(id, enabled)
}

func TestProxyForwardingRestoreYieldsToACommandMeanwhile(t *testing.T) {
	st, rdb := autoServerOff(t)
	hub := &proxyHubFake{sent: map[string]bool{}}
	NewProxyForwardingRestore(switchMeanwhile{st, rdb}, rdb, hub, platformSwitch(true, nil), nil)(context.Background(), 7, "main")
	if on, touched := st.applied[7]; on || !touched || hub.sent["u-1"] {
		t.Errorf("applied %v, hub %v; want it off again", st.applied, hub.sent)
	}
}

// restored collects what a consumer asks to have switched back on.
func restored(got *[]string) ProxyForwardingRestore {
	return func(_ context.Context, _ int, sub string) { *got = append(*got, sub) }
}

func TestARefusedSwitchBringsForwardingBack(t *testing.T) {
	for _, c := range []struct {
		name, report, undo string
		want               []string
	}{
		{"vouched", `{"target":"modded","previous":"main","reason":"x"}`,
			`{"target":"modded","previous":"main","proxySubs":["main"]}`, []string{"main"}},
		{"forwarding was not switched off", `{"target":"modded","previous":"main","reason":"x"}`,
			`{"target":"modded","previous":"main"}`, nil},
		{"only another one is vouched for", `{"target":"modded","previous":"main","reason":"x"}`,
			`{"target":"modded","previous":"main","proxySubs":["lobby"]}`, nil},
		{"the node names another previous", `{"target":"modded","previous":"lobby","reason":"x"}`,
			`{"target":"modded","previous":"main","proxySubs":["main","lobby"]}`, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			fs := &switchFailFakeStore{}
			fs.serversByUUID = map[string]models.Server{"u-1": {ID: 7, UUID: "u-1", ActiveSubServer: "modded"}}
			s := &StatusWatcherService{store: fs, redis: newQueueTestRedis(t)}
			var got []string
			s.SetProxyRestore(restored(&got))
			ctx := context.Background()
			s.redis.Set(ctx, SwitchSubFailedKey("u-1"), c.report, 0)
			s.redis.Set(ctx, SwitchUndoKey("u-1"), c.undo, 0)
			s.consumeSwitchSubFailures(ctx)
			if !slices.Equal(got, c.want) {
				t.Errorf("restored %v, want %v", got, c.want)
			}
		})
	}
}

func TestARefusedVersionMoveBringsForwardingBack(t *testing.T) {
	s, _ := newUndoTest(t)
	var got []string
	s.SetProxyRestore(restored(&got))
	seedUndo(t, s, "u-1", VersionUpdateUndo{InstallerType: "paper", MinecraftVersion: "1.20.1", SubServerName: "server", ProxySubs: []string{"server"}})
	s.redis.Set(context.Background(), VersionUpdateFailedKey("u-1"), "x", 0)
	s.consumeVersionUpdateFailures(context.Background())
	if !slices.Equal(got, []string{"server"}) {
		t.Errorf("restored %v, want [server]", got)
	}
}

func TestAFailedSetupBringsForwardingBack(t *testing.T) {
	for _, c := range []struct {
		name, target        string
		vouched             []string
		reinstall, restored bool
		want                []string
	}{
		{"into another sub-server", "modded", []string{"main"}, false, false, []string{"main"}},
		{"into the same one, files back", "main", []string{"main"}, false, true, []string{"main"}},
		{"into the same one, files not known to be back", "main", []string{"main"}, false, false, nil},
		{"a reinstall", "main", []string{"main"}, true, false, []string{"main"}},
		{"forwarding was not switched off", "modded", nil, false, true, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			rdb := newQueueTestRedis(t)
			ctx := context.Background()
			srv := &models.Server{ID: 7, UUID: "u-1", NodeID: 1, ActiveSubServer: "main"}
			st := &setupBeforeStore{srv: srv}
			RememberSetupBefore(ctx, rdb, st, srv, c.target)
			RememberSetupProxyOff(ctx, rdb, srv, c.target, c.vouched, c.reinstall)
			var got []string
			s := NewSetupResultService(st, rdb, nil, nil)
			s.SetProxyRestore(restored(&got))
			s.apply(queue.SetupResultsChannel("node-tok"), setupReport{ServerUUID: "u-1", SubServer: c.target, Error: "x", Restored: c.restored})
			if !slices.Equal(got, c.want) {
				t.Errorf("restored %v, want %v", got, c.want)
			}
		})
	}
}

// The chained switch found forwarding off already, so what the first one knew
// is all there is to go back on.
func TestChainedSwitchUndoKeepsTheProxySubs(t *testing.T) {
	rdb := newQueueTestRedis(t)
	ctx := context.Background()
	raw, _ := json.Marshal(SwitchUndo{Target: "b", Previous: "a", ProxySubs: []string{"a"}})
	rdb.Set(ctx, SwitchUndoKey("u-1"), raw, 0)
	if got := ChainSwitchUndo(ctx, rdb, "u-1", SwitchUndo{Target: "c", Previous: "b"}); !slices.Equal(got.ProxySubs, []string{"a"}) {
		t.Errorf("ProxySubs = %v, want [a]", got.ProxySubs)
	}
}
