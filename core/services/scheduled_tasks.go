// Package-level service for Scheduled Tasks. Leader-gated tick reads
// due rows, dispatches the underlying action (Queue SendCommand for restart,
// console-stdin RPush for say) and stamps next_run forward via robfig/cron's
// standard 5-field parser.
package services

import (
	"context"
	"dylaris-core/models"
	"dylaris-core/pkg/leader"
	"dylaris-core/store"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/robfig/cron/v3"
)

const (
	// scheduledTaskTick is how often the executor scans for due tasks. Short
	// enough that "every minute" cron tasks fire within ~tick of their due
	// time; long enough that an idle platform doesn't spin DB queries.
	scheduledTaskTick = 30 * time.Second

	// scheduledTaskBatchLimit caps tasks dispatched per tick so a stale
	// backlog (e.g. Core was down for a day with hourly tasks queued) can't
	// flood the queue in a single sweep.
	scheduledTaskBatchLimit = 100

	// ScheduledTaskMaxCron matches the scheduled_tasks.schedule_cron column.
	ScheduledTaskMaxCron = 128

	// ScheduledTaskMinInterval is the shortest "@every" a schedule may ask for.
	// A 5-field cron cannot go below a minute to begin with.
	ScheduledTaskMinInterval = time.Minute
)

// skipError marks a firing that was deliberately not carried out because the
// server was in no state to take it - stopped, still being set up, suspended.
// It is recorded as "skipped" rather than "error": nothing is broken, and the
// task runs again on its next time.
type skipError struct{ msg string }

func (e skipError) Error() string { return e.msg }

func skipped(format string, a ...any) error { return skipError{fmt.Sprintf(format, a...)} }

// ScheduledTaskCronParser is the cron flavour we accept from users. Standard
// 5-field UNIX cron — no seconds, no exotic descriptors. The robfig parser also
// accepts "@daily", "@hourly" etc. as a convenience. Always evaluated in the
// task's own zone, which ComputeNextRunIn names explicitly: the parser on its
// own uses the HOST's zone.
var ScheduledTaskCronParser = cron.NewParser(
	cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor,
)

// ScheduledTaskService is the leader-gated executor. Exposed at the same
// level as BackupScheduler / TicketAutoCloseService so main.go can wire it
// alongside other singletons.
type ScheduledTaskService struct {
	store  store.Store
	redis  *redis.Client
	queue  *QueueService
	events *SystemEventsPublisher
	leader leader.Election
	// refuseRestart and startSync are the panel restart's own checks and boot
	// preparation, which live with the power handler. See SetRestartHooks.
	refuseRestart func(ctx context.Context, srv *models.Server) string
	startSync     func(ctx context.Context, srv *models.Server)
	// running: the servers a batch of tasks is being carried out for.
	running perServer[int]
}

func NewScheduledTaskService(s store.Store, r *redis.Client, q *QueueService, ev *SystemEventsPublisher) *ScheduledTaskService {
	return &ScheduledTaskService{store: s, redis: r, queue: q, events: ev}
}

func (s *ScheduledTaskService) SetLeader(l leader.Election) { s.leader = l }

// SetRestartHooks wires what the panel's restart does around the command, so a
// scheduled one does the same: refuse names why the server must not restart now
// ("" when it may), sync writes the settings MC reads only at boot and stops
// when its ctx ends (syncBeforeRestart). Call before Start.
func (s *ScheduledTaskService) SetRestartHooks(refuse func(ctx context.Context, srv *models.Server) string, sync func(ctx context.Context, srv *models.Server)) {
	s.refuseRestart, s.startSync = refuse, sync
}

func (s *ScheduledTaskService) Start(ctx context.Context) {
	log.Println("Scheduled Task Service started")
	go func() {
		ticker := time.NewTicker(scheduledTaskTick)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if s.leader != nil && !s.leader.IsLeader() {
					continue
				}
				s.startDue(ctx)
			}
		}
	}()
}

// ComputeNextRun parses a cron string and returns the next firing time from
// `from`. Exported so handlers can validate + preview cron strings before
// saving — they don't need to re-import the cron lib.
//
// Schedules run in UTC, as the panel says. robfig's parser evaluates a spec in
// time.Local unless the spec names a zone, so the UTC promise used to hold only
// because the production image has no TZ set. It also let a user pick any zone
// with a TZ= or CRON_TZ= prefix, and "TZ=UTC" without a following space makes
// the parser slice out of range and panic mid-request. So a user-supplied zone
// is refused here, and UTC is named for the parser explicitly.
func ComputeNextRun(cronExpr string, from time.Time) (time.Time, error) {
	return ComputeNextRunIn(cronExpr, "UTC", from)
}

