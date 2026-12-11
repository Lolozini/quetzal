package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"sync"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
)

// loginAs returns a cookie-jar client authenticated as the given user.
func loginAs(t *testing.T, ts string, username, password string) *http.Client {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	if r := post(t, c, ts+"/api/login", map[string]string{"username": username, "password": password}); r.StatusCode != http.StatusOK {
		t.Fatalf("login %s = %d", username, r.StatusCode)
	}
	return c
}

// createUser creates an account an administrator has allowed servers, with no
// bound unless body sets one: most tests are not about quotas. A new account
// otherwise may own none (TestNewAccountsAreClosed).
func createUser(t *testing.T, admin *http.Client, ts string, body map[string]any) {
	t.Helper()
	if _, set := body["maxServers"]; !set {
		body["maxServers"] = models.QuotaUnlimited
	}
	if r := post(t, admin, ts+"/api/users", body); r.StatusCode != http.StatusCreated {
		t.Fatalf("create user = %d", r.StatusCode)
	}
}

func TestMultiTenantOwnershipAndSubusers(t *testing.T) {
	srv, admin := newTestServer(t)
	post(t, admin, srv.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})

	createUser(t, admin, srv.URL, map[string]any{"username": "alice", "password": "alicepw12"})
	createUser(t, admin, srv.URL, map[string]any{"username": "bob", "password": "bobpw1234"})
	alice := loginAs(t, srv.URL, "alice", "alicepw12")
	bob := loginAs(t, srv.URL, "bob", "bobpw1234")

	// Alice creates a server (she owns it).
	var created struct{ ID uint }
	r := post(t, alice, srv.URL+"/api/servers", map[string]any{"name": "alice srv", "template": "generic-process", "memory": "512Mi"})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("alice create = %d", r.StatusCode)
	}
	json.NewDecoder(r.Body).Decode(&created)
	url := srv.URL + "/api/servers/" + itoa(created.ID)

	// Bob can't see it (not owner, not subuser).
	var bobList []map[string]any
	getJSON(t, bob, srv.URL+"/api/servers", &bobList)
	if len(bobList) != 0 {
		t.Errorf("bob should see 0 servers, saw %d", len(bobList))
	}
	if rr, _ := bob.Get(url); rr.StatusCode != http.StatusNotFound {
		t.Errorf("bob get alice server = %d, want 404", rr.StatusCode)
	}

	// Admin sees all.
	var adminList []map[string]any
	getJSON(t, admin, srv.URL+"/api/servers", &adminList)
	if len(adminList) != 1 {
		t.Errorf("admin should see 1 server, saw %d", len(adminList))
	}

	// Alice grants bob view+power (not delete).
	if rr := post(t, alice, url+"/access", map[string]any{"username": "bob", "permissions": []string{"view", "power"}}); rr.StatusCode != http.StatusNoContent {
		t.Fatalf("grant = %d", rr.StatusCode)
	}

	// Bob now sees the shared server in his list and can open it.
	getJSON(t, bob, srv.URL+"/api/servers", &bobList)
	if len(bobList) != 1 {
		t.Errorf("bob should see 1 shared server after grant, saw %d", len(bobList))
	}
	if rr, _ := bob.Get(url); rr.StatusCode != http.StatusOK {
		t.Errorf("bob get after grant = %d, want 200", rr.StatusCode)
	}
	if rr := post(t, bob, url+"/power", map[string]string{"action": "start"}); rr.StatusCode != http.StatusOK {
		t.Errorf("bob power = %d, want 200", rr.StatusCode)
	}
	if rr := post(t, bob, url+"/schedules", map[string]any{"name": "x", "cron": "* * * * *", "action": "restart", "enabled": true}); rr.StatusCode != http.StatusForbidden {
		t.Errorf("bob schedule = %d, want 403", rr.StatusCode)
	}
	req, _ := http.NewRequest(http.MethodDelete, url, nil)
	if dr, _ := bob.Do(req); dr.StatusCode != http.StatusForbidden {
		t.Errorf("bob delete = %d, want 403", dr.StatusCode)
	}

	// Bob can't manage access (only owner/admin).
	if rr := post(t, bob, url+"/access", map[string]any{"username": "alice", "permissions": []string{"view"}}); rr.StatusCode != http.StatusForbidden {
		t.Errorf("bob grant = %d, want 403", rr.StatusCode)
	}
}

