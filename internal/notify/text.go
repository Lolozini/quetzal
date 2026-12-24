package notify

import (
	"errors"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/lolozini/quetzal/internal/models"
)

// What a channel people read is sent of an event: Discord refuses an embed with
// a description over 4096 characters or a field over 1024, and 6000 in all. A
// webhook gets the event whole.
const (
	maxEventText = 4096
	maxEventName = 256 // a server's or an account's
	maxErrorText = 500 // why a delivery failed
)

// clippedMark ends a text that was cut.
const clippedMark = "… cut here: the panel's activity log has the rest"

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

// oneLine puts s on a single line: line breaks and other control characters
// become spaces. The names and the errors in an event come from whoever wrote
// them, and are shown as one value among the others.
func oneLine(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		return r
	}, s)
}

// eventText is the message of an event, as a channel people read is sent it.
func eventText(e models.Event, slug string) string {
	msg := stripSlug(e.Message, slug)
	if e.Type != heldSummaryType { // the dispatcher's own, a line for each kind
		msg = oneLine(msg)
	}
	return clip(msg, maxEventText)
}

// discordEscaper makes Discord show a text as it is, where it would read
// Markdown in it: a link under other words, a heading, a mention.
var discordEscaper = strings.NewReplacer(
	`\`, `\\`, `*`, `\*`, `_`, `\_`, `~`, `\~`, "`", "\\`", `|`, `\|`,
	`[`, `\[`, `]`, `\]`, `(`, `\(`, `)`, `\)`, `<`, `\<`, `>`, `\>`, `#`, `\#`,
)

// discordText is s for an embed, max characters of it at most once escaped.
func discordText(s string, max int) string {
	if out := discordEscaper.Replace(s); len(out) <= max {
		return out
	}
	// Cut before escaping, or an escape could lose the character it is for.
	for room := max; ; room -= max / 64 {
		if out := discordEscaper.Replace(clip(s, room)); len(utf16.Encode([]rune(out))) <= max {
			return out
		}
	}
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
