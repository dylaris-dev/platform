package services

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"dylaris-core/models"
	"dylaris-core/store"
	"dylaris-pkg/queue"

	"github.com/redis/go-redis/v9"
)

// SetupResultService turns what an installer FOUND into the rows the panel
// shows.
//
// Every other installer is something Core already described: Core picked the
// loader, so Core knows the loader, and the node has nothing to report.
// Importing a backup archive inverts that. The archive describes itself, the
// description is inside a tar the node is already unpacking, and Core has no
// copy - so the node reads it and reports it here.
//
// An archive with no description reports nothing at all, which is the ordinary
// case for anything written before manifests existed and for an archive
// assembled by hand. The files are installed either way; what is lost is the
// automatic loader and mod configuration, which the operator can still set.
type SetupResultService struct {
	store  store.Store
	redis  *redis.Client
	leader LeaderChecker
	// hub carries the switch-off when a node reports it could not configure a
	// new server for the real-IP default (see ProxyProtocol below).
	hub          proxyProtocolHub
	restoreProxy ProxyForwardingRestore
}

func NewSetupResultService(st store.Store, rdb *redis.Client, leader LeaderChecker, hub proxyProtocolHub) *SetupResultService {
	return &SetupResultService{store: st, redis: rdb, leader: leader, hub: hub}
}

// SetProxyRestore wires what a failed setup or reinstall switches back on. Call
// before Start.
func (s *SetupResultService) SetProxyRestore(f ProxyForwardingRestore) { s.restoreProxy = f }

// Start consumes setup reports until ctx is cancelled.
func (s *SetupResultService) Start(ctx context.Context) {
	if s.redis == nil {
		return
	}
	go s.consume(ctx)
	go s.runProxyProtocolSweep(ctx)
	go s.runSetupFailedSweep(ctx)
}