func TestSuspendBlocksPower(t *testing.T) {
	srv, admin := newTestServer(t)
	post(t, admin, srv.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})
	createUser(t, admin, srv.URL, map[string]any{"username": "alice", "password": "alicepw12"})
	alice := loginAs(t, srv.URL, "alice", "alicepw12")

	var created struct{ ID uint }
	r := post(t, alice, srv.URL+"/api/servers", map[string]any{"name": "s", "template": "generic-process", "memory": "512Mi", "start": true})
	json.NewDecoder(r.Body).Decode(&created)
	url := srv.URL + "/api/servers/" + itoa(created.ID)

	// Alice cannot suspend (admin only).
	if rr := post(t, alice, url+"/suspend", nil); rr.StatusCode != http.StatusForbidden {
		t.Errorf("alice suspend = %d, want 403", rr.StatusCode)
	}
	// Admin suspends; alice can no longer power it.
	if rr := post(t, admin, url+"/suspend", nil); rr.StatusCode != http.StatusOK {
		t.Fatalf("admin suspend = %d", rr.StatusCode)
	}
	if rr := post(t, alice, url+"/power", map[string]string{"action": "start"}); rr.StatusCode != http.StatusConflict {
		t.Errorf("power while suspended = %d, want 409", rr.StatusCode)
	}
	// Admin unsuspends; power works again.
	if rr := post(t, admin, url+"/unsuspend", nil); rr.StatusCode != http.StatusOK {
		t.Fatalf("unsuspend = %d", rr.StatusCode)
	}
	if rr := post(t, alice, url+"/power", map[string]string{"action": "stop"}); rr.StatusCode != http.StatusOK {
		t.Errorf("power after unsuspend = %d, want 200", rr.StatusCode)
	}
}

func TestRestoreRequiresStoppedServer(t *testing.T) {
	srv, admin, st := newTestServerStore(t)
	post(t, admin, srv.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})

	var created struct{ ID uint }
	r := post(t, admin, srv.URL+"/api/servers", map[string]any{"name": "s", "template": "generic-process", "start": true})
	json.NewDecoder(r.Body).Decode(&created)
	url := srv.URL + "/api/servers/" + itoa(created.ID)

	// Seed a succeeded backup to restore from (the manager isn't running here).
	b := &models.Backup{ServerID: created.ID, Direction: models.DirBackup, Phase: models.BackupSucceeded}
	if err := st.CreateBackup(b); err != nil {
		t.Fatalf("seed backup: %v", err)
	}
	restoreURL := url + "/backups/" + itoa(b.ID) + "/restore"

	// Running server: a live restore would corrupt the volume -> 409.
	if rr := post(t, admin, restoreURL, nil); rr.StatusCode != http.StatusConflict {
		t.Errorf("restore while running = %d, want 409", rr.StatusCode)
	}
	// Stop it, then restore is accepted.
	if rr := post(t, admin, url+"/power", map[string]string{"action": "stop"}); rr.StatusCode != http.StatusOK {
		t.Fatalf("stop = %d", rr.StatusCode)
	}
	if rr := post(t, admin, restoreURL, nil); rr.StatusCode != http.StatusAccepted {
		t.Errorf("restore while stopped = %d, want 202", rr.StatusCode)
	}
}

func TestQuotaEnforcement(t *testing.T) {
	srv, admin := newTestServer(t)
	post(t, admin, srv.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})
	createUser(t, admin, srv.URL, map[string]any{"username": "alice", "password": "alicepw12", "maxServers": 1})
	alice := loginAs(t, srv.URL, "alice", "alicepw12")

	if r := post(t, alice, srv.URL+"/api/servers", map[string]any{"name": "one", "template": "generic-process", "memory": "512Mi"}); r.StatusCode != http.StatusCreated {
		t.Fatalf("first create = %d", r.StatusCode)
	}
	if r := post(t, alice, srv.URL+"/api/servers", map[string]any{"name": "two", "template": "generic-process", "memory": "512Mi"}); r.StatusCode != http.StatusForbidden {
		t.Errorf("second create = %d, want 403 (quota)", r.StatusCode)
	}
}

// The quota was read, then the server inserted, with nothing in between to stop
// another request doing the same: five creations sent at once by an account
// allowed one server made two. Now the check and the insert are one
// transaction, and exactly one gets through.
func TestQuotaHoldsUnderParallelCreations(t *testing.T) {
	srv, admin := newTestServer(t)
	post(t, admin, srv.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})
	createUser(t, admin, srv.URL, map[string]any{"username": "quinn", "password": "quinnpw12", "maxServers": 1, "maxMemoryMB": 1024})
	quinn := loginAs(t, srv.URL, "quinn", "quinnpw12")

	const n = 5
	codes := make(chan int, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			body := strings.NewReader(`{"name":"race ` + itoa(uint(i)) + `","template":"generic-process","memory":"512Mi"}`)
			r, err := quinn.Post(srv.URL+"/api/servers", "application/json", body)
			if err != nil {
				t.Errorf("POST: %v", err)
				return
			}
			r.Body.Close()
			codes <- r.StatusCode
		}(i)
	}
	wg.Wait()
	close(codes)
	count := map[int]int{}
	for c := range codes {
		count[c]++
	}
	if count[http.StatusCreated] != 1 || count[http.StatusForbidden] != n-1 {
		t.Errorf("parallel creations under a one-server quota: %v, want one 201 and %d 403", count, n-1)
	}

	var list []map[string]any
	getJSON(t, quinn, srv.URL+"/api/servers", &list)
	if len(list) != 1 {
		t.Errorf("quinn owns %d servers, quota is 1", len(list))
	}
}

