package services

import (
	"context"
	"log"
	"slices"
	"time"

	"github.com/redis/go-redis/v9"

	"dylaris-core/store"
)

// In auto mode a switch, install or version move into software that may not
// expect the header switches forwarding off when it is dispatched. When the
// node then refuses it or puts the old software back, that software goes on
// demanding the header and every join is refused - until the node repeats its
// answer, which can take two minutes: it does not know Core dropped it. So
// Core keeps what it knew in the command's undo record and switches forwarding
// back on when it consumes the failure.

// ProxyForwardingRestore switches forwarding back on for a server that is
// running sub again. Anything that leaves a doubt changes nothing, and the
// reconcile follows the node's next answer.
type ProxyForwardingRestore func(ctx context.Context, serverID int, sub string)

// run calls f if the undo record vouches for sub. vouched is the sub-servers
// known to expect the header at dispatch, empty when the command never switched
// forwarding off.
func (f ProxyForwardingRestore) run(ctx context.Context, serverID int, sub string, vouched []string) {
	if f != nil && sub != "" && slices.Contains(vouched, sub) {
		f(ctx, serverID, sub)
	}
}

// NewProxyForwardingRestore builds it from what StartProxyAutoReconcile takes,
// and applies the same conditions.
func NewProxyForwardingRestore(st proxyAutoStore, rdb *redis.Client, hub proxyProtocolHub, platformOn func(context.Context) (bool, error), gatewayRemote func() (remote, known bool)) ProxyForwardingRestore {
	return func(ctx context.Context, serverID int, sub string) {
		if LocalGatewayErr(gatewayRemote) != nil {
			return
		}
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		srv, auto := findProxyAuto(st, serverID)
		if !auto || srv.Active || !stillOn(ctx, rdb, srv, sub) {
			return
		}
		// An answer that came in since is newer than the record.
		if ready, err := rdb.Get(ctx, ServerProxyReadyKey(srv.UUID)).Result(); (err != nil && err != redis.Nil) || ready == "0" {
			return
		}
		on, err := platformOn(ctx)
		if err != nil {
			log.Printf("proxy-protocol auto: server %d: platform switch unreadable, forwarding not restored: %v", serverID, err)
			return
		}
		routes, err := ReadRoutesFromRedis(ctx, rdb)
		if err != nil {
			log.Printf("proxy-protocol auto: server %d: routes: %v", serverID, err)
			return
		}
		if want, ok := proxyAutoDecide(routes, proxyLinkReader(ctx, rdb), srv.UUID, "1", on); !ok || !want {
			return
		}
		err = ApplyServerProxyProtocol(ctx, st, rdb, hub, srv.ID, srv.UUID, true)
		if err == nil {
			if err := MarkProxyProtocolSubConfigured(ctx, rdb, srv.UUID, sub); err != nil {
				log.Printf("proxy-protocol auto: server %d: recording %s: %v", srv.ID, sub, err)
			}
			// A command another replica dispatched meanwhile may have read
			// forwarding as off and left it alone. A mode the owner changed
			// meanwhile is theirs, and wrote forwarding itself.
			if now, auto := findProxyAuto(st, serverID); !auto || stillOn(ctx, rdb, now, sub) {
				log.Printf("proxy-protocol auto: server %d still runs %s, forwarding back on", srv.ID, sub)
				return
			}
		}
		log.Printf("proxy-protocol auto: server %d: forwarding not restored (%v)", srv.ID, err)
		// Off in all three places again: half on, the reconcile would take it
		// for applied.
		if err := ApplyServerProxyProtocol(context.WithoutCancel(ctx), st, rdb, hub, srv.ID, srv.UUID, false); err != nil {
			log.Printf("proxy-protocol auto: server %d: could not switch off: %v", srv.ID, err)
		}
	}
}

// findProxyAuto returns the server as it is now, if it is in auto mode.
func findProxyAuto(st proxyAutoStore, serverID int) (store.ProxyAutoServer, bool) {
	servers, err := st.ListProxyAutoServers()
	if err != nil {
		log.Printf("proxy-protocol auto: %v", err)
	}
	i := slices.IndexFunc(servers, func(s store.ProxyAutoServer) bool { return s.ID == serverID })
	if i < 0 {
		return store.ProxyAutoServer{}, false
	}
	return servers[i], true
}

// stillOn reports whether srv is on sub with no newer switch, install or
// version move on its way; the record of the one that failed is gone by now.
// "installing" may still be that one's, so only a record makes it a newer one.
func stillOn(ctx context.Context, rdb *redis.Client, srv store.ProxyAutoServer, sub string) bool {
	if srv.ActiveSub != sub || SwitchPending(ctx, rdb, srv.UUID) {
		return false
	}
	if srv.Status != "installing" {
		return true
	}
	n, err := rdb.Exists(ctx, setupBeforeKey(srv.UUID), VersionUpdateUndoKey(srv.UUID)).Result()
	return err == nil && n == 0
}
