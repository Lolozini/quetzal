package backup

import (
	"context"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/note"
)

// The message of a backup or a restore is readable by anyone with view access
// to the server, the weakest per-server permission. What it quotes takes more:
// the backup target is the administrators', a database client's error -- it
// names the host, and quotes the file or the rows it stopped on -- the
// databases permission's, a line of the ignore file the files permission's.

var (
	anyURL     = regexp.MustCompile(`(?:s3:)?[a-z][a-z0-9+.-]*://[^\s"']+`)
	ipv4       = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}(?::\d+)?\b`)
	ipv6InPort = regexp.MustCompile(`\[[0-9a-fA-F:.]+(?:%[^\]\s]+)?\](?::\d+)?`)

	databaseStep = regexp.MustCompile(`^(?:could not connect to database|could not list what database|database \S+ could not be|the import stopped, and database|the password of database)[^:]*`)
	ignoreNote   = regexp.MustCompile(`^every file was copied: \S+ (?:was not applied|could not be read)`)
)

// redactRepository removes where the backups go from a message. restic names it
// in most of its errors: the repository's URL, that of the request that failed,
// which its S3 client may have rewritten, the addresses the name resolved to.
// What the message is for ("Access Denied", "no space left") survives.
func redactRepository(msg, repo string) string {
	if msg == "" {
		return msg
	}
	bare := strings.TrimPrefix(repo, "s3:")
	if repo != "" {
		msg = strings.ReplaceAll(msg, repo, "the backup repository")
		// restic also prints the URL without its "s3:" scheme prefix in places.
		msg = strings.ReplaceAll(msg, bare, "the backup repository")
	}
	msg = anyURL.ReplaceAllString(msg, "the object store")
	if u, err := url.Parse(bare); err == nil && u.Hostname() != "" {
		host := regexp.QuoteMeta(u.Hostname())
		// The bucket before the host, or a region's own name of the service:
		// any name of the same domain is the object store's.
		if labels := strings.Split(u.Hostname(), "."); net.ParseIP(u.Hostname()) == nil && len(labels) > 2 {
			host = regexp.QuoteMeta(strings.Join(labels[len(labels)-2:], "."))
		}
		msg = regexp.MustCompile(`(?i)\b(?:[a-z0-9_-]+\.)*`+host+`(?::\d+)?\b`).ReplaceAllString(msg, "the object store")
	}
	msg = ipv6InPort.ReplaceAllString(msg, "the object store")
	return ipv4.ReplaceAllString(msg, "the object store")
}

// jobRepository is the repository an operation's Job was given, which the
// backup settings may have left since: its credentials say, while they are
// there. current is the one of the settings.
func jobRepository(ctx context.Context, cs kubernetes.Interface, ns string, id uint, current string) string {
	sec, err := cs.CoreV1().Secrets(ns).Get(ctx, CredsSecretName, metav1.GetOptions{})
	if err != nil || sec.Labels[BackupLabel] != strconv.FormatUint(uint64(id), 10) {
		return current
	}
	if repo := string(sec.Data["RESTIC_REPOSITORY"]); repo != "" {
		return repo
	}
	return current
}

// PublicMessage is an operation's message for whoever can see the server: what
// failed, and neither the database client's words on it nor the line of the
// ignore file at fault.
func PublicMessage(msg string) string { return MessageFor(msg, false, false) }

// MessageFor is an operation's message for someone who has the databases
// permission on the server or not, and the files one or not.
func MessageFor(msg string, databases, files bool) string {
	if m := databaseStep.FindString(msg); m != "" && !databases {
		return m
	}
	if m := ignoreNote.FindString(msg); m != "" && !files {
		return m
	}
	return msg
}

// PublicNotes is what an operation ended with, for whoever can see the server.
func PublicNotes(b *models.Backup) note.List {
	return note.Read(PublicMessage(b.Message), NotesFor(b.Message, b.Notes, false, false))
}

// NotesFor is MessageFor for the notes beside msg: where the message loses the
// words it quotes, they lose their detail.
func NotesFor(msg string, notes note.List, databases, files bool) note.List {
	if MessageFor(msg, databases, files) == msg {
		return notes
	}
	return notes.Without("detail")
}

// databaseCauses are the sentences the database steps' scripts end with. Their
// values are the expression's groups, in the order of params.
var databaseCauses = []struct {
	code   string
	params []string
	says   *regexp.Regexp
}{
	{"database_unreachable", []string{"database", "detail"}, regexp.MustCompile(`^could not connect to database (\S+): ?(.*)$`)},
	{"database_not_listed", []string{"database", "detail"}, regexp.MustCompile(`^could not list what database (\S+) holds: ?(.*)$`)},
	{"database_not_emptied", []string{"database", "detail"}, regexp.MustCompile(`^database (\S+) could not be emptied: ?(.*)$`)},
	{"database_not_dumped", []string{"database", "detail"}, regexp.MustCompile(`^database (\S+) could not be dumped: ?(.*)$`)},
	{"database_not_loaded", []string{"database", "detail"}, regexp.MustCompile(`^database (\S+) could not be loaded, and holds part of the backup: ?(.*)$`)},
	{"import_stopped", []string{"database", "detail"}, regexp.MustCompile(`^the import stopped, and database (\S+) holds part of the file: ?(.*)$`)},
	{"backup_without_dump", []string{"database"}, regexp.MustCompile(`^the backup holds no dump of database (\S+)$`)},
	{"import_file_missing", []string{"file"}, regexp.MustCompile(`^(.+) is not in the server's files$`)},
	{"import_file_outside", []string{"file"}, regexp.MustCompile(`^(.+) leads outside the server's files$`)},
	{"import_file_not_regular", []string{"file"}, regexp.MustCompile(`^(.+) is not a file$`)},
	{"import_file_unreadable", []string{"file"}, regexp.MustCompile(`^(.+) cannot be read$`)},
	{"import_file_not_gzip", []string{"file"}, regexp.MustCompile(`^(.+) is not a gzip file, or it is damaged$`)},
}

// databaseNote gives a database step's failure its code.
func databaseNote(line string) note.Note {
	for _, c := range databaseCauses {
		m := c.says.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		p := note.Params{}
		for i, name := range c.params {
			p[name] = m[i+1]
		}
		return note.Newf(c.code, p, "%s", line)
	}
	return outputNote(line)
}

// outputNote is a failure nothing above explains, in the Job's own words.
func outputNote(line string) note.Note {
	if line == "" {
		return note.Note{}
	}
	return note.Newf("job_output", note.Params{"detail": line}, "%s", line)
}
