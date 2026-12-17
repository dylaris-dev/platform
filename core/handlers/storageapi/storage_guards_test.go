package storageapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path"
	"testing"

	"dylaris-core/models"
	"dylaris-core/services"
	"dylaris-core/services/corestorage"

	"github.com/gorilla/mux"
)

// A modpack migration target is compared with every mirror: the source delete
// removes each key from all of them, so a target that is any one of them loses
// the only copies (C2-160, C2-171).
func TestModpackTargetsAreComparedWithEveryMirror(t *testing.T) {
	first := storageMigrationTestRoot(t, "first/modpacks")
	second := storageMigrationTestRoot(t, "second/modpacks")
	elsewhere := storageMigrationTestRoot(t, "elsewhere")
	cases := []struct {
		name   string
		target string
		want   error
	}{
		{"the first mirror", path.Dir(first), corestorage.ErrTargetSameLocation},
		{"the second mirror", path.Dir(second), corestorage.ErrTargetSameLocation},
		{"inside the second mirror", second, corestorage.ErrTargetNestedLocation},
		{"a new place", elsewhere, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fs := newStorageMigrationFakeStore()
			paths, _ := json.Marshal([]string{first, second})
			fs.kv["modpack_storage_paths"] = string(paths)
			res := newResolver(testDeps(Deps{Store: fs}))
			_, _, err := res.ResolveTarget(context.Background(), "modpacks", services.StorageTargetConfig{Backend: "path", Path: c.target, PathConfirmed: true})
			if !errors.Is(err, c.want) {
				t.Fatalf("ResolveTarget err = %v, want %v", err, c.want)
			}
		})
	}
	t.Run("row to row, the second mirror is the core storage namespace", func(t *testing.T) {
		fs := newStorageMigrationFakeStore()
		configuredPathStorage(t, fs)
		fs.kv["modpack_storage_paths"] = `["/srv/a","/mnt/shared/modpacks"]`
		res := newResolver(testDeps(Deps{Store: fs}))
		err := res.EnsureDistinctDataSetLocations(context.Background(), "modpacks", ModpacksCoreStorageDataSetID)
		if !errors.Is(err, corestorage.ErrTargetSameLocation) {
			t.Fatalf("err = %v, want ErrTargetSameLocation", err)
		}
	})
}

// With a connection selected the inline s3 identity was rewritten beside the
// untouched stored secret, and a follow-up call with those fields borrowed it
// (C2-161, C2-173).
func TestSavingWithAConnectionDoesNotRebindTheInlineSecret(t *testing.T) {
	fs := newCoreStorageConnFakeStore(validConnection(), nil)
	seedCoreStorageS3(fs.SettingsStore)
	h := NewCoreStorageHandler(testDeps(Deps{Store: fs, Redis: multiCoreRedis(t, "core-a")}))
	body, _ := json.Marshal(corestorage.Config{Backend: "s3", ConnectionID: 5, S3Endpoint: "https://evil.example", S3Bucket: "x", S3AccessKey: "key1"})
	rw := httptest.NewRecorder()
	h.SaveConfig(rw, httptest.NewRequest(http.MethodPost, "/api/settings/core-storage", bytes.NewReader(body)))
	if rw.Code != http.StatusOK {
		t.Fatalf("status = %d (%s)", rw.Code, rw.Body.String())
	}
	if fs.KV[corestorage.KeyS3Endpoint] != "https://s3.example.com" || fs.KV[corestorage.KeyS3Bucket] != "bucket1" || fs.KV[corestorage.KeyS3SecretKey] != "stored-secret" {
		t.Fatalf("inline identity = %q %q, secret set = %v; want the stored inline config untouched",
			fs.KV[corestorage.KeyS3Endpoint], fs.KV[corestorage.KeyS3Bucket], fs.KV[corestorage.KeyS3SecretKey] != "")
	}
	if fs.KV[corestorage.KeyConnectionID] != "5" {
		t.Fatalf("connection id = %q, want 5", fs.KV[corestorage.KeyConnectionID])
	}
}

