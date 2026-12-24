package backup

import (
	"context"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/note"
)

// Whatever address an error names the object store by, the message leaves it
// out, and keeps what went wrong.
func TestAMessageNamesNoAddress(t *testing.T) {
	for name, c := range map[string]struct{ repo, line string }{
		"a resolved address": {"s3:https://s3.lan.example/ops/mc", `Fatal: Stat: read tcp 10.244.1.7:51820->198.51.100.7:443: connection reset by peer`},
		"an IPv6 address":    {"s3:https://s3.lan.example/ops/mc", `Fatal: Stat: read tcp [2001:db8::1]:51820->[2001:db8::2]:443: connection reset by peer`},
		"the bucket's host":  {"s3:https://s3.eu-west-3.amazonaws.com/ops/mc", `Fatal: Get "https://ops.s3.dualstack.eu-west-3.amazonaws.com/mc/config": EOF, connection reset by peer`},
		"a bare host":        {"s3:https://s3.eu-west-3.amazonaws.com/ops/mc", `Fatal: ops.s3.dualstack.eu-west-3.amazonaws.com: connection reset by peer`},
		"a default port":     {"s3:https://s3.lan.example:443/ops/mc", `Fatal: Get "https://s3.lan.example/ops/mc/config": connection reset by peer`},
		"another target":     {"s3:https://s3.lan.example/ops/mc", `Fatal: open repository at s3:http://old.store.example:9000/ops/mc: connection reset by peer`},
	} {
		got := failureMessage(c.line, c.repo)
		for _, leak := range []string{"ops", "10.244", "198.51", "2001:db8", "amazonaws", "lan.example", "store.example"} {
			if strings.Contains(got, leak) {
				t.Errorf("%s: the message names %q: %s", name, leak, got)
			}
		}
		if !strings.Contains(got, "connection reset by peer") {
			t.Errorf("%s: the message lost its cause: %s", name, got)
		}
	}
	for _, kept := range []string{"no space left on device", "Fatal: /data/mods/a.b.jar: permission denied", "exit 1.2.3"} {
		if got := redactRepository(kept, "s3:https://s3.lan.example/ops/mc"); got != kept {
			t.Errorf("%q became %q", kept, got)
		}
	}
}

// An operation's error is read with the repository its Job was given, not the
// one of settings changed since.
func TestAFailureIsReadWithTheJobsOwnTarget(t *testing.T) {
	_, _, _, _, cs := dbFixture(t, true)
	sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: CredsSecretName, Namespace: dbNS, Labels: map[string]string{BackupLabel: "7"}},
		Data: map[string][]byte{"RESTIC_REPOSITORY": []byte("s3:https://old/b/ts")}}
	if _, err := cs.CoreV1().Secrets(dbNS).Create(context.Background(), sec, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := jobRepository(context.Background(), cs, dbNS, 7, "current"); got != "s3:https://old/b/ts" {
		t.Errorf("repository = %q, want the Job's", got)
	}
	if got := jobRepository(context.Background(), cs, dbNS, 8, "current"); got != "current" {
		t.Errorf("repository = %q, want the settings'", got)
	}
}

// Whoever can see the server reads what failed; the client's error and the
// ignore file's text take the permission of where they come from.
func TestAMessageLeavesOutWhatTakesAPermission(t *testing.T) {
	const secret = "secret-word"
	for _, c := range []struct{ msg, public string }{
		{"could not connect to database s1_a: ERROR 2002: Can't connect to 'secret-word'", "could not connect to database s1_a"},
		{"could not list what database s1_a holds: secret-word", "could not list what database s1_a holds"},
		{"database s1_a could not be dumped: secret-word: x", "database s1_a could not be dumped"},
		{"database s1_a could not be emptied: secret-word", "database s1_a could not be emptied"},
		{"database s1_a could not be loaded, and holds part of the backup: secret-word", "database s1_a could not be loaded, and holds part of the backup"},
		{"the import stopped, and database s1_a holds part of the file: ERROR 1064 at line 3: near 'secret-word'", "the import stopped, and database s1_a holds part of the file"},
	} {
		if got := PublicMessage(c.msg); got != c.public {
			t.Errorf("%q reads %q", c.msg, got)
		}
		if got := MessageFor(c.msg, true, false); got != c.msg {
			t.Errorf("with the databases permission, %q reads %q", c.msg, got)
		}
	}
	ignored := `every file was copied: .quetzalignore was not applied: line 1: "[secret-word" is not a valid pattern`
	if got := MessageFor(ignored, true, false); strings.Contains(got, secret) || !strings.HasSuffix(got, "was not applied") {
		t.Errorf("without the files permission: %q", got)
	}
	if got := MessageFor(ignored, false, true); got != ignored {
		t.Errorf("with the files permission: %q", got)
	}
	for _, whole := range []string{"", OtherTargetMessage, "database s1_a was not restored: the server no longer has it", "the backup holds no dump of database s1_a"} {
		if got := PublicMessage(whole); got != whole {
			t.Errorf("%q became %q", whole, got)
		}
	}
	// What the scripts say is what is recognized above.
	for _, words := range []string{"could not connect to database $", "could not list what database $", "database $DB_NAME could not be emptied",
		"database $DB_NAME could not be dumped", "database $DB_NAME could not be loaded, and", "the import stopped, and database $"} {
		if !strings.Contains(dumpScript+loadScript+importScript, `fatal "`+words) {
			t.Errorf("no script says %q any more", words)
		}
	}
}

// The event of a failure is public too.
func TestAFailuresEventIsPublic(t *testing.T) {
	m, st, srv, _, _ := dbFixture(t, true)
	for _, dir := range []models.BackupDirection{models.DirBackup, models.DirRestore, models.DirDatabaseImport} {
		b := &models.Backup{ServerID: srv.ID, Direction: dir, Phase: models.BackupRunning}
		if err := st.CreateBackup(b); err != nil {
			t.Fatal(err)
		}
		if err := m.finish(b, models.BackupFailed, 0, note.Text("database s1_a could not be loaded, and: near 'secret-word'")); err != nil {
			t.Fatal(err)
		}
		es, err := st.ListEventsForServer(srv.ID, 0, 1)
		if err != nil || len(es) != 1 || strings.Contains(es[0].Message, "secret-word") || !strings.Contains(es[0].Message, "could not be loaded") {
			t.Errorf("%s: event %v, %v", dir, es, err)
		}
		if got, _ := st.GetBackup(b.ID); !strings.Contains(got.Message, "secret-word") {
			t.Errorf("%s: the record lost its error: %q", dir, got.Message)
		}
	}
}
