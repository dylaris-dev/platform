package servers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/redis/go-redis/v9"

	"dylaris-core/models"
	"dylaris-core/services"
	"dylaris-core/store"
)

// gateway-1: a command that switches forwarding off records which sub-servers
// were known to expect the header, so a refusal can bring it back at once.
func TestAutoSwitchOffIsRecordedForARefusal(t *testing.T) {
	fabric := map[string]string{"type": "fabric", "version": "1.21.4"}
	setup := func(h *ServerHandler) *httptest.ResponseRecorder { return setupWith(h, fabric, true) }
	switchOver := func(h *ServerHandler) *httptest.ResponseRecorder { return switchTo(h, "lobby") }
	setupBefore := "dylaris:server:srv-uuid:setup_before"
	for _, c := range []struct {
		name      string
		run       func(*ServerHandler) *httptest.ResponseRecorder
		key       string
		ready     string // the node's last answer
		recorded  bool   // main is in the durable record
		proxyOff  bool   // forwarding was off already
		want      []string
		reinstall bool
	}{
		{"setup", setup, setupBefore, "", true, false, []string{"main"}, false},
		{"setup, only the node said so", setup, setupBefore, "1", false, false, []string{"main"}, false},
		{"setup, the node says it does not", setup, setupBefore, "0", true, false, nil, false},
		{"setup, nobody knows", setup, setupBefore, "", false, false, nil, false},
		{"setup with forwarding off", setup, setupBefore, "", true, true, nil, false},
		{"reinstall", func(h *ServerHandler) *httptest.ResponseRecorder { return reinstall(h, fabric) }, setupBefore, "", true, false, []string{"main"}, true},
		{"switch", switchOver, services.SwitchUndoKey("srv-uuid"), "1", true, false, []string{"main"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, ps, rdb := newProxyOnTest(t)
			ps.mode, ps.activeErr = store.ProxyModeAuto, nil
			ps.server.ProxyProtocol = !c.proxyOff
			if c.key != setupBefore || c.reinstall { // as in TestAutoSwitchOffIsUndone...
				ps.server.Status = "stopped"
				ps.installs = []models.SubServerInstall{{SubServerName: "main"}, {SubServerName: "lobby"}}
			}
			ctx := context.Background()
			if c.recorded {
				services.MarkProxyProtocolSubConfigured(ctx, rdb, "srv-uuid", "main")
			}
			if c.ready != "" {
				rdb.Set(ctx, services.ServerProxyReadyKey("srv-uuid"), c.ready, 0)
			}
			if rec := c.run(h); rec.Code != http.StatusOK {
				t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
			}
			assertProxySubs(t, rdb, c.key, c.want, c.reinstall)
		})
	}
}

func assertProxySubs(t *testing.T, rdb *redis.Client, key string, want []string, reinstall bool) {
	t.Helper()
	raw, err := rdb.Get(context.Background(), key).Result()
	if err != nil {
		t.Fatalf("no undo record: %v", err)
	}
	var got struct {
		ProxySubs []string // matches proxySubs too
		Reinstall bool
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.ProxySubs, want) || got.Reinstall != reinstall {
		t.Errorf("recorded %v (reinstall %v), want %v (%v)", got.ProxySubs, got.Reinstall, want, reinstall)
	}
}

type autoMoveStore struct{ moveStore }

func (f *autoMoveStore) GetServerProxyMode(int) (string, error) { return store.ProxyModeAuto, nil }
func (f *autoMoveStore) SetServerProxyProtocol(int, bool) error { return nil }

func TestAutoSwitchOffOfAVersionMoveIsRecorded(t *testing.T) {
	rdb := newLinkRouteRedis(t)
	fs := &autoMoveStore{}
	fs.srv = models.Server{ID: 1, UUID: "u-1", NodeID: 3, ActiveSubServer: "main", Status: "stopped",
		InstallerType: "fabric", MinecraftVersion: "1.20.1", ProxyProtocol: true}
	services.MarkProxyProtocolSubConfigured(context.Background(), rdb, "u-1", "main")
	h := NewServerModsHandler(testDeps(Deps{Store: fs, Redis: rdb, Queue: services.NewQueueService(rdb), Gateway: services.NewRedisGateway(rdb, fs, "cs")}))
	req := httptest.NewRequest(http.MethodPost, "/api/servers/1/version-update",
		strings.NewReader(`{"minecraft":"1.21.1","javaImage":"`+platformImagePrefix+`21"}`))
	rec := httptest.NewRecorder()
	h.VersionUpdate(rec, mux.SetURLVars(req, map[string]string{"id": "1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("answered %d %s", rec.Code, rec.Body.String())
	}
	assertProxySubs(t, rdb, services.VersionUpdateUndoKey("u-1"), []string{"main"}, false)
}
