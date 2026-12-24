package api_test

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/models"
)

// lateBody opens a request whose body does not come yet, and returns what
// sends it and gives the answer.
func lateBody(t *testing.T, c *http.Client, method, url, body string) func() *http.Response {
	t.Helper()
	pr, pw := io.Pipe()
	req, err := http.NewRequest(method, url, pr)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.ContentLength = int64(len(body))
	type answer struct {
		r   *http.Response
		err error
	}
	done := make(chan answer, 1)
	go func() {
		r, err := c.Do(req)
		done <- answer{r, err}
	}()
	// The first byte leaves with the headers; then the server gets the time to
	// reach the point where it waits for the rest.
	if _, err := io.WriteString(pw, body[:1]); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	return func() *http.Response {
		t.Helper()
		_, _ = io.WriteString(pw, body[1:])
		pw.Close()
		a := <-done
		if a.err != nil {
			t.Fatalf("%s %s: %v", method, url, a.err)
		}
		t.Cleanup(func() { a.r.Body.Close() })
		return a.r
	}
}

// A power request that ends after the suspension is judged by it.
func TestAPowerRequestEndingAfterASuspension(t *testing.T) {
	ts, admin, st := newTestServerStore(t)
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"}).Body.Close()
	createUser(t, admin, ts.URL, map[string]any{"username": "alice", "password": "alicepw12"})
	alice := loginAs(t, ts.URL, "alice", "alicepw12")
	for _, action := range []string{"start", "stop"} {
		srv := &models.Server{Slug: "late-" + action, Namespace: "late-" + action, OwnerID: userID(t, admin, ts.URL, "alice"), DesiredState: models.StateRunning}
		if err := st.CreateServer(srv); err != nil {
			t.Fatal(err)
		}
		url := ts.URL + "/api/servers/" + itoa(srv.ID)
		send := lateBody(t, alice, "POST", url+"/power", `{"action":"`+action+`"}`)
		if r := post(t, admin, url+"/suspend", nil); r.StatusCode != http.StatusOK {
			t.Fatalf("suspend = %d", r.StatusCode)
		}
		if r := send(); r.StatusCode != http.StatusConflict {
			t.Errorf("%s = %d, want 409", action, r.StatusCode)
		}
		if got, _ := st.GetServer(srv.ID); got.DesiredState != models.StateSuspended {
			t.Errorf("after a %s: %s, want still suspended", action, got.DesiredState)
		}
	}
}

