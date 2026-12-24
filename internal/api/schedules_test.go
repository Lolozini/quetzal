package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
)

// newServerForSchedules sets up an admin, creates a server, and returns its
// schedules base URL.
func newServerForSchedules(t *testing.T) (string, *http.Client, string) {
	t.Helper()
	srv, admin := newTestServer(t)
	post(t, admin, srv.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})
	var created struct{ ID uint }
	r := post(t, admin, srv.URL+"/api/servers", map[string]any{"name": "sched", "template": "generic-process"})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("create server = %d", r.StatusCode)
	}
	json.NewDecoder(r.Body).Decode(&created)
	return srv.URL, admin, srv.URL + "/api/servers/" + itoa(created.ID) + "/schedules"
}

func TestScheduleChainCreate(t *testing.T) {
	_, admin, base := newServerForSchedules(t)

	r := post(t, admin, base, map[string]any{
		"name": "graceful restart", "cron": "0 5 * * *", "enabled": true,
		"tasks": []map[string]any{
			{"action": "command", "payload": "say restarting"},
			{"action": "stop", "timeOffset": 30},
			{"action": "backup", "timeOffset": 10},
			{"action": "start"},
		},
	})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("create chain = %d", r.StatusCode)
	}
	var sc models.Schedule
	json.NewDecoder(r.Body).Decode(&sc)
	if len(sc.Tasks) != 4 {
		t.Fatalf("tasks = %d, want 4", len(sc.Tasks))
	}
	if sc.Tasks[1].Action != models.SchedStop || sc.Tasks[1].TimeOffset != 30 {
		t.Errorf("task 2 = %+v, want stop@30s", sc.Tasks[1])
	}
	// The legacy Action mirrors the first task for old clients.
	if sc.Action != models.SchedCommand {
		t.Errorf("mirrored action = %q, want command", sc.Action)
	}
	if sc.NextRun == nil {
		t.Error("enabled schedule should have a NextRun")
	}
}

func TestScheduleLegacySingleActionStillWorks(t *testing.T) {
	_, admin, base := newServerForSchedules(t)
	// Old clients send a bare action/payload with no tasks.
	r := post(t, admin, base, map[string]any{
		"name": "nightly", "cron": "0 4 * * *", "action": "restart", "enabled": true,
	})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("legacy create = %d", r.StatusCode)
	}
	var sc models.Schedule
	json.NewDecoder(r.Body).Decode(&sc)
	if len(sc.Tasks) != 1 || sc.Tasks[0].Action != models.SchedRestart {
		t.Errorf("legacy action not normalized into a 1-task chain: %+v", sc.Tasks)
	}
}

func TestScheduleChainValidation(t *testing.T) {
	_, admin, base := newServerForSchedules(t)

	cases := []struct {
		name string
		body map[string]any
	}{
		{"command without payload", map[string]any{"name": "a", "cron": "* * * * *",
			"tasks": []map[string]any{{"action": "command"}}}},
		{"unknown action", map[string]any{"name": "a", "cron": "* * * * *",
			"tasks": []map[string]any{{"action": "explode"}}}},
		{"negative offset", map[string]any{"name": "a", "cron": "* * * * *",
			"tasks": []map[string]any{{"action": "stop", "timeOffset": -1}}}},
		{"offset too large", map[string]any{"name": "a", "cron": "* * * * *",
			"tasks": []map[string]any{{"action": "stop", "timeOffset": 999999}}}},
		{"no tasks at all", map[string]any{"name": "a", "cron": "* * * * *"}},
		{"bad cron", map[string]any{"name": "a", "cron": "nope",
			"tasks": []map[string]any{{"action": "stop"}}}},
	}
	for _, c := range cases {
		r := post(t, admin, base, c.body)
		if r.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", c.name, r.StatusCode)
		}
	}
}

