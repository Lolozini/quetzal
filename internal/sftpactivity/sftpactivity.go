// Package sftpactivity turns what SFTP sessions change into a server's
// activity. The SFTP sidecar logs each change, one line a change; the
// controller reads that log from where it last stopped and records the changes
// in the audit log and the event feed, as the panel's file manager does its
// own. The sidecar itself holds no credential to the panel and reaches nothing
// in the cluster, which stays so.
package sftpactivity

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/note"
)

// Actions a session's changes are recorded under. The sidecar logs a setstat
// as what it changed, "truncate" for a file's size and "chmod" for its mode,
// and one that set times alone, as clients send after every upload, not at
// all. "setstat", which older sidecars logged for each one, is left out: it
// does not say whether anything changed.
var actions = map[string]string{
	"write":    "sftp.write",
	"mkdir":    "sftp.mkdir",
	"remove":   "sftp.delete",
	"rmdir":    "sftp.delete",
	"rename":   "sftp.rename",
	"symlink":  "sftp.symlink",
	"link":     "sftp.link",
	"truncate": "sftp.truncate",
	"chmod":    "sftp.chmod",
}

// Actions is every action this package records, for the event catalogue.
var Actions = []string{"sftp.write", "sftp.mkdir", "sftp.delete", "sftp.rename", "sftp.symlink", "sftp.link", "sftp.truncate", "sftp.chmod"}

// Op is one change a session made.
type Op struct {
	At     time.Time
	User   string
	Action string
	Path   string
}

// Parse reads a sidecar log fetched with timestamps and returns the changes
// made after since, oldest first. Anything else the log holds -- the sidecar
// starting, a line cut short by a size limit -- is skipped.
//
// Times are kept to the microsecond: that is what PostgreSQL stores, and a
// cursor read back rounded down would otherwise find its own line after it.
func Parse(log string, since time.Time) []Op {
	p, _ := read(strings.NewReader(log), since)
	return p.ops
}

const (
	// maxNew is how much of a log one pass takes in, counted from the cursor;
	// the rest is read on the next one, from where this one stopped.
	maxNew = 1 << 20
	// maxRead is how much one pass reads in all. A log is read from the start
	// of the cursor's second, so what the last pass took of that second comes
	// first, however much it is.
	maxRead = 64 << 20
	// maxLine is how much of a line is looked at: a change is recorded with what
	// of its path fits in it.
	maxLine = 64 << 10
)

// pass is what one pass found in one log.
type pass struct {
	ops []Op
	// last is the time of the last whole line read after the cursor, zero
	// without one; more is set when the log goes on after it.
	last time.Time
	more bool
	// stuck is set when maxRead was reached before anything new.
	stuck bool
}

// read reads a sidecar log from its start, passing over the lines up to since.
func read(r io.Reader, since time.Time) (pass, error) {
	var p pass
	br := bufio.NewReaderSize(r, maxLine)
	total, taken := 0, 0
	for {
		line, err := br.ReadSlice('\n')
		n := len(line)
		at, ok := lineTime(line)
		if ok && taken >= maxNew && at.After(p.last) {
			p.more = true
			return p, nil
		}
		tooLong := errors.Is(err, bufio.ErrBufferFull)
		if (err == nil || tooLong) && ok && at.After(since) {
			taken += n
			p.last = at
			text := string(line)
			if tooLong {
				text = closeQuote(text)
			}
			if op, isOp := parseLine(text); isOp {
				if tooLong {
					op.Path += "… (cut)"
				}
				p.ops = append(p.ops, op)
			}
		}
		for errors.Is(err, bufio.ErrBufferFull) { // the rest of a line too long
			line, err = br.ReadSlice('\n')
			n += len(line)
		}
		total += n
		switch {
		case errors.Is(err, io.EOF):
			return p, nil // a line without its end is still being written
		case err != nil && !p.last.IsZero():
			p.more = true
			return p, nil // what was read is good; the next pass goes on
		case err != nil:
			return p, err
		case total >= maxRead:
			p.more, p.stuck = true, p.last.IsZero()
			return p, nil
		}
	}
}

