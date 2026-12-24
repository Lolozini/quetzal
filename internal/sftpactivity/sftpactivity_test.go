package sftpactivity

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/store"
	"github.com/lolozini/quetzal/internal/testdb"
)

const sidecarLog = `2026-10-03T08:00:00.000000001Z sftp: serving SFTP on :2022 (root /data)
2026-10-03T08:00:01.100000000Z sftp: "alice" write "/plugins/a.jar"
2026-10-03T08:00:01.200000000Z sftp: "alice" setstat "/plugins/a.jar"
2026-10-03T08:00:02.000000000Z sftp: bob mkdir "/world2"
2026-10-03T08:00:03.000000000Z sftp: "alice" rename "/a.txt -> /b.txt"
2026-10-03T08:00:04.000000000Z sftp: "al ice" remove "/old \"x\".log"
2026-10-03T08:00:05.000000000Z sftp: "alice" write "/cut`

func TestParseReadsTheChangesAndNothingElse(t *testing.T) {
	ops := Parse(sidecarLog, time.Time{})
	var got []string
	for _, op := range ops {
		got = append(got, op.User+"|"+op.Action+"|"+op.Path)
	}
	want := []string{
		"alice|sftp.write|/plugins/a.jar",
		"bob|sftp.mkdir|/world2",
		"alice|sftp.rename|/a.txt -> /b.txt",
		`al ice|sftp.delete|/old "x".log`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("parsed:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	since := ops[1].At
	if after := Parse(sidecarLog, since); len(after) != 2 || after[0].Action != "sftp.rename" {
		t.Fatalf("after the cursor = %+v, want the rename and the remove", after)
	}
}

// A file cut to nothing or made unreadable over SFTP was in no activity: the
// sidecar logged it as a setstat, left out. Its lines name the change now.
func TestParseReadsSizeAndModeChanges(t *testing.T) {
	log := `2026-10-03T08:00:01Z sftp: "mallory" truncate "/world/level.dat"
2026-10-03T08:00:02Z sftp: "mallory" chmod "/server.properties"
`
	var got []string
	for _, op := range Parse(log, time.Time{}) {
		got = append(got, op.User+"|"+op.Action+"|"+op.Path)
	}
	want := []string{"mallory|sftp.truncate|/world/level.dat", "mallory|sftp.chmod|/server.properties"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("parsed:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestEveryActionIsInTheCatalog(t *testing.T) {
	for _, a := range Actions {
		if !models.KnownEventType(a) {
			t.Errorf("%s is not in models.EventTypes", a)
		}
	}
	for _, a := range actions {
		found := false
		for _, b := range Actions {
			found = found || a == b
		}
		if !found {
			t.Errorf("%s is missing from Actions", a)
		}
	}
}

func TestManyChangesMakeOneEntry(t *testing.T) {
	var ops []Op
	at := time.Date(2026, 10, 3, 8, 0, 0, 0, time.UTC)
	for i := 0; i < 8; i++ {
		ops = append(ops, Op{At: at.Add(time.Duration(i) * time.Second), User: "alice", Action: "sftp.write", Path: fmt.Sprintf("/f%d", i)})
	}
	ops = append(ops, Op{At: at.Add(time.Minute), User: "bob", Action: "sftp.write", Path: "/g"})
	es := Group(ops)
	if len(es) != 2 {
		t.Fatalf("entries = %d, want one for each person", len(es))
	}
	if d := es[0].Detail(); d != "/f0, /f1, /f2, /f3, /f4 (+3 more)" {
		t.Errorf("detail = %q", d)
	}
	if !es[0].At.Equal(at.Add(7 * time.Second)) {
		t.Errorf("entry time = %v, want the last change's", es[0].At)
	}
}

func newStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(store.Config{Driver: store.Driver(testdb.Driver()), DSN: testdb.DSN(t, "s.db"), Silent: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestCollectRecordsEachChangeOnce(t *testing.T) {
	st := newStore(t)
	alice := &models.User{Username: "alice", PasswordHash: "x"}
	if err := st.CreateUser(alice); err != nil {
		t.Fatal(err)
	}
	srv := &models.Server{ID: 7, Slug: "mc"}
	log := sidecarLog
	c := &Collector{
		Store: st,
		Pods:  func(context.Context, string, string) ([]string, error) { return []string{"data-0"}, nil },
		Logs: func(_ context.Context, _, _ string, since time.Time) (io.ReadCloser, error) {
			// The API's sinceTime is to the second: hand back what came
			// before the cursor too, as the cluster does.
			return io.NopCloser(strings.NewReader(log)), nil
		},
	}
	if err := c.Collect(context.Background(), srv, "quetzal-srv-mc"); err != nil {
		t.Fatal(err)
	}
	if err := c.Collect(context.Background(), srv, "quetzal-srv-mc"); err != nil {
		t.Fatal(err)
	}
	audit, err := st.ListAuditForServer(7, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(audit) != 4 {
		t.Fatalf("audit entries = %d, want 4 (each change once): %+v", len(audit), audit)
	}
	events, err := st.EventsAfter(0, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 4 || events[0].Type != "sftp.write" || events[0].Message != "mc: /plugins/a.jar" || events[0].UserID != alice.ID {
		t.Fatalf("events = %+v", events)
	}

	log += "\n2026-10-03T08:01:00Z sftp: \"bob\" rmdir \"/world2\"\n"
	if err := c.Collect(context.Background(), srv, "quetzal-srv-mc"); err != nil {
		t.Fatal(err)
	}
	audit, _ = st.ListAuditForServer(7, 0, 50)
	if len(audit) != 5 || audit[0].Action != "sftp.delete" || audit[0].Username != "bob" || audit[0].UserID != 0 {
		t.Fatalf("after a new line, newest = %+v (of %d)", audit[0], len(audit))
	}
}

// collectorOf reads the logs of pods from memory, each from the start of the
// cursor's second, as the API's sinceTime does.
func collectorOf(st Store, logs map[string]string) *Collector {
	return &Collector{
		Store: st,
		Pods: func(context.Context, string, string) ([]string, error) {
			var pods []string
			for p := range logs {
				pods = append(pods, p)
			}
			return pods, nil
		},
		Logs: func(_ context.Context, _, pod string, since time.Time) (io.ReadCloser, error) {
			log := logs[pod]
			for !since.IsZero() && log != "" {
				line, rest, _ := strings.Cut(log, "\n")
				if at, ok := lineTime([]byte(line)); ok && !at.Before(since.Truncate(time.Second)) {
					break
				}
				log = rest
			}
			return io.NopCloser(strings.NewReader(log)), nil
		},
	}
}

func auditDetails(t *testing.T, st *store.Store, id uint) string {
	t.Helper()
	audit, err := st.ListAuditForServer(id, 0, 500)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for i := len(audit) - 1; i >= 0; i-- {
		fmt.Fprintf(&b, "%s %s\n", audit[i].Action, audit[i].Detail)
	}
	return b.String()
}

// More changes in one second than a pass takes in do not hold the next ones
// back: the log is read past what earlier passes took of that second.
func TestABusySecondDoesNotStopTheCollection(t *testing.T) {
	st := newStore(t)
	long := strings.Repeat("d", 4000)
	var b strings.Builder
	at := time.Date(2026, 10, 3, 8, 0, 0, 0, time.UTC)
	for i := range 700 { // 2.7 MiB
		fmt.Fprintf(&b, "%s sftp: \"mallory\" chmod \"/%s\"\n", at.Add(time.Duration(i)*time.Microsecond).Format(time.RFC3339Nano), long)
	}
	b.WriteString("2026-10-03T08:00:05Z sftp: \"mallory\" remove \"/world/level.dat\"\n")
	c := collectorOf(st, map[string]string{"data-0": b.String()})
	for range 4 {
		if err := c.Collect(context.Background(), &models.Server{ID: 7, Slug: "mc"}, "ns"); err != nil {
			t.Fatal(err)
		}
	}
	got := auditDetails(t, st, 7)
	if !strings.Contains(got, "sftp.delete /world/level.dat") {
		t.Error("a change after a busy second was not recorded")
	}
	if n := strings.Count(got, "sftp.chmod"); n != 3 {
		t.Errorf("%d entries for the busy second, want one for each of the 3 passes it takes", n)
	}
	seen := 0
	for _, l := range strings.Split(got, "\n") {
		var more int
		if i := strings.LastIndex(l, "(+"); i >= 0 && strings.HasPrefix(l, "sftp.chmod") {
			fmt.Sscanf(l[i:], "(+%d more)", &more)
			seen += more + shownPaths
		}
	}
	if seen != 700 {
		t.Errorf("%d changes counted, want each of the 700 once", seen)
	}
}

// A log cut short in one pod holds the cursor there: nothing of it is passed
// over because another pod's log goes further.
func TestTheCursorStopsWhereALogWasCut(t *testing.T) {
	st := newStore(t)
	at := time.Date(2026, 10, 3, 8, 0, 0, 0, time.UTC)
	var b strings.Builder
	for i := range 400 { // 1.6 MiB
		fmt.Fprintf(&b, "%s sftp: \"a\" write \"/%d%s\"\n", at.Add(time.Duration(i)*time.Second).Format(time.RFC3339Nano), i, strings.Repeat("x", 4000))
	}
	b.WriteString(at.Add(400*time.Second).Format(time.RFC3339Nano) + " sftp: \"a\" remove \"/last\"\n")
	other := at.Add(time.Hour).Format(time.RFC3339Nano) + " sftp: \"b\" mkdir \"/later\"\n"
	c := collectorOf(st, map[string]string{"old": b.String(), "new": other})
	for range 3 {
		if err := c.Collect(context.Background(), &models.Server{ID: 7, Slug: "mc"}, "ns"); err != nil {
			t.Fatal(err)
		}
	}
	got := auditDetails(t, st, 7)
	if strings.Count(got, "sftp.delete /last") != 1 || strings.Count(got, "sftp.mkdir /later") != 1 {
		t.Errorf("want /last and /later once each, got:\n%.2000s", got)
	}
}

// Lines that record nothing move the cursor too.
func TestLinesWithoutAChangeAreReadOnce(t *testing.T) {
	st := newStore(t)
	var b strings.Builder
	at := time.Date(2026, 10, 3, 8, 0, 0, 0, time.UTC)
	for i := range 300 {
		fmt.Fprintf(&b, "%s sftp: \"a\" setstat \"/%s\"\n", at.Add(time.Duration(i)*time.Microsecond).Format(time.RFC3339Nano), strings.Repeat("x", 4000))
	}
	b.WriteString("2026-10-03T08:00:00.9Z sftp: \"a\" remove \"/f\"\n")
	c := collectorOf(st, map[string]string{"data-0": b.String()})
	for range 3 {
		if err := c.Collect(context.Background(), &models.Server{ID: 7, Slug: "mc"}, "ns"); err != nil {
			t.Fatal(err)
		}
	}
	if got := auditDetails(t, st, 7); got != "sftp.delete /f\n" {
		t.Errorf("recorded %q", got)
	}
}

// A file name may hold any byte: it is recorded as valid text, of a bounded
// length, and holds back neither the changes before it nor those after.
func TestAnyFileNameIsRecorded(t *testing.T) {
	st := newStore(t)
	log := "2026-10-03T08:00:01Z sftp: \"a\" write \"/ok\"\n" +
		"2026-10-03T08:00:02Z sftp: \"a\" mkdir \"/bad\\xff\\x00name\"\n" +
		"2026-10-03T08:00:03Z sftp: \"a\" remove \"/" + strings.Repeat("é", 4000) + "\"\n" +
		"2026-10-03T08:00:04Z sftp: \"a\" symlink \"/after\"\n"
	c := collectorOf(st, map[string]string{"data-0": log})
	for range 3 {
		if err := c.Collect(context.Background(), &models.Server{ID: 7, Slug: "mc"}, "ns"); err != nil {
			t.Fatal(err)
		}
	}
	got := auditDetails(t, st, 7)
	want := "sftp.write /ok\nsftp.mkdir /bad\uFFFD\uFFFDname\nsftp.delete /" + strings.Repeat("é", maxShown/2-1) + "…" + strings.Repeat("é", maxShown/2) + "\nsftp.symlink /after\n"
	if got != want || !utf8.ValidString(got) {
		t.Errorf("recorded:\n%q\nwant:\n%q", got, want)
	}
}

// failing refuses to move the cursor, as a database that goes away does.
type failing struct {
	*store.Store
	fail bool
}

func (f *failing) RecordSFTP(id uint, a []*models.AuditEntry, e []*models.Event, seen time.Time) error {
	if f.fail && len(e) > 0 {
		e = append(e, e[0]) // the same row twice: the last write is refused
	}
	return f.Store.RecordSFTP(id, a, e, seen)
}

// A pass that could not be written leaves nothing behind, and is written whole
// by the next one.
func TestAPassIsWrittenWholeOrNotAtAll(t *testing.T) {
	st := &failing{Store: newStore(t), fail: true}
	c := collectorOf(st, map[string]string{"data-0": sidecarLog + "\n"})
	srv := &models.Server{ID: 7, Slug: "mc"}
	if err := c.Collect(context.Background(), srv, "ns"); err == nil {
		t.Fatal("the failed write was not reported")
	}
	if got := auditDetails(t, st.Store, 7); got != "" {
		t.Errorf("a failed pass left %q", got)
	}
	st.fail = false
	if err := c.Collect(context.Background(), srv, "ns"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(auditDetails(t, st.Store, 7), "\n"); got != 4 {
		t.Errorf("%d entries after the retry, want 4", got)
	}
}

// Neither end of a rename hides the other, and a change whose line is longer
// than what is looked at is recorded all the same.
func TestLongPathsStillSayWhatChanged(t *testing.T) {
	st := newStore(t)
	deep := strings.Repeat("/d", 2000)
	log := "2026-10-03T08:00:01Z sftp: \"a\" rename \"/plugins/" + deep + "/from.jar -> /world/" + deep + "/to.jar\"\n"
	var b strings.Builder
	b.WriteString(log)
	for i := range 12 { // each one cut at another place of an escape
		b.WriteString("2026-10-03T08:00:02Z sftp: \"a\" remove \"/x" + strings.Repeat("y", i) + strings.Repeat(`\u0001`, 30000) + "\"\n")
	}
	b.WriteString("2026-10-03T08:00:03Z sftp: \"a\" mkdir \"/after\"\n")
	c := collectorOf(st, map[string]string{"data-0": b.String()})
	for range 4 {
		if err := c.Collect(context.Background(), &models.Server{ID: 7, Slug: "mc"}, "ns"); err != nil {
			t.Fatal(err)
		}
	}
	got := auditDetails(t, st, 7)
	for _, want := range []string{"/plugins/", "/from.jar -> /world/", "/to.jar\n", "sftp.mkdir /after\n", "sftp.delete /x", "… (cut)"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q is not in what was recorded", want)
		}
	}
	if !strings.Contains(got, "(+7 more)") {
		t.Errorf("the 12 removals are not all counted: %.600q", got)
	}
}
