package api_test

import (
	"net/http"
	"net/http/cookiejar"
	"reflect"
	"testing"
)

// A refused request says what it always said, in "error", and now also names
// the refusal: a stable code, and the values its sentence holds.
func TestErrorBodies(t *testing.T) {
	ts, admin := newTestServer(t)
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "password123"}).Body.Close()
	post(t, admin, ts.URL+"/api/users", map[string]any{"username": "alice", "password": "password123", "maxServers": 1, "maxMemoryMB": 1024}).Body.Close()
	jar, _ := cookiejar.New(nil)
	alice := &http.Client{Jar: jar}
	post(t, alice, ts.URL+"/api/login", map[string]string{"username": "alice", "password": "password123"}).Body.Close()

	server := func(more map[string]any) map[string]any {
		body := map[string]any{"name": "one", "template": "minecraft-paper", "memory": "1Gi"}
		for k, v := range more {
			body[k] = v
		}
		return body
	}
	for _, c := range []struct {
		name   string
		client *http.Client
		method string
		path   string
		body   any
		status int
		error  string
		code   string
		params map[string]any
	}{
		{"a sentence of its own", admin, "POST", "/api/users", map[string]any{"username": "alice", "password": "password123"},
			http.StatusConflict, "username already taken", "username_taken", nil},
		{"from the models package", admin, "POST", "/api/users", map[string]any{"username": "al", "password": "password123"},
			http.StatusBadRequest, "a username is 3 to 64 characters", "username_length", nil},
		{"a value", admin, "POST", "/api/servers", server(map[string]any{"env": map[string]string{"LD_PRELOAD": "x"}}),
			http.StatusBadRequest, `unknown variable "LD_PRELOAD"`, "variable_unknown", map[string]any{"variable": "LD_PRELOAD"}},
		{"a quota, through the store's transaction", alice, "POST", "/api/servers", server(map[string]any{"memory": "2Gi"}),
			http.StatusForbidden, "quota exceeded: memory limit 1024 MB", "quota_memory", map[string]any{"max": 1024.0}},
		{"text from elsewhere", admin, "POST", "/api/templates/import", "[]",
			http.StatusBadRequest, "", "egg_invalid", nil},
		{"a store error", admin, "POST", "/api/confirm-email", map[string]string{"token": "nope"},
			http.StatusBadRequest, "invalid or expired confirmation link", "confirmation_invalid", nil},
		{"no such route", admin, "GET", "/api/nope", nil,
			http.StatusNotFound, "no such API route", "route_not_found", nil},
		{"no session", http.DefaultClient, "GET", "/api/servers", nil,
			http.StatusUnauthorized, "authentication required", "authentication_required", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			res := doMethod(t, c.client, c.method, ts.URL+c.path, c.body)
			var got struct {
				Error  string         `json:"error"`
				Code   string         `json:"code"`
				Params map[string]any `json:"params"`
			}
			decodeBody(t, res, &got)
			if res.StatusCode != c.status || got.Code != c.code {
				t.Fatalf("answered %d %+v, want %d %s", res.StatusCode, got, c.status, c.code)
			}
			if c.error != "" && got.Error != c.error {
				t.Errorf("error = %q, want %q as before the codes", got.Error, c.error)
			}
			if c.code == "egg_invalid" {
				if d, _ := got.Params["detail"].(string); d == "" || got.Error != "invalid egg: "+d {
					t.Errorf("error %q with params %v, want the parser's text in detail", got.Error, got.Params)
				}
				return
			}
			if len(got.Params)+len(c.params) > 0 && !reflect.DeepEqual(got.Params, c.params) {
				t.Errorf("params = %v, want %v", got.Params, c.params)
			}
		})
	}
}
