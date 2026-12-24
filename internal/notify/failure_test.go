package notify

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/safefetch"
)

// A server's channel says what its owner can mend. What the panel's network
// answered -- the addresses, the names that exist there -- is in the log, and on
// a global channel, which an administrator set up.
func TestAServersChannelDoesNotShowThePanelsNetwork(t *testing.T) {
	dial := func(err error) error {
		return &net.OpError{Op: "dial", Net: "tcp", Addr: &net.TCPAddr{IP: net.IPv4(10, 9, 8, 7), Port: 25}, Err: err}
	}
	post := func(err error) error {
		return fmt.Errorf("%w (after 3 attempts)", &url.Error{Op: "Post", URL: "https://hooks.example.com/SECRET", Err: err})
	}
	noSuchHost := &net.DNSError{Err: "no such host", Name: "db.internal.example", Server: "10.96.0.10:53", IsNotFound: true}
	read := &net.OpError{Op: "read", Net: "tcp", Source: &net.TCPAddr{IP: net.IPv4(10, 244, 0, 5), Port: 4242},
		Addr: &net.TCPAddr{IP: net.IPv4(10, 9, 8, 7), Port: 25}, Err: errors.New("i/o timeout")}
	for _, tc := range []struct {
		name  string
		err   error
		shown string
	}{
		{"a name that does not exist", post(dial(noSuchHost)), noAnswer},
		{"a private address", post(dial(fmt.Errorf("%w 10.9.8.7", safefetch.ErrBlocked))), noAnswer},
		{"nothing listening", dial(errors.New("connection refused")), noAnswer},
		{"a connection that broke", post(read), "read: i/o timeout (after 3 attempts)"},
		{"the panel's mail server", relayError{fmt.Errorf("email: relay.internal.example:587 said nothing: %w", read)}, relayFailed},
		{"an answer", fmt.Errorf("%w (after 3 attempts)", &statusError{code: 503}), "status 503 (after 3 attempts)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logged bytes.Buffer
			d := New(&fakeStore{})
			d.Logger = log.New(&logged, "", 0)
			if got := d.describe(&models.NotificationChannel{ID: 1, ServerID: 7}, tc.err); got != tc.shown {
				t.Errorf("shown as %q, want %q", got, tc.shown)
			}
			full := d.describe(&models.NotificationChannel{ID: 2}, tc.err)
			if strings.Contains(full, "SECRET") || (full == tc.shown) != (tc.name == "an answer") {
				t.Errorf("a global channel shows %q", full)
			}
			if full != tc.shown && !strings.Contains(logged.String(), full) {
				t.Errorf("the log does not have %q: %q", full, logged.String())
			}
		})
	}
	// Told apart by neither the text nor the number of attempts.
	if retryable(dial(noSuchHost)) || retryable(dial(safefetch.ErrBlocked)) {
		t.Error("a name that does not exist, or a private address, is tried again")
	}
	if !retryable(dial(&net.DNSError{Err: "server misbehaving", IsTemporary: true})) {
		t.Error("a resolver that did not answer is not tried again")
	}
}

// Through the panel's mail server too, by the test button as for an event.
func TestThePanelsMailServerIsNotShown(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	ln.Close() // nobody there
	st := &fakeStore{
		smtp:    map[string]string{"host": host, "port": port, "from": "panel@example.test", "tls": "none"},
		members: map[uint][]string{7: {"owner@example.test"}},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c := &models.NotificationChannel{ID: 1, ServerID: 7, Type: models.ChannelEmail, Enabled: true}
	err = New(st).DeliverTo(ctx, c, map[string]string{"to": "owner@example.test"}, models.Event{ServerID: 7, Type: "test"})
	if err == nil || err.Error() != relayFailed {
		t.Errorf("err = %v, want %q", err, relayFailed)
	}
}

// One address named many times is one recipient.
func TestARecipientIsWrittenToOnce(t *testing.T) {
	d := New(&fakeStore{members: map[uint][]string{7: {"owner@example.test", "sub@example.test"}}})
	got, err := d.memberRecipients(7, "owner@example.test, sub@example.test, Owner@Example.test, owner@example.test")
	if err != nil || strings.Join(got, " ") != "owner@example.test sub@example.test" {
		t.Errorf("recipients = %v, %v", got, err)
	}
}
