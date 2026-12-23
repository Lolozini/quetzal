package api_test

import (
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
)

// Mails are written in the language of the account they are for; one that never
// said gets English, as every account did.
func TestMailsFollowTheAccountsLanguage(t *testing.T) {
	ts, admin, st, mailbox := newResetHarness(t)
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret", "email": "admin@example.org"}).Body.Close()
	mailReady(t, st)
	makeUser(t, st, "carol", "password123", "carol@example.org")
	jar, _ := cookiejar.New(nil)
	carol := &http.Client{Jar: jar}
	post(t, carol, ts.URL+"/api/login", map[string]string{"username": "carol", "password": "password123"}).Body.Close()

	setLang := func(c *http.Client, lang string, want int) {
		t.Helper()
		r := doPut(t, c, ts.URL+"/api/me/lang", map[string]string{"lang": lang})
		r.Body.Close()
		if r.StatusCode != want {
			t.Fatalf("PUT /api/me/lang %q = %d, want %d", lang, r.StatusCode, want)
		}
	}
	sent := 0
	next := func() sentMail {
		t.Helper()
		sent++
		msgs := mailbox.waitFor(sent)
		if len(msgs) != sent {
			t.Fatalf("%d mails were sent, want %d", len(msgs), sent)
		}
		return msgs[sent-1]
	}
	reset := func(want string) {
		t.Helper()
		post(t, carol, ts.URL+"/api/forgot-password", map[string]string{"identifier": "carol"}).Body.Close()
		if m := next(); m.subject != want {
			t.Errorf("reset subject = %q, want %q", m.subject, want)
		}
	}

	reset("Reset your Quetzal password")
	setLang(carol, "de", http.StatusBadRequest)
	setLang(carol, "fr", http.StatusNoContent)
	var me models.User
	getJSON(t, carol, ts.URL+"/api/me", &me)
	if me.Lang != "fr" {
		t.Errorf("/api/me says lang %q, want fr", me.Lang)
	}
	reset("Réinitialisez votre mot de passe Quetzal")

	// An invitation: the invited account's language, else the sender's.
	var srv struct{ ID uint }
	decodeBody(t, post(t, admin, ts.URL+"/api/servers", map[string]any{"name": "world", "template": "generic-process"}), &srv)
	invite := func(address, want string) {
		t.Helper()
		r := post(t, admin, ts.URL+"/api/servers/"+itoa(srv.ID)+"/invites", map[string]any{"email": address, "permissions": []string{"view"}})
		r.Body.Close()
		if r.StatusCode >= 300 {
			t.Fatalf("invite %s = %d", address, r.StatusCode)
		}
		if m := next(); !strings.HasPrefix(m.subject, want) {
			t.Errorf("invitation to %s: subject %q, want %q…", address, m.subject, want)
		}
	}
	invite("carol@example.org", "Invitation à")
	invite("stranger@example.org", "Invitation to")
	setLang(admin, "fr", http.StatusNoContent)
	invite("other@example.org", "Invitation à")
	setLang(carol, "en", http.StatusNoContent)
	invite("carol@example.org", "Invitation to")
}