// A new account used to be able to create as many servers as it liked, each
// without a memory limit: an administrator who created one without quotas had
// handed out the cluster. It now may own none until given some, and every
// server a non-admin creates needs a memory limit.
func TestNewAccountsAreClosed(t *testing.T) {
	srv, admin := newTestServer(t)
	post(t, admin, srv.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})
	if r := post(t, admin, srv.URL+"/api/users", map[string]any{"username": "nina", "password": "ninapw123"}); r.StatusCode != http.StatusCreated {
		t.Fatalf("create user = %d", r.StatusCode)
	}
	var users []models.User
	getJSON(t, admin, srv.URL+"/api/users", &users)
	var nina models.User
	for _, u := range users {
		if u.Username == "nina" {
			nina = u
		}
	}
	if nina.MaxServers != 0 || nina.MaxMemoryMB != models.QuotaUnlimited || nina.MaxCPUMilli != models.QuotaUnlimited || nina.MaxStorageMB != models.QuotaUnlimited {
		t.Errorf("new account quotas = %d / %d / %d / %d, want 0 servers and unbounded memory, CPU and storage",
			nina.MaxServers, nina.MaxMemoryMB, nina.MaxCPUMilli, nina.MaxStorageMB)
	}
	c := loginAs(t, srv.URL, "nina", "ninapw123")
	create := func(body map[string]any) (int, string) {
		r := post(t, c, srv.URL+"/api/servers", body)
		defer r.Body.Close()
		var e struct{ Error string }
		_ = json.NewDecoder(r.Body).Decode(&e)
		return r.StatusCode, e.Error
	}
	if code, msg := create(map[string]any{"name": "a", "template": "generic-process", "memory": "512Mi"}); code != http.StatusForbidden || !strings.Contains(msg, "may not create servers") {
		t.Errorf("a new account's creation = %d %q, want 403 saying it may not", code, msg)
	}

	// Giving it servers is all it takes.
	if r := doPatch(t, admin, srv.URL+"/api/users/"+itoa(nina.ID), map[string]any{"maxServers": 2}); r.StatusCode != http.StatusOK {
		t.Fatalf("give servers = %d", r.StatusCode)
	}
	if code, msg := create(map[string]any{"name": "a", "template": "generic-process"}); code != http.StatusForbidden || !strings.Contains(msg, "memory limit is required") {
		t.Errorf("creation without memory = %d %q, want 403 asking for a memory limit", code, msg)
	}
	if code, msg := create(map[string]any{"name": "a", "template": "generic-process", "memory": "8Gi"}); code != http.StatusCreated {
		t.Errorf("creation within the quota = %d %q, want 201", code, msg)
	}

	// Unlimited lifts the bound, not the memory limit.
	if r := doPatch(t, admin, srv.URL+"/api/users/"+itoa(nina.ID), map[string]any{"maxServers": models.QuotaUnlimited}); r.StatusCode != http.StatusOK {
		t.Fatalf("unlimited = %d", r.StatusCode)
	}
	for i := 0; i < 3; i++ {
		if code, msg := create(map[string]any{"name": "more", "template": "generic-process", "memory": "512Mi"}); code != http.StatusCreated {
			t.Errorf("creation %d on an unlimited account = %d %q", i, code, msg)
		}
	}

	// A value below unlimited means nothing.
	if r := doPatch(t, admin, srv.URL+"/api/users/"+itoa(nina.ID), map[string]any{"maxServers": -2}); r.StatusCode != http.StatusBadRequest {
		t.Errorf("maxServers -2 = %d, want 400", r.StatusCode)
	}
	if r := post(t, admin, srv.URL+"/api/users", map[string]any{"username": "odd", "password": "oddpw1234", "maxMemoryMB": -5}); r.StatusCode != http.StatusBadRequest {
		t.Errorf("create with maxMemoryMB -5 = %d, want 400", r.StatusCode)
	}
}

