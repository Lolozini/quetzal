package api_test

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/store"
)

// A server's activity is for whoever may see the server; the addresses its owner
// invites are not.
func TestAServersActivityMasksInvitedAddresses(t *testing.T) {
	ts, c, st, cap := newResetHarness(t)
	mailReady(t, st)
	setupAdmin(t, ts.URL, c)
	viewer := makeUser(t, st, "viewer", "viewerpw1", "")
	makeUser(t, st, "bob", "bobpw1234", "")
	srv := &models.Server{Slug: "world", Namespace: "world", OwnerID: 1}
	if err := st.CreateServer(srv); err != nil {
		t.Fatal(err)
	}
	if err := st.GrantAccess(srv.ID, viewer.ID, []string{models.PermView}); err != nil {
		t.Fatal(err)
	}
	url := ts.URL + "/api/servers/" + itoa(srv.ID)
	var tokens []string
	for i, a := range []string{"carol@example.com", "dave@example.com", "erin@example.com"} {
		if r := post(t, c, url+"/invites", map[string]any{"email": a, "permissions": []string{"view"}}); r.StatusCode != http.StatusCreated {
			t.Fatalf("invite = %d", r.StatusCode)
		}
		_, rest, _ := strings.Cut(cap.waitFor(i + 1)[i].body, "#invite=")
		tokens = append(tokens, rest[:64])
	}
	// One withdrawn, one accepted by an account, one by a new account.
	invs, _ := st.ListServerInvites(srv.ID)
	if r := doMethod(t, c, http.MethodDelete, url+"/invites/"+itoa(invs[0].ID), nil); r.StatusCode != http.StatusNoContent {
		t.Fatalf("withdraw = %d", r.StatusCode)
	}
	bob := loginAs(t, ts.URL, "bob", "bobpw1234")
	if r := post(t, bob, ts.URL+"/api/invites/accept", map[string]string{"token": tokens[1]}); r.StatusCode != http.StatusOK {
		t.Fatalf("accept = %d", r.StatusCode)
	}
	if r := post(t, http.DefaultClient, ts.URL+"/api/invites/register", map[string]string{"token": tokens[2], "username": "erin", "password": "erinpw123"}); r.StatusCode != http.StatusCreated {
		t.Fatalf("register = %d", r.StatusCode)
	}
	for _, e := range mustAudit(t, st, srv.ID) {
		if strings.Contains(e, "carol@") || strings.Contains(e, "dave@") || strings.Contains(e, "erin@") {
			t.Errorf("recorded whole: %q", e)
		}
	}
	// What was recorded before stays as it is, and is masked as it is read.
	old := "frank: view (invitation to frank@example.com)"
	if err := st.AddAudit(&models.AuditEntry{ServerID: srv.ID, Action: "access.grant", Detail: old}); err != nil {
		t.Fatal(err)
	}
	if err := st.AddEvent(&models.Event{ServerID: srv.ID, Type: "access.grant", Message: "world: " + old}); err != nil {
		t.Fatal(err)
	}
	sees := loginAs(t, ts.URL, "viewer", "viewerpw1")
	for _, path := range []string{"/audit", "/events"} {
		r := doMethod(t, sees, http.MethodGet, url+path, nil)
		b, _ := io.ReadAll(r.Body)
		if r.StatusCode != http.StatusOK || strings.Count(string(b), "@example.com") != 9 { // 7 in the text, 2 in the notes
			t.Fatalf("%s = %d %s", path, r.StatusCode, b)
		}
		for _, name := range []string{"carol", "dave", "erin", "frank"} {
			if strings.Contains(string(b), name+"@") {
				t.Errorf("%s shows %s's address: %s", path, name, b)
			}
			if !strings.Contains(string(b), name[:1]+"…@example.com") {
				t.Errorf("%s says nothing of %s's address", path, name)
			}
		}
	}
}

func mustAudit(t *testing.T, st *store.Store, server uint) []string {
	t.Helper()
	es, err := st.ListAuditForServer(server, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Detail)
	}
	return out
}
