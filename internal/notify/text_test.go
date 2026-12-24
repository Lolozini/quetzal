package notify

import (
	"context"
	"encoding/json"
	"io"
	"mime/quotedprintable"
	"net/http"
	"net/http/httptest"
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