// Choosing the filesystem backend leaves the connection: the form still posts
// its id, and the connection used to win silently (C2-162).
func TestSavingAPathLeavesTheConnection(t *testing.T) {
	for _, backend := range []string{"path", "local"} {
		fs := newCoreStorageConnFakeStore(validConnection(), nil)
		fs.KV[corestorage.KeyBackend] = "s3"
		fs.KV[corestorage.KeyConnectionID] = "5"
		h := NewCoreStorageHandler(testDeps(Deps{Store: fs, Redis: multiCoreRedis(t, "core-a")}))
		post := func(c corestorage.Config) int {
			body, _ := json.Marshal(c)
			rw := httptest.NewRecorder()
			h.SaveConfig(rw, httptest.NewRequest(http.MethodPost, "/api/settings/core-storage", bytes.NewReader(body)))
			return rw.Code
		}
		// The path rules apply again.
		if code := post(corestorage.Config{Backend: backend, Path: "/mnt/new", ConnectionID: 5}); code != http.StatusBadRequest {
			t.Fatalf("%s: unconfirmed path = %d, want 400", backend, code)
		}
		if code := post(corestorage.Config{Backend: backend, Path: "/mnt/new", PathConfirmed: true, ConnectionID: 5}); code != http.StatusOK {
			t.Fatalf("%s: save = %d, want 200", backend, code)
		}
		if got := fs.KV[corestorage.KeyConnectionID]; got != "" {
			t.Fatalf("%s: connection id = %q, want it cleared", backend, got)
		}
	}
}

// An install the old save left on "path" with a connection still selected is
// served from the connection, so that is what the form shows.
func TestGetConfigShowsTheBackendAConnectionReallyUses(t *testing.T) {
	fs := newCoreStorageConnFakeStore(validConnection(), nil)
	fs.KV[corestorage.KeyBackend] = "path"
	fs.KV[corestorage.KeyConnectionID] = "5"
	h := NewCoreStorageHandler(testDeps(Deps{Store: fs, Redis: multiCoreRedis(t, "core-a")}))
	rw := httptest.NewRecorder()
	h.GetConfig(rw, httptest.NewRequest(http.MethodGet, "/api/settings/core-storage", nil))
	var got struct {
		Settings corestorage.Config `json:"settings"`
	}
	_ = json.Unmarshal(rw.Body.Bytes(), &got)
	if got.Settings.Backend != "s3" {
		t.Fatalf("backend = %q, want s3", got.Settings.Backend)
	}
}

