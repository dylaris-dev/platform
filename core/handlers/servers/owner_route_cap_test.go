package servers

import (
	"bytes"
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"dylaris-core/models"
	"dylaris-core/services"
	"dylaris-core/store"

	"github.com/gorilla/mux"
)

type ownerCapStore struct {
	*proxyStampStore
	limit *int
	moved bool
}

func (f *ownerCapStore) GetGatewayRouteLimit(scope string) (*models.GatewayRouteLimit, error) {
	if scope != "user:new" {
		return nil, nil
	}
	return &models.GatewayRouteLimit{Scope: scope, MaxRoutes: f.limit}, nil
}
func (f *ownerCapStore) GetSetting(k string) (string, error) {
	if k == services.HosterDomainsSettingKey {
		return `[{"domain":"example.com"}]`, nil
	}
	return "", nil
}
func (f *ownerCapStore) ListServersByOwner(string) ([]models.Server, error) { return nil, nil }
func (f *ownerCapStore) ListCoreLinkRoutesByOwner(string) ([]store.CoreLinkRoute, error) {
	return []store.CoreLinkRoute{{Domain: "held.example.com", OwnerID: "new"}}, nil
}
func (f *ownerCapStore) UpdateServerOwner(int, *string) error { f.moved = true; return nil }

// The over-limit sweep cuts an owner off for holding more addresses than their
// cap, so a reassigned server must not put them there.
func TestAReassignedServerMustFitTheNewOwnersAddressCap(t *testing.T) {
	two, three := 2, 3
	for _, tc := range []struct {
		name  string
		limit *int
		route string // the second address, beside play.example.com
		want  int
	}{
		{"over the cap", &two, "two.example.com", 409},
		{"exactly the cap", &three, "two.example.com", 200},
		{"no cap", nil, "two.example.com", 200},
		{"own domains cost no address", &two, "play.theirown.net", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, mr := proxyStampState(t)
			fs := &ownerCapStore{proxyStampStore: d.Store.(*proxyStampStore), limit: tc.limit}
			d.Store = fs
			for _, domain := range []string{"play.example.com", tc.route} {
				mr.Set("route:"+domain, `{"domain":"`+domain+`","server_uuid":"backend"}`)
				mr.SAdd("sys:index:routes", domain)
			}
			r := httptest.NewRequest("PATCH", "/x", bytes.NewBufferString(`{"userId":"new"}`))
			ctx := context.WithValue(r.Context(), "isAdmin", true)
			ctx = context.WithValue(ctx, "userID", "admin")
			w := httptest.NewRecorder()
			(&ServerHandler{d: d}).AdminUpdateServerOwner(w, mux.SetURLVars(r.WithContext(ctx), map[string]string{"id": "2"}))
			if w.Code != tc.want || fs.moved != (tc.want == 200) {
				t.Fatalf("status %d, moved %v, want %d: %s", w.Code, fs.moved, tc.want, w.Body.String())
			}
			if tc.want == 409 && !strings.Contains(w.Body.String(), "Raise") {
				t.Errorf("the refusal does not say what to do: %s", w.Body.String())
			}
		})
	}
}
