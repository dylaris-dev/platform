package dnsprov

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/libdns/libdns"
	"github.com/libdns/porkbun"
)

// porkbunTTL is the lowest TTL Porkbun accepts.
const porkbunTTL = "600"

// porkbunProvider works around two faults of libdns/porkbun v1.1.0: it creates
// an SRV with the priority inside the content instead of in its own field, and
// it ignores the status of a delete, which Porkbun reports with HTTP 200.
type porkbunProvider struct{ *porkbun.Provider }

func (p porkbunProvider) SetRecords(ctx context.Context, zone string, recs []libdns.Record) ([]libdns.Record, error) {
	var rest []libdns.Record
	var srvs []libdns.SRV
	for _, r := range recs {
		if s, ok := r.(libdns.SRV); ok {
			srvs = append(srvs, s)
		} else {
			rest = append(rest, r)
		}
	}
	done, err := p.Provider.SetRecords(ctx, zone, rest)
	if err != nil || len(srvs) == 0 {
		return done, err
	}
	existing, err := p.GetRecords(ctx, zone)
	if err != nil {
		return done, err
	}
	taken := map[string]bool{}
	for _, r := range existing {
		if rr := r.RR(); rr.Type == "SRV" {
			taken[porkbun.LibdnsNameToPorkbunName(rr.Name, zone)] = true
		}
	}
	for _, s := range srvs {
		name := porkbun.LibdnsNameToPorkbunName(s.RR().Name, zone)
		endpoint := "/dns/create/" + porkbun.LibdnsZoneToPorkbunDomain(zone)
		if taken[name] {
			endpoint = "/dns/editByNameType/" + porkbun.LibdnsZoneToPorkbunDomain(zone) + "/SRV/" + name
		}
		if err := p.call(endpoint, map[string]string{
			"name": name, "type": "SRV", "ttl": porkbunTTL,
			"prio":    strconv.Itoa(int(s.Priority)),
			"content": fmt.Sprintf("%d %d %s", s.Weight, s.Port, s.Target),
		}); err != nil {
			return done, err
		}
		done = append(done, s)
	}
	return done, nil
}

func (p porkbunProvider) DeleteRecords(_ context.Context, zone string, recs []libdns.Record) ([]libdns.Record, error) {
	var done []libdns.Record
	gone := map[string]bool{} // one call removes every record of a name and type
	for _, r := range recs {
		rr := r.RR()
		path := rr.Type + "/" + porkbun.LibdnsNameToPorkbunName(rr.Name, zone)
		if !gone[path] {
			if err := p.call("/dns/deleteByNameType/"+porkbun.LibdnsZoneToPorkbunDomain(zone)+"/"+path, map[string]string{}); err != nil {
				return done, err
			}
			gone[path] = true
		}
		done = append(done, r)
	}
	return done, nil
}

func (p porkbunProvider) call(endpoint string, body map[string]string) error {
	body["apikey"], body["secretapikey"] = p.APIKey, p.APISecretKey
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	res, err := porkbun.MakeApiRequest(endpoint, bytes.NewReader(raw), struct {
		Status  string `json:"status"`
		Message string `json:"message"`
	}{})
	if err != nil {
		return err
	}
	if res.Status != "SUCCESS" {
		return fmt.Errorf("porkbun %s: %s %s", endpoint, res.Status, res.Message)
	}
	return nil
}
