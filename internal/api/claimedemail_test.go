package api_test

import (
	"net/http"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/store"
)

// The panel's mail server writes to a server's members at addresses that are
// known to be theirs. One an account gave itself while the panel could not check
// is not, until it is confirmed.
func TestAnAddressNobodyCheckedIsNotAMembers(t *testing.T) {
	ts, admin, st, cap := newResetHarness(t)
	setupAdmin(t, ts.URL, admin)
	alice := makeUser(t, st, "alice", "alicepw12", "")
	srv := &models.Server{Slug: "s", Namespace: "s", OwnerID: alice.ID}
	if err := st.CreateServer(srv); err != nil {
		t.Fatal(err)
	}
	// A mail server, and no public address to link to.
	if err := st.SetSMTPConfig(map[string]string{"host": "smtp.example", "from": "panel@example.com"}); err != nil {
		t.Fatal(err)
	}
	c := loginAs(t, ts.URL, "alice", "alicepw12")
	if r := put(t, c, ts.URL+"/api/me/email", map[string]string{"email": "someone@example.com", "password": "alicepw12"}); r.StatusCode != http.StatusOK {
		t.Fatalf("set address = %d", r.StatusCode)
	}
	channel := func() (int, string) {
		t.Helper()
		r := post(t, c, ts.URL+"/api/notifications/channels", map[string]any{"serverId": srv.ID, "name": "mail", "type": "email",
			"events": []string{"server.crashed"}, "config": map[string]string{"to": "someone@example.com"}})
		var got struct{ Code string }
		decodeBody(t, r, &got)
		return r.StatusCode, got.Code
	}
	if got, code := channel(); got != http.StatusBadRequest || code != "channel_recipient_not_member" {
		t.Errorf("a channel to an address nobody checked = %d %q, want 400 channel_recipient_not_member", got, code)
	}
	// Confirmed, it is a member's.
	if err := st.SetSetting(store.SettingPublicURL, "https://panel.example"); err != nil {
		t.Fatal(err)
	}
	if r := post(t, c, ts.URL+"/api/me/email/confirmation", nil); r.StatusCode != http.StatusOK {
		t.Fatalf("ask for the link = %d", r.StatusCode)
	}
	msgs := cap.waitFor(1)
	if r := post(t, http.DefaultClient, ts.URL+"/api/confirm-email", map[string]string{"token": confirmTokenFrom(t, msgs[0].body)}); r.StatusCode != http.StatusOK {
		t.Fatalf("confirm = %d", r.StatusCode)
	}
	if got, code := channel(); got != http.StatusCreated {
		t.Errorf("a channel to a confirmed address = %d %q, want 201", got, code)
	}
	// So is one an administrator sets.
	if err := st.ClaimUserEmail(alice.ID, "someone@example.com"); err != nil {
		t.Fatal(err)
	}
	if r := doPatch(t, admin, ts.URL+"/api/users/"+itoa(alice.ID), map[string]string{"email": "someone@example.com"}); r.StatusCode != http.StatusOK {
		t.Fatalf("set by an administrator = %d", r.StatusCode)
	}
	if got, code := channel(); got != http.StatusCreated {
		t.Errorf("a channel to an address an administrator set = %d %q, want 201", got, code)
	}
}
