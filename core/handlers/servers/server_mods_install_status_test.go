package servers

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"dylaris-core/handlers/nodeops"

	"dylaris-core/models"
	"dylaris-core/services"
	"dylaris-core/store"

	"github.com/alicebob/miniredis/v2"
	"github.com/gorilla/mux"
	"github.com/redis/go-redis/v9"
)

type installStatusFakeStore struct {
	store.Store
	upserted *models.ServerMod
	// queuedAtUpsert: whether the node's command stream already existed when
	// the row was written.
	mr             *miniredis.Miniredis
	queuedAtUpsert bool
	statusSet      []string
	prev           *models.ServerMod
}

func (f *installStatusFakeStore) GetUserBilling(userID string) (*store.UserBilling, error) {
	return &store.UserBilling{UserID: userID}, nil
}

func (f *installStatusFakeStore) GetServerByID(id int) (*models.Server, error) {
	return &models.Server{ID: id, UUID: "srv-uuid", OwnerID: "alice", NodeID: 1, InstallerType: "fabric", ActiveSubServer: "survival"}, nil
}

func (f *installStatusFakeStore) GetServerModByProject(serverID int, sub, projectID string) (*models.ServerMod, error) {
	return f.prev, nil
}

func (f *installStatusFakeStore) GetNodeByID(id int) (*models.Node, error) {
	return &models.Node{ID: id, Token: "node-token"}, nil
}

func (f *installStatusFakeStore) UpsertServerMod(m *models.ServerMod) (int, error) {
	f.upserted = m
	if f.mr != nil {
		f.queuedAtUpsert = f.mr.Exists("dylaris:node:node-token:cmds")
	}
	return 1, nil
}

func (f *installStatusFakeStore) SetServerModStatus(serverID int, sub, projectID, installID, status, message string) (bool, error) {
	f.statusSet = append(f.statusSet, installID+"/"+status)
	return true, nil
}

// The panel decides from this reply whether to wait for the node's report or to
// say "sent" and stop: waiting on a node too old to answer is an endless spinner.
func TestInstallReplyCarriesTheRecordedStatus(t *testing.T) {
	tests := []struct {
		name    string
		version string // "" = no heartbeat
		want    string
	}{
		{name: "reporting node", version: nodeops.ModReportingSince, want: models.ServerModInstalling},
		{name: "node too old to report", version: "2026.08.28", want: models.ServerModInstalled},
		{name: "no heartbeat", version: "", want: models.ServerModInstalled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := miniredis.RunT(t)
			rdb := redis.NewClient(&redis.Options{Addr: m.Addr()})
			if tt.version != "" {
				seedHeartbeat(t, m, "node-token", tt.version)
			}
			fs := &installStatusFakeStore{mr: m}
			h := &ServerModsHandler{d: testDeps(Deps{Store: fs, Redis: rdb, Queue: services.NewQueueService(rdb)})}

			body := `{"projectId":"P1","versionId":"V1","fileName":"spark.jar","downloadUrl":"https://cdn.modrinth.com/data/P1/versions/V1/spark.jar"}`
			req := httptest.NewRequest(http.MethodPost, "/api/servers/7/mods", strings.NewReader(body))
			req = req.WithContext(context.WithValue(req.Context(), "userID", "alice"))
			rw := httptest.NewRecorder()
			h.Install(rw, mux.SetURLVars(req, map[string]string{"id": "7"}))

			if rw.Code != http.StatusOK {
				t.Fatalf("status = %d, body %s", rw.Code, rw.Body.String())
			}
			var resp struct {
				Success bool   `json:"success"`
				Status  string `json:"status"`
			}
			if err := json.Unmarshal(rw.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
			if !resp.Success || resp.Status != tt.want {
				t.Errorf("reply = %+v, want status %q", resp, tt.want)
			}
			if fs.upserted == nil || fs.upserted.Status != resp.Status {
				t.Errorf("reply status %q does not match the stored row %+v", resp.Status, fs.upserted)
			}
			// Row first, node second: a node fast enough to answer before the
			// upsert had its report dropped as naming an unknown attempt.
			if fs.queuedAtUpsert {
				t.Error("the install_mod command was queued before the row holding its install id was written")
			}
			if !m.Exists("dylaris:node:node-token:cmds") {
				t.Error("the install_mod command was never queued")
			}
		})
	}
}

