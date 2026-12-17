package services

// Putting Core back on the running sub-server when the node refused a switch.

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"dylaris-pkg/validate"

	"github.com/redis/go-redis/v9"
)

// SwitchSubServer writes active_sub_server (and the target's loader columns)
// before it dispatches, and the node used to only log a switch it could not
// make - a target directory with no runnable server in it, most often. Core
// then named a sub-server the node was not running, and the console, mod
// installs and the Content tab all went to the wrong directory.
//
// The node writes SwitchSubFailedKey on such a failure (node/main.go
// reportSwitchFailed), under the per-server prefix its Redis ACL already
// grants; an older node never writes it, which is the old behaviour.
func SwitchSubFailedKey(serverUUID string) string {
	return "dylaris:server:" + serverUUID + ":switch_failed"
}

const switchSubFailedPattern = "dylaris:server:*:switch_failed"

// SwitchUndoKey holds the columns a switch overwrote, written by Core at
// dispatch. The node only knows the previous sub-server's name.
func SwitchUndoKey(serverUUID string) string {
	return "dylaris:server:" + serverUUID + ":switch_undo"
}

// SwitchUndoTTL outlasts a switch queued for a node that is away or behind:
// the command waits in the stream for as long as that takes, and a refusal
// after the record expired put back only active_sub_server. A node deletes the
// record once the switch lands (node/main.go), so this only bounds a command
// that is never delivered.
const SwitchUndoTTL = 24 * time.Hour

// SwitchUndoShortTTL is the record's lifetime for a node release that neither
// deletes it on landing nor reports a refusal: only the adoption hold reads it
// then, and the full TTL kept setup, reinstall, version move and copy refused
// for a day after every switch that landed.
const SwitchUndoShortTTL = 10 * time.Minute

// SwitchUndo is the state a switch to Target is about to overwrite.
type SwitchUndo struct {
	Target           string `json:"target"`
	Previous         string `json:"previous"`
	InstallerType    string `json:"installerType"`
	MinecraftVersion string `json:"minecraftVersion"`
	BuildNumber      string `json:"buildNumber"`
	// The run intent before IntendOnline; empty from an older Core.
	DesiredState string `json:"desiredState,omitempty"`
	// Set by DeleteSubServer: Previous is gone, so it is no place to go back to.
	PreviousDeleted bool `json:"previousDeleted,omitempty"`
	// The dispatch time, unix nanoseconds.
	At int64 `json:"at,omitempty"`
	// Set once a setup or reinstall was sent after this switch
	// (OvertakeSwitchUndo). The record is kept rather than deleted: without
	// it a refusal fell back to the node's previous sub-server and was put
	// back over an install into the same target.
	Overtaken bool `json:"overtaken,omitempty"`
	// Set when the switch turned real player IP forwarding off: the
	// sub-servers known to expect the header until then.
	ProxySubs []string `json:"proxySubs,omitempty"`
}

// ChainSwitchUndo is the record to write for a switch from next.Previous when
// a switch to that sub-server is still pending (its record is deleted when it
// lands). The node reports both refusals into one key and Core reads only the
// last, which names what the node still runs: the first switch's previous. So
// that previous, its loader columns and the run intent before the first
// switch's IntendOnline are carried forward. A record overtaken by a setup is
// not: the setup is what the node runs then.
func ChainSwitchUndo(ctx context.Context, rdb *redis.Client, serverUUID string, next SwitchUndo) SwitchUndo {
	if rdb == nil {
		return next
	}
	raw, err := rdb.Get(ctx, SwitchUndoKey(serverUUID)).Result()
	var pending SwitchUndo
	if err != nil || json.Unmarshal([]byte(raw), &pending) != nil || pending.Overtaken || !strings.EqualFold(pending.Target, next.Previous) {
		return next
	}
	next.Previous, next.PreviousDeleted, next.DesiredState = pending.Previous, pending.PreviousDeleted, pending.DesiredState
	next.InstallerType, next.MinecraftVersion, next.BuildNumber = pending.InstallerType, pending.MinecraftVersion, pending.BuildNumber
	if next.ProxySubs == nil {
		next.ProxySubs = pending.ProxySubs // the pending one had switched it off already
	}
	return next
}

