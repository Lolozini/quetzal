package transfer

import (
	"context"
	"errors"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/lolozini/quetzal/internal/cluster"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/reconciler"
	"github.com/lolozini/quetzal/internal/store"
)

// away is a harness whose server was moved while its source cluster stopped
// answering, right after the restore. The returned switch brings it back.
func away(t *testing.T) (h *harness, back func()) {
	t.Helper()
	src := namespace()
	src.UID = "first"
	h = newHarness(t, []runtime.Object{src, pvc()}, []runtime.Object{namespace(), pvc()})
	down := false
	clients := h.m.ClientsFor
	h.m.ClientsFor = func(id uint) (cluster.Clients, error) {
		if down && id == srcCluster {
			return cluster.Clients{}, errors.New("no route to host")
		}
		return clients(id)
	}
	h.startTransfer(t, models.StateRunning)
	h.process()
	succeed(t, h, h.reload(t).Transfer.BackupID)
	h.process()
	h.process()
	down = true
	succeed(t, h, h.reload(t).Transfer.RestoreID)
	h.process()
	return h, func() { down = false }
}

func succeed(t *testing.T, h *harness, id uint) {
	t.Helper()
	b, err := h.st.GetBackup(id)
	if err != nil {
		t.Fatal(err)
	}
	b.Phase = models.BackupSucceeded
	if err := h.st.UpdateBackup(b); err != nil {
		t.Fatal(err)
	}
}

func (h *harness) left(t *testing.T) int {
	t.Helper()
	left, err := h.st.ListSourceCleanups()
	if err != nil {
		t.Fatal(err)
	}
	return len(left)
}

// oldCopy reports whether the source still has the server's namespace.
func (h *harness) oldCopy() bool {
	_, err := h.src.CoreV1().Namespaces().Get(context.Background(), ns, metav1.GetOptions{})
	return err == nil
}

func (h *harness) told(t *testing.T, code string) int {
	t.Helper()
	var events []models.Event
	if err := h.st.DB().Find(&events).Error; err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range events {
		for _, said := range e.Notes {
			if said.Code == code {
				n++
			}
		}
	}
	return n
}

// A cluster that is gone for good keeps neither the server nor the panel.
func TestAServerRunsWithoutItsOldCluster(t *testing.T) {
	h, _ := away(t)
	s := h.reload(t)
	if s.Transfer != nil || s.ClusterID != dstCluster || s.DesiredState != models.StateRunning {
		t.Fatalf("server = %s on cluster %d, transfer %+v; want it running on its new cluster", s.DesiredState, s.ClusterID, s.Transfer)
	}
	start := time.Now()
	for i := range 40 {
		h.m.Now = func() time.Time { return start.Add(time.Duration(i) * time.Hour) }
		h.process()
	}
	if h.left(t) != 1 || h.told(t, "transfer_copy_left") != 1 {
		t.Errorf("%d copies left, told %d times; want the copy kept in mind and told once", h.left(t), h.told(t, "transfer_copy_left"))
	}
	if err := h.st.DeleteCluster(srcCluster); err != nil {
		t.Fatal(err)
	}
	if h.left(t) != 0 {
		t.Error("a cluster removed from the panel still has a copy to delete")
	}
}

// The panel that finds the cluster again, days later and after a restart,
// deletes the old copy.
func TestTheOldCopyGoesWhenItsClusterComesBack(t *testing.T) {
	h, back := away(t)
	h.m = &Manager{Store: h.st, ClientsFor: h.m.ClientsFor, Now: func() time.Time { return time.Now().Add(72 * time.Hour) }}
	h.process()
	if !h.oldCopy() || h.left(t) != 1 {
		t.Fatal("the copy was forgotten while its cluster was away")
	}
	back()
	h.process()
	if h.oldCopy() || h.left(t) != 0 {
		t.Errorf("old copy there = %v, %d left; want it deleted", h.oldCopy(), h.left(t))
	}
	if h.told(t, "transfer_copy_deleted") != 1 {
		t.Error("the end of a wait that was told is not")
	}
}

