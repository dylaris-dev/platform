package main

// ci: trigger full pipeline run (no-op, safe to remove)

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	agent "dylaris-agent"
	"dylaris-pkg/queue"
	"dylaris-pkg/retry"
	"dylaris-pkg/validate"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
	"github.com/joho/godotenv"
	"github.com/redis/go-redis/v9"
)

var (
	nodeID        string
	clusterSecret string

	// Node Redis. redisEnvAddr is resolveNodeAddr's answer for REDIS_ADDR: the
	// variable, or the warp proxy's loopback on an external node without one. It
	// is only where the address STARTS; nodeRedis (redis_addr.go) is what the
	// node actually dials.
	redisEnvAddr string
	redisDB      int

	// redisViaWarpProxy: the node reached Redis through warp's LOCAL proxy
	// rather than a configured address. Loopback is right for the node, which is
	// host-networked, and wrong for anything in a container - those are resolved
	// against the bridge gateway of the network they join instead.
	redisViaWarpProxy bool

	// redisAddrFollowsCore: this node's address is Core's to give - cached in
	// .redis_addr and replaced by Core's answer. Only a node that holds
	// CLUSTER_SECRET and is not on the proxy; see followsCoreRedisAddr.
	redisAddrFollowsCore bool

	nodeTags          string
	nodeRegion        string
	defaultCpusetCpus string
	statsBufferMaxLen int64
	statsStreamMaxLen int64
	storagePaths      string

	// Port-range config
	portRangeStart int
	portRangeEnd   int
	// portRangeNotice explains a fallback to the default range caused by a
	// fault: an unparseable PORT_RANGE, or the retired PORT_RANGE_START/END
	// still set. Empty when the env value was used as-is or simply left unset.
	// Published in the heartbeat so the panel can surface the typo.
	portRangeNotice string
	portMode        string
	containerPort   int // port MC listens on inside the container

	sftpPort string

	// Dynamic routing modes — loaded from Redis, refreshed every 30s
	routingMode    string // "ip_port" | "both" | "gateway"
	fileAccessMode string // "sftp" | "both" | "beam"

	// pidsLimit is the per-container process/thread cap (cgroup pids controller),
	// loaded from Redis (dylaris:placement:pids_limit) and refreshed every 30s.
	// 0 = unlimited; defaultPidsLimit until an operator saves a value. Anti
	// fork-bomb guard. It counts threads too, so it must leave heavy modded
	// servers room.
	pidsLimit int64

	// ioWeight is the per-container blkio relative weight (10–1000), loaded from
	// Redis (dylaris:placement:io_weight), refreshed every 30s. 0 = unset.
	// Relative fair-share, not a hard cap; effective only with a blkio-weight
	// scheduler (BFQ/CFQ).
	ioWeight uint16
)

// nodeExternal is set at startup: an external/home node forces routing=gateway
// and file access=beam locally, regardless of the platform-global setting
// (spec §9 per-node override), so the panel offers Beam rather than SFTP and
// traffic goes through the gateway instead of a published host port.
//
// It is an ADVERTISED mode, not an enforcement: the SFTP listener is started
// unconditionally further down, so an external node still binds SFTP_PORT.
// Whether it should is a product question, not a comment fix; until it is
// answered, do not read this flag as "SFTP is off here".
var nodeExternal bool

// grpcTLSEnabled gates node<->core gRPC TLS with Core-cert fingerprint pinning.
// Off (default) = plaintext, byte-identical to before. Must match Core's
// GRPC_TLS_ENABLED; skew makes the control channel fail to connect (management
// plane only - running MC servers are unaffected).
var grpcTLSEnabled bool

// grpcTLSFingerprint pins the Core control-channel cert for a node that does NOT
// hold CLUSTER_SECRET (BYON). Delivered out-of-band at enroll (the fingerprint is
// public pinning material, not a secret). Platform nodes leave it empty and derive
// the fingerprint from CLUSTER_SECRET instead.
var grpcTLSFingerprint string

// Redis ACL bootstrap config. Redis ACL is mandatory: the node always fetches its
// per-node secret and derives scoped credentials.
var (
	// coreGRPCAddr is host:port of a Core gRPC endpoint, used for the one-shot
	// secret-bootstrap handshake. Required for a node's first boot, to bootstrap
	// its per-node secret via gRPC (also used to re-confirm after a Redis auth
	// failure); a node with a cached .node_secret can start without it.
	coreGRPCAddr string
	// nodeSecretDir is the directory that holds the cached .node_secret. Set to
	// the first persisted storage path so it survives restarts.
	nodeSecretDir string
	// nodeEnrollToken mirrors NODE_ENROLL_TOKEN (BYON per-user enroll token).
	// Sent only on the gRPC enrolment. It used to ride in the Redis heartbeat
	// too, where nothing read it: a single-use credential on a second channel.
	nodeEnrollToken string
)

// hasTag reports whether comma-separated tags contains target (trimmed).
func hasTag(tags, target string) bool {
	for _, t := range strings.Split(tags, ",") {
		if strings.TrimSpace(t) == target {
			return true
		}
	}
	return false
}

// tagsWithExternal carries the NODE_EXTERNAL flag into the tags the heartbeat
// reports, so Core can tell an external machine from a swarm one.
//
// It could not before. NODE_EXTERNAL is a node-local variable and the BYON
// deploy snippet sets it WITHOUT setting NODE_TAGS, so every external node
// reported empty tags and Node.IsExternal() on the Core side answered false for
// all of them. That silently disabled the "requires gateway" badge too - it is
// guarded by exactly that method.
func tagsWithExternal(tags string, external bool) string {
	if !external || hasTag(tags, "external") {
		return tags
	}
	if strings.TrimSpace(tags) == "" {
		return "external"
	}
	return tags + ",external"
}

// applyExternalOverride forces gateway+beam when external; otherwise passes through.
func applyExternalOverride(routing, file string, external bool) (string, string) {
	if external {
		return "gateway", "beam"
	}
	return routing, file
}

// beamAdvertiseEnabled reports whether this node should publish its Beam
// endpoint to Redis: only when Beam is actually reachable (file mode beam/both,
// or an external node which always forces beam locally). Reads the current
// package-level mode vars, which the 30s mode-refresh loop keeps in sync, so a
// runtime switch into/out of beam starts/stops advertising.
func beamAdvertiseEnabled() bool {
	fam := getFileAccessMode()
	return nodeExternal || fam == "beam" || fam == "both"
}

// sftpEnabled reports whether this node may open an SFTP session at all.
//
// The mirror of beamAdvertiseEnabled above, and it was missing. The listener
// started unconditionally and authenticated against the hashes Core publishes,
// so file_access_mode="beam" switched SFTP off in the PANEL - which refuses to
// hand out credentials and answers "beam_only" - while the transport went on
// accepting logins. Measured on production: with the platform on beam-only, a
// delegate logged in over SFTP with their panel password and listed their
// server's files.
//
// The listener keeps running either way, so a mode switch takes effect on the
// next login without a restart, exactly as it does for beam advertising.
//
// Only "beam" is off, matching the panel route (handlers/servers_sftp.go): a
// mode that was never configured reads as empty and must behave as it always
// has. An external node forces beam locally whatever the platform says, which
// is the same rule that route applies.
func sftpEnabled() bool {
	return !nodeExternal && getFileAccessMode() != "beam"
}

type NodeCommand struct {
	Action string `json:"action"`
	// IssuedAt is when Core queued the command (unix seconds, Core's clock);
	// 0 from a Core that predates it. See stalePowerAction.
	IssuedAt int64 `json:"issuedAt,omitempty"`
	// IssuedAtMs is the same instant in milliseconds, 0 from an older Core;
	// it orders a delete and a re-create queued in the same second.
	IssuedAtMs int64           `json:"issuedAtMs,omitempty"`
	Config     ServerConfig    `json:"config"`
	Installer  InstallerConfig `json:"installer"`
	TargetPath string          `json:"targetPath,omitempty"`

	// backup_run and backup_restore are the only actions Core dispatches as a
	// FLAT payload (services.QueueService.SendRawCommand): they carry their
	// identifiers at the top level and have no "config" object at all. Decoding
	// one into this struct therefore leaves Config zero, which is why the
	// dispatcher's identifier guard reads them through commandIdentifiers rather
	// than off Config directly.
	ServerUUID string `json:"serverUuid,omitempty"`
	SubServer  string `json:"subServer,omitempty"`

	// migrate_in (auto-move) parameters. Carried as top-level fields like
	// TargetPath rather than stuffed into Config, since they describe
	// the move, not the server.
	SourceNodeID string `json:"sourceNodeId,omitempty"`
	// Attempt names one attempt of a move; progress is reported under
	// queue.MigrationProgressID(uuid, attempt). Empty from an older Core.
	Attempt        string `json:"attempt,omitempty"`
	MigrateToken   string `json:"migrateToken,omitempty"`
	ExpectedSha256 string `json:"expectedSha256,omitempty"`
	// ExpectedSize is the byte size the SOURCE announced for the staged
	// archive, and the bound the pull enforces on the response. The sha256 is
	// not that bound - it is checked after the last byte is already on disk.
	// Absent (an older core) means no cap, i.e. the previous behaviour.
	ExpectedSize int64 `json:"expectedSize,omitempty"`
	// SourcePrivateIPs: the source node's LAN IPs to probe before the overlay
	// (BYON same-LAN fast path). Empty = overlay-only (platform moves).
	SourcePrivateIPs []string `json:"sourcePrivateIps,omitempty"`
	// Pre-signed S3/R2 URLs for the cross-LAN BYON R2 transfer fallback:
	// migrate_push_r2 uploads to PresignedPutURL, migrate_pull_r2 downloads from
	// PresignedGetURL. The node never receives bucket credentials.
	PresignedPutURL string `json:"presignedPutUrl,omitempty"`
	PresignedGetURL string `json:"presignedGetUrl,omitempty"`
	// PresignedPartURLs and PartSize carry an archive too large for one PUT
	// as a multipart upload; an older Core sends neither.
	PresignedPartURLs []string `json:"presignedPartUrls,omitempty"`
	PartSize          int64    `json:"partSize,omitempty"`
}

func main() {
	parseConfig()

	log.Printf("Starting Dylaris Node '%s'...", nodeID)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Where Redis is: the warp proxy, else what Core last said (cached - only on
	// a node that follows Core), else REDIS_ADDR. With none of them, the secret
	// bootstrap below - or one more auth round trip after it - asks Core. See
	// redis_addr.go.
	cachedRedisAddr := ""
	if redisAddrFollowsCore {
		cachedRedisAddr, _ = loadRedisAddr(nodeSecretDir)
	}
	bootAddr, bootSrc := resolveBootRedisAddr(redisEnvAddr, redisViaWarpProxy, cachedRedisAddr)
	nodeRedis.set(bootAddr, bootSrc == redisAddrFromFile)
	if bootAddr != "" && !redisViaWarpProxy {
		log.Printf("Redis address %s, from %s", bootAddr, bootSrc)
	}

	// Before ensureNodeSecret: enrolment there may replace .node_id.
	bootNodeIDs := nodeIdentities(nodeSecretDir)
	secret := ensureNodeSecret(ctx)
	if secret == nil {
		log.Fatal("redisacl: shutdown before node secret could be obtained")
	}
	// ensureNodeSecret asks Core only when it has no cached secret. A node that
	// has one but knows no address still has to ask.
	if nodeRedis.current() == "" {
		s := askCoreForRedisAddr(ctx)
		if s == nil {
			log.Fatal("redisaddr: shutdown before a Redis address could be obtained")
		}
		// The same rule as every re-confirm: a secret Core rotated restarts the
		// agent, an unchanged one is a no-op.
		setNodeSecret(s, true)
		secret = s
	}
	log.Printf("Connecting to Redis at %s (DB: %d)", nodeRedis.current(), redisDB)

	rdb := newNodeRedisClient(secret)

	// Non-fatal: retry on the platform's shared schedule (12x5s, then every
	// 30s). On auth failure re-confirm with Core (which re-applies the ACL) and
	// rebuild the client if the secret changed. MC containers keep running
	// throughout, so a slow Core/Valkey never takes the node down.
	var bo retry.Backoff
	for {
		if err := rdb.Ping(ctx).Err(); err == nil {
			break
		} else {
			log.Printf("redisacl: Redis ping failed, re-confirming ACL with Core: %v", err)
		}
		if s, berr := bootstrapSecretViaGRPC(ctx, false); berr == nil && len(s) == 32 {
			// setNodeSecret restarts the agent (log.Fatal) if this differs from
			// the secret we just tried against Redis - a genuine rotation, not
			// just Valkey having lost the aclfile. The rebuild below only runs
			// when the secret is unchanged (Core just re-applied the same ACL),
			// clearing any connections poisoned by the earlier auth failure.
			setNodeSecret(s, true)
			_ = rdb.Close()
			rdb = newNodeRedisClient(s)
		} else if berr != nil {
			log.Printf("redisacl: re-confirm with Core failed: %v", berr)
		}
		select {
		case <-ctx.Done():
			log.Fatal("redisacl: shutdown during Redis bootstrap")
		case <-time.After(bo.Next()):
		}
	}
	log.Println("Connected to Redis (ACL mode)")
	// The address just proved itself, so it is cached unless it came from the
	// cache. Only on a node that follows Core: anywhere else nothing would ever
	// replace the file, and it would outrank the operator's own REDIS_ADDR.
	if redisAddrFollowsCore {
		nodeRedis.persistIfNew()
	}

	// Wired here, immediately after Redis authenticates and before the mesh
	// starts, so the very first control-channel failure already has somewhere to
	// go. Redis is the channel that survives a broken gRPC link, which is the
	// only reason the panel can ever show why a node is offline.
	initNodeErrLog(rdb, nodeID)

	// Redis-ACL recovery watchdog: if a Valkey restart drops this node's scoped
	// ACL user, go-redis re-auth fails (NOAUTH/NOPERM) with no self-heal. On
	// sustained auth failure the watchdog re-bootstraps over gRPC (Redis-
	// independent), making Core re-provision the SAME user + password so this
	// existing rdb re-auths transparently. Fail-closed; capped backoff.
	go redisACLWatchdog(ctx, rdb)

	// The ids read before enrolment name the previous boot, whose beacons are
	// this node's own (R35-12).
	formerNodeIDs = formerIDsOf(bootNodeIDs)

	// Multi-storage: init StorageManager with configured paths
	storageMgr := NewStorageManager(storagePaths, rdb)
	storageMgr.LogStorageInfo()
	globalStorageMgr = storageMgr
	// Before the SFTP and Beam servers start taking writes.
	resumeStagedWithdrawals(storageMgr)

	dockerMgr, err := NewDockerManager(storageMgr)
	if err == nil {
		dockerMgr.stopGracefully = func(uuid string) { gracefulStop(rdb, uuid, dockerMgr) }
		dockerMgr.announceStarting = func(uuid string) {
			rdb.Set(context.Background(), fmt.Sprintf("dylaris:server:%s:status", uuid), "starting", 30*time.Second)
		}
		dockerMgr.floodgateRDB = rdb
	}
	if err != nil {
		log.Fatalf("Failed to init Docker Manager: %v", err)
	}
	// Make the docker manager available to installers that need a JVM
	// container (Forge / NeoForge).
	SetDockerManager(dockerMgr)
	// Before any container is created: it learns the log driver they are capped by.
	dockerMgr.startDockerHygiene(ctx)

	// Wire the control-plane (RCON / tab-proxy) address resolver to the Docker
	// daemon. Daemon-authoritative resolution works from a host-net node and has
	// no DNS-wildcard SSRF surface; the guard still runs on the result.
	resolveMCContainerIP = dockerMgr.ResolveMCContainerIP

	// The warp proxy listens in the HOST namespace. A node that is not host-net
	// has its own loopback, so it would be dialling itself. The deploy snippet
	// is host-net, but an operator who changed that gets connection-refused with
	// no clue why, so say it once here instead.
	if redisViaWarpProxy && !dockerMgr.selfHostNet {
		log.Printf("WARNING: using the local warp proxy (%s) but this node is NOT host-networked; 127.0.0.1 is this container, not the host where warp listens. Set REDIS_ADDR/CORE_GRPC_ADDR explicitly or run the node with network_mode: host.", nodeRedis.current())
	}

	// Port manager always active — routing mode (from Redis) decides at runtime whether to bind ports
	dockerMgr.portMgr = NewPortManager(rdb, nodeID, portRangeStart, portRangeEnd, getPortMode)
	// Redis holds the port ledger but is in-memory only, so a host reboot wipes
	// it while the containers keep their ports. Rebuild it from them.
	bound := dockerMgr.ExistingHostPortBindings()
	dockerMgr.portMgr.AdoptContainerBindings(bound)
	var mcContainers map[string]bool
	if cs, err := dockerMgr.ListAllMCContainers(); err == nil {
		mcContainers = map[string]bool{}
		for _, c := range cs {
			mcContainers[c.UUID] = true
		}
	}
	dockerMgr.restorePortLedger(mcContainers, bound)

	// Load routing modes from Redis, refresh every 30s
	// Defaults before the first poll; setModes so nothing reads them unguarded.
	setModes("ip_port", "sftp", portMode, containerPort, ioWeight, pidsLimit)
	loadModesFromRedis(ctx, rdb)

	// After the first loadModesFromRedis: the first round runs at once, and
	// on the compiled-in 25565 it dropped the admin-set game port between
	// servers until the next round.
	//
	// Per-server ingress policy: a game server accepts the node, the Link, and
	// whatever Core has allowed. See netpolicy.go for why it is enforced in the
	// container's own namespace and why that needs no new privilege here.
	//
	// On an external or BYON node too, since 2026-11-02: there the servers are
	// separated only when they belong to more than one owner, and otherwise get
	// the egress block of the cloud metadata address alone. See
	// netpolicy_plan.go. NETPOLICY=off is the operator's way out, =on separates
	// regardless of what Core says.
	dockerMgr.external = nodeExternal
	switch strings.ToLower(strings.TrimSpace(os.Getenv("NETPOLICY"))) {
	case "off":
		// Off is a rollback, so it removes what an earlier run applied.
		log.Printf("netpolicy: switched off (NETPOLICY=off); removing the rules of this node's servers")
		go dockerMgr.removeNetPolicy(ctx, dockerMgr.resolveSelfImage(selfContainerRef()))
	case "on":
		dockerMgr.netPolicyForce = true
		fallthrough
	default:
		// selfContainerRef, not the hostname: a host-networked node's hostname
		// is the HOST's, and inspecting by it found nothing, so no helper image.
		self := selfContainerRef()
		dockerMgr.selfContainer = self
		dockerMgr.netPolicyImage = dockerMgr.resolveSelfImage(self)
		if dockerMgr.netPolicyImage == "" {
			log.Printf("netpolicy: could not resolve this node's own image; per-server rules are NOT being applied")
		}
		startNetPolicyReconciler(ctx, dockerMgr, rdb, nodeID)
	}

	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				loadModesFromRedis(ctx, rdb)
			}
		}
	}()

	// SFTP server: gives users SSH/SFTP access to their server directories
	sftpSrv := NewSFTPServer(rdb, storageMgr, nodeID)
	go sftpSrv.Start(ctx, sftpPort)

	// One quota provider per storage path: project quotas are per filesystem,
	// so a single provider would silently skip every server not on the first path.
	quotaProvider := NewQuotaSet(storageMgr)
	globalQuotaSet = quotaProvider

	// On startup, restart any running MC containers with stale Redis config.
	// In the background: each stale container sits out a full graceful stop,
	// and inline that kept the heartbeat and the command listener down for
	// minutes. It takes each server's power lock, so commands do not race it.
	// Then every running server still on a profile from before the tenant
	// seccomp profile, one at a time; after the Redis pass, which already
	// recreates the stale ones it finds.
	go func() {
		dockerMgr.ReconcileRedisEnv(rdb)
		dockerMgr.ReconcileSeccomp(rdb)
	}()

	// Shared agent monitor for heartbeat + system stats (single gopsutil instance)
	mon, monErr := agent.NewMonitor(agent.MonitorConfig{})
	if monErr != nil {
		log.Printf("Warning: system monitor init failed: %v", monErr)
		mon = nil
	}
	// 1-second poll goroutine for accurate speed delta calculations
	if mon != nil {
		go func() {
			ticker := time.NewTicker(1 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					mon.Shutdown()
					return
				case <-ticker.C:
					mon.GetCurrentStats()
				}
			}
		}()
	}

	// Shared-storage detection. A storage path mounted into two nodes cannot
	// work - node identity itself lives there - and the failure is otherwise
	// silent until a migration destroys a server. Diagnostic only: it warns
	// loudly and reports through the heartbeat, it never refuses to start.
	globalSharedStorage = newSharedStorageDetector(nodeID, storageMgr.Paths)
	globalSharedStorage.Run(ctx.Done())

	// Built before the command listener starts, so a backup or restore that is
	// already queued can ask Core for its URLs; Run connects further down.
	streamHandler := NewStreamHandler(storageMgr)
	meshMgr := NewMeshManager(nodeID, rdb, streamHandler)
	coreRequest = meshMgr.Request

	go startDiscoveryLoop(ctx, rdb, nodeID, nodeTags, nodeRegion, mon, dockerMgr)
	go runCoreLoadPublisher(ctx, rdb, nodeID)
	// Before the consumer: a restore the queue redelivers after a restart must
	// not budget its disk around the stage its killed run left behind.
	runRestoreCleanup(storageMgr)
	// After the restore cleanup, which puts back a sub-server a killed swap
	// left only in its stash: one missing here would have its jar stash
	// dropped. Before the consumer, so a redelivered setup finds none.
	recoverStashesAtBoot(storageRoots(storageMgr))
	// Before the consumer too: a spooled backup redelivered at boot read no
	// policy and no spool dir and uploaded from the live tree, and clearing
	// the spool after it started could delete the file it was writing.
	globalSpoolDir = backupSpoolDir(storageMgr.Paths())
	clearBackupSpool(globalSpoolDir)
	watchBackupPolicy(ctx, rdb, nodeID, globalSpoolDir)
	go listenForCommands(ctx, rdb, dockerMgr, nodeID, quotaProvider, storageMgr)
	go StartStatsCollector(ctx, rdb, dockerMgr, nodeID, statsBufferMaxLen, quotaProvider)
	go startVoiceForwarder(ctx, rdb, dockerMgr, nodeID)
	go startMediaForwarder(ctx, rdb, dockerMgr, nodeID, "bedrock", bedrockUplinkPort)
	// Caps and TTLs on the keys a server's own shipper credential can write.
	startShipperKeyGuard(ctx, dockerMgr, rdb)
	go StartNodeSystemStats(ctx, rdb, nodeID, statsStreamMaxLen, mon)
	go StartReconciler(ctx, rdb, dockerMgr, storageMgr)
	// Purge .pre-restore-* dirs left over from crashed restores.
	StartRestoreCleanup(ctx, storageMgr)

	// gRPC Mesh: connect outbound to all Cores
	go meshMgr.Run(ctx)

	// Beam: file transfer gRPC server (BEAM_GRPC_PORT, default :25521).
	//
	// BEAM_JWT_SECRET is the fleet key. It is OPTIONAL: a ticket also carries a
	// per-node proof derived from this node's own secret, which is the only key
	// a BYON machine has, and Authenticate prefers that. The fleet key stays as
	// the fallback for a ticket minted before Core could load the node secret.
	beamThrottle := NewBeamThrottle(ctx, rdb)
	beamJWTSecret := getSecretEnv("BEAM_JWT_SECRET")
	if beamJWTSecret == "" {
		// Not a warning any more. It used to say "will reject all tickets",
		// which was true then and is the exact state the per-node proof exists
		// to fix - leaving it would send an operator hunting a secret they are
		// deliberately not given.
		log.Printf("BEAM_JWT_SECRET unset - Beam tickets are authenticated by this node's own per-node proof")
	}
	go StartBeamServer(ctx, rdb, storageMgr, beamThrottle, beamJWTSecret, nodeID)

	// Migration (auto-move) pull endpoint (MIGRATION_PORT, default :25522).
	// archivePathFor serves only a staged archive produced by migrate_out.
	go StartMigrationServer(ctx, rdb, nodeID, migrationArchivePathFor(storageMgr))

	// A Link this node started in an earlier version is removed once, here. The
	// node no longer runs one: the Link is its own service, with its own
	// identity and its own Redis login, and a leftover container would keep
	// serving on a frozen image and a frozen credential with nothing left that
	// could update or stop it.
	go dockerMgr.RemoveOwnLinkContainer()
	removeStaleLinkCreds(nodeSecretDir)
	go StartLinkUpdater(ctx, dockerMgr) // see link_updater.go; off unless LINK_AUTO_UPDATE=true

	c := make(chan os.Signal, 1)
	signal.Notify(c, os.Interrupt, syscall.SIGTERM)
	<-c
	log.Println("Shutting down node gracefully...")
}

