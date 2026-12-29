package reconciler

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/lolozini/quetzal/internal/images"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/quantity"
)

const (
	// DefaultMariaDBImage backs a managed database host when none is specified,
	// and holds the client tools that dump and load an external host's
	// databases. 12.3 is MariaDB's current LTS, maintained until June 2029. It
	// names the release line, not "lts": that tag moves to the next LTS when
	// one comes out, and a host would then change major version on its next
	// restart, with nobody having asked. A host left on it runs the digest
	// images.MariaDB had when its Deployment was made (managedDBImage).
	DefaultMariaDBImage = "mariadb:12.3"
	// ManagedDBServiceName is the in-cluster Service (and Deployment) name of a
	// managed database host within its namespace.
	ManagedDBServiceName = "quetzal-db"
	// ManagedDBPort is the MariaDB port.
	ManagedDBPort int32 = 3306
	// dbComponentLabel marks managed-database objects (for GC).
	dbComponentLabel = "app.kubernetes.io/component"
	dbComponentValue = "database"
	// dbHostLabel carries the DatabaseHost ID on managed-database objects.
	dbHostLabel    = "quetzal.dev/db-host"
	dbRootSecret   = "quetzal-db-root"
	dbRootField    = "root-password"
	dbDataVolume   = "data"
	dbDataPath     = "/var/lib/mysql"
	dbRootPassword = "MARIADB_ROOT_PASSWORD"
	dbTmpVolume    = "tmp"
	dbTmpPath      = "/tmp"

	// Sorts and temporary tables go to a volume of their own, on the node's
	// disk. MariaDB refuses a query past its own limits, under the size at which
	// the node evicts the pod; those limits leave out what CREATE TEMPORARY
	// TABLE makes. The size of the volume alone holds an Aria or MyISAM one; an
	// InnoDB one, the default, is in the data volume (ibtmp1) until a restart.
	dbTmpSize         = "2Gi"
	dbTmpAllSessions  = "1536M"
	dbTmpOneSession   = "512M"
	dbEphemeralBudget = "3Gi" // the temporary volume, the logs and the rest
	dbCPULimit        = "2"

	// managedDBConnections is how many connections a managed host takes: room
	// for a server that uses all it may have (models.MaxDatabasesPerServer
	// accounts of models.MaxDatabaseConnections) and for the others beside it.
	managedDBConnections = 600
)

// managedDBArgs are the options a managed MariaDB is started with.
func managedDBArgs() []string {
	return []string{
		// No name lookups for clients: the policy gives the database no DNS
		// (BuildManagedDBNetworkPolicy). The official image sets it in its own
		// configuration; this holds for any other image as well.
		"--skip-name-resolve",
		fmt.Sprintf("--max-connections=%d", managedDBConnections),
		// For the accounts made before they had a limit of their own
		// (dbprovision.Provision). The administrator's is exempt.
		fmt.Sprintf("--max-user-connections=%d", models.MaxDatabaseConnections),
		"--tmpdir=" + dbTmpPath,
		// "loose": MariaDB before 11.5 does not know them, and would not start.
		"--loose-max-tmp-session-space-usage=" + dbTmpOneSession,
		"--loose-max-tmp-total-space-usage=" + dbTmpAllSessions,
	}
}

// ManagedDBServiceHost returns the in-cluster DNS name servers use to reach a
// managed host (the address handed to game servers).
func ManagedDBServiceHost(h *models.DatabaseHost) string {
	return fmt.Sprintf("%s.%s.svc", ManagedDBServiceName, h.ManagedNamespace())
}

func managedDBLabels(h *models.DatabaseHost) map[string]string {
	return map[string]string{
		managedByLabel:   managedByValue,
		dbComponentLabel: dbComponentValue,
		dbHostLabel:      strconv.FormatUint(uint64(h.ID), 10),
	}
}

