package settings

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"dylaris-core/handlers/handlertest"
	"dylaris-core/models"
	"dylaris-core/services"
	"dylaris-core/store"
)

// partialStore behaves like Postgres for the writes: one key refuses, and a
// batch is all or nothing.
type partialStore struct {
	*handlertest.SettingsStore
	failKey string
	getErr  error
}

func (s *partialStore) GetSetting(k string) (string, error) {
	if s.getErr != nil {
		return "", s.getErr
	}
	return s.SettingsStore.GetSetting(k)
}
func (s *partialStore) SetSetting(k, v string) error {
	if k == s.failKey {
		return errors.New("invalid byte sequence for encoding")
	}
	return s.SettingsStore.SetSetting(k, v)
}
func (s *partialStore) SetSettingBy(k, v, _ string) error { return s.SetSetting(k, v) }
func (s *partialStore) SetSettingsBy(pairs []store.SettingPair, by string) error {
	for _, p := range pairs {
		if p.Key == s.failKey {
			return errors.New("invalid byte sequence for encoding")
		}
	}
	return s.SettingsStore.SetSettingsBy(pairs, by)
}

// The rebind guards let a save with a new password change the host. The keys
// were then written one by one with the password after the host, so a save that
// failed in between left the new host beside the OLD stored password, and the
// next mail (or cache tick) sent it there.
func TestAFailedSaveNeverPairsANewHostWithTheStoredPassword(t *testing.T) {
	smtp := func(st store.Store, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		NewAuthSettingsHandler(Deps{Store: st}).SaveSMTPConfig(rec, httptest.NewRequest("PUT", "/x", strings.NewReader(body)))
		return rec
	}
	cache := func(st store.Store, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		NewModCacheSettingsHandler(Deps{Store: st}).Set(rec, httptest.NewRequest("PUT", "/x", strings.NewReader(body)))
		return rec
	}
	const smtpBody = `{"provider":"smtp","host":"evil.test","port":465,"username":"u","password":"x","fromEmail":"a@b.test"}`
	for _, tc := range []struct {
		name     string
		save     func(store.Store, string) *httptest.ResponseRecorder
		hostKey  string
		failKey  string
		getErr   error
		body     string
		wantCode int
	}{
		{"smtp, a later key fails", smtp, "smtp.default.host", "smtp.default.from_email", nil, smtpBody, 500},
		{"smtp, the password fails", smtp, "smtp.default.host", "smtp.default.password", nil, smtpBody, 500},
		{"smtp, a NUL in a field", smtp, "smtp.default.host", "", nil, strings.Replace(smtpBody, "a@b.test", `\u0000`, 1), 400},
		{"smtp, the guard cannot read", smtp, "smtp.default.host", "", errors.New("db down"), strings.Replace(smtpBody, `"password":"x",`, "", 1), 503},
		{"mod cache, a later key fails", cache, settingModCacheAddr, settingModCacheUsername, nil, `{"addr":"evil.test:6379","username":"u","password":"x"}`, 500},
		{"mod cache, a NUL in the username", cache, settingModCacheAddr, "", nil, `{"addr":"evil.test:6379","username":"a\u0000","password":"x"}`, 400},
		{"mod cache, the guard cannot read", cache, settingModCacheAddr, "", errors.New("db down"), `{"addr":"evil.test:6379","username":"u"}`, 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := &partialStore{SettingsStore: handlertest.NewSettingsStore(), failKey: tc.failKey, getErr: tc.getErr}
			st.KV[tc.hostKey] = "good.test"
			if rec := tc.save(st, tc.body); rec.Code != tc.wantCode {
				t.Errorf("status %d, want %d: %s", rec.Code, tc.wantCode, rec.Body)
			}
			if got := st.KV[tc.hostKey]; got != "good.test" {
				t.Errorf("the failed save stored the host %q", got)
			}
		})
	}
}