// SwitchPending reports whether a switch was dispatched and has neither landed
// nor been overtaken by a setup. It writes no status, so the server still
// reads stopped while the node boots the target.
func SwitchPending(ctx context.Context, rdb *redis.Client, serverUUID string) bool {
	if rdb == nil {
		return false
	}
	raw, err := rdb.Get(ctx, SwitchUndoKey(serverUUID)).Result()
	var undo SwitchUndo
	return err == nil && json.Unmarshal([]byte(raw), &undo) == nil && !undo.Overtaken
}

// WriteSwitchUndo writes the record of a switch about to be dispatched,
// chained over a pending one, and returns what puts the key back if the
// dispatch fails: the record it replaced, with its remaining TTL. Deleting the
// key instead dropped a pending switch's record, and that switch's refusal was
// then put back with no run intent. ttl is SwitchUndoTTL, or SwitchUndoShortTTL
// for a node that does not end the record.
func WriteSwitchUndo(ctx context.Context, rdb *redis.Client, serverUUID string, next SwitchUndo, ttl time.Duration) (rollback func(context.Context)) {
	if rdb == nil {
		return func(context.Context) {}
	}
	key := SwitchUndoKey(serverUUID)
	prev, perr := rdb.Get(ctx, key).Result()
	prevTTL := rdb.PTTL(ctx, key).Val()
	rec, err := json.Marshal(ChainSwitchUndo(ctx, rdb, serverUUID, next))
	if err != nil {
		return func(context.Context) {}
	}
	rdb.Set(ctx, key, rec, ttl)
	return func(ctx context.Context) {
		if perr != nil {
			rdb.Del(ctx, key)
			return
		}
		if prevTTL < 0 {
			prevTTL = 0 // no expiry
		}
		rdb.Set(ctx, key, prev, prevTTL)
	}
}

// ForgetSwitchUndo deletes the undo record only when it is the switch to
// target's: the key is overwritten per switch, and a newer one's record is
// what its own refusal is put back from.
func ForgetSwitchUndo(ctx context.Context, rdb *redis.Client, serverUUID, target string) {
	if rdb == nil {
		return
	}
	key := SwitchUndoKey(serverUUID)
	err := rdb.Watch(ctx, func(tx *redis.Tx) error {
		var undo SwitchUndo
		raw, err := tx.Get(ctx, key).Result()
		if err != nil || json.Unmarshal([]byte(raw), &undo) != nil || !strings.EqualFold(undo.Target, target) {
			return nil
		}
		_, err = tx.TxPipelined(ctx, func(p redis.Pipeliner) error {
			p.Del(ctx, key)
			return nil
		})
		return err
	}, key)
	if err != nil {
		log.Printf("Server %s: could not forget the undo record of the switch to %q: %v", serverUUID, target, err)
	}
}

// OvertakeSwitchUndo marks a pending switch's record as overtaken by a setup
// or reinstall that has just been sent, so a refusal of that switch is dropped
// as superseded (consumeSwitchSubFailures).
func OvertakeSwitchUndo(ctx context.Context, rdb *redis.Client, serverUUID string) {
	if rdb == nil {
		return
	}
	key := SwitchUndoKey(serverUUID)
	err := rdb.Watch(ctx, func(tx *redis.Tx) error {
		var undo SwitchUndo
		raw, err := tx.Get(ctx, key).Result()
		if err != nil || json.Unmarshal([]byte(raw), &undo) != nil || undo.Overtaken {
			return nil
		}
		undo.Overtaken = true
		rec, err := json.Marshal(undo)
		if err != nil {
			return nil
		}
		_, err = tx.TxPipelined(ctx, func(p redis.Pipeliner) error {
			p.SetArgs(ctx, key, rec, redis.SetArgs{KeepTTL: true})
			return nil
		})
		return err
	}, key)
	if err != nil {
		log.Printf("Server %s: could not mark the pending switch overtaken: %v", serverUUID, err)
	}
}

