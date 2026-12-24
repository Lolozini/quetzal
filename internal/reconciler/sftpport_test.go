package reconciler

import (
	"context"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"

	"github.com/lolozini/quetzal/internal/models"
)

// With no node port left for SFTP, the rest of the server follows its row.
func TestNoPortForSFTPDoesNotHoldTheServerBack(t *testing.T) {
	r, st, cl, srv, _ := runningServer(t)
	r.ActivatorImage = "quetzal:test"
	r.NodePortMin, r.NodePortMax = 30100, 30100
	if _, err := st.AllocateNodePort(srv.ID+1, "p1", 30100, 30100); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateServerSFTP(srv.ID, models.SFTPConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateServerResources(srv.ID, models.Resources{Memory: "2Gi"}); err != nil {
		t.Fatal(err)
	}
	if err := r.ReconcileServer(context.Background(), srv.ID); err == nil {
		t.Error("the missing port went unreported")
	}
	var dep appsv1.Deployment
	if !get(t, cl, srv.Namespace, workloadName, &dep) {
		t.Fatal("no game Deployment")
	}
	if m := dep.Spec.Template.Spec.Containers[0].Resources.Requests.Memory().String(); m != "2Gi" {
		t.Errorf("memory = %s, want the new setting", m)
	}
	if got, _ := st.GetServer(srv.ID); !strings.Contains(got.Status.Message, "no node port is left for this server's SFTP access") {
		t.Errorf("message = %q", got.Status.Message)
	}

	// Suspended, it asks for none, and nobody's key is let in.
	if err := st.SuspendServer(srv.ID); err != nil {
		t.Fatal(err)
	}
	reconcileOK(t, r, srv.ID)
	if n := gameReplicas(t, cl, srv); n != 0 {
		t.Errorf("replicas = %d, want 0", n)
	}
	var data appsv1.Deployment
	if !get(t, cl, srv.Namespace, DataDeployName, &data) || len(data.Spec.Template.Spec.Containers) != 1 {
		t.Errorf("the SFTP sidecar is still there: %d containers", len(data.Spec.Template.Spec.Containers))
	}
}

func TestASuspendedServerLetsNoKeyIn(t *testing.T) {
	r, st, cl, srv, _ := runningServer(t)
	r.ActivatorImage = "quetzal:test"
	u := &models.User{Username: "owner"}
	if err := st.CreateUser(u); err != nil {
		t.Fatal(err)
	}
	if err := st.AddSSHKey(&models.SSHKey{UserID: u.ID, Fingerprint: "f",
		PublicKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAABAgMEBQYHCAkKCwwNDg8QERITFBUWFxgZGhscHR4f"}); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Model(&models.Server{}).Where("id = ?", srv.ID).Update("owner_id", u.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateServerSFTP(srv.ID, models.SFTPConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	keys := func() string {
		reconcileOK(t, r, srv.ID)
		var cm corev1.ConfigMap
		if !get(t, cl, srv.Namespace, SFTPAuthKeysConfigMap, &cm) {
			t.Fatal("no authorized_keys")
		}
		return strings.TrimSpace(cm.Data[SFTPAuthKeysField])
	}
	if keys() == "" {
		t.Fatal("the owner's key is not let in to begin with")
	}
	if err := st.SuspendServer(srv.ID); err != nil {
		t.Fatal(err)
	}
	if got := keys(); got != "" {
		t.Errorf("suspended, it still lets in %q", got)
	}
}