// ReconcileDatabaseHosts brings managed (Quetzal-owned) database hosts to their
// desired state: a namespace, a root-password Secret, a PVC, a MariaDB
// Deployment and a ClusterIP Service per host. Namespaces of managed hosts that
// no longer exist in the DB are garbage-collected. Managed hosts run on the
// local cluster. External hosts are ignored (Quetzal only provisions on them).
func (r *Reconciler) ReconcileDatabaseHosts(ctx context.Context) error {
	hosts, err := r.Store.ListDatabaseHosts()
	if err != nil {
		return err
	}
	valid := map[string]bool{}
	counts := map[string]int{}
	for i := range hosts {
		if hosts[i].Kind == models.DBHostManaged {
			counts[hosts[i].ManagedNamespace()]++
		}
	}
	for i := range hosts {
		h := &hosts[i]
		if h.Kind != models.DBHostManaged {
			continue
		}
		ns := h.ManagedNamespace()
		valid[ns] = true
		if counts[ns] != 1 {
			log.Printf("db host %d: namespace %q is reserved by multiple legacy hosts; refusing to reconcile", h.ID, ns)
			continue
		}
		rootPw, err := r.Store.DatabaseHostAdminPassword(h)
		if err != nil {
			log.Printf("db host %d: read root password: %v", h.ID, err)
			continue
		}
		if h.Image, err = r.managedDBImage(ctx, h); err != nil {
			log.Printf("db host %d: read its deployment: %v", h.ID, err)
			continue
		}
		objs, err := buildManagedDB(h, rootPw, r.InstanceID)
		if err != nil {
			log.Printf("db host %d: build: %v", h.ID, err)
			continue
		}
		// Do not apply the namespace with ForceOwnership: an existing owner's
		// label must be checked before any mutation, including the RoleBinding.
		if err := r.ensureOwnedNamespace(ctx, ns, managedDBLabels(h)); err != nil {
			log.Printf("db host %d: namespace: %v", h.ID, err)
			continue
		}
		r.ensureRoleBinding(ctx, ns)
		// The policy first, as for a server: without it the database would run
		// open to the cluster, and on.
		if err := r.ensureManagedDBNetworkPolicy(ctx, h); err != nil {
			log.Printf("db host %d: its network policy, without which nothing else is applied: %v", h.ID, err)
			continue
		}
		for _, obj := range objs[1:] {
			if err := r.apply(ctx, obj); err != nil {
				log.Printf("db host %d: apply %T: %v", h.ID, obj, err)
			}
		}
	}
	return r.gcManagedDBNamespaces(ctx, valid)
}

// ensureManagedDBNetworkPolicy keeps a managed database's ingress policy in step
// with the servers that hold a database on it. It is rewritten on every resync,
// so a database added or dropped between two passes is reflected on the next
// one — the same convergence the servers' own egress rules rely on.
func (r *Reconciler) ensureManagedDBNetworkPolicy(ctx context.Context, h *models.DatabaseHost) error {
	if r.ControlPlaneNamespace == "" {
		r.warnOnce("db-netpol-no-namespace",
			"managed databases are left reachable from anywhere in the cluster: the control plane's own namespace is unknown (POD_NAMESPACE), and a policy without it would block provisioning")
		p := BuildManagedDBNetworkPolicy(h, nil)
		p.Spec.PolicyTypes, p.Spec.Ingress = []networkingv1.PolicyType{networkingv1.PolicyTypeEgress}, nil
		return r.apply(ctx, p)
	}
	namespaces, err := r.Store.ServerNamespacesUsingHost(h.ID)
	if err != nil {
		// Rewriting the policy from an incomplete list would cut live servers off
		// from their database. Leave the last good one in place and retry.
		return fmt.Errorf("list server namespaces: %w", err)
	}
	return r.apply(ctx, BuildManagedDBNetworkPolicy(h, append(namespaces, r.ControlPlaneNamespace)))
}