// parseBoolEnvDefault reads a boolean env var the way Core's
// config.ParseBoolEnvDefault does, so a flag both sides must agree on cannot
// mean different things on each end. Accepts everything strconv.ParseBool does
// (1/t/T/TRUE/True/true and the false counterparts); unset, empty or
// unparseable keeps def.
//
// Keeping def on an UNPARSEABLE value matters for a default-ON flag: discarding
// the parse error would read GRPC_TLS_ENABLED=yes as false and silently drop
// transport security, while the operator's file says otherwise. A refused value
// is logged and changes nothing.
//
// CROSS-MODULE: the node agent is a separate Go module and cannot import Core's
// config package. grpc_tls_env_test.go pins these semantics against
// strconv.ParseBool itself so the two copies cannot drift apart in meaning.
func parseBoolEnvDefault(key string, def bool) bool {
	raw, ok := os.LookupEnv(key)
	if !ok {
		return def
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return def
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		log.Printf("config: %s=%q is not a boolean; keeping the default %v. Use true/false.", key, raw, def)
		return def
	}
	return v
}

// getSecretEnv resolves a secret with Docker/Portainer secrets support.
// Precedence: contents of "<key>_FILE" (trimmed) -> plain "<key>" -> "". This
// lets operators mount a secret at a path instead of putting it in plain env.
// An unreadable/empty *_FILE logs and falls through to the env value.
func getSecretEnv(key string) string {
	if path := os.Getenv(key + "_FILE"); path != "" {
		if data, err := os.ReadFile(path); err == nil {
			if v := strings.TrimSpace(string(data)); v != "" {
				return v
			}
			log.Printf("config: %s_FILE (%s) is empty; falling back to %s", key, path, key)
		} else {
			log.Printf("config: failed to read %s_FILE (%s): %v; falling back to %s", key, path, err, key)
		}
	}
	return os.Getenv(key)
}

func parseConfig() {
	if _, err := os.Stat(".env"); os.IsNotExist(err) {
		log.Println("No .env file found. Using system environment variables.")
	} else {
		godotenv.Load()
	}

	// 1. Node Basics
	clusterSecret = getSecretEnv("CLUSTER_SECRET")
	nodeTags = os.Getenv("NODE_TAGS")
	nodeExternal = os.Getenv("NODE_EXTERNAL") == "true" || hasTag(nodeTags, "external")
	if nodeExternal {
		log.Println("Node flagged EXTERNAL — forcing gateway routing + beam file access locally")
	}
	nodeTags = tagsWithExternal(nodeTags, nodeExternal)
	nodeRegion = os.Getenv("NODE_REGION")

	// CLUSTER_SECRET is OPTIONAL: a node authenticates to Redis via its
	// gRPC-bootstrapped per-node secret, not the cluster secret. In-cluster nodes
	// still use CLUSTER_SECRET for the cluster proof + gRPC TLS pin when present.
	// The name this node gives on FIRST contact. Its identity is the uuid Core
	// assigns at enrolment (cached in .node_id, loaded before anything dials);
	// this name only matters until then, and Core prefers the enroll token's
	// label over it. NODE_ID is no longer read here: it used to be this name,
	// and an old kit that still sets it changes nothing now.
	//
	// machineHostname, not os.Hostname: inside a Swarm task the kernel answers
	// with the container id (2026-10-17: "7e85474cec0f").
	nodeID = machineHostname()
	if nodeID == "" {
		log.Fatal("FATAL: the machine's hostname could not be determined (set NODE_HOSTNAME)")
	}

	// 2. Node Redis. Where the address STARTS: REDIS_ADDR, or the warp proxy's
	// loopback on an external node without it. A node holding CLUSTER_SECRET no
	// longer needs either: it boots from its cached .redis_addr or asks Core
	// (main, and redis_addr.go). A node without the secret resolves exactly as it
	// always did, and still refuses to start with neither.
	redisEnvAddr, redisViaWarpProxy = resolveNodeAddr(os.Getenv("REDIS_ADDR"), nodeExternal, warpProxyRedisPort)
	if redisViaWarpProxy {
		log.Printf("REDIS_ADDR unset on an external node: using the local warp proxy at %s", redisEnvAddr)
	}
	redisDB = 0
	if dbStr := os.Getenv("REDIS_DB"); dbStr != "" {
		if db, err := strconv.Atoi(dbStr); err == nil {
			redisDB = db
		}
	}
	redisAddrFollowsCore = followsCoreRedisAddr(clusterSecret, redisViaWarpProxy)
	if !redisAddrFollowsCore && redisEnvAddr == "" {
		log.Fatal("FATAL: REDIS_ADDR is missing. This node holds no CLUSTER_SECRET, so Core does not give it " +
			"a Redis address: set REDIS_ADDR, or NODE_EXTERNAL=true to use the local warp proxy.")
	}

	// SIDECAR_REDIS_ADDR was the address baked into MC containers and the Link,
	// and the input that decided per-tenant network isolation. Both are gone:
	// containers are given this node's own address (or the per-network gateway
	// on the warp proxy), and the per-server network policy is the isolation
	// now. Nodes deployed before this still carry it, so say it does nothing
	// rather than leave an operator believing it does.
	if os.Getenv("SIDECAR_REDIS_ADDR") != "" || os.Getenv("SIDECAR_REDIS_DB") != "" {
		log.Println("SIDECAR_REDIS_ADDR / SIDECAR_REDIS_DB are set and IGNORED: MC containers and the Link are given this node's own Redis address. Remove them from the node's environment.")
	}

	// 3. CPU Pinning (cpuset-cpus) default for all MC containers on this node
	defaultCpusetCpus = os.Getenv("DYLARIS_CPUSET_CPUS")
	if defaultCpusetCpus != "" {
		log.Printf("Default CPU pinning (cpuset-cpus): %s", defaultCpusetCpus)
	}

	// 4. Stats buffer stream MAXLEN (default: 1800 = 1 hour at 2s intervals)
	// RAM per entry: ~150 bytes (stream overhead + JSON payload)
	//
	// Examples (entries x 150 bytes x server count):
	//   100 servers  x 1800 = 27 MB
	//   10k servers  x 1800 = 2.7 GB
	//   100k servers x 1800 = 27 GB
	//
	// Reduce for large deployments, e.g. 150 (5 min buffer):
	//   100k servers x 150 = 2.25 GB
	statsBufferMaxLen = 1800
	if v := os.Getenv("DYLARIS_STATS_BUFFER_MAXLEN"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			statsBufferMaxLen = n
		}
	}
	log.Printf("Stats buffer MAXLEN: %d entries", statsBufferMaxLen)

	// Node system stats stream (CPU/RAM/Net of the host)
	statsStreamMaxLen = 360 // ~30 min at the 5 s interval
	if v := os.Getenv("STATS_STREAM_MAXLEN"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			statsStreamMaxLen = n
		}
	}

	// Storage paths (comma-separated, default: ./dylaris_data/servers)
	storagePaths = os.Getenv("STORAGE_PATHS")

	// Redis ACL bootstrap config. nodeEnrollToken is read here for the gRPC
	// bootstrap, the one place it is sent.
	coreGRPCAddr, _ = resolveNodeAddr(os.Getenv("CORE_GRPC_ADDR"), nodeExternal, warpProxyCorePort)
	nodeEnrollToken = os.Getenv("NODE_ENROLL_TOKEN")
	// Cache the per-node secret on the first persisted storage path so it
	// survives restarts (resolved the same way StorageManager picks paths[0]).
	nodeSecretDir = firstPersistedStoragePath(storagePaths)
	// Warned, never refused: booting on a bare mountpoint can enrol a new node,
	// but every refusal so far stopped a healthy one.
	if msg := identityDirWarning(storagePaths); msg != "" {
		log.Print(msg)
	}
	log.Printf("Redis ACL: node uses scoped credentials (secret dir: %s)", nodeSecretDir)
	if coreGRPCAddr == "" {
		log.Println("WARNING: CORE_GRPC_ADDR is empty. A first-boot node cannot bootstrap its per-node secret without a reachable Core gRPC endpoint; a node with a cached secret can still run.")
	}

	// NODE_MANAGES_LINK and LINK_IMAGE are read and ignored, once, so a machine
	// still carrying them in its deploy file learns why nothing happens.
	if os.Getenv("NODE_MANAGES_LINK") != "" || os.Getenv("LINK_IMAGE") != "" {
		log.Printf("NODE_MANAGES_LINK and LINK_IMAGE do nothing any more: the Link is its own service now. Remove them and run the Link beside this node (the deploy file in the panel does).")
	}

	// Parsed the way Core parses it, and defaulted the same way (ON). This flag
	// is worthless unless both ends read the SAME value out of the same string:
	// Core accepts 1/t/T/TRUE/True, a bare == "true" accepted only "true", so
	// GRPC_TLS_ENABLED=1 used to turn TLS on at Core and leave every node
	// dialing plaintext. A TLS listener refuses those, so the whole management
	// plane drops while both config files read correct to whoever wrote them.
	grpcTLSEnabled = parseBoolEnvDefault("GRPC_TLS_ENABLED", true)
	grpcTLSFingerprint = strings.TrimSpace(os.Getenv("GRPC_TLS_FINGERPRINT"))

	// Resolve the pin at BOOT, not at the first dial. coreDialCreds() is called
	// from the mesh loop and from the Redis-ACL bootstrap, so a missing pin used
	// to surface as a log.Fatalf minutes in, from whichever of the two got there
	// first - or, on a node whose mesh had not started, not at all. Failing here
	// puts the reason on the first screen of the log.
	//
	// The fingerprint is echoed because Core logs the same prefix for the cert it
	// serves. Two log lines an operator can hold side by side turn "the node is
	// offline" into "these two strings differ", which is the whole difference
	// between a pin that is debuggable and one that is not.
	if grpcTLSEnabled {
		src, fp, ferr := resolveCorePin()
		if ferr != nil {
			log.Fatalf("FATAL: GRPC_TLS_ENABLED is on but no certificate pin is available: %v\n"+
				"  A node in the cluster derives the pin from CLUSTER_SECRET; a BYON node needs\n"+
				"  GRPC_TLS_FINGERPRINT, which the panel writes into the deploy snippet. Re-copy the\n"+
				"  snippet from the panel, or set GRPC_TLS_ENABLED=false on Core AND every node.", ferr)
		}
		log.Printf("gRPC TLS ENABLED - pinning Core's control-channel certificate (pin source: %s, fp=%s...). "+
			"Core logs the same prefix at startup; if they differ, the two ends hold different CLUSTER_SECRETs.",
			src, fp[:16])
	} else {
		log.Println("WARNING: GRPC_TLS_ENABLED is false; node<->Core gRPC is UNENCRYPTED and carries console output, RCON and file transfer. " +
			"Rely on an encrypted overlay (WireGuard/VPN) between node and Core, or drop the override so it defaults back to true.")
	}

	// Port range stays env-only because firewall rules on the host must
	// match. Allocation strategy + container port move to admin settings
	// (published to Redis by Core) and are loaded later in loadModesFromRedis.
	portRangeStart, portRangeEnd, portRangeNotice = resolvePortRange()
	if portRangeNotice != "" {
		log.Printf("Port config: %s", portRangeNotice)
	}
	portMode = "sequential" // default until loadModesFromRedis overrides
	containerPort = 25565   // default MC port; admin can change globally in Settings → Nodes → Placement
	// A process cap until an operator saves one. Unlimited was the default, and
	// one fork bomb exhausted the host's pids for every tenant and the node.
	// A saved 0 still means unlimited (Docker's own reading of 0).
	pidsLimit = defaultPidsLimit
	log.Printf("Port config: range=%d-%d (mode/container_port load from settings)", portRangeStart, portRangeEnd)

	sftpPort = os.Getenv("SFTP_PORT")
	if sftpPort == "" {
		sftpPort = "25520"
	}

	// Extra hosts operators trust for Core-minted pack-build .mrpack mirror
	// URLs (installer_modpack.go). Merged once here, before any command
	// processing, so there's no concurrent-write race on modpackAllowedHosts.
	loadExtraModpackHosts()
}

// firstPersistedStoragePath resolves the directory used to cache .node_secret.
// It mirrors how StorageManager picks paths[0]: the first non-empty entry of
// STORAGE_PATHS (as an absolute path), or the default ./dylaris_data/servers
// when unset. Keeping it consistent with StorageManager ensures the cache lands
// on a persisted volume that survives container restarts.
func firstPersistedStoragePath(pathsCSV string) string {
	for _, p := range strings.Split(pathsCSV, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if abs, err := filepath.Abs(p); err == nil {
			return abs
		}
		return p
	}
	baseDir, _ := os.Getwd()
	return filepath.Join(baseDir, "dylaris_data", "servers")
}

// publicIPTTL is how long a resolved public address is reused. The heartbeat
// runs every 5s and a machine's public address changes on the order of days, so
// the lookup does not belong on that tick: unthrottled it was three external
// requests per node per 5 seconds, against a free third-party service that will
// eventually answer with a rate limit instead of an address.
const publicIPTTL = 5 * time.Minute

// publicIPRetry spaces out lookups after a FAILED one. Without it an outage
// re-ran all three services on every 5s beat - up to 9s per beat when they are
// blackholed, against a 15s discovery TTL - and kept a rate limit in force.
const publicIPRetry = time.Minute

var (
	publicIPMu     sync.Mutex
	publicIPVal    string
	publicIPAt     time.Time
	publicIPFailAt time.Time
	publicIPWarn   bool
)

