package sshd

import (
	"errors"
	"net"
	"os"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/lolozini/quetzal/internal/crypto"

	"github.com/lolozini/quetzal/internal/authkeys"
)

// startBare starts a server with no authorized keys and returns its address. No
// client here ever authenticates: the point is what happens to one that doesn't.
func startBare(t *testing.T, cfg Config) *Server {
	t.Helper()
	hostKey, err := crypto.GenerateSSHHostKey()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Addr = "127.0.0.1:0"
	cfg.Root = t.TempDir()
	cfg.HostKey = hostKey
	cfg.AuthorizedKeys = func() []authkeys.Key { return nil }
	srv, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	t.Cleanup(func() { srv.Close() })
	if srv.Addr() == nil {
		t.Fatal("server did not bind")
	}
	return srv
}

// A connection that opens a socket and then says nothing must be dropped. This
// server is a sidecar in the game server's own pod, on a NodePort: without a
// deadline, holding thousands of these costs an attacker nothing and costs the
// pod its memory limit.
func TestSilentConnectionIsDropped(t *testing.T) {
	srv := startBare(t, Config{HandshakeTimeout: 300 * time.Millisecond})

	c, err := net.Dial("tcp", srv.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	// Read past the server's version banner and then wait to be cut off. Without
	// the deadline this read blocks until the test's own deadline instead.
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 512)
	start := time.Now()
	for {
		_, err := c.Read(buf)
		if err != nil {
			if errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatalf("connection still open after %s: no handshake deadline", time.Since(start))
			}
			break // EOF / reset: the server dropped us, which is the point
		}
		if time.Since(start) > 4*time.Second {
			t.Fatal("connection still open: no handshake deadline")
		}
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("took %s to drop a silent connection", d)
	}
}

// Beyond the cap, a new connection takes the place of the oldest, which is
// closed: what an unauthenticated flood can tie up stays bounded.
func TestPendingHandshakeCap(t *testing.T) {
	srv := startBare(t, Config{
		HandshakeTimeout:     30 * time.Second,
		MaxPendingHandshakes: 1,
	})
	banner := func(c net.Conn) error {
		_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
		_, err := c.Read(make([]byte, 512))
		return err
	}
	hog, err := net.Dial("tcp", srv.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer hog.Close()
	// The server writes its version banner first.
	if err := banner(hog); err != nil {
		t.Fatalf("no banner from the server: %v", err)
	}
	second, err := net.Dial("tcp", srv.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if err := banner(second); err != nil {
		t.Fatalf("the second connection is not served: %v", err)
	}
	// The hog is cut. It may have been sent its key exchange before.
	for {
		if err = banner(hog); err != nil {
			break
		}
	}
	if errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("both connections are held: the cap is not applied")
	}
}

// An authenticated session must not inherit the handshake deadline: SFTP sits
// idle between operations, and a deadline that is right for an anonymous
// connection would disconnect a working client mid-transfer.
func TestAuthenticatedSessionOutlivesHandshakeTimeout(t *testing.T) {
	signer, pub := newKeyPair(t)
	hostKey, err := crypto.GenerateSSHHostKey()
	if err != nil {
		t.Fatal(err)
	}
	srv, err := New(Config{
		Addr: "127.0.0.1:0", Root: t.TempDir(), HostKey: hostKey,
		HandshakeTimeout: 250 * time.Millisecond,
		AuthorizedKeys:   func() []authkeys.Key { return keysFor(pub) },
	})
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	defer srv.Close()

	cl, err := ssh.Dial("tcp", srv.Addr().String(), &ssh.ClientConfig{
		User:            "quetzal",
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()

	// Idle well past the handshake deadline, then use the connection.
	time.Sleep(600 * time.Millisecond)
	if _, _, err := cl.SendRequest("keepalive@openssh.com", true, nil); err != nil {
		t.Fatalf("session died after the handshake deadline elapsed: %v", err)
	}
}
