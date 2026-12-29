// Package scheduler runs cron-driven task chains attached to servers. It is
// generic: actions are power/console/backup, never game-specific. The concrete
// side effects are provided by an Executor so the scheduling logic stays
// testable.
//
// A schedule's tasks run as an ordered chain, each with an optional delay
// (TimeOffset). Because a delay must not block the controller's reconcile loop
// (Tick is called serially alongside reconciliation/backups/hibernation), each
// due chain runs in its own goroutine; an in-flight guard prevents a schedule
// from overlapping itself, and next_run is advanced up front so a long chain
// can't re-fire. How far a chain has got is kept in the database (Schedule.Run),
// and a controller that starts finds the chains a previous one left half done
// and carries them on. A long delay is waited for there too: the chain's
// goroutine ends, and the Tick that comes when the next task is due goes on.
package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/lolozini/quetzal/internal/apierr"
	"github.com/lolozini/quetzal/internal/backup"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/note"
	"github.com/lolozini/quetzal/internal/store"
)

// Executor performs a schedule task's side effect against a server.
type Executor interface {
	Start(ctx context.Context, srv *models.Server) error
	Stop(ctx context.Context, srv *models.Server) error
	Restart(ctx context.Context, srv *models.Server) error
	Command(ctx context.Context, srv *models.Server, cmd string) error
	// Backup requests a backup and returns its ID; the chain then waits for it
	// to end (see awaitBackup).
	Backup(ctx context.Context, srv *models.Server, sc *models.Schedule) (uint, error)
}

// backupPoll is how often a chain's backup step looks at its backup.
const backupPoll = 5 * time.Second

// backupWait bounds that wait. The backup manager fails a backup whose Job runs
// past its deadline, six hours, so this only ends the wait for one that never
// got as far as a Job, on a cluster that stopped answering.
const backupWait = 7 * time.Hour

// Scheduler evaluates enabled schedules and fires the ones that are due.
type Scheduler struct {
	Store *store.Store
	Exec  Executor
	// Now is overridable for tests; defaults to time.Now.
	Now func() time.Time
	// Sleep waits d or until ctx is cancelled; overridable in tests so chain
	// delays don't make tests slow. Returns ctx.Err() when cancelled.
	Sleep func(ctx context.Context, d time.Duration) error

	// Hold is the longest delay a chain waits for in its goroutine; a longer
	// one is left to a later Tick. It must be longer than the time between two
	// Ticks for the next task to run on time. Zero means DefaultHold.
	Hold time.Duration

	mu       sync.Mutex
	inflight map[uint]bool
	parked   map[uint]parked // chains left to a later Tick, by schedule ID
	turns    map[uint]*turn  // commands under way, by server ID
	wg       sync.WaitGroup
}

// DefaultHold is Scheduler.Hold when it is not set.
const DefaultHold = time.Minute

// parked is a chain this Scheduler left to a later Tick: which run of the
// schedule, and whether it had been carried on from another controller.
type parked struct {
	generation uint64
	resumed    bool
}

// turn is the right to send a command to a server, one chain at a time.
type turn struct {
	free  chan struct{} // holds one token when nobody has the turn
	users int           // chains that have it or wait for it
}

// New returns a Scheduler.
func New(st *store.Store, ex Executor) *Scheduler {
	return &Scheduler{Store: st, Exec: ex, Now: time.Now, inflight: map[uint]bool{}}
}

// NextRun parses a standard cron expression and returns the next fire time
// strictly after `after`.
func NextRun(expr string, after time.Time) (time.Time, error) {
	return NextRunIn(expr, after, "")
}

// NextRunIn is NextRun read in an IANA time zone: the cron fields mean what they
// say in that zone, so "0 4 * * *" is four in the morning there and not wherever
// the control plane happens to run. An empty zone keeps the process's own, which
// in a container is UTC.
//
// A daylight-saving jump is handled by the cron library, which walks forward
// from `after` in the given location: an hour that does not exist that day is
// skipped rather than fired twice.
func NextRunIn(expr string, after time.Time, tz string) (time.Time, error) {
	loc, err := LoadZone(tz)
	if err != nil {
		return time.Time{}, err
	}
	sched, err := cron.ParseStandard(expr)
	if err != nil {
		return time.Time{}, err
	}
	return sched.Next(after.In(loc)), nil
}

