package services

import (
	"context"
	"dylaris-core/pkg/leader"
	"dylaris-core/store"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

// Traffic metering keys (written by the edge + beam relay, read here).
//
//	dylaris:traffic:edge:{serverUUID}   HASH {rx,tx}   monotonic player bytes
//	dylaris:traffic:relay:{serverUUID}  HASH {up,down}  monotonic filebrowser bytes
//
// Each writer flushes positive DELTAS via HINCRBY, so the Redis value is the
// cumulative byte count for that server (across edge restarts and multiple
// edges). The aggregator stores the last value it has already billed in
//
//	dylaris:traffic:agg:seen:{kind}:{serverUUID}
//
// and adds (current - seen) to the tenant's monthly row, so it is idempotent and
// loss-tolerant: a tick that fails to write the DB simply leaves `seen` untouched
// and re-reads the same delta next tick.
const (
	trafficEdgePrefix  = "dylaris:traffic:edge:"
	trafficRelayPrefix = "dylaris:traffic:relay:"
	trafficSeenPrefix  = "dylaris:traffic:agg:seen:"
	trafficSeenTTL     = 30 * 24 * time.Hour
	trafficScanCount   = 200

	// Counter subjects for route-only addresses carry this infix. It lives
	// under the edge prefix rather than beside it so the edge's existing Redis
	// ACL grant covers it - see subjectOwners.
	trafficOwnerSubjectPrefix = "owner:"

	// Region seen keys hang off the subject's own seen key. '#' separates them
	// because a SUBJECT may contain ':' ("owner:<id>") and a region may not -
	// see meterRegion on the edge, which strips everything outside [a-z0-9-].
	trafficRegionSeenSep = "#"

	// The voice subset's markers: dylaris:traffic:agg:seen:voice:<subject>#<region>.
	// Its own kind segment, so they never collide with the edge region markers
	// they sit beside.
	trafficVoiceSeenKind = "voice"
	// Same for the Bedrock subset: ...:seen:bedrock:<subject>#<region>.
	trafficBedrockSeenKind = "bedrock"

	// Marks that a subject has been through region initialisation once.
	//
	// Without it "this region has no marker" cannot be told apart from "this
	// SUBJECT has no markers", and the two need opposite handling: the first is
	// a region that has just started carrying traffic and must be billed, the
	// second is a subject that predates region tracking and must be seeded.
	// Asking the subject-level question per region silently dropped the first
	// delta of every region that appeared later - the breakdown then under-counts
	// the total it is supposed to break down, permanently.
	trafficRegionInitPrefix = "dylaris:traffic:agg:rinit:"

	// Where bytes go when the edge that wrote them did not say. It is a named
	// region rather than a dropped one: they are real bytes, they are in the
	// billing total, and a breakdown that quietly omitted them would not add up
	// to the number the tenant is charged on.
	regionUnknown = "unknown"
)

// TrafficAggregator turns the per-server byte counters edges + relays publish to
// Redis into per-tenant monthly rows in traffic_usage. Leader-gated (one Core
// bills) and BYON-gated (no tenants = nothing to meter), so it is a no-op in
// solo/hoster mode.
type TrafficAggregator struct {
	store         store.Store
	redis         *redis.Client
	flags         *FeatureFlags
	leader        leader.Election
	interval      time.Duration
	gatewayRemote func() (remote, known bool)
	// suspendGrace is what PublishBeamIssuers needs when a managed tenant's
	// throttle flips; the same value the issuer reconciler runs with.
	suspendGrace time.Duration
	// dbSeen is the marker table as of the start of the running tick. Only
	// runOnce's goroutine touches it.
	dbSeen map[string]int64
	// mail sends a traffic notice to a tenant; a field so tests can watch it.
	mail func(userID, subject, body string)
}

func NewTrafficAggregator(st store.Store, r *redis.Client, flags *FeatureFlags) *TrafficAggregator {
	a := &TrafficAggregator{store: st, redis: r, flags: flags, interval: 60 * time.Second}
	// Off the tick: a mail server that hangs must not hold up the throttles
	// and releases of every tenant after this one. The notice is already
	// claimed, so the mail goes out once whether or not it is slow.
	a.mail = func(userID, subject, body string) { go a.sendNoticeMail(userID, subject, body) }
	return a
}

// SetLeader wires the leader-election gate. Call once at boot.
func (a *TrafficAggregator) SetLeader(l leader.Election) { a.leader = l }

// SetGatewayRemote wires the gateway provider mode: unless it is known and
// local, the gateway work idles (there is no local gateway state to read).
func (a *TrafficAggregator) SetGatewayRemote(fn func() (remote, known bool)) { a.gatewayRemote = fn }

// SetSuspendGrace wires the grace the beam issuer records are published with.
func (a *TrafficAggregator) SetSuspendGrace(d time.Duration) { a.suspendGrace = d }

func (a *TrafficAggregator) Start(ctx context.Context) {
	if a.redis == nil {
		return
	}
	log.Println("Traffic Aggregator started (BYON metering)")
	ticker := time.NewTicker(a.interval)
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if a.leader != nil && !a.leader.IsLeader() {
					continue
				}
				a.runOnce(ctx)
			}
		}
	}()
}

