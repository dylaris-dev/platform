package servers

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"dylaris-core/handlers/handlertest"
	"dylaris-core/models"
)

type demoSwitchStore struct {
	demoStaffStore
	current string
	setErr  error
	ended   []string
	bumpErr error
}

func (f *demoSwitchStore) GetSetting(string) (string, error) { return f.current, nil }
func (f *demoSwitchStore) SetSetting(_, v string) error {
	if f.setErr == nil {
		f.current = v
	}
	return f.setErr
}
func (f *demoSwitchStore) BumpSessionEpoch(id string) (int, error) {
	if f.current == id {
		return 0, errors.New("ended while still the demo account: a login right after would outlive it")
	}
	f.ended = append(f.ended, id)
	return 1, f.bumpErr
}

// A demo session is read-only because its account is the designated one.
// Taking the designation away left every public session open as a normal one.
func TestTheOldDemoAccountsSessionsEndWithItsDesignation(t *testing.T) {
	for _, tc := range []struct {
		name, current, body string
		bumpErr             error
		want                int
		ended               []string
	}{
		{"cleared", "u-old", `{"username":""}`, nil, http.StatusOK, []string{"u-old"}},
		{"replaced", "u-old", `{"username":"demo"}`, nil, http.StatusOK, []string{"u-old"}},
		{"saved again", "u-demo", `{"username":"demo"}`, nil, http.StatusOK, nil},
		{"first one", "", `{"username":"demo"}`, nil, http.StatusOK, nil},
		{"could not end them", "u-old", `{"username":""}`, errors.New("db down"), http.StatusInternalServerError, []string{"u-old"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := &demoSwitchStore{demoStaffStore: demoStaffStore{user: &models.User{ID: "u-demo", Username: "demo"}}, current: tc.current, bumpErr: tc.bumpErr}
			rw := httptest.NewRecorder()
			(&ServerHandler{d: testDeps(Deps{Store: st, StoreEnabled: true})}).SetDemoAccount(rw, handlertest.AdminRequest("PUT", nil, tc.body))
			if rw.Code != tc.want || !slices.Equal(st.ended, tc.ended) {
				t.Fatalf("status %d (want %d), ended %v (want %v): %s", rw.Code, tc.want, st.ended, tc.ended, rw.Body)
			}
			if tc.want != http.StatusOK && st.current != tc.current {
				t.Fatalf("designation %q after a failed change, want %q so a retry finds it", st.current, tc.current)
			}
		})
	}
}
