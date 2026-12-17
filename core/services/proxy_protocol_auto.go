package services

import (
	"context"
	"log"
	"slices"
	"time"

	"github.com/redis/go-redis/v9"

	"dylaris-core/pkg/leader"
	"dylaris-core/store"
)

// Real player IP in "auto" mode: forwarding follows what the server shows it
// expects. The node pings each running server with and without a PROXY header
// and writes what answered to dylaris:server:<uuid>:proxy_ready (node
// proxy_ready.go). A header sent to a server that does not expect it locks
// every player out, so "auto" forwards only on a positive answer, and only
// through links that can write the header.

// ServerProxyReadyKey is where the node reports what the server expects.
func ServerProxyReadyKey(uuid string) string { return "dylaris:server:" + uuid + ":proxy_ready" }

// proxyAutoWant decides an auto server's forwarding. ok=false means "change
// nothing": the node has not said (an old node, a stopped server whose answer
// expired), and guessing either way could lock players out or drop the IP.
// routesWithout counts only links that are online and lack the capability. A
// link not heard from right now, or no route in Redis, is not a "cannot".
func proxyAutoWant(ready string, platformOn bool, routes, routesWithCap, routesWithout int) (want, ok bool) {
	switch ready {
	case "1":
		switch {
		case !platformOn || routesWithout > 0:
			return false, true
		case routes > 0 && routesWithCap == routes:
			return true, true
		}
	case "0":
		return false, true
	}
	return false, false
}

type proxyLinkState struct{ online, carries bool }

// proxyLinkReader reads what a route's link reports, each link once.
func proxyLinkReader(ctx context.Context, rdb *redis.Client) func(tunnel string) (proxyLinkState, error) {
	links := map[string]proxyLinkState{}
	return func(tunnel string) (proxyLinkState, error) {
		if v, ok := links[tunnel]; ok {
			return v, nil
		}
		caps, online, err := linkPresence(ctx, rdb, tunnel)
		v := proxyLinkState{online, slices.Contains(caps, "client-addr")}
		if err == nil {
			links[tunnel] = v
		}
		return v, err
	}
}

// proxyAutoDecide is proxyAutoWant over the server's routes as Redis holds
// them. An unreadable link changes nothing.
func proxyAutoDecide(routes []GatewayRoute, linkOf func(string) (proxyLinkState, error), uuid, ready string, platformOn bool) (want, ok bool) {
	n, withCap, without := 0, 0, 0
	for _, rt := range routes {
		if !RouteBelongsToServer(rt, uuid) {
			continue
		}
		n++
		link, err := linkOf(rt.TunnelID)
		if err != nil {
			return false, false
		}
		switch {
		case link.carries:
			withCap++
		case link.online:
			without++
		}
	}
	return proxyAutoWant(ready, platformOn, n, withCap, without)
}

type proxyAutoStore interface {
	ListProxyAutoServers() ([]store.ProxyAutoServer, error)
	proxyProtocolStore
}

// ReconcileProxyAuto applies proxyAutoWant to every auto server whose applied
// forwarding differs from it. Every change goes through
// ApplyServerProxyProtocol, the one write path.
func ReconcileProxyAuto(ctx context.Context, st proxyAutoStore, rdb *redis.Client, hub proxyProtocolHub, platformOn bool) {
	servers, err := st.ListProxyAutoServers()
	if err != nil || len(servers) == 0 {
		if err != nil {
			log.Printf("proxy-protocol auto: %v", err)
		}
		return
	}
	routes, err := ReadRoutesFromRedis(ctx, rdb)
	if err != nil {
		log.Printf("proxy-protocol auto: routes: %v", err)
		return
	}
	linkOf := proxyLinkReader(ctx, rdb)
	for _, srv := range servers {
		if srv.Status == "installing" || srv.Status == "stopping" {
			// The answer is about software that is going away, and a last ping
			// of it can land after the install or switch dropped the key.
			if err := rdb.Del(ctx, ServerProxyReadyKey(srv.UUID)).Err(); err != nil {
				log.Printf("proxy-protocol auto: server %d: drop the old answer: %v", srv.ID, err)
			}
			continue
		}
		ready, err := rdb.Get(ctx, ServerProxyReadyKey(srv.UUID)).Result()
		if err != nil && err != redis.Nil {
			continue
		}
		want, ok := proxyAutoDecide(routes, linkOf, srv.UUID, ready, platformOn)
		if !ok || want == srv.Active {
			continue
		}
		if err := ApplyServerProxyProtocol(ctx, st, rdb, hub, srv.ID, srv.UUID, want); err != nil {
			log.Printf("proxy-protocol auto: server %d -> %v: %v", srv.ID, want, err)
			continue
		}
		if want {
			if err := MarkProxyProtocolSubConfigured(ctx, rdb, srv.UUID, srv.ActiveSub); err != nil {
				log.Printf("proxy-protocol auto: server %d: recording %s: %v", srv.ID, srv.ActiveSub, err)
			}
		}
		log.Printf("proxy-protocol auto: server %d forwarding %v (server reported proxy_ready=%s)", srv.ID, want, ready)
	}
}

// StartProxyAutoReconcile runs ReconcileProxyAuto every 20 s on the leader,
// and only while the gateway mode is known and local: it reads the local routes
// and link caps and writes through the local hub.
func StartProxyAutoReconcile(ctx context.Context, st proxyAutoStore, rdb *redis.Client, hub proxyProtocolHub, platformOn func(context.Context) (bool, error), l leader.Election, gatewayRemote func() (remote, known bool)) {
	go func() {
		t := time.NewTicker(20 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			if l != nil && !l.IsLeader() {
				continue
			}
			if LocalGatewayErr(gatewayRemote) != nil {
				continue
			}
			proxyAutoTick(ctx, st, rdb, hub, platformOn)
		}
	}()
}

// proxyAutoTick is one pass. A platform switch that could not be read is not
// "off": taken as that, one failed settings read switched forwarding off for
// every auto server, and each of them still demands the header.
func proxyAutoTick(ctx context.Context, st proxyAutoStore, rdb *redis.Client, hub proxyProtocolHub, platformOn func(context.Context) (bool, error)) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	on, err := platformOn(ctx)
	if err != nil {
		log.Printf("proxy-protocol auto: platform switch unreadable, nothing changed: %v", err)
		return
	}
	ReconcileProxyAuto(ctx, st, rdb, hub, on)
}
