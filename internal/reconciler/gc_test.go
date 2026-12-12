package reconciler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/lolozini/quetzal/internal/models"
)

func nsWithLabels(name string, labels map[string]string) *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels}}
}

func exists(ctx context.Context, t *testing.T, c client.Client, name string) bool {
	t.Helper()
	var got corev1.Namespace
	err := c.Get(ctx, types.NamespacedName{Name: name}, &got)
	if apierrors.IsNotFound(err) {
		return false
	}
	if err != nil {
		t.Fatalf("get %s: %v", name, err)
	}
	return got.DeletionTimestamp == nil
}

// "Orphan" means "no server row in *my* database", so a second control plane
// sharing the cluster sees the first one's namespaces as orphans. Collection
// must therefore skip anything another instance owns, while still reclaiming
// its own and adopting namespaces created before the ownership label existed.
func TestGCOrphanNamespacesRespectsOwnership(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	const mine, theirs = "inst-mine", "inst-theirs"

	live := nsWithLabels("quetzal-srv-live", map[string]string{
		managedByLabel: managedByValue, serverLabel: "live", InstanceLabel: mine,
	})
	ownOrphan := nsWithLabels("quetzal-srv-own", map[string]string{
		managedByLabel: managedByValue, serverLabel: "own", InstanceLabel: mine,
	})
	otherInstance := nsWithLabels("quetzal-srv-other", map[string]string{
		managedByLabel: managedByValue, serverLabel: "other", InstanceLabel: theirs,
	})
	legacy := nsWithLabels("quetzal-srv-legacy", map[string]string{
		managedByLabel: managedByValue, serverLabel: "legacy",
	})
	unmanaged := nsWithLabels("kube-system", nil)

	cl := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(live, ownOrphan, otherInstance, legacy, unmanaged).Build()
	r := &Reconciler{Client: cl, InstanceID: mine, OrphanGrace: -1}

	ctx := context.Background()
	if err := r.GCOrphanNamespaces(ctx, map[string]bool{"live": true}); err != nil {
		t.Fatalf("gc: %v", err)
	}
	if !exists(ctx, t, cl, live.Name) {
		t.Error("a live server's namespace was collected")
	}
	if exists(ctx, t, cl, ownOrphan.Name) {
		t.Error("this instance's own orphan was not collected")
	}
	if !exists(ctx, t, cl, otherInstance.Name) {
		t.Error("another control plane's namespace was collected — it would lose that server")
	}
	if exists(ctx, t, cl, legacy.Name) {
		t.Error("an unlabelled (pre-upgrade) orphan was not adopted and collected")
	}
	if !exists(ctx, t, cl, unmanaged.Name) {
		t.Error("a namespace Quetzal does not manage was collected")
	}
}

// Without an instance id nothing can be told apart, so collection must do
// nothing rather than risk deleting another instance's servers.
func TestGCOrphanNamespacesSkippedWithoutInstanceID(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	orphan := nsWithLabels("quetzal-srv-x", map[string]string{
		managedByLabel: managedByValue, serverLabel: "x",
	})
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(orphan).Build()
	r := &Reconciler{Client: cl}

	ctx := context.Background()
	if err := r.GCOrphanNamespaces(ctx, map[string]bool{}); err != nil {
		t.Fatalf("gc: %v", err)
	}
	if !exists(ctx, t, cl, orphan.Name) {
		t.Error("collected a namespace with no instance id to compare against")
	}
}

// Namespaces must carry the owning instance so collection can tell them apart,
// and an existing namespace created before the label is adopted in place.
func TestEnsureNamespaceStampsOwnership(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	legacy := nsWithLabels("quetzal-srv-old", map[string]string{
		managedByLabel: managedByValue, serverLabel: "old",
	})
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(legacy).Build()
	r := &Reconciler{Client: cl, InstanceID: "inst-1"}
	ctx := context.Background()

	// A brand-new namespace.
	if err := r.ensureNamespace(ctx, &models.Server{Slug: "new", Namespace: "quetzal-srv-new"}); err != nil {
		t.Fatalf("ensure new: %v", err)
	}
	// And one that predates the label.
	if err := r.ensureNamespace(ctx, &models.Server{Slug: "old", Namespace: "quetzal-srv-old"}); err != nil {
		t.Fatalf("ensure legacy: %v", err)
	}
	for _, name := range []string{"quetzal-srv-new", "quetzal-srv-old"} {
		var got corev1.Namespace
		if err := cl.Get(ctx, types.NamespacedName{Name: name}, &got); err != nil {
			t.Fatalf("get %s: %v", name, err)
		}
		if got.Labels[InstanceLabel] != "inst-1" {
			t.Errorf("%s instance label = %q, want inst-1", name, got.Labels[InstanceLabel])
		}
		if got.Labels[managedByLabel] != managedByValue {
			t.Errorf("%s lost its managed-by label", name)
		}
	}
}