// trafficAcc accumulates one tenant's new bytes within a single tick.
type trafficAcc struct {
	edge  int64
	relay int64
	// byRegion splits the same bytes by (region, kind, product). Per kind it sums
	// to the matching total above, so the breakdown always adds up to the bill; a
	// producer that did not tag contributes to regionUnknown rather than
	// vanishing from the split.
	byRegion map[breakdownCell]int64
	// voiceByRegion is the part of byRegion that was voice chat (kind edge
	// only). A SUBSET: the same bytes are already in byRegion and in edge, and
	// per subject and region it never exceeds what byRegion billed there.
	voiceByRegion map[breakdownCell]int64
	// bedrockByRegion is the same kind of subset for Bedrock joins (brx:/btx:).
	// Voice and Bedrock are disjoint field families, so they never overlap.
	bedrockByRegion map[breakdownCell]int64
}

// breakdownCell is one cell of the breakdown: where the bytes moved, which
// component moved them, and which product they belong to. Player traffic and
// data traffic are priced and capped separately, so they cannot share a cell;
// the product cannot either, or one product's bytes are attributed to the other
// by the upsert.
type breakdownCell struct {
	region  string
	kind    string
	product string
}

// trafficProductOf reads the product off the counter's SUBJECT.
//
// The subject already carries it and no producer had to be changed: Core writes
// an "owner:<userID>" subject for a route-only address, because a route-only
// tenant has no server of ours to key on, and a bare server UUID for a server
// running on a machine the tenant owns. Anything else is a shape this does not
// know, and it says so rather than guessing - those bytes are still in the
// billing total.
//
// Note what this means for data traffic: the beam relay only ever meters a
// server UUID, so relay bytes are BYON by construction. A route-only customer
// runs their own server and never touches beam, so an empty route-only cell for
// file transfers is correct rather than missing.
func trafficProductOf(subject string) string {
	if strings.HasPrefix(subject, trafficOwnerSubjectPrefix) {
		return store.TrafficProductRoute
	}
	if subject != "" {
		return store.TrafficProductBYON
	}
	return store.TrafficProductUnknown
}

// seenUpdate is a marker write that commits with the tenant's usage.
type seenUpdate struct {
	key string
	val int64
}

var errMarkerNotANumber = errors.New("marker is not a number")

