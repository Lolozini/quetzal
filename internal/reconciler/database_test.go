package reconciler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/lolozini/quetzal/internal/images"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/quantity"
)

func TestManagedDBServiceHost(t *testing.T) {
	h := &models.DatabaseHost{ID: 5, Kind: models.DBHostManaged}
	if ns := h.ManagedNamespace(); ns != "quetzal-db-5" {
		t.Errorf("namespace = %q", ns)
	}
	if host := ManagedDBServiceHost(h); host != "quetzal-db.quetzal-db-5.svc" {
		t.Errorf("service host = %q", host)
	}
	// A name of Quetzal's own shape is still the operator's to choose.
	h2 := &models.DatabaseHost{ID: 9, Namespace: "quetzal-db-analytics"}
	if host := ManagedDBServiceHost(h2); host != "quetzal-db.quetzal-db-analytics.svc" {
		t.Errorf("named namespace service host = %q", host)
	}
}

// Quetzal creates a managed host's namespace and deletes it when the host goes.
// Pointed at a namespace it did not create, it would put a workload in someone
// else's namespace and then collect it — and the namespace came from an API
// request, reachable by an admin scoped to database hosts alone. So a name it
// would not have chosen is ignored, and collection refuses it outright.
func TestManagedDBNamespaceCannotBeAimedElsewhere(t *testing.T) {
	for _, name := range []string{
		"kube-system", "default", "quetzal", "quetzal-srv-victim",
		"../kube-system", "Quetzal-DB-1", "", "quetzal-db",
	} {
		h := &models.DatabaseHost{ID: 7, Kind: models.DBHostManaged, Namespace: name}
		if got := h.ManagedNamespace(); got != "quetzal-db-7" {
			t.Errorf("namespace %q was honoured as %q, want the derived quetzal-db-7", name, got)
		}
		if models.IsManagedDBNamespace(name) {
			t.Errorf("collection would delete %q", name)
		}
	}
	for _, name := range []string{"quetzal-db-7", "quetzal-db-analytics", "quetzal-db-a1"} {
		if !models.IsManagedDBNamespace(name) {
			t.Errorf("%q should be collectable: Quetzal could have chosen it", name)
		}
	}
	// Every object of a host with a hijacked namespace lands in the derived one.
	objs, err := buildManagedDB(&models.DatabaseHost{
		ID: 7, Kind: models.DBHostManaged, Namespace: "kube-system",
	}, "pw", "inst")
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range objs {
		if ns := o.GetNamespace(); ns != "" && ns != "quetzal-db-7" {
			t.Errorf("%T placed in %q", o, ns)
		}
		if o.GetName() == "kube-system" {
			t.Errorf("%T would be applied over kube-system itself", o)
		}
	}
}

func TestBuildManagedDB(t *testing.T) {
	h := &models.DatabaseHost{ID: 3, Kind: models.DBHostManaged, Namespace: "quetzal-db-3", Image: "mariadb:11.4", StorageSize: "2Gi"}
	objs, err := buildManagedDB(h, "rootpw123", "inst-test")
	if err != nil {
		t.Fatal(err)
	}
	if len(objs) != 5 {
		t.Fatalf("got %d objects, want 5 (ns, secret, pvc, deploy, svc)", len(objs))
	}
	var sawSecret, sawDeploy, sawSvc bool
	for _, o := range objs {
		switch v := o.(type) {
		case *corev1.Secret:
			sawSecret = true
			if string(v.Data[dbRootField]) != "rootpw123" {
				t.Errorf("root secret = %q", v.Data[dbRootField])
			}
		case *appsv1.Deployment:
			sawDeploy = true
			c := v.Spec.Template.Spec.Containers[0]
			if c.Image != "mariadb:11.4" {
				t.Errorf("image = %q", c.Image)
			}
			if len(c.Ports) == 0 || c.Ports[0].ContainerPort != ManagedDBPort {
				t.Errorf("port = %+v", c.Ports)
			}
			if c.Env[0].ValueFrom == nil || c.Env[0].ValueFrom.SecretKeyRef == nil {
				t.Errorf("root password should come from a secretKeyRef, got %+v", c.Env)
			}
			if v.Spec.Template.Spec.AutomountServiceAccountToken == nil || *v.Spec.Template.Spec.AutomountServiceAccountToken {
				t.Error("managed DB pod should not automount a SA token")
			}
		case *corev1.Service:
			sawSvc = true
			if v.Spec.Type != corev1.ServiceTypeClusterIP {
				t.Errorf("service type = %q, want ClusterIP", v.Spec.Type)
			}
		}
	}
	if !sawSecret || !sawDeploy || !sawSvc {
		t.Errorf("missing objects: secret=%v deploy=%v svc=%v", sawSecret, sawDeploy, sawSvc)
	}
}

