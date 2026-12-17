package services

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"strconv"
	"time"

	"dylaris-core/store"

	"github.com/redis/go-redis/v9"
)

// nodeModePublishInterval bounds how long a node can run on the wrong settings
// after Redis has lost them. It matches the node's own loadModesFromRedis
// cadence, so a node picks the values back up on its next read either way.
const nodeModePublishInterval = 30 * time.Second

// nodeModeSaveGenKey is bumped by every admin save that mirrors a key a tick
// also writes. Every tick publisher WATCHes it across its database read and
// Redis write (publishUnderSaveGen).
const nodeModeSaveGenKey = "dylaris:node_mode:save_gen"

// MarkNodeModeSave must run after a save's database commit and before its
// Redis mirror. A Publish tick whose read overlapped the commit then fails its
// EXEC instead of overwriting the mirror with the pre-save value; the next
// tick republishes from the database. Best-effort: with Redis down the mirror
// fails too, and the old (unordered) behaviour is all that is lost.
func MarkNodeModeSave(ctx context.Context, rdb *redis.Client) {
	if rdb != nil {
		rdb.Incr(ctx, nodeModeSaveGenKey)
	}
}

// publishUnderSaveGen runs one tick publisher's read and write under WATCH on
// nodeModeSaveGenKey. fn must do its database read inside and write only
// through tx.TxPipelined. Losing the race skips this tick (the next one
// republishes from the database); nothing waits on a lock. Reports whether
// the write went through.
func publishUnderSaveGen(ctx context.Context, rdb *redis.Client, name string, fn func(tx *redis.Tx) error) bool {
	err := rdb.Watch(ctx, fn, nodeModeSaveGenKey)
	switch {
	case errors.Is(err, redis.TxFailedErr):
		log.Printf("%s: a settings save landed during this tick; skipped, the next tick republishes", name)
	case err != nil:
		log.Printf("%s: %v", name, err)
	}
	return err == nil
}

// NodeModePublisher keeps the settings nodes consume present in Redis.
//
// The database owns these values; Redis only distributes them. They used to be
// written exactly twice: the two mode keys once at Core startup, the placement
// keys once per admin save - both with no TTL and nothing re-asserting them.
// Redis runs without persistence (save "", appendonly no), so a restart drops
// them.
//
// The node's 30s re-read is not the safety net it looks like. loadModesFromRedis
// overwrites a mode only on a successful NON-EMPTY get, so a missing key leaves
// the previous value standing - fail-safe for a node that is already running,
// useless for one that restarts, which then falls back to its compiled
// defaults. A node coming up after a Redis restart would route ip_port on a
// gateway-routed platform and serve files over SFTP with beam configured, with
// nothing in either log saying so.
//
// Publishing on a ticker makes the values re-derivable from their source of
// truth, which is what every other piece of state in Redis already is.
type NodeModePublisher struct {
	store store.Store
	redis *redis.Client
}

func NewNodeModePublisher(st store.Store, rdb *redis.Client) *NodeModePublisher {
	return &NodeModePublisher{store: st, redis: rdb}
}

// Start publishes once, then every nodeModePublishInterval until ctx ends.
//
// Deliberately NOT leader-gated: every Core reads these from the same database
// and writes the same values, so any Core republishing is correct, and recovery
// keeps working across a leadership gap.
func (p *NodeModePublisher) Start(ctx context.Context) {
	if p.redis == nil || p.store == nil {
		return
	}
	p.tick(ctx)
	go func() {
		t := time.NewTicker(nodeModePublishInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				p.tick(context.Background())
			}
		}
	}()
}

// tick is one republish of everything the publisher owns. Per-node backup
// policies and storage placement ride the same ticker; they live in the
// database for the same reason and would vanish with Redis the same way.
func (p *NodeModePublisher) tick(ctx context.Context) {
	p.Publish(ctx)
	republishBackupPolicies(ctx, p.store, p.redis)
	PublishStoragePlacements(ctx, p.store, p.redis)
}

// Publish writes the current database values to Redis.
//
// The read and the write run under WATCH on nodeModeSaveGenKey: an admin save
// that committed after this read started would otherwise have its mirror
// overwritten with the pre-save value (a just-saved Beam cap DELeted) until
// the next tick. Losing the race just skips this tick; nothing waits on a lock.
func (p *NodeModePublisher) Publish(ctx context.Context) {
	publishUnderSaveGen(ctx, p.redis, "node mode publisher", func(tx *redis.Tx) error {
		return p.publish(ctx, tx)
	})
}