// The old copy goes only while the new one is there to be seen.
func TestTheOldCopyStaysWithoutTheNewOne(t *testing.T) {
	h, back := away(t)
	back()
	if err := h.dst.CoreV1().PersistentVolumeClaims(ns).Delete(context.Background(), reconciler.DataVolume, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	h.process()
	if !h.oldCopy() || h.left(t) != 1 {
		t.Fatal("the old copy was deleted while the new one was not there")
	}
	if _, err := h.dst.CoreV1().PersistentVolumeClaims(ns).Create(context.Background(), pvc(), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	h.process()
	if h.oldCopy() {
		t.Error("the old copy is still there next to the new one")
	}
}

// A server does not go back to a cluster that still has its old copy.
func TestAServerGoesBackOnceItsOldCopyIsGone(t *testing.T) {
	h, back := away(t)
	if _, err := h.st.BeginServerTransfer(h.srv.ID, srcCluster, time.Now()); !errors.Is(err, store.ErrSourceCopyLeft) {
		t.Fatalf("transfer back = %v, want it refused", err)
	}
	if s := h.reload(t); s.Transfer != nil || s.DesiredState != models.StateRunning {
		t.Fatalf("the refusal stopped the server: %+v", s)
	}
	// It goes elsewhere: the old copy waits for that move to end.
	if err := h.st.DB().Create(&models.Cluster{ID: 3, Slug: "third", Name: "third"}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.BeginServerTransfer(h.srv.ID, 3, time.Now()); err != nil {
		t.Fatal(err)
	}
	back()
	h.m.cleanSources(context.Background())
	if !h.oldCopy() {
		t.Fatal("the old copy was deleted while the server's data was being moved")
	}
	if err := h.st.DB().Model(&models.Server{}).Where("id = ?", h.srv.ID).Update("transfer", nil).Error; err != nil {
		t.Fatal(err)
	}
	h.process()
	if _, err := h.st.BeginServerTransfer(h.srv.ID, srcCluster, time.Now()); err != nil {
		t.Errorf("transfer back once the old copy is gone = %v", err)
	}
}

// A namespace made since, such as that of a server that went back, is not the
// copy a restored database remembers.
func TestOnlyTheNamespaceThatWasCopiedIsDeleted(t *testing.T) {
	for name, uid := range map[string]string{"recorded": "first", "unrecorded": ""} {
		t.Run(name, func(t *testing.T) {
			h, back := away(t)
			if err := h.st.DB().Model(&models.SourceCleanup{}).Where("1 = 1").Update("namespace_uid", uid).Error; err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			if err := h.src.CoreV1().Namespaces().Delete(ctx, ns, metav1.DeleteOptions{}); err != nil {
				t.Fatal(err)
			}
			later := namespace()
			later.UID, later.CreationTimestamp = "second", metav1.NewTime(time.Now().Add(time.Hour))
			if _, err := h.src.CoreV1().Namespaces().Create(ctx, later, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			back()
			h.process()
			if !h.oldCopy() || h.left(t) != 0 {
				t.Errorf("namespace there = %v, %d left; want it kept and nothing left to do", h.oldCopy(), h.left(t))
			}
		})
	}
}

// A server deleted meanwhile takes its old copy with it. One that the database
// merely does not know does not.
func TestTheOldCopyOfADeletedServer(t *testing.T) {
	h, back := away(t)
	if err := h.st.DB().Delete(&models.Server{}, h.srv.ID).Error; err != nil {
		t.Fatal(err)
	}
	back()
	h.process()
	if !h.oldCopy() {
		t.Fatal("the copy of a server the database lost was deleted")
	}

	h, back = away(t)
	if err := h.st.DeleteServer(h.srv.ID); err != nil {
		t.Fatal(err)
	}
	h.process()
	if h.left(t) != 1 {
		t.Fatal("the copy was forgotten with its server")
	}
	back()
	h.process()
	if h.oldCopy() || h.left(t) != 0 {
		t.Error("the copy of a deleted server is still there")
	}
}

// A panel stopped between the commit and the release goes on from there.
func TestACommittedTransferIsReleasedAfterARestart(t *testing.T) {
	h := newHarness(t, []runtime.Object{namespace()}, []runtime.Object{namespace(), pvc()})
	h.startTransfer(t, models.StateRunning)
	h.process()
	succeed(t, h, h.reload(t).Transfer.BackupID)
	h.process()
	h.process()
	succeed(t, h, h.reload(t).Transfer.RestoreID)
	if err := h.st.CommitServerTransfer(h.srv.ID); err != nil {
		t.Fatal(err)
	}
	h.process()
	if s := h.reload(t); s.Transfer != nil || s.DesiredState != models.StateRunning || h.oldCopy() {
		t.Errorf("after the restart: %s, transfer %+v, old copy there = %v", s.DesiredState, s.Transfer, h.oldCopy())
	}
}

// The copy left behind must not start again when its cluster comes back: the
// snapshot waits until the source asks for no pod, not only until none is there.
func TestATransferWaitsForTheSourceToAskForNoPod(t *testing.T) {
	one := int32(1)
	d := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: reconciler.WorkloadName, Namespace: ns}, Spec: appsv1.DeploymentSpec{Replicas: &one}}
	h := newHarness(t, []runtime.Object{namespace(), d}, nil)
	h.startTransfer(t, models.StateRunning)
	h.process()
	if h.reload(t).Transfer.BackupID != 0 {
		t.Fatal("the snapshot was taken while the source still asks for a pod")
	}
	none := int32(0)
	d.Spec.Replicas = &none
	if _, err := h.src.AppsV1().Deployments(ns).Update(context.Background(), d, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	h.process()
	if h.reload(t).Transfer.BackupID == 0 {
		t.Error("the snapshot still waits for a source at rest")
	}
}

// A cluster registered twice: what the first entry has is the server that runs
// under the second, not a copy of it.
func TestAnOldCopyThatIsTheServerIsKept(t *testing.T) {
	h, back := away(t)
	if err := h.st.DB().Create(&models.Cluster{ID: 3, Slug: "again", Name: "again"}).Error; err != nil {
		t.Fatal(err)
	}
	clients := h.m.ClientsFor
	h.m.ClientsFor = func(id uint) (cluster.Clients, error) {
		if id == 3 {
			return cluster.Clients{Clientset: h.src}, nil
		}
		return clients(id)
	}
	if err := h.st.DB().Model(&models.Server{}).Where("id = ?", h.srv.ID).Update("cluster_id", 3).Error; err != nil {
		t.Fatal(err)
	}
	back()
	h.process()
	if !h.oldCopy() || h.left(t) != 0 {
		t.Errorf("namespace there = %v, %d left; want the server's kept and nothing left to do", h.oldCopy(), h.left(t))
	}
}

// A transfer between two entries of one cluster ends before it touches the
// server's namespace.
func TestATransferToTheSameClusterIsCancelled(t *testing.T) {
	src := namespace()
	src.UID = "first"
	h := newHarness(t, []runtime.Object{src, pvc()}, nil)
	h.m.ClientsFor = func(uint) (cluster.Clients, error) { return cluster.Clients{Clientset: h.src}, nil }
	h.startTransfer(t, models.StateRunning)
	h.process()
	succeed(t, h, h.reload(t).Transfer.BackupID)
	for range 3 {
		h.process()
	}
	s := h.reload(t)
	if s.Transfer != nil || s.ClusterID != srcCluster || s.DesiredState != models.StateRunning || !h.oldCopy() || h.left(t) != 0 {
		t.Errorf("server %s on cluster %d, transfer %+v, namespace there = %v, %d left; want it back as it was", s.DesiredState, s.ClusterID, s.Transfer, h.oldCopy(), h.left(t))
	}
	if h.told(t, "transfer_cancelled") != 1 {
		t.Error("the transfer that was cancelled is not told")
	}
}

// A server that an earlier version moved back has no copy to delete there.
func TestAServerBackOnItsOldClusterHasNoCopyThere(t *testing.T) {
	h, back := away(t)
	if err := h.st.DB().Model(&models.Server{}).Where("id = ?", h.srv.ID).Update("cluster_id", srcCluster).Error; err != nil {
		t.Fatal(err)
	}
	back()
	h.process()
	if !h.oldCopy() || h.left(t) != 0 {
		t.Errorf("namespace there = %v, %d left; want the server's kept and nothing left to do", h.oldCopy(), h.left(t))
	}
}