// A schedule whose cron repeats faster than the controller's tick, or never
// comes round (a zero next run, always due), fired on every tick, and a server
// could have any number of them: one tenant kept the loop, the database and the
// kube API that every tenant shares busy.
func TestScheduleFiringAndCountAreBounded(t *testing.T) {
	_, admin, base := newServerForSchedules(t)
	tasks := []map[string]any{{"action": "restart"}}

	for _, cron := range []string{"@every 1s", "@every 59s", "@every -1h", "0 0 30 2 *"} {
		r := post(t, admin, base, map[string]any{"name": "x", "cron": cron, "enabled": true, "tasks": tasks})
		r.Body.Close()
		if r.StatusCode != http.StatusBadRequest {
			t.Errorf("cron %q = %d, want 400", cron, r.StatusCode)
		}
	}

	// A disabled one fires nothing; arming it is what is refused.
	r := post(t, admin, base, map[string]any{"name": "off", "cron": "@every 1s", "enabled": false, "tasks": tasks})
	var off models.Schedule
	json.NewDecoder(r.Body).Decode(&off)
	r.Body.Close()
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("disabled schedule = %d, want 201", r.StatusCode)
	}
	pr := doPatch(t, admin, base+"/"+itoa(off.ID), map[string]any{"enabled": true})
	pr.Body.Close()
	if pr.StatusCode != http.StatusBadRequest {
		t.Errorf("enabling @every 1s = %d, want 400", pr.StatusCode)
	}

	for i := 1; i < models.MaxSchedulesPerServer; i++ {
		cron := "0 4 * * *"
		if i == 1 {
			cron = "@every 1m"
		}
		r := post(t, admin, base, map[string]any{"name": "x", "cron": cron, "enabled": true, "tasks": tasks})
		r.Body.Close()
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("schedule %d (%s) = %d, want 201", i+1, cron, r.StatusCode)
		}
	}
	r = post(t, admin, base, map[string]any{"name": "one too many", "cron": "0 4 * * *", "enabled": true, "tasks": tasks})
	r.Body.Close()
	if r.StatusCode != http.StatusConflict {
		t.Errorf("schedule past the cap = %d, want 409", r.StatusCode)
	}
}

func TestScheduleUpdateToChain(t *testing.T) {
	_, admin, base := newServerForSchedules(t)
	r := post(t, admin, base, map[string]any{"name": "x", "cron": "0 4 * * *", "action": "restart", "enabled": true})
	var sc models.Schedule
	json.NewDecoder(r.Body).Decode(&sc)

	pr := doPatch(t, admin, base+"/"+itoa(sc.ID), map[string]any{
		"name": "x", "cron": "0 4 * * *", "enabled": true,
		"tasks": []map[string]any{
			{"action": "stop"},
			{"action": "start", "timeOffset": 5},
		},
	})
	if pr.StatusCode != http.StatusOK {
		t.Fatalf("update = %d", pr.StatusCode)
	}
	var updated models.Schedule
	json.NewDecoder(pr.Body).Decode(&updated)
	if len(updated.Tasks) != 2 || updated.Tasks[1].TimeOffset != 5 {
		t.Errorf("updated tasks = %+v, want 2 with start@5s", updated.Tasks)
	}
}

