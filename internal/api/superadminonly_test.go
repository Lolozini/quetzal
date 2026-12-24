package api_test

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/objectstore"
)

// scopedAdmin signs in a new account whose admin role holds perms alone.
func scopedAdmin(t *testing.T, admin *http.Client, ts, username string, perms ...string) *http.Client {
	t.Helper()
	role := createRole(t, admin, ts, username+"-role", perms)
	createUser(t, admin, ts, map[string]any{"username": username, "password": "password123"})
	r := setUserRole(t, admin, ts, userID(t, admin, ts, username), &role)
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("assign role = %d", r.StatusCode)
	}
	return loginAs(t, ts, username, "password123")
}

// refused checks that a request is answered 403 with code.
func refused(t *testing.T, what string, r *http.Response, code string) {
	t.Helper()
	defer r.Body.Close()
	var got struct{ Code string }
	_ = json.NewDecoder(r.Body).Decode(&got)
	if r.StatusCode != http.StatusForbidden || got.Code != code {
		t.Errorf("%s = %d %s, want 403 %s", what, r.StatusCode, got.Code, code)
	}
}

// accepted checks that a request is answered status.
func accepted(t *testing.T, what string, r *http.Response, status int) {
	t.Helper()
	r.Body.Close()
	if r.StatusCode != status {
		t.Errorf("%s = %d, want %d", what, r.StatusCode, status)
	}
}

// The backup target holds every server's files and databases, so the settings
// permission keeps the retention and leaves the target to superadmins.
func TestTheBackupTargetIsTheSuperadmins(t *testing.T) {
	srv, admin, st, apiSrv, _ := newTestServerFull(t)
	post(t, admin, srv.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"}).Body.Close()
	var checks atomic.Int32
	apiSrv.CheckBucket = func(context.Context, objectstore.Target) error {
		checks.Add(1)
		return nil
	}
	url := srv.URL + "/api/backup-config"
	sam := scopedAdmin(t, admin, srv.URL, "sam", models.AdminPermSettings)

	stored := map[string]any{"endpoint": "192.0.2.10:9000", "bucket": "b", "prefix": "p", "region": "r", "useSSL": true, "keepLast": 3}
	with := func(more map[string]any) map[string]any {
		body := maps.Clone(stored)
		maps.Copy(body, more)
		return body
	}
	secrets := map[string]any{"accessKey": "ak-made-up", "secretKey": "sk-made-up", "repoPassword": "rp-made-up"}
	const code = "backup_target_superadmin_only"

	refused(t, "the first target", doPut(t, sam, url, with(secrets)), code)
	if _, err := st.GetBackupConfig(); err == nil {
		t.Fatal("a refused first target was stored")
	}
	accepted(t, "a superadmin's target", doPut(t, admin, url, with(secrets)), http.StatusNoContent)
	before, err := st.GetBackupConfig()
	if err != nil {
		t.Fatal(err)
	}

	checked := checks.Load()
	for name, change := range map[string]map[string]any{
		"endpoint": {"endpoint": "192.0.2.66:9000"}, "bucket": {"bucket": "other"}, "prefix": {"prefix": ""},
		"region": {"region": "other"}, "useSSL": {"useSSL": false}, "accessKey": {"accessKey": "x"},
		"secretKey": {"secretKey": "x"}, "repoPassword": {"repoPassword": "x"},
	} {
		refused(t, "another "+name, doPut(t, sam, url, with(change)), code)
	}
	if checks.Load() != checked {
		t.Error("a refused target was still looked up")
	}
	if after, err := st.GetBackupConfig(); err != nil || *after != *before {
		t.Errorf("target after the refusals = %+v, %v; want %+v", after, err, before)
	}

	// Saving the retention neither looks the target up nor writes it.
	apiSrv.CheckBucket = func(context.Context, objectstore.Target) error {
		t.Error("another retention looked the target up")
		return nil
	}
	accepted(t, "another retention", doPut(t, sam, url, with(map[string]any{"keepLast": 9})), http.StatusNoContent)
	after, err := st.GetBackupConfig()
	if err != nil || after.KeepLast != 9 || after.Endpoint != before.Endpoint || after.RepoPasswordEnc != before.RepoPasswordEnc {
		t.Errorf("after another retention = %+v, %v", after, err)
	}

	apiSrv.CheckBucket = nil

	var seen struct{ Editable, TargetEditable bool }
	getJSON(t, sam, url, &seen)
	if !seen.Editable || seen.TargetEditable {
		t.Errorf("a settings admin is told %+v", seen)
	}
	getJSON(t, admin, url, &seen)
	if !seen.TargetEditable {
		t.Errorf("a superadmin is told %+v", seen)
	}
	accepted(t, "a superadmin's new target", doPut(t, admin, url, with(map[string]any{"bucket": "other"})), http.StatusNoContent)
}
