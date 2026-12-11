package notify

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/models"
)

func mailFrom(lines []string) string {
	for _, l := range lines {
		if strings.HasPrefix(l, "MAIL FROM:") {
			return l
		}
	}
	return ""
}

// A server's channel on the panel's mail server sent as anyone of the
// operator's domain, to anyone: the server's owner, or a subuser allowed its
// settings, chose both. It sends from the panel's address, and only to the
// server's owner and subusers. A global channel, an administrator's, keeps its
// sender.
func TestAServersChannelOnThePanelsServerWritesOnlyToItsMembersAsThePanel(t *testing.T) {
	host, port, got := fakeSMTP(t)
	st := &fakeStore{
		smtp:    map[string]string{"host": host, "port": port, "from": "panel@example.test", "tls": "none"},
		members: map[uint][]string{7: {"owner@example.test"}},
	}
	d := New(st)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c := &models.NotificationChannel{ID: 1, ServerID: 7, Type: models.ChannelEmail, Enabled: true}
	ev := models.Event{ServerID: 7, Type: models.EventServerCrashed}
	err := d.DeliverTo(ctx, c, map[string]string{"to": "victim@example.org, Owner@Example.test", "from": "ceo@example.test"}, ev)
	if err != nil {
		t.Fatalf("deliver: %v", err)
	}
	lines := <-got
	if from := mailFrom(lines); !strings.HasPrefix(from, "MAIL FROM:<panel@example.test>") {
		t.Errorf("a server's channel sent as %q, want the panel's address", from)
	}
	if !has(lines, "RCPT TO:<Owner@Example.test>") {
		t.Errorf("the server's owner got nothing: %s", strings.Join(lines, " / "))
	}
	if has(lines, "RCPT TO:<victim@example.org>") {
		t.Errorf("a server's channel wrote to an address of no member: %s", strings.Join(lines, " / "))
	}

	// None of its addresses a member's: nothing leaves.
	err = d.DeliverTo(ctx, c, map[string]string{"to": "victim@example.org"}, ev)
	if err == nil || !strings.Contains(err.Error(), "owner and subusers") {
		t.Errorf("only strangers = %v, want an error saying whom it may write to", err)
	}

	host, port, got = fakeSMTP(t)
	st.smtp = map[string]string{"host": host, "port": port, "from": "panel@example.test", "tls": "none"}
	global := &models.NotificationChannel{ID: 2, Type: models.ChannelEmail, Enabled: true}
	if err := d.DeliverTo(ctx, global, map[string]string{"to": "ops@example.org", "from": "alerts@example.test"}, models.Event{Type: models.EventServerCrashed}); err != nil {
		t.Fatalf("deliver global: %v", err)
	}
	lines = <-got
	if from := mailFrom(lines); !strings.HasPrefix(from, "MAIL FROM:<alerts@example.test>") {
		t.Errorf("a global channel sent as %q, want its own sender", from)
	}
	if !has(lines, "RCPT TO:<ops@example.org>") {
		t.Errorf("a global channel's recipient got nothing: %s", strings.Join(lines, " / "))
	}
}
