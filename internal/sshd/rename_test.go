package sshd

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/crypto/ssh"
)

// A plain rename replaces nothing; the one that says it replaces does.
func TestARenameKeepsTheFileAlreadyThere(t *testing.T) {
	root := t.TempDir()
	signer, pub := newKeyPair(t)
	c, _, err := startServer(t, root, []ssh.PublicKey{pub}, signer)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = os.WriteFile(filepath.Join(root, "new"), []byte("new"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "world"), []byte("precious"), 0o644)
	err = c.Rename("new", "world") // SSH_FXP_RENAME, not posix-rename@openssh.com
	b, _ := os.ReadFile(filepath.Join(root, "world"))
	if err == nil || string(b) != "precious" {
		t.Errorf("rename = %v, the file already there now holds %q", err, b)
	}
	if err := c.PosixRename("new", "world"); err != nil {
		t.Errorf("posix-rename: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "world")); string(b) != "new" {
		t.Errorf("after a posix-rename the file holds %q", b)
	}
}