// A dispatch that fails leaves a row the node never heard about; it must read as
// failed, not sit at installing (or installed) forever.
func TestInstallMarksTheRowFailedWhenDispatchFails(t *testing.T) {
	// A dialer that always fails rather than a closed miniredis: a parallel
	// test can be handed that freed port and answer the dispatch.
	rdb := redis.NewClient(&redis.Options{
		Addr:       "redis.invalid:6379",
		MaxRetries: -1,
		Dialer: func(context.Context, string, string) (net.Conn, error) {
			return nil, errors.New("dial refused by the test")
		},
	})
	t.Cleanup(func() { rdb.Close() })
	fs := &installStatusFakeStore{}
	h := &ServerModsHandler{d: testDeps(Deps{Store: fs, Redis: rdb, Queue: services.NewQueueService(rdb)})}

	body := `{"projectId":"P1","versionId":"V1","fileName":"spark.jar","downloadUrl":"https://cdn.modrinth.com/data/P1/versions/V1/spark.jar"}`
	req := httptest.NewRequest(http.MethodPost, "/api/servers/7/mods", strings.NewReader(body))
	req = req.WithContext(context.WithValue(req.Context(), "userID", "alice"))
	rw := httptest.NewRecorder()
	h.Install(rw, mux.SetURLVars(req, map[string]string{"id": "7"}))

	if rw.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 (body %s)", rw.Code, rw.Body.String())
	}
	if fs.upserted == nil {
		t.Fatal("no row was written")
	}
	want := fs.upserted.InstallID + "/" + models.ServerModFailed
	if len(fs.statusSet) != 1 || fs.statusSet[0] != want {
		t.Errorf("status writes = %v, want [%s]", fs.statusSet, want)
	}
}

// P08: the row carries the jar it replaces, so a failed report can name that
// jar again instead of the one the node never wrote.
func TestInstallRecordsTheJarItReplaces(t *testing.T) {
	m := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: m.Addr()})
	fs := &installStatusFakeStore{prev: &models.ServerMod{
		ModrinthProjectID: "P1", ModrinthVersionID: "V1", FileName: "spark-old.jar", TargetDir: "mods", SHA512: "old",
	}}
	h := &ServerModsHandler{d: testDeps(Deps{Store: fs, Redis: rdb, Queue: services.NewQueueService(rdb)})}

	body := `{"projectId":"P1","versionId":"V1","fileName":"spark.jar","downloadUrl":"https://cdn.modrinth.com/data/P1/versions/V1/spark.jar"}`
	req := httptest.NewRequest(http.MethodPost, "/api/servers/7/mods", strings.NewReader(body))
	req = req.WithContext(context.WithValue(req.Context(), "userID", "alice"))
	rw := httptest.NewRecorder()
	h.Install(rw, mux.SetURLVars(req, map[string]string{"id": "7"}))

	if rw.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rw.Code, rw.Body.String())
	}
	u := fs.upserted
	if u == nil || u.PreviousFileName != "spark-old.jar" || u.PreviousTargetDir != "mods" || u.PreviousSHA512 != "old" {
		t.Errorf("upserted row = %+v, want it to name the replaced jar", u)
	}
}