// getOutboundIP returns the node's public IP address, cached for publicIPTTL.
//
// Inside a Docker Swarm stack the UDP-dial trick returns the OVERLAY IP, which
// is why the lookup services come first. That also makes the trick a bad
// fallback: the heartbeat's IP is persisted by Core (services/discovery.go
// SetNodeAddress) and read back as the node's public address, so a transient
// lookup outage used to overwrite a correct public address with an unroutable
// overlay one - and, being persisted, it stayed wrong after the outage ended.
//
// So a failed refresh keeps the last known good answer instead. The trick is
// only used when there is nothing better, which is a first boot with no
// reachable lookup service.
func getOutboundIP() string {
	publicIPMu.Lock()
	if publicIPVal != "" && time.Since(publicIPAt) < publicIPTTL {
		defer publicIPMu.Unlock()
		return publicIPVal
	}
	last := publicIPVal
	backoff := time.Since(publicIPFailAt) < publicIPRetry
	publicIPMu.Unlock()

	ip := ""
	if !backoff {
		ip = publicIPLookup()
		if ip == "" {
			publicIPMu.Lock()
			publicIPFailAt = time.Now()
			publicIPMu.Unlock()
		}
	}
	if ip == "" && last != "" {
		publicIPMu.Lock()
		if !publicIPWarn {
			publicIPWarn = true
			log.Printf("discovery: public IP lookup failed, keeping the last known address %s", last)
		}
		publicIPMu.Unlock()
		return last
	}
	if ip == "" {
		// Nothing cached and no service reachable: the routing trick is the only
		// answer left. Inside Swarm it is the overlay address, which is wrong but
		// is at least not empty on a first boot.
		conn, err := net.Dial("udp", "8.8.8.8:80")
		if err != nil {
			return "127.0.0.1"
		}
		defer conn.Close()
		return conn.LocalAddr().(*net.UDPAddr).IP.String()
	}

	publicIPMu.Lock()
	publicIPVal, publicIPAt, publicIPWarn = ip, time.Now(), false
	publicIPMu.Unlock()
	return ip
}

// publicIPLookup is the seam the cache calls through, so a test can drive the
// refresh without reaching the network.
var publicIPLookup = lookupPublicIP

// lookupPublicIP asks the external services in turn; "" when none answered with
// a parseable address.
func lookupPublicIP() string {
	client := &http.Client{Timeout: 3 * time.Second}
	for _, url := range []string{
		"https://api4.ipify.org",
		"https://api.ipify.org",
		"https://checkip.amazonaws.com",
	} {
		resp, err := client.Get(url)
		if err != nil {
			continue
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			continue
		}
		ip := strings.TrimSpace(string(body))
		if net.ParseIP(ip) != nil {
			return ip
		}
	}
	return ""
}

var modeRefreshMu sync.Mutex

// loadModesFromRedis reads routing_mode, file_access_mode, port_mode and
// container_port from Redis. Called on startup and every 30s so the node
// reacts to admin setting changes without a restart.
func loadModesFromRedis(ctx context.Context, rdb *redis.Client) {
	// One round at a time: each is a read-modify-write, and the ticker's round
	// that read the old mode finished after a command's round that read the
	// new one, installing the old mode again.
	modeRefreshMu.Lock()
	defer modeRefreshMu.Unlock()
	// Read the current set, overwrite only what Redis actually carries, then
	// install the whole thing at once. Assigning the globals field by field would
	// let a reader see a half-applied round, and every one of them is read from
	// another goroutine.
	routing, fileAccess, port, cPort, io, pids := getModes()

	if v, err := rdb.Get(ctx, "dylaris:routing_mode").Result(); err == nil && v != "" {
		routing = v
	}
	if v, err := rdb.Get(ctx, "dylaris:file_access_mode").Result(); err == nil && v != "" {
		fileAccess = v
	}
	if v, err := rdb.Get(ctx, "dylaris:placement:port_mode").Result(); err == nil && (v == "sequential" || v == "random") {
		port = v
	}
	if v, err := rdb.Get(ctx, "dylaris:placement:container_port").Result(); err == nil && v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n < 65536 {
			cPort = n
		}
	}
	// Per-container pids cap (anti fork-bomb). Missing key / parse error / negative
	// leaves it at 0 = unlimited.
	if v, err := rdb.Get(ctx, "dylaris:placement:pids_limit").Result(); err == nil && v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
			pids = n
		}
	}
	// Per-container blkio weight (fair-share). 0 or out-of-range leaves it unset.
	if v, err := rdb.Get(ctx, "dylaris:placement:io_weight").Result(); err == nil && v != "" {
		if n, err := strconv.ParseUint(v, 10, 16); err == nil && (n == 0 || (n >= 10 && n <= 1000)) {
			io = uint16(n)
		}
	}
	// The external-node override is part of the same round, so it is applied
	// BEFORE the values are published rather than as a second write afterwards.
	routing, fileAccess = applyExternalOverride(routing, fileAccess, nodeExternal)
	setModes(routing, fileAccess, port, cPort, io, pids)
	// Per-node storage placement for NEW servers. Node-scoped, because the paths
	// differ per node: a global setting could not name them. Absent/unparseable
	// leaves the node on auto (most free space), which is the historical default.
	if globalStorageMgr != nil {
		mode, order := placementAuto, []string(nil)
		// Our own policy wins; without one we take the fleet default. A stored
		// plain "auto" with no order carries no information, so it falls through
		// rather than pinning this node to auto against the fleet setting.
		for _, key := range []string{
			fmt.Sprintf("dylaris:node:%s:storage_placement", nodeID),
			"dylaris:placement:storage_default",
		} {
			v, err := rdb.Get(ctx, key).Result()
			if err != nil && err != redis.Nil {
				// Unread is not unset: keep the policy we have rather than
				// placing new servers on auto until the next round.
				log.Printf("storage placement: keeping the current policy, %s unreadable: %v", key, err)
				return
			}
			if v == "" {
				continue
			}
			var cfg struct {
				Mode  string   `json:"mode"`
				Order []string `json:"order"`
			}
			if err := json.Unmarshal([]byte(v), &cfg); err != nil {
				log.Printf("storage placement: ignoring unparseable %s: %v", key, err)
				continue
			}
			if cfg.Mode == placementManual || len(cfg.Order) > 0 {
				mode, order = cfg.Mode, cfg.Order
				break
			}
		}
		globalStorageMgr.SetPlacement(mode, order)
	}
}

// saveNodeConfig persists the ServerConfig as .node_config.json in the server directory.
// The reconciler reads this file to recreate containers that were manually deleted.
func saveNodeConfig(serverDir string, config ServerConfig) {
	// Only create and update_resources carry the disk limit. The rest wrote
	// their 0 over it, and the saved one is what the boot recount falls back
	// to when Redis lost the cache - a graced server then kept its ceiling.
	config.Docker.DiskLimit = savedDiskLimitIn(serverDir)
	if config.Docker.DiskLimit == 0 && globalStorageMgr != nil {
		// A moved server arrives with no saved config and its limit only in
		// the cache. An unlimited server has no cached limit, so this cannot
		// put a cap back on one.
		config.Docker.DiskLimit = loadDiskLimit(context.Background(), globalStorageMgr.rdb, config.UUID)
	}
	saveNodeConfigWithDiskLimit(serverDir, config)
}

// finishStorageMove is what a storage move does once its storage key names the
// target: the container bound to the old path goes (ContainerRemove rather
// than PowerAction("delete"), which also releases the host port the server
// keeps), a source copy a killed move left is removed, and the tree is put
// under the target filesystem's quota. Every step is a no-op when already
// done. The limit is applied even when the container could not be removed.
func finishStorageMove(ctx context.Context, rdb *redis.Client, dm *DockerManager, quota *QuotaSet, storage *StorageManager, uuid string, limitMB int64) error {
	// A server still running on the old bind (started there before a start
	// knew better, see boundToMovedCopy) is stopped with a save first: the
	// remove is forced, and the copies are dropped only once it is down.
	if info, err := dm.cli.ContainerInspect(ctx, "mc_"+uuid); err == nil && info.State != nil && info.State.Running && info.HostConfig != nil {
		if hp := dm.resolveHostServerPath(uuid); hp != "" && dataBindStale(info.HostConfig.Binds, hp) {
			if err := gracefulStop(rdb, uuid, dm); err != nil {
				return fmt.Errorf("stop the server still running on the old path: %w", err)
			}
		}
	}
	rmErr := dm.removeStaleServerContainer(ctx, uuid)
	storage.dropStaleCopies(uuid)
	applyDiskLimit(ctx, rdb, quota, uuid, limitMB)
	return rmErr
}

// recordSavedDiskLimit puts limitMB into the server's saved config, if it has
// one, so the boot recount finds it when Redis lost the cache.
func recordSavedDiskLimit(serverDir string, limitMB int64) {
	data, err := readServerRootFile(serverDir, ".node_config.json")
	if err != nil {
		return
	}
	var saved ServerConfig
	if err := json.Unmarshal(data, &saved); err != nil {
		return
	}
	saved.Docker.DiskLimit = limitMB
	saveNodeConfigWithDiskLimit(serverDir, saved)
}

// saveNodeConfigWithDiskLimit is saveNodeConfig for the commands whose payload
// carries the disk limit, 0 (unlimited) included.
func saveNodeConfigWithDiskLimit(serverDir string, config ServerConfig) {
	if config.Docker.HostPort == 0 {
		// Core sends 0 for "the node picks one"; what it picked is what must be saved.
		config.Docker.HostPort = ledgerHostPort(config.UUID)
	}
	if config.Docker.ContainerPort == 0 {
		// Most payloads carry no container port; writing their 0 lost the admin-set one.
		config.Docker.ContainerPort = savedContainerPortIn(serverDir)
	}
	data, err := json.Marshal(config)
	if err != nil {
		log.Printf("saveNodeConfig: marshal error for %s: %v", config.UUID, err)
		return
	}
	if err := writeServerRootFile(serverDir, ".node_config.json", data); err != nil {
		log.Printf("saveNodeConfig: write error for %s: %v", config.UUID, err)
	}
}

// writeServerRootFile writes one of the node's own files into a server's
// directory. That directory is the tenant's /data, so the name may be a link
// planted by code running in the container: through os.Root the write cannot
// leave the server's directory, where a plain WriteFile followed the link.
func writeServerRootFile(serverDir, name string, data []byte) error {
	root, err := os.OpenRoot(serverDir)
	if err != nil {
		return err
	}
	defer root.Close()
	return writeFileIn(root, name, data, nodeOwnedFileMode)
}

// serverRootFileMax bounds readServerRootFile. Its files are a few KB; a root
// container can make one a sparse terabyte that costs no quota, and reading it
// whole OOM-killed the node at every boot.
const serverRootFileMax = 1 << 20

// readServerRootFile is the read side of writeServerRootFile. A root container
// (MC_RUN_AS=0 with a root image) can replace the file with a link, and the
// node reads as root: ../.node_secret would come back and be copied into the
// tenant-readable .dylaris.json. Only a regular file is read, through a Root.
func readServerRootFile(serverDir, name string) ([]byte, error) {
	root, err := os.OpenRoot(serverDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if info, err := root.Lstat(name); err != nil {
		return nil, err
	} else if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", name)
	}
	// Re-checked on the open file, which openRegularIn opens without blocking:
	// the name can be swapped between the two, for a pipe too.
	f, err := openRegularIn(root, name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, serverRootFileMax+1))
	if err == nil && len(b) > serverRootFileMax {
		return nil, fmt.Errorf("%s is larger than %d bytes", name, serverRootFileMax)
	}
	return b, err
}

// readActiveSubServer returns the server's .active_server, or "" when it is
// missing, unreadable or not one plain sub-server name.
func readActiveSubServer(serverDir string) string {
	b, err := readServerRootFile(serverDir, ".active_server")
	if err != nil {
		return ""
	}
	name := strings.TrimSpace(string(b))
	if !validActiveSubServer(name) {
		return ""
	}
	return name
}

// storageManager is set during init and used by heartbeat to publish storage info.
var globalStorageMgr *StorageManager

// globalQuotaSet mirrors globalStorageMgr so the heartbeat can report per-path
// quota enforceability without threading the set through every caller.
var globalQuotaSet *QuotaSet

// globalSharedStorage detects a storage path mounted into more than one node.
// Read by the heartbeat so the conflict reaches the panel, not just the node log.
var globalSharedStorage *sharedStorageDetector

func startDiscoveryLoop(ctx context.Context, rdb *redis.Client, id, tags, region string, mon *agent.Monitor, dm *DockerManager) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	sendHeartbeat(ctx, rdb, id, tags, region, mon, dm)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sendHeartbeat(ctx, rdb, id, tags, region, mon, dm)
		}
	}
}

func sendHeartbeat(ctx context.Context, rdb *redis.Client, id, tags, region string, mon *agent.Monitor, dm *DockerManager) {
	key := fmt.Sprintf("dylaris:discovery:%s", id)

	// IP-hiding: only expose public IP when at least one mode uses direct access
	ipHidden := getRoutingMode() == "gateway" && getFileAccessMode() == "beam"
	publicIP := ""
	if !ipHidden {
		publicIP = getOutboundIP()
	}

	ts := heartbeatClock(rdb, id).now(ctx).Unix()
	ips := map[string]interface{}{
		"public":  publicIP,
		"private": getPrivateIPs(),
	}
	// Beside the flat list rather than in it: an older Core and the migration
	// LAN probe read "private" as a list of strings.
	if kinds := privateIPKinds(dm); kinds != nil {
		ips["kinds"] = kinds
	}
	data := map[string]interface{}{
		"id": id, "name": id, "ip": publicIP,
		"tags": tags, "region": region, "timestamp": ts,
		"ips": ips,
		// The MACHINE this node runs on, as Swarm names it (NODE_HOSTNAME,
		// falling back to the kernel outside Swarm - see machineHostname).
		//
		// It is here so something else on the same machine can be tied to this
		// node without being told which node it is. The Link is the case that
		// needs it: a mode:global service gets no per-replica configuration -
		// Swarm exposes only .Node.Hostname and .Node.ID in an env template, and
		// neither is the server-assigned uuid everything is keyed by - so the
		// hostname is the only value both sides can arrive at independently.
		//
		// The Hub joins on it to publish beam:node:<uuid>, the mapping the beam
		// relay resolves a ticket through. Core reads this heartbeat and ignores
		// the field; nothing depends on it being stored.
	}
	// Only a node holding CLUSTER_SECRET is a platform machine with a
	// self-enrolled Link to join. A BYON owner picks NODE_HOSTNAME freely, and a
	// name that matches a platform machine would move that machine's Link
	// mapping onto the BYON node. That alone is not the security boundary (a
	// tenant can patch their node); host_proof is: the Hub believes the hostname
	// only with an HMAC under CLUSTER_SECRET, which a BYON node never holds.
	if clusterSecret != "" {
		host := machineHostname()
		data["hostname"] = host
		data["host_proof"] = aclHostProof(clusterSecret, id, host)
	}
	// Auth: the node stamps a per-node HMAC signature instead of shipping the raw
	// CLUSTER_SECRET over Redis. The secret is guaranteed non-nil after the
	// startup bootstrap (main fatals otherwise); read through the guarded
	// accessor since the ACL watchdog / gRPC mesh can rotate it concurrently.
	data["sig"] = aclHeartbeatSig(getNodeSecret(), id, ts)

	// Include live CPU/RAM in heartbeat
	if mon != nil {
		if snap, err := mon.Snapshot(); err == nil {
			data["cpuUsage"] = snap.CPUPercent
			data["ramFree"] = int64(snap.RAMTotal) - int64(snap.RAMUsed)
			data["ramTotal"] = snap.RAMTotal
			data["totalCpu"] = float64(runtime.NumCPU())
		}
	}

	// Include link container count. A failed Docker list is left out entirely
	// rather than reported as 0: an absent field is "unknown" end to end (Core
	// keeps a nil pointer, the panel shows no warning), while a false 0 reads
	// as "no Link is running" on a node that may well have one.
	if dm != nil {
		if count, ok := dm.CountLinkContainers(); ok {
			data["linkCount"] = count
		}
	}

	// Include storage info in heartbeat, enriched with whether each path can
	// actually enforce a disk limit (see StorageInfo.QuotaEnforceable).
	if globalStorageMgr != nil {
		infos := globalStorageMgr.GetStorageInfo()
		enforceable := globalQuotaSet.AvailabilityByPath()
		for i := range infos {
			infos[i].QuotaEnforceable = enforceable[infos[i].Path]
		}
		data["storage"] = infos
		// Only when some are: an old node sends no key, and Core reads an
		// absent one as "every path listed", as before.
		if unavailable := globalStorageMgr.UnavailablePaths(infos); len(unavailable) > 0 {
			data["storageUnavailable"] = unavailable
		}
		// Only when some are: an older Core ignores the key. A server listed
		// here resolves to no directory until an operator removes its stale copy.
		if amb := globalStorageMgr.StorageAmbiguities(); len(amb) > 0 {
			data["storageAmbiguous"] = amb
		}
		// Core follows this when it names another sub-server and has no
		// command in flight for the server (status watcher); an older Core
		// ignores the key.
		if active := activeSubServersBounded(globalStorageMgr, infos); len(active) > 0 {
			data["activeSubServers"] = active
		}
	}

	// A storage path shared with another node. Reported every beat rather than
	// once, because the condition persists until an operator changes the mounts
	// and the panel must keep showing it.
	if conflicts := globalSharedStorage.Conflicts(); len(conflicts) > 0 {
		data["sharedStorage"] = conflicts
	}

	// The effective MC host-port range, so an admin can read it in the panel
	// instead of off the stack file - these are the ports the host firewall has
	// to open. The notice is only set when the node fell back to the default.
	data["portRange"] = fmt.Sprintf("%d-%d", portRangeStart, portRangeEnd)
	if portRangeNotice != "" {
		data["portRangeNotice"] = portRangeNotice
	}
	// Per-server ingress policy, so an operator can read the state where the
	// question is asked: fail-open is only acceptable while the failing is
	// visible, and a node's log is not where anyone looks for it.
	//
	// Omitted entirely when there is no DockerManager, because then nothing has
	// been measured - and absent is the one answer the panel renders as nothing
	// at all, which is what an unmeasured node deserves.
	if dm != nil {
		enforced := dm.netPolicyImage != "" && dm.netPolicySeparates.Load()
		applied, failures, lastReason, unpublished := dm.netPolicy.snapshot()
		data["netPolicy"] = enforced
		data["netPolicyServers"] = applied
		n := netPolicyNotice(enforced, nodeExternal && dm.netPolicyImage != "", applied, failures, lastReason, unpublished)
		if p := dm.hostRules.Problem(); p != "" && dm.netPolicyImage != "" {
			n = strings.TrimSpace(n + " The host-level block of the cloud metadata address is not in place: " + p)
		}
		if n != "" {
			data["netPolicyNotice"] = n
		}
	}
	// Only when true: an older Core ignores it, and absent reads as "fine".
	if daemonNoMemoryLimit.Load() {
		data["noMemoryLimit"] = true
	}
	// Which release this IMAGE was built from. Core cannot see it any other way,
	// and without it the panel assumes the node moved whenever Core did - so an
	// operator who updates Core and leaves the nodes alone is told the node's
	// changes are installed. Omitted entirely when unstamped, so an unstamped
	// node reads as "unknown" rather than as older than every release.
	if v := nodeReleaseVersion(); !v.IsZero() {
		data["releaseVersion"] = v.String()
	}
	// Core lets a warp key be rolled to "redeploy warp and the node only" just
	// while this is true: the version alone does not say the updater runs.
	if linkKeySwapReady.Load() {
		data["linkKeySwap"] = true
	}
	// Core restores a selective backup only to a node that says this: an
	// older one would swap the partial archive in for the whole target.
	data["restoreOverlay"] = true
	// Where the operator would otherwise type the server network and the
	// beam address in by hand. Not covered by sig (id and timestamp only).
	netName, beamTarget := serverNetworkFacts(dm)
	addServerNetworkFacts(data, netName, beamTarget)
	jsonData, _ := json.Marshal(data)
	if err := rdb.Set(ctx, key, jsonData, 15*time.Second).Err(); err != nil {
		log.Printf("Heartbeat warning: %v", err)
	}

	// Publish host CPU topology (scanned once at startup) so Core + panel can show
	// cores and P/E for the pinning UI. Re-published each beat to keep it alive;
	// a hardware change is picked up on the next node restart.
	if topo := getCPUTopology(); topo != nil {
		if b, err := json.Marshal(topo); err == nil {
			rdb.Set(ctx, fmt.Sprintf("dylaris:node:%s:cpu", id), b, 60*time.Second)
		}
	}
}

