package notify

import (
	"errors"
	"net/http"
	"strings"
	"unicode/utf16"

	"github.com/lolozini/quetzal/internal/models"
)

// What a channel people read is sent of an event: Discord refuses an embed with
// a description over 4096 characters or a field over 1024, and 6000 in all. A
// webhook gets the event whole.
const (
	maxEventText = 4096
	maxEventName = 256 // a server's or an account's
)

// clippedMark ends a text that was cut.
const clippedMark = "… (cut; the panel's activity log has the rest)"

// clip cuts s to max characters, counted in UTF-16 as Discord may.
func clip(s string, max int) string {
	if len(s) <= max {
		return s
	}
	n, cut, room := 0, 0, max-len(utf16.Encode([]rune(clippedMark)))
	for i, r := range s {
		if n <= room {
			cut = i
		}
		if n += utf16.RuneLen(r); n > max {
			return s[:cut] + clippedMark
		}
	}
	return s
}

// eventText is the message of an event, as a channel people read is sent it.
func eventText(e models.Event, slug string) string {
	return clip(stripSlug(e.Message, slug), maxEventText)
}

// refusesOneEvent reports whether a delivery failed for what this event says
// rather than for the state of the channel, which may well take the next one.
func refusesOneEvent(err error) bool {
	var se *statusError
	if !errors.As(err, &se) {
		return false
	}
	switch se.code {
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
		return true
	}
	return false
}

// hasLongLine reports whether s has a line SMTP does not carry as it is: 998
// bytes at most, its end aside.
func hasLongLine(s string) bool {
	for line := range strings.SplitSeq(s, "\n") {
		if len(line) > 998 {
			return true
		}
	}
	return false
}
