package users

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"dylaris-core/authz"
	"dylaris-core/handlers/handlertest"
	"dylaris-core/models"
	"dylaris-core/services/demo"
	"dylaris-core/store"
)

type demoTargetStore struct {
	userRoleFakeStore
	settingErr error
}

func (f *demoTargetStore) GetSetting(key string) (string, error) {
	if f.settingErr != nil || key != demo.AccountUUIDSetting {
		return "", f.settingErr
	}
	return testTargetID, nil
}

// Anyone can open a demo session, and one opened before a promotion carried it:
// only the next demo login checked for staff rights, so the public held the
// new role until those sessions ran out.
func TestTheDemoAccountCannotBeGivenStaffRights(t *testing.T) {
	role := func(body map[string]interface{}) func(*UserHandler) *httptest.ResponseRecorder {
		return func(h *UserHandler) *httptest.ResponseRecorder {
			rec := httptest.NewRecorder()
			h.SetUserRoleHandler(rec, setRoleReq(testTargetID, testOtherUserID, true, withReauth(body)))
			return rec
		}
	}
	panel := func(body map[string]interface{}) func(*UserHandler) *httptest.ResponseRecorder {
		return func(h *UserHandler) *httptest.ResponseRecorder {
			rec := httptest.NewRecorder()
			h.SetUserPanelRoleHandler(rec, setPanelRoleReq(testTargetID, testOtherUserID, true, withReauth(body)))
			return rec
		}
	}
	type m = map[string]interface{}
	for _, tc := range []struct {
		name       string
		call       func(*UserHandler) *httptest.ResponseRecorder
		hosted     bool
		settingErr error
		want       int
	}{
		{"admin role", role(m{"role": "admin"}), true, nil, http.StatusConflict},
		{"support role", role(m{"role": "support"}), true, nil, http.StatusConflict},
		{"back to user", role(m{"role": "user"}), true, nil, http.StatusOK},
		{"panel role", panel(m{"panelRoleId": 3}), true, nil, http.StatusConflict},
		{"a granted capability", panel(m{"grantCaps": []string{"nodes.read"}}), true, nil, http.StatusConflict},
		{"clearing the panel role", panel(m{}), true, nil, http.StatusOK},
		{"designation unreadable", panel(m{"panelRoleId": 3}), true, errors.New("db down"), http.StatusServiceUnavailable},
		{"no demo on a self-hosted build", panel(m{"panelRoleId": 3}), false, nil, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs := &demoTargetStore{settingErr: tc.settingErr, userRoleFakeStore: userRoleFakeStore{
				panelRole:  &store.PanelRole{ID: 3, Name: "support"},
				targetUser: &models.User{ID: testTargetID, Role: "user", Password: handlertest.ReauthHash},
			}}
			rec := tc.call(NewUserHandler(testDeps(Deps{Store: fs, StoreEnabled: tc.hosted})))
			if rec.Code != tc.want {
				t.Fatalf("status %d, want %d: %s", rec.Code, tc.want, rec.Body)
			}
			if tc.want != http.StatusOK && len(fs.setRoleCalls)+len(fs.setPanelRoleCalls)+len(fs.setOverridesCalls) > 0 {
				t.Fatal("the refused change was written")
			}
		})
	}
}

type pendingGuardStore struct {
	*keyedGuardStore
	withdrawn int
	err       error
	passwords int
}

func (f *pendingGuardStore) SetPendingEmail(_, email, token string) error {
	if email == "" && token == "" {
		f.withdrawn++
	}
	return f.err
}
func (f *pendingGuardStore) UpdateUserPassword(string, string) error { f.passwords++; return nil }

// Whoever had the account may have left an address change waiting; its link
// stayed good after the operator set a new password, and confirming it moved
// the next password reset to them.
func TestAnAdminPasswordResetWithdrawsAPendingAddress(t *testing.T) {
	captureAccountMail(t)
	for _, tc := range []struct {
		name          string
		pending       string
		err           error
		wantCode      int
		wantWithdrawn int
	}{
		{"pending change", "evil@example.test", nil, http.StatusOK, 1},
		{"none pending", "", nil, http.StatusOK, 0},
		{"withdrawal fails", "evil@example.test", errors.New("db down"), http.StatusInternalServerError, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := newGuardFakeStore()
			base.users[guardAdmin].Password = handlertest.ReauthHash
			base.users[guardMember].PendingEmail = tc.pending
			fs := &pendingGuardStore{keyedGuardStore: &keyedGuardStore{guardFakeStore: base}, err: tc.err}
			rec := httptest.NewRecorder()
			NewUserHandler(testDeps(Deps{Store: fs, Authz: authz.NewResolver(fs)})).ResetUserPassword(rec, guardRequest("PUT", guardAdmin, true, guardMember,
				`{"password":"a-brand-new-password","reauth":{"password":"`+handlertest.ReauthPassword+`"}}`))
			if rec.Code != tc.wantCode || fs.withdrawn != tc.wantWithdrawn || (fs.passwords == 1) != (tc.wantCode == http.StatusOK) {
				t.Fatalf("status %d, withdrawn %d, passwords %d: %s", rec.Code, fs.withdrawn, fs.passwords, rec.Body)
			}
		})
	}
}