// A managed database's probes must not be a bare TCP connect: MariaDB logs a
// warning for every connection closed without authenticating, and two probes
// every ten seconds left its log holding nothing else. The image's own health
// check connects over the local socket as the mysql user the pod runs as, with
// no credentials to hand it, and without --su-mysql: switching user is root's
// alone, and the probe would fail.
func TestManagedDBProbesDoNotOpenUnauthenticatedConnections(t *testing.T) {
	h := &models.DatabaseHost{ID: 4, Kind: models.DBHostManaged, Namespace: "quetzal-db-4", Image: "mariadb:12.3", StorageSize: "1Gi"}
	objs, err := buildManagedDB(h, "pw", "inst")
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range objs {
		d, ok := o.(*appsv1.Deployment)
		if !ok {
			continue
		}
		c := d.Spec.Template.Spec.Containers[0]
		for name, p := range map[string]*corev1.Probe{"readiness": c.ReadinessProbe, "liveness": c.LivenessProbe} {
			if p == nil {
				t.Fatalf("%s probe is missing", name)
			}
			if p.TCPSocket != nil {
				t.Errorf("%s probe opens a bare TCP connection", name)
			}
			if p.Exec == nil || len(p.Exec.Command) == 0 || p.Exec.Command[0] != "healthcheck.sh" {
				t.Fatalf("%s probe = %+v, want the image's healthcheck.sh", name, p.Exec)
			}
			// --connect is what makes it mean anything.
			joined := strings.Join(p.Exec.Command, " ")
			for _, want := range []string{"--connect", "--innodb_initialized"} {
				if !strings.Contains(joined, want) {
					t.Errorf("%s probe %q is missing %s", name, joined, want)
				}
			}
			if strings.Contains(joined, "--su") {
				t.Errorf("%s probe %q switches user, which the pod's user may not", name, joined)
			}
		}
	}
}

func TestBuildManagedDBRejectsInvalidStorage(t *testing.T) {
	for _, size := range []string{"not-a-quantity", "0Gi", "-1Gi"} {
		objs, err := buildManagedDB(&models.DatabaseHost{ID: 9, StorageSize: size}, "pw", "inst")
		if err == nil || len(objs) != 0 {
			t.Errorf("invalid historical storage %q produced objects: %v", size, err)
		}
	}
}

// A managed database ran as root with every capability root has, the one
// database pod of Quetzal's that Pod Security "restricted" would have refused.
// It runs as the image's mysql user from the start now, which the official
// entrypoint supports, with nothing to escalate to.
func TestManagedDBRunsAsMySQLWithNothingToEscalateTo(t *testing.T) {
	h := &models.DatabaseHost{ID: 4, Kind: models.DBHostManaged, Namespace: "quetzal-db-4", Image: "mariadb:12.3", StorageSize: "1Gi"}
	objs, err := buildManagedDB(h, "pw", "inst")
	if err != nil {
		t.Fatal(err)
	}
	var d *appsv1.Deployment
	for _, o := range objs {
		if dep, ok := o.(*appsv1.Deployment); ok {
			d = dep
		}
	}
	if d == nil {
		t.Fatal("no Deployment")
	}
	pod := d.Spec.Template.Spec.SecurityContext
	if pod == nil || pod.RunAsUser == nil || *pod.RunAsUser != 999 || pod.RunAsNonRoot == nil || !*pod.RunAsNonRoot {
		t.Fatalf("pod security = %+v, want uid 999, non-root", pod)
	}
	if pod.FSGroup == nil || *pod.FSGroup != 999 {
		t.Errorf("fsGroup = %v, want 999: a volume handed to root would not be writable", pod.FSGroup)
	}
	if pod.SeccompProfile == nil || pod.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
		t.Errorf("seccomp = %+v, want RuntimeDefault", pod.SeccompProfile)
	}
	c := d.Spec.Template.Spec.Containers[0].SecurityContext
	if c == nil || c.AllowPrivilegeEscalation == nil || *c.AllowPrivilegeEscalation {
		t.Errorf("the container may escalate: %+v", c)
	}
	if c == nil || c.Capabilities == nil || len(c.Capabilities.Drop) != 1 || c.Capabilities.Drop[0] != "ALL" || len(c.Capabilities.Add) != 0 {
		t.Errorf("capabilities = %+v, want all dropped and none added", c)
	}
}