// marker returns the counter value already billed under key, for a counter
// that now stands at current; found is false when nothing was ever billed.
//
// A marker commits to the table with the usage it stands for, and is mirrored
// to Redis afterwards for a Core one release older, which reads only Redis.
// While such a Core can still take over (a rollback, the other replica during
// an update) either copy may be the newer one:
//
//	the mirror write failed, or Core died before it   table is ahead
//	an older Core billed since                        Redis is ahead
//	Redis lost its data                               only the table has it
//
// A counter only grows, so the truth is the larger of the two - as long as it
// is not past the counter itself. A copy above current belongs to a counter
// that has since been reset and says nothing about this one. If both are
// above, the larger is returned and the caller's reset rule applies.
func (a *TrafficAggregator) marker(ctx context.Context, key string, current int64) (val int64, found bool, err error) {
	table, inTable := a.dbSeen[key]
	raw, err := a.redis.Get(ctx, key).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return 0, false, err
	}
	inRedis := err == nil
	var mirror int64
	if inRedis {
		if mirror, err = strconv.ParseInt(raw, 10, 64); err != nil {
			if !inTable {
				return 0, false, fmt.Errorf("%w: %q", errMarkerNotANumber, raw)
			}
			inRedis = false // the table knows; a broken mirror is rewritten after the tick
		}
	}
	switch {
	case !inTable && !inRedis:
		return 0, false, nil
	case !inRedis:
		return table, true, nil
	case !inTable:
		return mirror, true, nil
	}
	lo, hi := min(table, mirror), max(table, mirror)
	if hi > current && lo <= current {
		return lo, true, nil
	}
	return hi, true, nil
}

func (a *TrafficAggregator) runOnce(ctx context.Context) {
	if LocalGatewayErr(a.gatewayRemote) != nil {
		return
	}
	if !a.flags.IsTenancyEnabled(ctx) {
		// No tenants to bill. What moves meanwhile is not charged later either,
		// so the markers follow the counters - but only while the flags are
		// known to be off: a settings table that cannot be read leaves the bytes due.
		if !a.flags.RouteOnlyOwnershipInForce(ctx) {
			a.seedAll(ctx)
		}
		return
	}
	owners, err := a.subjectOwners()
	if err != nil {
		logErrf("traffic-aggregator", "tenant lookup: %v", err)
		return
	}
	if len(owners) == 0 {
		return
	}

	// Without the markers there is no telling what was billed, and reading
	// "unknown" as "nothing" bills every counter's whole life again.
	seen, err := a.store.LoadTrafficSeen()
	if err != nil {
		logErrf("traffic-aggregator", "loading markers: %v; tick skipped", err)
		return
	}
	a.dbSeen = seen

	perTenant := map[string]*trafficAcc{}
	tenantSeen := map[string][]seenUpdate{}

	a.collect(ctx, trafficEdgePrefix, owners, perTenant, tenantSeen, store.TrafficKindEdge)
	a.collect(ctx, trafficRelayPrefix, owners, perTenant, tenantSeen, store.TrafficKindRelay)

	period := monthStartUTC(time.Now())
	for tenant, acc := range perTenant {
		// One transaction per tenant: the total, the region cells and their
		// voice subsets. Overage is billed off the region cells, so a cell
		// that failed while the total landed was traffic never billed. Now the
		// tick lands whole or not at all, and only then do the markers move;
		// a failure leaves them, so the same delta is retried next tick.
		cells := make([]store.TrafficTickCell, 0, len(acc.byRegion))
		for rk, bytes := range acc.byRegion {
			cells = append(cells, store.TrafficTickCell{Region: rk.region, Kind: rk.kind, Product: rk.product,
				Bytes: bytes, Voice: acc.voiceByRegion[rk], Bedrock: acc.bedrockByRegion[rk]})
		}
		// A subset cell with no total of its own (a region seeded this tick).
		orphans := map[breakdownCell]store.TrafficTickCell{}
		for rk, voice := range acc.voiceByRegion {
			if _, ok := acc.byRegion[rk]; !ok {
				c := orphans[rk]
				c.Region, c.Kind, c.Product, c.Voice = rk.region, rk.kind, rk.product, voice
				orphans[rk] = c
			}
		}
		for rk, bedrock := range acc.bedrockByRegion {
			if _, ok := acc.byRegion[rk]; !ok {
				c := orphans[rk]
				c.Region, c.Kind, c.Product, c.Bedrock = rk.region, rk.kind, rk.product, bedrock
				orphans[rk] = c
			}
		}
		for _, c := range orphans {
			cells = append(cells, c)
		}
		markers := make([]store.TrafficSeen, 0, len(tenantSeen[tenant]))
		for _, su := range tenantSeen[tenant] {
			markers = append(markers, store.TrafficSeen{Key: su.key, Val: su.val})
		}
		if err := a.store.AddTrafficTick(tenant, period, acc.edge, acc.relay, cells, markers); err != nil {
			logErrf("traffic-aggregator", "add usage for %s: %v", tenant, err)
			continue
		}
		// The markers are committed. The copy in Redis is for a Core one
		// release older taking over again (a rollback, or the other replica
		// mid-deploy): it reads only these. Nothing here depends on it, so a
		// failure is logged and no more. Remove once no such Core can run.
		pipe := a.redis.Pipeline()
		for _, su := range tenantSeen[tenant] {
			pipe.Set(ctx, su.key, su.val, trafficSeenTTL)
		}
		if _, err := pipe.Exec(ctx); err != nil {
			logErrf("traffic-aggregator", "legacy markers for %s: %v", tenant, err)
		}
	}

	// ponytail: one DELETE per tick over a table of a few rows per subject;
	// move to an hourly pass if the table ever grows large.
	if _, err := a.store.PruneTrafficSeen(time.Now().Add(-trafficSeenTTL)); err != nil {
		logErrf("traffic-aggregator", "pruning markers: %v", err)
	}

	a.evaluateDataThrottle(ctx, owners)

	// Deliberately NOT the widened map: this walks tenants who own SERVERS, and
	// a route-only tenant has no backups to snapshot. Passing them in would
	// write a zero-byte storage row for an account that never had one.
	serverOwners, err := a.store.TenantServerOwners()
	if err != nil {
		logErrf("traffic-aggregator", "server owner lookup for backup snapshot: %v", err)
		return
	}
	a.snapshotBackupStorage(serverOwners, period)
}

