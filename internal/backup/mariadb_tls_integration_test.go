package backup

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/reconciler"
)

// The database scripts follow the host's TLS mode, against a MariaDB whose
// certificate a private CA signed and one that has no TLS.
func TestDatabaseScriptsFollowTheHostsTLSAgainstMariaDB(t *testing.T) {
	image := os.Getenv(EnvMariaDB)
	if image == "" {
		t.Skipf("set %s=1 (or a MariaDB image)", EnvMariaDB)
	}
	if image == "1" {
		image = reconciler.DefaultMariaDBImage
	}
	docker := func(args ...string) (string, error) {
		out, err := exec.Command("docker", args...).CombinedOutput()
		return string(out), err
	}
	name := fmt.Sprintf("quetzal-tls-%d", os.Getpid())
	if out, err := docker("network", "create", name); err != nil {
		t.Fatalf("docker network: %v\n%s", err, out)
	}
	t.Cleanup(func() { docker("network", "rm", name) })

	dir := t.TempDir()
	ca, otherCA := testCA(t), testCA(t)
	certPEM, keyPEM := ca.issue(t, name+"-tls")
	for file, content := range map[string]string{"cert.pem": certPEM, "key.pem": keyPEM} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	server := func(suffix string, options ...string) string {
		host := name + suffix
		args := append([]string{"run", "-d", "--name", host, "--network", name, "--network-alias", host + "-alias", "-v", dir + ":/tls:ro",
			"-e", "MARIADB_ROOT_PASSWORD=rootpw", "-e", "MARIADB_DATABASE=db", "-e", "MARIADB_USER=user", "-e", "MARIADB_PASSWORD=pw", image}, options...)
		if out, err := docker(args...); err != nil {
			t.Fatalf("docker run: %v\n%s", err, out)
		}
		t.Cleanup(func() { docker("rm", "-f", host) })
		return host
	}
	withTLS := server("-tls", "--ssl-cert=/tls/cert.pem", "--ssl-key=/tls/key.pem")
	without := server("-plain", "--skip-ssl")

	dump := func(host, mode, ca string) (string, error) {
		return docker("run", "--rm", "--network", name, "--tmpfs", dumpsPath, "--entrypoint", "/bin/bash",
			"-e", "DB_HOST="+host, "-e", "DB_PORT=3306", "-e", "DB_USER=user", "-e", "DB_NAME=db", "-e", "MYSQL_PWD=pw",
			"-e", "WIPE_QUERY="+wipeQuery, "-e", "DB_TLS="+mode, "-e", "DB_TLS_CA="+ca, reconciler.DefaultMariaDBImage, "-c", dumpScript)
	}
	for _, host := range []string{withTLS, without} {
		deadline := time.Now().Add(time.Minute)
		for {
			out, err := dump(host, models.DBTLSDisabled, "")
			if err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s did not come up:\n%s", host, out)
			}
			time.Sleep(time.Second)
		}
	}
	for _, c := range []struct {
		name, host, mode, ca string
		ok                   bool
	}{
		{"verified", withTLS, models.DBTLSVerify, ca.pem, true},
		{"another CA's", withTLS, models.DBTLSVerify, otherCA.pem, false},
		{"another name", withTLS + "-alias", models.DBTLSVerify, ca.pem, false},
		{"any certificate", withTLS, models.DBTLSSkipVerify, "", true},
		{"verified, without TLS", without, models.DBTLSVerify, "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, err := dump(c.host, c.mode, c.ca)
			if (err == nil) != c.ok {
				t.Errorf("dump: %v\n%s", err, out)
			}
			if !c.ok && !strings.Contains(databaseFailure(out), "could not be dumped") {
				t.Errorf("it does not say why: %q", databaseFailure(out))
			}
		})
	}
}

type authority struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  string
}

func testCA(t *testing.T) authority {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return authority{cert, key, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))}
}

func (a authority) issue(t *testing.T, name string) (cert, key string) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, a.cert, &k.PublicKey, a.key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}))
}
