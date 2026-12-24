package notify

import (
	"errors"
	"net"
	"net/url"
	"strings"

	"github.com/lolozini/quetzal/internal/models"
)

// Why a delivery failed is shown to whoever may see the channel. For a global
// channel that is an administrator, told what the panel knows. A server's
// channel is set up by its owner or a subuser: they are told what is theirs to
// mend, and the panel's log has the whole reason.

const (
	relayFailed = "the panel's mail server did not deliver this message; an administrator can check the panel's email settings, and its log for the reason"
	noAnswer    = "could not connect to the channel's address: check its name and its port. The panel does not connect to private addresses"
)

// relayError is a failure of the panel's own mail server, for a server's channel.
type relayError struct{ err error }

func (e relayError) Error() string { return e.err.Error() }
func (e relayError) Unwrap() error { return e.err }

// deliveryError is a failed delivery as whoever set the channel up reads it.
type deliveryError struct {
	shown string
	err   error
}

func (e deliveryError) Error() string { return e.shown }
func (e deliveryError) Unwrap() error { return e.err }

// describe renders a delivery error for the panel, on one line: it may be what a
// mail server answered. What it leaves out goes to the log.
func (d *Dispatcher) describe(c *models.NotificationChannel, err error) string {
	full := clip(oneLine(withoutURL(err)), maxErrorText)
	if c.ServerID == 0 {
		return full
	}
	shown := clip(oneLine(forServer(err)), maxErrorText)
	if shown != full {
		d.Logger.Printf("notify: channel %d of server %d: %s", c.ID, c.ServerID, full)
	}
	return shown
}

// withoutURL is the text of err without the URL a transport error from net/http
// carries: for a Discord or webhook channel it is the secret, which the API masks
// everywhere else.
func withoutURL(err error) string {
	msg := err.Error()
	var ue *url.Error
	if errors.As(err, &ue) {
		// What was wrapped around it, the "(after N attempts)", stays.
		msg = strings.Replace(msg, ue.Error(), ue.Err.Error(), 1)
	}
	return msg
}

// forServer is the text of err without what the panel's network answered: the
// addresses at both ends, and whether a name exists there.
func forServer(err error) string {
	var re relayError
	if errors.As(err, &re) {
		return relayFailed
	}
	msg := withoutURL(err)
	var op *net.OpError
	if errors.As(err, &op) {
		if op.Op == "dial" {
			return noAnswer
		}
		msg = strings.Replace(msg, op.Error(), op.Op+": "+op.Err.Error(), 1)
	}
	return msg
}
