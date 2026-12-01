package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"dylaris-core/authz"
	"dylaris-core/models"
	"dylaris-core/store"
)

type profileSupportStore struct {
	store.Store
	caps []string
}

func (f *profileSupportStore) GetUserPanelAuthz(string) (*int, store.CapOverrides, error) {
	id := 1
	return &id, store.CapOverrides{}, nil
}
func (f *profileSupportStore) GetPanelRole(int) (*store.PanelRole, error) {
	return &store.PanelRole{ID: 1, Capabilities: f.caps}, nil
}

// A supporter made through the panel-role screen keeps users.role "user", so
// the panel, which can only see the profile, hid the whole ticket inbox from
// somebody Core lets work it. The profile says what Core decided.
func TestProfileCarriesTheEffectiveTicketRights(t *testing.T) {
	cases := []struct {
		name            string
		user            models.User
		caps            []string
		support, manage bool
	}{
		{"plain user", models.User{Role: "user"}, nil, false, false},
		{"panel role, read and write", models.User{Role: "user"}, []string{"tickets.read", "tickets.write"}, true, true},
		{"panel role, read only", models.User{Role: "user"}, []string{"tickets.read"}, true, false},
		{"legacy support role", models.User{Role: "support"}, nil, true, true},
		{"admin", models.User{Role: "admin", IsAdmin: true}, nil, true, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fs := &profileSupportStore{caps: c.caps}
			h := &AuthHandler{d: Deps{Store: fs, Authz: authz.NewResolver(fs)}}
			u := c.user
			u.ID, u.Username = "u1", "alice"
			ctx := context.WithValue(authz.WithUser(context.Background(), &u), "username", "alice")
			rec := httptest.NewRecorder()
			h.GetProfileHandler(rec, httptest.NewRequest(http.MethodGet, "/api/auth/profile", nil).WithContext(ctx))
			var body struct {
				User struct {
					Username         string `json:"username"`
					IsSupport        bool   `json:"isSupport"`
					CanManageTickets bool   `json:"canManageTickets"`
				} `json:"user"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if body.User.Username != "alice" || body.User.IsSupport != c.support || body.User.CanManageTickets != c.manage {
				t.Errorf("user = %+v, want support %v manage %v", body.User, c.support, c.manage)
			}
		})
	}
}