// MinInterval is the shortest time a schedule may leave between two firings. A
// five-field expression cannot go below a minute; "@every" can, down to a
// second, and the controller would then start the chain on every tick.
const MinInterval = time.Minute

// CheckFiring refuses an expression the controller would fire on every tick:
// one that repeats sooner than MinInterval ("@every 1s"), or one that never
// comes round ("0 0 30 2 *"), whose next run reads as the zero time.
func CheckFiring(expr string, after time.Time, tz string) error {
	next, err := NextRunIn(expr, after, tz)
	if err != nil {
		return err
	}
	if next.IsZero() {
		return errors.New("it never fires")
	}
	if then, err := NextRunIn(expr, next, tz); err == nil && !then.IsZero() && then.Sub(next) < MinInterval {
		return errors.New("it fires more often than once a minute")
	}
	return nil
}

// LoadZone resolves an IANA zone name, with empty meaning the process's own.
// The binary embeds the zone database (see the time/tzdata import in the
// commands): the runtime image is distroless and carries no /usr/share/zoneinfo,
// so without it every named zone would fail to load.
func LoadZone(tz string) (*time.Location, error) {
	tz = strings.TrimSpace(tz)
	if tz == "" {
		return time.Local, nil
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return nil, apierr.Newf("time_zone_unknown", apierr.Params{"timeZone": tz}, "unknown time zone %q (use an IANA name such as Europe/Paris)", tz)
	}
	return loc, nil
}

// Tick fires every enabled schedule whose NextRun is due. It is meant to be
// called periodically (granularity finer than 1 minute) by the leader
// controller. Due chains run asynchronously; use Wait to block for them.
func (s *Scheduler) Tick(ctx context.Context) {
	now := s.now()
	scs, err := s.Store.ListEnabledSchedules()
	if err != nil {
		log.Printf("scheduler: list: %v", err)
		return
	}
	s.forgetEnded(scs)
	for i := range scs {
		sc := &scs[i]
		// A chain under way that nothing here runs waits for its next task's
		// delay, or was left by a controller that went away: carry it on once
		// the task is near.
		if sc.Run != nil {
			if sc.Run.Due.Sub(now) > s.hold() || !s.acquire(sc.ID) {
				continue
			}
			full, ok := s.load(sc)
			if !ok || full.Run == nil {
				s.release(sc.ID)
				continue
			}
			s.launch(ctx, *full, *full.Run, true, s.unpark(full))
			continue
		}
		// A schedule with no computed NextRun (freshly enabled / migrated) gets one
		// now and fires on a later tick — never retroactively.
		if sc.NextRun == nil {
			if nr, err := NextRunIn(sc.Cron, now, sc.Timezone); err == nil {
				_ = s.Store.SetScheduleNextRun(sc, &nr)
			} else {
				log.Printf("scheduler: bad cron %q on schedule %d: %v", sc.Cron, sc.ID, err)
			}
			continue
		}
		// A zero NextRun is a cron that never comes round: it is never due,
		// where reading it as a time long past fired it on every tick.
		if sc.NextRun.IsZero() || now.Before(*sc.NextRun) {
			continue
		}
		// Claim the run and advance NextRun together: no stale snapshot may
		// start tasks after an edit or cancellation.
		var next *time.Time
		if nr, err := NextRunIn(sc.Cron, now, sc.Timezone); err == nil {
			next = &nr
		}

		// Skip if a previous run of this same schedule is still in progress.
		if !s.acquire(sc.ID) {
			continue
		}
		full, ok := s.load(sc)
		if !ok {
			s.release(sc.ID)
			continue
		}
		run := models.ScheduleRun{Fired: now, Due: now}
		if tasks := full.TaskChain(); len(tasks) > 0 {
			run.Due = now.Add(time.Duration(tasks[0].TimeOffset) * time.Second)
		}
		started, err := s.Store.StartScheduleRun(full, &run, next)
		if err != nil || !started {
			if err != nil {
				log.Printf("scheduler: start chain %d: %v", sc.ID, err)
			}
			s.release(sc.ID)
			continue
		}
		s.launch(ctx, *full, run, false, false)
	}
}

