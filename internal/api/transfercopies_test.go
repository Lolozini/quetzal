package api_test

import (
	"net/http"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
)

// The copies that transfers left behind are listed for administrators, until
// they are gone or their cluster is removed.
func TestTransferCopiesAreListedForAdministratorsOnly(t *testing.T) {
	ts, admin, st := newTestServerStore(t)
	setupAdmin(t, ts.URL, admin)
	createUser(t, admin, ts.URL, map[string]any{"username": "alice", "password": "alicepass1"})
	alice := loginAs(t, ts.URL, "alice", "alicepass1")

	c := &models.Cluster{Slug: "edge", Name: "Edge"}
	if err := st.CreateCluster(c, ""); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Create(&models.SourceCleanup{
		Slug: "s1", Namespace: "quetzal-srv-s1", ClusterID: c.ID, Waiting: "that cluster does not answer", Announced: true,
	}).Error; err != nil {
		t.Fatal(err)
	}
	type listed struct {
		Server, Namespace, Cluster, Reason, Since string
		Late                                      bool
	}
	var got []listed
	getJSON(t, admin, ts.URL+"/api/transfer-copies", &got)
	if len(got) != 1 || got[0].Server != "s1" || got[0].Cluster != "Edge" || !got[0].Late || got[0].Reason == "" || got[0].Since == "" {
		t.Fatalf("listed %+v, want the copy on Edge", got)
	}
	resp, err := alice.Get(ts.URL + "/api/transfer-copies")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("a user without admin rights got %d, want 403", resp.StatusCode)
	}

	req, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/clusters/"+itoa(c.ID), nil)
	if resp, err = admin.Do(req); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("remove the cluster = %d, want 204", resp.StatusCode)
	}
	got = nil
	getJSON(t, admin, ts.URL+"/api/transfer-copies", &got)
	if len(got) != 0 {
		t.Errorf("a removed cluster still lists %+v", got)
	}
}
