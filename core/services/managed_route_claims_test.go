package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"dylaris-core/store"
)

func (f *hubBridgeFakeStore) GetManagedRouteClaim(domain string) (*store.ManagedRouteClaim, error) {
	if f.claimErr != nil {
		return nil, f.claimErr
	}
	if c, ok := f.managed[domain]; ok {
		return &c, nil
	}
	return nil, nil
}

func (f *hubBridgeFakeStore) DeleteManagedRouteClaim(domain string) error {
	delete(f.managed, domain)
	return f.claimErr
}

func (f *hubBridgeFakeStore) DeleteRouteEdition(domain string) error {
	delete(f.editions, domain)
	return nil
}

func (f *republishFakeStore) RecordManagedRoutes(routes []store.ManagedRouteSeen) error {
	f.seen = append(f.seen, routes...)
	return nil
}

// A managed route whose link is withdrawn has no Redis key while the hub still
// holds it, and the hub writes the key back with the link.
func TestRouteOnlyCreateRefusesADomainAServerStillHolds(t *testing.T) {
	const domain, token = "play.example.com", "node-link"
	claim := store.ManagedRouteClaim{Domain: domain, ServerID: 7, LinkToken: token}
	for _, tc := range []struct {
		name    string
		age     time.Duration
		link    bool
		none    bool
		readErr error
		want    error
		anyErr  bool
	}{
		{name: "no claim", none: true},
		{name: "link withdrawn", age: 48 * time.Hour, want: ErrRouteDomainTaken},
		{name: "just withdrawn, link key still there", age: time.Minute, link: true, want: ErrRouteDomainTaken},
		{name: "link admitted and the route long gone", age: time.Hour, link: true},
		{name: "claim unreadable", readErr: errors.New("db down"), anyErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, rdb, fs := newHubBridgeTestGateway(t)
			if !tc.none {
				c := claim
				c.Age = tc.age
				fs.managed = map[string]store.ManagedRouteClaim{domain: c}
			}
			fs.claimErr = tc.readErr
			if tc.link {
				rdb.Set(context.Background(), "link:"+token, "valid", 0)
			}
			err := g.CreateRouteViaLink("tenant-b", domain, "tok-b", "10.0.0.5", 25565)
			live, _ := rdb.Exists(context.Background(), "route:"+domain).Result()
			if tc.anyErr {
				if err == nil || live != 0 {
					t.Fatalf("err %v, live %d; want a refusal and no key", err, live)
				}
				return
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if want := tc.want == nil; (live == 1) != want {
				t.Fatalf("route live = %v, want %v", live == 1, want)
			}
		})
	}
}

// Every delete of a route takes its hold and its editions with it, whichever
// door it came through: the next owner of the name must not inherit "Bedrock
// only", which refuses every Java player.
func TestDeleteRouteTakesClaimAndEditionsAlong(t *testing.T) {
	g, rdb, fs := newHubBridgeTestGateway(t)
	ctx := context.Background()
	const domain = "play.example.com"
	fs.managed = map[string]store.ManagedRouteClaim{domain: {Domain: domain, ServerID: 7}}
	fs.editions = map[string]bool{domain: true}
	rdb.HSet(ctx, RouteEditionsKey, domain, "bedrock", "other.example.com", "both")

	if err := g.DeleteRoute(domain); err != nil {
		t.Fatal(err)
	}
	if len(fs.managed) != 0 || len(fs.editions) != 0 {
		t.Errorf("claims %v, editions %v; want both gone", fs.managed, fs.editions)
	}
	if err := rdb.HGet(ctx, RouteEditionsKey, domain).Err(); !errors.Is(err, redis.Nil) {
		t.Errorf("published edition survived: %v", err)
	}
	if v, _ := rdb.HGet(ctx, RouteEditionsKey, "other.example.com").Result(); v != "both" {
		t.Errorf("another route's edition = %q, want both", v)
	}
}

func TestRepublisherRecordsLiveManagedRoutes(t *testing.T) {
	rdb := newQueueTestRedis(t)
	ctx := context.Background()
	for d, v := range map[string]string{
		"managed.example.com": `{"target_ip":"mc_srv-1","tunnel_id":"tok-n","server_uuid":"srv-1"}`,
		"own.example.com":     `{"target_ip":"10.0.0.1","tunnel_id":"tok-l","core_owned":true,"owner_id":"u"}`,
	} {
		rdb.Set(ctx, "route:"+d, v, 0)
		rdb.SAdd(ctx, "sys:index:routes", d)
	}
	fs := &republishFakeStore{}
	NewRouteRepublisher(fs, rdb).RunOnce(ctx)
	want := store.ManagedRouteSeen{Domain: "managed.example.com", ServerUUID: "srv-1", LinkToken: "tok-n"}
	if len(fs.seen) != 1 || fs.seen[0] != want {
		t.Fatalf("recorded %+v, want only %+v", fs.seen, want)
	}
}

func (f *hubBridgeFakeStore) RecordManagedRoutes([]store.ManagedRouteSeen) error { return nil }
