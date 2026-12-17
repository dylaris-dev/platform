package servers

import (
	"context"
	"errors"
	"log"
	"net/http"
	"slices"

	"github.com/redis/go-redis/v9"

	"dylaris-core/handlers/httpx"
	"dylaris-core/models"
	"dylaris-core/services"
	"dylaris-core/store"
)

// proxyProtocolDefaultSince is the node release that writes the real-IP
// setting into a server's config and reports whether it did.
const proxyProtocolDefaultSince = "2026.10.21.2"

// proxyProtocolInstallGate is asked by every install on an existing server.
// While the switch is on, the software installed has to expect the header
// too: an install the node can configure is sent with the request (keep=true),
// so the node writes or confirms the setting, including after a config wipe;
// anything else is refused with 409 and nothing is written. Answers all false
// while the switch is off.
//
// In auto mode on the local gateway nothing is refused: switchOff asks the caller to switch
// forwarding off before an install that cannot be set up for it, and the auto
// reconcile turns it on again once the new software's status ping shows it
// expects the header. The gate only decides: the caller switches it off with
// applyInstallProxyOff right before it dispatches, after every refusal of its
// own, or a refused install would still have stopped the header the running
// software expects.
func proxyProtocolInstallGate(w http.ResponseWriter, st Deps, srv *models.Server, installerType, version string) (keep, switchOff, refused bool) {
	if !srv.ProxyProtocol {
		return false, false, false
	}
	if services.ProxyProtocolDefaultSoftware(installerType, version) {
		return true, false, false
	}
	if proxyAutoReconciled(st, srv) {
		return false, true, false
	}
	refuseInstallWhileProxyOn(w)
	return false, false, true
}

// proxyAutoReconciled reports whether the auto reconcile would switch srv's
// forwarding back on by itself. It idles unless the gateway is known to be
// local, while the mode column says auto by default everywhere.
func proxyAutoReconciled(st Deps, srv *models.Server) bool {
	if st.Store == nil || services.LocalGatewayErr(st.GatewayRemote) != nil {
		return false
	}
	mode, err := st.Store.GetServerProxyMode(srv.ID)
	return err == nil && mode == store.ProxyModeAuto
}

// applyInstallProxyOff carries out the gate's switchOff (a no-op while off is
// false). ok=false means it could not, and the install was refused with the
// gate's 409. restore puts forwarding back for a command that never went out:
// the software still running goes on demanding the header. vouched is for the
// undo record of a command that does go out: the sub-servers known to expect
// the header, so that a refusal or failure the node reports can switch it back
// on (services.ProxyForwardingRestore).
func applyInstallProxyOff(w http.ResponseWriter, st Deps, srv *models.Server, off bool) (restore func(), vouched []string, ok bool) {
	if !off {
		return func() {}, nil, true
	}
	ctx := context.Background()
	// The node's answer goes first: while it stands, the reconcile would take
	// it for the new software's and switch forwarding on again.
	ready, err := st.Redis.GetDel(ctx, services.ServerProxyReadyKey(srv.UUID)).Result()
	if errors.Is(err, redis.Nil) {
		err = nil
	}
	var subs []string
	if err == nil {
		subs, err = st.Redis.SMembers(ctx, services.ProxyProtocolSubsKey(srv.UUID)).Result()
	}
	if err == nil {
		err = services.ApplyServerProxyProtocol(ctx, st.Store, st.Redis, st.Gateway, srv.ID, srv.UUID, false)
	}
	if err != nil {
		log.Printf("proxy-protocol auto: server %d: could not switch off: %v", srv.ID, err)
		refuseInstallWhileProxyOn(w)
		return nil, nil, false
	}
	srv.ProxyProtocol = false
	// What the running software answered last overrules the older record.
	switch {
	case ready == "0":
	case ready == "1" && !slices.Contains(subs, srv.ActiveSubServer):
		vouched = append([]string{srv.ActiveSubServer}, subs...)
	default:
		vouched = subs
	}
	return func() {
		if err := services.ApplyServerProxyProtocol(ctx, st.Store, st.Redis, st.Gateway, srv.ID, srv.UUID, true); err != nil {
			log.Printf("proxy-protocol auto: server %d: could not switch back on: %v", srv.ID, err)
			return
		}
		srv.ProxyProtocol = true
		for _, sub := range subs {
			if err := services.MarkProxyProtocolSubConfigured(ctx, st.Redis, srv.UUID, sub); err != nil {
				log.Printf("proxy-protocol auto: server %d: recording %s: %v", srv.ID, sub, err)
			}
		}
	}, vouched, true
}

func refuseInstallWhileProxyOn(w http.ResponseWriter) {
	httpx.SendJSONErrorCode(w, "Real player IP is on for this server, and this install cannot be set up to expect it, so nobody could join. Turn off Real player IP (Routes) first, then install.",
		"proxy_protocol_on", http.StatusConflict)
}
