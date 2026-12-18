package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"dylaris-core/models"
	"dylaris-core/services"
	"dylaris-core/services/remotegw"
	"dylaris-core/store"
)

type ownCall struct {
	id     int
	domain string
	java   bool
	target string
	key    []byte
}

func (f *bedrockSwitchStore) GetNodeByID(id int) (*models.Node, error) {
	n := &models.Node{ID: id, Token: "tok"}
	if f.byon {
		owner := "owner-1"
		n.OwnerID = &owner
	}
	return n, nil
}

func (f *bedrockSwitchStore) SetRouteEditionOwn(id int, domain string, java bool, target string, key []byte) error {
	f.ownCalls = append(f.ownCalls, ownCall{id, domain, java, target, key})
	prev := f.eds[domain]
	if len(prev.MediaKey) > 0 {
		key = prev.MediaKey
	}
	f.eds[domain] = store.RouteEdition{Domain: domain, ServerID: id, ServerUUID: "srv-7", Java: java,
		Mode: "own", GeyserTarget: target, MediaKey: key}
	return nil
}

func (f *linkBedrockStore) SetLinkRouteEditionOwn(domain string, java bool, target string, key []byte) error {
	f.ownCalls = append(f.ownCalls, ownCall{0, domain, java, target, key})
	e := f.links[domain]
	e.Domain, e.Java, e.Bedrock, e.Mode, e.GeyserTarget = domain, java, false, "own", target
	if len(e.MediaKey) == 0 {
		e.MediaKey = key
	}
	for _, rt := range f.core {
		if rt.Domain == domain {
			e.OwnerID = rt.OwnerID
		}
	}
	f.links[domain] = e
	return nil
}

func ownBody(java bool, target string) string {
	b, _ := json.Marshal(map[string]interface{}{"domain": "a.eu.dylaris.com", "java": java, "mode": "own", "geyser_target": target})
	return string(b)
}

func errCode(rec *httptest.ResponseRecorder) string {
	var out map[string]interface{}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	s, _ := out["code"].(string)
	return s
}

func TestSetRouteEditionOwnAdmission(t *testing.T) {
	for _, c := range []struct {
		name     string
		byon     bool
		remote   bool
		java     bool
		target   string
		audience string
		code     int
		errCode  string
	}{
		{"platform node", false, false, true, "mc_srv-7:19132", "all", 409, "bedrock_own_needs_byon"},
		{"byon", true, false, true, "mc_srv-7:19132", "all", 200, ""},
		{"byon bedrock only", true, false, false, "mc_srv-7:19132", "all", 200, ""},
		{"managed gateway", true, true, true, "mc_srv-7:19132", "all", 409, "bedrock_own_managed_gateway"},
		{"wrong container", true, false, true, "mc_other:19132", "all", 400, "geyser_target_invalid"},
		{"bedrock switched off", true, false, true, "mc_srv-7:19132", "off", 409, "bedrock_disabled"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, bs := newBedrockSwitch(t)
			bs.byon, bs.audience = c.byon, c.audience
			if c.remote {
				e.h.d.GatewayRemote = func() (bool, bool) { return true, true }
				e.h.d.RemoteGateway = services.NewRemoteGateway(bs, func() *remotegw.Client { return remotegw.New("http://127.0.0.1:1", func() string { return "k" }) })
			}
			rec, _ := bedrockCall(e, http.MethodPut, ownBody(c.java, c.target), false)
			if rec.Code != c.code || errCode(rec) != c.errCode {
				t.Fatalf("%d %s, want %d %q", rec.Code, rec.Body.String(), c.code, c.errCode)
			}
			if c.code != 200 {
				if len(bs.ownCalls) != 0 {
					t.Fatalf("a refused request wrote %v", bs.ownCalls)
				}
				return
			}
			if len(bs.ownCalls) != 1 || bs.ownCalls[0].java != c.java || bs.ownCalls[0].target != c.target || len(bs.ownCalls[0].key) != 32 {
				t.Fatalf("own calls %+v", bs.ownCalls)
			}
			// The own row says Bedrock off in the edition hash: Java only
			// (or closed to everyone when Java is off), never "both"/"bedrock".
			want := ""
			if !c.java {
				want = "none"
			}
			if got := e.mr.HGet(services.RouteEditionsKey, "a.eu.dylaris.com"); got != want {
				t.Fatalf("edition %q, want %q", got, want)
			}
		})
	}
}