// The managed-database GC carries the same ownership rule, and the stakes are
// higher: reclaiming another control plane's database namespace destroys that
// data, not just a recreatable game server.
func TestGCManagedDBNamespacesRespectsOwnership(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	const mine, theirs = "inst-mine", "inst-theirs"
	dbLabels := func(instance string) map[string]string {
		l := map[string]string{managedByLabel: managedByValue, dbComponentLabel: dbComponentValue}
		if instance != "" {
			l[InstanceLabel] = instance
		}
		return l
	}
	ownOrphan := nsWithLabels("quetzal-db-own", dbLabels(mine))
	otherInstance := nsWithLabels("quetzal-db-other", dbLabels(theirs))
	legacy := nsWithLabels("quetzal-db-legacy", dbLabels(""))

	cl := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(ownOrphan, otherInstance, legacy).Build()
	r := &Reconciler{Client: cl, InstanceID: mine}

	ctx := context.Background()
	if err := r.gcManagedDBNamespaces(ctx, map[string]bool{}); err != nil {
		t.Fatalf("gc: %v", err)
	}
	if exists(ctx, t, cl, ownOrphan.Name) {
		t.Error("this instance's own orphan database namespace was not collected")
	}
	if !exists(ctx, t, cl, otherInstance.Name) {
		t.Error("another control plane's database namespace was collected — that destroys its data")
	}
	if exists(ctx, t, cl, legacy.Name) {
		t.Error("an unlabelled (pre-upgrade) database orphan was not adopted and collected")
	}
}