// BuildManagedDBNetworkPolicy restricts who may open a connection to a managed
// MariaDB: the servers that have a database on it, and the control plane, which
// provisions them. Nothing else in the cluster has any business on 3306.
//
// Without it the database is reachable by every pod that can route to its
// namespace — other tenants' servers, and any unrelated workload sharing the
// cluster. MySQL grants are still what keeps one tenant out of another's tables,
// and they hold; this removes the chance to try at all, and to reach a MariaDB
// that is unpatched or misconfigured.
//
// Egress is closed. The database initiates no connections of its own, so
// nothing legitimate is lost, and a compromised or misused MariaDB — a plugin
// such as CONNECT or FederatedX opens outbound connections by design — can
// reach neither the cluster, the LAN nor the internet from there. DNS was left
// open, for MariaDB resolves the name of every client that connects, and a
// login without a resolver would wait out its timeout; but it runs with
// --skip-name-resolve now (its accounts are '%' and localhost, which need no
// name), and DNS was a way out too: a tunnel through the cluster's resolver.
//
// The object keeps its quetzal-db-ingress name from when it only held ingress:
// it is rewritten in place on existing hosts, and a rename would leave the old
// one behind.
//
// The readiness probe is a connection from the kubelet, which NetworkPolicy does
// not govern — verified on Cilium, where the pod goes Ready under a policy that
// names neither the node nor its namespace, while a pod in an unlisted namespace
// is refused. Naming it here because the symptom on a CNI that did enforce it
// would be a database that never becomes ready, which reads like anything but a
// policy problem.
func BuildManagedDBNetworkPolicy(h *models.DatabaseHost, allowed []string) *networkingv1.NetworkPolicy {
	tcp := corev1.ProtocolTCP
	port := intstr.FromInt32(ManagedDBPort)
	peers := make([]networkingv1.NetworkPolicyPeer, 0, len(allowed))
	for _, ns := range allowed {
		peers = append(peers, networkingv1.NetworkPolicyPeer{
			// kubernetes.io/metadata.name is set by the API server on every
			// namespace, so this needs no label of Quetzal's own to be applied
			// first — and cannot be spoofed by labelling a namespace.
			NamespaceSelector: &metav1.LabelSelector{
				MatchLabels: map[string]string{"kubernetes.io/metadata.name": ns},
			},
		})
	}
	return &networkingv1.NetworkPolicy{
		TypeMeta: metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "NetworkPolicy"},
		ObjectMeta: metav1.ObjectMeta{
			Name:      "quetzal-db-ingress",
			Namespace: h.ManagedNamespace(),
			Labels:    managedDBLabels(h),
		},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: managedDBLabels(h)},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress},
			Ingress: []networkingv1.NetworkPolicyIngressRule{{
				From:  peers,
				Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &port}},
			}},
			// Egress in PolicyTypes and no rule: nothing goes out.
		},
	}
}

// gcManagedDBNamespaces deletes managed-database namespaces whose host row is
// gone (mirrors GCOrphanNamespaces for servers, including its ownership rule:
// another control plane's database namespace looks orphaned here while being
// live there, and dropping it would destroy that data). As for servers, only the
// namespace of a host this database deleted is collected: one it never knew was
// made after the copy a restored database came from.
func (r *Reconciler) gcManagedDBNamespaces(ctx context.Context, valid map[string]bool) error {
	if r.InstanceID == "" {
		return nil
	}
	var list corev1.NamespaceList
	if err := r.Client.List(ctx, &list, client.MatchingLabels{dbComponentLabel: dbComponentValue}); err != nil {
		return err
	}
	var deleted map[string]models.ServerTombstone
	if r.Store != nil {
		var err error
		if deleted, err = r.Store.DatabaseHostTombstones(); err != nil {
			return err // nothing can be told apart: collect nothing
		}
	}
	for i := range list.Items {
		ns := &list.Items[i]
		if valid[ns.Name] || ns.DeletionTimestamp != nil {
			continue
		}
		if owner := ns.Labels[InstanceLabel]; owner != "" && owner != r.InstanceID {
			continue // belongs to another control plane
		}
		// The label is Quetzal's, but it can end up on a namespace Quetzal did not
		// create — the name came from an API request once. Deleting on the label
		// alone would take kube-system with it.
		if !models.IsManagedDBNamespace(ns.Name) {
			log.Printf("refusing to collect namespace %q: it carries the managed-database label but is not a name Quetzal would have chosen", ns.Name)
			continue
		}
		if t := deleted[ns.Name]; r.Store != nil && !t.Owned(ns.Labels[dbHostLabel], ns.CreationTimestamp.Time) {
			r.warnOnce("db-orphan-unknown|"+ns.Name+"|"+string(ns.UID),
				"namespace %q holds a managed database that is no host's of the panel's database, nor of one deleted from it: if that database was restored from a backup, the host was made since. It is kept; delete it by hand once you are sure", ns.Name)
			continue
		}
		if err := r.Client.Delete(ctx, ns, client.Preconditions{UID: &ns.UID, ResourceVersion: &ns.ResourceVersion}); err != nil && !apierrors.IsNotFound(err) {
			return err
		}
	}
	return nil
}