// activeSubServersOf maps each server on a readable storage path to its
// .active_server; a server without a readable plain name is left out.
func activeSubServersOf(sm *StorageManager, infos []StorageInfo) map[string]string {
	if sm == nil {
		return nil
	}
	out := map[string]string{}
	for _, info := range infos {
		if info.unreadable {
			continue
		}
		for _, uuid := range info.ServerUUIDs {
			if _, seen := out[uuid]; seen {
				continue
			}
			if dir := sm.GetServerDir(uuid); dir != "" {
				if name := readActiveSubServer(dir); name != "" {
					out[uuid] = name
				}
			}
		}
	}
	return out
}

// activeSubServersBusy is set while a scan runs: a hung mount blocks the file
// reads for good, and the heartbeat must not wait on them (R28-08) nor start
// a second scan behind a stuck one.
var activeSubServersBusy atomic.Bool

// activeSubServersBounded is activeSubServersOf within a second, or nil.
func activeSubServersBounded(sm *StorageManager, infos []StorageInfo) map[string]string {
	if !activeSubServersBusy.CompareAndSwap(false, true) {
		return nil
	}
	done := make(chan map[string]string, 1)
	go func() {
		defer activeSubServersBusy.Store(false)
		done <- activeSubServersOf(sm, infos)
	}()
	select {
	case m := <-done:
		return m
	case <-time.After(time.Second):
		return nil
	}
}

// privateIPv4s walks the host's interfaces and returns every non-loopback
// IPv4 address in an RFC1918 range (10/8, 172.16/12, 192.168/16). Single
// source of truth for private-IP enumeration shared by getPrivateIPs (the
// heartbeat) and getNodeIPs (grpc_mesh auth).
func privateIPv4s() []string {
	var ips []string
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ips
	}
	for _, addr := range addrs {
		ipNet, ok := addr.(*net.IPNet)
		if !ok {
			continue
		}
		if isRFC1918(ipNet.IP) {
			ips = append(ips, ipNet.IP.To4().String())
		}
	}
	return ips
}

// isRFC1918 reports whether ip is a non-loopback IPv4 address in 10/8,
// 172.16/12 or 192.168/16 - the exact rule privateIPv4s publishes by.
//
// It is a named predicate rather than an inline condition because the list it
// produces travels: the heartbeat writes it, Core stores it verbatim
// (services/discovery.go SetNodeIPs) and hands it to a PEER node, which then
// sends an authenticated probe to every entry. The producing side had the rule
// and the consuming side had none, so whatever a node put in its own discovery
// key is where another node's request went. Same rule, both ends.
func isRFC1918(ip net.IP) bool {
	if ip == nil || ip.IsLoopback() {
		return false
	}
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	return v4[0] == 10 ||
		(v4[0] == 172 && v4[1] >= 16 && v4[1] <= 31) ||
		(v4[0] == 192 && v4[1] == 168)
}

func getPrivateIPs() []string {
	return privateIPv4s()
}

// scanSubServers lists the immediate sub-directories of serverDir (skipping
// dotfiles / non-directories) and returns a SubServerMetadata slice with
// Name and Type populated for each. MinecraftVersion / Build / ExtraJvmFlags
// are left empty here; the assign flow has its own fallback for those.
func scanSubServers(serverDir string) []SubServerMetadata {
	entries, err := os.ReadDir(serverDir)
	if err != nil {
		return nil
	}
	var subs []SubServerMetadata
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		subDir := filepath.Join(serverDir, e.Name())
		subs = append(subs, SubServerMetadata{
			Name: e.Name(),
			Type: subServerType(subDir),
		})
	}
	return subs
}

// refreshServerMetadata rewrites <serverDir>/.dylaris.json from current
// state. Best-effort: a failure is logged and never aborts the caller.
func refreshServerMetadata(serverDir, uuid, name, image string, ramMB int, cpu float64, active string) {
	subs := scanSubServers(serverDir)
	err := writeServerMetadata(serverDir, ServerMetadata{
		ServerUUID: uuid, Name: name, MemoryMB: ramMB, CPULimit: cpu,
		GameImage: image, ActiveSubServer: active, SubServers: subs,
	})
	if err != nil {
		log.Printf("metadata: write %s failed: %v", uuid, err)
	}
}

func listenForCommands(ctx context.Context, rdb *redis.Client, dm *DockerManager, id string, quota *QuotaSet, storage *StorageManager) {
	stream := fmt.Sprintf("dylaris:node:%s:cmds", id)
	log.Printf("Listening for core commands on stream: %s", stream)

	consumer := queue.NewConsumer(rdb, stream, "node", id)
	// Independent per-server commands may run in parallel; the durable queue
	// ACKs each only after its handler returns, so a crash redelivers in-flight
	// work on restart instead of losing it (the old RPUSH/BLPOP list lost it).
	consumer.Concurrency = 8
	// Stop and kill have workers of their own: once eight backups, installs
	// or restores held every slot, a kill waited behind them for hours.
	consumer.Express = isExpressCommand
	consumer.ExpressConcurrency = 4
	// And kill has workers of its own again: stops blocked on their server's
	// power lock, or inside a 30s graceful stop, could fill all four.
	consumer.Instant = isKillCommand

	handler := func(ctx context.Context, payloadBytes []byte) error {
		var cmd NodeCommand
		if err := json.Unmarshal(payloadBytes, &cmd); err != nil {
			log.Printf("Invalid command payload, dropping: %v", err)
			return nil // ack + drop malformed (same as the old loop's skip)
		}
		ctx, redeliver := withRedelivery(ctx)
		runCommand(ctx, cmd, func(ctx context.Context, cmd NodeCommand) {
			processCommand(ctx, cmd, string(payloadBytes), rdb, dm, id, quota, storage)
		})
		return *redeliver
	}
	runCommandConsumer(ctx, func(ctx context.Context) error { return consumer.Run(ctx, handler) })
}

type redeliveryKey struct{}

// withRedelivery gives processCommand a way to leave its command pending: the
// error askRedelivery records is returned to the consumer, which then delivers
// the command again instead of acking it. Only for a command that ran
// synchronously in the worker (not a sub-server delete, see runCommand).
func withRedelivery(ctx context.Context) (context.Context, *error) {
	var err error
	return context.WithValue(ctx, redeliveryKey{}, &err), &err
}

func askRedelivery(ctx context.Context, err error) {
	if p, ok := ctx.Value(redeliveryKey{}).(*error); ok {
		*p = err
	}
}

// runCommand runs a command in the consumer worker that pulled it, except a
// sub-server delete: that one waits for a backup, an install and a power action
// of its server, up to hours, and eight of them during one backup held every
// worker, so every other server of the node waited too. It runs beside the
// pool instead, one per server and sub-server, and the worker acks at once.
//
// ponytail: acked before it runs, so a node restart while it waits loses the
// delete (as the bounded wait giving up already did); persist it if that bites.
func runCommand(ctx context.Context, cmd NodeCommand, process func(context.Context, NodeCommand)) {
	if cmd.Action != "delete_sub_server" {
		process(ctx, cmd)
		return
	}
	key := "delete_sub_server:" + cmd.Config.UUID + "/" + cmd.Config.ActiveSubServer
	if !commandsInFlight.enter(key) {
		log.Printf("delete_sub_server %s/%s: the same delete is already waiting on this node, dropping the duplicate", cmd.Config.UUID, cmd.Config.ActiveSubServer)
		return
	}
	go func() {
		defer commandsInFlight.leave(key)
		// The consumer's recover does not reach this goroutine.
		defer func() {
			if r := recover(); r != nil {
				log.Printf("delete_sub_server %s/%s panicked: %v\n%s", cmd.Config.UUID, cmd.Config.ActiveSubServer, r, debug.Stack())
			}
		}()
		process(ctx, cmd)
	}()
}

// consumerRestartWait is the pause before the consumer is started again;
// a variable so a test need not sit through the real schedule.
var consumerRestartWait = func(bo *retry.Backoff) time.Duration { return bo.Next() }