// A role without update on namespaces must not freeze a server. ensureNamespace
// is the first step of the reconcile, so returning the error aborted everything
// after it — Deployment, Service, SFTP keys — while the panel still reported the
// server as Running. Adding any new label (the ownership stamp did exactly this)
// turns a create-only reconcile into an update on every pre-existing namespace,
// so the whole fleet freezes on upgrade.
func TestEnsureNamespaceToleratesForbiddenLabelUpdate(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	existing := nsWithLabels("quetzal-srv-old", map[string]string{
		managedByLabel: managedByValue, serverLabel: "old", PodSecurityLabel: "baseline",
	})
	forbid := func(_ context.Context, _ client.WithWatch, obj client.Object, _ ...client.UpdateOption) error {
		return apierrors.NewForbidden(
			schema.GroupResource{Resource: "namespaces"}, obj.GetName(),
			errors.New("cannot update resource \"namespaces\""))
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(existing).
		WithInterceptorFuncs(interceptor.Funcs{Update: forbid}).Build()
	r := &Reconciler{Client: cl, InstanceID: "inst-1"}
	ctx := context.Background()

	if err := r.ensureNamespace(ctx, &models.Server{Slug: "old", Namespace: "quetzal-srv-old"}); err != nil {
		t.Fatalf("a namespace that exists but cannot be relabelled must not fail the reconcile: %v", err)
	}
	// The label is simply not stamped; GC already treats an unstamped namespace
	// as legacy rather than as another instance's.
	var got corev1.Namespace
	if err := cl.Get(ctx, types.NamespacedName{Name: "quetzal-srv-old"}, &got); err != nil {
		t.Fatalf("get: %v", err)
	}
	if _, stamped := got.Labels[InstanceLabel]; stamped {
		t.Error("label was stamped despite the update being forbidden")
	}

	// A namespace that cannot be created at all is still a hard failure: nothing
	// downstream can exist without it.
	strict := fake.NewClientBuilder().WithScheme(scheme).
		WithInterceptorFuncs(interceptor.Funcs{
			Create: func(_ context.Context, _ client.WithWatch, obj client.Object, _ ...client.CreateOption) error {
				return apierrors.NewForbidden(
					schema.GroupResource{Resource: "namespaces"}, obj.GetName(),
					errors.New("cannot create resource \"namespaces\""))
			},
		}).Build()
	strictR := &Reconciler{Client: strict, InstanceID: "inst-1"}
	if err := strictR.ensureNamespace(ctx, &models.Server{Slug: "gone", Namespace: "quetzal-srv-gone"}); err == nil {
		t.Fatal("a namespace that cannot be created must fail the reconcile")
	}
}

// The one label a server's reconcile does not go on without is the Pod Security
// level: a namespace that has none, or holds it to an old release's checks, is
// where the control plane's token could run a privileged pod. When the
// controller may not set it, the server's objects stop there.
func TestEnsureNamespaceStopsWithoutPodSecurityItCannotSet(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	forbid := func(_ context.Context, _ client.WithWatch, obj client.Object, _ ...client.UpdateOption) error {
		return apierrors.NewForbidden(
			schema.GroupResource{Resource: "namespaces"}, obj.GetName(),
			errors.New("cannot update resource \"namespaces\""))
	}
	ctx := context.Background()
	for name, extra := range map[string]map[string]string{
		"no level":       {},
		"privileged":     {PodSecurityLabel: "privileged"},
		"pinned version": {PodSecurityLabel: "baseline", PodSecurityVersionLabel: "v1.30"},
	} {
		labels := map[string]string{managedByLabel: managedByValue, serverLabel: "old"}
		for k, v := range extra {
			labels[k] = v
		}
		cl := fake.NewClientBuilder().WithScheme(scheme).
			WithObjects(nsWithLabels("quetzal-srv-old", labels)).
			WithInterceptorFuncs(interceptor.Funcs{Update: forbid}).Build()
		r := &Reconciler{Client: cl, InstanceID: "inst-1"}
		err := r.ensureNamespace(ctx, &models.Server{Slug: "old", Namespace: "quetzal-srv-old"})
		if err == nil {
			t.Errorf("%s: the reconcile went on in a namespace it could not hold to Pod Security", name)
			continue
		}
		if !strings.Contains(err.Error(), "Pod Security") {
			t.Errorf("%s: the error does not say why: %v", name, err)
		}
	}
}

// Collection selects on labels Quetzal writes — but writing a label is not the
// same as having created the namespace, and where it writes them came from a
// database row. A row aimed at kube-system would have had its namespace
// labelled and then deleted, taking the cluster with it.
func TestGCRefusesNamespacesItDidNotName(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	// Both carry Quetzal's labels and belong to this instance; only one has a
	// name Quetzal would have given it.
	hijacked := nsWithLabels("kube-system", map[string]string{
		managedByLabel: managedByValue, serverLabel: "victim", InstanceLabel: "inst-1",
	})
	real := nsWithLabels("quetzal-srv-gone", map[string]string{
		managedByLabel: managedByValue, serverLabel: "gone", InstanceLabel: "inst-1",
	})
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(hijacked, real).Build()
	r := &Reconciler{Client: cl, InstanceID: "inst-1", OrphanGrace: -1}
	ctx := context.Background()

	if err := r.GCOrphanNamespaces(ctx, map[string]bool{}); err != nil {
		t.Fatalf("gc: %v", err)
	}
	if !exists(ctx, t, cl, "kube-system") {
		t.Fatal("collection deleted kube-system on the strength of a label")
	}
	if exists(ctx, t, cl, "quetzal-srv-gone") {
		t.Error("a genuine orphan was not collected")
	}
}

// gcFixture is a cluster with the given number of live servers and orphans, and
// a Reconciler with a Memo whose clock the test moves.
func gcFixture(t *testing.T, live, orphans int) (*Reconciler, client.Client, map[string]bool, *time.Time) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	const inst = "inst"
	valid := map[string]bool{}
	var objs []client.Object
	mk := func(slug string) {
		objs = append(objs, nsWithLabels(NamespaceFor(slug), map[string]string{
			managedByLabel: managedByValue, serverLabel: slug, InstanceLabel: inst,
		}))
	}
	for i := 0; i < live; i++ {
		slug := fmt.Sprintf("live%d", i)
		valid[slug] = true
		mk(slug)
	}
	for i := 0; i < orphans; i++ {
		mk(fmt.Sprintf("orphan%d", i))
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
	now := time.Date(2026, 11, 11, 22, 0, 0, 0, time.UTC)
	memo := NewMemo()
	memo.now = func() time.Time { return now }
	return &Reconciler{Client: cl, InstanceID: inst, Memo: memo}, cl, valid, &now
}

func nsExists(t *testing.T, cl client.Client, slug string) bool {
	t.Helper()
	return exists(context.Background(), t, cl, NamespaceFor(slug))
}

// A server row missing from the database for a moment must not take its
// namespace, and its volume, with it: the namespace is collected only after it
// has been seen without a row for the whole grace period.
func TestGCOrphanNamespacesWaitsOutTheGrace(t *testing.T) {
	r, cl, valid, now := gcFixture(t, 4, 1)
	ctx := context.Background()

	if err := r.GCOrphanNamespaces(ctx, valid); err != nil {
		t.Fatal(err)
	}
	if !nsExists(t, cl, "orphan0") {
		t.Fatal("an orphan was collected the first time it was seen")
	}
	*now = now.Add(DefaultOrphanGrace - time.Minute)
	if err := r.GCOrphanNamespaces(ctx, valid); err != nil {
		t.Fatal(err)
	}
	if !nsExists(t, cl, "orphan0") {
		t.Fatal("an orphan was collected before the grace had run")
	}
	*now = now.Add(2 * time.Minute)
	if err := r.GCOrphanNamespaces(ctx, valid); err != nil {
		t.Fatal(err)
	}
	if nsExists(t, cl, "orphan0") {
		t.Fatal("an orphan was not collected once the grace had run")
	}
	for i := 0; i < 4; i++ {
		if !nsExists(t, cl, fmt.Sprintf("live%d", i)) {
			t.Fatalf("live server %d lost its namespace", i)
		}
	}
}

// A row that comes back stops the clock, and a later absence starts it again.
func TestGCOrphanNamespacesGraceStartsOverWhenTheRowComesBack(t *testing.T) {
	r, cl, valid, now := gcFixture(t, 4, 1)
	ctx := context.Background()

	if err := r.GCOrphanNamespaces(ctx, valid); err != nil { // seen without a row
		t.Fatal(err)
	}
	*now = now.Add(DefaultOrphanGrace - time.Minute)
	back := map[string]bool{"orphan0": true}
	for k := range valid {
		back[k] = true
	}
	if err := r.GCOrphanNamespaces(ctx, back); err != nil { // the row is back
		t.Fatal(err)
	}
	*now = now.Add(2 * time.Minute)
	if err := r.GCOrphanNamespaces(ctx, valid); err != nil { // gone again, the clock starts over
		t.Fatal(err)
	}
	if !nsExists(t, cl, "orphan0") {
		t.Fatal("the grace was counted across a period in which the row existed")
	}
}

// Most of a cluster's namespaces losing their rows at once is a database that is
// empty, wrong or restored from an old backup, not a run of failed deletions.
func TestGCOrphanNamespacesRefusesAMassOrphaning(t *testing.T) {
	r, cl, valid, now := gcFixture(t, 1, 5)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if err := r.GCOrphanNamespaces(ctx, valid); err != nil {
			t.Fatal(err)
		}
		*now = now.Add(DefaultOrphanGrace + time.Minute)
	}
	for i := 0; i < 5; i++ {
		if !nsExists(t, cl, fmt.Sprintf("orphan%d", i)) {
			t.Fatalf("orphan%d was collected in a pass that orphaned 5 of 6 namespaces", i)
		}
	}
	// An empty database is the worst case of it.
	if err := r.GCOrphanNamespaces(ctx, map[string]bool{}); err != nil {
		t.Fatal(err)
	}
	if !nsExists(t, cl, "live0") {
		t.Fatal("an empty set of servers emptied the cluster")
	}
}

