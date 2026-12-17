package gateway

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"dylaris-core/store"
)

// An unreadable settings table is not "no address policy": that branch accepts
// any name from a tenant with no ownership proof and outside the address cap.
func TestRouteCreateFailsClosedWhenTheDomainPolicyIsUnreadable(t *testing.T) {
	f := newExtFixture(t)
	f.st.settingsErr = errors.New("db down")

	body := map[string]interface{}{"linkId": "link-b", "domain": "play.foreign.com", "targetHost": "192.168.1.5"}
	rec := httptest.NewRecorder()
	f.h.gw.CreateLinkRoute(rec, extReq("POST", "/", extTenantB, false, nil, body))
	if rec.Code != http.StatusInternalServerError || len(f.gw.createRouteViaLinkCalls) != 0 {
		t.Errorf("create = %d %s with %d routes made, want 500 and none", rec.Code, rec.Body.String(), len(f.gw.createRouteViaLinkCalls))
	}

	rec = httptest.NewRecorder()
	f.h.gw.CheckDomainAvailability(rec, extReq("GET", "/?domain=play.foreign.com", extTenantB, false, nil, nil))
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("check-domain = %d %s, want 500", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	f.h.CheckDomain(rec, extReq("GET", "/?domain=play.foreign.com", extTenantB, false, nil, nil))
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("external check-domain = %d %s, want 500", rec.Code, rec.Body.String())
	}

	if _, err := f.h.gw.ownerRouteStats(extTenantB, ""); err == nil {
		t.Error("ownerRouteStats counted against a hoster list it could not read")
	}
}

// A server's route has no Redis key while its link is withdrawn. Saying "free"
// then invited a create that is refused.
func TestCheckDomainSeesAWithdrawnServerRoute(t *testing.T) {
	f := newExtFixture(t)
	f.st.settings["gateway_hoster_domains"] = `[{"domain":"eu.dylaris.com","validation":"dns"}]`
	const domain = "survival.eu.dylaris.com"
	ask := func() (panel, external string) {
		rec := httptest.NewRecorder()
		f.h.gw.CheckDomainAvailability(rec, extReq("GET", "/?domain="+domain, extTenantB, false, nil, nil))
		panel = rec.Body.String()
		rec = httptest.NewRecorder()
		f.h.CheckDomain(rec, extReq("GET", "/?domain="+domain, extTenantB, false, nil, nil))
		return panel, rec.Body.String()
	}
	panel, external := ask()
	if !strings.Contains(panel, `"available":true`) || !strings.Contains(external, `"available":true`) {
		t.Fatalf("free domain: panel %s, external %s", panel, external)
	}
	f.st.managed = map[string]store.ManagedRouteClaim{domain: {Domain: domain, ServerID: 3, LinkToken: "withdrawn", Age: time.Hour}}
	panel, external = ask()
	if !strings.Contains(panel, `"available":false`) || !strings.Contains(external, `"reason":"taken"`) {
		t.Fatalf("held domain: panel %s, external %s", panel, external)
	}
}
