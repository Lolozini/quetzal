package api_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/store"
	"github.com/lolozini/quetzal/internal/testdb"
)

// A forgot-password request that names an account must not answer later than
// one that names nobody: the lookup and the token write happen after the reply.
// The account's row is held locked while the request runs, so a handler that
// wrote the token before replying would wait for the lock and time out here.
func TestForgotPasswordRepliesBeforeTouchingTheAccount(t *testing.T) {
	if !testdb.Postgres() {
		t.Skip("needs PostgreSQL: a row lock that holds back a writer while readers go on")
	}
	ts, _, st, mail := newResetHarness(t)
	if err := st.SetSMTPConfig(map[string]string{"host": "smtp.example", "from": "noreply@example"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(store.SettingPublicURL, "https://panel.example"); err != nil {
		t.Fatal(err)
	}
	u := makeUser(t, st, "carol", "password12", "c@x.com")

	tx := st.DB().Begin()
	if err := tx.Exec("SELECT id FROM users WHERE id = ? FOR UPDATE", u.ID).Error; err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	locked := true
	release := func() {
		if locked {
			tx.Rollback()
			locked = false
		}
	}
	defer release()

	client := &http.Client{Timeout: 3 * time.Second}
	r, err := client.Post(ts.URL+"/api/forgot-password", "application/json", strings.NewReader(`{"identifier":"carol"}`))
	if err != nil {
		t.Fatalf("forgot-password waited on the account before replying: %v", err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("forgot-password = %d, want 200", r.StatusCode)
	}

	// Once the account is free, the reset still goes out.
	release()
	if msgs := mail.waitFor(1); len(msgs) != 1 {
		t.Fatalf("got %d mails after the lock was released, want 1", len(msgs))
	}
}