// ComputeNextRunIn is ComputeNextRun with the schedule read in zone tz. The
// zone is a separate, validated argument rather than a prefix in the spec, so
// the user still cannot reach the parser's own TZ= handling.
func ComputeNextRunIn(cronExpr, tz string, from time.Time) (time.Time, error) {
	if tz == "" {
		tz = "UTC" // a row or caller from before zones existed
	}
	if !ValidTimezone(tz) {
		return time.Time{}, fmt.Errorf("invalid time zone %q", tz)
	}
	spec := strings.TrimSpace(cronExpr)
	if spec == "" {
		return time.Time{}, fmt.Errorf("invalid cron: empty schedule")
	}
	// The column is VARCHAR(128). Refused here so an overlong but valid
	// schedule is a 400, not a failed insert answered with a 500.
	if len(spec) > ScheduledTaskMaxCron {
		return time.Time{}, fmt.Errorf("invalid cron: longer than %d characters", ScheduledTaskMaxCron)
	}
	if strings.HasPrefix(spec, "TZ=") || strings.HasPrefix(spec, "CRON_TZ=") {
		return time.Time{}, fmt.Errorf("invalid cron: set the time zone in its own field, not in the schedule")
	}
	// "@every" is the one form that can go below a minute. The executor ticks
	// every 30s, so anything shorter did not run more often - it fired on every
	// single tick, which is the shortest a schedule can mean here anyway.
	if rest, ok := strings.CutPrefix(spec, "@every"); ok {
		d, derr := time.ParseDuration(strings.TrimSpace(rest))
		if derr == nil && d < ScheduledTaskMinInterval {
			return time.Time{}, fmt.Errorf("invalid cron: the shortest interval is %s", ScheduledTaskMinInterval)
		}
	}
	sched, err := ScheduledTaskCronParser.Parse("CRON_TZ=" + tz + " " + spec)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid cron: %w", err)
	}
	// robfig's Next steps hours in absolute time, which skipped a 02:30 task on
	// the spring-forward day and ran it twice in autumn. The backup scheduler's
	// wall-clock walk applies its documented rule instead (backup_schedule.go).
	if spec, ok := sched.(*cron.SpecSchedule); ok {
		next, ok := nextWallClockRun(spec, spec.Location, from)
		if !ok {
			// "0 0 30 2 *". A zero time here was stored as next_run and was due
			// on every tick.
			return time.Time{}, fmt.Errorf("invalid cron: this schedule never runs")
		}
		return next, nil
	}
	return sched.Next(from), nil // "@every", which always has a next run
}

// ValidTimezone reports whether tz is an IANA zone name Go can load. "Local"
// is refused: it means the host's zone, which is exactly the dependency a
// stored zone exists to remove. LoadLocation itself refuses "..", absolute
// paths and names that resolve to nothing.
func ValidTimezone(tz string) bool {
	if tz == "" || tz == "Local" || len(tz) > 64 || strings.ContainsAny(tz, " \t\r\n") {
		return false
	}
	_, err := time.LoadLocation(tz)
	return err == nil
}

