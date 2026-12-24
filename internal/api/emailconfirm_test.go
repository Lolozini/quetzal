package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/notify"
	"github.com/lolozini/quetzal/internal/store"
)

func confirmTokenFrom(t *testing.T, body string) string {
	t.Helper()
	i := strings.Index(body, "#confirm-email=")
	if i < 0 {
		t.Fatalf("no confirmation link in mail body:\n%s", body)
	}
	tok := body[i+len("#confirm-email="):]
	return strings.FieldsFunc(tok, func(r rune) bool { return r == ' ' || r == '\n' || r == '\r' })[0]
}

func userFromBody(t *testing.T, r *http.Response) models.User {
	t.Helper()
	defer r.Body.Close()
	var u models.User
	if err := json.NewDecoder(r.Body).Decode(&u); err != nil {
		t.Fatal(err)
	}
	return u
}

func mailReady(t *testing.T, st *store.Store) {
	t.Helper()
	if err := st.SetSMTPConfig(map[string]string{"host": "smtp.example", "from": "noreply@example"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(store.SettingPublicURL, "https://panel.example"); err != nil {
		t.Fatal(err)
	}
}

// confirmations keeps the mails that carry a confirmation link.
func confirmations(msgs []sentMail) []sentMail {
	var out []sentMail
	for _, m := range msgs {
		if strings.HasPrefix(m.subject, "Confirm your email address") {
			out = append(out, m)
		}
	}
	return out
}

// A new address waits for its owner to open the link mailed to it; the account
// keeps the old one, which resets go to, until then.
func TestANewAddressIsTakenOnceConfirmed(t *testing.T) {
	ts, c, st, cap := newResetHarness(t)
	mailReady(t, st)
	makeUser(t, st, "alice", "alicepw12", "old@example.com")
	if r := post(t, c, ts.URL+"/api/login", map[string]string{"username": "alice", "password": "alicepw12"}); r.StatusCode != http.StatusOK {
		t.Fatalf("login = %d", r.StatusCode)
	}

	r := put(t, c, ts.URL+"/api/me/email", map[string]string{"email": "new@example.com", "password": "alicepw12"})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("set email = %d", r.StatusCode)
	}
	u := userFromBody(t, r)
	if u.Email != "old@example.com" || u.PendingEmail != "new@example.com" {
		t.Fatalf("after asking: email %q, pending %q; want the old one kept and the new one pending", u.Email, u.PendingEmail)
	}
	// Two mails: the confirmation to the new address, and the notice to the old.
	msgs := cap.waitFor(2)
	conf := confirmations(msgs)
	if len(conf) != 1 || conf[0].to[0] != "new@example.com" {
		t.Fatalf("mails = %+v, want one confirmation, to the new address", msgs)
	}
	token := confirmTokenFrom(t, conf[0].body)

	// Nobody signed in: the link may be opened anywhere.
	jar, _ := cookiejar.New(nil)
	anon := &http.Client{Jar: jar}
	if r := post(t, anon, ts.URL+"/api/confirm-email", map[string]string{"token": token}); r.StatusCode != http.StatusOK {
		t.Fatalf("confirm = %d", r.StatusCode)
	}
	got, _ := st.GetUserByUsername("alice")
	if got.Email != "new@example.com" || !got.EmailVerified || got.PendingEmail != "" {
		t.Fatalf("after confirming: %+v", got)
	}
	if r := post(t, anon, ts.URL+"/api/confirm-email", map[string]string{"token": token}); r.StatusCode != http.StatusBadRequest {
		t.Errorf("the link a second time = %d, want 400", r.StatusCode)
	}

	// A change of mind: the link of an address the account no longer asks
	// for is dead.
	put(t, c, ts.URL+"/api/me/email", map[string]string{"email": "third@example.com", "password": "alicepw12"})
	msgs = cap.waitFor(4)
	stale := confirmTokenFrom(t, confirmations(msgs)[1].body)
	if r := put(t, c, ts.URL+"/api/me/email", map[string]string{"email": "new@example.com", "password": "alicepw12"}); r.StatusCode != http.StatusOK || userFromBody(t, r).PendingEmail != "" {
		t.Fatalf("asking for the current address again should drop the pending one")
	}
	if r := post(t, anon, ts.URL+"/api/confirm-email", map[string]string{"token": stale}); r.StatusCode != http.StatusBadRequest {
		t.Errorf("a cancelled address's link = %d, want 400", r.StatusCode)
	}
	got, _ = st.GetUserByUsername("alice")
	if got.Email != "new@example.com" || !got.EmailVerified {
		t.Errorf("a dead link changed the account: %+v", got)
	}
}

// Two accounts may wait on one address; the first to confirm it has it.
func TestAnAddressTakenMeanwhileIsRefused(t *testing.T) {
	ts, _, st, cap := newResetHarness(t)
	mailReady(t, st)
	makeUser(t, st, "alice", "alicepw12", "")
	makeUser(t, st, "bob", "bobpw1234", "")
	alice := loginAs(t, ts.URL, "alice", "alicepw12")
	bob := loginAs(t, ts.URL, "bob", "bobpw1234")
	put(t, alice, ts.URL+"/api/me/email", map[string]string{"email": "shared@example.com", "password": "alicepw12"})
	put(t, bob, ts.URL+"/api/me/email", map[string]string{"email": "shared@example.com", "password": "bobpw1234"})
	msgs := cap.waitFor(2)
	if r := post(t, bob, ts.URL+"/api/confirm-email", map[string]string{"token": confirmTokenFrom(t, msgs[1].body)}); r.StatusCode != http.StatusOK {
		t.Fatalf("bob confirms = %d", r.StatusCode)
	}
	if r := post(t, alice, ts.URL+"/api/confirm-email", map[string]string{"token": confirmTokenFrom(t, msgs[0].body)}); r.StatusCode != http.StatusConflict {
		t.Errorf("alice confirms bob's address = %d, want 409", r.StatusCode)
	}
}

// Without mail there is nothing to confirm by: the address is taken as given,
// unconfirmed, and can be confirmed once the panel can send.
func TestWithoutMailAnAddressIsTakenUnconfirmed(t *testing.T) {
	ts, c, st, cap := newResetHarness(t)
	makeUser(t, st, "alice", "alicepw12", "")
	post(t, c, ts.URL+"/api/login", map[string]string{"username": "alice", "password": "alicepw12"})
	r := put(t, c, ts.URL+"/api/me/email", map[string]string{"email": "a@example.com", "password": "alicepw12"})
	if u := userFromBody(t, r); u.Email != "a@example.com" || u.EmailVerified || u.PendingEmail != "" {
		t.Fatalf("without mail: %+v", u)
	}
	if r := post(t, c, ts.URL+"/api/me/email/confirmation", nil); r.StatusCode != http.StatusConflict {
		t.Errorf("resend without mail = %d, want 409", r.StatusCode)
	}

	mailReady(t, st)
	if r := post(t, c, ts.URL+"/api/me/email/confirmation", nil); r.StatusCode != http.StatusOK {
		t.Fatalf("resend = %d", r.StatusCode)
	}
	msgs := cap.waitFor(1)
	if len(msgs) != 1 || msgs[0].to[0] != "a@example.com" {
		t.Fatalf("mails = %+v", msgs)
	}
	post(t, c, ts.URL+"/api/confirm-email", map[string]string{"token": confirmTokenFrom(t, msgs[0].body)})
	if got, _ := st.GetUserByUsername("alice"); !got.EmailVerified {
		t.Errorf("the account's own address was not confirmed: %+v", got)
	}
	if r := post(t, c, ts.URL+"/api/me/email/confirmation", nil); r.StatusCode != http.StatusConflict {
		t.Errorf("resend with nothing left to confirm = %d, want 409", r.StatusCode)
	}
}

// An address an administrator writes is unconfirmed, and drops one the
// account was waiting on.
func TestAnAdminWrittenAddressIsUnconfirmed(t *testing.T) {
	_, _, st, _ := newResetHarness(t)
	u := makeUser(t, st, "alice", "alicepw12", "")
	if err := st.StartEmailConfirmation(&models.EmailConfirmation{UserID: u.ID, Email: "p@example.com", TokenHash: "h"}, u.PasswordHash); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateUserEmail(u.ID, "admin-set@example.com"); err != nil {
		t.Fatal(err)
	}
	got, _ := st.GetUser(u.ID)
	if got.EmailVerified || got.PendingEmail != "" || got.Email != "admin-set@example.com" {
		t.Fatalf("after an admin write: %+v", got)
	}
	if _, err := st.ConfirmEmail("h"); err == nil {
		t.Error("the dropped address's link still works")
	}
}

// F50: asking for an address another account has answered 409, so anyone
// signed in could tell whether a person or company is a customer of the
// panel. With mail, the answer is the same whatever the address, and the
// link refuses it: only whoever holds that mailbox learns it is taken.
func TestWithMailATakenAddressGetsTheSameAnswer(t *testing.T) {
	ts, _, st, cap := newResetHarness(t)
	mailReady(t, st)
	makeUser(t, st, "alice", "alicepw12", "alice@example.com")
	makeUser(t, st, "bob", "bobpw1234", "")
	bob := loginAs(t, ts.URL, "bob", "bobpw1234")

	taken := put(t, bob, ts.URL+"/api/me/email", map[string]string{"email": "Alice@Example.com", "password": "bobpw1234"})
	if taken.StatusCode != http.StatusOK {
		t.Fatalf("a taken address = %d, want 200 like a free one", taken.StatusCode)
	}
	if u := userFromBody(t, taken); u.PendingEmail != "Alice@Example.com" || u.Email != "" {
		t.Errorf("a taken address: email %q, pending %q; want it pending, as a free one", u.Email, u.PendingEmail)
	}
	msgs := confirmations(cap.waitFor(1))
	if len(msgs) != 1 {
		t.Fatalf("%d confirmations sent, want 1", len(msgs))
	}
	if r := post(t, bob, ts.URL+"/api/confirm-email", map[string]string{"token": confirmTokenFrom(t, msgs[0].body)}); r.StatusCode != http.StatusConflict {
		t.Errorf("confirming another account's address = %d, want 409", r.StatusCode)
	}
	if got, _ := st.GetUserByUsername("bob"); got.Email != "" {
		t.Errorf("bob took alice's address: %q", got.Email)
	}
}

// Whoever asks for a confirmation mail hears that it did not leave, not how the
// panel talks to its mail server.
func TestAFailedConfirmationDoesNotShowTheMailServer(t *testing.T) {
	ts, _, st, s, _ := newTestServerFull(t)
	mailReady(t, st)
	makeUser(t, st, "alice", "alicepw12", "")
	c := loginAs(t, ts.URL, "alice", "alicepw12")
	for _, f := range []struct {
		err    error
		status int
		code   string
	}{
		{errors.New("dial tcp 10.0.0.25:587: connect: connection refused"), http.StatusBadGateway, "confirmation_not_sent"},
		{&notify.RecipientError{Err: errors.New("550 no such mailbox")}, http.StatusBadRequest, "mail_address_refused"},
	} {
		s.Mailer = func(context.Context, map[string]string, []string, notify.Mail) error { return f.err }
		r := put(t, c, ts.URL+"/api/me/email", map[string]string{"email": "a@example.com", "password": "alicepw12"})
		b, _ := io.ReadAll(r.Body)
		if r.StatusCode != f.status || !strings.Contains(string(b), f.code) || strings.Contains(string(b), "10.0.0.25") {
			t.Errorf("%v: answered %d %s, want %d %s", f.err, r.StatusCode, b, f.status, f.code)
		}
	}
}