// managedDBImage is the image a managed host's pod runs. An administrator's own
// is taken as it is. The panel's is pinned by digest, for the hosts made from
// now on: one that runs keeps the image it has, with or without a digest, since
// a new release of the panel is no reason to restart everyone's database.
func (r *Reconciler) managedDBImage(ctx context.Context, h *models.DatabaseHost) (string, error) {
	if h.Image != "" && h.Image != DefaultMariaDBImage {
		return h.Image, nil
	}
	var dep appsv1.Deployment
	err := r.Client.Get(ctx, client.ObjectKey{Namespace: h.ManagedNamespace(), Name: ManagedDBServiceName}, &dep)
	if client.IgnoreNotFound(err) != nil {
		return "", err
	}
	for _, c := range dep.Spec.Template.Spec.Containers {
		if images.Tag(c.Image) == DefaultMariaDBImage {
			return c.Image, nil
		}
	}
	return images.MariaDB, nil
}

// buildManagedDB returns the objects backing a managed MariaDB host. instanceID
// stamps the namespace with the owning control plane so orphan collection never
// reclaims (and destroys) another instance's databases; "" leaves it unstamped,
// which collection then adopts.
func buildManagedDB(h *models.DatabaseHost, rootPassword, instanceID string) ([]client.Object, error) {
	ns := h.ManagedNamespace()
	labels := managedDBLabels(h)
	nsLabels := stampPodSecurity(managedDBLabels(h))
	if instanceID != "" {
		nsLabels[InstanceLabel] = instanceID
	}
	image := h.Image
	if image == "" {
		image = DefaultMariaDBImage
	}
	size := h.StorageSize
	if size == "" {
		size = "1Gi"
	}
	// One stored before sizes were held to a range counts as the most there
	// is, as a server's does (quantity.MustParseStored): the host is still
	// reconciled, and its volume, which exists, is left as it is.
	volume, err := quantity.Parse(size)
	if errors.Is(err, quantity.ErrRange) {
		volume, err = quantity.Max(), nil
	}
	if err != nil || volume.Sign() <= 0 {
		return nil, fmt.Errorf("invalid storage size %.64q: expected a positive Kubernetes quantity", size)
	}
	selector := map[string]string{dbHostLabel: strconv.FormatUint(uint64(h.ID), 10)}
	replicas := int32(1)
	noAutomount, noEscalation := false, false
	tmpSize := resource.MustParse(dbTmpSize)

	namespace := &corev1.Namespace{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Namespace"},
		ObjectMeta: metav1.ObjectMeta{Name: ns, Labels: nsLabels},
	}
	secret := &corev1.Secret{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
		ObjectMeta: metav1.ObjectMeta{Name: dbRootSecret, Namespace: ns, Labels: labels},
		Data:       map[string][]byte{dbRootField: []byte(rootPassword)},
	}
	pvc := &corev1.PersistentVolumeClaim{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "PersistentVolumeClaim"},
		ObjectMeta: metav1.ObjectMeta{Name: dbDataVolume, Namespace: ns, Labels: labels},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: volume},
			},
		},
	}
	// The image's own health check, which connects over the local socket as the
	// mysql user the pod runs as (unix_socket auth, so no credentials) and asks
	// whether InnoDB is up. Not --su-mysql: that switches user with gosu, which
	// a process that is not root may not do, and the probe failed. It was a TCP probe on the MySQL port, which opens a connection and
	// closes it without authenticating: MariaDB logs a warning for each one, and
	// two probes every ten seconds filled the log with nothing else -- about
	// 17 000 lines a day, which is where a real problem would have been. This
	// also answers a sounder question, since the port is open while InnoDB is
	// still recovering. The generous threshold covers a slow first-time
	// initialization.
	probe := &corev1.Probe{
		ProbeHandler: corev1.ProbeHandler{
			Exec: &corev1.ExecAction{Command: []string{
				"healthcheck.sh", "--connect", "--innodb_initialized",
			}},
		},
		InitialDelaySeconds: 10,
		PeriodSeconds:       10,
		TimeoutSeconds:      5,
		FailureThreshold:    30,
	}
	deploy := &appsv1.Deployment{
		TypeMeta:   metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"},
		ObjectMeta: metav1.ObjectMeta{Name: ManagedDBServiceName, Namespace: ns, Labels: labels},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Strategy: appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType},
			Selector: &metav1.LabelSelector{MatchLabels: selector},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: mergeLabels(labels, selector)},
				Spec: corev1.PodSpec{
					AutomountServiceAccountToken: &noAutomount,
					SecurityContext:              managedDBPodSecurity(),
					Containers: []corev1.Container{{
						Name:  "mariadb",
						Image: image,
						Args:  managedDBArgs(),
						Ports: []corev1.ContainerPort{{Name: "mysql", ContainerPort: ManagedDBPort}},
						Env: []corev1.EnvVar{{
							Name: dbRootPassword,
							ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
								LocalObjectReference: corev1.LocalObjectReference{Name: dbRootSecret},
								Key:                  dbRootField,
							}},
						}},
						VolumeMounts: []corev1.VolumeMount{
							{Name: dbDataVolume, MountPath: dbDataPath},
							{Name: dbTmpVolume, MountPath: dbTmpPath},
						},
						ReadinessProbe: probe,
						LivenessProbe:  probe,
						Resources: corev1.ResourceRequirements{
							Requests: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("50m"),
								corev1.ResourceMemory: resource.MustParse("256Mi"),
								// Left out, it would be the limit, and a node short of
								// disk would not take the pod.
								corev1.ResourceEphemeralStorage: resource.MustParse("64Mi"),
							},
							Limits: corev1.ResourceList{
								corev1.ResourceCPU:              resource.MustParse(dbCPULimit),
								corev1.ResourceMemory:           resource.MustParse("1Gi"),
								corev1.ResourceEphemeralStorage: resource.MustParse(dbEphemeralBudget),
							},
						},
						SecurityContext: &corev1.SecurityContext{
							AllowPrivilegeEscalation: &noEscalation,
							Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
						},
					}},
					Volumes: []corev1.Volume{{
						Name: dbDataVolume,
						VolumeSource: corev1.VolumeSource{
							PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: dbDataVolume},
						},
					}, {
						Name:         dbTmpVolume,
						VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{SizeLimit: &tmpSize}},
					}},
				},
			},
		},
	}
	svc := &corev1.Service{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Service"},
		ObjectMeta: metav1.ObjectMeta{Name: ManagedDBServiceName, Namespace: ns, Labels: labels},
		Spec: corev1.ServiceSpec{
			Type:     corev1.ServiceTypeClusterIP,
			Selector: selector,
			Ports: []corev1.ServicePort{{
				Name: "mysql", Port: ManagedDBPort, TargetPort: intstr.FromInt32(ManagedDBPort), Protocol: corev1.ProtocolTCP,
			}},
		},
	}
	return []client.Object{namespace, secret, pvc, deploy, svc}, nil
}

// managedDBUID is the mysql user of the official MariaDB image.
const managedDBUID = 999

// managedDBPodSecurity runs a managed database as the image's mysql user from
// the start. It ran as root, the entrypoint giving the data directory to mysql
// and switching to it with gosu: the one database pod of Quetzal's that Pod
// Security "restricted" would have refused, with every capability root has.
// The entrypoint started as mysql skips both steps; fsGroup makes a new volume
// writable to it where the provisioner hands one to root. A data directory
// made by the root entrypoint is mysql's already, and is taken as it is.
func managedDBPodSecurity() *corev1.PodSecurityContext {
	uid, yes := int64(managedDBUID), true
	onMismatch := corev1.FSGroupChangeOnRootMismatch
	return &corev1.PodSecurityContext{
		RunAsUser:           &uid,
		RunAsGroup:          &uid,
		FSGroup:             &uid,
		FSGroupChangePolicy: &onMismatch,
		RunAsNonRoot:        &yes,
		SeccompProfile:      &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
	}
}
