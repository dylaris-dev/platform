package mods

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"dylaris-core/handlers/handlertest"
	"dylaris-core/services/corestorage"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// Leaving s3 leaves the connection: the form keeps posting its id, and the
// connection used to win over the provider the save reported (C2-162).
func TestModpackSettings_LeavingS3ClearsTheConnection(t *testing.T) {
	for _, provider := range []string{"", "local", "core-storage"} {
		fs := handlertest.NewSettingsStore()
		fs.KV["modpack_storage_provider"] = "s3"
		fs.KV[corestorage.KeyModpackConnectionID] = "7"
		body, _ := json.Marshal(modpackSettings{Provider: provider, ConnectionID: 7})
		rw := httptest.NewRecorder()
		newModpackSettingsTestHandler(fs).Set(rw, httptest.NewRequest(http.MethodPut, "/api/admin/settings/modpacks", bytes.NewReader(body)))
		if rw.Code != http.StatusOK || fs.KV[corestorage.KeyModpackConnectionID] != "" {
			t.Errorf("provider %q: status %d, connection %q; want 200 and no connection", provider, rw.Code, fs.KV[corestorage.KeyModpackConnectionID])
		}
	}
}

// An install an earlier save left on another provider with the connection
// still selected is served from the connection, so that is what Get reports.
func TestModpackSettings_GetShowsTheProviderAConnectionReallyUses(t *testing.T) {
	fs := handlertest.NewSettingsStore()
	fs.KV["modpack_storage_provider"] = "local"
	fs.KV[corestorage.KeyModpackConnectionID] = "7"
	rw := httptest.NewRecorder()
	newModpackSettingsTestHandler(fs).Get(rw, httptest.NewRequest(http.MethodGet, "/api/admin/settings/modpacks", nil))
	var got struct {
		Settings modpackSettings `json:"settings"`
	}
	_ = json.Unmarshal(rw.Body.Bytes(), &got)
	if got.Settings.Provider != "s3" {
		t.Errorf("provider = %q, want s3", got.Settings.Provider)
	}
}

// The storage half of this form cannot be repointed under a storage migration;
// the rest of it still saves.
func TestModpackSettings_StorageIsFixedWhileAMigrationRuns(t *testing.T) {
	for _, c := range []struct {
		name  string
		paths []string
		want  int
	}{
		{"same storage", []string{"/srv/a"}, http.StatusOK},
		{"another path", []string{"/srv/b"}, http.StatusConflict},
	} {
		t.Run(c.name, func(t *testing.T) {
			mr := miniredis.RunT(t)
			mr.Set("dylaris:storagemigration:lock", "job-1")
			fs := handlertest.NewSettingsStore()
			fs.KV["modpack_storage_provider"] = "local"
			fs.KV["modpack_storage_paths"] = `["/srv/a"]`
			h := newModpackSettingsTestHandler(fs)
			h.d.CoreStorage.Redis = redis.NewClient(&redis.Options{Addr: mr.Addr()})
			body, _ := json.Marshal(modpackSettings{Provider: "local", Paths: c.paths, UpdateCheckIntervalHours: 6})
			rw := httptest.NewRecorder()
			h.Set(rw, httptest.NewRequest(http.MethodPut, "/api/admin/settings/modpacks", bytes.NewReader(body)))
			if rw.Code != c.want {
				t.Fatalf("status = %d, want %d (%s)", rw.Code, c.want, rw.Body.String())
			}
			if got := fs.KV["modpack_storage_paths"]; got != `["/srv/a"]` {
				t.Fatalf("paths = %s", got)
			}
		})
	}
}
