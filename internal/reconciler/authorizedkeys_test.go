package reconciler

import (
	"crypto/rand"
	"crypto/rsa"
	"fmt"
	"math/big"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
	corev1 "k8s.io/api/core/v1"

	"github.com/lolozini/quetzal/internal/models"
)

// authorized_keys never outgrows its ConfigMap, and an account with many keys
// does not take the others' place.
func TestAuthorizedKeysFitInTheirConfigMap(t *testing.T) {
	const owner, many, other = 1, 2, 3
	long := strings.Repeat("k", 1000)
	var lines []accountLine
	for i := range 2000 {
		lines = append(lines, accountLine{many, fmt.Sprintf("many%d %s", i, long)})
	}
	lines = append(lines, accountLine{many, strings.Repeat("x", 2<<20)})
	lines = append(lines, accountLine{other, "other0 " + long}, accountLine{owner, "owner0 " + long}, accountLine{owner, "owner1 " + long})
	kept, left := fitAuthorizedKeys(lines, owner, maxAuthorizedKeysBytes)
	text := strings.Join(kept, "\n")
	if len(text) > maxAuthorizedKeysBytes || len(kept)+left != len(lines) || len(kept) < 800 {
		t.Errorf("%d bytes, %d kept and %d left of %d", len(text), len(kept), left, len(lines))
	}
	for _, want := range []string{"owner0", "owner1", "other0", "many0", "many1"} {
		if !strings.Contains(text, want+" ") {
			t.Errorf("%s is left out", want)
		}
	}
	if !strings.HasPrefix(kept[0], "owner0") {
		t.Errorf("the owner's key is not first: %.10s", kept[0])
	}

	// Below the bound, all of them, in the order they came.
	few := []accountLine{{many, "a"}, {many, "b"}, {owner, "c"}}
	if kept, left := fitAuthorizedKeys(few, owner, maxAuthorizedKeysBytes); left != 0 || strings.Join(kept, "") != "abc" {
		t.Errorf("few keys: %q, %d left", kept, left)
	}
}

// Rows from before the bound: the ConfigMap written is one Kubernetes takes.
func TestManyStoredKeysDoNotStopSFTP(t *testing.T) {
	r, st, cl, srv, _ := runningServer(t)
	r.ActivatorImage = "quetzal:test"
	u := &models.User{Username: "keys"}
	if err := st.CreateUser(u); err != nil {
		t.Fatal(err)
	}
	rows := make([]models.SSHKey, 0, 1000)
	for i := range 1000 {
		n, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 8192))
		if err != nil {
			t.Fatal(err)
		}
		pub, err := ssh.NewPublicKey(&rsa.PublicKey{N: n.SetBit(n, 8191, 1).SetBit(n, 0, 1), E: 65537})
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, models.SSHKey{UserID: u.ID, Fingerprint: fmt.Sprint(i), PublicKey: string(ssh.MarshalAuthorizedKey(pub))})
	}
	if err := st.DB().CreateInBatches(rows, 100).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Model(&models.Server{}).Where("id = ?", srv.ID).Update("owner_id", u.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateServerSFTP(srv.ID, models.SFTPConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	reconcileOK(t, r, srv.ID)
	var cm corev1.ConfigMap
	if !get(t, cl, srv.Namespace, SFTPAuthKeysConfigMap, &cm) {
		t.Fatal("no authorized_keys")
	}
	if n := len(cm.Data[SFTPAuthKeysField]); n == 0 || n > maxAuthorizedKeysBytes {
		t.Errorf("authorized_keys is %d bytes", n)
	}
}
