package auth

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"dylaris-core/models"
	"dylaris-core/store"

	"github.com/alicebob/miniredis/v2"
	"github.com/gorilla/mux"
	"github.com/pquerna/otp/totp"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"
)

// unreadablePolicyStore answers every user query and fails every settings read,
// which is what one slow settings snapshot load looks like.
type unreadablePolicyStore struct {
	resetAnswerStore
	user *models.User
}

func (f *unreadablePolicyStore) GetSetting(string) (string, error) {
	return "", errors.New("context deadline exceeded")
}
func (f *unreadablePolicyStore) GetUserByUsername(string) (*models.User, error) { return f.user, nil }
func (f *unreadablePolicyStore) GetUserByEmail(string) (*models.User, error) {
	return nil, sql.ErrNoRows
}
func (f *unreadablePolicyStore) UpdateLastLoginAt(string) error { return nil }

// The policy's defaults are the permissive answer: no forced 2FA, no verified
// address, no security answers at reset. A failed settings read must refuse
// rather than decide with them.
func TestAnUnreadableAuthPolicyRefuses(t *testing.T) {
	hash, _ := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	st := &unreadablePolicyStore{user: &models.User{ID: "u1", Username: "alice", Password: string(hash), IsAdmin: true}}
	d := Deps{Store: st}
	const resetBody = `{"token":"abcdefghijklmnopqrstuvwxyz","password":"a-long-new-password"}`
	for _, tc := range []struct {
		name string
		h    http.HandlerFunc
		body string
	}{
		{"login", NewAuthHandler(d, "k").LoginHandler, `{"username":"alice","password":"pw"}`},
		{"reset password", NewPasswordResetHandler(d).ResetPassword, resetBody},
		{"validate reset link", NewPasswordResetHandler(d).ValidateResetToken, resetBody},
		{"forgot password", NewPasswordResetHandler(d).ForgotPassword, `{"email":"a@example.test"}`},
		{"register", NewRegistrationHandler(d).Register, `{}`},
		{"resend verification", NewRegistrationHandler(d).ResendVerification, `{"email":"a@example.test"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			tc.h(rec, httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(tc.body)))
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("status %d, want 503: %s", rec.Code, rec.Body)
			}
			if st.resets != 0 || len(rec.Result().Cookies()) != 0 {
				t.Fatal("the request went through on the default policy")
			}
		})
	}
}

type unreadableAnswersStore struct{ resetAnswerStore }

func (f *unreadableAnswersStore) GetUserSecurityQuestionsRaw(string) (string, error) {
	return "", errors.New("connection reset")
}
func (f *unreadableAnswersStore) GetUserSecurityQuestions(string) ([]string, error) {
	return nil, errors.New("connection reset")
}

// The stored answers read "" on an error, which is also what an account without
// questions reads, so a failed read skipped the required check.
func TestAResetIsRefusedWhenTheSecurityAnswersCannotBeRead(t *testing.T) {
	st := &unreadableAnswersStore{}
	h := NewPasswordResetHandler(Deps{Store: st})
	if rec := resetWithAnswer(h, "x"); rec.Code != http.StatusServiceUnavailable || st.resets != 0 {
		t.Fatalf("status %d, resets %d, want 503 and no reset", rec.Code, st.resets)
	}
	rec := httptest.NewRecorder()
	h.ValidateResetToken(rec, httptest.NewRequest("POST", "/x", strings.NewReader(`{"token":"abcdefghijklmnopqrstuvwxyz"}`)))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("validate: status %d, want 503 rather than a form without the questions", rec.Code)
	}
}

// policyFakeStore is sessionsFakeStore with settings.
type policyFakeStore struct {
	sessionsFakeStore
	settings map[string]string
}

func (f *policyFakeStore) GetSetting(k string) (string, error)         { return f.settings[k], nil }
func (f *policyFakeStore) UpdateUserPassword(string, string) error     { return nil }
func (f *policyFakeStore) SetUserTOTPBackupCodes(string, string) error { return nil }

// Only the login enforces the 2FA policy, so a handler that replaces the
// caller's session must not hand one to an account the login would stop. Turning
// 2FA off gave back a session of up to 90 days without a second factor.
func TestNoFreshSessionWithoutTheRequiredSecondFactor(t *testing.T) {
	hash, _ := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	secret := freshTOTPSecret(t)
	const admins, all = "auth.require_2fa_for_admins", "auth.require_2fa_for_all_users"
	disable := func(t *testing.T, h *AuthHandler) *httptest.ResponseRecorder {
		code, _ := totp.GenerateCode(secret, time.Now())
		return postJSONAs(t, h.DisableTOTPHandler, "alice", DisableTOTPRequest{Password: "pw", Code: code})
	}
	password := func(t *testing.T, h *AuthHandler) *httptest.ResponseRecorder {
		next := "a-long-new-password"
		return postJSONAs(t, h.UpdateProfileHandler, "alice", UpdateRequest{OldPassword: "pw", NewPassword: &next})
	}
	everywhere := func(t *testing.T, h *AuthHandler) *httptest.ResponseRecorder {
		return postJSONAs(t, h.LogoutEverywhere, "alice", struct{}{})
	}
	for _, tc := range []struct {
		name        string
		call        func(*testing.T, *AuthHandler) *httptest.ResponseRecorder
		policy      string
		admin       bool
		enrolled    bool
		wantSession bool
	}{
		{"disable, admin under the admin policy", disable, admins, true, true, false},
		{"disable, user under the all-users policy", disable, all, false, true, false},
		{"disable, user under the admin policy", disable, admins, false, true, true},
		{"disable, no policy", disable, "", true, true, true},
		{"password change without 2FA under the policy", password, admins, true, false, false},
		{"password change, no policy", password, "", true, false, true},
		{"sign out everywhere without 2FA under the policy", everywhere, all, false, false, false},
		{"sign out everywhere with 2FA under the policy", everywhere, all, false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := &models.User{ID: "u1", Username: "alice", Password: string(hash), IsAdmin: tc.admin}
			if tc.enrolled {
				u.Is2FAEnabled, u.TOTPSecret = true, secret
			}
			st := &policyFakeStore{sessionsFakeStore{user: u}, map[string]string{tc.policy: "true"}}
			rec := tc.call(t, NewAuthHandler(Deps{Store: st}, testJWTSecret))
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d: %s", rec.Code, rec.Body)
			}
			got := strings.Contains(rec.Body.String(), `"token"`)
			for _, c := range rec.Result().Cookies() {
				got = got || (strings.Contains(c.Name, "dylaris_session") && c.Value != "")
			}
			if got != tc.wantSession {
				t.Fatalf("handed a session = %v, want %v", got, tc.wantSession)
			}
		})
	}
}

// Reauth limits password guesses per account because a borrowed session is
// what such an attacker holds. Four handlers compared the password on their own
// and had only the per-IP limit. They share one counter with it.
func TestEveryOwnPasswordCheckIsLimitedPerAccount(t *testing.T) {
	hash, _ := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	secret := freshTOTPSecret(t)
	type call func(t *testing.T, h *AuthHandler, pw string) int
	for _, tc := range []struct {
		name     string
		enrolled bool
		call     call
	}{
		{"profile", false, func(t *testing.T, h *AuthHandler, pw string) int {
			return postJSONAs(t, h.UpdateProfileHandler, "alice", UpdateRequest{OldPassword: pw}).Code
		}},
		{"2fa verify", false, func(t *testing.T, h *AuthHandler, pw string) int {
			code, _ := totp.GenerateCode(secret, time.Now())
			return postJSONAs(t, h.VerifyTOTPHandler, "alice", VerifyTOTPRequest{Secret: secret, Code: code, Password: pw}).Code
		}},
		{"2fa disable", true, func(t *testing.T, h *AuthHandler, pw string) int {
			code, _ := totp.GenerateCode(secret, time.Now())
			return postJSONAs(t, h.DisableTOTPHandler, "alice", DisableTOTPRequest{Password: pw, Code: code}).Code
		}},
		{"backup codes", true, func(t *testing.T, h *AuthHandler, pw string) int {
			code, _ := totp.GenerateCode(secret, time.Now())
			return postJSONAs(t, h.RegenerateBackupCodesHandler, "alice", DisableTOTPRequest{Password: pw, Code: code}).Code
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mr := miniredis.RunT(t)
			rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
			t.Cleanup(func() { _ = rdb.Close() })
			u := &models.User{ID: "u1", Username: "alice", Password: string(hash)}
			if tc.enrolled {
				u.Is2FAEnabled, u.TOTPSecret = true, secret
			}
			h := NewAuthHandler(Deps{Store: &policyFakeStore{sessionsFakeStore{user: u}, nil}, Redis: rdb}, testJWTSecret)

			for i := 0; i < wrongPasswordReauthLimit-1; i++ {
				if got := tc.call(t, h, "wrong"); got != http.StatusForbidden {
					t.Fatalf("wrong password %d: status %d, want 403", i+1, got)
				}
			}
			saved, savedUser := *u, u
			if got := tc.call(t, h, "pw"); got != http.StatusOK {
				t.Fatalf("right password inside the limit: status %d", got)
			}
			*savedUser = saved
			if mr.Exists(wrongPasswordReauthKey("u1")) {
				t.Fatal("a right password left the count standing")
			}
			for i := 0; i < wrongPasswordReauthLimit; i++ {
				tc.call(t, h, "wrong")
			}
			if got := tc.call(t, h, "pw"); got != http.StatusTooManyRequests {
				t.Fatalf("right password past the limit: status %d, want 429", got)
			}
		})
	}
}

type faultyKeyStore struct {
	*apiKeysAuthFakeStore
	keyErr error
}

func (f *faultyKeyStore) GetAPIKeyByHash(h string) (*models.APIKey, error) {
	if f.keyErr != nil {
		return nil, f.keyErr
	}
	return f.apiKeysAuthFakeStore.GetAPIKeyByHash(h)
}

// A database fault is not an answer about the key. It read as "Invalid key",
// which makes an integrator drop a working key, and it was charged to the
// caller's address as a guess, so a 429 outlived the fault.
func TestADatabaseFaultIsNotAnAnswerAboutTheKey(t *testing.T) {
	down := errors.New("connection refused")
	owner := &models.User{ID: "owner-1", Username: "owner"}
	for _, tc := range []struct {
		name        string
		break_      func(*faultyKeyStore)
		want        int
		wantCharged bool
	}{
		{"key lookup down", func(f *faultyKeyStore) { f.keyErr = down }, http.StatusServiceUnavailable, false},
		{"owner lookup down", func(f *faultyKeyStore) { f.getUserErr = down }, http.StatusServiceUnavailable, false},
		{"server lookup down", func(f *faultyKeyStore) { f.getServerErr = down }, http.StatusServiceUnavailable, false},
		{"unknown key", func(f *faultyKeyStore) { f.keyErr = store.ErrAPIKeyNotFound }, http.StatusUnauthorized, true},
		{"owner gone", func(f *faultyKeyStore) { f.users = map[string]*models.User{} }, http.StatusUnauthorized, true},
		{"server gone", func(f *faultyKeyStore) { f.servers = nil }, http.StatusNotFound, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs := &faultyKeyStore{apiKeysAuthFakeStore: externalFixture([]string{"overview.read"}, []string{"uuid-a"}, owner,
				map[string]*models.Server{"uuid-a": {ID: 10, UUID: "uuid-a", OwnerID: "owner-1"}})}
			base := newAPIKeysAuthHandler(fs.apiKeysAuthFakeStore)
			tc.break_(fs)
			d := base.d
			d.Store = fs
			h := NewAPIKeysHandler(d)
			rec := httptest.NewRecorder()
			h.APIKeyServerRoute("overview.read")(sentinelInner)(rec,
				externalRequest("GET", "/api/external/servers/uuid-a", map[string]string{"uuid": "uuid-a"}, ""))
			if rec.Code != tc.want {
				t.Fatalf("status %d, want %d: %s", rec.Code, tc.want, rec.Body)
			}
			if charged := h.ipLimiter.Exhausted("192.0.2.1", 1); charged != tc.wantCharged {
				t.Fatalf("charged to the address = %v, want %v", charged, tc.wantCharged)
			}
		})
	}
}

type keyRecordStore struct{ *apiKeysAuthFakeStore }

func (f *keyRecordStore) GetNodeByID(id int) (*models.Node, error) {
	return &models.Node{ID: id}, nil
}

// A key holds the capabilities it was minted with. Both reads judged the OWNER,
// so a stats.read key got the JVM flags and the start command, which can carry
// secrets, and the node's address.
func TestExternalServerRecordsFollowTheKeysOwnCaps(t *testing.T) {
	full := func() models.Server {
		return models.Server{ID: 10, UUID: "uuid-a", OwnerID: "owner-1", Role: "owner", NodeID: 3, NodeOwnerLoaded: true, NodeAddress: "203.0.113.9",
			ExtraJvmFlags: "-Dtoken=SECRET", StartCommand: "java -Dtoken=SECRET", Cpuset: "0-3"}
	}
	for _, tc := range []struct {
		perms            []string
		admin            bool
		settings, adress bool
		allowed          string // the operator's list for user keys
	}{
		{[]string{"overview.read"}, false, false, false, ""},
		{[]string{"overview.read"}, true, false, false, ""},
		{[]string{"overview.read", "sftp.access"}, true, false, true, ""},
		{[]string{"overview.read", "server.settings.write"}, false, true, false, ""},
		{[]string{"overview.read", "sftp.access"}, false, false, true, ""},
		// Taken off the list after the key was minted. An admin's key is not on it.
		{[]string{"overview.read", "server.settings.write", "sftp.access"}, false, false, false, "overview.read"},
		{[]string{"overview.read", "server.settings.write"}, false, true, false, "overview.read,server.settings.write"},
		{[]string{"overview.read", "server.settings.write", "sftp.access"}, true, true, true, "overview.read"},
	} {
		for _, list := range []bool{true, false} {
			t.Run(fmt.Sprintf("%v admin=%v list=%v allowed=%v", tc.perms, tc.admin, list, tc.allowed), func(t *testing.T) {
				owner := &models.User{ID: "owner-1", Username: "owner", IsAdmin: tc.admin}
				srv := full()
				fs := externalFixture(tc.perms, []string{"uuid-a"}, owner, map[string]*models.Server{"uuid-a": &srv})
				fs.ownedServers, fs.fleetServers = []models.Server{full()}, []models.Server{full()}
				fs.settings = map[string]string{"routing_mode": "gateway", "file_access_mode": "sftp", "apikeys_user_allowed_caps": tc.allowed}
				d := newAPIKeysAuthHandler(fs).d
				d.Store = &keyRecordStore{fs}
				h := NewAPIKeysHandler(d)
				route, vars, next := h.APIKeyServerRoute("overview.read"), map[string]string{"uuid": "uuid-a"}, http.HandlerFunc(h.GetExternalServer)
				if list {
					route, vars, next = h.APIKeyOwnerRoute(""), nil, h.ListExternalServers
				}
				rec := httptest.NewRecorder()
				route(next)(rec, mux.SetURLVars(externalRequest("GET", "/x", vars, ""), vars))
				if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "uuid-a") {
					t.Fatalf("status %d: %s", rec.Code, rec.Body)
				}
				if got := strings.Contains(rec.Body.String(), "SECRET"); got != tc.settings {
					t.Errorf("settings fields shown = %v, want %v", got, tc.settings)
				}
				if got := strings.Contains(rec.Body.String(), "203.0.113.9"); got != tc.adress {
					t.Errorf("node address shown = %v, want %v", got, tc.adress)
				}
			})
		}
	}
}

// demoMovedStore is a replica whose cached settings still name the demo
// account although it was cleared. FreshSettings on a fake reads GetSetting, so
// the second read is the fresh one.
type demoMovedStore struct {
	demoLoginStore
	reads int
}

func (f *demoMovedStore) GetSetting(string) (string, error) {
	if f.reads++; f.reads > 1 {
		return "", nil
	}
	return "u-demo", nil
}

// Clearing the demo account ends its sessions; one minted from a stale setting
// right after that would be an unrestricted session on an ordinary account.
func TestADemoLoginIsRefusedOnceTheDesignationIsGone(t *testing.T) {
	st := &demoMovedStore{demoLoginStore: demoLoginStore{demoStaffStore{user: &models.User{ID: "u-demo", Username: "demo"}}}}
	rw := httptest.NewRecorder()
	(&AuthHandler{d: Deps{Store: st, StoreEnabled: true}, jwtKey: []byte("k")}).DemoLogin(rw, httptest.NewRequest("POST", "/x", nil))
	if rw.Code != http.StatusNotFound || len(rw.Result().Cookies()) != 0 {
		t.Fatalf("status %d, want 404 and no session", rw.Code)
	}
}