// snapshotBackupStorage overwrites each tenant's R2 backup-storage gauge for the
// period. Unlike traffic (a cumulative flow), storage is a current total, so it
// is set, not added — and tenants whose backups dropped to 0 are explicitly
// reset, which is why every known tenant is written, not just those with backups.
func (a *TrafficAggregator) snapshotBackupStorage(owners map[string]string, period time.Time) {
	byTenant, err := a.store.TenantBackupBytes()
	if err != nil {
		logErrf("traffic-aggregator", "backup storage lookup: %v", err)
		return
	}
	// Union of tenants that own a server and tenants that still hold backups
	// (a tenant can keep backups after deleting every server).
	tenants := map[string]struct{}{}
	for _, tenant := range owners {
		tenants[tenant] = struct{}{}
	}
	for tenant := range byTenant {
		tenants[tenant] = struct{}{}
	}
	for tenant := range tenants {
		if err := a.store.SetTrafficBackupBytes(tenant, period, byTenant[tenant]); err != nil {
			logErrf("traffic-aggregator", "set backup bytes for %s: %v", tenant, err)
		}
	}
}

// subjectOwners maps every counter SUBJECT the edges write to the tenant it
// belongs to.
//
// Two kinds share one namespace, because they share one Redis key prefix (the
// edge's ACL grants exactly dylaris:traffic:edge:*, so route-only could not get
// a prefix of its own without a re-provisioned ACL):
//
//	<serverUUID>      a managed server on a tenant-owned node
//	owner:<userID>    a route-only address, which has no server at all
//
// Route-only used to be absent from this map because it was absent from the
// EDGE too: Core writes server_uuid:"" for those routes, metering keyed on the
// server, and the whole product's traffic reached no counter. Adding the
// counter without adding it here would have been the same defect one layer up.
//
// A subject that resolves to nothing is skipped by collect, which is what keeps
// a stale counter for a deleted server or a removed route from inventing a row.
func (a *TrafficAggregator) subjectOwners() (map[string]string, error) {
	servers, err := a.store.TenantServerOwners()
	if err != nil {
		return nil, err
	}
	// COPIED, never extended in place. runOnce asks TenantServerOwners a second
	// time for the backup snapshot precisely because that one must see servers
	// only; writing the route-only subjects into the map it returned would hand
	// them to it anyway the moment the store hands back a shared or cached map.
	owners := make(map[string]string, len(servers))
	for k, v := range servers {
		owners[k] = v
	}
	routes, err := a.store.ListCoreLinkRoutes()
	if err != nil {
		return nil, err
	}
	for _, r := range routes {
		if r.OwnerID == "" {
			continue
		}
		owners[trafficOwnerSubjectPrefix+r.OwnerID] = r.OwnerID
	}
	// A route-only voice port meters under a subject of its own (see
	// LinkRouteVoiceSubject). A released port's last bytes go unbilled, as for
	// a server's.
	voice, err := a.store.ListLinkRouteVoice()
	if err != nil {
		return nil, err
	}
	for _, v := range voice {
		if v.OwnerID != "" {
			owners[LinkRouteVoiceSubject(v.OwnerID, v.Domain)] = v.OwnerID
		}
	}
	// A managed-gateway tenant's beam sessions through our relay meter under
	// relay:owner:<id> (the relay knows the issuer's owner, not a server of
	// ours). Without this they were skipped, and the shared pool missed them.
	// Every owner with a key row, revoked or not: a rotation's last bytes are
	// still theirs.
	issuers, err := a.store.ListBeamIssuerOwners()
	if err != nil {
		return nil, err
	}
	for _, id := range issuers {
		if id != "" {
			owners[trafficOwnerSubjectPrefix+id] = id
		}
	}
	return owners, nil
}