// load reads the whole of a schedule Tick listed, unless it changed since.
func (s *Scheduler) load(listed *models.Schedule) (*models.Schedule, bool) {
	sc, err := s.Store.GetSchedule(listed.ID)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			log.Printf("scheduler: read schedule %d: %v", listed.ID, err)
		}
		return nil, false
	}
	return sc, sc.Enabled && sc.Generation == listed.Generation
}

// launch runs a chain in its own goroutine, from where run says. carried is a
// chain already under way, and resumed one that another controller left.
func (s *Scheduler) launch(ctx context.Context, sc models.Schedule, run models.ScheduleRun, carried, resumed bool) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer s.release(sc.ID)
		// Isolate a panicking task: a chain runs detached, so an unrecovered
		// panic here would take down the whole controller (and all
		// reconciliation) rather than just failing this schedule.
		defer func() {
			if r := recover(); r != nil {
				log.Printf("scheduler: chain %d panicked: %v", sc.ID, r)
				s.finish(&sc, &run, note.Of(note.Newf("schedule_crashed", note.Params{"detail": fmt.Sprint(r)}, "error: panic: %v", r)))
			}
		}()
		status, ended := s.runChain(ctx, &sc, &run, carried, resumed)
		if !ended {
			return // cancelled, or left for a later Tick or controller to carry on
		}
		s.finish(&sc, &run, status)
	}()
}

// finish closes a chain: its run is over, and its result recorded.
func (s *Scheduler) finish(sc *models.Schedule, run *models.ScheduleRun, status note.List) {
	finished, err := s.Store.FinishScheduleRun(sc.ID, run, status.String(), status.Coded())
	if err != nil {
		log.Printf("scheduler: end chain %d: %v", sc.ID, err)
		return
	}
	if finished {
		s.record(sc, status)
	}
}

// Wait blocks until all in-flight chains finish (for graceful shutdown / tests).
func (s *Scheduler) Wait() { s.wg.Wait() }

// record writes a run into the panel's audit log and the server's activity.
// What a schedule did showed only as its last status, which the next run
// overwrote, and nowhere in the log an administrator reads: a server restarted
// at four in the morning left no trace of why. A run whose server is gone is
// not recorded: the schedule went with it.
func (s *Scheduler) record(sc *models.Schedule, status note.List) {
	srv, err := s.Store.GetServer(sc.ServerID)
	if err != nil {
		return
	}
	name := sc.Name
	if name == "" {
		name = fmt.Sprintf("schedule #%d", sc.ID)
	}
	ran := note.Newf("schedule_ran", note.Params{"schedule": name}, "%q", name).Because(status...)
	detail, notes := ran.String(), note.Of(ran).Coded()
	if err := s.Store.AddAudit(&models.AuditEntry{ServerID: srv.ID, Action: models.EventScheduleRun, Detail: detail, Notes: notes}); err != nil {
		log.Printf("scheduler: audit %d: %v", sc.ID, err)
	}
	if err := s.Store.AddEvent(&models.Event{ServerID: srv.ID, Type: models.EventScheduleRun, Message: srv.Slug + ": " + detail, Notes: notes}); err != nil {
		log.Printf("scheduler: event %d: %v", sc.ID, err)
	}
}

// resumeLimit is how late a chain left half done may still be carried on:
// past it, the rest of the chain is closer to the schedule's next firing than
// to the one it belongs to.
const resumeLimit = 24 * time.Hour

