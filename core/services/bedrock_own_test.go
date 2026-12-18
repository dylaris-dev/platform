package services

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"

	"dylaris-core/store"
)

func TestBedrockSetting(t *testing.T) {
	for _, c := range []struct {
		bedrock bool
		mode    string
		want    string
	}{
		{false, "", "off"}, {false, "edge", "off"}, {true, "", "edge"}, {true, "edge", "edge"},
		{false, "own", "own"}, {true, "own", "own"},
	} {
		if got := BedrockSetting(c.bedrock, c.mode); got != c.want {
			t.Errorf("BedrockSetting(%v, %q) = %q, want %q", c.bedrock, c.mode, got, c.want)
		}
	}
}

func TestValidGeyserTarget(t *testing.T) {
	const u = "abc-123"
	for _, c := range []struct {
		name, target, byon string
		ok                 bool
	}{
		{"loopback route-only", "127.0.0.1:19132", "", true},
		{"lan host route-only", "geyser.lan:19132", "", true},
		{"byon own container", "mc_" + u + ":19132", u, true},
		{"byon other container", "mc_other:19132", u, false},
		{"byon loopback", "127.0.0.1:19132", u, false},
		{"port 0", "127.0.0.1:0", "", false},
		{"port too high", "127.0.0.1:70000", "", false},
		{"no port", "127.0.0.1", "", false},
		{"empty host", ":19132", "", false},
		{"bad host chars", "a b:19132", "", false},
		{"non-numeric port", "h:abc", "", false},
	} {
		if err := ValidGeyserTarget(c.target, c.byon); (err == nil) != c.ok {
			t.Errorf("%s: ValidGeyserTarget(%q, %q) = %v, ok want %v", c.name, c.target, c.byon, err, c.ok)
		}
	}
}

func TestNewMediaKey(t *testing.T) {
	a, err := NewMediaKey()
	b, _ := NewMediaKey()
	if err != nil || len(a) != 32 || string(a) == string(b) {
		t.Fatalf("keys %x %x err %v", a, b, err)
	}
}

func TestBedrockOwnLookup(t *testing.T) {
	edges := []GatewayEdgeInfo{{Status: "online", Region: "eu", Wildcard: "*.eu.dylaris.com"}}
	checks := map[string]store.AddressDNSCheck{
		"play.example.com": {Name: "play.example.com", Status: "ok", Region: "eu"},
		"bad.example.com":  {Name: "bad.example.com", Status: "elsewhere", Region: "eu"},
	}
	for _, c := range []struct{ domain, host, region string }{
		{"a.eu.dylaris.com", "a.eu.dylaris.com", "eu"},
		{"Play.Example.com", "voice.eu.dylaris.com", "eu"},
		{"bad.example.com", "bad.example.com", ""},
		{"unchecked.example.com", "unchecked.example.com", ""},
	} {
		if h, r := BedrockOwnLookup(c.domain, edges, checks); h != c.host || r != c.region {
			t.Errorf("%s = %q, %q; want %q, %q", c.domain, h, r, c.host, c.region)
		}
	}
}

