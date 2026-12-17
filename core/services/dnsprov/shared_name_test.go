package dnsprov

import (
	"context"
	"errors"
	"net/netip"
	"testing"

	"github.com/libdns/libdns"
)

// byNameFake deletes like the porkbun, godaddy and ionos packages: everything
// at the name and type, whatever its value.
type byNameFake struct{ recs []libdns.Record }

func (f *byNameFake) GetRecords(context.Context, string) ([]libdns.Record, error) { return f.recs, nil }
func (f *byNameFake) SetRecords(_ context.Context, _ string, in []libdns.Record) ([]libdns.Record, error) {
	return in, nil
}
func (f *byNameFake) DeleteRecords(_ context.Context, _ string, in []libdns.Record) ([]libdns.Record, error) {
	for _, d := range in {
		var kept []libdns.Record
		for _, r := range f.recs {
			if r.RR().Name != d.RR().Name || r.RR().Type != d.RR().Type {
				kept = append(kept, r)
			}
		}
		f.recs = kept
	}
	return in, nil
}

func addr(name, ip string) libdns.Record {
	return libdns.Address{Name: name, IP: netip.MustParseAddr(ip)}
}

// A record made by hand beside Core's at the same name must outlive Core's.
func TestDeleteKeepsANameSharedWithAForeignRecord(t *testing.T) {
	f := &byNameFake{recs: []libdns.Record{addr("play", "1.2.3.4"), addr("Play", "5.6.7.8"), addr("solo", "1.2.3.4")}}
	a, err := newAdapter(f)
	if err != nil {
		t.Fatal(err)
	}
	a.byName = true
	play := Record{Name: "play", Type: "A", Value: "1.2.3.4"}
	err = a.DeleteRecords(t.Context(), "example.com", []Record{play, {Name: "solo", Type: "A", Value: "1.2.3.4"}})
	var shared *SharedNameError
	if !errors.As(err, &shared) || len(shared.Records) != 1 || shared.Records[0] != play {
		t.Fatalf("err = %v, want a SharedNameError naming play", err)
	}
	if len(f.recs) != 2 || f.recs[0].RR().Name != "play" || f.recs[1].RR().Name != "Play" {
		t.Fatalf("left %v, want both play records and nothing else", f.recs)
	}
}

func TestKindsThatDeleteByNameAreGuarded(t *testing.T) {
	want := map[string]bool{"porkbun": true, "godaddy": true, "ionos": true, "netcup": true}
	for _, k := range Kinds() {
		creds := map[string]string{}
		for _, f := range k.Fields {
			creds[f.Key] = "x"
		}
		p, err := New(k.ID, creds)
		if err != nil {
			t.Fatal(err)
		}
		if got := p.(*adapter).byName; got != want[k.ID] {
			t.Errorf("%s: byName = %v, want %v", k.ID, got, want[k.ID])
		}
	}
}