// runCommandConsumer keeps the command consumer running until ctx ends. Run
// returns when it cannot set up its group - Redis unreachable for a moment
// while the node boots - and this used to end the listener for good: the node
// kept heartbeating and looked healthy, and never ran another start, stop,
// backup or delete until it was restarted.
func runCommandConsumer(ctx context.Context, run func(context.Context) error) {
	var bo retry.Backoff
	for {
		started := time.Now()
		err := run(ctx)
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) > time.Minute {
			bo.Reset() // it ran; this is a new outage, not the same one
		}
		wait := consumerRestartWait(&bo)
		log.Printf("listenForCommands: consumer stopped (%v), starting it again in %s", err, wait)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// processCommand runs one node command. It is invoked by the durable-queue
// consumer; returning normally lets the queue ACK the message. Handler errors
// are logged (preserving the previous behaviour) rather than surfaced, since
// redelivery is driven by crash-before-return, not per-command logical failure.
// commandIdentifierProblem reports why a queued command's identifiers are unfit
// to be used as directory names, or "" when they are fine. An empty sub-server
// name is legal: setup and reinstall default it to "server" themselves, and
// filepath.Join skips an empty element.
func commandIdentifierProblem(uuid, subServer string) string {
	if !validate.IsServerUUID(uuid) {
		return fmt.Sprintf("server id %q is not a valid identifier", uuid)
	}
	if subServer != "" && !validate.IsSubServerName(subServer) {
		return fmt.Sprintf("sub-server name %q is not a plain directory name", subServer)
	}
	return ""
}

// commandIdentifiers returns the server UUID and sub-server name a queued
// command actually operates on, whichever shape Core sent it in.
//
// Core has two dispatch shapes and they carry the identifiers in different
// places. SendCommand wraps them in "config" (nineteen actions); SendRawCommand
// puts them at the top level as "serverUuid"/"subServer" (backup_run,
// backup_restore). Reading Config alone sees an empty UUID for the flat ones -
// which the guard below then refuses, silently dropping every backup and every
// restore, ACKed and never redelivered.
func commandIdentifiers(cmd NodeCommand) (uuid, subServer string) {
	if cmd.Config.UUID != "" {
		return cmd.Config.UUID, cmd.Config.ActiveSubServer
	}
	return cmd.ServerUUID, cmd.SubServer
}

// commandRefusal checks every identifier pair a branch may read. backup_run and
// backup_restore read the top-level pair even when a Config is present, so a
// payload with a valid config.uuid and a serverUuid of "." passed a check of
// the Config pair alone and restored over the whole storage root.
func commandRefusal(cmd NodeCommand) string {
	uuid, subServer := commandIdentifiers(cmd)
	if problem := commandIdentifierProblem(uuid, subServer); problem != "" {
		return problem
	}
	if cmd.ServerUUID != "" || cmd.SubServer != "" {
		return commandIdentifierProblem(cmd.ServerUUID, cmd.SubServer)
	}
	return ""
}

// storageWriterActions write into the server directory they resolved once, for
// as long as they run. A storage move that started meanwhile copied the tree
// without what they wrote after and deleted the source under them, and a
// restore or install reported done on a path that no longer existed.
// backup_run takes its hold inside RunBackup, which releases it once spooled,
// and setup once its slot is there (awaitServerSlot).
var storageWriterActions = map[string]bool{
	"create": true, "reconfigure": true, "switch_server": true,
	"update_resources": true, "delete": true, "delete_sub_server": true, "reinstall": true,
	"backup_restore": true, "install_mod": true, "remove_mod": true,
	"update_server_version": true, "copy_sub_server": true,
}

// holdCommandWriter holds a storage move of the command's server off until the
// returned func runs (StorageManager.holdWriter). Taken before the command
// resolves the server's path.
func holdCommandWriter(storage *StorageManager, cmd NodeCommand) func() {
	if !storageWriterActions[cmd.Action] {
		return func() {}
	}
	uuid, _ := commandIdentifiers(cmd)
	return storage.holdWriter(uuid)
}

func processCommand(ctx context.Context, cmd NodeCommand, payload string, rdb *redis.Client, dm *DockerManager, id string, quota *QuotaSet, storage *StorageManager) {
	log.Printf("Pulled command from queue: '%s'", cmd.Action)

	// Whether a container gets a published host port depends on the routing
	// mode, and Core queues the redeploy IMMEDIATELY after publishing a mode
	// switch to Redis — far sooner than the 30s refresh ticker. Acting on the
	// previous mode leaves servers either unreachable (host binding skipped
	// after a switch back to ip_port) or still exposing the node IP the
	// gateway exists to hide. Re-read here so a command always sees the mode
	// Core published before queueing it; the modes stay node-derived, so
	// applyExternalOverride still forces BYON nodes to gateway.
	loadModesFromRedis(ctx, rdb)

	if powerActions[cmd.Action] && cmd.IssuedAt != 0 && cmd.Config.UUID != "" {
		desired, derr := rdb.Get(ctx, desiredStateKey(cmd.Config.UUID)).Result()
		if stalePowerAction(cmd.Action, cmd.IssuedAt, heartbeatClock(rdb, id).now(ctx), desired, derr) {
			log.Printf("%s for %s dropped: queued %s ago and the server should now be %q", cmd.Action, cmd.Config.UUID,
				heartbeatClock(rdb, id).now(ctx).Sub(time.Unix(cmd.IssuedAt, 0)).Round(time.Second), desired)
			return
		}
	}

	if cmd.Action == "stop" || cmd.Action == "kill" {
		noteStop(cmd.Config.UUID, cmd.IssuedAt, cmd.IssuedAtMs)
	} else if overtakenByStop(cmd.Action, cmd.Config.UUID, cmd.IssuedAt, cmd.IssuedAtMs) {
		log.Printf("%s for %s dropped: a stop queued after it has already run", cmd.Action, cmd.Config.UUID)
		return
	}

	if serialisedActions[cmd.Action] && cmd.Config.UUID != "" {
		release, ok := lockServerPower(cmd.Config.UUID, cmd.Action, &cmd.Config)
		if !ok {
			log.Printf("%s for %s dropped: replaced by a newer action of its kind", cmd.Action, cmd.Config.UUID)
			return
		}
		defer release()
		// Again after the wait: a stop that began while this waited for the
		// lock is newer than it, and checked before the wait it did not exist.
		if overtakenByStop(cmd.Action, cmd.Config.UUID, cmd.IssuedAt, cmd.IssuedAtMs) {
			log.Printf("%s for %s dropped: a stop queued after it ran while it waited", cmd.Action, cmd.Config.UUID)
			return
		}
		// And once more right before ContainerStart, wherever this action
		// brings the container up: a kill does not wait for the lock.
		if cmd.Action != "stop" {
			defer startGuard(cmd.Config.UUID, func() bool {
				if !stopNotedAfter(cmd.Config.UUID, cmd.IssuedAt, cmd.IssuedAtMs) {
					return false
				}
				log.Printf("%s for %s leaves the container stopped: a stop or kill queued after it came in while it ran", cmd.Action, cmd.Config.UUID)
				rdb.Set(ctx, fmt.Sprintf("dylaris:server:%s:status", cmd.Config.UUID), "stopped", 30*time.Second)
				return true
			})()
		}
	}

	// Apply node-level default cpuset if not set by core
	if cmd.Config.Docker.CpusetCpus == "" && defaultCpusetCpus != "" {
		cmd.Config.Docker.CpusetCpus = defaultCpusetCpus
	}

	// Every action below is per-server, and both of these fields become a
	// DIRECTORY NAME: storage.GetServerDir joins the UUID onto a storage path,
	// and four branches (setup, switch_server, delete_sub_server, reinstall)
	// join the sub-server name onto that. filepath.Join CLEANS rather than
	// confines, so a ".." in either walks out of the server root - and
	// delete_sub_server ends in os.RemoveAll, reinstall in CleanServerJars.
	// backup_run and backup_restore join them too (backup_worker.go:103,
	// backup_restore.go:66) and carry no check of their own, so they need this
	// one - via commandIdentifiers, since their payload has no Config.
	//
	// Core validates both on every dispatch path today, so this is the second
	// lock rather than the only one. It belongs here anyway: install_mod.go
	// already re-checks the same fields for the same reason ("a stale queued
	// payload is technically a stale trust boundary"), and the shared rules say
	// so themselves - validate.SubServerName's comment is "it names a directory
	// on the node, so it must never carry path metacharacters". Two commands
	// took a guard the node had already written and the other nineteen did not.
	//
	// Placed here rather than at the top of the function: the mode refresh above
	// is node-level and must happen on every pulled command, malformed ones
	// included. Placed here rather than in the branches: one check covers every
	// action, including the ones added after this comment.
	// An older Core could still have a link_update queued when it was upgraded.
	// Nothing queues one any more and nothing handles one, and it carries no
	// server uuid - so without this it falls into the identifier check below and
	// is refused as malformed, which reads like a bug rather than like a command
	// from before the Link left the node.
	if cmd.Action == "link_update" {
		log.Printf("link_update: ignored, this node does not manage a Link any more")
		return
	}

	if problem := commandRefusal(cmd); problem != "" {
		log.Printf("%s: refusing this command, %s", cmd.Action, problem)
		return
	}
	defer holdCommandWriter(storage, cmd)()

	switch cmd.Action {

	case "create":
		// Step 1: create a stopped container slot with no software installed.
		log.Printf("Creating server slot for %s (pending setup)...", cmd.Config.UUID)
		// What a waiting setup follows (awaitServerSlot); a duplicate beside
		// this one leaves the mark to it.
		if commandsInFlight.enter(createKey(cmd.Config.UUID)) {
			defer commandsInFlight.leave(createKey(cmd.Config.UUID))
		}
		defer lockServerInstall(cmd.Config.UUID)()
		// A create and a delete queued together (node offline, restarting) run
		// in parallel, and the delete usually finishes first.
		if serverDeleted(cmd.Config.UUID) {
			if !clearTombstoneForCreate(cmd.Config.UUID, cmd.IssuedAt, cmd.IssuedAtMs) {
				log.Printf("create %s: the server was already deleted on this node, not creating it", cmd.Config.UUID)
				return
			}
			log.Printf("create %s: a server deleted here is created again under its UUID, tombstone cleared", cmd.Config.UUID)
		}

		// A create redelivered after a node restart, or one whose setup took
		// the lock first, would replace the installed server with an empty
		// slot and move its storage key to an empty path. Setup writes
		// .active_server, so its presence means the slot is long done.
		// A new server resolves to the default path, so "" is a server whose
		// storage cannot be resolved (its key names an unmounted disk, or
		// copies are ambiguous). Picking a path then re-keyed it to an empty
		// slot (R35-13). A key Redis did not answer is no such answer: the
		// create is delivered again rather than dropped (R36-09).
		dir, err := storage.ServerDirForCreate(cmd.Config.UUID)
		if err != nil {
			log.Printf("create %s: the storage key cannot be read, nothing was changed; the create will be delivered again: %v", cmd.Config.UUID, err)
			askRedelivery(ctx, fmt.Errorf("create %s: read the storage key: %w", cmd.Config.UUID, err))
			return
		}
		if dir == "" {
			log.Printf("create %s: refusing, the server's storage on this node cannot be resolved (see the storage log above); nothing was changed", cmd.Config.UUID)
			return
		}
		if _, err := readServerRootFile(dir, ".active_server"); err == nil {
			log.Printf("create %s: the server is already set up on this node, leaving it as it is", cmd.Config.UUID)
			// A setup that beat this create ran with no disk limit, which only
			// the create carries (R55-01). Unlimited is no record at all, so a
			// limit is put on only while none is known.
			if limitMB := cmd.Config.Docker.DiskLimit; quota != nil && limitMB > 0 && knownDiskLimitMB(ctx, rdb, quota, cmd.Config.UUID) == 0 {
				log.Printf("create %s: no disk limit is recorded for it, applying the create's %d MB", cmd.Config.UUID, limitMB)
				applyDiskLimit(ctx, rdb, quota, cmd.Config.UUID, limitMB)
				recordSavedDiskLimit(dir, limitMB)
			}
			return
		}

		// Assign storage path: the one the create asked for, else balanced by
		// free space. A path this node does not have (removed since the panel
		// listed it) falls back to the node's own choice rather than leaving a
		// server row with no directory.
		// A slot an earlier delivery of this create made is kept: picking again
		// could choose a second path and leave two copies no marker tells
		// apart once the key is lost (R36-10). One a write made ahead of the
		// create (a template push, an upload) holds files but no node file
		// yet, and is moved, whole, to the path the create would have chosen
		// (R55-01). An empty one is the earlier delivery's and stays.
		var storagePath string
		if st, serr := os.Stat(dir); serr == nil && st.IsDir() {
			storagePath = filepath.Dir(dir)
			if entries, rerr := os.ReadDir(dir); rerr == nil && len(entries) > 0 && !slotSetUp(dir) {
				// The create's own writer hold (holdCommandWriter) is the 1.
				if storagePath, err = storage.placeEarlySlot(cmd.Config.UUID, storagePath, cmd.Config.StoragePath, 1); err != nil {
					log.Printf("create %s: moving the slot a write made to its storage path left the storage key unsure; the create will be delivered again: %v", cmd.Config.UUID, err)
					askRedelivery(ctx, fmt.Errorf("create %s: place the slot: %w", cmd.Config.UUID, err))
					return
				}
			}
		} else {
			storagePath, err = storage.SelectStoragePath(cmd.Config.UUID, cmd.Config.StoragePath)
		}
		if err != nil && cmd.Config.StoragePath != "" {
			log.Printf("create %s: storage path %q: %v; choosing one instead", cmd.Config.UUID, cmd.Config.StoragePath, err)
			storagePath, err = storage.SelectStoragePath(cmd.Config.UUID, "")
		}
		if err != nil {
			log.Printf("Failed to select storage path for %s: %v", cmd.Config.UUID, err)
			return
		}
		serverPath := filepath.Join(storagePath, cmd.Config.UUID)
		if err := os.MkdirAll(serverPath, 0755); err != nil {
			log.Printf("Failed to create directory for %s: %v", cmd.Config.UUID, err)
			return
		}

		if quota != nil {
			assignNewServerQuota(ctx, rdb, quota, cmd.Config.UUID, cmd.Config.Docker.DiskLimit)
		}

		if err := dm.CreateServerPodStopped(cmd.Config); err != nil {
			log.Printf("Failed to create server pod %s: %v", cmd.Config.UUID, err)
			dropLimitsIfDeleted(ctx, rdb, quota, cmd.Config.UUID)
			// Saved anyway: it is what tells a waiting setup (awaitServerSlot)
			// that placement and the quota are done, and setup makes the
			// container itself.
			if !serverDeleted(cmd.Config.UUID) {
				saveNodeConfigWithDiskLimit(serverPath, cmd.Config)
			}
		} else {
			log.Printf("Server slot %s created (pending setup)", cmd.Config.UUID)
			saveNodeConfigWithDiskLimit(serverPath, cmd.Config)
			refreshServerMetadata(serverPath, cmd.Config.UUID, "", cmd.Config.Docker.Image, cmd.Config.Docker.RAM, cmd.Config.Docker.CPULimit, "")
		}

	case "setup":
		// Step 2: install software into a named sub-server directory, then start.
		if !commandsInFlight.enter("setup:" + cmd.Config.UUID) {
			log.Printf("setup: a setup of %s is already running on this node, ignoring the duplicate", cmd.Config.UUID)
			return
		}
		defer commandsInFlight.leave("setup:" + cmd.Config.UUID)
		subName := cmd.Config.ActiveSubServer
		if subName == "" {
			subName = "server"
		}
		// The same guards as reinstall, in the same order before the install
		// lock: setup wipes and installs into the tree a version move stashes
		// and a backup archives. Nothing has changed yet, but Core already
		// wrote "installing" (see reportRefusedStatus).
		if !commandsInFlight.enter(softwareKey(cmd.Config.UUID)) {
			log.Printf("Setup of %s/%s refused: a version move of this server is running on this node", cmd.Config.UUID, subName)
			reportRefusedStatus(ctx, rdb, dm, cmd.Config.UUID, setupIdleStatus(storage.GetServerDir(cmd.Config.UUID)))
			reportSetupUndone(ctx, rdb, cmd.Config.UUID, subName, errors.New("a version move of this server was still running"))
			return
		}
		defer commandsInFlight.leave(softwareKey(cmd.Config.UUID))
		// From here no other command holds the stash, so one on disk is what a
		// dead attempt left: the old files are in it, not in place, until the
		// recovery below runs, and a refusal before it must not say restored.
		reportSetupRefused := func(cause error) {
			reportRefusedStatus(ctx, rdb, dm, cmd.Config.UUID, setupIdleStatus(storage.GetServerDir(cmd.Config.UUID)))
			publishSetupFailure(ctx, rdb, cmd.Config.UUID, subName, cause, !stashStranded(storage.GetServerDir(cmd.Config.UUID), subName))
		}
		leaveTree, treeBusy := enterTreeChangeOfServer(cmd.Config.UUID)
		if treeBusy != "" {
			log.Printf("Setup of %s/%s refused: %s", cmd.Config.UUID, subName, treeBusy)
			reportSetupRefused(errors.New(treeBusy))
			return
		}
		defer leaveTree()
		if !awaitServerSlot(storage, cmd.Config.UUID) {
			log.Printf("Setup of %s/%s refused: the create of the server has not run on this node", cmd.Config.UUID, subName)
			reportSetupRefused(errors.New("the server has not been created on this node yet; try again in a moment"))
			return
		}
		// Not with the other writers before the switch: one held through the
		// wait above made the create's move of a slot a write made see a
		// second writer, and the move was refused (R56-01). Still before the
		// path below is resolved, so a move that fenced meanwhile is waited for.
		defer storage.holdWriter(cmd.Config.UUID)()
		defer lockServerInstall(cmd.Config.UUID)()
		// A restart in its graceful stop recreated and started the old
		// container beside the install; see waitServerPower for the order.
		releasePower, powerOK := waitServerPower(ctx, cmd.Config.UUID)
		if !powerOK {
			log.Printf("Setup of %s/%s refused: the node is shutting down", cmd.Config.UUID, subName)
			reportSetupRefused(errors.New("the node is shutting down"))
			return
		}
		defer releasePower()
		log.Printf("Setting up server %s (sub-server: %s)...", cmd.Config.UUID, subName)

		// Set install-start timestamp for cooldown tracking
		rdb.Set(ctx, fmt.Sprintf("dylaris:server:%s:install-start", cmd.Config.UUID), "1", 30*time.Second)

		// Same interlock as the reinstall path: InstallServer can run for
		// minutes (Forge/NeoForge spin up an installer container) and
		// RecreateWithCommand below stop+remove+creates, so without this the
		// reconciler can start a half-installed server or recreate one it
		// thinks was deleted by hand, straight into the installer's directory.
		releaseSetupBusy := holdBusyStatus(rdb, cmd.Config.UUID, "installing", busyStatusTTL)
		defer releaseSetupBusy("")
		// An install ends by starting the server, so it is a deliberate retry and
		// clears the give-up marker like start/restart do. Without this the marker
		// outlives the install and Core keeps forcing the freshly installed server
		// back to offline/stopped.
		clearRunBlockers(ctx, rdb, cmd.Config.UUID)

		serverPath := storage.GetServerDir(cmd.Config.UUID)
		if serverPath == "" {
			log.Printf("Setup of %s/%s refused: no storage path resolved, it is not mounted on this node", cmd.Config.UUID, subName)
			// Nothing was stopped yet: a container running from its bind is
			// still online.
			idle := setupIdleStatus("")
			if dm != nil {
				idle = statusAfterFailedStop(dm, cmd.Config.UUID)
			}
			releaseSetupBusy(idle)
			reportSetupUndone(ctx, rdb, cmd.Config.UUID, subName, errors.New("the server's storage path is not mounted on this node"))
			return
		}

		// Forge / NeoForge installers need to run inside a Java
		// container; copy the Java image + container UUID from
		// the setup config so the installer has everything it
		// needs without an extra round-trip.
		installerCfg := cmd.Installer
		installerCfg.JavaImage = cmd.Config.Docker.Image
		installerCfg.ServerUUID = cmd.Config.UUID
		// The port a BungeeCord/Waterfall proxy is told to listen on: the one
		// Core sent, else the server's saved one, else the node default (see
		// writeBungeeListener).
		installerCfg.ContainerPort = cmd.Config.Docker.ContainerPort
		if installerCfg.ContainerPort == 0 && dm != nil {
			installerCfg.ContainerPort = dm.savedContainerPort(cmd.Config.UUID)
		}

		// Real player IP is on for this server (proxy_protocol_default.go):
		// Core hears back exactly once, no on every early return.
		reportProxy := proxyProtocolReporter(ctx, rdb, installerCfg, cmd.Config.UUID, subName)
		defer reportProxy(false)

		// The server is stopped BEFORE the install, not only when it is
		// recreated at the end. Its container mounts the whole server
		// directory, and the code in it - the tenant's plugins - could swap a
		// directory for a link while the installer was writing, downloading
		// and unpacking into it as root. A setup ends by recreating and
		// starting the server anyway; this moves the stop to the start.
		if dm != nil {
			if err := gracefulStop(rdb, cmd.Config.UUID, dm); err != nil {
				log.Printf("Setup of %s/%s refused: the server could not be stopped: %v", cmd.Config.UUID, subName, err)
				releaseSetupBusy(statusAfterFailedStop(dm, cmd.Config.UUID))
				reportSetupRefused(fmt.Errorf("the server could not be stopped: %w", err))
				return
			}
		}

		// A version move that died mid-install and was refused on redelivery
		// left its stash; the next reinstall or move put it back over this
		// install. Recovered here, as the move itself does.
		recoverStrandedStash(serverPath, subName)
		// The old software is moved aside, not wiped, as reinstall does: Core
		// puts the old type and version back on a failure report, and the disk
		// has to match them (see stashBeforeSetup). nil when there is nothing
		// to keep.
		stash, serr := stashBeforeSetup(serverPath, subName, installerCfg)
		putBack := func(cause error) {
			// Without a stash the disk is untouched only when the stash could
			// not even be started; an install without one wiped with no copy.
			// A dead attempt's stash that could not be put back refuses the
			// stash too, and the disk is that attempt's, not as it was.
			undone := stash == nil && serr != nil && !stashStranded(serverPath, subName)
			if stash != nil {
				if rerr := stash.restore(); rerr != nil {
					log.Printf("setup: could not put the previous server software back for %s/%s: %v", cmd.Config.UUID, subName, rerr)
				} else {
					undone = true
				}
			}
			releaseSetupBusy(setupIdleStatus(serverPath))
			// The status alone says "stopped", which is indistinguishable from a
			// server that installed and is simply not running. The reason has to
			// travel with it or it reaches nobody.
			if undone {
				reportSetupUndone(ctx, rdb, cmd.Config.UUID, subName, cause)
			} else {
				reportSetupFailed(ctx, rdb, cmd.Config.UUID, subName, cause)
			}
		}
		if serr != nil {
			log.Printf("Setup of %s/%s refused: setting the old server software aside failed: %v", cmd.Config.UUID, subName, serr)
			putBack(fmt.Errorf("the old server software could not be set aside: %w", serr))
			return
		}
		if stash != nil {
			installerCfg.claim = stash.claim
		}
		manifest, err := InstallServer(serverPath, subName, installerCfg)
		if discardIfDeleted(cmd.Config.UUID, serverPath) {
			if stash != nil {
				stash.root.Close()
			}
			return
		}
		if err != nil {
			log.Printf("Installation failed for %s/%s: %v", cmd.Config.UUID, subName, err)
			putBack(err)
			return
		}
		// What the archive said it was, when the install was an import of one.
		// Reported BEFORE the container is recreated, because Core turns it into
		// the sub-server's loader, versions and mod rows - and the start command
		// built below is derived from files this describes.
		reportSetup(ctx, rdb, cmd.Config.UUID, subName, manifest)

		// Always write eula.txt automatically.
		//
		// Through resolveWithinDir rather than a bare Join: a re-install targets a
		// sub-server directory that is ALREADY bind-mounted into the tenant's
		// Minecraft container as /data, so "ln -s <anything> eula.txt" in there
		// makes os.WriteFile (O_TRUNC) truncate the link's target instead. Fixed
		// content, but truncating an arbitrary file the node can write is still a
		// cross-tenant destroy.
		_, err = resolveWithinDir(serverPath, filepath.Join(subName, "eula.txt"))
		if err != nil {
			log.Printf("Refusing to write eula.txt for %s/%s: %v", cmd.Config.UUID, subName, err)
			// This return leaves the install half-done, so it is a failure like
			// any other and had even less to show for it: no status was written
			// either, so the server sat in "installing" until the busy key aged
			// out.
			putBack(err)
			return
		}
		if err := writeEULA(serverPath, subName); err != nil {
			log.Printf("Failed to write eula.txt for %s/%s: %v", cmd.Config.UUID, subName, err)
		}

		// Build the start command via buildStartCommand (type-aware: jar or argfile form).
		// ExtraJvmFlags is passed directly from Core as a dedicated field (Aikar flags
		// and any server-specific custom flags, already combined and trimmed).
		subServerDir := filepath.Join(serverPath, subName)
		extraJvmFlags := cmd.Config.Docker.ExtraJvmFlags
		startCmd, err := buildStartCommand(subServerDir, cmd.Config.Docker.RAM, extraJvmFlags, cmd.Config.Docker.Image)
		if err != nil {
			log.Printf("buildStartCommand failed for %s/%s: %v", cmd.Config.UUID, subName, err)
			// The files are there but nothing can start them, which looks
			// exactly like a successful install from the outside.
			putBack(err)
			return
		}
		cmd.Config.Docker.Command = startCmd

		// Last, so no failure above can leave the config written behind a
		// switch Core turns back off, and before the server first starts.
		if installerCfg.ProxyProtocol {
			reportProxy(writeProxyProtocolConfig(serverPath, subName, installerCfg))
		}

		// Track the active sub-server on disk
		if err := writeServerRootFile(serverPath, ".active_server", []byte(subName)); err != nil {
			log.Printf("Failed to write .active_server for %s: %v", cmd.Config.UUID, err)
		}

		// Recreate container with start command pointing to the sub-server -
		// started, unless the platform no longer means to run it: an owner cut
		// off while the install ran had the intent flipped to stopped, and the
		// install booted the server anyway for up to an hour.
		startIt := true
		if desired, derr := rdb.Get(ctx, fmt.Sprintf("dylaris:server:%s:desired_state", cmd.Config.UUID)).Result(); derr == nil && desired == "stopped" {
			startIt = false
		}
		provisionFloodgateKey(ctx, rdb, serverPath, cmd.Config.UUID, subName)
		recreate := dm.RecreateWithCommand
		if !startIt {
			recreate = dm.RecreateStopped
		}
		// The new software is in place; a failed recreate below is rebuilt by
		// the reconciler from the saved config, as after reinstall.
		if stash != nil {
			stash.discard()
		}
		started := false
		if err := recreate(cmd.Config); err != nil {
			log.Printf("Failed to start server pod %s: %v", cmd.Config.UUID, err)
		} else {
			started = startIt
			log.Printf("Server %s/%s deployed (started: %v)", cmd.Config.UUID, subName, startIt)
		}
		// Saved whatever the recreate does, as reinstall does: a failed one
		// already removed the container, and the reconciler rebuilds it only
		// from a config that names the installed sub-server.
		saveNodeConfig(serverPath, cmd.Config)
		// Best-effort metadata refresh regardless of RecreateWithCommand result
		// (installation succeeded; the sub-server directory is valid).
		refreshServerMetadata(serverPath, cmd.Config.UUID, "", cmd.Config.Docker.Image, cmd.Config.Docker.RAM, cmd.Config.Docker.CPULimit, subName)

		// Landed: nothing for a failure to put back.
		forgetRecordFor(ctx, rdb, setupBeforeKey(cmd.Config.UUID), subName)

		// Notify Core that installation is complete. "starting" when it was
		// started: "stopped" here sat over a server that was coming up, and the
		// collector would not correct it for up to 15 seconds.
		finalStatus := "stopped"
		if started {
			finalStatus = "starting"
		}
		releaseSetupBusy(finalStatus)

	case "reconfigure":
		// Change the Java image or the JVM flags WITHOUT reinstalling.
		//
		// Every settings change used to go through "setup", because that was the
		// only command that could rebuild a start command - so editing a JVM flag
		// re-ran the installer over a live server directory. Nothing here touches
		// a file: the start command is rebuilt from what is already on disk and
		// the container is recreated around it, in whatever run state it was in.
		subName := cmd.Config.ActiveSubServer
		if subName == "" {
			log.Printf("reconfigure for %s: ActiveSubServer is empty, aborting", cmd.Config.UUID)
			reportUnstartable(ctx, rdb, storage, cmd.Config.UUID)
			return
		}
		// Same interlock the install paths take. A recreate is a stop + remove +
		// create, and without it the reconciler can see the gap and start a
		// second container into the same directory.
		if !commandsInFlight.enter("reconfigure:" + cmd.Config.UUID) {
			log.Printf("reconfigure: one is already running for %s, ignoring the duplicate", cmd.Config.UUID)
			return
		}
		defer commandsInFlight.leave("reconfigure:" + cmd.Config.UUID)

		log.Printf("Reconfiguring server %s (sub-server: %s)...", cmd.Config.UUID, subName)
		serverPath := storage.GetServerDir(cmd.Config.UUID)
		reconfDir := filepath.Join(serverPath, subName)
		startCmd, err := buildStartCommand(reconfDir, cmd.Config.Docker.RAM, cmd.Config.Docker.ExtraJvmFlags, cmd.Config.Docker.Image)
		if err != nil {
			// The directory is untouched, so this is a refusal rather than a
			// half-applied change: the old container is still there and still
			// correct until the recreate below runs.
			log.Printf("buildStartCommand failed for reconfigure %s/%s: %v", cmd.Config.UUID, subName, err)
			reportUnstartable(ctx, rdb, storage, cmd.Config.UUID)
			return
		}
		cmd.Config.Docker.Command = startCmd

		if err := dm.RecreateKeepingRunState(cmd.Config); errors.Is(err, errHostPortClaim) {
			// Only a move's reconfigure carries a host port, and the target has
			// no container yet. Saving no config would leave the moved server
			// with nothing to start from; without the port the next start picks
			// a free one, which the status watcher reports to Core.
			log.Printf("reconfigure %s: host port %d not kept (%v); the next start picks one", cmd.Config.UUID, cmd.Config.Docker.HostPort, err)
			cmd.Config.Docker.HostPort = 0
		} else if err != nil {
			log.Printf("Failed to reconfigure server %s: %v", cmd.Config.UUID, err)
			return
		}
		saveNodeConfig(serverPath, cmd.Config)
		refreshServerMetadata(serverPath, cmd.Config.UUID, "", cmd.Config.Docker.Image, cmd.Config.Docker.RAM, cmd.Config.Docker.CPULimit, subName)
		log.Printf("Server %s reconfigured", cmd.Config.UUID)

	case "switch_server":
		// Update active sub-server on disk, then recreate container with new command.
		subName := cmd.Config.ActiveSubServer
		if subName == "" {
			log.Printf("switch_server for %s: ActiveSubServer is empty, aborting", cmd.Config.UUID)
			return
		}
		log.Printf("Switching server %s to sub-server: %s", cmd.Config.UUID, subName)
		// A switch starts the server, so it is a deliberate start: a give-up
		// marker left from a crash loop on the old sub-server made Core mark the
		// running server offline every scan, and Stop then refused it.
		clearRunBlockers(ctx, rdb, cmd.Config.UUID)

		serverPath := storage.GetServerDir(cmd.Config.UUID)
		if serverPath == "" {
			log.Printf("switch_server for %s: storage path not found, aborting", cmd.Config.UUID)
			refuseSwitch(ctx, rdb, dm, cmd.Config.UUID, subName, "", "the server's storage is not available on the node")
			return
		}
		previous := readActiveSubServer(serverPath)

		// Build the start command for the target sub-server.
		// ExtraJvmFlags is passed directly from Core as a dedicated field.
		switchSubDir := filepath.Join(serverPath, subName)
		extraJvmFlags := cmd.Config.Docker.ExtraJvmFlags
		startCmd, err := buildStartCommand(switchSubDir, cmd.Config.Docker.RAM, extraJvmFlags, cmd.Config.Docker.Image)
		if err != nil {
			log.Printf("buildStartCommand failed for switch %s/%s: %v", cmd.Config.UUID, subName, err)
			refuseSwitch(ctx, rdb, dm, cmd.Config.UUID, subName, previous, "the sub-server has no server software the node can start")
			return
		}
		cmd.Config.Docker.Command = startCmd

		provisionFloodgateKey(ctx, rdb, serverPath, cmd.Config.UUID, subName)
		// A stop or kill queued after the switch still gets the switch, only not
		// the start: Core already wrote the new active sub-server, and dropping
		// the switch left the node on the old one for good.
		recreate := dm.RecreateWithCommand
		if abandonedForStop(ctx, rdb, cmd) {
			recreate = dm.RecreateStopped
		}
		// Abandoned still switched: the new container is there, only stopped.
		if err := recreate(cmd.Config); err != nil && !errors.Is(err, errStartAbandoned) {
			log.Printf("Failed to switch server pod %s: %v", cmd.Config.UUID, err)
			// .active_server and .node_config.json still name the old
			// sub-server, so that is what the reconciler brings back.
			reportSwitchFailed(ctx, rdb, cmd.Config.UUID, subName, previous, "the node could not recreate the server's container")
		} else {
			if err := writeServerRootFile(serverPath, ".active_server", []byte(subName)); err != nil {
				log.Printf("Failed to update .active_server for %s: %v", cmd.Config.UUID, err)
			}
			// Landed: nothing to undo. Only this switch's record: a newer one
			// queued behind it keeps its own.
			forgetRecordFor(ctx, rdb, switchUndoKey(cmd.Config.UUID), subName)
			log.Printf("Server %s switched to sub-server %s", cmd.Config.UUID, subName)
			saveNodeConfig(storage.GetServerDir(cmd.Config.UUID), cmd.Config)
			refreshServerMetadata(serverPath, cmd.Config.UUID, "", cmd.Config.Docker.Image, cmd.Config.Docker.RAM, cmd.Config.Docker.CPULimit, subName)
		}

	case "start":
		log.Printf("Power Action 'start' for Server %s ...", cmd.Config.UUID)
		// A deliberate start is the retry after the reconciler gave up, so it
		// clears the give-up marker. Without this the marker outlives the
		// decision it recorded: Core reads it (status_watcher's
		// consumeReconcileFailures), concludes the server should not be running,
		// and stops the server the user just asked for.
		clearRunBlockers(ctx, rdb, cmd.Config.UUID)
		dm.PullContainerImage(cmd.Config.UUID)
		if abandonedForStop(ctx, rdb, cmd) {
			return
		}
		provisionFloodgateKey(ctx, rdb, storage.GetServerDir(cmd.Config.UUID), cmd.Config.UUID, cmd.Config.ActiveSubServer)
		if err := dm.RestartContainerInZone(cmd.Config.UUID, cmd.Config.Docker.Timezone, cmd.Config.Docker.RAM); err != nil {
			log.Printf("Failed to start server %s: %v", cmd.Config.UUID, err)
		} else {
			log.Printf("Server %s started", cmd.Config.UUID)
			rdb.Set(ctx, fmt.Sprintf("dylaris:server:%s:status", cmd.Config.UUID), "starting", 30*time.Second)
		}

	case "stop":
		log.Printf("Graceful stop for Server %s ...", cmd.Config.UUID)
		if err := gracefulStop(rdb, cmd.Config.UUID, dm); err != nil {
			log.Printf("Failed to stop server %s: %v", cmd.Config.UUID, err)
			break
		}
		log.Printf("Server %s stopped", cmd.Config.UUID)
		rdb.Set(ctx, fmt.Sprintf("dylaris:server:%s:status", cmd.Config.UUID), "stopped", 30*time.Second)

	case "kill":
		log.Printf("Force kill for Server %s ...", cmd.Config.UUID)
		if err := dm.PowerAction(cmd.Config.UUID, "kill"); err != nil {
			log.Printf("Failed to kill server %s: %v", cmd.Config.UUID, err)
		} else {
			log.Printf("Server %s killed", cmd.Config.UUID)
			rdb.Set(ctx, fmt.Sprintf("dylaris:server:%s:status", cmd.Config.UUID), "stopped", 30*time.Second)
		}

	case "restart":
		log.Printf("Graceful restart for Server %s ...", cmd.Config.UUID)
		// Same reason as "start" above: this is a deliberate retry.
		clearRunBlockers(ctx, rdb, cmd.Config.UUID)
		if err := gracefulStop(rdb, cmd.Config.UUID, dm); err != nil {
			log.Printf("Failed to stop server %s for the restart: %v", cmd.Config.UUID, err)
			rdb.Set(ctx, fmt.Sprintf("dylaris:server:%s:status", cmd.Config.UUID), statusAfterFailedStop(dm, cmd.Config.UUID), 30*time.Second)
			break
		}
		// gracefulStop leaves "stopping" behind, which is true while the JVM is
		// winding down but reads to a player as "it is not coming back". From
		// here on it is a restart, so say that instead.
		rdb.Set(ctx, fmt.Sprintf("dylaris:server:%s:status", cmd.Config.UUID), "restarting", 30*time.Second)
		// Clean up stop-requested key to prevent race with new log-shipper instance
		rdb.Del(ctx, fmt.Sprintf("dylaris:server:%s:stop-requested", cmd.Config.UUID))
		time.Sleep(2 * time.Second)
		if abandonedForStop(ctx, rdb, cmd) {
			return
		}
		provisionFloodgateKey(ctx, rdb, storage.GetServerDir(cmd.Config.UUID), cmd.Config.UUID, cmd.Config.ActiveSubServer)
		// Recreate container (more reliable than ContainerStart on exited container)
		if err := dm.RestartContainerInZone(cmd.Config.UUID, cmd.Config.Docker.Timezone, cmd.Config.Docker.RAM); err != nil {
			log.Printf("Failed to restart server %s: %v", cmd.Config.UUID, err)
			rdb.Set(ctx, fmt.Sprintf("dylaris:server:%s:status", cmd.Config.UUID), "stopped", 30*time.Second)
		} else {
			log.Printf("Server %s restarted", cmd.Config.UUID)
			rdb.Set(ctx, fmt.Sprintf("dylaris:server:%s:status", cmd.Config.UUID), "starting", 30*time.Second)
		}

	case "update_resources":
		log.Printf("Updating resources for Server %s ...", cmd.Config.UUID)
		// The config UpdateResources used is saved, not the payload: the
		// payload carries Core's jar-form command and, from some senders, no
		// sub-server, and the reconciler starts the server from this file.
		if applied, err := dm.UpdateResources(cmd.Config); err != nil {
			log.Printf("Failed to update resources for %s: %v", cmd.Config.UUID, err)
			// A failed recreate has already removed the old container. The saved
			// config is deliberately left as it was: it is the last one a
			// container ran with, and the reconciler rebuilds from it. Say the
			// server is down rather than letting it read as running.
			if dm.containerGone(cmd.Config.UUID) {
				log.Printf("update_resources %s: container is gone after the failed change; the server is down until it is started again", cmd.Config.UUID)
				rdb.Set(ctx, fmt.Sprintf("dylaris:server:%s:status", cmd.Config.UUID), "stopped", 30*time.Second)
			}
			// Except the disk limit, which applyDiskLimit below enforces and
			// caches regardless. Left old here, a change to unlimited dropped
			// the cache and the du/quota fallbacks read the old cap back from
			// this file.
			setSavedDockerField(storage.GetServerDir(cmd.Config.UUID), "diskLimit", cmd.Config.Docker.DiskLimit)
		} else {
			log.Printf("Server %s resources updated", cmd.Config.UUID)
			resServerPath := storage.GetServerDir(cmd.Config.UUID)
			saveNodeConfigWithDiskLimit(resServerPath, applied)
			refreshServerMetadata(resServerPath, cmd.Config.UUID, "", applied.Docker.Image, applied.Docker.RAM, applied.Docker.CPULimit, readActiveSubServer(resServerPath))
		}
		// Assigned again before the limit: a server that arrived by a move was
		// never registered with this filesystem's quota, so a limit set on it
		// alone enforced nothing.
		applyDiskLimit(ctx, rdb, quota, cmd.Config.UUID, cmd.Config.Docker.DiskLimit)
		dropLimitsIfDeleted(ctx, rdb, quota, cmd.Config.UUID)

	case "delete":
		// Mirrors the delete_sub_server guard below. This one deletes a whole
		// server directory, so an unnamed target is the more dangerous of the
		// two: see GetServerPath for what an empty UUID used to resolve to.
		if strings.TrimSpace(cmd.Config.UUID) == "" {
			log.Printf("delete: server UUID is empty, aborting")
			return
		}
		log.Printf("Deleting Server %s ...", cmd.Config.UUID)
		// First, so an install still running for it cannot start it again.
		markServerDeletedIssued(cmd.Config.UUID, cmd.IssuedAt, cmd.IssuedAtMs)
		// The data goes regardless: Core has already dropped the row. A
		// container left behind is removed by the reconciler (tombstone).
		if err := dm.PowerAction(cmd.Config.UUID, "delete"); err != nil && !client.IsErrNotFound(err) {
			log.Printf("delete %s: container not removed, the reconciler retries: %v", cmd.Config.UUID, err)
		}

		if quota != nil {
			quota.RemoveQuota(cmd.Config.UUID)
		}

		// Every copy goes, not just the one the lookup resolves: a deleted
		// server has no live copy to protect, and with two copies and no key
		// the lookup resolves none, so both trees stayed for good (R30-08).
		serverPath := storage.GetServerDir(cmd.Config.UUID)
		var dirs []string
		for _, p := range storage.PathsHolding(cmd.Config.UUID) {
			dirs = append(dirs, filepath.Join(p, cmd.Config.UUID))
		}
		if serverPath != "" && !slices.Contains(dirs, serverPath) {
			dirs = append(dirs, serverPath)
		}
		if len(dirs) == 0 {
			log.Printf("delete %s: no server directory resolved, skipping the data removal", cmd.Config.UUID)
			return
		}
		for _, dir := range dirs {
			if err := removeTreeVerified(dir); err != nil {
				// The storage mapping and the limit stay, so the leftover can still
				// be found and stays capped; the tombstone keeps it from starting.
				log.Printf("delete %s: data NOT removed from %s: %v", cmd.Config.UUID, dir, err)
				return
			}
		}
		if serverPath == "" && len(storage.SkippedPaths()) > 0 {
			// The key may name a path that is not mounted, where the tree
			// still is: the mapping and the limit stay with it, as above.
			log.Printf("delete %s: copies on the mounted paths removed; a storage path is not mounted, keeping the mapping", cmd.Config.UUID)
			return
		}
		storage.RemoveServerPath(cmd.Config.UUID)
		// The cached disk limit has no TTL and its only other delete fires when
		// Core pushes "unlimited", so without this every deleted server left a
		// key behind for good. The port and storage keys next to it were already
		// released on this path; this one was missed.
		forgetDiskLimit(ctx, rdb, cmd.Config.UUID)
		log.Printf("Server %s data fully deleted", cmd.Config.UUID)

	case "delete_sub_server":
		subName := cmd.Config.ActiveSubServer
		if subName == "" {
			log.Printf("delete_sub_server for %s: sub-server name is empty, aborting", cmd.Config.UUID)
			return
		}
		// A backup walking the tree while the slot was renamed away archived the
		// rest and reported success. Waited for rather than refused: Core has
		// already dropped the sub-server, so a refused delete left the slot on
		// disk with nothing to repeat it.
		leaveTree, treeBusy := waitTreeChangeOfServer(ctx, cmd.Config.UUID)
		if treeBusy != "" {
			log.Printf("delete_sub_server %s/%s gave up waiting: %s", cmd.Config.UUID, subName, treeBusy)
			return
		}
		defer leaveTree()
		// A setup, reinstall or version move of this server queued ahead of the
		// delete finishes first: beside it, the delete renamed the slot away under
		// the install, or the install made the deleted slot again afterwards.
		unlockInstall, installBusy := waitInstallOfServer(ctx, cmd.Config.UUID)
		if installBusy != "" {
			log.Printf("delete_sub_server %s/%s gave up waiting: %s", cmd.Config.UUID, subName, installBusy)
			return
		}
		defer unlockInstall()
		// A start or restart running beside the delete recreated the container
		// on the slot renamed away below, and Docker made that directory again,
		// root-owned. Power actions take neither lock above, so no deadlock.
		releasePower, ok := waitServerPower(ctx, cmd.Config.UUID)
		if !ok {
			log.Printf("delete_sub_server %s/%s gave up waiting for a power action of the server", cmd.Config.UUID, subName)
			return
		}
		defer releasePower()
		// "" means the storage path is not mounted here, and joining the name
		// onto it works relative to the node's own working directory.
		serverPath := storage.GetServerDir(cmd.Config.UUID)
		if serverPath == "" {
			log.Printf("delete_sub_server %s/%s refused: no storage path resolved, it is not mounted on this node", cmd.Config.UUID, subName)
			return
		}
		log.Printf("Deleting sub-server %s/%s ...", cmd.Config.UUID, subName)

		// Tear down the container before touching the sub-server it runs in.
		// The container's bind is rooted at the server dir, and a JVM still
		// writing into the directory being deleted lost the race:
		//   1) SIGKILL the JVM (cheap, non-blocking)
		//   2) Wait for Docker to actually report the
		//      container stopped — ContainerKill returns
		//      after sending the signal, not after exit
		//   3) Remove the container so the bind goes away
		// Earlier we relied on PowerAction("kill") alone and
		// then immediately RemoveAll'd, which lost a race
		// to a still-held bind and looked to the user like
		// "the delete button does nothing".
		//
		// Only for the sub-server the container runs in. This killed the
		// running server for ANY delete, inactive sub-servers included:
		// players dropped and the world lost everything since its last
		// save, and the reconciler started it again. An inactive one is only
		// torn down for if its rename fails below.
		mcName := fmt.Sprintf("mc_%s", cmd.Config.UUID)
		toreDown := false
		teardown := func() {
			toreDown = true
			ref, owner := dm.ownedRef(mcName)
			if owner != "" {
				log.Printf("delete_sub_server %s: %s belongs to node %s on this Docker daemon, leaving it alone", cmd.Config.UUID, mcName, owner)
				return
			}
			if ref == "" {
				return
			}
			killCtx, killCancel := context.WithTimeout(ctx, 15*time.Second)
			defer killCancel()
			if killErr := dm.cli.ContainerKill(killCtx, ref, "SIGKILL"); killErr != nil {
				log.Printf("delete_sub_server %s: ContainerKill: %v (probably already stopped — continuing)", cmd.Config.UUID, killErr)
			}
			statusCh, errCh := dm.cli.ContainerWait(killCtx, ref, container.WaitConditionNotRunning)
			select {
			case <-statusCh:
			case waitErr := <-errCh:
				if waitErr != nil {
					log.Printf("delete_sub_server %s: container wait: %v", cmd.Config.UUID, waitErr)
				}
			case <-killCtx.Done():
				log.Printf("delete_sub_server %s: kill wait timed out, proceeding anyway", cmd.Config.UUID)
			}
			if rmErr := dm.cli.ContainerRemove(ctx, ref, container.RemoveOptions{Force: true}); rmErr != nil {
				log.Printf("delete_sub_server %s: ContainerRemove: %v (probably gone already — continuing)", cmd.Config.UUID, rmErr)
			}
		}
		inUse := dm.containerUsesSubServer(cmd.Config.UUID, subName)
		if inUse {
			teardown()
		}

		// Drop the per-sub-server log stream. The console
		// keeps its history per (server, sub-server), so a
		// deleted sub-server's logs would otherwise linger
		// in Redis forever -- and reappear in the browser
		// if someone created a new sub-server with the
		// same name. Browser-side clearing happens for
		// free: ConsoleView's effect depends on activeSub
		// and re-fetches when that flips.
		logKey := fmt.Sprintf("dylaris:server:%s:logs:%s", cmd.Config.UUID, subName)
		if delErr := rdb.Del(ctx, logKey).Err(); delErr != nil {
			log.Printf("delete_sub_server %s/%s: log stream delete: %v", cmd.Config.UUID, subName, delErr)
		}

		subServerPath := filepath.Join(serverPath, subName)

		// Two-phase delete to survive busy filesystems.
		//
		// Phase 1 (sync): atomic rename to a hidden
		// `.pending-delete-<name>-<ns>` sibling. Rename only
		// changes the inode-to-name mapping in the parent
		// dir, which works even if the kernel still holds
		// the original dir open via a bind. Once the rename
		// returns success, the sub-server name is gone from
		// every listing (file browser, scanSubServers, etc.)
		// so the user sees the deletion as instant.
		//
		// Phase 2 (async): RemoveAll the tombstone in the
		// background with retries. If it fails the
		// tombstone stays on disk (hidden) until a future
		// node start sweeps it up; the user-facing state
		// is already correct.
		//
		// Previous attempts called RemoveAll directly and
		// aborted the entire command on dir-still-present,
		// which left .dylaris.json untouched and the empty
		// dir visible -- exactly the symptom the user
		// reported.
		pendingPath := filepath.Join(serverPath, fmt.Sprintf(".pending-delete-%s-%d", subName, time.Now().UnixNano()))
		removed := false
		renameErr := os.Rename(subServerPath, pendingPath)
		if renameErr != nil && !inUse {
			// A host that keeps a bound tree busy (Docker Desktop shares)
			// refuses this while the container runs: the old full teardown.
			teardown()
			renameErr = os.Rename(subServerPath, pendingPath)
		}
		if renameErr == nil {
			removed = true
			go func(p string) {
				for attempt := 0; attempt < 12; attempt++ {
					if err := os.RemoveAll(p); err == nil {
						return
					}
					time.Sleep(time.Duration(attempt+1) * time.Second)
				}
				log.Printf("delete_sub_server: background cleanup of %s gave up after retries (will retry on next node start)", p)
			}(pendingPath)
		} else {
			// Rename failed (typically EXDEV across filesystems
			// or ENOENT race) -- fall back to in-place
			// RemoveAll with stat-verified retries.
			log.Printf("delete_sub_server %s/%s: rename to tombstone failed (%v) -- falling back to in-place RemoveAll", cmd.Config.UUID, subName, renameErr)
			removeErr := removeTreeVerified(subServerPath)
			removed = removeErr == nil
			if !removed {
				log.Printf("Failed to delete sub-server directory %s after retries: %v", subServerPath, removeErr)
				return
			}
		}
		// Its jar stash goes with it: the next setup of a sub-server with the
		// same name recovers whatever stash sits under that name.
		dropSubServerStash(serverPath, subName)

		// Check if this was the active sub-server
		activeFile := filepath.Join(serverPath, ".active_server")
		delFinalActive := readActiveSubServer(serverPath)
		deletedActive := delFinalActive == subName
		nothingSetUp := delFinalActive == ""
		if deletedActive {
			// No other sub-server is activated in its place: Core records
			// active "" and pending_setup for this delete and never adopts a
			// pick made here. A re-pointed .active_server made a later failed
			// setup report "stopped" (setupIdleStatus) for a server Core holds
			// as never set up, and the panel offered Start on nothing.
			if err := os.Remove(activeFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
				log.Printf("Failed to remove .active_server for %s: %v", cmd.Config.UUID, err)
			}
			delFinalActive = ""
			if len(scanSubServers(serverPath)) == 0 {
				nothingSetUp = true
				log.Printf("No sub-servers remaining for %s, pending_setup", cmd.Config.UUID)
			}
		}
		// Reflect the post-delete reality in Redis-status so
		// the panel doesn't keep showing "online" / "stopped"
		// for a server that no longer has anything to run.
		// Core resets the DB row optimistically when the
		// active sub-server is deleted, but if the user just
		// dropped the last *inactive* one we still need to
		// notice that nothing's left -- and the stats
		// collector won't fire for a non-existent container.
		// "stopped" only when the container was torn down: a server left
		// running by an inactive delete read stopped for up to a refresh,
		// and the edge turned new logins away with "server stopped".
		statusKey := fmt.Sprintf("dylaris:server:%s:status", cmd.Config.UUID)
		// Deleting the ACTIVE sub-server is "nothing set up" too, as Core
		// records it: the container is gone, so "stopped" offered a Start
		// that had nothing to start and failed without a word.
		if nothingSetUp || (deletedActive && toreDown) {
			rdb.Set(ctx, statusKey, "pending_setup", 30*time.Second)
		} else if toreDown {
			rdb.Set(ctx, statusKey, "stopped", 30*time.Second)
		}
		log.Printf("Sub-server %s/%s deleted", cmd.Config.UUID, subName)
		refreshServerMetadata(serverPath, cmd.Config.UUID, "", cmd.Config.Docker.Image, cmd.Config.Docker.RAM, cmd.Config.Docker.CPULimit, delFinalActive)

	case "reinstall":
		// Reinstall: stop container, clean JARs, re-install, restart
		subName := cmd.Config.ActiveSubServer
		if subName == "" {
			subName = "server"
		}
		log.Printf("Reinstalling server %s (sub-server: %s)...", cmd.Config.UUID, subName)

		// Set install-start for cooldown
		rdb.Set(ctx, fmt.Sprintf("dylaris:server:%s:install-start", cmd.Config.UUID), "1", 30*time.Second)

		if !commandsInFlight.enter("reinstall:" + cmd.Config.UUID) {
			log.Printf("reinstall: a reinstall of %s is already running on this node, ignoring the duplicate", cmd.Config.UUID)
			return
		}
		defer commandsInFlight.leave("reinstall:" + cmd.Config.UUID)
		// Shared with a version move: both stash the jars in the one dir.
		if !commandsInFlight.enter(softwareKey(cmd.Config.UUID)) {
			log.Printf("Reinstall of %s/%s refused: a version move of this server is running on this node", cmd.Config.UUID, subName)
			reportRefusedStatus(ctx, rdb, dm, cmd.Config.UUID, "stopped")
			reportSetupFailed(ctx, rdb, cmd.Config.UUID, subName, errors.New("a version move of this server was still running"))
			return
		}
		defer commandsInFlight.leave(softwareKey(cmd.Config.UUID))
		leaveTree, treeBusy := enterTreeChangeOfServer(cmd.Config.UUID)
		if treeBusy != "" {
			log.Printf("Reinstall of %s/%s refused: %s", cmd.Config.UUID, subName, treeBusy)
			reportRefusedStatus(ctx, rdb, dm, cmd.Config.UUID, "stopped")
			reportSetupFailed(ctx, rdb, cmd.Config.UUID, subName, errors.New(treeBusy))
			return
		}
		defer leaveTree()
		defer lockServerInstall(cmd.Config.UUID)()
		// As setup: a restart in flight started the old JVM in the tree.
		releasePower, powerOK := waitServerPower(ctx, cmd.Config.UUID)
		if !powerOK {
			log.Printf("Reinstall of %s/%s refused: the node is shutting down", cmd.Config.UUID, subName)
			reportRefusedStatus(ctx, rdb, dm, cmd.Config.UUID, "stopped")
			reportSetupFailed(ctx, rdb, cmd.Config.UUID, subName, errors.New("the node is shutting down"))
			return
		}
		defer releasePower()
		// Hold the reconciler off for the whole reinstall: we are about to stop a
		// container whose desired_state is still "online" and then delete its JARs.
		releaseBusy := holdBusyStatus(rdb, cmd.Config.UUID, "installing", busyStatusTTL)
		defer releaseBusy("")
		// Same as the setup path: a reinstall ends by starting the server.
		clearRunBlockers(ctx, rdb, cmd.Config.UUID)

		serverPath := storage.GetServerDir(cmd.Config.UUID)
		if serverPath == "" {
			log.Printf("Reinstall of %s/%s refused: no storage path resolved, it is not mounted on this node", cmd.Config.UUID, subName)
			releaseBusy("stopped")
			reportSetupFailed(ctx, rdb, cmd.Config.UUID, subName, errors.New("the server's storage path is not mounted on this node"))
			return
		}

		// Stop the container first. Its jars are moved aside next, so a server
		// that could not be stopped is not reinstalled under its running JVM.
		if err := gracefulStop(rdb, cmd.Config.UUID, dm); err != nil {
			log.Printf("Reinstall of %s/%s refused: the server could not be stopped: %v", cmd.Config.UUID, subName, err)
			reportSetupFailed(ctx, rdb, cmd.Config.UUID, subName, fmt.Errorf("the server could not be stopped: %w", err))
			releaseBusy(statusAfterFailedStop(dm, cmd.Config.UUID))
			return
		}
		time.Sleep(3 * time.Second)

		subServerDir := filepath.Join(serverPath, subName)

		// Old JARs and generated directories are moved aside, not deleted, until
		// the new software is in place: a failed download left a server with no
		// jar at all (see jarStash).
		stash, serr := stashServerJars(serverPath, subName)
		// Core wrote the new type and version before it sent this; the report
		// is what puts them back (RestoreSetupBefore) and tells the owner why,
		// so the DB names the software that actually runs again.
		putBack := func(cause error) {
			if stash != nil {
				if rerr := stash.restore(); rerr != nil {
					log.Printf("reinstall: could not put the previous server software back for %s/%s: %v", cmd.Config.UUID, subName, rerr)
				}
			}
			reportSetupFailed(ctx, rdb, cmd.Config.UUID, subName, cause)
			releaseBusy("stopped")
		}
		if serr != nil {
			log.Printf("Reinstall of %s/%s refused: setting the old server software aside failed: %v", cmd.Config.UUID, subName, serr)
			putBack(fmt.Errorf("the old server software could not be set aside: %w", serr))
			return
		}

		// Re-install with new config (Forge/NeoForge need the
		// Java image to spin up a one-shot installer container).
		installerCfg := cmd.Installer
		installerCfg.JavaImage = cmd.Config.Docker.Image
		installerCfg.ServerUUID = cmd.Config.UUID
		// The port a BungeeCord/Waterfall proxy is told to listen on: the one
		// Core sent, else the server's saved one, else the node default (see
		// writeBungeeListener).
		installerCfg.ContainerPort = cmd.Config.Docker.ContainerPort
		if installerCfg.ContainerPort == 0 && dm != nil {
			installerCfg.ContainerPort = dm.savedContainerPort(cmd.Config.UUID)
		}
		// Same answer to a real-IP request as setup gives.
		reportProxy := proxyProtocolReporter(ctx, rdb, installerCfg, cmd.Config.UUID, subName)
		defer reportProxy(false)

		installerCfg.claim = stash.claim
		_, err := InstallServer(serverPath, subName, installerCfg)
		if discardIfDeleted(cmd.Config.UUID, serverPath) {
			stash.root.Close()
			return
		}
		if err != nil {
			log.Printf("Reinstall failed for %s/%s: %v", cmd.Config.UUID, subName, err)
			putBack(err)
			return
		}

		// Build the start command after reinstall (type-aware).
		// ExtraJvmFlags is passed directly from Core as a dedicated field.
		extraJvmFlags := cmd.Config.Docker.ExtraJvmFlags
		startCmd, err := buildStartCommand(subServerDir, cmd.Config.Docker.RAM, extraJvmFlags, cmd.Config.Docker.Image)
		if err != nil {
			log.Printf("buildStartCommand failed for reinstall %s/%s: %v", cmd.Config.UUID, subName, err)
			putBack(err)
			return
		}
		cmd.Config.Docker.Command = startCmd
		if installerCfg.ProxyProtocol {
			reportProxy(writeProxyProtocolConfig(serverPath, subName, installerCfg))
		}
		// As setup: Core may have sent a sub-server the node never switched
		// to, and switch reports, deletes and the heartbeat read this file.
		if err := writeServerRootFile(serverPath, ".active_server", []byte(subName)); err != nil {
			log.Printf("Failed to write .active_server for %s: %v", cmd.Config.UUID, err)
		}

		// Recreate container with start command - started only while the
		// platform still means to run it (see setup).
		provisionFloodgateKey(ctx, rdb, serverPath, cmd.Config.UUID, subName)
		reinstallRecreate := dm.RecreateWithCommand
		reinstallStatus := "starting"
		if desired, derr := rdb.Get(ctx, fmt.Sprintf("dylaris:server:%s:desired_state", cmd.Config.UUID)).Result(); derr == nil && desired == "stopped" {
			reinstallRecreate = dm.RecreateStopped
			reinstallStatus = "stopped"
		}
		// Dropped before the start, as setup and the version move do: a node
		// that died after it left a complete stash, and boot recovery put the
		// old jars back under the running JVM.
		stash.discard()
		if err := reinstallRecreate(cmd.Config); err != nil {
			log.Printf("Failed to restart server pod %s: %v", cmd.Config.UUID, err)
			reinstallStatus = "stopped"
		} else {
			log.Printf("Server %s/%s reinstalled (status %s)", cmd.Config.UUID, subName, reinstallStatus)
		}
		// Best-effort metadata refresh regardless of RecreateWithCommand result
		// (reinstall succeeded; the sub-server directory has new software).
		// The config too: the reconciler rebuilds a missing container from it.
		saveNodeConfig(serverPath, cmd.Config)
		refreshServerMetadata(serverPath, cmd.Config.UUID, "", cmd.Config.Docker.Image, cmd.Config.Docker.RAM, cmd.Config.Docker.CPULimit, subName)
		forgetRecordFor(ctx, rdb, setupBeforeKey(cmd.Config.UUID), subName) // landed, as in setup
		releaseBusy(reinstallStatus)

	case "migrate_storage":
		targetPath := cmd.TargetPath
		if targetPath == "" {
			log.Printf("migrate_storage for %s: TargetPath is empty, aborting", cmd.Config.UUID)
			return
		}
		log.Printf("Migrating storage for server %s → %s", cmd.Config.UUID, targetPath)

		// Same reason as the reinstall path above, and the stakes are higher: the
		// server directory is about to MOVE, so a reconciler restart mid-migration
		// would recreate the container against a path that is being emptied.
		if !commandsInFlight.enter("migrate_storage:" + cmd.Config.UUID) {
			log.Printf("migrate_storage: a migration of %s is already running on this node, ignoring the duplicate", cmd.Config.UUID)
			return
		}
		defer commandsInFlight.leave("migrate_storage:" + cmd.Config.UUID)
		leaveTree, treeBusy := enterTreeChangeOfServer(cmd.Config.UUID)
		if treeBusy != "" {
			log.Printf("Storage migration of %s refused: %s", cmd.Config.UUID, treeBusy)
			rdb.Set(ctx, fmt.Sprintf("dylaris:server:%s:status", cmd.Config.UUID), statusAfterFailedStop(dm, cmd.Config.UUID), 30*time.Second)
			return
		}
		defer leaveTree()

		// The refusals first: made after the stop, they took a live server
		// and its players down for a move that never ran, and reported it
		// "stopped" like a finished one. And before node_busy: the key is
		// shared, and a refusal's release deleted the hold of the restore or
		// install it was refused for, so the reconciler started the server
		// in the middle of that.
		checkErr := storage.CheckMigration(cmd.Config.UUID, targetPath)
		if checkErr != nil && !errors.Is(checkErr, errAlreadyOnPath) {
			log.Printf("Storage migration of %s refused: %v", cmd.Config.UUID, checkErr)
			rdb.Set(ctx, fmt.Sprintf("dylaris:server:%s:status", cmd.Config.UUID), statusAfterFailedStop(dm, cmd.Config.UUID), 30*time.Second)
			return
		}
		releaseMigrateBusy := holdBusyStatus(rdb, cmd.Config.UUID, "installing", busyStatusTTL)
		defer releaseMigrateBusy("")
		// The power lock from here through the failure restart and the finish,
		// as RunRestore: a start or restart already in the command stream could
		// pass the move fence and bring the JVM up on the source while it was
		// copied, and the move then deleted it. Tree change -> power keeps the
		// lock order (no install lock here); taken before wasRunning, so a
		// restart in flight is done and read as running.
		releasePower, powerOK := waitServerPower(ctx, cmd.Config.UUID)
		if !powerOK {
			log.Printf("Storage migration of %s refused: the node is shutting down", cmd.Config.UUID)
			releaseMigrateBusy(statusAfterFailedStop(dm, cmd.Config.UUID))
			return
		}
		defer releasePower()
		if checkErr != nil {
			// The key already names the target: either a repeat of a move
			// that finished, or one killed after its key flip (a Watchtower
			// restart) that left the container bound to the half-deleted
			// source and the tree on the target untagged. Finishing is a
			// no-op for the first and the rest of the move for the second.
			if ferr := finishStorageMove(ctx, rdb, dm, quota, storage, cmd.Config.UUID, movedDiskLimitMB(ctx, rdb, quota, cmd.Config.UUID)); ferr != nil {
				log.Printf("Storage migration of %s to %s could not be finished: %v - repeating the move finishes it", cmd.Config.UUID, targetPath, ferr)
				releaseMigrateBusy("stopped")
				return
			}
			log.Printf("Storage migration of %s: already on %s, finished what an earlier move left", cmd.Config.UUID, targetPath)
			releaseMigrateBusy(statusAfterFailedStop(dm, cmd.Config.UUID))
			return
		}

		// Stop the server first. MigrateServerPath copies the tree and deletes
		// the source, so it must not run under a server still writing to it.
		wasRunning := containerRunning(dm, cmd.Config.UUID)
		if err := gracefulStop(rdb, cmd.Config.UUID, dm); err != nil {
			log.Printf("Storage migration of %s refused: the server could not be stopped: %v", cmd.Config.UUID, err)
			releaseMigrateBusy(statusAfterFailedStop(dm, cmd.Config.UUID))
			return
		}

		// Read while the server still resolves to the source: a server
		// limited before the cache existed has its limit only on the source's
		// project, and Core sends none with a storage move.
		limitMB := knownDiskLimitMB(ctx, rdb, quota, cmd.Config.UUID)
		if err := storage.MigrateServerPath(cmd.Config.UUID, targetPath); err != nil {
			log.Printf("Storage migration failed for %s: %v", cmd.Config.UUID, err)
			// A writer that got in during the stop, a failed copy or a short
			// one leave the source whole and the container bound to it, so a
			// server that was running comes back instead of staying down for a
			// move that never happened. Not when the key write failed: it may
			// name the target already.
			if wasRunning && !errors.Is(err, errStorageKeyUnsure) {
				if rerr := dm.RestartContainer(cmd.Config.UUID); rerr != nil {
					log.Printf("Storage migration of %s: could not start the server again: %v", cmd.Config.UUID, rerr)
				}
			}
			releaseMigrateBusy(statusAfterFailedStop(dm, cmd.Config.UUID))
			return
		}

		// The container still binds the OLD path, and it will keep doing so: a
		// restart preserves HostConfig.Binds verbatim (see resolveExistingConfig)
		// precisely so a storage-path resolution drift cannot point a live server
		// at the wrong directory. A migration is the one case where the path is
		// MEANT to move, so the stale container has to go - the next start
		// recreates it from .node_config.json at the new path, which is what
		// migrate_in already relies on.
		//
		// Without this the move looks like a success and then the server crash
		// loops: its /data is the directory we just emptied.
		//
		// The new path may be another filesystem with its own quota. The limit
		// is the one this node already enforced.
		if err := finishStorageMove(ctx, rdb, dm, quota, storage, cmd.Config.UUID, limitMB); err != nil {
			log.Printf("Storage migration of %s to %s is on disk but not finished: %v - repeating the move finishes it", cmd.Config.UUID, targetPath, err)
			releaseMigrateBusy("stopped")
			return
		}

		releaseMigrateBusy("stopped")
		log.Printf("Migration complete for server %s → %s", cmd.Config.UUID, targetPath)

	case "migrate_out":
		// Source side: stage the (already-stopped) server dir as a zip.
		if dropStaleMigrateOut(ctx, rdb, id, queue.MigrationProgressID(cmd.Config.UUID, cmd.Attempt), cmd.IssuedAt, heartbeatClock(rdb, id).now(ctx)) {
			log.Printf("migrate_out for %s dropped: queued too long ago, Core has given up on that move", cmd.Config.UUID)
			break
		}
		handleMigrateOut(ctx, rdb, storage, id, cmd.Config.UUID, queue.MigrationProgressID(cmd.Config.UUID, cmd.Attempt), cmd.IssuedAt)

	case "migrate_in":
		// Target side: pull the staged archive and extract it. No
		// container start here: Core sends "reconfigure" with its config next,
		// and the reconciler creates the container from that.
		if !admitMoveOfDeletedServer(ctx, rdb, id, cmd.Config.UUID, queue.MigrationProgressID(cmd.Config.UUID, cmd.Attempt), cmd.IssuedAt, cmd.IssuedAtMs) {
			break
		}
		handleMigrateIn(ctx, rdb, storage, id, cmd.Config.UUID, queue.MigrationProgressID(cmd.Config.UUID, cmd.Attempt), cmd.SourceNodeID, cmd.MigrateToken, cmd.ExpectedSha256, cmd.ExpectedSize, cmd.SourcePrivateIPs)
		applyMovedDiskLimit(ctx, rdb, quota, storage.GetServerDir(cmd.Config.UUID), cmd.Config.UUID, sentDiskLimit(payload), cmd.Config.Docker.DiskGrace)

	case "migrate_cleanup":
		// Source side: drop the staged archive + original dir.
		handleMigrateCleanup(ctx, rdb, storage, dm, id, cmd.Config.UUID)

	case "migrate_abort":
		// Source side, failed move: drop the staged archive only. The server
		// stays here and keeps its data.
		handleMigrateAbort(storage, cmd.Config.UUID, cmd.IssuedAt)

	case "migrate_discard":
		// Target side, failed move: drop the copy it pulled. Core sends this
		// only before cutover, so the server does not live here.
		handleMigrateDiscard(storage, dm, cmd.Config.UUID, queue.MigrationProgressID(cmd.Config.UUID, cmd.Attempt), migrateDiscardWait)

	case "migrate_push_r2":
		// Source side (cross-LAN BYON fallback): upload the staged archive to R2.
		handleMigratePushR2(ctx, rdb, storage, id, cmd.Config.UUID, queue.MigrationProgressID(cmd.Config.UUID, cmd.Attempt), cmd.PresignedPutURL, cmd.PresignedPartURLs, cmd.PartSize)

	case "migrate_pull_r2":
		// Target side (cross-LAN BYON fallback): download from R2, verify, extract.
		if !admitMoveOfDeletedServer(ctx, rdb, id, cmd.Config.UUID, queue.MigrationProgressID(cmd.Config.UUID, cmd.Attempt), cmd.IssuedAt, cmd.IssuedAtMs) {
			break
		}
		handleMigratePullR2(ctx, rdb, storage, id, cmd.Config.UUID, queue.MigrationProgressID(cmd.Config.UUID, cmd.Attempt), cmd.PresignedGetURL, cmd.ExpectedSha256, cmd.ExpectedSize)
		applyMovedDiskLimit(ctx, rdb, quota, storage.GetServerDir(cmd.Config.UUID), cmd.Config.UUID, sentDiskLimit(payload), cmd.Config.Docker.DiskGrace)

	case "backup_run":
		// Re-decode the full payload — BackupRunCommand has many fields
		// the generic NodeCommand struct doesn't carry.
		var bcmd BackupRunCommand
		if err := json.Unmarshal([]byte(payload), &bcmd); err != nil {
			log.Printf("backup_run: decode failed: %v", err)
			return
		}
		log.Printf("backup_run: starting run=%d job=%d server=%s sub=%s", bcmd.RunID, bcmd.JobID, bcmd.ServerUUID, bcmd.SubServer)
		RunBackup(ctx, rdb, storage, dm, bcmd)

	case "backup_restore":
		var rcmd BackupRestoreCommand
		if err := json.Unmarshal([]byte(payload), &rcmd); err != nil {
			log.Printf("backup_restore: decode failed: %v", err)
			return
		}
		log.Printf("backup_restore: starting run=%d server=%s sub=%s", rcmd.RunID, rcmd.ServerUUID, rcmd.SubServer)
		// RunRestore holds the server's node_busy interlock itself, once it has
		// claimed the server (caught live on the testbed: without it the
		// reconciler restarted the server mid-restore).
		RunRestore(ctx, rdb, storage, dm, rcmd)

	case "install_mod":
		runInstallMod(ctx, rdb, storage, payload)
	case "remove_mod":
		runRemoveMod(ctx, rdb, storage, payload)

	case "update_server_version":
		runUpdateServerVersion(ctx, rdb, dm, storage, cmd, payload)
	case "copy_sub_server":
		runCopySubServer(ctx, rdb, storage, func(uuid string) bool { return dm != nil && containerRunning(dm, uuid) }, payload)

	default:
		log.Printf("Unknown action: %s", cmd.Action)
	}
}

// busyStatusTTL is the lifetime of one busy marker. It is refreshed at a third
// of this, so the marker survives as long as the work does, and it expires on
// its own if the node dies mid-operation rather than pinning the server down
// forever.
const busyStatusTTL = 30 * time.Second

// holdBusyStatus holds the node's reconciler off a server while this node works
// on its files, and reports the reason to the panel. Released via the returned
// func.
//
// Callers stop a possibly-RUNNING container and then do long work on it. Without
// this the reconciler sees a container that is not running while desired_state
// is still "online", calls that a crash, and starts it again in the middle of
// the work - against half-installed JARs, or a directory being moved out from
// under it.
//
// TWO keys, because they are two different things and the first cannot do the
// second's job:
//
//   - the status key is a report for the panel. It is a one-shot mailbox: Core's
//     status watcher GETs it and DELETEs it every 5 seconds. Anything written
//     there is gone within 5s however often it is refreshed. Writing the reason
//     there is still right (the panel shows "installing"), it just cannot be the
//     interlock.
//   - the node_busy key is the interlock. Nothing else reads or drains it, so it
//     holds for exactly as long as this node keeps it alive. reconciler.go's
//     isNodeBusy is the only consumer.
//
// This was learned the hard way: the first version of this helper wrote only the
// status key, and a live reinstall showed the key alternating between the value
// and absent - with the reconciler logging "restarting crashed container" in one
// of the gaps.
//
// ttl is a parameter only so the tests can drive the refresh loop; every caller
// passes busyStatusTTL.
// applyMovedDiskLimit applies the limit a move command carried, once the
// server's directory is on this node. A Core that predates the field sends
// none (sent nil), and that means "not told", not "unlimited": that case keeps
// whatever this node already knew instead of clearing it. An explicit 0 is
// unlimited. grace is the disk grace the server held on its source, empty
// when Core sent none.
func applyMovedDiskLimit(ctx context.Context, rdb *redis.Client, quota *QuotaSet, serverDir, uuid string, sent *int64, grace string) {
	if serverDir == "" {
		return
	}
	if _, err := os.Stat(serverDir); err != nil {
		return
	}
	limitMB := loadDiskLimit(ctx, rdb, uuid)
	if sent != nil {
		limitMB = *sent
	}
	adoptMovedDiskGrace(ctx, rdb, uuid, limitMB, grace)
	applyDiskLimit(ctx, rdb, quota, uuid, limitMB)
}

// sentDiskLimit is the config.docker.diskLimit a move command carried, nil
// when it carried none. NodeCommand's int64 cannot tell an absent field (an
// older Core) from Core's explicit 0 (unlimited), and a stale cached cap
// filled that 0 in.
func sentDiskLimit(payload string) *int64 {
	var p struct {
		Config struct {
			Docker struct {
				DiskLimit *int64 `json:"diskLimit"`
			} `json:"docker"`
		} `json:"config"`
	}
	if json.Unmarshal([]byte(payload), &p) != nil {
		return nil
	}
	return p.Config.Docker.DiskLimit
}

// discardIfDeleted removes what an install wrote after its server was deleted
// under it, and reports whether it did. The installer recreates the directory
// the delete had just removed; left there it would hold disk for a server that
// no longer exists.
func discardIfDeleted(uuid, serverPath string) bool {
	if !serverDeleted(uuid) {
		return false
	}
	log.Printf("install for %s finished after the server was deleted; discarding what it wrote", uuid)
	if serverPath != "" {
		os.RemoveAll(serverPath)
	}
	return true
}

func holdBusyStatus(rdb *redis.Client, uuid, status string, ttl time.Duration) func(final string) {
	statusKey := fmt.Sprintf("dylaris:server:%s:status", uuid)
	busyKey := nodeBusyKey(uuid)
	ctx := context.Background()
	write := func() {
		rdb.Set(ctx, busyKey, status, ttl)
		rdb.Set(ctx, statusKey, status, ttl)
	}
	write()
	done, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		t := time.NewTicker(ttl / 3)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				write()
			}
		}
	}()
	// final is the command's terminal status ("" writes none). It is written
	// here, after the refresher has stopped: a caller that wrote it before the
	// release had it overwritten by a refresh landing in between, and a server
	// left stopped then stayed "installing" for good. Once only, so the
	// deferred release("") after an explicit one is a no-op.
	var once sync.Once
	return func(final string) {
		once.Do(func() {
			close(done)
			// A refresh already past the select would otherwise land after the Del
			// and leave node_busy up for a TTL with nothing behind it.
			<-stopped
			if final != "" {
				rdb.Set(ctx, statusKey, final, 30*time.Second)
			}
			// The interlock is dropped immediately so the reconciler can resume
			// looking after this server.
			rdb.Del(ctx, busyKey)
		})
	}
}