func (s *SetupResultService) runSetupFailedSweep(ctx context.Context) {
	tick := time.NewTicker(setupFailedScanInterval)
	defer tick.Stop()
	for {
		if s.leader == nil || s.leader.IsLeader() {
			s.consumeSetupFailures(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// consumeSetupFailures applies each failure a node kept under SetupFailedKey.
// The key names the server; a report inside it about another one is dropped.
func (s *SetupResultService) consumeSetupFailures(ctx context.Context) {
	var cursor uint64
	for {
		keys, next, err := s.redis.Scan(ctx, cursor, setupFailedPattern, 100).Result()
		if err != nil {
			return
		}
		for _, key := range keys {
			parts := strings.Split(key, ":")
			if len(parts) != 4 {
				continue
			}
			raw, rerr := s.redis.GetDel(ctx, key).Result()
			if rerr != nil {
				continue
			}
			var rep setupReport
			if json.Unmarshal([]byte(raw), &rep) != nil || rep.ServerUUID != parts[2] || rep.Error == "" {
				log.Printf("setup result: dropping an unreadable failure report under %q", key)
				continue
			}
			srv, serr := s.store.GetServerByUUID(rep.ServerUUID)
			if serr != nil || srv == nil {
				log.Printf("setup result: dropping a failure report: server %q could not be loaded: %v", rep.ServerUUID, serr)
				continue
			}
			// Only to the setup it answers. A key that outlived it - an older
			// Core applied the Pub/Sub copy and left the key, the owner retried
			// - would roll the retry back and tell the owner twice.
			if b, ok := readSetupBefore(ctx, s.redis, srv, rep.SubServer); !ok || rep.Attempt == 0 || b.At != rep.Attempt {
				log.Printf("setup result: dropping a failure report for server %q: it answers a setup that is not pending", rep.ServerUUID)
				continue
			}
			s.applyFailure(srv, rep)
		}
		cursor = next
		if cursor == 0 {
			return
		}
	}
}

type setupReport struct {
	ServerUUID string          `json:"serverUuid"`
	SubServer  string          `json:"subServer"`
	Manifest   json.RawMessage `json:"manifest"`
	// Error is set instead of Manifest when the install did not happen. It
	// carries the node's reason, which is the only explanation that exists -
	// the status a failed install writes is "stopped", and that is what a
	// server which installed cleanly and is not running says too.
	Error     string `json:"error"`
	Timestamp int64  `json:"timestamp"`
	// ProxyProtocol answers an install that carried the real-IP request: true
	// when the sub-server's config expects the header (written or already
	// there), false when it does not or the install failed. Absent for every
	// other install. The switch was on before the install went out, so false
	// is the one answer that needs acting on.
	ProxyProtocol *bool `json:"proxyProtocol,omitempty"`
	// Restored, beside Error: the node left the sub-server's files as they
	// were (refused before touching them, or rolled the install back), so
	// the mod rows the dispatch dropped go back too. An older node never
	// sends it, and its failed wipe left nothing behind those rows.
	Restored bool `json:"restored,omitempty"`
	// Durable, beside Error: the node also wrote the report to SetupFailedKey,
	// and consumeSetupFailures applies it from there. An older node never
	// sends it, and its Pub/Sub copy is the only one.
	Durable bool `json:"durable,omitempty"`
	// Attempt, on a durable report: the setup_before dispatch time of the
	// setup it answers. A node writes the key only for a setup that has one.
	Attempt int64 `json:"attempt,omitempty"`
}

// SetupFailedKey is where a node keeps a setup or reinstall failure until Core
// applies it (node/installer_backup.go publishSetupFailure). Pub/Sub reaches
// only a leader listening at that moment, and a report lost to a redeploy or a
// leader change took the rollback with it. Under the per-server prefix the
// node's Redis ACL grants, like switch_failed, which is also what attributes
// it to the node hosting the server.
func SetupFailedKey(serverUUID string) string {
	return "dylaris:server:" + serverUUID + ":setup_failed"
}

const setupFailedPattern = "dylaris:server:*:setup_failed"

// setupFailedScanInterval matches the status watcher's tick, which picks up
// switch_failed and the other durable node reports.
const setupFailedScanInterval = 2 * time.Second

func (s *SetupResultService) consume(ctx context.Context) {
	pubsub := s.redis.PSubscribe(ctx, queue.SetupResultsPattern)
	defer pubsub.Close()
	ch := pubsub.Channel()
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-ch:
			if !ok {
				return
			}
			// Pub/Sub broadcasts to every subscriber, so without the leader
			// gate each Core replica would apply the same report.
			if s.leader != nil && !s.leader.IsLeader() {
				continue
			}
			var rep setupReport
			if err := json.Unmarshal([]byte(msg.Payload), &rep); err != nil {
				log.Printf("setup result: decode failed: %v", err)
				continue
			}
			s.apply(msg.Channel, rep)
		}
	}
}

// apply writes one report, after checking that the node that sent it is the
// node that hosts the server it is talking about.
//
// Pub/Sub carries no sender identity, so the channel name is the only
// attribution there is. Redis already refuses a cross-node publish through the
// node's ACL; reaching a mismatch here means an ACL that was never applied or a
// credential with wider reach than a node's, which is exactly what a second,
// independent check is for. Without it any node - a tenant-owned BYON machine
// included - could rewrite another tenant's loader and mod list.
func (s *SetupResultService) apply(channel string, rep setupReport) {
	token, ok := queue.NodeTokenFromSetupChannel(channel)
	if !ok {
		log.Printf("setup result: dropping a message on unattributable channel %q", channel)
		return
	}
	// A failure report carries no manifest, so the emptiness check cannot come
	// before the branch or the one report a customer most needs would be the
	// one dropped.
	if rep.ServerUUID == "" || (len(rep.Manifest) == 0 && rep.Error == "" && rep.ProxyProtocol == nil) {
		return
	}
	srv, err := s.store.GetServerByUUID(rep.ServerUUID)
	if err != nil || srv == nil {
		log.Printf("setup result: dropping a message from node %q: server %q could not be loaded: %v",
			token, rep.ServerUUID, err)
		return
	}
	node, err := s.store.GetNodeByID(srv.NodeID)
	if err != nil || node == nil {
		log.Printf("setup result: dropping a message from node %q: node %d could not be loaded: %v",
			token, srv.NodeID, err)
		return
	}
	if node.Token != token {
		log.Printf("setup result: DROPPED a report from node %q about server %q, which another node hosts",
			token, rep.ServerUUID)
		return
	}

	if rep.ProxyProtocol != nil {
		s.applyProxyProtocolReport(srv, rep.SubServer, *rep.ProxyProtocol)
		if len(rep.Manifest) == 0 && rep.Error == "" {
			return
		}
	}

	if rep.Error != "" {
		// consumeSetupFailures applies it from the key; twice would tell the
		// owner twice.
		if !rep.Durable {
			s.applyFailure(srv, rep)
		}
		return
	}

	m, ok := DecodeBackupManifest(string(rep.Manifest))
	if !ok {
		log.Printf("setup result: server %q reported a description that could not be read", rep.ServerUUID)
		return
	}
	ApplyImportedManifest(s.store, srv, rep.SubServer, m)
}

// applyFailure puts back what the dispatch of a failed setup wrote and tells
// the owner why.
func (s *SetupResultService) applyFailure(srv *models.Server, rep setupReport) {
	// Before RestoreSetupBefore, which consumes the record.
	if rep.Restored && RestoreSetupMods(context.Background(), s.redis, s.store, srv, rep.SubServer) {
		log.Printf("setup result: server %q has its mod rows of %q back", rep.ServerUUID, rep.SubServer)
	}
	before, _ := readSetupBefore(context.Background(), s.redis, srv, rep.SubServer)
	if RestoreSetupBefore(context.Background(), s.redis, s.store, srv, rep.SubServer) {
		log.Printf("setup result: server %q is back on its previous sub-server and loader", rep.ServerUUID)
		s.restoreProxy.run(context.Background(), srv.ID, before.proxySubAfterFailure(rep.Restored), before.ProxySubs)
	}
	s.notifyInstallFailed(srv, rep.SubServer, rep.Error)
}

// notifyInstallFailed puts the node's reason in front of the person who asked
// for the install.
//
// The owner, not the actor: setup can be triggered by a delegate or by an
// operator, the row does not record who asked, and the server is the owner's
// either way. A notification rather than a status, because the status a failed
// install leaves behind ("stopped") is a real state the server is genuinely in
// - what was missing is the explanation, and it has to survive until somebody
// reads it.
func (s *SetupResultService) notifyInstallFailed(srv *models.Server, subServer, cause string) {
	log.Printf("setup result: install failed for server %q (sub-server %q): %s", srv.UUID, subServer, cause)
	s.notifyInstallFailedVia(s.store, srv, subServer, cause)
}

// installFailureStore is the whole slice of the store this write touches.
// Narrow on purpose, and the seam the test uses.
type installFailureStore interface {
	InsertNotification(n *models.Notification) (int64, error)
}

func (s *SetupResultService) notifyInstallFailedVia(st installFailureStore, srv *models.Server, subServer, cause string) {
	if srv.OwnerID == "" {
		return
	}
	where := srv.Name
	if subServer != "" {
		where = fmt.Sprintf("%s (%s)", srv.Name, subServer)
	}
	if _, err := st.InsertNotification(&models.Notification{
		UserID: srv.OwnerID,
		Type:   "server.install_failed",
		Title:  "Installation failed",
		Body: fmt.Sprintf("Setting up %s did not finish: %s. The server has not been installed; "+
			"check the version you picked and run setup again.", where, cause),
		Link: fmt.Sprintf("/servers/%d", srv.ID),
	}); err != nil {
		log.Printf("setup result: could not record the install failure for server %q: %v", srv.UUID, err)
	}
}

// importManifestStore is the slice of the store an import writes through. Narrow
// on purpose: it is the whole list of things applying an archive's description
// is allowed to change.
type importManifestStore interface {
	UpsertSubServerInstall(in models.SubServerInstall) error
	UpdateServerLoaderMetadata(id int, installerType, minecraftVersion, buildNumber string) error
	ReplaceServerMods(serverID int, subServerName string, mods []models.ServerMod) error
}

// ApplyImportedManifest writes an imported archive's description onto a server.
//
// Exported so the same rules apply wherever an import lands, and tested against
// them directly - the Pub/Sub loop above is plumbing, this is the part with
// decisions in it.
func ApplyImportedManifest(st importManifestStore, srv *models.Server, subServer string, m *BackupManifest) {
	if m == nil || srv == nil {
		return
	}
	if subServer == "" {
		// The node reports the directory it installed into. An empty name is a
		// report we cannot place, and guessing a default would write one
		// archive's loader onto a sub-server it says nothing about.
		log.Printf("setup result: server %q reported a description for no sub-server", srv.UUID)
		return
	}
	// A selective archive left out files its rows describe - mod jars, the
	// loader - so the new server gets none of them, as an overlaid restore does.
	if PartialManifest(m) {
		log.Printf("setup result: server %q: a selective archive, its install and mod rows are not applied", srv.UUID)
		return
	}

	if in := manifestInstallForImport(m); in != nil {
		rec := *in
		// Everything that identifies the SOURCE installation is replaced by the
		// target's own. The archive is being imported into a new server, and an
		// id read out of it would address a row on a different platform.
		rec.ServerID = srv.ID
		rec.SubServerName = subServer
		// An archive from before exact versions carries the line ("1.21") or,
		// for NeoForge, nothing; mods are matched against what is written here.
		rec.McVersion = RecordedMinecraftVersion(rec.InstallerType, rec.McVersion, rec.BuildVersion, rec.Loader)
		// PackID and PackBuildID are primary keys in the source instance's
		// database. On the platform that wrote the archive they mean a specific
		// pack; here they mean whatever happens to hold that id, which is
		// somebody else's pack or nothing at all. Modrinth ids are kept: those
		// identify the same project everywhere.
		if rec.PackID != 0 || rec.PackBuildID != 0 {
			log.Printf("setup result: server %q: dropping the source platform's pack reference (%d/%d) from an imported description",
				srv.UUID, rec.PackID, rec.PackBuildID)
			rec.PackID = 0
			rec.PackBuildID = 0
		}
		if err := st.UpsertSubServerInstall(rec); err != nil {
			log.Printf("setup result: server %q: recording the install: %v", srv.UUID, err)
		} else if srv.ActiveSubServer == "" || srv.ActiveSubServer == subServer {
			// The server's own columns describe whichever sub-server is active.
			// Writing them from a description of an INACTIVE one would relabel
			// the running server as something it is not.
			if err := st.UpdateServerLoaderMetadata(srv.ID, rec.InstallerType, rec.McVersion, rec.BuildVersion); err != nil {
				log.Printf("setup result: server %q: recording loader and version: %v", srv.UUID, err)
			}
		}
	}

	// An entry with an EMPTY list is meaningful and is applied: it says the
	// archive had no mods, so the sub-server must end up with none. Only the
	// absence of an entry means "this archive says nothing", which leaves the
	// rows alone.
	if mods, ok := manifestModsForImport(m); ok {
		if err := st.ReplaceServerMods(srv.ID, subServer, ManifestModRows(mods)); err != nil {
			log.Printf("setup result: server %q/%s: recording mods: %v", srv.UUID, subServer, err)
		}
	}
}

// manifestInstallForImport picks the ONE install record an import applies.
//
// An import creates one sub-server, so a description of several cannot be
// applied without choosing, and choosing wrongly writes the wrong loader. The
// archive's own scope names the one it covers; a whole-server archive with
// exactly one record is unambiguous anyway; anything else is left to the
// operator, which is the same position an archive with no description leaves
// them in.
func manifestInstallForImport(m *BackupManifest) *models.SubServerInstall {
	if m.Scope != "" {
		for i := range m.Installs {
			if m.Installs[i].SubServerName == m.Scope {
				return &m.Installs[i]
			}
		}
		return nil
	}
	if len(m.Installs) == 1 {
		return &m.Installs[0]
	}
	return nil
}

// manifestModsForImport picks the mod list an import applies, by the same rule.
// ok is false when the archive says nothing about mods for this import.
func manifestModsForImport(m *BackupManifest) ([]BackupManifestMod, bool) {
	if m.Scope != "" {
		for _, e := range m.Mods {
			if e.SubServer == m.Scope {
				return e.Mods, true
			}
		}
		return nil, false
	}
	if len(m.Mods) == 1 {
		return m.Mods[0].Mods, true
	}
	return nil, false
}

// applyProxyProtocolReport acts on a node's answer to a real-IP request. A
// "no" switches the server off ONLY when this install's own setup switched it
// on (the new-server default): then the switch never matched a config. For a
// server that was already on, a "no" - a failed install, say - is logged and
// nothing else: its config was set up for the header before. The node can only
// ever turn its OWN server's switch OFF this way (apply checked the
// attribution), which is the safe direction: it never enables anything.
//
// Only an answer to a request Core still has pending is acted on: the owner's
// own switch forgets the request, and an answer nobody asked for - a stray or
// late message - must not override that.
func (s *SetupResultService) applyProxyProtocolReport(srv *models.Server, subServer string, written bool) {
	if s.redis == nil {
		return
	}
	ctx := context.Background()
	raw, err := s.redis.HGet(ctx, proxyProtocolPendingKey, srv.UUID).Result()
	if err != nil {
		log.Printf("setup result: server %q: real-IP answer with no pending request, ignored (err %v)", srv.UUID, err)
		return
	}
	var pending pendingProxyInstall
	_ = json.Unmarshal([]byte(raw), &pending)
	ForgetProxyProtocolInstall(ctx, s.redis, srv.UUID)
	if written {
		if err := MarkProxyProtocolSubConfigured(ctx, s.redis, srv.UUID, subServer); err != nil {
			log.Printf("setup result: server %q: recording %s as configured: %v", srv.UUID, subServer, err)
		}
		log.Printf("setup result: server %q (%s) is configured for the real player IP", srv.UUID, subServer)
		return
	}
	if !pending.Default {
		log.Printf("setup result: server %q (%s): the install did not confirm the real player IP setting; the switch stays on", srv.UUID, subServer)
		return
	}
	if s.hub == nil {
		log.Printf("setup result: server %q could not be configured for the real player IP and nothing can switch it off", srv.UUID)
		return
	}
	if err := ApplyServerProxyProtocol(context.Background(), s.store, s.redis, s.hub, srv.ID, srv.UUID, false); err != nil {
		log.Printf("setup result: server %q could not be configured for the real player IP, and switching it off failed: %v", srv.UUID, err)
		return
	}
	log.Printf("setup result: server %q could not be configured for the real player IP; switched it back off", srv.UUID)
}
