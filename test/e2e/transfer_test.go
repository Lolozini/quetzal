//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"
	ctrlconfig "sigs.k8s.io/controller-runtime/pkg/client/config"

	"github.com/lolozini/quetzal/internal/backup"
	"github.com/lolozini/quetzal/internal/cluster"
	"github.com/lolozini/quetzal/internal/console"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/note"
	"github.com/lolozini/quetzal/internal/reconciler"
	"github.com/lolozini/quetzal/internal/transfer"
)

// TestE2ETransferBetweenClusters moves a server with its files to a second
// cluster, then starts to move it back and changes its mind. Everything else
// about transfers is tested on fake clusters, where no volume is ever read.
//
// The second cluster's kubeconfig is in QUETZAL_E2E_SECOND_KUBECONFIG (see
// CONTRIBUTING.md). Its pods have to reach the first one's nodes, where the
// backup target is, as those of two kind clusters on one machine do.
func TestE2ETransferBetweenClusters(t *testing.T) {
	path := os.Getenv("QUETZAL_E2E_SECOND_KUBECONFIG")
	if path == "" {
		t.Skip("QUETZAL_E2E_SECOND_KUBECONFIG is required: a transfer needs a second cluster")
	}
	kubeconfig, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("second kubeconfig: %v", err)
	}
	ctx, _, st, _ := setup(t)
	cfg, err := ctrlconfig.GetConfig()
	if err != nil {
		t.Fatalf("kube config: %v", err)
	}
	here, err := cluster.FromConfig(cfg)
	if err != nil {
		t.Fatalf("clients: %v", err)
	}
	local, err := st.EnsureLocalCluster()
	if err != nil {
		t.Fatalf("local cluster: %v", err)
	}
	remote := &models.Cluster{Slug: "e2e-second", Name: "second"}
	if err := st.CreateCluster(remote, string(kubeconfig)); err != nil {
		t.Fatalf("register the second cluster: %v", err)
	}
	reg := cluster.New(st, here)
	there, err := reg.For(remote.ID)
	if err != nil {
		t.Fatalf("clients of the second cluster: %v", err)
	}
	if uid(ctx, t, here.Clientset) == uid(ctx, t, there.Clientset) {
		t.Fatal("QUETZAL_E2E_SECOND_KUBECONFIG is the first cluster again")
	}

	deployMinIO(ctx, t, here.Clientset)
	if err := st.SaveBackupConfig(&models.BackupConfig{
		Endpoint: exposeMinIO(ctx, t, here.Clientset), Bucket: "quetzal", UseSSL: false, KeepLast: 3,
		RunnerImage: "restic/restic:0.20.0",
	}, "quetzaltest", "quetzaltest", "restic-test-pw"); err != nil {
		t.Fatalf("backup config: %v", err)
	}

	gen, err := st.GetTemplateBySlug("generic-process")
	if err != nil {
		t.Fatalf("template: %v", err)
	}
	srv := &models.Server{
		Slug: "e2e-transfer", DisplayName: "transfer", TemplateID: gen.ID, TemplateVersion: gen.Version,
		Image: defaultImage(gen), Namespace: reconciler.NamespaceFor("e2e-transfer"), ClusterID: local.ID,
		DesiredState: models.StateRunning, Env: map[string]string{"MESSAGE": "hi"},
		Storage: models.Storage{Type: models.StoragePVC, Size: "1Gi"},
	}
	if err := st.CreateServer(srv); err != nil {
		t.Fatalf("create server: %v", err)
	}

	// The controller's loops, in one: each server on the cluster it is on now.
	recs := map[uint]*reconciler.Reconciler{}
	for id, c := range map[uint]cluster.Clients{local.ID: here, remote.ID: there} {
		recs[id] = reconciler.New(c.Client, st)
		recs[id].ActivatorImage = os.Getenv("QUETZAL_E2E_IMAGE")
		t.Cleanup(func() { _ = recs[id].DeleteServer(context.Background(), srv) })
	}
	backups, transfers := backup.NewManager(st, reg), transfer.NewManager(st, reg)
	until := func(what string, done func(*models.Server) bool) {
		t.Helper()
		var last *models.Server
		err := wait.PollUntilContextTimeout(ctx, 2*time.Second, 6*time.Minute, true, func(ctx context.Context) (bool, error) {
			s, err := st.GetServer(srv.ID)
			if err != nil {
				return false, err
			}
			if err := recs[s.ClusterID].ReconcileServer(ctx, s.ID); err != nil {
				t.Logf("reconcile (retrying): %v", err)
			}
			backups.Process(ctx)
			transfers.Process(ctx)
			if last, err = st.GetServer(srv.ID); err != nil {
				return false, err
			}
			return done(last), nil
		})
		if err != nil {
			ops, _ := st.ListBackupsForServer(srv.ID)
			for _, b := range ops {
				t.Logf("operation %d: %s %s: %s", b.ID, b.Direction, b.Phase, b.Message)
			}
			t.Fatalf("%s: %v (cluster %d, phase %s, transfer %+v)", what, err, last.ClusterID, last.Status.Phase, last.Transfer)
		}
	}
	running := func(s *models.Server) bool { return s.Transfer == nil && s.Status.Phase == models.PhaseRunning }
	shell := func(c cluster.Clients, script string) string {
		t.Helper()
		pod, err := console.FindRunningPod(ctx, c.Clientset, srv.Namespace, srv.Slug)
		if err != nil {
			t.Fatalf("find the server's pod: %v", err)
		}
		return execInPod(ctx, t, c.Clientset, c.Config, srv.Namespace, pod, []string{"sh", "-c", script})
	}
	gone := func(c cluster.Clients) bool {
		_, err := c.Clientset.CoreV1().Namespaces().Get(ctx, srv.Namespace, metav1.GetOptions{})
		return apierrors.IsNotFound(err)
	}

	until("the server never ran on the first cluster", running)
	// Content, modes, a link and an empty directory: what a world is made of.
	const describe = "cd /data/world && cat level.dat && stat -c '%n %a %s' level.dat run.sh region && readlink latest"
	shell(here, "mkdir -p /data/world/region && cd /data/world && echo first-cluster > level.dat && "+
		"echo true > run.sh && chmod 750 run.sh && ln -s level.dat latest")
	want := shell(here, describe)

	if _, err := st.BeginServerTransfer(srv.ID, remote.ID, time.Now()); err != nil {
		t.Fatalf("start the transfer: %v", err)
	}
	until("the transfer never ended", running)
	moved, err := st.GetServer(srv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if moved.ClusterID != remote.ID {
		t.Fatalf("the server is on cluster %d, want the second one, %d", moved.ClusterID, remote.ID)
	}
	if got := shell(there, describe); got != want {
		t.Errorf("files on the second cluster:\n%s\nwant\n%s", got, want)
	}
	if !gone(here) {
		t.Error("the server's namespace is still on the first cluster")
	}

	// Back, with a change made since; cancelled once the server has already
	// changed clusters, which is the longest way to undo.
	shell(there, "echo second-cluster > /data/world/level.dat")
	if _, err := st.BeginServerTransfer(srv.ID, local.ID, time.Now()); err != nil {
		t.Fatalf("start the second transfer: %v", err)
	}
	until("the second transfer never reached the first cluster", func(s *models.Server) bool {
		return s.Transfer == nil || s.Transfer.Phase == models.TransferRestoring && !gone(here)
	})
	if _, err := st.CancelServerTransfer(srv.ID, note.Of(note.Text("cancelling"))); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	until("the cancelled transfer never ended", running)
	if moved, err = st.GetServer(srv.ID); err != nil {
		t.Fatal(err)
	}
	if moved.ClusterID != remote.ID {
		t.Fatalf("after the cancellation the server is on cluster %d, want %d", moved.ClusterID, remote.ID)
	}
	if got := shell(there, "cat /data/world/level.dat"); strings.TrimSpace(got) != "second-cluster" {
		t.Errorf("after the cancellation level.dat is %q, want the server's own files", got)
	}
	if !gone(here) {
		t.Error("the cancelled transfer left a namespace on the first cluster")
	}
}