// announceStopping reports "stopping" for gracefulStop, unless a busy hold
// (restore, install, move) is reporting its own status: the hold rewrites it
// every ttl/3, so a "stopping" here took turns with it and the panel
// alternated restarting -> stopping -> restarting until the work ended.
func announceStopping(ctx context.Context, rdb *redis.Client, uuid string) {
	if isNodeBusy(ctx, rdb, uuid) {
		return
	}
	rdb.Set(ctx, fmt.Sprintf("dylaris:server:%s:status", uuid), "stopping", 30*time.Second)
}

// statusAfterFailedStop is the status a command reports when it gave up because
// its stop failed: "online" for a server Docker still shows running, rather than
// the "stopped" (or the busy hold's "installing") it would otherwise leave.
func statusAfterFailedStop(dm *DockerManager, uuid string) string {
	if containerRunning(dm, uuid) {
		return "online"
	}
	return "stopped"
}

// refuseSwitch lands a switch given up before the container was touched: the
// old sub-server is still the one running, so its status is not "stopped".
func refuseSwitch(ctx context.Context, rdb *redis.Client, dm *DockerManager, uuid, target, previous, reason string) {
	rdb.Set(ctx, fmt.Sprintf("dylaris:server:%s:status", uuid), statusAfterFailedStop(dm, uuid), 30*time.Second)
	reportSwitchFailed(ctx, rdb, uuid, target, previous, reason)
}

