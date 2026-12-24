package api

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lolozini/quetzal/internal/apierr"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/note"
	"github.com/lolozini/quetzal/internal/scheduler"
	"github.com/lolozini/quetzal/internal/store"
)

func (s *Server) handleListSchedules(w http.ResponseWriter, r *http.Request) {
	srv, ok := s.requireServer(w, r, models.PermView)
	if !ok {
		return
	}
	scs, err := s.Store.ListSchedulesForServer(srv.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, scs)
}

type scheduleRequest struct {
	Name string `json:"name"`
	Cron string `json:"cron"`
	// Tasks is the ordered chain. For backward compatibility, a single legacy
	// Action/Payload (with no Tasks) is accepted and normalized into one task.
	Tasks   []models.ScheduleTask `json:"tasks"`
	Action  models.ScheduleAction `json:"action"`
	Payload string                `json:"payload"`
	Enabled bool                  `json:"enabled"`
	// Timezone is the IANA zone the cron is read in; empty keeps the control
	// plane's own, which in a container is UTC.
	Timezone string `json:"timezone"`
	// KeepLast is a retention of the schedule's own for its backups; 0 leaves
	// them under the panel's.
	KeepLast int `json:"keepLast"`
}

// schedulePatch is the update body. Every field is optional: PATCH edits what
// the caller sent and leaves the rest alone. Decoding straight into
// scheduleRequest instead made an omitted "enabled" read as false, silently
// disabling the schedule — a backup chain would just stop running, with a 200
// and no warning.
type schedulePatch struct {
	Name     *string                `json:"name"`
	Cron     *string                `json:"cron"`
	Tasks    *[]models.ScheduleTask `json:"tasks"`
	Action   *models.ScheduleAction `json:"action"`
	Payload  *string                `json:"payload"`
	Enabled  *bool                  `json:"enabled"`
	Timezone *string                `json:"timezone"`
	KeepLast *int                   `json:"keepLast"`
}