// Up to three at once are collected whatever their share: a small install that
// deletes its servers one after another must still be cleaned up.
func TestGCOrphanNamespacesCollectsAFewAtOnce(t *testing.T) {
	r, cl, valid, now := gcFixture(t, 1, 3)
	ctx := context.Background()
	if err := r.GCOrphanNamespaces(ctx, valid); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(DefaultOrphanGrace + time.Minute)
	if err := r.GCOrphanNamespaces(ctx, valid); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if nsExists(t, cl, fmt.Sprintf("orphan%d", i)) {
			t.Fatalf("orphan%d was not collected", i)
		}
	}
	if !nsExists(t, cl, "live0") {
		t.Fatal("the live server's namespace was collected")
	}
}

// Without a Memo the time cannot be counted, so a positive grace collects nothing.
func TestGCOrphanNamespacesWithoutMemoKeepsEverything(t *testing.T) {
	r, cl, valid, _ := gcFixture(t, 4, 1)
	r.Memo = nil
	if err := r.GCOrphanNamespaces(context.Background(), valid); err != nil {
		t.Fatal(err)
	}
	if !nsExists(t, cl, "orphan0") {
		t.Fatal("collected an orphan with no way to count the grace")
	}
}

// D08: a database restored from a backup knows nothing of the servers made
// since, and their namespaces looked orphaned; a few at a time they were
// collected an hour later, volumes with them. A namespace is collected only if
// this database deleted its server.
func TestGCOrphanNamespacesKeepsWhatTheDatabaseNeverDeleted(t *testing.T) {
	r, cl, valid, now := gcFixture(t, 4, 2)
	st := reconStore(t)
	r.Store = st
	deleted := &models.Server{Slug: "orphan0", Namespace: NamespaceFor("orphan0")}
	if err := st.CreateServer(deleted); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteServer(deleted.ID); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if err := r.GCOrphanNamespaces(ctx, valid); err != nil {
			t.Fatal(err)
		}
		*now = now.Add(DefaultOrphanGrace + time.Minute)
	}
	if nsExists(t, cl, "orphan0") {
		t.Error("the namespace of a server the database deleted was not collected")
	}
	if !nsExists(t, cl, "orphan1") {
		t.Error("the namespace of a server the database never knew was collected")
	}
}
