package sshd

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/authkeys"
	"github.com/lolozini/quetzal/internal/crypto"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// A setstat was logged as "setstat", which the controller does not record,
// whatever it changed: a file cut to nothing or made unreadable over SFTP was
// in no activity. The log names the change now, and a setstat that changes
// nothing here, the times a client sets after an upload, has no line.
func TestASetstatIsLoggedAsTheChangeItMade(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "level.dat"), []byte("world"), 0o644); err != nil {
		t.Fatal(err)
	}
	signer, pub := newKeyPair(t)
	hostKey, err := crypto.GenerateSSHHostKey()
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var logged []string
	srv, err := New(Config{
		Addr: "127.0.0.1:0", Root: root, HostKey: hostKey,
		AuthorizedKeys: func() []authkeys.Key { return []authkeys.Key{{Key: pub, Users: []string{"alice"}}} },
		LogOp: func(user, op, p string) {
			mu.Lock()
			logged = append(logged, user+" "+op+" "+p)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve() }()
	t.Cleanup(func() { _ = srv.Close() })
	<-srv.ready
	conn, err := ssh.Dial("tcp", srv.Addr().String(), &ssh.ClientConfig{
		User: "alice", Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	c, err := sftp.NewClient(conn)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Chtimes("/level.dat", time.Unix(1, 0), time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	if err := c.Truncate("/level.dat", 0); err != nil {
		t.Fatal(err)
	}
	if err := c.Chmod("/level.dat", 0); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{"alice truncate /level.dat", "alice chmod /level.dat"}
	if strings.Join(logged, "\n") != strings.Join(want, "\n") {
		t.Errorf("logged:\n%s\nwant:\n%s", strings.Join(logged, "\n"), strings.Join(want, "\n"))
	}
}

// A setstat of both the size and the mode makes both changes and names both.
func TestASetstatOfSizeAndModeNamesBoth(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "level.dat")
	if err := os.WriteFile(file, []byte("world"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := rootedHandlers(dir).FileCmd.(*root)
	t.Cleanup(func() { _ = r.Close() })
	// One SSH_FXP_SETSTAT with a size and permissions, as a client may send it
	// (pkg/sftp's own client sends them apart). The library fills a request's
	// attribute flags only from a packet, so the parsed attributes go to
	// setAttrs directly.
	p, err := r.safe("/level.dat", true)
	if err != nil {
		t.Fatal(err)
	}
	made, err := r.setAttrs(p, sftp.FileAttrFlags{Size: true, Permissions: true}, &sftp.FileStat{Size: 0, Mode: 0o600})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(made, " ") != "truncate chmod" {
		t.Errorf("named %q, want truncate and chmod", made)
	}
	fi, err := os.Stat(file)
	if err != nil || fi.Size() != 0 || fi.Mode().Perm() != 0o600 {
		t.Errorf("after the setstat: %v %v", fi, err)
	}
}

// halfSetstat truncates and then fails to change the mode, as root does on a
// file the sidecar may write but does not own.
type halfSetstat struct{ sftp.FileCmder }

func (halfSetstat) setstatOps(*sftp.Request) ([]string, error) {
	return []string{"truncate"}, os.ErrPermission
}

// A setstat whose chmod failed after its truncation was not logged at all,
// though the file was cut: the truncation is logged, and the error kept.
func TestATruncationIsLoggedWhenTheChmodAfterItFails(t *testing.T) {
	var logged []string
	l := loggedCmd{halfSetstat{}, func(op, p string) { logged = append(logged, op+" "+p) }}
	err := l.Filecmd(sftp.NewRequest("Setstat", "/level.dat"))
	if !errors.Is(err, os.ErrPermission) {
		t.Errorf("error = %v, want the chmod's", err)
	}
	if strings.Join(logged, "\n") != "truncate /level.dat" {
		t.Errorf("logged %q, want the truncation", logged)
	}
}