// reportSwitchFailed tells Core a switch did not happen, so it can put its
// active_sub_server back: Core writes it before dispatching. Same shape as
// reportCopyFailed, under the prefix the node's ACL already grants; an older
// Core ignores the key until it expires.
//
// The report lives at least as long as Core's switch_undo record: one that
// expired unread (Core down for longer than five minutes) left that record
// pending until its own TTL, and Core refused setup, reinstall, version move
// and copy meanwhile. An older Core writes no record, so five minutes as before.
func reportSwitchFailed(ctx context.Context, rdb *redis.Client, uuid, target, previous, reason string) {
	b, err := json.Marshal(map[string]string{"target": target, "previous": previous, "reason": reason})
	if err != nil {
		return
	}
	rdb.Set(ctx, fmt.Sprintf("dylaris:server:%s:switch_failed", uuid), b, reportTTL(ctx, rdb, switchUndoKey(uuid), 5*time.Minute))
}

// reportRefusedStatus is the status write of a setup or reinstall refused
// before it took its busy hold. Core wrote "installing" when it sent the
// command, and nothing else lands it: a backup holds no busy key, and a
// stopped server is not tracked by the stats collector. A restore or version
// move that holds one reports its own status, so this one stays out of it.
//
// idle is the status of a server that is not running: "stopped", or for a
// setup setupIdleStatus.
func reportRefusedStatus(ctx context.Context, rdb *redis.Client, dm *DockerManager, uuid, idle string) {
	if isNodeBusy(ctx, rdb, uuid) {
		return
	}
	status := idle
	if dm != nil && containerRunning(dm, uuid) {
		status = "online"
	}
	rdb.Set(ctx, fmt.Sprintf("dylaris:server:%s:status", uuid), status, 30*time.Second)
}