func TestPublishEditionsOwn(t *testing.T) {
	ctx := context.Background()
	key := bytes.Repeat([]byte{0xcd}, 32)
	hexKey := hex.EncodeToString(key)
	const uuid = "uuid-7"
	byon := store.RouteEdition{Domain: "own.example.com", ServerID: 7, ServerUUID: uuid, Java: true,
		Mode: BedrockModeOwn, GeyserTarget: "mc_" + uuid + ":19132", MediaKey: key}
	link := store.LinkRouteEdition{Domain: "ro.example.com", OwnerID: "owner-1", Java: true,
		Mode: BedrockModeOwn, GeyserTarget: "127.0.0.1:19132", MediaKey: key}

	t.Run("java and own bedrock", func(t *testing.T) {
		mr, rdb := newVoiceRedis(t)
		fs := newBedrockFake()
		fs.eds = []store.RouteEdition{byon}
		fs.links = []store.LinkRouteEdition{link}
		if err := NewBedrockService(fs, rdb).PublishEditions(ctx, true); err != nil {
			t.Fatal(err)
		}
		if mr.Exists(RouteEditionsKey) {
			t.Errorf("a Java own route wrote an editions field: %v", mr.HGet(RouteEditionsKey, "own.example.com"))
		}
		var e BedrockOwnEntry
		if err := json.Unmarshal([]byte(mr.HGet(BedrockOwnKey, "own.example.com")), &e); err != nil || e != (BedrockOwnEntry{1, uuid, hexKey, "mc_" + uuid + ":19132"}) {
			t.Errorf("byon entry %+v, %v", e, err)
		}
		wantSubject := LinkRouteBedrockSubject("owner-1", "ro.example.com")
		if err := json.Unmarshal([]byte(mr.HGet(BedrockOwnKey, "ro.example.com")), &e); err != nil || e != (BedrockOwnEntry{1, wantSubject, hexKey, "127.0.0.1:19132"}) {
			t.Errorf("link entry %+v, %v", e, err)
		}
		if mr.Exists(FloodgateKeyRedisKey(uuid)) {
			t.Error("an own route got a Floodgate key")
		}
		node, _ := mr.Get(ServerBedrockMediaKey(uuid))
		want := `{"v":1,"region":"","port":0,"internal_port":19132,"key":"` + hexKey + `","host":"own.example.com"}`
		if node != want {
			t.Errorf("node key\n got %s\nwant %s", node, want)
		}
		if mr.Exists(ServerBedrockMediaKey("other")) || len(mr.Keys()) != 2 {
			t.Errorf("unexpected keys %v", mr.Keys())
		}
	})

	t.Run("bedrock-only stays closed to java", func(t *testing.T) {
		mr, rdb := newVoiceRedis(t)
		fs := newBedrockFake()
		b := byon
		b.Java = false
		fs.eds = []store.RouteEdition{b}
		if err := NewBedrockService(fs, rdb).PublishEditions(ctx, true); err != nil {
			t.Fatal(err)
		}
		if got := mr.HGet(RouteEditionsKey, "own.example.com"); got != "none" {
			t.Errorf("editions = %q, want none", got)
		}
		if !mr.Exists(BedrockOwnKey) {
			t.Error("no own entry")
		}
	})

	t.Run("switching to edge removes the own field and node key", func(t *testing.T) {
		mr, rdb := newVoiceRedis(t)
		fs := newBedrockFake()
		b := byon
		b.Java = false
		fs.eds = []store.RouteEdition{b}
		fs.links = []store.LinkRouteEdition{link}
		svc := NewBedrockService(fs, rdb)
		if err := svc.PublishEditions(ctx, true); err != nil {
			t.Fatal(err)
		}
		fs.eds = []store.RouteEdition{{Domain: "own.example.com", ServerID: 7, ServerUUID: uuid, Bedrock: true, Mode: BedrockModeEdge}}
		if err := svc.PublishEditions(ctx, true); err != nil {
			t.Fatal(err)
		}
		if got := mr.HGet(BedrockOwnKey, "own.example.com"); got != "" {
			t.Errorf("own field survived: %s", got)
		}
		if mr.Exists(ServerBedrockMediaKey(uuid)) {
			t.Error("node key survived")
		}
		if mr.HGet(BedrockOwnKey, "ro.example.com") == "" {
			t.Error("the other own route lost its field")
		}
		if got := mr.HGet(RouteEditionsKey, "own.example.com"); got != "bedrock" {
			t.Errorf("edge route editions = %q", got)
		}
	})

	t.Run("platform switch off publishes nothing own", func(t *testing.T) {
		mr, rdb := newVoiceRedis(t)
		fs := newBedrockFake()
		b := byon
		b.Java = false
		fs.eds = []store.RouteEdition{b}
		fs.links = []store.LinkRouteEdition{link}
		svc := NewBedrockService(fs, rdb)
		if err := svc.PublishEditions(ctx, true); err != nil {
			t.Fatal(err)
		}
		if err := svc.PublishEditions(ctx, false); err != nil {
			t.Fatal(err)
		}
		if mr.Exists(BedrockOwnKey) || mr.Exists(ServerBedrockMediaKey(uuid)) {
			t.Errorf("own state published while off: %v", mr.Keys())
		}
		if got := mr.HGet(RouteEditionsKey, "own.example.com"); got != "none" {
			t.Errorf("editions = %q, want none", got)
		}
	})
}

