package notify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/quotedprintable"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/lolozini/quetzal/internal/models"
)

func units(s string) int { return len(utf16.Encode([]rune(s))) }

// Discord refuses an embed over its limits, so an event is cut to them: it
// arrives, says it was cut, and so do those after it.
func TestALongEventIsCutToWhatDiscordTakes(t *testing.T) {
	var descriptions []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var p struct {
			Embeds []struct {
				Description string
				Fields      []struct{ Value string }
			}
		}
		_ = json.Unmarshal(b, &p)
		for _, f := range p.Embeds[0].Fields {
			if units(f.Value) > 1024 {
				w.WriteHeader(400)
				return
			}
		}
		if units(p.Embeds[0].Description) > 4096 {
			w.WriteHeader(400)
			return
		}
		descriptions = append(descriptions, p.Embeds[0].Description)
		w.WriteHeader(204)
	}))
	defer srv.Close()
	st := &fakeStore{
		channels: []models.NotificationChannel{{ID: 1, Type: models.ChannelDiscord, Enabled: true, ConfigEnc: srv.URL}},
		settings: map[string]string{CursorSetting: "0"},
		servers:  map[uint][2]string{7: {strings.Repeat("n", 3000), "s"}},
		events: []models.Event{
			{ID: 1, Type: "apikey.create", UserID: 3, Username: strings.Repeat("u", 3000), Message: strings.Repeat("a", 5000)},
			{ID: 2, Type: "schedule.create", ServerID: 7, Message: strings.Repeat("🎮", 2500)}, // two units each
			{ID: 3, Type: "schedule.create", Message: strings.Repeat("é", 4096)},              // just fits
			{ID: 4, Type: models.EventServerCrashed, Message: "boom"},
		},
	}
	d := New(st)
	d.Client = srv.Client()
	d.drain(context.Background())
	if len(descriptions) != 4 {
		t.Fatalf("%d of 4 events arrived: %+v", len(descriptions), st.results)
	}
	for i := range 2 {
		if !strings.HasSuffix(descriptions[i], clippedMark) || units(descriptions[i]) < 4090 {
			t.Errorf("event %d was sent as %d characters ending %q", i+1, units(descriptions[i]), descriptions[i][len(descriptions[i])-20:])
		}
	}
	if descriptions[2] != st.events[2].Message || descriptions[3] != "boom" {
		t.Error("an event within the limits was changed")
	}
	// A mail is cut to the same.
	if body := emailBody(st.events[0], "", ""); units(body) > maxEventText+maxEventName*2 || !strings.Contains(body, clippedMark) {
		t.Errorf("a mail of %d characters", units(body))
	}
}

// A receiver that refuses one event for what it says still gets the next ones.
func TestARefusedEventDoesNotStopTheOthers(t *testing.T) {
	for _, tc := range []struct {
		status, requests int
	}{{400, 3}, {413, 3}, {422, 3}, {404, 1}, {401, 1}} {
		h := &scripted{script: []int{tc.status, 204}}
		srv := httptest.NewServer(h)
		st := webhookStore(srv.URL, 1, 2, 3)
		d, _ := newRetryDispatcher(st, srv.Client())
		d.drain(context.Background())
		srv.Close()
		if int(h.hits) != tc.requests {
			t.Errorf("after a %d, %d of 3 events were tried, want %d", tc.status, h.hits, tc.requests)
		}
		if st.results[0].errMsg == "" {
			t.Errorf("the event refused with %d is not recorded as missed", tc.status)
		}
	}
}

// SMTP carries lines of 998 bytes at most.
func TestALongLineIsEncodedInAMail(t *testing.T) {
	text := "short\n" + strings.Repeat("é", 600) + "\n"
	m, body := parseMail(t, buildMessage("a@example.com", []string{"b@example.com"}, "s", text))
	for _, line := range strings.Split(body, "\r\n") {
		if len(line) > 998 {
			t.Errorf("a line of %d bytes", len(line))
		}
	}
	if enc := m.Header.Get("Content-Transfer-Encoding"); enc != "quoted-printable" {
		t.Fatalf("Content-Transfer-Encoding = %q", enc)
	}
	b, err := io.ReadAll(quotedprintable.NewReader(strings.NewReader(body)))
	if got := strings.ReplaceAll(string(b), "\r\n", "\n"); err != nil || !strings.HasPrefix(got, text) {
		t.Errorf("reads back as %q, %v", got, err)
	}
}

// The text of an event is one value of the message: it does not break into lines
// of its own, nor turn into a link or a heading.
func TestAnEventsTextIsShownAsItIs(t *testing.T) {
	e := models.Event{
		Type: "schedule.create", Username: "eve\r\nEvent:  other", ServerID: 7,
		Message: "srv: nightly\n\n\r\nSecond paragraph\u2028third\x00 [here](https://example.com) `x` a_b_c # t <@1>",
	}
	body := emailBody(e, serverLabel("My\nserver", "srv"), "srv")
	if n := strings.Count(strings.TrimSpace(body), "\n"); n != 5 {
		t.Errorf("the mail has %d line breaks, want the 4 fields', a blank line's and none of the text's:\n%s", n, body)
	}
	if strings.ContainsAny(strings.ReplaceAll(body, "\n", ""), "\r\x00\u2028") {
		t.Errorf("control characters in the mail: %q", body)
	}

	embed := discordEmbed(e, "My [server](https://example.com)", "srv")["embeds"].([]map[string]any)[0]
	const want = "nightly    Second paragraph third  \\[here\\]\\(https://example.com\\) \\`x\\` a\\_b\\_c \\# t \\<@1\\>"
	if embed["description"] != want {
		t.Errorf("description = %q, want %q", embed["description"], want)
	}
	if got := embed["fields"].([]map[string]any)[0]["value"]; got != `My \[server\]\(https://example.com\)` {
		t.Errorf("server = %q", got)
	}

	// Escaped, a text is still within the limit, and no escape is cut in two.
	for _, s := range []string{strings.Repeat("_", 5000), strings.Repeat("[é", 3000)} {
		got := discordText(s, maxEventText)
		if n := units(got); n > maxEventText || n < maxEventText*3/4 || !strings.Contains(got, `activity log`) {
			t.Errorf("%d characters ending %q", n, got[len(got)-60:])
		}
	}
}

// The dispatcher's summary keeps its lines.
func TestTheSummaryKeepsItsLines(t *testing.T) {
	e := models.Event{Type: heldSummaryType, Message: "3 events\n\n- a: 1\n- b: 2"}
	if got := eventText(e, ""); got != e.Message {
		t.Errorf("summary = %q", got)
	}
}

// What a mail server answers is one line of the log and of the panel, however
// many it sends.
func TestAFailureIsDescribedOnOneLine(t *testing.T) {
	reply := "no\n2026/12/24 10:00:00 another line\r\n" + strings.Repeat("x", 2000)
	for _, err := range []error{&textproto.Error{Code: 550, Msg: reply}, errors.New("550 " + reply)} {
		got := New(&fakeStore{}).describe(&models.NotificationChannel{}, err)
		if strings.ContainsAny(got, "\r\n") || units(got) > maxErrorText || !strings.HasPrefix(got, "550 ") {
			t.Errorf("described as %q", got)
		}
	}
}