// collect scans one counter family, attributes each subject's new bytes to its
// tenant, and records the matching `seen` advance (applied later, after the DB
// write succeeds).
func (a *TrafficAggregator) collect(ctx context.Context, prefix string, owners map[string]string, perTenant map[string]*trafficAcc, tenantSeen map[string][]seenUpdate, kind string) {
	isEdge := kind == store.TrafficKindEdge
	// SCAN may return a key more than once in one pass; the markers only move
	// after the DB write, so a repeat would bill its delta twice.
	handled := map[string]struct{}{}
	var cursor uint64
	for {
		keys, next, err := a.redis.Scan(ctx, cursor, prefix+"*", trafficScanCount).Result()
		if err != nil {
			logErrf("traffic-aggregator", "scan %s: %v", prefix, err)
			return
		}
		for _, key := range keys {
			if _, dup := handled[key]; dup {
				continue
			}
			handled[key] = struct{}{}
			subject := strings.TrimPrefix(key, prefix)
			tenant, ok := owners[subject]
			if !ok {
				continue // platform server, deleted route, or unknown — not billed
			}
			fields, err := a.redis.HGetAll(ctx, key).Result()
			if err != nil {
				continue
			}
			current := sumByteFields(fields)
			seenKey := trafficSeenPrefix + kind + ":" + subject
			// Only a key that is not there is zero. Any other failure read as
			// 0 billed the counter's whole life - months, for a busy server -
			// into this month a second time.
			last, _, err := a.marker(ctx, seenKey, current)
			if errors.Is(err, errMarkerNotANumber) {
				// Nothing but this loop writes it, so a value that is not a
				// number cannot say what was billed. Skipping it would bill
				// this subject never again; it starts over from here.
				logErrf("traffic-aggregator", "%s: %v; restarted from the current %d", seenKey, err, current)
				if err := a.store.SetTrafficSeen(seenKey, current); err != nil {
					logErrf("traffic-aggregator", "restarting %s: %v", seenKey, err)
					continue
				}
				a.redis.Set(ctx, seenKey, current, trafficSeenTTL)
				continue
			}
			if err != nil {
				logErrf("traffic-aggregator", "reading %s: %v; skipped this tick", seenKey, err)
				continue
			}
			delta := current - last
			if delta < 0 {
				delta = current // counter reset (key expired then recreated)
			}
			if delta <= 0 {
				continue
			}
			acc := perTenant[tenant]
			if acc == nil {
				acc = &trafficAcc{byRegion: map[breakdownCell]int64{}}
				perTenant[tenant] = acc
			}
			if isEdge {
				acc.edge += delta
			} else {
				acc.relay += delta
			}
			// Both kinds are split. The beam relay carries a customer's file
			// transfers and is region-aware in its own right, so leaving it out
			// would put a US customer's data traffic nowhere - which is the
			// cross-region case the split exists for.
			a.collectRegions(ctx, subject, kind, trafficProductOf(subject), fields, last > 0, acc, tenantSeen, tenant)
			tenantSeen[tenant] = append(tenantSeen[tenant], seenUpdate{key: seenKey, val: current})
		}
		cursor = next
		if cursor == 0 {
			break
		}
	}
}