// Q06: the node deletes the replaced jar in the directory Core names. After a
// loader change targetDir is the NEW loader's directory, so Core has to say
// where the old jar actually is, or it survives and no row can name it again.
func TestInstallTellsTheNodeWhereTheReplacedJarIs(t *testing.T) {
	cases := []struct {
		name, recorded, want string
	}{
		{"installed as a plugin before the loader change", "plugins", "plugins"},
		{"same directory", "mods", "mods"},
		{"pre-column row follows the loader (fabric)", "", "mods"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := miniredis.RunT(t)
			rdb := redis.NewClient(&redis.Options{Addr: m.Addr()})
			fs := &installStatusFakeStore{prev: &models.ServerMod{
				ModrinthProjectID: "P1", ModrinthVersionID: "V1", FileName: "spark-old.jar", TargetDir: c.recorded,
			}}
			h := &ServerModsHandler{d: testDeps(Deps{Store: fs, Redis: rdb, Queue: services.NewQueueService(rdb)})}

			body := `{"projectId":"P1","versionId":"V1","fileName":"spark.jar","downloadUrl":"https://cdn.modrinth.com/data/P1/versions/V1/spark.jar"}`
			req := httptest.NewRequest(http.MethodPost, "/api/servers/7/mods", strings.NewReader(body))
			req = req.WithContext(context.WithValue(req.Context(), "userID", "alice"))
			rw := httptest.NewRecorder()
			h.Install(rw, mux.SetURLVars(req, map[string]string{"id": "7"}))
			if rw.Code != http.StatusOK {
				t.Fatalf("status = %d, body %s", rw.Code, rw.Body.String())
			}
			cfg, _ := readNodeCmdStream(t, rdb, "dylaris:node:node-token:cmds")["config"].(map[string]interface{})
			if cfg["targetDir"] != "mods" || cfg["previousFileName"] != "spark-old.jar" || cfg["previousTargetDir"] != c.want {
				t.Errorf("payload targetDir=%v previousFileName=%v previousTargetDir=%v, want mods/spark-old.jar/%s",
					cfg["targetDir"], cfg["previousFileName"], cfg["previousTargetDir"], c.want)
			}
		})
	}
}

// A second install of a project whose first is still downloading was told to
// replace the jar the first had not written yet, so the old jar or the late one
// stayed beside the new one and the loader refused to start.
func TestInstallWaitsForAnInstallInFlight(t *testing.T) {
	for _, c := range []struct {
		name string
		prev models.ServerMod
		want int
	}{
		{"still downloading", models.ServerMod{Status: models.ServerModInstalling, InstalledAt: time.Now()}, http.StatusConflict},
		{"its report was lost", models.ServerMod{Status: models.ServerModInstalling, InstalledAt: time.Now().Add(-modInstallInFlightFor)}, http.StatusOK},
		{"installed", models.ServerMod{Status: models.ServerModInstalled, InstalledAt: time.Now()}, http.StatusOK},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := miniredis.RunT(t)
			rdb := redis.NewClient(&redis.Options{Addr: m.Addr()})
			c.prev.ModrinthProjectID, c.prev.ModrinthVersionID, c.prev.FileName = "P1", "V1", "spark-old.jar"
			fs := &installStatusFakeStore{prev: &c.prev}
			h := &ServerModsHandler{d: testDeps(Deps{Store: fs, Redis: rdb, Queue: services.NewQueueService(rdb)})}
			body := `{"projectId":"P1","versionId":"V1","fileName":"spark.jar","downloadUrl":"https://cdn.modrinth.com/data/P1/versions/V1/spark.jar"}`
			rw := httptest.NewRecorder()
			h.Install(rw, mux.SetURLVars(httptest.NewRequest(http.MethodPost, "/api/servers/7/mods", strings.NewReader(body)), map[string]string{"id": "7"}))
			if rw.Code != c.want {
				t.Fatalf("status = %d, want %d: %s", rw.Code, c.want, rw.Body.String())
			}
			if c.want == http.StatusConflict && (fs.upserted != nil || m.Exists("dylaris:node:node-token:cmds") || !strings.Contains(rw.Body.String(), "mods_installing")) {
				t.Errorf("a refused install wrote a row or reached the node: %s", rw.Body.String())
			}
		})
	}
}
