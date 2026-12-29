package api_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/note"
)

// A transfer sets a server's power state aside, not its suspension: what the
// owner may not do before and after it, they may not do during it.
func TestASuspendedServerStaysFrozenDuringItsTransfer(t *testing.T) {
	ts, admin, st := newTestServerStore(t)
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"}).Body.Close()
	createUser(t, admin, ts.URL, map[string]any{"username": "alice", "password": "alicepw12"})
	alice := loginAs(t, ts.URL, "alice", "alicepw12")
	srv := &models.Server{Slug: "moving", Namespace: "moving", OwnerID: userID(t, admin, ts.URL, "alice"), DesiredState: models.StateRunning}
	if err := st.CreateServer(srv); err != nil {
		t.Fatal(err)
	}
	if err := st.SuspendServer(srv.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Create(&models.Cluster{ID: 7, Slug: "there", Name: "there"}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := st.BeginServerTransfer(srv.ID, 7, time.Now()); err != nil {
		t.Fatal(err)
	}
	url := ts.URL + "/api/servers/" + itoa(srv.ID)
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/databases"}, {http.MethodGet, "/notifications"}, {http.MethodPost, "/schedules"},
		{http.MethodPost, "/access"}, {http.MethodPost, "/power"}, {http.MethodDelete, ""},
	} {
		if r := doMethod(t, alice, c.method, url+c.path, map[string]any{}); r.StatusCode != http.StatusConflict {
			t.Errorf("%s %s = %d, want 409", c.method, c.path, r.StatusCode)
		}
	}
	if r := doMethod(t, alice, http.MethodGet, url, nil); r.StatusCode != http.StatusOK {
		t.Errorf("the owner may not look at it any more: %d", r.StatusCode)
	}

	// Undone, it is suspended as before.
	if _, err := st.CancelServerTransfer(srv.ID, note.Of(note.Text("x"))); err != nil {
		t.Fatal(err)
	}
	if err := st.FinishServerTransfer(srv.ID, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetServer(srv.ID); got.DesiredState != models.StateSuspended || got.Transfer != nil {
		t.Errorf("after the transfer: %s, %+v", got.DesiredState, got.Transfer)
	}
}