// seedAll seeds every subject a tenant would be billed for.
func (a *TrafficAggregator) seedAll(ctx context.Context) {
	owners, err := a.subjectOwners()
	if err != nil {
		logErrf("traffic-aggregator", "tenant lookup: %v", err)
		return
	}
	for subject := range owners {
		if err := SeedTrafficMarkers(ctx, a.store, a.redis, subject); err != nil {
			logErrf("traffic-aggregator", "seeding %s: %v", subject, err)
		}
	}
}

// SeedTrafficMarkers records everything a server's counters hold so far as
// already billed: the total, region, init and voice/Bedrock subset markers of
// both kinds, as collect would after a tick. Called before a server on a
// platform node moves onto a node a tenant owns: its counters carry the
// platform-era bytes nobody billed, and with no marker the first tick after the
// move billed the counter's whole life.
func SeedTrafficMarkers(ctx context.Context, st store.Store, rdb *redis.Client, subject string) error {
	var seeds []store.TrafficSeen
	for _, c := range []struct{ prefix, kind string }{
		{trafficEdgePrefix, store.TrafficKindEdge},
		{trafficRelayPrefix, store.TrafficKindRelay},
	} {
		fields, err := rdb.HGetAll(ctx, c.prefix+subject).Result()
		if err != nil {
			return fmt.Errorf("read %s counter: %w", c.kind, err)
		}
		seenKey := trafficSeenPrefix + c.kind + ":" + subject
		seeds = append(seeds,
			store.TrafficSeen{Key: seenKey, Val: sumByteFields(fields)},
			store.TrafficSeen{Key: trafficRegionInitPrefix + c.kind + ":" + subject, Val: 1})
		for region, v := range regionBytes(fields) {
			seeds = append(seeds, store.TrafficSeen{Key: seenKey + trafficRegionSeenSep + region, Val: v})
		}
		if c.kind != store.TrafficKindEdge {
			continue
		}
		for seenKind, totals := range map[string]map[string]int64{
			trafficVoiceSeenKind:   voiceRegionBytes(fields),
			trafficBedrockSeenKind: bedrockRegionBytes(fields),
		} {
			for region, v := range totals {
				seeds = append(seeds, store.TrafficSeen{Key: trafficSeenPrefix + seenKind + ":" + subject + trafficRegionSeenSep + region, Val: v})
			}
		}
	}
	for _, m := range seeds {
		if err := st.SetTrafficSeen(m.Key, m.Val); err != nil {
			return fmt.Errorf("seed %s: %w", m.Key, err)
		}
		// The mirror an older Core reads; the table is the truth for this one.
		rdb.Set(ctx, m.Key, m.Val, trafficSeenTTL)
	}
	return nil
}

// regionBytes splits a counter hash into per-region totals.
//
// An edge new enough to tag writes "rx:<region>" / "tx:<region>"; one that is
// not writes bare "rx" / "tx", and those land in regionUnknown. Both shapes can
// be present in the same hash at once - that is what a rolling edge upgrade
// looks like - and the sum across regions equals sumByteFields either way,
// which is the property the whole breakdown rests on.
func regionBytes(fields map[string]string) map[string]int64 {
	out := map[string]int64{}
	for name, v := range fields {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			continue
		}
		_, region, tagged := strings.Cut(name, ":")
		if !tagged || region == "" {
			region = regionUnknown
		}
		out[region] += n
	}
	return out
}

// voiceRegionBytes sums the voice fields of an edge counter per region:
// "vrx:<region>" (player to server) and "vtx:<region>" (server to player). The
// same fields are also summed by regionBytes, which is what keeps voice inside
// the player bytes; this only reads them out again as a subset. An empty
// region lands in regionUnknown, as it does in regionBytes, so both name the
// same cell.
func voiceRegionBytes(fields map[string]string) map[string]int64 {
	return subsetRegionBytes(dirBytesFor(fields, "vrx", "vtx"))
}