// runChain executes a schedule's task chain in order, from the task run says,
// and returns a status summary and whether the chain ended. Each task may wait
// TimeOffset seconds first; a failing task aborts the rest unless it is
// ContinueOnFailure. The server is re-loaded before each task so a mid-chain
// suspension or deletion is respected. Progress is written to run, and to the
// database, after each task; a cancelled context leaves the chain where it
// was, for the next controller to carry on, and a long delay for a later Tick.
func (s *Scheduler) runChain(ctx context.Context, sc *models.Schedule, run *models.ScheduleRun, carried, resumed bool) (note.List, bool) {
	if _, err := read(ctx, s, func() (*models.Server, error) { return s.Store.GetServer(sc.ServerID) }); err != nil {
		if ctx.Err() != nil {
			return nil, false // for the next controller to carry on
		}
		// The server is gone (deleted out from under the schedule): remove the
		// orphan so it stops firing and spamming errors.
		if errors.Is(err, store.ErrNotFound) {
			_ = s.Store.DeleteSchedule(sc.ID)
			return note.Of(note.New("schedule_server_deleted", "removed (server deleted)")), true
		}
		return note.Of(note.Newf("schedule_server_unreadable", note.Params{"detail": err.Error()}, "error: server: %v", err)), true
	}
	tasks := sc.TaskChain()
	if len(tasks) == 0 {
		return note.Of(note.New("schedule_empty", "error: no tasks")), true
	}
	if resumed {
		if late := s.now().Sub(run.Due); late > resumeLimit {
			return summary(run, note.Newf("schedule_overdue", note.Params{"minutes": int(late.Round(time.Minute) / time.Minute)},
				"the controller restarted mid-chain and the rest was %s overdue; not run", late.Round(time.Minute))), true
		}
		log.Printf("scheduler: carrying on chain %d at task %d", sc.ID, run.Next+1)
	}
	for first := true; run.Next < len(tasks); first = false {
		i, t := run.Next, tasks[run.Next]
		wait := time.Duration(t.TimeOffset) * time.Second
		if first && carried {
			wait = run.Due.Sub(s.now())
		}
		if wait > s.hold() {
			// Nothing is held meanwhile: a schedule deleted or changed during
			// its delay leaves nothing behind.
			s.park(sc.ID, run.Generation, resumed)
			return nil, false
		} else if wait > 0 {
			if err := s.sleep(ctx, wait); err != nil {
				return nil, false
			}
		}
		ok, said, live := s.step(ctx, sc, run, t)
		if !live || !ok && ctx.Err() != nil {
			return nil, false // cancelled, or cut short by the controller going away: run it again
		}
		gone := said.Code == serverUnavailable.Code
		aborted := !gone && !ok && !t.ContinueOnFailure
		did(run, i+1, t.Action, said, aborted)
		if gone || aborted {
			break
		}
		run.Next, run.Backup = i+1, 0
		if run.Next < len(tasks) {
			run.Due = s.now().Add(time.Duration(tasks[run.Next].TimeOffset) * time.Second)
		}
		if !s.saveRun(sc.ID, run) {
			return nil, false
		}
	}
	if resumed {
		return summary(run, note.New("schedule_resumed", "carried on after the controller restarted")), true
	}
	return summary(run, note.Note{}), true
}

// did records what a task of the chain did. A chain begun by a version without
// notes has none for its first tasks, and gets none for the others.
func did(run *models.ScheduleRun, step int, action models.ScheduleAction, said note.Note, aborted bool) {
	entry, p := fmt.Sprintf("#%d %s: %s", step, action, said), note.Params{"step": step, "action": string(action)}
	if aborted {
		entry += " — chain aborted"
		p["aborted"] = true
	}
	n := note.Newf("schedule_task", p, "%s", entry)
	n.Cause = note.Of(said)
	if len(run.Notes) == len(run.Done) {
		run.Notes = append(run.Notes, n)
	}
	run.Done = append(run.Done, entry)
}

// serverUnavailable is a step's result when its server cannot be read: the
// chain ends there.
var serverUnavailable = note.New("task_server_unavailable", "error: server unavailable")

// step runs one task of a chain, and reports whether it succeeded and a short
// message, or live false when the run was cancelled.
func (s *Scheduler) step(ctx context.Context, sc *models.Schedule, run *models.ScheduleRun, t models.ScheduleTask) (ok bool, said note.Note, live bool) {
	// The commands of a server go one at a time. Each asks its cluster for the
	// server's pod, and all the servers of a remote cluster share one rate
	// limit: a server with many schedules waits for itself, not the others.
	if t.Action == models.SchedCommand {
		done, err := s.takeTurn(ctx, sc.ServerID)
		if err != nil {
			return false, said, false
		}
		defer done()
	}
	// Cancellation is checked after every delay, immediately before the
	// task. Already dispatched side effects (notably backups) remain
	// independent operations; cancelling never deletes their records.
	if active, err := s.active(ctx, sc.ID, run.Generation); err != nil || !active {
		return false, said, false
	}
	srv, err := read(ctx, s, func() (*models.Server, error) { return s.Store.GetServer(sc.ServerID) })
	if err != nil {
		return false, serverUnavailable, true
	}
	if t.Action == models.SchedBackup && run.Backup != 0 {
		// Carried on while waiting for its backup: that one, not another.
		ok, said = result(s.awaitBackup(ctx, run.Backup, sc.ID, run.Generation))
		return ok, said, true
	}
	ok, said = s.runTask(ctx, srv, sc, t, func(id uint) error {
		run.Backup = id
		if !s.saveRun(sc.ID, run) {
			return errors.New("schedule cancelled or checkpoint unavailable")
		}
		return s.awaitBackup(ctx, id, sc.ID, run.Generation)
	})
	return ok, said, true
}