// MarkSwitchPreviousDeleted records that the sub-server a pending switch would
// fall back to was deleted. The delete is allowed because Core already names
// the target, and the node's report still names the deleted one.
func MarkSwitchPreviousDeleted(ctx context.Context, rdb *redis.Client, serverUUID, name string) {
	if rdb == nil {
		return
	}
	// Watched like OvertakeSwitchUndo: a switch landing in between deletes
	// the key, and a plain SET brought it back with no TTL.
	key := SwitchUndoKey(serverUUID)
	err := rdb.Watch(ctx, func(tx *redis.Tx) error {
		var undo SwitchUndo
		raw, err := tx.Get(ctx, key).Result()
		if err != nil || json.Unmarshal([]byte(raw), &undo) != nil || !strings.EqualFold(undo.Previous, name) {
			return nil
		}
		undo.PreviousDeleted = true
		rec, err := json.Marshal(undo)
		if err != nil {
			return nil
		}
		_, err = tx.TxPipelined(ctx, func(p redis.Pipeliner) error {
			p.SetArgs(ctx, key, rec, redis.SetArgs{KeepTTL: true})
			return nil
		})
		return err
	}, key)
	if err != nil {
		log.Printf("Server %s: could not mark the pending switch's previous sub-server deleted: %v", serverUUID, err)
	}
}

type switchSubFailure struct {
	Target   string `json:"target"`
	Previous string `json:"previous"`
	Reason   string `json:"reason"`
}