func TestSetRouteEditionOwnKeepsKeyAndLeavesAlways(t *testing.T) {
	e, bs := newBedrockSwitch(t)
	bs.byon = true
	if rec, _ := bedrockCall(e, http.MethodPut, ownBody(true, "mc_srv-7:19132"), false); rec.Code != 200 {
		t.Fatalf("first: %d %s", rec.Code, rec.Body.String())
	}
	first := bs.ownCalls[0].key
	// Edit while Bedrock is switched off for new additions: still allowed.
	bs.audience = "off"
	if rec, _ := bedrockCall(e, http.MethodPut, ownBody(false, "mc_srv-7:19133"), false); rec.Code != 200 {
		t.Fatalf("edit: %d %s", rec.Code, rec.Body.String())
	}
	if got := bs.eds["a.eu.dylaris.com"].MediaKey; string(got) != string(first) {
		t.Fatal("the media key changed")
	}
	// The existing key is handed over, not a fresh one.
	if string(bs.ownCalls[1].key) != string(first) {
		t.Fatal("a fresh key was generated for a row that has one")
	}
	// Leaving own for Java only always works.
	if rec, _ := bedrockCall(e, http.MethodPut, edition(true, false), false); rec.Code != 200 {
		t.Fatalf("leave: %d", rec.Code)
	}
	if len(bs.eds) != 0 {
		t.Fatalf("row left: %v", bs.eds)
	}
}

func TestGetServerBedrockShowsOwn(t *testing.T) {
	e, bs := newBedrockSwitch(t)
	bs.byon = true
	if rec, _ := bedrockCall(e, http.MethodPut, ownBody(true, "mc_srv-7:19132"), false); rec.Code != 200 {
		t.Fatalf("set: %d", rec.Code)
	}
	_, out := bedrockCall(e, http.MethodGet, "", false)
	v, _ := out["bedrock"].(map[string]interface{})
	routes, _ := v["routes"].([]interface{})
	r0, _ := routes[0].(map[string]interface{})
	if r0["mode"] != "own" || r0["geyser_target"] != "mc_srv-7:19132" {
		t.Fatalf("route %v", r0)
	}
}

func linkOwnBody(java bool, target string) string {
	b, _ := json.Marshal(map[string]interface{}{"java": java, "mode": "own", "geyser_target": target})
	return string(b)
}

func TestSetLinkRouteBedrockOwn(t *testing.T) {
	e, ls := newLinkBedrock(t)
	call := func(body string) *httptest.ResponseRecorder {
		return linkCall(e, e.h.SetLinkRouteBedrock, http.MethodPut, linkDomain, body, "owner-1", false)
	}
	// The link has not announced the capability.
	e.mr.Set("online_link:tok", "1")
	rec := call(linkOwnBody(true, "127.0.0.1:19132"))
	if rec.Code != 409 || errCode(rec) != "bedrock_own_link_too_old" || len(ls.ownCalls) != 0 {
		t.Fatalf("old link: %d %s", rec.Code, rec.Body.String())
	}
	e.mr.Set("online_link:tok", `{"caps":["bedrock-own"]}`)
	if rec = call(linkOwnBody(true, "nope")); rec.Code != 400 || errCode(rec) != "geyser_target_invalid" {
		t.Fatalf("bad target: %d %s", rec.Code, rec.Body.String())
	}
	if rec = call(linkOwnBody(false, "127.0.0.1:19132")); rec.Code != 200 {
		t.Fatalf("own: %d %s", rec.Code, rec.Body.String())
	}
	got := ls.links[linkDomain]
	if got.Mode != "own" || got.Bedrock || got.Java || got.GeyserTarget != "127.0.0.1:19132" || len(got.MediaKey) != 32 {
		t.Fatalf("stored %+v", got)
	}
	if v := e.mr.HGet(services.RouteEditionsKey, linkDomain); v != "none" {
		t.Fatalf("edition %q, want none (Bedrock-only own stays closed to Java)", v)
	}
	first := got.MediaKey
	if rec = call(linkOwnBody(true, "geyser.lan:19132")); rec.Code != 200 || string(ls.ownCalls[1].key) != string(first) {
		t.Fatalf("second: %d, key reused: %v", rec.Code, string(ls.ownCalls[1].key) == string(first))
	}
	// The list shows the mode and the target.
	views := e.h.linkRouteBedrockViews(context.Background(), []string{linkDomain})
	if v := views[linkDomain]; v.Mode != "own" || v.GeyserTarget != "geyser.lan:19132" || v.HasKey {
		t.Fatalf("view %+v", v)
	}
	// Back to edge always works.
	if rec = call(`{"java":true,"bedrock":false}`); rec.Code != 200 {
		t.Fatalf("leave: %d %s", rec.Code, rec.Body.String())
	}
}