// summary is a chain's status: what each task did, and what there is to say
// of the whole.
func summary(run *models.ScheduleRun, remark note.Note) note.List {
	out := strings.Join(run.Done, "; ")
	switch {
	case remark.Code == "":
	case out == "":
		out = remark.String()
	default:
		out += " (" + remark.String() + ")"
	}
	if len(run.Notes) != len(run.Done) {
		return note.Of(note.Text(out))
	}
	return note.Read(out, run.Notes.And(remark))
}

func (s *Scheduler) saveRun(id uint, run *models.ScheduleRun) bool {
	saved, err := s.Store.SaveScheduleRun(id, run)
	if err != nil {
		log.Printf("scheduler: save chain %d: %v", id, err)
	}
	return err == nil && saved
}

func (s *Scheduler) active(ctx context.Context, id uint, generation uint64) (bool, error) {
	return read(ctx, s, func() (bool, error) { return s.Store.ScheduleRunActive(id, generation) })
}

// readTries is how many times in a row a chain reads the database, backupPoll
// apart, before it takes it as unreadable: about ten minutes, past the restart
// of a database.
const readTries = 120

// read reads the database for a chain under way. One that does not answer for a
// moment is no reason to leave the server where the chain has brought it,
// stopped for one: it is asked again. ErrNotFound is an answer.
func read[T any](ctx context.Context, s *Scheduler, get func() (T, error)) (T, error) {
	for try := 1; ; try++ {
		v, err := get()
		if err == nil || errors.Is(err, store.ErrNotFound) || try == readTries {
			return v, err
		}
		log.Printf("scheduler: the database did not answer a chain, which waits for it: %v", err)
		if serr := s.sleep(ctx, backupPoll); serr != nil {
			return v, serr
		}
	}
}

func result(err error) (bool, note.Note) {
	if err == nil {
		return true, note.New("task_ok", "ok")
	}
	msg := cut(err.Error())
	failed := note.Newf("task_failed", nil, "error: %s", msg)
	var why note.Note
	if errors.As(err, &why) {
		failed.Cause = note.Of(why).Map(cut)
	} else {
		failed.Params = note.Params{"detail": msg}
	}
	return false, failed
}

func cut(msg string) string {
	r := []rune(msg)
	if len(r) <= maxStepError {
		return msg
	}
	return string(r[:maxStepError]) + "…"
}

// maxStepError is how much of a step's error a chain's status keeps: the status
// holds up to every step's, and is written to the audit log and the activity.
const maxStepError = 300

// runTask performs a single task and reports whether it succeeded plus a short
// message. Nothing runs on a suspended server, which its owner's schedules must
// not touch any more than they can: a power action would lift the suspension,
// and each backup's retention pushes out a snapshot from before it (skipped,
// not a failure).
func (s *Scheduler) runTask(ctx context.Context, srv *models.Server, sc *models.Schedule, t models.ScheduleTask, backupRequested func(uint) error) (bool, note.Note) {
	if srv.Suspended() {
		return true, note.New("task_skipped_suspended", "skipped (server suspended)")
	}
	// Starting a server mid-transfer puts a pod back on the volume the transfer
	// is waiting to have to itself, and the transfer then waits for good. The
	// API refuses it; the scheduler has to as well.
	if t.Action == models.SchedStart || t.Action == models.SchedRestart {
		if srv.Transfer != nil {
			return false, note.New("task_skipped_transfer", "skipped (the server is being transferred to another cluster)")
		}
	}
	var err error
	switch t.Action {
	case models.SchedStart:
		err = s.Exec.Start(ctx, srv)
	case models.SchedStop:
		err = s.Exec.Stop(ctx, srv)
	case models.SchedRestart:
		err = s.Exec.Restart(ctx, srv)
	case models.SchedCommand:
		err = s.Exec.Command(ctx, srv, t.Payload)
	case models.SchedBackup:
		var id uint
		if id, err = s.Exec.Backup(ctx, srv, sc); err == nil {
			err = backupRequested(id)
		}
	default:
		return false, note.Newf("task_unknown", nil, "error: unknown action %s", t.Action)
	}
	return result(err)
}

