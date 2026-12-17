package services

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func mrpackBytes(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

const importManifest = `{"formatVersion":1,"game":"minecraft","name":"Bartis Lands","dependencies":{"minecraft":"1.20.1","forge":"47.4.28"},
"files":[
 {"path":"mods/jei.jar","hashes":{"sha1":"aa"},"env":{"client":"required","server":"required"},"downloads":["https://cdn.modrinth.com/data/u6dRKJwZ/versions/abc123/jei.jar"],"fileSize":10},
 {"path":"mods/skinlayers.jar","hashes":{"sha1":"bb"},"env":{"client":"required","server":"unsupported"},"downloads":["https://github.com/x/y/releases/download/1/skinlayers.jar"],"fileSize":5}
]}`

func TestParseMrpackFullReadsManifestAndOverrides(t *testing.T) {
	p, err := ParseMrpackFull(mrpackBytes(t, map[string]string{
		"modrinth.index.json":                 importManifest,
		"overrides/config/jei.toml":           "a=1",
		"client-overrides/options.txt":        "fov:90",
		"server-overrides/config/server.toml": "b=2",
		"unrelated/readme.txt":                "ignored",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "Bartis Lands" || p.Dependencies["minecraft"] != "1.20.1" {
		t.Fatalf("manifest = %+v", p)
	}
	if len(p.Files) != 2 || p.Files[0].ModrinthProjectID != "u6dRKJwZ" || p.Files[0].ModrinthVersionID != "abc123" || p.Files[0].Side != "both" {
		t.Fatalf("modrinth file = %+v", p.Files)
	}
	if p.Files[1].ModrinthVersionID != "" || p.Files[1].Side != "client" {
		t.Fatalf("non-modrinth client file = %+v", p.Files[1])
	}
	sides := map[string]string{}
	for _, o := range p.Overrides {
		sides[o.Path] = o.Side
	}
	if len(sides) != 3 || sides["config/jei.toml"] != "both" || sides["options.txt"] != "client" || sides["config/server.toml"] != "server" {
		t.Fatalf("overrides = %v", sides)
	}
}

func TestParseMrpackFullRefusesUnsafeAndForeignPacks(t *testing.T) {
	if _, err := ParseMrpackFull(mrpackBytes(t, map[string]string{"overrides/../../etc/passwd": "x", "modrinth.index.json": importManifest})); err == nil {
		t.Fatal("a path climbing out of the instance must be refused")
	}
	if _, err := ParseMrpackFull(mrpackBytes(t, map[string]string{"manifest.json": "{}"})); err == nil {
		t.Fatal("a zip without modrinth.index.json is not a Modrinth pack")
	}
}

func TestMrpackLoader(t *testing.T) {
	for _, tc := range []struct {
		deps        map[string]string
		loader, ver string
	}{
		{map[string]string{"minecraft": "1.21.1", "fabric-loader": "0.16.5"}, "fabric", "0.16.5"},
		{map[string]string{"minecraft": "1.21.1", "neoforge": "21.1.265"}, "neoforge", "21.1.265"},
		{map[string]string{"minecraft": "1.20.1", "forge": "47.4.28"}, "forge", "47.4.28"},
		{map[string]string{"minecraft": "1.21"}, "", ""},
	} {
		if l, v := MrpackLoader(tc.deps); l != tc.loader || v != tc.ver {
			t.Errorf("%v -> %s %s, want %s %s", tc.deps, l, v, tc.loader, tc.ver)
		}
	}
}

func TestDownloadAllowedRefusesOtherHosts(t *testing.T) {
	for _, u := range []string{"http://cdn.modrinth.com/x", "https://example.com/mod.jar", "https://169.254.169.254/latest", "ftp://github.com/x"} {
		if _, err := DownloadAllowed(context.Background(), u, 10); err == nil || !strings.Contains(err.Error(), "not allowed") {
			t.Errorf("%s: err = %v, want refusal before any request", u, err)
		}
	}
}

// A file is either gone for good, which a retry cannot change, or the host did
// not deliver it this time. The import skips the first and gives up on the second.
func TestDownloadAllowedTellsGoneFromUnavailable(t *testing.T) {
	old := importHTTP.Transport
	t.Cleanup(func() { importHTTP.Transport = old })
	for _, tc := range []struct {
		name  string
		code  int
		head  string // "Name: value"
		body  string
		to    string
		err   error
		final bool
	}{
		{"not found", 404, "", "", "", nil, true},
		{"gone", 410, "", "", "", nil, true},
		{"taken down (DMCA)", 451, "", "", "", nil, true},
		{"login required", 401, "", "", "", nil, true},
		{"forbidden", 403, "", "", "", nil, true},
		{"forbidden by GitHub's rate limit", 403, "X-RateLimit-Remaining: 0", "", "", nil, false},
		{"forbidden for now", 403, "Retry-After: 60", "", "", nil, false},
		{"over the cap", 200, "", "more than ten bytes", "", nil, true},
		{"redirect off the allowlist", 302, "", "", "https://example.com/x", nil, true},
		{"server error", 503, "", "", "", nil, false},
		{"rate limited", 429, "", "", "", nil, false},
		{"request timeout", 408, "", "", "", nil, false},
		{"network error", 0, "", "", "", errors.New("connection reset"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			importHTTP.Transport = publishingContractTransport(func(r *http.Request) (*http.Response, error) {
				if tc.err != nil {
					return nil, tc.err
				}
				h := http.Header{}
				if tc.to != "" {
					h.Set("Location", tc.to)
				}
				if k, v, ok := strings.Cut(tc.head, ": "); ok {
					h.Set(k, v)
				}
				return &http.Response{StatusCode: tc.code, Header: h, Body: io.NopCloser(strings.NewReader(tc.body)), Request: r}, nil
			})
			_, err := DownloadAllowed(context.Background(), "https://github.com/x", 10)
			if err == nil || errors.Is(err, ErrDownloadRefused) != tc.final {
				t.Fatalf("err = %v, want refused=%v", err, tc.final)
			}
		})
	}
	if _, err := DownloadAllowed(context.Background(), "https://example.com/x", 10); !errors.Is(err, ErrDownloadRefused) {
		t.Errorf("a host off the allowlist: %v, want ErrDownloadRefused", err)
	}
}

// overrides/ goes over files[], and client-/server-overrides/ over both. Each
// path must come out once per side, or no later render accepts the build.
func TestParseMrpackFullResolvesOverlappingLayers(t *testing.T) {
	files := `{"dependencies":{"minecraft":"1.20.1"},"files":[
	 {"path":"mods/a.jar","downloads":["https://github.com/x/a.jar"]},
	 {"path":"mods/b.jar","downloads":["https://github.com/x/b.jar"]}]}`
	for _, tc := range []struct {
		name string
		zip  map[string]string
		want map[string]string // "path side" -> content ("" for a files[] entry)
	}{
		{"no overlap", map[string]string{"overrides/c": "o"},
			map[string]string{"mods/a.jar both": "", "mods/b.jar both": "", "c both": "o"}},
		{"server over both", map[string]string{"overrides/c": "o", "server-overrides/c": "s"},
			map[string]string{"mods/a.jar both": "", "mods/b.jar both": "", "c client": "o", "c server": "s"}},
		{"client over both", map[string]string{"overrides/c": "o", "client-overrides/c": "c"},
			map[string]string{"mods/a.jar both": "", "mods/b.jar both": "", "c server": "o", "c client": "c"}},
		{"both sides hide the shared one", map[string]string{"overrides/c": "o", "client-overrides/c": "c", "server-overrides/c": "s"},
			map[string]string{"mods/a.jar both": "", "mods/b.jar both": "", "c client": "c", "c server": "s"}},
		{"override replaces a file", map[string]string{"overrides/mods/a.jar": "o", "server-overrides/mods/b.jar": "s"},
			map[string]string{"mods/a.jar both": "o", "mods/b.jar client": "", "mods/b.jar server": "s"}},
		{"case differs", map[string]string{"overrides/Config/x": "o", "server-overrides/config/x": "s"},
			map[string]string{"mods/a.jar both": "", "mods/b.jar both": "", "Config/x client": "o", "config/x server": "s"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.zip["modrinth.index.json"] = files
			p, err := ParseMrpackFull(mrpackBytes(t, tc.zip))
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]string{}
			for _, f := range p.Files {
				got[f.Path+" "+f.Side] = ""
			}
			for _, o := range p.Overrides {
				got[o.Path+" "+o.Side] = string(o.Data)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}