// A managed host whose volume size was stored before sizes were held to a range
// is still reconciled, as a server is: its size counts as the largest there is.
func TestAManagedHostStoredOutOfRangeIsStillBuilt(t *testing.T) {
	for _, size := range []string{"2Pi", "8Ei", "1e2000000000"} {
		h := &models.DatabaseHost{ID: 7, Name: "shared", Kind: models.DBHostManaged, Image: "mariadb:12.3", StorageSize: size, Namespace: "quetzal-db-7"}
		objs, err := buildManagedDB(h, "pw", "inst")
		if err != nil {
			t.Errorf("a host stored with %s is no longer built: %v", size, err)
			continue
		}
		found := false
		for _, o := range objs {
			if pvc, ok := o.(*corev1.PersistentVolumeClaim); ok {
				found = true
				if got, max := pvc.Spec.Resources.Requests[corev1.ResourceStorage], quantity.Max(); got.Cmp(max) != 0 {
					t.Errorf("volume for %s = %s, want %s", size, got.String(), max.String())
				}
			}
		}
		if !found {
			t.Errorf("no volume built for %s", size)
		}
	}
	// What is no amount at all is still refused.
	if _, err := buildManagedDB(&models.DatabaseHost{ID: 7, Kind: models.DBHostManaged, StorageSize: "big", Namespace: "quetzal-db-7"}, "pw", "inst"); err == nil {
		t.Error(`a host stored with "big" was built`)
	}
}

// managedDBDeployment is the Deployment of a managed host.
func managedDBDeployment(t *testing.T) *appsv1.Deployment {
	t.Helper()
	objs, err := buildManagedDB(&models.DatabaseHost{ID: 4, Kind: models.DBHostManaged}, "pw", "inst")
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range objs {
		if d, ok := o.(*appsv1.Deployment); ok {
			return d
		}
	}
	t.Fatal("no Deployment")
	return nil
}

// The servers sharing a managed host share its connections: none may take them
// all, whenever its account was made.
func TestManagedDBConnectionsAreShared(t *testing.T) {
	args := managedDBDeployment(t).Spec.Template.Spec.Containers[0].Args
	for _, want := range []string{"--skip-name-resolve", "--max-connections=600", "--max-user-connections=50"} {
		if !slices.Contains(args, want) {
			t.Errorf("args = %q, want %s", args, want)
		}
	}
}

// Queries of one tenant sort and join on the node's disk, which every pod of
// the node shares: a managed host has a bounded place for that, and a bounded
// share of the processor.
func TestManagedDBTemporaryFilesAreBounded(t *testing.T) {
	pod := managedDBDeployment(t).Spec.Template.Spec
	c := pod.Containers[0]
	if c.Resources.Limits.Cpu().IsZero() {
		t.Error("no CPU limit")
	}
	if c.Resources.Limits.StorageEphemeral().IsZero() {
		t.Error("no limit on the node's disk")
	}
	var tmp *corev1.EmptyDirVolumeSource
	for _, m := range c.VolumeMounts {
		for _, v := range pod.Volumes {
			if m.MountPath == "/tmp" && v.Name == m.Name {
				tmp = v.EmptyDir
			}
		}
	}
	if tmp == nil || tmp.SizeLimit == nil || tmp.SizeLimit.Cmp(*c.Resources.Limits.StorageEphemeral()) >= 0 {
		t.Fatalf("/tmp = %+v, want a volume smaller than the container's limit", tmp)
	}
	if !slices.Contains(c.Args, "--tmpdir=/tmp") || !slices.Contains(c.Args, "--loose-max-tmp-total-space-usage=1536M") {
		t.Errorf("args = %q, want temporary files held under the volume's size", c.Args)
	}
}

// A managed database runs behind its network policy or not at all.
func TestAManagedDBWaitsForItsNetworkPolicy(t *testing.T) {
	st := reconStore(t)
	h := &models.DatabaseHost{Name: "m", Kind: models.DBHostManaged, StorageSize: "1Gi"}
	if err := st.CreateDatabaseHost(h, "rootpw"); err != nil {
		t.Fatal(err)
	}
	refused := errors.New("refused")
	cl := fakeCluster(refuse(func(*networkingv1.NetworkPolicy) error { return refused }))
	r := newTestReconciler(cl, st)
	deployed := func() bool {
		t.Helper()
		if err := r.ReconcileDatabaseHosts(context.Background()); err != nil {
			t.Fatal(err)
		}
		return get(t, cl, h.ManagedNamespace(), ManagedDBServiceName, &appsv1.Deployment{})
	}
	r.ControlPlaneNamespace = "quetzal"
	if deployed() {
		t.Error("the database was started without its policy")
	}
	refused = nil
	if !deployed() {
		t.Error("the database was not started once its policy was there")
	}
	// Without a namespace to let in, nothing can be said of ingress; egress is
	// closed all the same.
	r.ControlPlaneNamespace = ""
	deployed()
	var np networkingv1.NetworkPolicy
	if !get(t, cl, h.ManagedNamespace(), "quetzal-db-ingress", &np) || !slices.Contains(np.Spec.PolicyTypes, networkingv1.PolicyTypeEgress) {
		t.Errorf("policy = %+v, want egress closed", np.Spec)
	}
}

