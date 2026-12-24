package api_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
)

// A permission asked for many times over is one permission: what is stored, and
// written in the mail, is as long as the list of those there are.
func TestPermissionsAreEachGivenOnce(t *testing.T) {
	ts, c, st, cap := newResetHarness(t)
	mailReady(t, st)
	setupAdmin(t, ts.URL, c)
	bob := makeUser(t, st, "bob", "bobpw1234", "")
	srv := &models.Server{Slug: "s", Namespace: "s", OwnerID: 1}
	if err := st.CreateServer(srv); err != nil {
		t.Fatal(err)
	}
	many := append(slices.Repeat([]string{"view"}, 20000), "files", "view", "power")
	want := []string{"view", "power", "files"}
	url := ts.URL + "/api/servers/" + itoa(srv.ID)

	if r := post(t, c, url+"/invites", map[string]any{"email": "carol@example.com", "permissions": many}); r.StatusCode != http.StatusCreated {
		t.Fatalf("invite = %d", r.StatusCode)
	}
	invs, _ := st.ListServerInvites(srv.ID)
	if len(invs) != 1 || !slices.Equal(invs[0].Permissions, want) {
		t.Errorf("the invitation does not hold %v", want)
	}
	if m := cap.waitFor(1); len(m) != 1 || len(m[0].body) > 64<<10 {
		t.Error("the invitation's mail is longer than its permissions call for")
	}
	if r := post(t, c, url+"/access", map[string]any{"username": "bob", "permissions": many}); r.StatusCode != http.StatusNoContent {
		t.Fatalf("grant = %d", r.StatusCode)
	}
	if a, err := st.GetServerAccess(srv.ID, bob.ID); err != nil || !slices.Equal(a.Permissions, want) {
		t.Errorf("the grant does not hold %v (%v)", want, err)
	}
	for _, path := range []string{"/invites", "/access"} {
		r := post(t, c, url+path, unknownPermission(path, strings.Repeat("x", 5000)))
		var got struct{ Code, Error string }
		decodeBody(t, r, &got)
		if r.StatusCode != http.StatusBadRequest || len(got.Error) > 200 {
			t.Errorf("%s with an unknown permission = %d, %d bytes of error", path, r.StatusCode, len(got.Error))
		}
	}
}

func unknownPermission(path, perm string) map[string]any {
	if path == "/invites" {
		return map[string]any{"email": "carol@example.com", "permissions": []string{perm}}
	}
	return map[string]any{"username": "bob", "permissions": []string{perm}}
}