// awaitBackup waits for the backup a step requested to end, so that the next
// step runs after it rather than alongside it. A chain that stops the server,
// backs it up and starts it again used to start it while the backup was still
// being taken -- copying a running game, the one thing the chain was written to
// avoid -- and one that paused the game's saves for a backup resumed them
// before anything had been copied. The step fails with the backup.
func (s *Scheduler) awaitBackup(ctx context.Context, id, scheduleID uint, generation uint64) error {
	deadline := s.now().Add(backupWait)
	for {
		if active, err := s.active(ctx, scheduleID, generation); err != nil || !active {
			return errors.New("schedule cancelled or checkpoint unavailable")
		}
		b, err := read(ctx, s, func() (*models.Backup, error) { return s.Store.GetBackup(id) })
		switch {
		case errors.Is(err, store.ErrNotFound):
			return note.New("task_backup_deleted", "the backup was deleted before it finished")
		case err != nil:
			return err
		}
		switch b.Phase {
		case models.BackupSucceeded, models.BackupDeleting:
			// Deleting is a succeeded backup someone has since asked to remove.
			return nil
		case models.BackupFailed:
			// The status and the activity are read with view access alone.
			return note.New("task_backup_failed", "the backup failed").Because(backup.PublicNotes(b)...)
		}
		if !s.now().Before(deadline) {
			return note.Newf("task_backup_unfinished", note.Params{"hours": int(backupWait / time.Hour)}, "the backup had not finished after %s", backupWait)
		}
		if err := s.sleep(ctx, backupPoll); err != nil {
			return err
		}
	}
}

// acquire marks a schedule as in-flight, returning false if it already is.
func (s *Scheduler) acquire(id uint) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inflight[id] {
		return false
	}
	s.inflight[id] = true
	return true
}

func (s *Scheduler) release(id uint) {
	s.mu.Lock()
	delete(s.inflight, id)
	s.mu.Unlock()
}

func (s *Scheduler) hold() time.Duration {
	if s.Hold > 0 {
		return s.Hold
	}
	return DefaultHold
}

// park notes that a chain is left to a later Tick of this Scheduler.
func (s *Scheduler) park(id uint, generation uint64, resumed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.parked == nil {
		s.parked = map[uint]parked{}
	}
	s.parked[id] = parked{generation, resumed}
}

// unpark reports whether the chain sc runs comes from another controller,
// rather than from a delay this one left it to wait for.
func (s *Scheduler) unpark(sc *models.Schedule) (resumed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.parked[sc.ID]
	delete(s.parked, sc.ID)
	return !ok || p.generation != sc.Run.Generation || p.resumed
}

// forgetEnded drops the parked chains that were cancelled, or whose schedule
// is gone.
func (s *Scheduler) forgetEnded(scs []models.Schedule) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.parked) == 0 {
		return
	}
	running := map[uint]bool{}
	for i := range scs {
		running[scs[i].ID] = scs[i].Run != nil
	}
	for id := range s.parked {
		if !running[id] {
			delete(s.parked, id)
		}
	}
}

// takeTurn waits until no other chain sends a command to the server, and
// returns what gives the turn back.
func (s *Scheduler) takeTurn(ctx context.Context, server uint) (done func(), err error) {
	s.mu.Lock()
	t := s.turns[server]
	if t == nil {
		if s.turns == nil {
			s.turns = map[uint]*turn{}
		}
		t = &turn{free: make(chan struct{}, 1)}
		t.free <- struct{}{}
		s.turns[server] = t
	}
	t.users++
	s.mu.Unlock()
	leave := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if t.users--; t.users == 0 {
			delete(s.turns, server)
		}
	}
	select {
	case <-t.free:
		return func() { t.free <- struct{}{}; leave() }, nil
	case <-ctx.Done():
		leave()
		return nil, ctx.Err()
	}
}

func (s *Scheduler) sleep(ctx context.Context, d time.Duration) error {
	if s.Sleep != nil {
		return s.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Scheduler) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}