// A managed host on the panel's image is made on a digest and keeps the one it
// was made on: a new release of the panel restarts no database.
func TestAManagedDBKeepsTheImageItWasMadeOn(t *testing.T) {
	if images.Tag(images.MariaDB) != DefaultMariaDBImage {
		t.Fatalf("internal/images/Dockerfile has %s, DefaultMariaDBImage is %s: a host's release line is changed in both", images.MariaDB, DefaultMariaDBImage)
	}
	st := reconStore(t)
	h := &models.DatabaseHost{Name: "m", Kind: models.DBHostManaged, Image: DefaultMariaDBImage, StorageSize: "1Gi"}
	if err := st.CreateDatabaseHost(h, "rootpw"); err != nil {
		t.Fatal(err)
	}
	cl := fakeCluster(interceptor.Funcs{})
	r := newTestReconciler(cl, st)
	r.ControlPlaneNamespace = "quetzal"
	var dep appsv1.Deployment
	reconciled := func() string {
		t.Helper()
		if err := r.ReconcileDatabaseHosts(context.Background()); err != nil {
			t.Fatal(err)
		}
		if !get(t, cl, h.ManagedNamespace(), ManagedDBServiceName, &dep) {
			t.Fatal("no deployment")
		}
		return dep.Spec.Template.Spec.Containers[0].Image
	}
	if got := reconciled(); got != images.MariaDB {
		t.Errorf("a new host runs %q, want %q", got, images.MariaDB)
	}
	older := DefaultMariaDBImage + "@sha256:" + strings.Repeat("0", 64)
	for _, has := range []string{DefaultMariaDBImage, older} { // before digests, and an earlier release's
		dep.Spec.Template.Spec.Containers[0].Image = has
		if err := cl.Update(context.Background(), &dep); err != nil {
			t.Fatal(err)
		}
		if got := reconciled(); got != has {
			t.Errorf("a host that ran %q was moved to %q", has, got)
		}
	}
	// Chosen by an administrator, then given back.
	if err := st.DB().Model(h).Update("image", "mariadb:11.4").Error; err != nil {
		t.Fatal(err)
	}
	if got := reconciled(); got != "mariadb:11.4" {
		t.Errorf("a host set to mariadb:11.4 runs %q", got)
	}
	if err := st.DB().Model(h).Update("image", DefaultMariaDBImage).Error; err != nil {
		t.Fatal(err)
	}
	if got := reconciled(); got != images.MariaDB {
		t.Errorf("a host put back on the panel's image runs %q", got)
	}
}

// A host whose Deployment cannot be read is left alone for this pass. Taken for
// one that has none yet, it would be given this release's digest, and the
// database everyone is on restarted for an answer the cluster did not give.
func TestAManagedDBThatCannotBeReadIsLeftAsItIs(t *testing.T) {
	st := reconStore(t)
	h := &models.DatabaseHost{Name: "m", Kind: models.DBHostManaged, Image: DefaultMariaDBImage, StorageSize: "1Gi"}
	if err := st.CreateDatabaseHost(h, "rootpw"); err != nil {
		t.Fatal(err)
	}
	unread := 0 // how many reads of a Deployment fail from now on
	cl := fakeCluster(interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
		if _, ok := obj.(*appsv1.Deployment); ok && unread > 0 {
			unread--
			return errors.New("the API server did not answer")
		}
		return c.Get(ctx, key, obj, opts...)
	}})
	r := newTestReconciler(cl, st)
	r.ControlPlaneNamespace = "quetzal"
	if err := r.ReconcileDatabaseHosts(context.Background()); err != nil {
		t.Fatal(err)
	}
	var dep appsv1.Deployment
	if !get(t, cl, h.ManagedNamespace(), ManagedDBServiceName, &dep) {
		t.Fatal("no deployment")
	}
	dep.Spec.Template.Spec.Containers[0].Image = DefaultMariaDBImage // made before the digests
	if err := cl.Update(context.Background(), &dep); err != nil {
		t.Fatal(err)
	}
	unread = 1
	if err := r.ReconcileDatabaseHosts(context.Background()); err != nil {
		t.Fatal(err)
	}
	if unread != 0 {
		t.Fatal("the pass did not read the Deployment: this test no longer says anything")
	}
	if !get(t, cl, h.ManagedNamespace(), ManagedDBServiceName, &dep) {
		t.Fatal("the deployment is gone")
	}
	if got := dep.Spec.Template.Spec.Containers[0].Image; got != DefaultMariaDBImage {
		t.Errorf("a host whose deployment could not be read was moved from %s to %s", DefaultMariaDBImage, got)
	}
}
