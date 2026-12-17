package dnsprov

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

// fakePorkbun stands in for api.porkbun.com. It deletes by name and type, as
// /dns/deleteByNameType does, and takes an SRV only the way the real one does:
// the priority in its own field.
type fakePorkbun struct {
	t    *testing.T
	recs []map[string]string
	fail string // an endpoint answering HTTP 200 with status ERROR
	log  []string
}

func (f *fakePorkbun) RoundTrip(r *http.Request) (*http.Response, error) {
	path := strings.TrimPrefix(r.URL.Path, "/api/json/v3")
	f.log = append(f.log, path)
	var in map[string]string
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		f.t.Errorf("%s: %v", path, err)
	}
	if in["apikey"] != "k" || in["secretapikey"] != "s" {
		f.t.Errorf("%s: sent without credentials", path)
	}
	abs := func(name string) string { return strings.TrimPrefix(name+".example.com", ".") }
	drop := func(typ, name string) {
		var kept []map[string]string
		for _, rec := range f.recs {
			if rec["type"] != typ || rec["name"] != abs(name) {
				kept = append(kept, rec)
			}
		}
		f.recs = kept
	}
	add := func(typ, name string) {
		if typ == "SRV" && (in["prio"] == "" || len(strings.Fields(in["content"])) != 3) {
			f.t.Errorf("%s: bad SRV payload prio=%q content=%q", path, in["prio"], in["content"])
		}
		f.recs = append(f.recs, map[string]string{"type": typ, "name": abs(name), "content": in["content"], "prio": in["prio"], "ttl": in["ttl"]})
	}
	out := map[string]any{"status": "SUCCESS"}
	p := strings.Split(strings.Trim(path, "/"), "/") // dns, action, zone, type, name
	switch {
	case f.fail != "" && strings.HasPrefix(path, f.fail):
		out = map[string]any{"status": "ERROR", "message": "nope"}
	case p[1] == "retrieve":
		out["records"] = f.recs
	case p[1] == "create":
		add(in["type"], in["name"])
	case p[1] == "editByNameType":
		drop(p[3], p[4])
		add(p[3], p[4])
	case p[1] == "deleteByNameType":
		drop(p[3], p[4])
	default:
		f.t.Errorf("unexpected call %s", path)
	}
	b, _ := json.Marshal(out)
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(b))), Header: http.Header{}}, nil
}

func newFakePorkbun(t *testing.T) (*fakePorkbun, Provider) {
	t.Helper()
	f := &fakePorkbun{t: t}
	old := http.DefaultTransport
	http.DefaultTransport = f
	t.Cleanup(func() { http.DefaultTransport = old })
	p, err := New("porkbun", map[string]string{"api_key": "k", "api_secret_key": "s"})
	if err != nil {
		t.Fatal(err)
	}
	return f, p
}

// Core must find the SRV it wrote: unrecognised, it was written again every
// pass and stayed behind for good when its domain went.
func TestPorkbunSRVRoundTrip(t *testing.T) {
	f, p := newFakePorkbun(t)
	ctx := t.Context()
	a := Record{Name: "play", Type: "A", Value: "203.0.113.7"}
	for _, port := range []uint16{25650, 25700} {
		srv := Record{Name: "play", Type: "SRV", Value: "play.example.com", Port: port}
		if _, err := p.SetRecords(ctx, "example.com", []Record{a, srv}); err != nil {
			t.Fatal(err)
		}
		got, err := p.GetRecords(ctx, "example.com")
		if err != nil || len(got) != 2 || got[0] != a && got[1] != a || got[0] != srv && got[1] != srv {
			t.Fatalf("records = %+v, %v; want exactly the A and the SRV on %d", got, err, port)
		}
	}
	if err := p.DeleteRecords(ctx, "example.com", []Record{{Name: "play", Type: "SRV", Value: "play.example.com", Port: 25700}}); err != nil {
		t.Fatal(err)
	}
	if len(f.recs) != 1 || f.recs[0]["type"] != "A" {
		t.Fatalf("left %v, want the A record only", f.recs)
	}
}

// Porkbun answers a refused call with HTTP 200 and status ERROR.
func TestPorkbunErrorStatusIsAnError(t *testing.T) {
	srv := Record{Name: "play", Type: "SRV", Value: "play.example.com", Port: 25650}
	for _, fail := range []string{"/dns/create", "/dns/deleteByNameType"} {
		f, p := newFakePorkbun(t)
		f.fail = fail
		var err error
		if fail == "/dns/create" {
			_, err = p.SetRecords(t.Context(), "example.com", []Record{srv})
		} else {
			f.recs = []map[string]string{{"type": "SRV", "name": "_minecraft._tcp.play.example.com", "content": "5 25650 play.example.com", "prio": "1", "ttl": "600"}}
			err = p.DeleteRecords(t.Context(), "example.com", []Record{srv})
		}
		if err == nil || !strings.Contains(err.Error(), "nope") {
			t.Errorf("%s: err = %v, want the provider's message", fail, err)
		}
	}
}

func TestFromLibdnsMakesAbsoluteNamesRelative(t *testing.T) {
	f, p := newFakePorkbun(t)
	for _, name := range []string{"_minecraft._tcp.play.example.com", "_minecraft._tcp.a.b.example.com", "_minecraft._tcp.example.com"} {
		f.recs = append(f.recs, map[string]string{"type": "SRV", "name": name, "content": "5 25650 x.example.com", "prio": "1", "ttl": "600"})
	}
	got, err := p.GetRecords(t.Context(), "example.com")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range got {
		names = append(names, r.Name)
	}
	if fmt.Sprint(names) != "[play a.b @]" {
		t.Fatalf("names = %v, want [play a.b @]", names)
	}
}