func TestPublishEditionsOwnTwoAddressesOneServer(t *testing.T) {
	mr, rdb := newVoiceRedis(t)
	fs := newBedrockFake()
	const uuid = "uuid-7"
	k1, k2 := bytes.Repeat([]byte{0x01}, 32), bytes.Repeat([]byte{0x02}, 32)
	fs.eds = []store.RouteEdition{
		{Domain: "b.example.com", ServerID: 7, ServerUUID: uuid, Java: true, Mode: BedrockModeOwn, GeyserTarget: "mc_" + uuid + ":19133", MediaKey: k2},
		{Domain: "a.example.com", ServerID: 7, ServerUUID: uuid, Java: true, Mode: BedrockModeOwn, GeyserTarget: "mc_" + uuid + ":19132", MediaKey: k1},
	}
	if err := NewBedrockService(fs, rdb).PublishEditions(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	want := BedrockOwnEntry{1, uuid, hex.EncodeToString(k1), "mc_" + uuid + ":19132"}
	for _, d := range []string{"a.example.com", "b.example.com"} {
		var e BedrockOwnEntry
		if err := json.Unmarshal([]byte(mr.HGet(BedrockOwnKey, d)), &e); err != nil || e != want {
			t.Errorf("%s = %+v, %v; want %+v", d, e, err, want)
		}
	}
	node, _ := mr.Get(ServerBedrockMediaKey(uuid))
	var nv struct {
		Key          string `json:"key"`
		InternalPort int    `json:"internal_port"`
	}
	if err := json.Unmarshal([]byte(node), &nv); err != nil || nv.Key != want.Key || nv.InternalPort != 19132 {
		t.Errorf("node key %s, %v", node, err)
	}
}

func TestPublishEditionsOwnBadTargetPortIsSkipped(t *testing.T) {
	mr, rdb := newVoiceRedis(t)
	fs := newBedrockFake()
	fs.eds = []store.RouteEdition{{Domain: "a.example.com", ServerID: 7, ServerUUID: "uuid-7", Java: true, Mode: BedrockModeOwn,
		GeyserTarget: "mc_uuid-7:nope", MediaKey: bytes.Repeat([]byte{1}, 32)}}
	if err := NewBedrockService(fs, rdb).PublishEditions(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if mr.Exists(BedrockOwnKey) || mr.Exists(ServerBedrockMediaKey("uuid-7")) {
		t.Errorf("a bad target was published: %v", mr.Keys())
	}
}

// An error in the own publication must not block the normal editions, and the
// own state published before stays as it was.
func TestPublishEditionsOwnErrorKeepsNormalEditionsAndOwnState(t *testing.T) {
	ctx := context.Background()
	mr, rdb := newVoiceRedis(t)
	fs := newBedrockFake()
	key := bytes.Repeat([]byte{0xcd}, 32)
	const uuid = "uuid-7"
	fs.eds = []store.RouteEdition{
		{Domain: "own.example.com", ServerID: 7, ServerUUID: uuid, Java: true, Mode: BedrockModeOwn, GeyserTarget: "mc_" + uuid + ":19132", MediaKey: key},
	}
	svc := NewBedrockService(fs, rdb)
	if err := svc.PublishEditions(ctx, true); err != nil {
		t.Fatal(err)
	}
	before, nodeBefore := mr.HGet(BedrockOwnKey, "own.example.com"), mr.Exists(ServerBedrockMediaKey(uuid))
	if before == "" || !nodeBefore {
		t.Fatalf("setup: own state missing (%q, %v)", before, nodeBefore)
	}
	// An edge route appears and the DNS-check read fails.
	fs.eds = append(fs.eds, store.RouteEdition{Domain: "edge.example.com", ServerID: 8, ServerUUID: "uuid-8", Java: true, Bedrock: true, Mode: BedrockModeEdge})
	fs.checksErr = errors.New("db down")
	if err := svc.PublishEditions(ctx, true); err != nil {
		t.Fatalf("an own error failed the publish: %v", err)
	}
	if got := mr.HGet(RouteEditionsKey, "edge.example.com"); got != "both" {
		t.Errorf("edge editions = %q, want both", got)
	}
	if got := mr.HGet(BedrockOwnKey, "own.example.com"); got != before {
		t.Errorf("own field changed on error: %q", got)
	}
	if !mr.Exists(ServerBedrockMediaKey(uuid)) {
		t.Error("own node key deleted on error")
	}
}

type ownSettingStore struct {
	store.Store
	val string
}

func (s ownSettingStore) GetSetting(string) (string, error) { return s.val, nil }

func TestBedrockOwnEnabledDefaultsOff(t *testing.T) {
	for val, want := range map[string]bool{"": false, "garbage": false, "false": false, "true": true} {
		if got := NewFeatureFlags(ownSettingStore{val: val}).BedrockOwnEnabled(context.Background()); got != want {
			t.Errorf("setting %q = %v, want %v", val, got, want)
		}
	}
}
