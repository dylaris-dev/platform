package gateway

import (
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"dylaris-core/store"
)

func ownEdition(domain, owner, target string) store.LinkRouteEdition {
	return store.LinkRouteEdition{Domain: domain, OwnerID: owner, Java: true, Mode: "own", GeyserTarget: target, MediaKey: []byte(strings.Repeat("k", 32))}
}

func TestLinkBedrockListsOnlyThisLinksOwnRoutes(t *testing.T) {
	h, fs, key, token := routeOnlyKit(t)
	fs.settings["feature_bedrock"] = "all"
	fs.routes = []store.CoreLinkRoute{
		{Domain: "a.eu.dylaris.com", OwnerID: "owner-1", LinkToken: token, TargetHost: "127.0.0.1", TargetPort: 25565},
		{Domain: "play.example.com", OwnerID: "owner-1", LinkToken: token, TargetHost: "127.0.0.1", TargetPort: 25565},
		{Domain: "b.eu.dylaris.com", OwnerID: "owner-1", LinkToken: "other-link", TargetHost: "127.0.0.1", TargetPort: 25565},
		{Domain: "c.eu.dylaris.com", OwnerID: "owner-2", LinkToken: token, TargetHost: "127.0.0.1", TargetPort: 25565},
	}
	edge := ownEdition("b.eu.dylaris.com", "owner-1", "127.0.0.1:19132")
	notOwn := ownEdition("c.eu.dylaris.com", "owner-1", "")
	notOwn.Mode = "edge"
	fs.bedrock = []store.LinkRouteEdition{
		ownEdition("a.eu.dylaris.com", "owner-1", "127.0.0.1:19132"),
		ownEdition("play.example.com", "owner-1", "127.0.0.1:19133"),
		edge, // another link
		ownEdition("c.eu.dylaris.com", "owner-2", "127.0.0.1:19134"), // another owner
		notOwn, // Mode A
	}
	rec := callAs(h.LinkBedrock, http.MethodGet, "/api/warp/link/bedrock", "", key)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		NowMs  int64            `json:"now_ms"`
		Routes []linkVoiceRoute `json:"routes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	k := hex.EncodeToString([]byte(strings.Repeat("k", 32)))
	// No online edge in the fixture, so the own domain keeps its own name; the
	// regional-name swap itself is covered by TestBedrockOwnLookup.
	want := []linkVoiceRoute{
		{Domain: "a.eu.dylaris.com", Subject: "owner:owner-1:bedrock:a.eu.dylaris.com", Key: k, Target: "127.0.0.1:19132"},
		{Domain: "play.example.com", Subject: "owner:owner-1:bedrock:play.example.com", Key: k, Target: "127.0.0.1:19133"},
	}
	if out.NowMs == 0 || len(out.Routes) != 2 || out.Routes[0] != want[0] || out.Routes[1] != want[1] {
		t.Fatalf("routes %+v, want %+v", out.Routes, want)
	}
}

func TestLinkBedrockEmptyAndSwitchOff(t *testing.T) {
	h, fs, key, token := routeOnlyKit(t)
	fs.routes = []store.CoreLinkRoute{{Domain: "a.eu.dylaris.com", OwnerID: "owner-1", LinkToken: token, TargetHost: "127.0.0.1", TargetPort: 25565}}
	fs.bedrock = []store.LinkRouteEdition{ownEdition("a.eu.dylaris.com", "owner-1", "127.0.0.1:19132")}
	// Platform switch off, no managed plan: nothing is handed out, and [] not null.
	rec := callAs(h.LinkBedrock, http.MethodGet, "/api/warp/link/bedrock", "", key)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"routes":[]`) {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	fs.managed = map[string]bool{"owner-1": true}
	rec = callAs(h.LinkBedrock, http.MethodGet, "/api/warp/link/bedrock", "", key)
	if !strings.Contains(rec.Body.String(), `"target":"127.0.0.1:19132"`) {
		t.Fatalf("managed owner got %s", rec.Body.String())
	}
}

func TestLinkTargetsIncludesGeyserTarget(t *testing.T) {
	h, fs, key, token := routeOnlyKit(t)
	fs.routes = []store.CoreLinkRoute{
		{Domain: "a.eu.dylaris.com", OwnerID: "owner-1", LinkToken: token, TargetHost: "127.0.0.1", TargetPort: 25565},
		{Domain: "b.eu.dylaris.com", OwnerID: "owner-1", LinkToken: "other-link", TargetHost: "127.0.0.1", TargetPort: 25566},
	}
	fs.bedrock = []store.LinkRouteEdition{
		ownEdition("a.eu.dylaris.com", "owner-1", "10.0.0.9:19132"),
		ownEdition("b.eu.dylaris.com", "owner-1", "10.0.0.8:19132"), // another link
	}
	rec := callAs(h.LinkTargets, http.MethodGet, "/api/warp/link/targets", "", key)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"targets":["127.0.0.1:25565","10.0.0.9:19132"]}` {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
}
