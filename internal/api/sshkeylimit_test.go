package api_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"math/big"
	"net/http"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/store"
)

func TestSSHKeysAreHeldToANumberAndASize(t *testing.T) {
	ts, admin, st := newTestServerStore(t)
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"}).Body.Close()
	send := func(k ssh.PublicKey) (int, string) {
		t.Helper()
		r := post(t, admin, ts.URL+"/api/me/sshkeys", map[string]string{"name": "k", "publicKey": string(ssh.MarshalAuthorizedKey(k))})
		defer r.Body.Close()
		var got struct{ Code string }
		_ = json.NewDecoder(r.Body).Decode(&got)
		return r.StatusCode, got.Code
	}
	add := func(pub any) (int, string) {
		t.Helper()
		k, err := ssh.NewPublicKey(pub)
		if err != nil {
			t.Fatal(err)
		}
		return send(k)
	}
	n, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 8192))
	if err != nil {
		t.Fatal(err)
	}
	large := &rsa.PublicKey{N: n.SetBit(n, 8191, 1).SetBit(n, 0, 1), E: 65537}
	small := func() ed25519.PublicKey {
		pub, _, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		return pub
	}
	if code, why := add(large); code != http.StatusCreated {
		t.Errorf("an 8192-bit RSA key = %d %s", code, why)
	}
	// A certificate is a public key too, and as long as what it carries.
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	cert := &ssh.Certificate{Key: key, CertType: ssh.UserCert, KeyId: strings.Repeat("x", 5000), ValidPrincipals: []string{"x"}, ValidBefore: ssh.CertTimeInfinity}
	if err := cert.SignCert(rand.Reader, signer); err != nil {
		t.Fatal(err)
	}
	if code, why := send(cert); code != http.StatusBadRequest || why != "ssh_key_too_large" {
		t.Errorf("a 5000-byte key = %d %s, want 400 ssh_key_too_large", code, why)
	}
	for i := 1; i < store.MaxSSHKeysPerUser-1; i++ {
		if err := st.AddSSHKey(&models.SSHKey{UserID: 1, Fingerprint: itoa(uint(i)), PublicKey: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	if code, why := add(small()); code != http.StatusCreated {
		t.Errorf("key %d = %d %s, want taken", store.MaxSSHKeysPerUser, code, why)
	}
	if code, why := add(small()); code != http.StatusConflict || why != "ssh_key_limit" {
		t.Errorf("key %d = %d %s, want 409 ssh_key_limit", store.MaxSSHKeysPerUser+1, code, why)
	}
}