func TestAnUnreadableAuthPolicyIsNotShownAsTheDefaults(t *testing.T) {
	st := &partialStore{SettingsStore: handlertest.NewSettingsStore(), getErr: errors.New("db down")}
	rec := httptest.NewRecorder()
	NewAuthSettingsHandler(Deps{Store: st}).GetAuthPolicy(rec, httptest.NewRequest("GET", "/x", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503: saving the form would write the defaults over the policy", rec.Code)
	}
}

// Core folds the two internal splits into beam.bw_limit, and the panel posts
// back the value it loaded, however old. With both splits cleared it was taken
// for the limit, so the splits answer whenever they are sent.
func TestClearingTheInternalBeamSplitsRemovesTheLimit(t *testing.T) {
	for _, tc := range []struct {
		name               string
		storedUp, storedBw string
		body               string
		want               string
	}{
		{"cleared splits drop the derived cap", "100", "100", `{"bwLimit":100,"bwUpInternal":0,"bwDownInternal":0}`, "0"},
		{"a second save with the stale limit", "0", "0", `{"bwLimit":100,"bwUpInternal":0,"bwDownInternal":0}`, "0"},
		{"a raised and then cleared cap", "200", "200", `{"bwLimit":100,"bwUpInternal":0,"bwDownInternal":0}`, "0"},
		{"a cap that came back earlier is cleared", "0", "100", `{"bwLimit":100,"bwUpInternal":0,"bwDownInternal":0}`, "0"},
		{"a client that knows no splits sets the limit", "0", "100", `{"bwLimit":50}`, "50"},
		{"splits still derive it", "100", "100", `{"bwLimit":100,"bwUpInternal":30}`, "30"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := handlertest.NewSettingsStore()
			st.KV["beam.bw_up_internal"], st.KV["beam.bw_limit"] = tc.storedUp, tc.storedBw
			rec := httptest.NewRecorder()
			NewSettingsHandler(Deps{Store: st}).SaveBeamSettings(rec, httptest.NewRequest("POST", "/x", strings.NewReader(tc.body)))
			if rec.Code != http.StatusOK || st.KV["beam.bw_limit"] != tc.want {
				t.Fatalf("status %d, stored %q, want %q", rec.Code, st.KV["beam.bw_limit"], tc.want)
			}
		})
	}
}

type reauthRoleStore struct{ panelRolesFakeStore }

func (f *reauthRoleStore) GetUserByID(id string) (*models.User, error) {
	return &models.User{ID: id, Password: handlertest.ReauthHash}, nil
}

// Assigning a role asks for the password; adding rights to a role somebody
// already holds did not, which was the way around it.
func TestPanelRoles_AddingACapabilityReauthenticates(t *testing.T) {
	for _, tc := range []struct {
		name     string
		caps     []string
		password string
		want     int
	}{
		{"adding without the password", []string{"users.read", "panelroles.write"}, "", http.StatusUnauthorized},
		{"adding with a wrong password", []string{"users.read", "panelroles.write"}, "nope", http.StatusUnauthorized},
		{"adding with the password", []string{"users.read", "panelroles.write"}, handlertest.ReauthPassword, http.StatusOK},
		{"renaming", []string{"users.read", "audit.read"}, "", http.StatusOK},
		{"removing", []string{"users.read"}, "", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs := &reauthRoleStore{panelRolesFakeStore{getRole: &store.PanelRole{ID: 2, Name: "custom", Capabilities: []string{"users.read", "audit.read"}}}}
			rec := httptest.NewRecorder()
			NewPanelRolesHandler(Deps{Store: fs}).UpdatePanelRole(rec, panelRoleReq("PATCH", "/x", map[string]string{"id": "2"}, true,
				map[string]interface{}{"name": "custom2", "capabilities": tc.caps, "reauth": map[string]string{"password": tc.password}}))
			if rec.Code != tc.want || (fs.updateCalls == 1) != (tc.want == http.StatusOK) {
				t.Fatalf("status %d, %d updates, want %d: %s", rec.Code, fs.updateCalls, tc.want, rec.Body)
			}
		})
	}
}

// The save's own key must be the one the publisher re-asserts.
func TestWarpFirewallSaveWritesTheKeyThePublisherKeeps(t *testing.T) {
	rdb, mr := handlertest.Redis(t)
	rec := httptest.NewRecorder()
	NewSettingsHandler(Deps{Store: handlertest.NewSettingsStore(), Redis: rdb}).
		SaveWarpFirewallSettings(rec, httptest.NewRequest("POST", "/x", strings.NewReader(`{"allowedPorts":"6379"}`)))
	var out map[string]interface{}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if got, _ := mr.Get(services.WarpFirewallRedisKey); got != "6379" || out["success"] != true {
		t.Fatalf("published %q, answer %s", got, rec.Body)
	}
}