// startDue claims every due task and carries them out beside the caller, one
// goroutine per server: a restart asks the server's node, and one node that
// does not answer held up the tasks of every other tenant. One server's tasks
// run in order. The returned channel closes once all of them are recorded.
func (s *ScheduledTaskService) startDue(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	now := time.Now().UTC()
	due, err := s.store.ListDueScheduledTasks(now, scheduledTaskBatchLimit)
	if err != nil {
		logErrf("scheduled-tasks", "list due failed: %v", err)
	}
	if len(due) == 0 {
		close(done)
		return done
	}

	claimedTasks := map[int][]models.ScheduledTask{}
	for _, t := range due {
		next, parseErr := ComputeNextRunIn(t.ScheduleCron, t.Timezone, now)
		if parseErr != nil {
			// The cron string somehow became invalid (e.g. someone edited the
			// DB by hand): disable the row instead of looping forever.
			// Disabling is the whole remedy for an unparseable schedule. If it
			// does not stick the task stays enabled and errors on every tick
			// from here on, so the failure has to be visible.
			if derr := s.store.SetScheduledTaskEnabled(t.ID, false, nil); derr != nil {
				logErrf("scheduled-tasks", "task #%d has an unparseable schedule but could not be disabled; it will keep failing every tick: %v", t.ID, derr)
			}
			if recErr := s.store.RecordScheduledTaskRun(t.ID, now, "error", parseErr.Error()); recErr != nil {
				logErrf("scheduled-tasks", "record run for #%d failed: %v", t.ID, recErr)
			}
			continue
		}

		// Claim the firing BEFORE carrying it out. Core runs on every node and
		// the leader lease can change hands in the middle of a tick: a leader
		// that stalls past its TTL still believes it leads until its next
		// refresh, and the new leader lists the same due rows. Moving next_run
		// on only if it still holds the value this replica read makes exactly
		// one of them the one that fires.
		var dueAt time.Time
		if t.NextRun != nil {
			dueAt = *t.NextRun
		}
		claimed, cerr := s.store.ClaimScheduledTaskRun(t.ID, dueAt, next)
		if cerr != nil {
			logErrf("scheduled-tasks", "claim #%d failed: %v", t.ID, cerr)
			continue
		}
		if !claimed {
			continue // another replica fired it
		}

		claimedTasks[t.ServerID] = append(claimedTasks[t.ServerID], t)
	}

	var wg sync.WaitGroup
	var publishServers atomic.Bool
	for serverID, tasks := range claimedTasks {
		free := s.running.enter(serverID)
		wg.Go(func() {
			if free {
				defer s.running.leave(serverID)
			}
			for _, t := range tasks {
				// Not queued behind it: a node that keeps hanging would pile
				// them up faster than they end.
				err := skipped("an earlier task of this server is still waiting for its node")
				if free {
					err = s.execute(ctx, &t)
				}
				if s.record(t.ID, now, err) && t.TaskType == "restart" {
					publishServers.Store(true)
				}
			}
		})
	}
	go func() {
		defer close(done)
		wg.Wait()
		if publishServers.Load() {
			s.events.Publish(ctx, "servers.changed", nil)
		}
		// Always publish a tasks-changed event so panels watching a Scheduled
		// sub-tab refresh status/last-run/next-run without polling.
		s.events.Publish(ctx, "scheduled_tasks.changed", nil)
	}()
	return done
}

// record stores how a firing ended and reports whether it was carried out.
func (s *ScheduledTaskService) record(taskID int, now time.Time, err error) bool {
	status, errMsg := "ok", ""
	var skip skipError
	switch {
	case errors.As(err, &skip):
		status, errMsg = "skipped", err.Error()
	case err != nil:
		status, errMsg = "error", err.Error()
	}
	if recErr := s.store.RecordScheduledTaskRun(taskID, now, status, errMsg); recErr != nil {
		logErrf("scheduled-tasks", "record run for #%d failed: %v", taskID, recErr)
	}
	return status == "ok"
}