func TestMemoryQuotaRequiresLimit(t *testing.T) {
	srv, admin := newTestServer(t)
	post(t, admin, srv.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})
	createUser(t, admin, srv.URL, map[string]any{"username": "alice", "password": "alicepw12", "maxMemoryMB": 2048})
	alice := loginAs(t, srv.URL, "alice", "alicepw12")

	// Without a memory limit the server would count as 0 and bypass the quota.
	if r := post(t, alice, srv.URL+"/api/servers", map[string]any{"name": "nolimit", "template": "generic-process"}); r.StatusCode != http.StatusForbidden {
		t.Errorf("create without memory limit under quota = %d, want 403", r.StatusCode)
	}
	// Within the quota with a declared limit: allowed.
	if r := post(t, alice, srv.URL+"/api/servers", map[string]any{"name": "ok", "template": "generic-process", "memory": "1Gi"}); r.StatusCode != http.StatusCreated {
		t.Errorf("create within quota = %d, want 201", r.StatusCode)
	}
	// Exceeding the remaining quota: rejected.
	if r := post(t, alice, srv.URL+"/api/servers", map[string]any{"name": "toobig", "template": "generic-process", "memory": "4Gi"}); r.StatusCode != http.StatusForbidden {
		t.Errorf("create exceeding quota = %d, want 403", r.StatusCode)
	}
}

func TestEnvValidation(t *testing.T) {
	srv, admin := newTestServer(t)
	post(t, admin, srv.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})

	// Unknown variable -> rejected (no arbitrary env injection).
	if r := post(t, admin, srv.URL+"/api/servers", map[string]any{
		"name": "inject", "template": "generic-process", "env": map[string]string{"LD_PRELOAD": "/evil.so"},
	}); r.StatusCode != http.StatusBadRequest {
		t.Errorf("unknown env var = %d, want 400", r.StatusCode)
	}
	// Non-editable variable -> rejected (minecraft-paper TYPE is fixed).
	if r := post(t, admin, srv.URL+"/api/servers", map[string]any{
		"name": "fixed", "template": "minecraft-paper", "env": map[string]string{"TYPE": "FORGE"},
	}); r.StatusCode != http.StatusBadRequest {
		t.Errorf("non-editable env var = %d, want 400", r.StatusCode)
	}
	// Editable variable -> accepted.
	if r := post(t, admin, srv.URL+"/api/servers", map[string]any{
		"name": "okenv", "template": "generic-process", "env": map[string]string{"MESSAGE": "hello"},
	}); r.StatusCode != http.StatusCreated {
		t.Errorf("editable env var = %d, want 201", r.StatusCode)
	}
}

func TestAPIKeyAuth(t *testing.T) {
	srv, admin := newTestServer(t)
	post(t, admin, srv.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})

	var resp struct {
		Token string `json:"token"`
	}
	r := post(t, admin, srv.URL+"/api/apikeys", map[string]string{"name": "ci"})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("create key = %d", r.StatusCode)
	}
	json.NewDecoder(r.Body).Decode(&resp)
	if !strings.HasPrefix(resp.Token, "qk_") {
		t.Fatalf("token = %q", resp.Token)
	}

	// Use the API key as a Bearer token (no cookie).
	noCookie := &http.Client{}
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/me", nil)
	req.Header.Set("Authorization", "Bearer "+resp.Token)
	got, err := noCookie.Do(req)
	if err != nil || got.StatusCode != http.StatusOK {
		t.Fatalf("apikey /me = %v / %d", err, got.StatusCode)
	}
	// A bogus key is rejected.
	req2, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/me", nil)
	req2.Header.Set("Authorization", "Bearer qk_deadbeef")
	if g2, _ := noCookie.Do(req2); g2.StatusCode != http.StatusUnauthorized {
		t.Errorf("bogus key = %d, want 401", g2.StatusCode)
	}
}

func TestLastAdminProtected(t *testing.T) {
	srv, admin := newTestServer(t)
	post(t, admin, srv.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})

	// Find admin's own id via /api/users.
	var users []struct {
		ID      uint `json:"id"`
		IsAdmin bool `json:"isAdmin"`
	}
	getJSON(t, admin, srv.URL+"/api/users", &users)
	if len(users) != 1 {
		t.Fatalf("users = %d", len(users))
	}
	url := srv.URL + "/api/users/" + itoa(users[0].ID)

	// Can't delete self / last admin.
	req, _ := http.NewRequest(http.MethodDelete, url, nil)
	if dr, _ := admin.Do(req); dr.StatusCode != http.StatusConflict {
		t.Errorf("delete self = %d, want 409", dr.StatusCode)
	}
	// Can't demote the last admin.
	preq, _ := http.NewRequest(http.MethodPatch, url, strings.NewReader(`{"isAdmin":false}`))
	preq.Header.Set("Content-Type", "application/json")
	if pr, _ := admin.Do(preq); pr.StatusCode != http.StatusConflict {
		t.Errorf("demote last admin = %d, want 409", pr.StatusCode)
	}
}
