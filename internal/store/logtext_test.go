package store

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/lolozini/quetzal/internal/models"
)

// The logs keep both ends of a long text, and any text at all.
func TestTheLogsHoldTheirTextToALength(t *testing.T) {
	s := newTestStore(t)
	for in, want := range map[string]string{
		"alice":                    "alice",
		strings.Repeat("é", 4000):  strings.Repeat("é", 4000),
		strings.Repeat("é", 1<<19): strings.Repeat("é", 2000) + "…" + strings.Repeat("é", 2000),
		strings.Repeat("./", 1<<19) + "world/level.dat": strings.Repeat("./", 1000) + "…" + (strings.Repeat("./", 1000) + "world/level.dat")[15:],
		"/a\xff/b\x00c": "/a\uFFFD/b\uFFFDc",
	} {
		if err := s.AddAudit(&models.AuditEntry{Action: "server.file", Detail: in}); err != nil {
			t.Fatal(err)
		}
		if err := s.AddEvent(&models.Event{Type: "server.file", Message: in}); err != nil {
			t.Fatal(err)
		}
		audit, err := s.ListAudit(0, 1)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := s.LatestEventID()
		events, err := s.EventsAfter(id-1, 1)
		if err != nil {
			t.Fatal(err)
		}
		if audit[0].Detail != want || events[0].Message != want {
			t.Errorf("%d characters were kept as %d and %d", utf8.RuneCountInString(in), utf8.RuneCountInString(audit[0].Detail), utf8.RuneCountInString(events[0].Message))
		}
	}
}