func TestGetServerBedrockOwnAvailable(t *testing.T) {
	for _, byon := range []bool{false, true} {
		e, bs := newBedrockSwitch(t)
		bs.byon = byon
		_, out := bedrockCall(e, http.MethodGet, "", false)
		v, _ := out["bedrock"].(map[string]interface{})
		// Absent (omitempty) reads as false, so local mode bytes stay as they were.
		if got, _ := v["own_available"].(bool); got != byon {
			t.Fatalf("byon %v: own_available %v", byon, v["own_available"])
		}
	}
}

// bedrock.own_enabled off: Mode B is invisible and cannot be added, but an
// address that is already own can still be edited and left.
func TestBedrockOwnOperatorSwitch(t *testing.T) {
	e, bs := newBedrockSwitch(t)
	bs.byon, bs.ownOff = true, true
	rec, _ := bedrockCall(e, http.MethodPut, ownBody(true, "mc_srv-7:19132"), false)
	if rec.Code != 409 || errCode(rec) != "bedrock_own_disabled" || len(bs.ownCalls) != 0 {
		t.Fatalf("server, off: %d %s", rec.Code, rec.Body.String())
	}
	_, out := bedrockCall(e, http.MethodGet, "", false)
	if v, _ := out["bedrock"].(map[string]interface{}); v["own_available"] == true {
		t.Fatalf("own_available while off: %v", v["own_available"])
	}
	bs.ownOff = false
	if rec, _ = bedrockCall(e, http.MethodPut, ownBody(true, "mc_srv-7:19132"), false); rec.Code != 200 {
		t.Fatalf("server, on: %d %s", rec.Code, rec.Body.String())
	}
	_, out = bedrockCall(e, http.MethodGet, "", false)
	if v, _ := out["bedrock"].(map[string]interface{}); v["own_available"] != true {
		t.Fatalf("own_available while on: %v", v["own_available"])
	}
	// Switched off again: the existing own row can still be edited.
	bs.ownOff = true
	if rec, _ = bedrockCall(e, http.MethodPut, ownBody(false, "mc_srv-7:19133"), false); rec.Code != 200 {
		t.Fatalf("edit existing while off: %d %s", rec.Code, rec.Body.String())
	}
}

func TestSetLinkRouteBedrockOwnOperatorSwitch(t *testing.T) {
	e, ls := newLinkBedrock(t)
	e.mr.Set("online_link:tok", `{"caps":["bedrock-own"]}`)
	ls.ownOff = true
	rec := linkCall(e, e.h.SetLinkRouteBedrock, http.MethodPut, linkDomain, linkOwnBody(true, "127.0.0.1:19132"), "owner-1", false)
	if rec.Code != 409 || errCode(rec) != "bedrock_own_disabled" || len(ls.ownCalls) != 0 {
		t.Fatalf("off: %d %s", rec.Code, rec.Body.String())
	}
	ls.ownOff = false
	if rec = linkCall(e, e.h.SetLinkRouteBedrock, http.MethodPut, linkDomain, linkOwnBody(true, "127.0.0.1:19132"), "owner-1", false); rec.Code != 200 {
		t.Fatalf("on: %d %s", rec.Code, rec.Body.String())
	}
}

func TestLinkRouteBedrockViewsOwnAvailableFollowsOperatorSwitch(t *testing.T) {
	e, ls := newLinkBedrock(t)
	for _, off := range []bool{true, false} {
		ls.ownOff = off
		v := e.h.linkRouteBedrockViews(context.Background(), []string{linkDomain})[linkDomain]
		if v.OwnAvailable == off {
			t.Fatalf("ownOff %v: OwnAvailable %v", off, v.OwnAvailable)
		}
	}
}
