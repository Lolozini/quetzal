package api_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/http"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/models"
)

// selfSignedCAPEM is a throwaway CA certificate, PEM-encoded.
func selfSignedCAPEM(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

// The stored admin password was entered for a connection that checks the
// server's certificate. Checking it less, or against a CA the editor picks,
// would let whoever can intercept the connection read that password on the
// next check, so it must be given again, as for a new address.
func TestWeakeningAnExternalDatabaseHostsTLSNeedsItsPasswordAgain(t *testing.T) {
	ts, admin, st, apiSrv, _ := newTestServerFull(t)
	// No connection leaves the test.
	apiSrv.CheckDatabaseHost = func(context.Context, *models.DatabaseHost) {}
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"}).Body.Close()

	h := &models.DatabaseHost{Name: "ext", Kind: models.DBHostExternal, Host: "192.0.2.10", Port: 3306, AdminUser: "root"}
	if err := st.CreateDatabaseHost(h, "made-up-stored-pw"); err != nil {
		t.Fatal(err)
	}
	url := ts.URL + "/api/database-hosts/" + itoa(h.ID)

	for _, body := range []map[string]any{
		{"tlsMode": models.DBTLSSkipVerify},
		{"tlsMode": models.DBTLSDisabled},
		{"tlsCA": selfSignedCAPEM(t)},
	} {
		r := doPatch(t, admin, url, body)
		r.Body.Close()
		if r.StatusCode != http.StatusBadRequest {
			t.Errorf("PATCH %v without adminPassword = %d, want 400", body, r.StatusCode)
		}
	}
	stored, err := st.GetDatabaseHost(h.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.TLSMode != "" || stored.TLSCA != "" {
		t.Fatalf("refused update persisted tlsMode %q, tlsCA set %v", stored.TLSMode, stored.TLSCA != "")
	}

	// Saying the same thing again, or asking for more, needs no password.
	for _, body := range []map[string]any{
		{"name": "renamed", "tlsMode": models.DBTLSVerify},
		{"tlsCA": ""},
	} {
		r := doPatch(t, admin, url, body)
		r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Errorf("PATCH %v = %d, want 200", body, r.StatusCode)
		}
	}

	// A weaker mode that comes with the password is the administrator's choice.
	r := doPatch(t, admin, url, map[string]any{"tlsMode": models.DBTLSDisabled, "adminPassword": "made-up-new-pw"})
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("PATCH disabling TLS with the password = %d, want 200", r.StatusCode)
	}
	// And going back up from there needs no password.
	r = doPatch(t, admin, url, map[string]any{"tlsMode": models.DBTLSSkipVerify})
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("PATCH from disabled to skip-verify = %d, want 200", r.StatusCode)
	}
	stored, err = st.GetDatabaseHost(h.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.TLSMode != models.DBTLSSkipVerify {
		t.Errorf("tlsMode = %q, want %q", stored.TLSMode, models.DBTLSSkipVerify)
	}
}