func (s *ScheduledTaskService) execute(ctx context.Context, t *models.ScheduledTask) error {
	srv, err := s.store.GetServerByID(t.ServerID)
	if err != nil {
		return fmt.Errorf("server #%d not found: %w", t.ServerID, err)
	}

	switch t.TaskType {
	case "restart":
		// Same gate the HTTP power action applies (handlers/servers_lifecycle.go:
		// "a suspended tenant keeps read access but cannot start/restart their
		// servers until payment is settled"). This executor took no such check,
		// so the tenant's own schedule bypassed it: enforceSuspensions stops
		// their servers, then the next firing of a nightly restart task wrote
		// desired_state=online and queued the restart, handing the server back
		// until the hourly enforcement pass stopped it again. That gate is also
		// what makes the deliberate admin override safe there - it relies on the
		// hourly pass being the only thing that undoes a start.
		//
		// Deliberately fails CLOSED where the HTTP gate fails open: GetUserBilling
		// answers "active" for a user with no billing row, so an error here is a
		// real database failure, and skipping one firing costs a deferred restart
		// that the next tick retries. In the handler the same choice would put a
		// 403 in a paying customer's face.
		//
		// srv.Status is checked for parity with that handler; see its comment for
		// why the value has no producer today.
		if srv.Status == "suspended" {
			return skipped("server is suspended; restart skipped")
		}
		b, berr := s.store.GetUserBilling(srv.OwnerID)
		if berr != nil {
			return fmt.Errorf("owner billing status unavailable, restart skipped: %w", berr)
		}
		if b.Status == "suspended" {
			return skipped("owner account is suspended for non-payment; restart skipped")
		}
		// The over-limit cutoff is the other way an owner loses Start and
		// Restart (ownerRefusal); this checked only the first.
		if store.OwnerCutOff(b, 0, OverLimitGrace, time.Now()) {
			return skipped("owner account is over its plan limit; restart skipped")
		}
		// A scheduled restart restarts a RUNNING server and nothing else - the
		// same rule the power-action handler enforces with a 409. Without it the
		// nightly restart of a server its owner had deliberately stopped wrote
		// desired_state=online and started it again, and it ran against a server
		// still in setup, out of disk, or inside the post-install cooldown the
		// handler guards with a 429.
		if srv.Status != "online" {
			return skipped("server is %s, not running; restart skipped", statusOrUnknown(srv.Status))
		}
		if s.redis != nil {
			cooldown := fmt.Sprintf("dylaris:server:%s:install-start", srv.UUID)
			if ttl, terr := s.redis.TTL(ctx, cooldown).Result(); terr == nil && ttl > 0 {
				return skipped("server is finishing an install; restart skipped")
			}
			// The same wait the power endpoint makes: the node is installing,
			// restoring or moving this server and would run the restart in
			// the middle of it.
			if busy, berr := s.redis.Get(ctx, fmt.Sprintf("dylaris:server:%s:node_busy", srv.UUID)).Result(); berr == nil && busy != "" {
				return skipped("the node is still working on this server (%s); restart skipped", busy)
			}
		}

		node, err := s.store.GetNodeByID(srv.NodeID)
		if err != nil {
			return fmt.Errorf("node for server %d not found: %w", t.ServerID, err)
		}
		if s.queue == nil {
			return fmt.Errorf("queue not available")
		}
		if s.refuseRestart != nil {
			if why := s.refuseRestart(ctx, srv); why != "" {
				return skipped("%s; restart skipped", why)
			}
		}
		_ = IntendOnline(ctx, s.redis, s.store, srv.ID, srv.UUID)
		syncBeforeRestart(ctx, s.startSync, srv)
		_ = s.store.UpdateServerStatus(srv.ID, "restarting")
		configPayload := map[string]interface{}{
			"uuid": srv.UUID,
			// The booked RAM too: without it a container that carries no limit
			// to read back gets its heap sized blind (see ServerPowerHandler).
			"docker": map[string]interface{}{"timezone": srv.Timezone, "ram": srv.Memory},
		}
		if err := s.queue.SendCommand(ctx, node.Token, "restart", configPayload, nil); err != nil {
			return fmt.Errorf("queue restart: %w", err)
		}
		return nil

	case "say":
		if t.Payload == "" {
			return fmt.Errorf("say task has empty payload")
		}
		// A firing that cannot be delivered is an error, not something to
		// stockpile. The stdin queue is a plain Redis list with no cap and no
		// expiry, and this used to push into it whatever state the server was
		// in, reporting "ok" every time. Measured: a minutely task on a stopped
		// server added one entry a minute forever, and on the next start the
		// node drained the whole backlog at once into a server that was still
		// booting - the log filled with "Command exception: /say ..." for the
		// ones that arrived too early, and with a wall of stale messages for
		// the rest.
		//
		// Only "online" passes. "starting" is exactly the state that threw
		// those exceptions, so a firing during a restart is reported rather
		// than delivered; the task runs again on its next tick.
		//
		// The interactive console deliberately still queues to a stopped server
		// - a person typing there can see the state and means it. What makes
		// this different is that it repeats unattended.
		if srv.Status != "online" {
			return skipped("server is %s, not accepting commands; message not sent", statusOrUnknown(srv.Status))
		}
		// Same path as the live Console "send command" handler — push into
		// the per-server stdin queue. Node forwards to the container.
		queueKey := fmt.Sprintf("dylaris:server:%s:input", srv.UUID)
		cmd := "say " + t.Payload
		if err := s.redis.RPush(ctx, queueKey, cmd).Err(); err != nil {
			return fmt.Errorf("rpush stdin: %w", err)
		}
		return nil

	default:
		return fmt.Errorf("unknown task type %q", t.TaskType)
	}
}

// statusOrUnknown names a server status for a skip message; an empty one would
// read as "server is , not running".
func statusOrUnknown(status string) string {
	if status == "" {
		return "in an unknown state"
	}
	return status
}