// A connection edit is a live config change for everything built on it
// (C2-164, C2-178).
func TestUpdateConnectionGuardsWhatUsesIt(t *testing.T) {
	cfg := func(c corestorage.ConnectionConfig) json.RawMessage {
		b, _ := json.Marshal(c)
		return b
	}
	base := corestorage.ConnectionConfig{Endpoint: "https://s3.example", Bucket: "b", Prefix: "p"}
	moved := base
	moved.Prefix = "other"
	slashed, leading := base, base
	slashed.Prefix, leading.Prefix = "p/", "/p"
	core := map[string]string{corestorage.KeyConnectionID: "5"}
	packs := map[string]string{corestorage.KeyModpackConnectionID: "5"}
	cases := []struct {
		name     string
		settings map[string]string
		stored   *corestorage.ConnectionConfig // nil = base
		config   corestorage.ConnectionConfig
		secret   string
		relocate bool
		cores    []string
		job      bool
		want     int
	}{
		{name: "unused, moved", config: moved, want: 200},
		{name: "used by modpacks, moved", settings: packs, config: moved, want: 409},
		{name: "used by modpacks, moved and confirmed", settings: packs, config: moved, relocate: true, want: 200},
		{name: "used by modpacks, renamed only", settings: packs, config: base, want: 200},
		{name: "used by core storage, moved", settings: core, config: moved, want: 409},
		// The slash is part of every object key ("p//templates/..."), so adding
		// or removing it relocates everything.
		{name: "used by core storage, trailing slash added", settings: core, config: slashed, want: 409},
		{name: "used by core storage, trailing slash removed", settings: core, stored: &slashed, config: base, want: 409},
		{name: "trailing slash while a storage migration runs", config: slashed, relocate: true, job: true, want: 409},
		{name: "used by modpacks, leading slash only", settings: packs, config: leading, want: 200},
		{name: "unused but a storage migration runs", config: moved, relocate: true, job: true, want: 409},
		{name: "rename while a storage migration runs", config: base, job: true, want: 200},
		// Two Cores and no verifier: the round cannot run, so it is refused.
		{name: "core storage, new secret another Core cannot prove", settings: core, config: base, secret: "new", cores: []string{"b"}, want: 503},
		{name: "core storage, moved and confirmed, not provable", settings: core, config: moved, relocate: true, cores: []string{"b"}, want: 503},
		{name: "core storage, emptied bucket", settings: core, config: corestorage.ConnectionConfig{Endpoint: base.Endpoint}, secret: "new", relocate: true, want: 400},
		{name: "core storage, renamed only", settings: core, config: base, cores: []string{"b"}, want: 200},
		{name: "core storage, new secret on one Core", settings: core, config: base, secret: "new", want: 200},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			stored := base
			if c.stored != nil {
				stored = *c.stored
			}
			fs := &connFakeStore{settings: c.settings, existing: &models.StorageConnection{
				ID: 5, Provider: "s3", Config: cfg(stored), AccessKey: "AK", SecretAccessKey: "SK", SecretSet: true}}
			rdb := multiCoreRedis(t, append([]string{"a"}, c.cores...)...)
			if c.job {
				rdb.Set(context.Background(), "dylaris:storagemigration:lock", "job-1", 0)
			}
			h := NewStorageConnectionsHandler(testDeps(Deps{Store: fs, Redis: rdb}))
			body, _ := json.Marshal(map[string]interface{}{
				"name": "nas", "provider": "s3", "config": c.config, "accessKey": "AK", "secretAccessKey": c.secret, "relocate": c.relocate})
			rw := httptest.NewRecorder()
			h.UpdateConnection(rw, mux.SetURLVars(httptest.NewRequest(http.MethodPatch, "/api/storage-connections/5", bytes.NewReader(body)), map[string]string{"id": "5"}))
			if rw.Code != c.want {
				t.Fatalf("status = %d, want %d (%s)", rw.Code, c.want, rw.Body.String())
			}
			if wrote := fs.updated+fs.secretSets > 0; wrote != (c.want == 200) {
				t.Fatalf("wrote = %v on a %d", wrote, rw.Code)
			}
		})
	}
}

// Core storage cannot be repointed under a running migration: the job deletes
// the source it read, which this save could have made live again.
func TestCoreStorageSaveIsRefusedWhileAMigrationRuns(t *testing.T) {
	fs := newCoreStorageConnFakeStore(nil, nil)
	rdb := multiCoreRedis(t, "core-a")
	rdb.Set(context.Background(), "dylaris:storagemigration:lock", "job-1", 0)
	h := NewCoreStorageHandler(testDeps(Deps{Store: fs, Redis: rdb}))
	body, _ := json.Marshal(corestorage.Config{Backend: "path", Path: "/mnt/new", PathConfirmed: true})
	rw := httptest.NewRecorder()
	h.SaveConfig(rw, httptest.NewRequest(http.MethodPost, "/api/settings/core-storage", bytes.NewReader(body)))
	if rw.Code != http.StatusConflict || fs.KV[corestorage.KeyBackend] != "" {
		t.Fatalf("status = %d, backend = %q; want a 409 that writes nothing", rw.Code, fs.KV[corestorage.KeyBackend])
	}
}

