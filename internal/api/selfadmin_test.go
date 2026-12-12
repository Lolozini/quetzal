package api_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
)

// F46, F49: the admin routes reached an administrator's own account where
// /api/me, which asks for a session and the current password, would not let
// an API key: a superadmin's leaked key reset its own password and address
// and stripped its second factor, a login that outlives the key. They refuse
// one's own account for those now, session or key, and still serve others.
func TestAdminRoutesDoNotTakeOneselfOver(t *testing.T) {
	srv, admin := newTestServer(t)
	setupAdmin(t, srv.URL, admin)
	createUser(t, admin, srv.URL, map[string]any{"username": "bob", "password": "bobpass12"})
	var me struct {
		ID uint `json:"id"`
	}
	getJSON(t, admin, srv.URL+"/api/me", &me)
	var users []struct {
		ID       uint   `json:"id"`
		Username string `json:"username"`
	}
	getJSON(t, admin, srv.URL+"/api/users", &users)
	var bob uint
	for _, u := range users {
		if u.Username == "bob" {
			bob = u.ID
		}
	}
	r := post(t, admin, srv.URL+"/api/apikeys", map[string]string{"name": "ci"})
	var made struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&made); err != nil || made.Token == "" {
		t.Fatalf("no API key: %v (%d)", err, r.StatusCode)
	}
	call := func(key bool, method, path string, body any) int {
		t.Helper()
		var buf bytes.Buffer
		_ = json.NewEncoder(&buf).Encode(body)
		req, _ := http.NewRequest(method, srv.URL+path, &buf)
		req.Header.Set("Content-Type", "application/json")
		c := admin
		if key {
			req.Header.Set("Authorization", "Bearer "+made.Token)
			c = http.DefaultClient
		}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	self := fmt.Sprintf("/api/users/%d", me.ID)
	for _, key := range []bool{true, false} {
		for _, c := range []struct {
			method, path string
			body         any
		}{
			{http.MethodPatch, self, map[string]any{"password": "takenover1"}},
			{http.MethodPatch, self, map[string]any{"email": "attacker@example.net"}},
			{http.MethodPost, self + "/2fa/disable", nil},
		} {
			if got := call(key, c.method, c.path, c.body); got != http.StatusForbidden {
				t.Errorf("%s %s %v (key: %v) = %d, want 403", c.method, c.path, c.body, key, got)
			}
		}
	}
	// One's own quotas, and other accounts, are as before.
	if got := call(true, http.MethodPatch, self, map[string]any{"maxServers": 5}); got != http.StatusOK {
		t.Errorf("an admin's own quota = %d, want 200", got)
	}
	other := fmt.Sprintf("/api/users/%d", bob)
	if got := call(true, http.MethodPatch, other, map[string]any{"password": "resetbob1", "email": "bob@example.com"}); got != http.StatusOK {
		t.Errorf("resetting another account's password and address = %d, want 200", got)
	}
	if got := call(false, http.MethodPost, other+"/2fa/disable", nil); got != http.StatusNoContent {
		t.Errorf("resetting another account's second factor = %d, want 204", got)
	}

	// A key cannot hand out administrator standing or take over an account
	// that has it -- a superadmin of its own that outlives the key -- while
	// it still manages ordinary accounts. A session can do all of it.
	createUser(t, admin, srv.URL, map[string]any{"username": "carol", "password": "carolpass1", "isAdmin": true})
	getJSON(t, admin, srv.URL+"/api/users", &users)
	var carol uint
	for _, u := range users {
		if u.Username == "carol" {
			carol = u.ID
		}
	}
	carolPath := fmt.Sprintf("/api/users/%d", carol)
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/api/users", map[string]any{"username": "mallory", "password": "mallorypw1", "isAdmin": true}},
		{http.MethodPatch, other, map[string]any{"isAdmin": true}},
		{http.MethodPatch, carolPath, map[string]any{"password": "takenover1"}},
		{http.MethodPatch, carolPath, map[string]any{"email": "attacker@example.net"}},
		{http.MethodPost, carolPath + "/2fa/disable", nil},
		{http.MethodPut, other + "/admin-role", map[string]any{"roleId": nil}},
	} {
		if got := call(true, c.method, c.path, c.body); got != http.StatusForbidden {
			t.Errorf("%s %s %v with an API key = %d, want 403", c.method, c.path, c.body, got)
		}
	}
	if got := call(true, http.MethodPost, "/api/users", map[string]any{"username": "dave", "password": "davepass12"}); got != http.StatusCreated {
		t.Errorf("an ordinary account made with an API key = %d, want 201", got)
	}
	if got := call(false, http.MethodPatch, carolPath, map[string]any{"password": "carolpass2"}); got != http.StatusOK {
		t.Errorf("another admin's password from a session = %d, want 200", got)
	}
	if got := call(false, http.MethodPatch, other, map[string]any{"isAdmin": true}); got != http.StatusOK {
		t.Errorf("making an admin from a session = %d, want 200", got)
	}
}
