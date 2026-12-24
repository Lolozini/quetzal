package api_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/models"
)

// Every route of a suspended server, tried by its owner, with a session and
// with an API key, and by a subuser holding every permission: nothing but
// looking goes through.
func TestSuspendedServerEveryRouteEveryCaller(t *testing.T) {
	ts, admin, st := newTestServerStore(t)
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"}).Body.Close()
	createUser(t, admin, ts.URL, map[string]any{"username": "alice", "password": "alicepw12"})
	createUser(t, admin, ts.URL, map[string]any{"username": "bob", "password": "bobpw12345"})
	alice := loginAs(t, ts.URL, "alice", "alicepw12")
	bob := loginAs(t, ts.URL, "bob", "bobpw12345")
	srv := &models.Server{Slug: "frozen", Namespace: "quetzal-srv-frozen", OwnerID: userID(t, admin, ts.URL, "alice"), DesiredState: models.StateRunning}
	if err := st.CreateServer(srv); err != nil {
		t.Fatal(err)
	}
	url := ts.URL + "/api/servers/" + itoa(srv.ID)
	if r := post(t, alice, url+"/access", map[string]any{"username": "bob", "permissions": models.AllPermissions}); r.StatusCode/100 != 2 {
		b, _ := io.ReadAll(r.Body)
		t.Fatalf("grant: %d %s", r.StatusCode, b)
	}
	// An API key of the owner's.
	var made struct{ Token string }
	r := post(t, alice, ts.URL+"/api/apikeys", map[string]any{"name": "k"})
	_ = json.NewDecoder(r.Body).Decode(&made)
	r.Body.Close()
	if made.Token == "" {
		t.Fatalf("no API key: %d", r.StatusCode)
	}
	if err := st.SuspendServer(srv.ID); err != nil {
		t.Fatal(err)
	}

	type route struct{ method, path string }
	writes := []route{
		{"PATCH", ""}, {"DELETE", ""}, {"POST", "/power"}, {"POST", "/reinstall"},
		{"GET", "/install-log"}, {"GET", "/console"},
		{"GET", "/files"}, {"GET", "/files/content?path=a"}, {"GET", "/files/archive?path=a"},
		{"PUT", "/files/content?path=a"}, {"POST", "/files/extract?path=a"}, {"POST", "/files/mkdir"},
		{"POST", "/files/rename"}, {"DELETE", "/files?path=a"}, {"POST", "/files/copy"}, {"POST", "/files/delete"},
		{"POST", "/files/move"}, {"POST", "/files/compress"}, {"POST", "/files/decompress"},
		{"GET", "/uploads"}, {"POST", "/uploads"}, {"GET", "/uploads/x"}, {"PUT", "/uploads/x"},
		{"POST", "/uploads/x/complete"}, {"DELETE", "/uploads/x"},
		{"POST", "/schedules"}, {"PATCH", "/schedules/1"}, {"DELETE", "/schedules/1"},
		{"POST", "/backups"}, {"POST", "/backups/1/restore"}, {"DELETE", "/backups/1"},
		{"POST", "/access"}, {"DELETE", "/access/2"}, {"POST", "/invites"}, {"DELETE", "/invites/1"},
		{"GET", "/databases"}, {"POST", "/databases"}, {"GET", "/databases/1"}, {"POST", "/databases/1/rotate"},
		{"DELETE", "/databases/1"}, {"POST", "/databases/1/import"}, {"DELETE", "/databases/1/import"},
		{"GET", "/sftp"}, {"GET", "/database-hosts"},
	}
	callers := map[string]func(method, u string) *http.Response{
		"owner":   func(m, u string) *http.Response { return doMethod(t, alice, m, u, map[string]any{}) },
		"subuser": func(m, u string) *http.Response { return doMethod(t, bob, m, u, map[string]any{}) },
		"api key": func(m, u string) *http.Response {
			req, _ := http.NewRequest(m, u, bytes.NewReader([]byte("{}")))
			req.Header.Set("Authorization", "Bearer "+made.Token)
			req.Header.Set("Content-Type", "application/json")
			res, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
			if err != nil {
				t.Fatal(err)
			}
			return res
		},
	}
	for who, call := range callers {
		for _, c := range writes {
			res := call(c.method, url+c.path)
			b, _ := io.ReadAll(res.Body)
			res.Body.Close()
			frozen := res.StatusCode == http.StatusConflict && strings.Contains(string(b), "server_suspended")
			// Who may come in is the owner's to say, suspended or not.
			ownersAlone := who == "subuser" && res.StatusCode == http.StatusForbidden && strings.Contains(string(b), "owner_only_access")
			if !frozen && !ownersAlone {
				t.Errorf("%s: %s %s = %d %.120s", who, c.method, c.path, res.StatusCode, b)
			}
		}
	}
	// Looking is all that is left.
	for who, call := range callers {
		for _, path := range []string{"", "/schedules", "/backups", "/audit", "/events"} {
			res := call("GET", url+path)
			res.Body.Close()
			if res.StatusCode != http.StatusOK {
				t.Errorf("%s: GET %s = %d, want 200", who, path, res.StatusCode)
			}
		}
	}
	if got, _ := st.GetServer(srv.ID); got.DesiredState != models.StateSuspended {
		t.Errorf("state after the sweep: %s", got.DesiredState)
	}
}