// TestSchedulePatchIsPartial pins PATCH semantics: a body that touches one field
// must leave the others alone. Decoding straight into the create request made an
// omitted "enabled" read as false, so a client renaming a schedule silently
// stopped it — 200, no warning, backups quietly no longer running.
func TestSchedulePatchIsPartial(t *testing.T) {
	_, admin, base := newServerForSchedules(t)
	r := post(t, admin, base, map[string]any{
		"name": "nightly", "cron": "0 3 * * *", "enabled": true,
		"tasks": []map[string]any{{"action": "backup"}},
	})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("create schedule = %d", r.StatusCode)
	}
	var sc struct{ ID uint }
	json.NewDecoder(r.Body).Decode(&sc)
	r.Body.Close()

	patch := func(body map[string]any) (int, map[string]any) {
		t.Helper()
		b, _ := json.Marshal(body)
		req, _ := http.NewRequest(http.MethodPatch, base+"/"+itoa(sc.ID), bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		resp, err := admin.Do(req)
		if err != nil {
			t.Fatalf("PATCH: %v", err)
		}
		defer resp.Body.Close()
		var out map[string]any
		json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	// Renaming must not disable the schedule.
	code, out := patch(map[string]any{"name": "renamed"})
	if code != http.StatusOK {
		t.Fatalf("rename PATCH = %d, want 200", code)
	}
	if out["enabled"] != true {
		t.Errorf("rename silently disabled the schedule: enabled=%v", out["enabled"])
	}
	if out["cron"] != "0 3 * * *" {
		t.Errorf("rename lost the cron: %v", out["cron"])
	}
	if tasks, _ := out["tasks"].([]any); len(tasks) != 1 {
		t.Errorf("rename lost the task chain: %v", out["tasks"])
	}

	// Disabling on its own works and keeps everything else.
	code, out = patch(map[string]any{"enabled": false})
	if code != http.StatusOK {
		t.Fatalf("disable PATCH = %d, want 200", code)
	}
	if out["enabled"] != false {
		t.Errorf("enabled=%v, want false", out["enabled"])
	}
	if out["name"] != "renamed" {
		t.Errorf("disable lost the name: %v", out["name"])
	}
	if out["nextRun"] != nil {
		t.Errorf("disabled schedule kept nextRun=%v", out["nextRun"])
	}

	// And re-enabling restores a next fire time.
	if code, out = patch(map[string]any{"enabled": true}); code != http.StatusOK || out["nextRun"] == nil {
		t.Errorf("re-enable = %d, nextRun=%v", code, out["nextRun"])
	}
}

// A schedule's cron was read in the control plane's zone — UTC in a container —
// so "0 4 * * *" fired at 4am UTC, which is 6am in Paris in summer, with nothing
// saying so. The zone is now part of the schedule.
func TestScheduleCarriesATimeZone(t *testing.T) {
	_, admin, base := newServerForSchedules(t)

	r := post(t, admin, base, map[string]any{
		"name": "nightly", "cron": "0 4 * * *", "enabled": true, "timezone": "Europe/Paris",
		"tasks": []map[string]any{{"action": "restart"}},
	})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d", r.StatusCode)
	}
	var sc models.Schedule
	json.NewDecoder(r.Body).Decode(&sc)
	if sc.Timezone != "Europe/Paris" {
		t.Errorf("timezone = %q, want Europe/Paris", sc.Timezone)
	}
	if sc.NextRun == nil {
		t.Fatal("an enabled schedule should have a next run")
	}
	// 04:00 in Paris is 02:00 or 03:00 UTC depending on the season — never 04:00.
	if h := sc.NextRun.UTC().Hour(); h == 4 {
		t.Errorf("next run is %s: the zone was ignored", sc.NextRun.UTC())
	}

	// A zone that does not exist is refused rather than silently falling back.
	if rr := post(t, admin, base, map[string]any{
		"name": "bad zone", "cron": "0 4 * * *", "enabled": true, "timezone": "Mars/Olympus",
		"tasks": []map[string]any{{"action": "restart"}},
	}); rr.StatusCode != http.StatusBadRequest {
		t.Errorf("unknown zone = %d, want 400", rr.StatusCode)
	}

	// It survives a partial PATCH that does not mention it, and can be changed.
	if rr := doPatch(t, admin, base+"/"+itoa(sc.ID), map[string]any{"name": "renamed"}); rr.StatusCode != http.StatusOK {
		t.Fatalf("rename = %d", rr.StatusCode)
	}
	var after models.Schedule
	rr := doPatch(t, admin, base+"/"+itoa(sc.ID), map[string]any{"timezone": "Asia/Tokyo"})
	if rr.StatusCode != http.StatusOK {
		t.Fatalf("change zone = %d", rr.StatusCode)
	}
	json.NewDecoder(rr.Body).Decode(&after)
	if after.Timezone != "Asia/Tokyo" || after.Name != "renamed" {
		t.Errorf("after patches: zone=%q name=%q", after.Timezone, after.Name)
	}
}

// A schedule's own backup retention is an administrator's to give: it holds
// that much more of the bucket. The server's owner keeps it through an edit,
// and may drop it.
func TestScheduleRetentionIsAnAdminsToGive(t *testing.T) {
	ts, admin := newTestServer(t)
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"}).Body.Close()
	post(t, admin, ts.URL+"/api/users", map[string]any{"username": "alice", "password": "password123", "maxServers": 1}).Body.Close()
	jar, _ := cookiejar.New(nil)
	alice := &http.Client{Jar: jar}
	post(t, alice, ts.URL+"/api/login", map[string]string{"username": "alice", "password": "password123"}).Body.Close()
	var srv struct{ ID uint }
	decodeBody(t, post(t, alice, ts.URL+"/api/servers", map[string]any{"name": "hers", "template": "generic-process", "memory": "1Gi"}), &srv)
	base := ts.URL + "/api/servers/" + itoa(srv.ID) + "/schedules"

	body := func(keep int) map[string]any {
		return map[string]any{"name": "monthly", "cron": "0 0 1 * *", "enabled": true, "keepLast": keep,
			"tasks": []map[string]any{{"action": "backup"}}}
	}
	status := func(r *http.Response) int { r.Body.Close(); return r.StatusCode }
	if got := status(post(t, alice, base, body(12))); got != http.StatusForbidden {
		t.Errorf("the owner gave a schedule a retention: %d, want 403", got)
	}
	for _, keep := range []int{-1, models.MaxScheduleKeepLast + 1} {
		if got := status(post(t, admin, base, body(keep))); got != http.StatusBadRequest {
			t.Errorf("keepLast %d = %d, want 400", keep, got)
		}
	}
	var sc models.Schedule
	decodeBody(t, post(t, admin, base, body(12)), &sc)
	if sc.KeepLast != 12 {
		t.Fatalf("keepLast = %d, want 12", sc.KeepLast)
	}
	one := base + "/" + itoa(sc.ID)
	for _, c := range []struct {
		patch  map[string]any
		status int
		keep   int
	}{
		{map[string]any{"name": "first of the month"}, http.StatusOK, 12},
		{map[string]any{"keepLast": 13}, http.StatusForbidden, 12},
		{map[string]any{"keepLast": 0}, http.StatusOK, 0},
	} {
		if got := status(doPatch(t, alice, one, c.patch)); got != c.status {
			t.Errorf("PATCH %v = %d, want %d", c.patch, got, c.status)
		}
		var list []models.Schedule
		getJSON(t, alice, base, &list)
		if len(list) != 1 || list[0].KeepLast != c.keep {
			t.Errorf("after PATCH %v: %+v, want keepLast %d", c.patch, list, c.keep)
		}
	}
}

