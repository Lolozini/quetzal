package dbprovision

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/lolozini/quetzal/internal/models"
)

// testCert is a self-signed certificate for 127.0.0.1, made up for the test,
// and its PEM.
func testCert(t *testing.T) (tls.Certificate, *x509.Certificate, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "quetzal test database"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pemText := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, leaf, pemText
}

// The admin connection logs in as the server's administrator and sends every
// password it sets. Unless the host says otherwise it requires TLS, verifies
// the certificate and its name, and never falls back to plaintext. Less is an
// explicit setting of the host.
func TestAdminConnectionRequiresVerifiedTLS(t *testing.T) {
	_, leaf, caPEM := testCert(t)

	for _, mode := range []string{"", models.DBTLSVerify} {
		cfg, err := Conn{Host: "192.0.2.10", Port: 3306, TLSMode: mode}.config("")
		if err != nil {
			t.Fatalf("mode %q: %v", mode, err)
		}
		if cfg.TLS == nil || cfg.TLS.InsecureSkipVerify || cfg.TLS.ServerName != "192.0.2.10" || cfg.TLS.RootCAs != nil {
			t.Errorf("mode %q: TLS %+v, want required, verified against the system roots for 192.0.2.10", mode, cfg.TLS)
		}
		if cfg.AllowFallbackToPlaintext {
			t.Errorf("mode %q falls back to plaintext", mode)
		}
	}

	cfg, err := Conn{Host: "127.0.0.1", Port: 3306, TLSCA: caPEM}.config("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TLS == nil || cfg.TLS.InsecureSkipVerify || cfg.TLS.RootCAs == nil || cfg.AllowFallbackToPlaintext {
		t.Fatalf("with a CA: TLS %+v, fallback %v, want required and verified against the CA", cfg.TLS, cfg.AllowFallbackToPlaintext)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: cfg.TLS.RootCAs}); err != nil {
		t.Errorf("a certificate of the pinned CA does not verify: %v", err)
	}

	cfg, err = Conn{Host: "192.0.2.10", Port: 3306, TLSMode: models.DBTLSSkipVerify}.config("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TLS == nil || !cfg.TLS.InsecureSkipVerify || cfg.AllowFallbackToPlaintext {
		t.Errorf("skip-verify: TLS %+v, fallback %v, want required, unverified", cfg.TLS, cfg.AllowFallbackToPlaintext)
	}

	cfg, err = Conn{Host: "192.0.2.10", Port: 3306, TLSMode: models.DBTLSDisabled}.config("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TLS != nil {
		t.Errorf("disabled: TLS %+v, want none", cfg.TLS)
	}

	if _, err := (Conn{Host: "192.0.2.10", Port: 3306, TLSMode: "preferred"}).config(""); !errors.Is(err, ErrInvalidTLSMode) {
		t.Errorf("mode preferred: %v, want ErrInvalidTLSMode", err)
	}
	if _, err := (Conn{Host: "192.0.2.10", Port: 3306, TLSCA: "not a certificate"}).config(""); !errors.Is(err, ErrInvalidTLSCA) {
		t.Errorf("a CA that is not PEM: %v, want ErrInvalidTLSCA", err)
	}
}

// A host registered before the TLS setting existed reads as verify. A managed
// host, Quetzal's own MariaDB reached in-cluster, is administered without TLS
// whatever its row says.
func TestHostConnTakesTheHostsTLSSetting(t *testing.T) {
	ext := &models.DatabaseHost{Kind: models.DBHostExternal, Host: "192.0.2.10", Port: 3306, AdminUser: "root"}
	if c := HostConn(ext, "made-up-pw"); c.TLSMode != "" || c.Host != "192.0.2.10" || c.Port != 3306 || c.User != "root" || c.Password != "made-up-pw" {
		t.Errorf("external host: %+v", c)
	}
	ext.TLSMode = models.DBTLSSkipVerify
	if c := HostConn(ext, "made-up-pw"); c.TLSMode != models.DBTLSSkipVerify {
		t.Errorf("external host set to skip-verify: mode %q", c.TLSMode)
	}
	managed := &models.DatabaseHost{Kind: models.DBHostManaged, Host: "10.0.0.9", Port: 3306, AdminUser: "root", TLSMode: models.DBTLSVerify}
	if c := HostConn(managed, "made-up-pw"); c.TLSMode != models.DBTLSDisabled {
		t.Errorf("managed host: mode %q, want disabled", c.TLSMode)
	}
}