func (s *Server) handleCreateSchedule(w http.ResponseWriter, r *http.Request) {
	srv, ok := s.requireServer(w, r, models.PermSchedules)
	if !ok {
		return
	}
	var req scheduleRequest
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	tasks, err := validateSchedule(req)
	if err == nil {
		err = checkScheduleTexts(req.Name, req.Cron, tasks)
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.authorizeTasks(r, srv, tasks); err != nil {
		writeErr(w, http.StatusForbidden, err)
		return
	}
	if !authorizeKeepLast(w, r, req.KeepLast, 0) {
		return
	}
	sc := &models.Schedule{
		ServerID: srv.ID,
		Name:     req.Name,
		Cron:     req.Cron,
		Timezone: strings.TrimSpace(req.Timezone),
		Tasks:    tasks,
		Action:   tasks[0].Action, // mirror the first task for legacy display
		Payload:  tasks[0].Payload,
		Enabled:  req.Enabled,
		KeepLast: req.KeepLast,
	}
	if sc.Enabled {
		if nr, err := scheduler.NextRunIn(sc.Cron, time.Now(), sc.Timezone); err == nil {
			sc.NextRun = &nr
		}
	}
	if err := s.Store.CreateSchedule(sc); err != nil {
		if errors.Is(err, store.ErrTooManySchedules) {
			writeErr(w, http.StatusConflict, apierr.Newf("schedule_limit_reached", apierr.Params{"max": models.MaxSchedulesPerServer},
				"%v; delete one first", err))
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	s.auditNote(r, srv.ID, "schedule.create", scheduleSaved(sc, tasks))
	writeJSON(w, http.StatusCreated, sc)
}

func (s *Server) handleUpdateSchedule(w http.ResponseWriter, r *http.Request) {
	sc, srv, ok := s.lookupSchedule(w, r, models.PermSchedules)
	if !ok {
		return
	}
	var patch schedulePatch
	if err := decodeJSON(r, &patch); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	// Seed the request from what is stored, then overlay only the fields the
	// caller actually sent, so a partial PATCH edits one thing instead of
	// resetting the rest to their zero values.
	req := scheduleRequest{
		Name: sc.Name, Cron: sc.Cron, Tasks: sc.TaskChain(), Enabled: sc.Enabled,
		Timezone: sc.Timezone, KeepLast: sc.KeepLast,
	}
	if patch.Name != nil {
		req.Name = *patch.Name
	}
	if patch.Cron != nil {
		req.Cron = *patch.Cron
	}
	if patch.Tasks != nil {
		req.Tasks = *patch.Tasks
	}
	if patch.Action != nil {
		req.Action, req.Tasks = *patch.Action, nil
		if patch.Payload != nil {
			req.Payload = *patch.Payload
		}
	}
	if patch.Enabled != nil {
		req.Enabled = *patch.Enabled
	}
	if patch.Timezone != nil {
		req.Timezone = *patch.Timezone
	}
	if patch.KeepLast != nil {
		req.KeepLast = *patch.KeepLast
	}
	tasks, err := validateSchedule(req)
	// One saved before these limits can still be disabled as it is.
	if err == nil && (req.Enabled || req.Name != sc.Name || req.Cron != sc.Cron || !sameChain(sc.TaskChain(), tasks)) {
		err = checkScheduleTexts(req.Name, req.Cron, tasks)
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	// Turning a schedule off, or renaming it, causes nothing to run: a subuser
	// watching a task misbehave can stop it whether or not they could have
	// written it. Anything that changes what runs, when it runs or how many of
	// its backups are kept — or that arms it again — is authorized like a fresh
	// chain: on a disabled schedule it would wait for the owner to enable it.
	if req.Enabled || !sameChain(sc.TaskChain(), tasks) || req.Cron != sc.Cron ||
		strings.TrimSpace(req.Timezone) != sc.Timezone || req.KeepLast != sc.KeepLast {
		if err := s.authorizeTasks(r, srv, tasks); err != nil {
			writeErr(w, http.StatusForbidden, err)
			return
		}
	}
	if !authorizeKeepLast(w, r, req.KeepLast, sc.KeepLast) {
		return
	}
	sc.KeepLast = req.KeepLast
	sc.Name, sc.Cron, sc.Enabled = req.Name, req.Cron, req.Enabled
	sc.Timezone = strings.TrimSpace(req.Timezone)
	sc.Tasks = tasks
	sc.Action, sc.Payload = tasks[0].Action, tasks[0].Payload
	// Recompute the next fire time from the (possibly changed) cron; clear it when
	// disabled so the scheduler won't fire it.
	sc.NextRun = nil
	if sc.Enabled {
		if nr, err := scheduler.NextRunIn(sc.Cron, time.Now(), sc.Timezone); err == nil {
			sc.NextRun = &nr
		}
	}
	if err := s.Store.UpdateSchedule(sc); err != nil {
		if errors.Is(err, store.ErrScheduleActive) {
			writeErr(w, http.StatusConflict, err)
		} else if errors.Is(err, store.ErrNotFound) {
			writeCode(w, http.StatusNotFound, "schedule_not_found", "schedule not found")
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	s.auditNote(r, sc.ServerID, "schedule.update", scheduleSaved(sc, tasks))
	writeJSON(w, http.StatusOK, sc)
}

func (s *Server) handleDeleteSchedule(w http.ResponseWriter, r *http.Request) {
	sc, _, ok := s.lookupSchedule(w, r, models.PermSchedules)
	if !ok {
		return
	}
	if err := s.Store.DeleteSchedule(sc.ID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, sc.ServerID, "schedule.delete", sc.Name)
	w.WriteHeader(http.StatusNoContent)
}

// lookupSchedule resolves {sid}, checks `perm` on the parent server, and that
// the schedule belongs to it. The server is returned as well, because the task
// chain has to be authorized against it (see authorizeTasks).
func (s *Server) lookupSchedule(w http.ResponseWriter, r *http.Request, perm string) (*models.Schedule, *models.Server, bool) {
	srv, ok := s.requireServer(w, r, perm)
	if !ok {
		return nil, nil, false
	}
	sid, ok := pathID(r, "sid")
	if !ok {
		writeCode(w, http.StatusBadRequest, "invalid_id", "invalid schedule id")
		return nil, nil, false
	}
	sc, err := s.Store.GetSchedule(sid)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeCode(w, http.StatusNotFound, "schedule_not_found", "schedule not found")
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return nil, nil, false
	}
	if sc.ServerID != srv.ID {
		writeCode(w, http.StatusNotFound, "schedule_not_found", "schedule not found")
		return nil, nil, false
	}
	return sc, srv, true
}

// authorizeKeepLast settles who gives a schedule a retention of its own: an
// administrator, as they set the panel's. Its backups are counted apart from
// the server's others, so each such schedule holds that much more of the
// operator's bucket. Someone else editing the schedule keeps what it has, and
// may go back to the panel's.
func authorizeKeepLast(w http.ResponseWriter, r *http.Request, keep, prev int) bool {
	if keep == 0 || keep == prev || userFrom(r.Context()).HasAdminPerm(models.AdminPermServers) {
		return true
	}
	writeError(w, http.StatusForbidden, "only an administrator can give a schedule its own backup retention")
	return false
}

// taskPermission maps a scheduled action to the permission needed to perform it
// by hand. An action it does not know returns false, and authorizeTasks refuses
// it: validateSchedule already rejects unknown actions, so this only matters the
// day someone adds one — and then it has to be granted a permission here rather
// than arriving unguarded.
func taskPermission(a models.ScheduleAction) (string, bool) {
	switch a {
	case models.SchedStart, models.SchedStop, models.SchedRestart:
		return models.PermPower, true
	case models.SchedCommand:
		return models.PermConsole, true
	case models.SchedBackup:
		return models.PermBackups, true
	}
	return "", false
}

// sameChain reports whether two task chains would run the same thing.
func sameChain(a, b []models.ScheduleTask) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// authorizeTasks refuses a chain containing an action the caller could not
// perform directly. Without it "schedules" is the strongest permission there is:
// a subuser who holds it and nothing else could schedule a console command a
// minute out and get the console, power and backups it was never granted.
func (s *Server) authorizeTasks(r *http.Request, srv *models.Server, tasks []models.ScheduleTask) error {
	u := userFrom(r.Context())
	for _, t := range tasks {
		perm, known := taskPermission(t.Action)
		if !known {
			return apierr.Newf("task_action_unknown", apierr.Params{"action": t.Action}, "unknown task action %q", t.Action)
		}
		if s.can(u, srv, perm) {
			continue
		}
		return apierr.Newf("task_permission_missing", apierr.Params{"action": t.Action, "permission": perm}, "scheduling a %q task needs the %q permission on this server", t.Action, perm)
	}
	return nil
}

// validateSchedule checks the request and returns the normalized task chain. A
// legacy single Action/Payload (no Tasks) is accepted and turned into one task.
func validateSchedule(req scheduleRequest) ([]models.ScheduleTask, error) {
	if strings.TrimSpace(req.Name) == "" {
		return nil, apierr.New("name_required", "name is required")
	}
	if _, err := scheduler.LoadZone(req.Timezone); err != nil {
		return nil, err
	}
	if _, err := scheduler.NextRunIn(req.Cron, time.Now(), req.Timezone); err != nil {
		return nil, apierr.Detail("cron_invalid", "invalid cron expression", err)
	}
	// An enabled schedule must not fire on every controller tick. Only an
	// enabled one fires, so one saved before this check can still be disabled.
	if req.Enabled {
		if err := scheduler.CheckFiring(req.Cron, time.Now(), req.Timezone); err != nil {
			return nil, apierr.Detail("cron_invalid", "invalid cron expression", err)
		}
	}
	if req.KeepLast < 0 || req.KeepLast > models.MaxScheduleKeepLast {
		return nil, fmt.Errorf("keepLast must be between 0 (the panel's retention) and %d", models.MaxScheduleKeepLast)
	}
	tasks := req.Tasks
	if len(tasks) == 0 && req.Action != "" {
		tasks = []models.ScheduleTask{{Action: req.Action, Payload: req.Payload}}
	}
	if len(tasks) == 0 {
		return nil, apierr.New("task_required", "at least one task is required")
	}
	if len(tasks) > models.MaxScheduleTasks {
		return nil, apierr.Newf("tasks_too_many", apierr.Params{"max": models.MaxScheduleTasks}, "too many tasks (max %d)", models.MaxScheduleTasks)
	}
	for i, t := range tasks {
		switch t.Action {
		case models.SchedStart, models.SchedStop, models.SchedRestart, models.SchedBackup:
		case models.SchedCommand:
			if strings.TrimSpace(t.Payload) == "" {
				return nil, apierr.Newf("task_command_required", apierr.Params{"task": i + 1}, "task %d: command action requires a payload", i+1)
			}
		default:
			return nil, apierr.Newf("task_action_invalid", apierr.Params{"task": i + 1}, "task %d: action must be start|stop|restart|command|backup", i+1)
		}
		if t.TimeOffset < 0 || t.TimeOffset > models.MaxTaskOffsetSeconds {
			return nil, apierr.Newf("task_delay_invalid", apierr.Params{"task": i + 1, "max": models.MaxTaskOffsetSeconds}, "task %d: timeOffset must be 0–%d seconds", i+1, models.MaxTaskOffsetSeconds)
		}
	}
	return tasks, nil
}

// checkScheduleTexts bounds what a schedule stores as text.
func checkScheduleTexts(name, cron string, tasks []models.ScheduleTask) error {
	if utf8.RuneCountInString(name) > models.MaxScheduleNameLen {
		return apierr.Newf("name_too_long", apierr.Params{"max": models.MaxScheduleNameLen}, "name is longer than %d characters", models.MaxScheduleNameLen)
	}
	if utf8.RuneCountInString(cron) > models.MaxScheduleCronLen {
		return apierr.Detail("cron_invalid", "invalid cron expression", fmt.Errorf("it is longer than %d characters", models.MaxScheduleCronLen))
	}
	for i, t := range tasks {
		if utf8.RuneCountInString(t.Payload) > models.MaxScheduleCommandLen {
			return apierr.Newf("task_command_too_long", apierr.Params{"task": i + 1, "max": models.MaxScheduleCommandLen},
				"task %d: the command is longer than %d characters", i+1, models.MaxScheduleCommandLen)
		}
	}
	return nil
}

// summarizeTasks renders a chain for audit/log lines.
//
// A command is shown with what it sends: a schedule edited to run "op mallory"
// every night reads as just "command" otherwise.
func summarizeTasks(tasks []models.ScheduleTask) string {
	parts := taskSummaries(tasks)
	if len(parts) == 1 {
		return parts[0]
	}
	return fmt.Sprintf("%d tasks: %s", len(tasks), strings.Join(parts, "→"))
}

// taskSummaries names each task, a command with its text.
func taskSummaries(tasks []models.ScheduleTask) []string {
	parts := make([]string, len(tasks))
	for i, t := range tasks {
		parts[i] = string(t.Action)
		if t.Action == models.SchedCommand {
			parts[i] += " " + strconv.Quote(clip(t.Payload, 80))
		}
	}
	return parts
}

// scheduleSaved is what the activity says of a schedule made or changed.
func scheduleSaved(sc *models.Schedule, tasks []models.ScheduleTask) note.Note {
	p := note.Params{"schedule": sc.Name, "tasks": taskSummaries(tasks), "cron": sc.Cron}
	text := sc.Name + " (" + summarizeTasks(tasks) + " @ " + sc.Cron + ")"
	if !sc.Enabled {
		p["disabled"] = true
		text += ", disabled"
	}
	return note.Newf("schedule_saved", p, "%s", text)
}

// clip shortens s to at most n runes, marking the cut.
func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