// consumeSwitchSubFailures puts each failed switch back and tells the owner.
// Returns true when anything panel-visible changed.
func (s *StatusWatcherService) consumeSwitchSubFailures(ctx context.Context) bool {
	var cursor uint64
	changed := false
	for {
		keys, next, err := s.redis.Scan(ctx, cursor, switchSubFailedPattern, 100).Result()
		if err != nil {
			return changed
		}
		for _, key := range keys {
			parts := strings.Split(key, ":")
			if len(parts) != 4 {
				continue
			}
			// GetDel, as setup_failed: a report the node writes between a Get
			// and a Del was deleted unread.
			raw, rerr := s.redis.GetDel(ctx, key).Result()
			if rerr != nil {
				continue
			}
			var rep switchSubFailure
			if json.Unmarshal([]byte(raw), &rep) != nil || !validate.IsSubServerName(rep.Target) {
				continue
			}
			// Each report dropped below takes its own switch's undo record
			// with it, so a later refusal cannot be put back from it.
			srv, serr := s.store.GetServerByUUID(parts[2])
			if serr != nil || srv == nil {
				ForgetSwitchUndo(ctx, s.redis, parts[2], rep.Target)
				continue
			}
			// A switch, setup or delete since then moved Core on; this report
			// is not about the active sub-server any more.
			if !strings.EqualFold(rep.Target, srv.ActiveSubServer) {
				ForgetSwitchUndo(ctx, s.redis, srv.UUID, rep.Target)
				continue
			}
			var undo SwitchUndo
			if u, uerr := s.redis.Get(ctx, SwitchUndoKey(srv.UUID)).Result(); uerr == nil {
				if json.Unmarshal([]byte(u), &undo) != nil || !strings.EqualFold(undo.Target, rep.Target) {
					undo = SwitchUndo{}
				}
			}
			// A setup or reinstall into this target went out after the switch
			// and is what the node runs, not the switch's previous sub-server.
			if undo.Overtaken {
				log.Printf("Server %s: the switch to sub-server %q failed on the node (%s), overtaken by a setup", srv.UUID, rep.Target, rep.Reason)
				ForgetSwitchUndo(ctx, s.redis, srv.UUID, rep.Target)
				continue
			}
			// The node's .active_server is what still runs; Core's record of
			// the same name only adds the loader columns.
			previous := rep.Previous
			if previous == "" {
				previous = undo.Previous
			}
			// The undo record of this switch naming no previous is a server
			// whose active sub-server had been deleted: none was active.
			noneBefore := previous == "" && undo.Target != ""
			if !noneBefore && !validate.IsSubServerName(previous) {
				log.Printf("Server %s: the switch to %q failed on the node (%s) and the sub-server it runs is unknown", srv.UUID, rep.Target, rep.Reason)
				ForgetSwitchUndo(ctx, s.redis, srv.UUID, rep.Target)
				continue
			}
			matched := undo.Target != "" && strings.EqualFold(undo.Previous, previous)
			if noneBefore || (matched && undo.PreviousDeleted) {
				// What DeleteSubServer does for a deleted active slot.
				log.Printf("Server %s: the switch to sub-server %q failed on the node (%s) and no sub-server is active (%q was deleted)", srv.UUID, rep.Target, rep.Reason, previous)
				s.store.UpdateServerStatus(srv.ID, "pending_setup")
				if err := s.store.UpdateServerActiveSubServer(srv.ID, ""); err != nil {
					log.Printf("Server %s: could not clear the active sub-server: %v", srv.UUID, err)
				}
				s.store.UpdateServerDesiredState(srv.ID, "stopped")
				PublishDesiredState(ctx, s.redis, srv.UUID, "stopped")
				s.redis.Del(ctx, SwitchUndoKey(srv.UUID))
				body := fmt.Sprintf("Switching %s to the sub-server %s did not happen, and its previous sub-server %s was deleted, so no sub-server is active. Switch to one to run the server again.", srv.Name, rep.Target, previous)
				if noneBefore {
					body = fmt.Sprintf("Switching %s to the sub-server %s did not happen, so no sub-server is active. Switch to one that is set up to run the server again.", srv.Name, rep.Target)
				}
				notifyServerOwner(s.store, srv, "Switch failed", body)
				changed = true
				continue
			}
			log.Printf("Server %s: the switch to sub-server %q failed on the node (%s), back on %q", srv.UUID, rep.Target, rep.Reason, previous)
			if err := s.store.UpdateServerActiveSubServer(srv.ID, previous); err != nil {
				log.Printf("Server %s: could not restore the active sub-server: %v", srv.UUID, err)
				s.redis.Del(ctx, SwitchUndoKey(srv.UUID))
				continue
			}
			if matched {
				if err := s.store.UpdateServerLoaderMetadata(srv.ID, undo.InstallerType, undo.MinecraftVersion, undo.BuildNumber); err != nil {
					log.Printf("Server %s: could not restore the loader metadata: %v", srv.UUID, err)
				}
			} else if in, err := s.store.GetSubServerInstall(srv.ID, previous); err == nil && in != nil {
				// No record of what this switch overwrote for previous: take its
				// own install record, as adoption does, rather than leave the
				// refused target's columns on it.
				mv := RecordedMinecraftVersion(in.InstallerType, in.McVersion, in.BuildVersion, in.Loader)
				if err := s.store.UpdateServerLoaderMetadata(srv.ID, in.InstallerType, mv, in.BuildVersion); err != nil {
					log.Printf("Server %s: could not restore the loader metadata: %v", srv.UUID, err)
				}
			}
			// As RestoreSetupBefore: the switch ran nothing new, so the online
			// the dispatch wrote must not have the reconciler start the old
			// sub-server an owner had stopped. A stop since is kept. Only when
			// matched: otherwise an earlier chained switch landed and started
			// what the node runs now, and the intent is from before it.
			if matched && undo.DesiredState != "" && undo.DesiredState != "online" && srv.DesiredState == "online" {
				if err := s.store.UpdateServerDesiredState(srv.ID, undo.DesiredState); err != nil {
					log.Printf("Server %s: could not put the run intent back: %v", srv.UUID, err)
				} else {
					PublishDesiredState(ctx, s.redis, srv.UUID, undo.DesiredState)
				}
			}
			s.redis.Del(ctx, SwitchUndoKey(srv.UUID))
			if matched {
				s.restoreProxy.run(ctx, srv.ID, previous, undo.ProxySubs)
			}
			reason := rep.Reason
			if reason == "" {
				reason = "the node could not start it"
			}
			notifyServerOwner(s.store, srv, "Switch failed",
				fmt.Sprintf("Switching %s to the sub-server %s did not happen: %s. It is still on %s.", srv.Name, rep.Target, reason, previous))
			changed = true
		}
		cursor = next
		if cursor == 0 {
			return changed
		}
	}
}