// A schedule's texts are bounded, and the refusal says which one and by how
// much; what a normal schedule holds is far below.
func TestScheduleTextsAreBounded(t *testing.T) {
	_, admin, base := newServerForSchedules(t)
	body := func(name, cron, command string) map[string]any {
		return map[string]any{"name": name, "cron": cron, "enabled": true,
			"tasks": []map[string]any{{"action": "stop"}, {"action": "command", "payload": command}}}
	}
	long := func(n int) string { return strings.Repeat("é", n) }
	minutes := "0" + strings.Repeat(",1", models.MaxScheduleCronLen/2) + " * * * *"
	type answer struct {
		ID     uint
		Code   string
		Params map[string]any
	}
	send := func(r *http.Response) (a answer) {
		defer r.Body.Close()
		_ = json.NewDecoder(r.Body).Decode(&a)
		return a
	}
	full := send(post(t, admin, base, body(long(models.MaxScheduleNameLen), "0 4 * * *", long(models.MaxScheduleCommandLen))))
	if full.ID == 0 {
		t.Fatalf("a schedule at the limits was refused: %+v", full)
	}
	stray := body("x", "0 4 * * *", "say hi")
	stray["tasks"] = []map[string]any{{"action": "start", "payload": long(models.MaxScheduleCommandLen + 1)}}
	for what, c := range map[string]struct {
		body map[string]any
		code string
		max  float64
	}{
		"name":                              {body(long(models.MaxScheduleNameLen+1), "0 4 * * *", "say hi"), "name_too_long", models.MaxScheduleNameLen},
		"cron":                              {body("x", minutes, "say hi"), "cron_invalid", 0},
		"command":                           {body("x", "0 4 * * *", long(models.MaxScheduleCommandLen+1)), "task_command_too_long", models.MaxScheduleCommandLen},
		"payload of a task that takes none": {stray, "task_command_too_long", models.MaxScheduleCommandLen},
	} {
		for how, r := range map[string]*http.Response{
			"create": post(t, admin, base, c.body),
			"update": doPatch(t, admin, base+"/"+itoa(full.ID), c.body),
		} {
			got := send(r)
			if r.StatusCode != http.StatusBadRequest || got.Code != c.code || c.max != 0 && got.Params["max"] != c.max {
				t.Errorf("%s, %s too long: %d %+v, want 400 %s", how, what, r.StatusCode, got, c.code)
			}
		}
	}
}

// A schedule saved before the limits can still be turned off as it is, and not
// on again.
func TestAnOverlongScheduleCanBeDisabled(t *testing.T) {
	ts, admin, st := newTestServerStore(t)
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})
	var created struct{ ID uint }
	json.NewDecoder(post(t, admin, ts.URL+"/api/servers", map[string]any{"name": "sched", "template": "generic-process"}).Body).Decode(&created)
	sc := &models.Schedule{ServerID: created.ID, Name: strings.Repeat("n", models.MaxScheduleNameLen+1), Cron: "0 4 * * *", Enabled: true,
		Tasks: []models.ScheduleTask{{Action: models.SchedStop}}}
	if err := st.CreateSchedule(sc); err != nil {
		t.Fatal(err)
	}
	url := ts.URL + "/api/servers/" + itoa(created.ID) + "/schedules/" + itoa(sc.ID)
	if r := doPatch(t, admin, url, map[string]any{"enabled": false}); r.StatusCode != http.StatusOK {
		t.Errorf("disabling it = %d, want 200", r.StatusCode)
	}
	if r := doPatch(t, admin, url, map[string]any{"enabled": true}); r.StatusCode != http.StatusBadRequest {
		t.Errorf("enabling it = %d, want 400", r.StatusCode)
	}
}