// sharedRootStore adds the storage connections and template counts the
// source-delete check reads.
type sharedRootStore struct {
	*storageMigrationFakeStore
	conns     []models.StorageConnection
	templates map[int]int
}

func (f *sharedRootStore) ListStorageConnections() ([]models.StorageConnection, error) {
	return f.conns, nil
}
func (f *sharedRootStore) CountTemplatesOnStorageConnection(id int) (int, error) {
	return f.templates[id], nil
}
func (f *sharedRootStore) GetStorageConnection(id int) (*models.StorageConnection, error) {
	for i := range f.conns {
		if f.conns[i].ID == id {
			return &f.conns[i], nil
		}
	}
	return nil, errors.New("no such connection")
}

// Deleting the Core storage source takes the whole root, so it is refused
// while something the switch does not repoint keeps data there (C2-159).
func TestCoreStorageSourceDeleteSparesOtherConsumers(t *testing.T) {
	connCfg := func(bucket, prefix string) json.RawMessage {
		b, _ := json.Marshal(corestorage.ConnectionConfig{Endpoint: "https://s3.example", Bucket: bucket, Prefix: prefix})
		return b
	}
	conns := []models.StorageConnection{
		{ID: 1, Name: "core", Provider: "s3", Config: connCfg("b", "")},
		{ID: 2, Name: "other", Provider: "s3", Config: connCfg("other", "")},
	}
	backup := func(provider, cfg string) []models.BackupStorage {
		return []models.BackupStorage{{ID: 1, Name: "bk", Provider: provider, Config: json.RawMessage(cfg)}}
	}
	owned := func(cfg string) []models.BackupStorage {
		bs, owner := backup("s3", cfg), "user-1"
		bs[0].OwnerID = &owner
		return bs
	}
	cases := []struct {
		name      string
		settings  map[string]string
		storages  []models.BackupStorage
		templates map[int]int
		wantErr   bool
	}{
		{name: "nothing else on it"},
		{name: "backups on the same connection", storages: backup("connection", `{"connectionId":1}`), wantErr: true},
		{name: "backups on another connection", storages: backup("connection", `{"connectionId":2}`)},
		{name: "backups on core storage follow the switch", storages: backup("core-storage", `{}`)},
		{name: "s3 backups in the same bucket", storages: backup("s3", `{"endpoint":"https://s3.example","bucket":"b","prefix":"x"}`), wantErr: true},
		{name: "a user's own s3 backups in the same bucket", storages: owned(`{"endpoint":"https://s3.example","bucket":"b","prefix":"my-backups"}`), wantErr: true},
		{name: "a user's own s3 backups in another bucket", storages: owned(`{"endpoint":"https://s3.example","bucket":"mine"}`)},
		{name: "unreadable backup config", storages: backup("connection", `{`), wantErr: true},
		{name: "templates on the same connection", templates: map[int]int{1: 3}, wantErr: true},
		{name: "new templates default to the same connection", settings: map[string]string{services.TemplatesStorageConnectionKey: "1"}, wantErr: true},
		{name: "modpacks on the same connection", settings: map[string]string{corestorage.KeyModpackConnectionID: "1"}, wantErr: true},
		{name: "modpacks on core storage follow the switch", settings: map[string]string{"modpack_storage_provider": "core-storage"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fs := &sharedRootStore{storageMigrationFakeStore: newStorageMigrationFakeStore(), conns: conns, templates: c.templates}
			fs.kv[corestorage.KeyConnectionID] = "1"
			for k, v := range c.settings {
				fs.kv[k] = v
			}
			fs.storages = c.storages
			res := newResolver(testDeps(Deps{Store: fs}))
			check, err := res.SourceDeleteCheck(context.Background(), CoreStorageDataSetID)
			if err != nil {
				t.Fatalf("SourceDeleteCheck: %v", err)
			}
			if err := check(context.Background()); (err != nil) != c.wantErr {
				t.Fatalf("err = %v, want error %v", err, c.wantErr)
			}
		})
	}
}

