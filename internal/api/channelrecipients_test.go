package api_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/ratelimit"
)

// The addresses a server's channel may write to through the panel's mail server
// are its members', and a refusal says that one is not. An account has only so
// many checked in an hour, whatever the answer, and in one request or several.
func TestRecipientsAreCheckedSoManyAnHour(t *testing.T) {
	ts, admin, st, srv, _ := newTestServerFull(t)
	srv.ChannelRecipientLimiter = ratelimit.New(4, time.Hour)
	rig := newChannelRig(t, ts.URL, admin)
	if err := st.SetSMTPConfig(map[string]string{"host": "smtp.example.test", "port": "25", "from": "panel@example.test"}); err != nil {
		t.Fatal(err)
	}
	mail := func(c *http.Client, to ...string) (int, string, uint) {
		t.Helper()
		return rig.create(t, c, map[string]any{"type": "email", "serverId": rig.server.ID, "config": map[string]string{"to": strings.Join(to, ",")}})
	}
	// Those of the caller, and one named twice, cost nothing more.
	code, _, id := mail(rig.alice, "alice@example.test", "BOB@example.test", "bob@example.test") // 1
	if code != http.StatusCreated {
		t.Fatalf("a channel to the members = %d, want 201", code)
	}
	patch := func(to string) int {
		r := doPatch(t, rig.alice, fmt.Sprintf("%s/%d", rig.url, id), map[string]any{"config": map[string]string{"to": to}})
		r.Body.Close()
		return r.StatusCode
	}
	if got := patch("bob@example.test"); got != http.StatusOK {
		t.Errorf("an address the channel has = %d, want 200", got)
	}
	if got, c, _ := mail(rig.alice, "x1@example.test", "x2@example.test"); got != http.StatusBadRequest || c != "channel_recipient_not_member" { // 3
		t.Errorf("a stranger's address = %d %s, want 400", got, c)
	}
	if got := patch("x3@example.test"); got != http.StatusBadRequest { // 4
		t.Errorf("a stranger's address in an update = %d, want 400", got)
	}
	// Past the limit, a member's address and another's answer the same.
	for _, to := range []string{"vic@example.test", "x4@example.test"} {
		if got, c, _ := mail(rig.alice, to); got != http.StatusTooManyRequests || c != "rate_limited" {
			t.Errorf("%s past the limit = %d %s, want 429", to, got, c)
		}
		if got := patch(to); got != http.StatusTooManyRequests {
			t.Errorf("%s in an update past the limit = %d, want 429", to, got)
		}
	}
	if got, _, _ := mail(rig.alice, "alice@example.test"); got != http.StatusCreated {
		t.Errorf("one's own address past the limit = %d, want 201", got)
	}
	if got, _, _ := mail(rig.admin, "bob@example.test", "vic@example.test", "alice@example.test"); got != http.StatusCreated {
		t.Errorf("an administrator of the accounts = %d, want 201", got)
	}
}
