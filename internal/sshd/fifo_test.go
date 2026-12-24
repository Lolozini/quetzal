package sshd

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/pkg/sftp"
)

// A named pipe in the data is refused at once: opening one waits for its other
// end, which nobody may ever open.
func TestANamedPipeIsRefusedAtOnce(t *testing.T) {
	base := t.TempDir()
	pipe := filepath.Join(base, "pipe")
	if err := syscall.Mkfifo(pipe, 0o644); err != nil {
		t.Fatal(err)
	}
	_, dial := startLimited(t, Config{Root: base})
	c, err := dial("alice")
	if err != nil {
		t.Fatal(err)
	}
	sc, err := sftp.NewClient(c)
	if err != nil {
		t.Fatal(err)
	}
	for name, op := range map[string]func() error{
		"truncate": func() error { return sc.Truncate("/pipe", 0) },
		"read":     func() error { _, err := sc.Open("/pipe"); return err },
		"write":    func() error { _, err := sc.OpenFile("/pipe", os.O_WRONLY); return err },
	} {
		done := make(chan error, 1)
		go func() { done <- op() }()
		select {
		case err := <-done:
			if err == nil {
				t.Errorf("%s: no error", name)
			}
		case <-time.After(3 * time.Second):
			t.Errorf("%s: still waiting", name)
			// Let the server's goroutine go.
			if f, err := os.OpenFile(pipe, os.O_RDWR, 0); err == nil {
				defer f.Close()
			}
			<-done
		}
	}
	// The session goes on.
	if _, err := sc.ReadDir("/"); err != nil {
		t.Error(err)
	}
}