// bedrockRegionBytes is voiceRegionBytes for Bedrock joins: "brx:<region>" and
// "btx:<region>".
func bedrockRegionBytes(fields map[string]string) map[string]int64 {
	return subsetRegionBytes(dirBytesFor(fields, "brx", "btx"))
}

func subsetRegionBytes(dirs map[string][2]int64) map[string]int64 {
	out := map[string]int64{}
	for region, d := range dirs {
		out[region] += d[0] + d[1]
	}
	return out
}

// voiceDirBytes is voiceRegionBytes kept apart by direction: region to {rx, tx}.
func voiceDirBytes(fields map[string]string) map[string][2]int64 {
	return dirBytesFor(fields, "vrx", "vtx")
}

// dirBytesFor reads the "<rxName>:<region>" / "<txName>:<region>" fields of a
// counter hash: region to {rx, tx}. Other fields, including the plain rx:/tx:
// ones, are not touched.
func dirBytesFor(fields map[string]string, rxName, txName string) map[string][2]int64 {
	out := map[string][2]int64{}
	for name, v := range fields {
		dir, region, ok := strings.Cut(name, ":")
		if !ok || (dir != rxName && dir != txName) {
			continue
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			continue
		}
		if region == "" {
			region = regionUnknown
		}
		d := out[region]
		if dir == rxName {
			d[0] += n
		} else {
			d[1] += n
		}
		out[region] = d
	}
	return out
}

// collectRegions computes the per-region deltas for one counter.
//
// Two different absences look identical from a single region marker, and they
// need opposite handling:
//
//	the SUBJECT has never been split      seed, do not bill
//	this REGION has just started moving   bill it in full
//
// The first is a subject that was already being counted before this Core knew
// about regions: its region markers are missing because nobody was tracking
// them, and reading that as a delta would post the whole historical counter
// into the breakdown in one tick. The second is ordinary new traffic, and
// seeding it drops the first delta - which is what this used to do to every
// region that appeared after a subject was already counted, leaving the
// breakdown permanently short of the total it breaks down.
//
// trafficRegionInitPrefix is what separates them: it is per SUBJECT, so once a
// subject has been initialised a missing region marker can only mean the second
// case. hadTotalSeen only decides what initialisation DOES - seed a subject the
// aggregator already knew, bill one it is meeting for the first time, which is
// what the total does on the same tick.
func (a *TrafficAggregator) collectRegions(
	ctx context.Context,
	subject, kind, product string,
	fields map[string]string,
	hadTotalSeen bool,
	acc *trafficAcc,
	tenantSeen map[string][]seenUpdate,
	tenant string,
) {
	initKey := trafficRegionInitPrefix + kind + ":" + subject
	// The init marker is a flag, not a count: 1 once set.
	_, subjectKnown, err := a.marker(ctx, initKey, 1)
	if err != nil && !errors.Is(err, errMarkerNotANumber) {
		// Not knowing is not "never split": that would seed, and drop, the
		// first bytes of a new region. The regions are read next tick.
		return
	}
	// Deferred like every other marker, so a failed DB write leaves it unset and
	// the whole initialisation is retried next tick. Written on every read, not
	// only the first: the write renews its age, and an init marker that was pruned
	// would seed (drop) the next new region's bytes.
	tenantSeen[tenant] = append(tenantSeen[tenant], seenUpdate{key: initKey, val: 1})

	// What each region billed this tick, for the voice subset to stay under. A
	// region absent here was not read and is retried next tick, voice with it.
	billed := map[string]int64{}

	for region, current := range regionBytes(fields) {
		seenKey := trafficSeenPrefix + kind + ":" + subject + trafficRegionSeenSep + region
		last, found, err := a.marker(ctx, seenKey, current)
		if errors.Is(err, errMarkerNotANumber) {
			// As for the total: it cannot say what was billed, and skipping it
			// would leave this region unbilled for good. It starts over here.
			logErrf("traffic-aggregator", "%s: %v; restarted from the current %d", seenKey, err, current)
			billed[region] = 0
			tenantSeen[tenant] = append(tenantSeen[tenant], seenUpdate{key: seenKey, val: current})
			continue
		}
		if err != nil {
			continue
		}
		billed[region] = 0
		missing := !found
		if missing && !subjectKnown && hadTotalSeen {
			// Seeding this subject's history away, once. Only reachable while
			// the subject has never been split before.
			tenantSeen[tenant] = append(tenantSeen[tenant], seenUpdate{key: seenKey, val: current})
			continue
		}
		delta := current - last
		if delta < 0 {
			delta = current
		}
		// Rewritten on every read, moved or not: the write is what renews its
		// TTL. A quiet region whose hash another region keeps alive would
		// otherwise lose its marker after trafficSeenTTL and bill its whole
		// lifetime again, per region, which is what overage is charged on.
		tenantSeen[tenant] = append(tenantSeen[tenant], seenUpdate{key: seenKey, val: current})
		if delta <= 0 {
			continue
		}
		billed[region] = delta
		if acc.byRegion == nil {
			acc.byRegion = map[breakdownCell]int64{}
		}
		acc.byRegion[breakdownCell{region: region, kind: kind, product: product}] += delta
	}

	if kind == store.TrafficKindEdge {
		voiceDeltas := a.collectSubset(ctx, trafficVoiceSeenKind, voiceRegionBytes(fields), &acc.voiceByRegion, subject, product, billed, tenantSeen, tenant)
		// Bedrock is capped at what voice left of the region delta, so the two
		// subsets together never exceed the bytes billed there.
		room := make(map[string]int64, len(billed))
		for region, d := range billed {
			room[region] = max(0, d-voiceDeltas[region])
		}
		a.collectSubset(ctx, trafficBedrockSeenKind, bedrockRegionBytes(fields), &acc.bedrockByRegion, subject, product, room, tenantSeen, tenant)
	}
}

