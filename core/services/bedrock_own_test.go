package services

import "testing"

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
