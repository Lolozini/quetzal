package transfer

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/note"
	"github.com/lolozini/quetzal/internal/reconciler"
	"github.com/lolozini/quetzal/internal/store"
)

const (
	// cleanupTimeout bounds one try, which the transfers wait for.
	cleanupTimeout = 20 * time.Second
	// tellAfter is how long an old copy stays before it is told: deleting one
	// that nothing holds back takes less.
	tellAfter = 10 * time.Minute
)

// cleanSources tries once to delete each copy that finished transfers left on
// the clusters their servers came from. One that cannot be, its cluster being
// away for an hour or for good, waits there, stopped, and is tried again on
// every pass.
func (m *Manager) cleanSources(ctx context.Context) {
	left, err := m.Store.ListSourceCleanups()
	if err != nil {
		log.Printf("transfer: list the copies left: %v", err)
		return
	}
	for i := range left {
		m.cleanSource(ctx, &left[i])
	}
}

func (m *Manager) cleanSource(ctx context.Context, c *models.SourceCleanup) {
	if m.Lock != nil {
		if m.Wait != nil {
			m.Wait()
		}
		defer m.Lock(c.ClusterID)()
		cur, err := m.Store.GetSourceCleanup(c.ID)
		if err != nil {
			return
		}
		c = cur
	}
	if m.Beat != nil {
		m.Beat()
	}
	ctx, cancel := context.WithTimeout(ctx, cleanupTimeout)
	defer cancel()
	waiting, err := m.deleteSource(ctx, c)
	if err != nil {
		log.Printf("transfer %s: the copy left on cluster %d (retrying next tick): %v", c.Slug, c.ClusterID, err)
		return
	}
	if waiting == "" {
		if err := m.Store.FinishSourceCleanup(c.ID); err != nil {
			log.Printf("transfer %s: forget the copy deleted on cluster %d: %v", c.Slug, c.ClusterID, err)
			return
		}
		if c.Announced {
			m.tell(c, note.Newf("transfer_copy_deleted", note.Params{"cluster": c.ClusterID},
				"the old copy on cluster %d is gone", c.ClusterID))
		}
		return
	}
	tell := !c.Announced && m.Now().Sub(c.CreatedAt) >= tellAfter
	if waiting == c.Waiting && !tell {
		return
	}
	log.Printf("transfer %s: the copy left on cluster %d is kept for now: %s", c.Slug, c.ClusterID, waiting)
	if err := m.Store.NoteSourceCleanup(c.ID, waiting, c.Announced || tell); err != nil {
		log.Printf("transfer %s: note the copy left on cluster %d: %v", c.Slug, c.ClusterID, err)
		return
	}
	if tell {
		m.tell(c, note.Newf("transfer_copy_left", note.Params{"cluster": c.ClusterID},
			"the old copy on cluster %d could not be deleted yet; it is stopped, and the controller goes on trying", c.ClusterID))
	}
}

// deleteSource deletes the old copy, once nothing says that it may be the only
// one, or another. It returns what it waits for, "" when there is nothing left
// to do; an error is the panel's own database failing to answer.
func (m *Manager) deleteSource(ctx context.Context, c *models.SourceCleanup) (waiting string, err error) {
	if _, err := m.Store.GetCluster(c.ClusterID); errors.Is(err, store.ErrNotFound) {
		return "", nil // an administrator gave it up with its cluster
	} else if err != nil {
		return "", err
	}
	var inUse types.UID
	srv, err := m.Store.GetServerBySlug(c.Slug)
	switch {
	case errors.Is(err, store.ErrNotFound):
		// The server was deleted since, and its old copy goes the same way; the
		// deletion left a trace. Without one, the database lost the server.
		deleted, err := m.Store.ServerTombstones()
		if err != nil {
			return "", err
		}
		if !deleted[c.Namespace] {
			return "the database has neither the server nor a trace of its deletion", nil
		}
	case err != nil:
		return "", err
	case srv.Transfer != nil:
		return "another transfer of the server is under way", nil
	case srv.ClusterID == c.ClusterID:
		// Moved back by an earlier version, which does not know of copies left:
		// the namespace there is the server's.
		return "", nil
	default:
		cs, err := m.ClientsFor(srv.ClusterID)
		if err != nil {
			return "the server's cluster does not answer", nil
		}
		ready, err := destinationReady(ctx, cs.Clientset, srv)
		if err != nil {
			return "the server's cluster does not answer", nil
		}
		if !ready {
			return "the server has no volume on its cluster", nil
		}
		// One cluster may be registered twice: the namespace on the one is then
		// the server's on the other.
		used, err := cs.Clientset.CoreV1().Namespaces().Get(ctx, srv.Namespace, metav1.GetOptions{})
		if err != nil && !apierrors.IsNotFound(err) {
			return "the server's cluster does not answer", nil
		}
		if err == nil {
			inUse = used.UID
		}
	}

	instance, err := m.Store.InstanceID()
	if err != nil {
		return "", err
	}
	cs, err := m.ClientsFor(c.ClusterID)
	if err != nil {
		return "that cluster does not answer", nil
	}
	namespaces := cs.Clientset.CoreV1().Namespaces()
	ns, err := namespaces.Get(ctx, c.Namespace, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return "", nil
	}
	if err != nil {
		return "that cluster does not answer", nil
	}
	if inUse != "" && ns.UID == inUse {
		log.Printf("transfer %s: clusters %d and %d are the same one; the server runs in namespace %q, which is kept", c.Slug, c.ClusterID, srv.ClusterID, c.Namespace)
		return "", nil
	}
	if !isSource(ns, c) {
		log.Printf("transfer %s: namespace %q on cluster %d was made after the transfer; it is not the copy left there and is kept", c.Slug, c.Namespace, c.ClusterID)
		return "", nil
	}
	if owner := ns.Labels[reconciler.InstanceLabel]; owner != "" && owner != instance {
		return fmt.Sprintf("its namespace belongs to another instance %q", owner), nil
	}
	if ns.DeletionTimestamp == nil {
		err := namespaces.Delete(ctx, c.Namespace, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &ns.UID}})
		if err != nil && !apierrors.IsNotFound(err) {
			return "that cluster refuses to delete its namespace: " + string(apierrors.ReasonForError(err)), nil
		}
	}
	if _, err := namespaces.Get(ctx, c.Namespace, metav1.GetOptions{}); apierrors.IsNotFound(err) {
		return "", nil
	}
	return "its namespace is being deleted", nil
}

// isSource reports whether a namespace is the one the snapshot was taken in.
func isSource(ns *corev1.Namespace, c *models.SourceCleanup) bool {
	if c.NamespaceUID != "" {
		return string(ns.UID) == c.NamespaceUID
	}
	return !ns.CreationTimestamp.Time.After(c.StartedAt)
}

// tell says something of an old copy in its server's activity, or in the
// panel's once the server is gone.
func (m *Manager) tell(c *models.SourceCleanup, said note.Note) {
	srv, err := m.Store.GetServerBySlug(c.Slug)
	if err != nil {
		srv = &models.Server{Slug: c.Slug}
	}
	m.emit(srv, said)
}