// collectSubset computes one subset (voice, Bedrock) of one edge counter's
// region deltas into *into, under the markers of seenKind.
//
// A missing marker bills in full: Core ships before any producer writes the
// fields, so there is no history to seed. The delta is capped at what the
// region itself billed this tick, which is what keeps a seeded region (billed 0)
// or any other skew from making the subset larger than the whole. The marker
// advances either way, so a capped remainder is dropped, never carried into a
// later tick.
func (a *TrafficAggregator) collectSubset(
	ctx context.Context,
	seenKind string,
	regionTotals map[string]int64,
	into *map[breakdownCell]int64,
	subject, product string,
	billed map[string]int64,
	tenantSeen map[string][]seenUpdate,
	tenant string,
) map[string]int64 {
	added := map[string]int64{}
	for region, current := range regionTotals {
		regionDelta, read := billed[region]
		if !read {
			continue // the region was not read this tick; neither is its voice
		}
		seenKey := trafficSeenPrefix + seenKind + ":" + subject + trafficRegionSeenSep + region
		last, _, err := a.marker(ctx, seenKey, current)
		if errors.Is(err, errMarkerNotANumber) {
			tenantSeen[tenant] = append(tenantSeen[tenant], seenUpdate{key: seenKey, val: current})
			continue
		}
		if err != nil {
			continue
		}
		delta := current - last
		if delta < 0 {
			delta = current // counter reset
		}
		if delta > regionDelta {
			delta = regionDelta
		}
		if delta > 0 {
			if *into == nil {
				*into = map[breakdownCell]int64{}
			}
			(*into)[breakdownCell{region: region, kind: store.TrafficKindEdge, product: product}] += delta
			added[region] = delta
		}
		// Rewritten on every read, unchanged or not: the write is what renews
		// its TTL. A marker left to expire while player bytes keep moving and
		// the subset stays flat would bill the counter's lifetime again.
		tenantSeen[tenant] = append(tenantSeen[tenant], seenUpdate{key: seenKey, val: current})
	}
	return added
}

// sumByteFields sums every numeric value in a counter hash (rx+tx, up+down),
// ignoring unparseable fields so an extra label never poisons the total.
func sumByteFields(fields map[string]string) int64 {
	var total int64
	for _, v := range fields {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			continue
		}
		total += n
	}
	return total
}

// monthStartUTC is the first instant of t's month in UTC — the billing-period key.
func monthStartUTC(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}