// setupIdleStatus is the status a setup leaves on a server it did not start.
// "pending_setup" while no setup ever completed on it (no .active_server, or
// the create has not even made its directory): "stopped" there made the panel
// offer Start on a server with no software, and Core treated the retry as a
// change to an existing server rather than its first setup.
func setupIdleStatus(serverDir string) string {
	if serverDir == "" {
		return "stopped"
	}
	if _, err := readServerRootFile(serverDir, ".active_server"); errors.Is(err, fs.ErrNotExist) {
		return "pending_setup"
	}
	return "stopped"
}

// saveAllMinUptime is how long a container must have run before a stop sends
// save-all ahead of "stop"; see gracefulStop.
const saveAllMinUptime = time.Minute

// gracefulStopWait is how long gracefulStop gives the JVM to exit before it
// forces the stop; a variable so a test need not sit through it.
var gracefulStopWait = 30 * time.Second

// justStarted reports whether the container started less than saveAllMinUptime
// ago. An unreadable start time counts as not just started, which keeps the
// save.
func justStarted(st *container.State, now time.Time) bool {
	if st == nil {
		return false
	}
	started, err := time.Parse(time.RFC3339Nano, st.StartedAt)
	if err != nil {
		return false
	}
	return now.Sub(started) < saveAllMinUptime
}

// gracefulStop sends save-all and stop commands via the Redis stdin queue,
// waits for the container to exit, and falls back to docker stop if needed.
//
// It returns an error when it could not stop a running server: the inspect
// failed for another reason than "no such container", the container is
// another node's, or the forced stop failed. Read as "not running", a stop then
// reported "stopped" for a server that went on running. Every caller that goes
// on to touch the server's files must abort on it.
func gracefulStop(rdb *redis.Client, uuid string, dm *DockerManager) error {
	ctx := context.Background()
	inputKey := fmt.Sprintf("dylaris:server:%s:input", uuid)
	stopKey := fmt.Sprintf("dylaris:server:%s:stop-requested", uuid)
	mcName := fmt.Sprintf("mc_%s", uuid)

	// Check if container is running
	info, err := dm.cli.ContainerInspect(ctx, mcName)
	if err != nil && !client.IsErrNotFound(err) {
		return fmt.Errorf("inspect %s: %w", mcName, err)
	}
	if err != nil || !info.State.Running {
		log.Printf("Server %s container not running, skipping graceful stop", uuid)
		return nil
	}
	// Another node's server on a shared Docker daemon (see foreignContainer):
	// the console stop below would reach it by uuid just as the docker stop would.
	if info.Config != nil && !ownsContainer(info.Config.Labels, nodeIdentities(nodeSecretDir)) {
		return fmt.Errorf("%s belongs to node %s on this Docker daemon, not stopping it", mcName, info.Config.Labels[ownerLabel])
	}

	// Before the stop: the reconciler ticks while it runs. See nodeStops.
	nodeStops.Store(uuid, time.Now())

	// Set stop flag so log-shipper knows not to restart Java
	rdb.Set(ctx, stopKey, "1", 120*time.Second)
	// And drop it once the container is down. The log-shipper deletes it when
	// Java exits, but not when it is killed with the container (a stop that
	// had to be forced), and the flag also holds the stats collector's status
	// writes (statusWriteHeld): left behind, the next start would sit on
	// "starting" until the TTL ran out.
	//
	// :input goes too once the container is known down: a save-all and stop no
	// log-shipper read (it could not reach Redis) stayed queued, and the next
	// container's shipper fed them to the booting JVM, which stopped itself and
	// was held down as stopped_by_server.
	defer func() {
		cInfo, cErr := dm.cli.ContainerInspect(ctx, mcName)
		if cErr != nil || cInfo.State == nil || !cInfo.State.Running {
			rdb.Del(ctx, stopKey)
		} else {
			// The stop did not take: a later stop of this run is not the node's.
			nodeStops.Delete(uuid)
		}
		if client.IsErrNotFound(cErr) || (cErr == nil && (cInfo.State == nil || !cInfo.State.Running)) {
			rdb.Del(ctx, inputKey)
		}
	}()

	// Announce "stopping" BEFORE the wait, not after it. Every caller used to
	// publish only the final status, and this function takes 5-15s on a real
	// server (3s for save-all, then up to 30s waiting for the JVM to exit). So
	// for that whole window the platform still claimed the server was online:
	// the panel showed it green, and the gateway edge - which renders the player
	// MOTD from this status - told players the NODE was offline, because the MC
	// container's tunnel had already gone while the status had not moved.
	//
	// Callers overwrite this with the outcome (stopped / starting) as before.
	announceStopping(ctx, rdb, uuid)

	// Before save-all: it and the stop's own save write the world, which a
	// backup walking the tree would archive half-written.
	stopSub := ""
	if info.Config != nil {
		if s := strings.TrimPrefix(info.Config.WorkingDir, "/data/"); s != info.Config.WorkingDir {
			stopSub = s
		}
	}
	stoppingDuringBackup(uuid, stopSub)

	// save-all first, so a stop that has to be forced below still left a save
	// behind. Not for a container that only just started: its world may not be
	// loaded yet, the command then fails ("getLevel() is null", seen when a
	// resource change landed in the same second as "Done"), and there is
	// nothing unsaved anyway. "stop" saves every world itself.
	if !justStarted(info.State, time.Now()) {
		log.Printf("Server %s: sending save-all...", uuid)
		rdb.RPush(ctx, inputKey, "save-all")
		time.Sleep(3 * time.Second)
	}

	// Send stop - or "end" to a BungeeCord/Waterfall proxy, which does not know
	// "stop" and would otherwise wait out the 30s below and the Docker kill.
	stopCmd := "stop"
	if info.Config != nil {
		if sub := strings.TrimPrefix(info.Config.WorkingDir, "/data/"); sub != info.Config.WorkingDir {
			stopCmd = consoleStopCommand(dm.resolveLocalServerPath(uuid), sub)
		}
	}
	log.Printf("Server %s: sending %s...", uuid, stopCmd)
	rdb.RPush(ctx, inputKey, stopCmd)

	// Wait for container to exit (max 30s)
	deadline := time.Now().Add(gracefulStopWait)
	for time.Now().Before(deadline) {
		// Only an answer counts as stopped: a failed inspect (daemon busy or
		// restarting) says nothing, and read as "stopped" it let callers copy
		// and delete a tree the JVM was still writing.
		cInfo, cErr := dm.cli.ContainerInspect(ctx, mcName)
		if client.IsErrNotFound(cErr) || (cErr == nil && (cInfo.State == nil || !cInfo.State.Running)) {
			log.Printf("Server %s: container stopped gracefully", uuid)
			return nil
		}
		time.Sleep(1 * time.Second)
	}

	// Fallback: force stop
	log.Printf("Server %s: didn't stop gracefully, forcing...", uuid)
	if err := dm.PowerAction(uuid, "stop"); err != nil && !client.IsErrNotFound(err) {
		return err
	}
	return nil
}
