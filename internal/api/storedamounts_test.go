package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/models"
)

// A server whose limits were stored before amounts were held to a range is
// still shown, renamed and given limits that are in range: the upgrade leaves
// nobody with a server that can only be deleted.
func TestAServerStoredOutOfRangeStaysEditable(t *testing.T) {
	ts, admin, st, _, _ := newTestServerFull(t)
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"}).Body.Close()
	createUser(t, admin, ts.URL, map[string]any{"username": "tina", "password": "tinapw1234"})
	tina := loginAs(t, ts.URL, "tina", "tinapw1234")
	for _, c := range []*http.Client{admin, tina} {
		c.Timeout = 20 * time.Second
	}

	r := post(t, tina, ts.URL+"/api/servers", map[string]any{"name": "old", "template": "generic-process", "memory": "512Mi", "cpu": "1", "storage": map[string]string{"size": "1Gi"}})
	var srv models.Server
	_ = json.NewDecoder(r.Body).Decode(&srv)
	r.Body.Close()
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d", r.StatusCode)
	}
	// As a version before the range could store them.
	stored, err := st.GetServer(srv.ID)
	if err != nil {
		t.Fatal(err)
	}
	stored.Resources = models.Resources{Memory: "2Ei", CPU: "1e2000000000"}
	stored.Storage.Size = "8Ei"
	if err := st.UpdateServer(stored); err != nil {
		t.Fatal(err)
	}

	one := ts.URL + "/api/servers/" + itoa(srv.ID)
	var seen models.Server
	getJSON(t, tina, one, &seen)
	if seen.Resources.Memory != "2Ei" {
		t.Errorf("the server is shown with memory %q, want what is stored", seen.Resources.Memory)
	}
	var all []models.Server
	getJSON(t, tina, ts.URL+"/api/servers", &all)
	if len(all) != 1 {
		t.Errorf("the list has %d servers, want 1", len(all))
	}
	accepted(t, "a new name", doPatch(t, tina, one, map[string]any{"name": "renamed"}), http.StatusOK)
	accepted(t, "limits in range", doPatch(t, tina, one, map[string]any{"resources": map[string]string{"memory": "1Gi", "cpu": "2"}}), http.StatusOK)
	after, err := st.GetServer(srv.ID)
	if err != nil || after.DisplayName != "renamed" || after.Resources.Memory != "1Gi" || after.Resources.CPU != "2" {
		t.Errorf("after the edits = %q %+v, %v", after.DisplayName, after.Resources, err)
	}
}

// What a delegated permission may not do through a session, it may not do
// through an API key of the same account either.
func TestADelegatedAdminsKeyIsNoSuperadmins(t *testing.T) {
	ts, admin, _, _, _ := newTestServerFull(t)
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"}).Body.Close()
	sam := scopedAdmin(t, admin, ts.URL, "sam", models.AdminPermSettings, models.AdminPermClusters, models.AdminPermDatabaseHosts)
	r := post(t, sam, ts.URL+"/api/apikeys", map[string]string{"name": "bot"})
	var made struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&made); err != nil || made.Token == "" {
		t.Fatalf("no API key: %v (%d)", err, r.StatusCode)
	}
	r.Body.Close()
	withKey := func(method, path string, body any) *http.Response {
		t.Helper()
		var buf bytes.Buffer
		_ = json.NewEncoder(&buf).Encode(body)
		req, _ := http.NewRequest(method, ts.URL+path, &buf)
		req.Header.Set("Authorization", "Bearer "+made.Token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	refused(t, "a backup target", withKey("PUT", "/api/backup-config", map[string]any{
		"endpoint": "192.0.2.10:9000", "bucket": "b", "accessKey": "ak-made-up", "secretKey": "sk-made-up", "repoPassword": "rp-made-up",
	}), "backup_target_superadmin_only")
	refused(t, "a cluster", withKey("POST", "/api/clusters", map[string]any{"name": "other", "kubeconfig": "apiVersion: v1"}), "cluster_superadmin_only")
	refused(t, "a managed host's image", withKey("POST", "/api/database-hosts", map[string]any{
		"name": "db", "kind": "managed", "image": "registry.example/mariadb:mine",
	}), "database_host_image_superadmin_only")
}