// uid tells clusters apart, whatever address each is reached at.
func uid(ctx context.Context, t *testing.T, cs kubernetes.Interface) string {
	t.Helper()
	ns, err := cs.CoreV1().Namespaces().Get(ctx, "kube-system", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("kube-system: %v", err)
	}
	return string(ns.UID)
}

// exposeMinIO publishes the S3 fixture on its cluster's nodes, and returns an
// address that another cluster's pods reach as well as this one's.
func exposeMinIO(ctx context.Context, t *testing.T, cs kubernetes.Interface) string {
	t.Helper()
	svc, err := cs.CoreV1().Services("minio").Create(ctx, &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{GenerateName: "minio-node-", Namespace: "minio"},
		Spec: corev1.ServiceSpec{
			Type: corev1.ServiceTypeNodePort, Selector: map[string]string{"app": "minio"},
			Ports: []corev1.ServicePort{{Port: 9000, TargetPort: intstr.FromInt32(9000)}},
		},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("publish the backup target: %v", err)
	}
	t.Cleanup(func() {
		_ = cs.CoreV1().Services("minio").Delete(context.Background(), svc.Name, metav1.DeleteOptions{})
	})
	nodes, err := cs.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil || len(nodes.Items) == 0 {
		t.Fatalf("nodes: %d, %v", len(nodes.Items), err)
	}
	for _, a := range nodes.Items[0].Status.Addresses {
		if a.Type == corev1.NodeInternalIP {
			return net.JoinHostPort(a.Address, fmt.Sprint(svc.Spec.Ports[0].NodePort))
		}
	}
	t.Fatal("the first node has no internal address")
	return ""
}