// closeQuote ends the path of a line cut short, before an escape cut in two.
func closeQuote(line string) string {
	for cut := range 10 {
		end := max(0, len(line)-cut)
		if i := strings.IndexByte(line, '"'); i < 0 || i >= end {
			return line
		}
		whole := line[:end] + `"`
		if _, ok := parseLine(whole); ok {
			return whole
		}
	}
	return line
}

// lineTime reads the time a line starts with, to the microsecond as Parse says.
func lineTime(line []byte) (time.Time, bool) {
	ts, _, ok := bytes.Cut(line, []byte(" "))
	if !ok || len(ts) > len(time.RFC3339Nano)+10 {
		return time.Time{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, string(ts))
	return at.UTC().Truncate(time.Microsecond), err == nil
}

// parseLine reads `<RFC3339 time> sftp: "<user>" <op> "<path>"`. The user is
// read bare too, as the first sidecars to log changes wrote it.
func parseLine(line string) (Op, bool) {
	ts, rest, ok := strings.Cut(strings.TrimRight(line, "\r\n"), " ")
	if !ok {
		return Op{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return Op{}, false
	}
	rest, ok = strings.CutPrefix(rest, "sftp: ")
	if !ok {
		return Op{}, false
	}
	var user string
	if strings.HasPrefix(rest, `"`) {
		q, err := strconv.QuotedPrefix(rest)
		if err != nil {
			return Op{}, false
		}
		user, _ = strconv.Unquote(q)
		rest = strings.TrimPrefix(rest[len(q):], " ")
	} else if user, rest, ok = strings.Cut(rest, " "); !ok {
		return Op{}, false
	}
	verb, quoted, ok := strings.Cut(rest, " ")
	if !ok || user == "" {
		return Op{}, false
	}
	action, known := actions[verb]
	if !known {
		return Op{}, false
	}
	path, err := strconv.Unquote(quoted)
	if err != nil {
		return Op{}, false
	}
	return Op{At: at.UTC().Truncate(time.Microsecond), User: user, Action: action, Path: path}, true
}

// shownPaths is how many paths one entry names before counting the rest: a
// folder of a thousand files uploaded at once is one line of activity, not a
// thousand.
const shownPaths = 5

// maxShown is how much of one path an entry shows, in characters.
const maxShown = 256

// shown makes a path or a name from a session fit for the audit log: valid
// text -- a file name may hold any byte but "/" and NUL, and a database
// refuses what is not UTF-8 -- of a bounded length. A long one loses its
// middle: where it is and what it is called both stay.
func shown(s string) string {
	s = strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "\uFFFD")
	if r := []rune(s); len(r) > maxShown {
		return string(r[:maxShown/2]) + "…" + string(r[len(r)-maxShown/2:])
	}
	return s
}

// shownPath is shown for the path of an op: both sides of a rename or a link
// are shortened on their own, so that neither hides the other.
func shownPath(action, path string) string {
	switch action {
	case "sftp.rename", "sftp.symlink", "sftp.link":
		if from, to, ok := strings.Cut(path, " -> "); ok {
			return shown(from) + " -> " + shown(to)
		}
	}
	return shown(path)
}

// Entry is the changes one person made of one kind, read in one pass.
type Entry struct {
	At     time.Time // the last of them
	User   string
	Action string
	Paths  []string
}

// Detail names the paths, the first few of them when there are many.
func (e Entry) Detail() string { return e.note().String() }

// note is Detail, with a code when it says more than the paths.
func (e Entry) note() note.Note {
	paths := make([]string, 0, shownPaths)
	for _, p := range e.Paths[:min(len(e.Paths), shownPaths)] {
		paths = append(paths, shownPath(e.Action, p))
	}
	names := strings.Join(paths, ", ")
	if more := len(e.Paths) - len(paths); more > 0 {
		return note.Newf("files_selected", note.Params{"files": paths, "more": more}, "%s (+%d more)", names, more)
	}
	return note.Text(names)
}

// Group gathers ops by person and kind, in the order each first appears.
func Group(ops []Op) []Entry {
	var out []Entry
	at := map[[2]string]int{}
	for _, op := range ops {
		k := [2]string{op.User, op.Action}
		i, ok := at[k]
		if !ok {
			i = len(out)
			at[k] = i
			out = append(out, Entry{User: op.User, Action: op.Action})
		}
		out[i].Paths = append(out[i].Paths, op.Path)
		out[i].At = op.At
	}
	return out
}

// Store is what the collector records into.
type Store interface {
	SFTPCursor(serverID uint) (time.Time, error)
	// RecordSFTP writes the entries of a pass and moves the cursor to seen, all
	// or nothing: entries written without the cursor would be written again.
	RecordSFTP(serverID uint, audit []*models.AuditEntry, events []*models.Event, seen time.Time) error
	GetUserByUsername(username string) (*models.User, error)
}

// Collector reads the SFTP logs of a cluster's servers.
type Collector struct {
	Store Store
	// Pods names the server's pods running the SFTP sidecar.
	Pods func(ctx context.Context, ns, slug string) ([]string, error)
	// Logs reads the sidecar's log of a pod, with timestamps, from since on
	// (all of it when since is zero). It may start earlier: at since's second.
	Logs func(ctx context.Context, ns, pod string, since time.Time) (io.ReadCloser, error)
}

// Collect records what SFTP sessions changed on srv since the last pass.
func (c *Collector) Collect(ctx context.Context, srv *models.Server, ns string) error {
	since, err := c.Store.SFTPCursor(srv.ID)
	if err != nil {
		return err
	}
	pods, err := c.Pods(ctx, ns, srv.Slug)
	if err != nil {
		return err
	}
	var ops []Op
	var seen, end time.Time // the last line read, and where the first log cut short stops
	for _, pod := range pods {
		p, err := c.read(ctx, ns, pod, since)
		if err != nil {
			return fmt.Errorf("read the SFTP log of %s: %w", pod, err)
		}
		if p.stuck {
			// Never as long as the kubelet rotates logs at its default of 10 MiB.
			log.Printf("sftp activity of %s: over %d MiB of log in one second; what is left of it is skipped", srv.Slug, maxRead>>20)
			p.last = since.Truncate(time.Second).Add(time.Second)
		}
		if p.more && (end.IsZero() || p.last.Before(end)) {
			end = p.last
		}
		if p.last.After(seen) {
			seen = p.last
		}
		ops = append(ops, p.ops...)
	}
	if !end.IsZero() {
		// The next pass goes on from there, for every pod.
		seen = end
		ops = slices.DeleteFunc(ops, func(op Op) bool { return op.At.After(end) })
	}
	if seen.IsZero() {
		return nil
	}
	// Two pods only during a replacement, whose logs then interleave.
	sort.SliceStable(ops, func(i, j int) bool { return ops[i].At.Before(ops[j].At) })
	var audit []*models.AuditEntry
	var events []*models.Event
	for _, e := range Group(ops) {
		user := shown(e.User)
		said := e.note()
		detail, notes := said.String(), note.Of(said).Coded()
		a := &models.AuditEntry{CreatedAt: e.At, ServerID: srv.ID, Action: e.Action, Detail: detail, Notes: notes, Username: user}
		ev := &models.Event{CreatedAt: e.At, ServerID: srv.ID, Type: e.Action, Message: srv.Slug + ": " + detail, Notes: notes, Username: user}
		if u, err := c.Store.GetUserByUsername(user); err == nil {
			a.UserID, ev.UserID = u.ID, u.ID
			a.Username, ev.Username = u.Username, u.Username
		}
		audit, events = append(audit, a), append(events, ev)
	}
	return c.Store.RecordSFTP(srv.ID, audit, events, seen)
}

func (c *Collector) read(ctx context.Context, ns, pod string, since time.Time) (pass, error) {
	rc, err := c.Logs(ctx, ns, pod, since)
	if err != nil {
		return pass{}, err
	}
	defer rc.Close()
	return read(rc, since)
}