// The switch repoints Core storage before the delete, so the check that runs in
// between must still be about the source: a consumer at the target is no reason
// to refuse, and one that moved onto the source since Start is.
func TestSourceDeleteCheckStaysOnTheSourceAfterTheSwitch(t *testing.T) {
	conn := func(id int, bucket string) models.StorageConnection {
		b, _ := json.Marshal(corestorage.ConnectionConfig{Endpoint: "https://s3.example", Bucket: bucket})
		return models.StorageConnection{ID: id, Name: bucket, Provider: "s3", Config: b, AccessKey: "AK", SecretAccessKey: "SK"}
	}
	cases := []struct {
		name    string
		late    string // default template connection saved while the job runs
		wantErr bool
	}{
		{"templates on the target", "2", false},
		{"templates on the source", "1", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fs := &sharedRootStore{storageMigrationFakeStore: newStorageMigrationFakeStore(), conns: []models.StorageConnection{conn(1, "src"), conn(2, "tgt")}}
			fs.kv[corestorage.KeyConnectionID] = "1"
			res := newResolver(testDeps(Deps{Store: fs, Redis: multiCoreRedis(t, "core-a")}))
			ctx := context.Background()
			check, err := res.SourceDeleteCheck(ctx, CoreStorageDataSetID)
			if err != nil {
				t.Fatalf("SourceDeleteCheck: %v", err)
			}
			if err := check(ctx); err != nil {
				t.Fatalf("at Start: %v", err)
			}
			fs.kv[services.TemplatesStorageConnectionKey] = c.late
			if err := res.SwitchConfig(ctx, CoreStorageDataSetID, services.StorageTargetConfig{ConnectionID: 2}, services.StorageLocationPin{}); err != nil {
				t.Fatalf("SwitchConfig: %v", err)
			}
			if err := check(ctx); (err != nil) != c.wantErr {
				t.Fatalf("before the delete: err = %v, want error %v", err, c.wantErr)
			}
		})
	}
}

// The switch persists what the copy went to and what it was copied from; if
// either resolves elsewhere now, nothing is switched (C2-163, C2-172).
func TestSwitchConfigRefusesALocationThatMovedSinceStart(t *testing.T) {
	cfgFor := func(prefix string) json.RawMessage {
		b, _ := json.Marshal(corestorage.ConnectionConfig{Endpoint: "https://s3.example", Bucket: "b", Prefix: prefix})
		return b
	}
	pinned := services.StorageLocationPin{Source: "path:/mnt/shared", Target: "s3:https://s3.example/b/copied"}
	cases := []struct {
		name       string
		connPrefix string
		corePath   string
		wantErr    bool
	}{
		{"unchanged", "copied", "/mnt/shared", false},
		{"target connection edited", "elsewhere", "/mnt/shared", true},
		{"source config changed", "copied", "/mnt/other", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fs := &sharedRootStore{storageMigrationFakeStore: newStorageMigrationFakeStore(), conns: []models.StorageConnection{
				{ID: 5, Name: "nas", Provider: "s3", Config: cfgFor(c.connPrefix), AccessKey: "AK", SecretAccessKey: "SK"}}}
			configuredPathStorage(t, fs.storageMigrationFakeStore)
			fs.kv[corestorage.KeyPath] = c.corePath
			res := newResolver(testDeps(Deps{Store: fs, Redis: multiCoreRedis(t, "core-a")}))
			err := res.SwitchConfig(context.Background(), CoreStorageDataSetID, services.StorageTargetConfig{ConnectionID: 5}, pinned)
			if (err != nil) != c.wantErr {
				t.Fatalf("err = %v, want error %v", err, c.wantErr)
			}
			if switched := fs.kv[corestorage.KeyConnectionID] == "5"; switched == c.wantErr {
				t.Fatalf("switched = %v with err %v", switched, err)
			}
		})
	}
}