// What a request may do is as of its last byte: an account whose access went
// while it was being sent has none.
func TestARequestEndingAfterItsAccessWent(t *testing.T) {
	ts, admin, st := newTestServerStore(t)
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"}).Body.Close()
	createUser(t, admin, ts.URL, map[string]any{"username": "alice", "password": "alicepw12"})
	createUser(t, admin, ts.URL, map[string]any{"username": "bob", "password": "bobpw1234"})
	alice := loginAs(t, ts.URL, "alice", "alicepw12")
	bob := loginAs(t, ts.URL, "bob", "bobpw1234")
	bobID := userID(t, admin, ts.URL, "bob")

	r := post(t, alice, ts.URL+"/api/servers", map[string]any{"name": "s", "template": "minecraft-paper", "memory": "2Gi",
		"eulaAccepted": true, "storage": map[string]string{"size": "1Gi"}})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d", r.StatusCode)
	}
	srvs, err := st.ListServers()
	if err != nil || len(srvs) != 1 {
		t.Fatalf("servers: %d, %v", len(srvs), err)
	}
	before := srvs[0]
	url := ts.URL + "/api/servers/" + itoa(before.ID)
	backup := &models.Backup{ServerID: before.ID, Direction: models.DirBackup, Phase: models.BackupSucceeded}
	if err := st.CreateBackup(backup); err != nil {
		t.Fatal(err)
	}
	restore := url + "/backups/" + itoa(backup.ID) + "/restore"
	unchanged := func(what string) {
		t.Helper()
		got, err := st.GetServer(before.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.InstallGeneration != before.InstallGeneration || got.InstallWipe || got.DisplayName != before.DisplayName {
			t.Errorf("%s changed the server", what)
		}
		if active, _ := st.HasActiveRestore(before.ID); active {
			t.Errorf("%s queued a restore", what)
		}
	}
	requests := []struct{ name, method, url, body string }{
		{"edit", "PATCH", url, `{"name":"renamed"}`},
		{"reinstall", "POST", url + "/reinstall", `{"wipeData":true}`},
		{"restore", "POST", restore, `{}`},
	}

	// A subuser's grant is withdrawn.
	for _, q := range requests {
		if rr := post(t, alice, url+"/access", map[string]any{"username": "bob", "permissions": []string{"view", "settings", "backups"}}); rr.StatusCode != http.StatusNoContent {
			t.Fatalf("grant = %d", rr.StatusCode)
		}
		send := lateBody(t, bob, q.method, q.url, q.body)
		if rr := doMethod(t, alice, "DELETE", url+"/access/"+itoa(bobID), nil); rr.StatusCode != http.StatusNoContent {
			t.Fatalf("revoke = %d", rr.StatusCode)
		}
		if rr := send(); rr.StatusCode != http.StatusNotFound {
			t.Errorf("%s by a former subuser = %d, want 404", q.name, rr.StatusCode)
		}
		unchanged(q.name)
	}
	// An administrator is one no more.
	role := &models.AdminRole{Name: "servers", Permissions: []string{models.AdminPermServers}}
	if err := st.CreateAdminRole(role); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Model(&models.User{}).Where("id = ?", bobID).Update("admin_role_id", role.ID).Error; err != nil {
		t.Fatal(err)
	}
	send := lateBody(t, bob, "PATCH", url, `{"startup":"sleep 1"}`)
	if err := st.DB().Model(&models.User{}).Where("id = ?", bobID).Update("admin_role_id", nil).Error; err != nil {
		t.Fatal(err)
	}
	if rr := send(); rr.StatusCode != http.StatusNotFound {
		t.Errorf("startup by a former administrator = %d, want 404", rr.StatusCode)
	}
	// The session ended.
	send = lateBody(t, bob, "PUT", ts.URL+"/api/me/lang", `{"lang":"fr"}`)
	if err := st.DB().Where("user_id = ?", bobID).Delete(&models.Session{}).Error; err != nil {
		t.Fatal(err)
	}
	if rr := send(); rr.StatusCode != http.StatusUnauthorized {
		t.Errorf("a request of an ended session = %d, want 401", rr.StatusCode)
	}
	// The server is suspended.
	for _, q := range requests {
		send := lateBody(t, alice, q.method, q.url, q.body)
		if rr := post(t, admin, url+"/suspend", nil); rr.StatusCode != http.StatusOK {
			t.Fatalf("suspend = %d", rr.StatusCode)
		}
		if rr := send(); rr.StatusCode != http.StatusConflict {
			t.Errorf("%s of a suspended server = %d, want 409", q.name, rr.StatusCode)
		}
		unchanged(q.name)
		if rr := post(t, admin, url+"/unsuspend", nil); rr.StatusCode != http.StatusOK {
			t.Fatalf("unsuspend = %d", rr.StatusCode)
		}
	}
}

// A body larger than any handler takes is still refused, and not kept whole.
func TestABodyTooLargeIsRefused(t *testing.T) {
	ts, admin := newTestServer(t)
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"}).Body.Close()
	for _, size := range []int{1 << 20, 3 << 20} {
		r, err := admin.Post(ts.URL+"/api/servers", "application/json", strings.NewReader(`{"name":"`+strings.Repeat("x", size)+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusBadRequest {
			t.Errorf("%d bytes = %d, want 400", size, r.StatusCode)
		}
	}
}