// greeting is a MySQL protocol-10 server greeting, offering TLS when withTLS.
func greeting(withTLS bool) []byte {
	const (
		longPassword = 0x00000001
		protocol41   = 0x00000200
		ssl          = 0x00000800
		secureConn   = 0x00008000
		pluginAuth   = 0x00080000
	)
	flags := uint32(longPassword | protocol41 | secureConn | pluginAuth)
	if withTLS {
		flags |= ssl
	}
	p := []byte{10}
	p = append(p, "8.0.0\x00"...)
	p = append(p, 1, 0, 0, 0)                       // connection id
	p = append(p, "abcdefgh"...)                    // auth data, first part
	p = append(p, 0)                                // filler
	p = append(p, byte(flags), byte(flags>>8))      // capabilities, lower
	p = append(p, 33)                               // character set
	p = append(p, 2, 0)                             // status: autocommit
	p = append(p, byte(flags>>16), byte(flags>>24)) // capabilities, upper
	p = append(p, 21)                               // auth data length
	p = append(p, make([]byte, 10)...)              // reserved
	p = append(p, "ijklmnopqrst\x00"...)            // auth data, second part
	p = append(p, "mysql_native_password\x00"...)
	return append([]byte{byte(len(p)), byte(len(p) >> 8), byte(len(p) >> 16), 0}, p...)
}

// fakeServer accepts one connection on a loopback port the test owns and
// sends a greeting. Without cert it offers no TLS and reports everything the
// client sends after the greeting; with cert it offers TLS, reads the client's
// TLS request and serves cert.
func fakeServer(t *testing.T, cert *tls.Certificate) (int, <-chan []byte) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	got := make(chan []byte, 1)
	go func() {
		var read []byte
		defer func() { got <- read }()
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		if _, err := c.Write(greeting(cert != nil)); err != nil {
			return
		}
		if cert == nil {
			read, _ = io.ReadAll(c)
			return
		}
		hdr := make([]byte, 4)
		if _, err := io.ReadFull(c, hdr); err != nil {
			return
		}
		req := make([]byte, int(hdr[0])|int(hdr[1])<<8|int(hdr[2])<<16)
		if _, err := io.ReadFull(c, req); err != nil {
			return
		}
		_ = tls.Server(c, &tls.Config{Certificates: []tls.Certificate{*cert}}).Handshake()
	}()
	return l.Addr().(*net.TCPAddr).Port, got
}

func wait(t *testing.T, got <-chan []byte) []byte {
	t.Helper()
	select {
	case b := <-got:
		return b
	case <-time.After(10 * time.Second):
		t.Fatal("the fake server did not finish")
		return nil
	}
}

// A server that offers no TLS -- or whose offer was stripped from the greeting
// on the way -- gets no login: the connection ends before the client sends a
// byte, rather than going on in plaintext.
func TestAdminConnectionDoesNotFallBackToPlaintext(t *testing.T) {
	port, got := fakeServer(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := Ping(ctx, Conn{Host: "127.0.0.1", Port: port, User: "admin", Password: "made-up-admin-pw"})
	if !errors.Is(err, mysql.ErrNoTLS) {
		t.Errorf("Ping = %v, want mysql.ErrNoTLS", err)
	}
	if sent := wait(t, got); len(sent) != 0 {
		t.Errorf("the client sent %d bytes in plaintext to a server offering no TLS: %q", len(sent), sent)
	}
}

// Someone on the path who answers with a certificate of their own is refused:
// the certificate is verified, not merely accepted.
func TestAdminConnectionRefusesAnUnverifiedCertificate(t *testing.T) {
	cert, _, _ := testCert(t)
	port, got := fakeServer(t, &cert)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := Ping(ctx, Conn{Host: "127.0.0.1", Port: port, User: "admin", Password: "made-up-admin-pw"})
	if err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Errorf("Ping = %v, want a certificate verification error", err)
	}
	wait(t, got)
}