func (p *NodeModePublisher) publish(ctx context.Context, tx *redis.Tx) error {
	// Written every time, defaults included: a stale value left in Redis by a
	// previous install must not survive. That is why the original startup write
	// wrote the defaults too, and it still holds.
	//
	// But only for "never saved": a failed read (database or pgbouncer down)
	// skips the key for this tick. Writing the defaults then flipped a
	// gateway+beam fleet to ip_port + sftp for the whole outage.
	getSetting := store.FreshSettings(p.store)
	values := map[string]string{}
	for setting, def := range map[string]string{
		"routing_mode":     "ip_port",
		"file_access_mode": "sftp",
	} {
		v, err := getSetting(setting)
		if err != nil && !errors.Is(err, sql.ErrNoRows) && !errors.Is(err, store.ErrSettingNull) {
			log.Printf("node mode publisher: read %s: %v (keeping the published value)", setting, err)
			continue
		}
		if v == "" {
			v = def
		}
		values["dylaris:"+setting] = v
	}

	// Same rule for the spoke firewall: a leader keeps its compiled default
	// while the key is missing, so after a Redis restart a restarted leader
	// reopened the ports an operator had closed.
	switch v, err := getSetting("warp_spoke_allowed_ports"); {
	case err != nil && !errors.Is(err, sql.ErrNoRows) && !errors.Is(err, store.ErrSettingNull):
		log.Printf("node mode publisher: read warp_spoke_allowed_ports: %v (keeping the published value)", err)
	case v == "":
		values[WarpFirewallRedisKey] = DefaultWarpSpokeAllowedPorts
	default:
		values[WarpFirewallRedisKey] = v
	}

	// These only exist once an admin has saved them. An absent setting means
	// the node's own compiled default is the intended value - placement agrees
	// on sequential / 25565 / 0 / 0, the Link pair on auto_idle / 15 - so
	// publishing nothing is correct, and encoding the defaults here would be a
	// second copy free to drift from the handlers that own them.
	//
	// The Link pair was mirrored on save like the placement keys and then left
	// out of this loop, which is the only reason it is called out: the two are
	// the whole of Settings -> Link updates, so losing them turned an operator's
	// explicit "notify" - do not touch my Link, just tell me - back into
	// auto_idle on the next node start, while the panel went on reading the
	// database and showing "notify". Nothing re-asserted them, so that gap did
	// not close on its own; only saving the page again did.
	for setting, key := range map[string]string{
		"placement.port_mode":      "dylaris:placement:port_mode",
		"placement.container_port": "dylaris:placement:container_port",
		"placement.pids_limit":     "dylaris:placement:pids_limit",
		"placement.io_weight":      "dylaris:placement:io_weight",
	} {
		if v, err := getSetting(setting); err == nil && v != "" {
			values[key] = v
		}
	}

	// The beam throttle and upload caps had the same single writer - the admin
	// save - and they fail OPEN when the key is missing: after a Redis restart
	// an upload cap of 0 or a daily quota was silently gone until someone saved
	// the Beam page again.
	for setting, key := range map[string]string{
		"beam.bw_limit":         "beam:bw_limit",
		"beam.bw_up_internal":   "beam:bw_up_internal",
		"beam.bw_down_internal": "beam:bw_down_internal",
		"beam.bw_up_external":   "beam:bw_up_external",
		"beam.bw_down_external": "beam:bw_down_external",
	} {
		if v, err := getSetting(setting); err == nil && v != "" {
			values[key] = v
		}
	}

	// No cap deletes the key, as on save: a missing key is the node's "no cap".
	caps := map[string]*int64{}
	for setting, key := range map[string]string{
		"beam.max_upload_bytes":   "beam:max_upload_bytes",
		"beam.daily_upload_bytes": "beam:daily_upload_bytes",
	} {
		// A failed read must not delete a cap; a missing row (never saved) is
		// "no cap" either way and the key stays as it is.
		raw, err := getSetting(setting)
		if err != nil {
			continue
		}
		caps[key] = ParseLimitSetting(raw, nil)
	}

	_, err := tx.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		for k, v := range values {
			pipe.Set(ctx, k, v, 0)
		}
		for key, v := range caps {
			if v == nil {
				pipe.Del(ctx, key)
			} else {
				pipe.Set(ctx, key, strconv.FormatInt(*v, 10), 0)
			}
		}
		return nil
	})
	return err
}
