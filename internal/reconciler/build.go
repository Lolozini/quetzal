package reconciler

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/lolozini/quetzal/internal/configfile"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/quantity"
)

const (
	// configRenderBinary is where the renderer lives in the Quetzal image; the
	// copy init container installs it into renderBinPath on a shared volume so the
	// render init (running the game image, hence the server's user) can execute it.
	configRenderBinary = "/usr/local/bin/quetzal-configrender"
	renderBinVolume    = "quetzal-config-bin"
	renderBinMount     = "/quetzal-bin"
	renderBinPath      = "/quetzal-bin/configrender"
)

const (
	managedByLabel = "app.kubernetes.io/managed-by"
	managedByValue = "quetzal"
	// ServerLabel marks objects belonging to a given server (value = slug).
	ServerLabel = "quetzal.dev/server"
	// InstanceLabel records which control plane owns a server namespace (value =
	// the instance id from its database). Orphan collection means "no server row
	// in *my* database", so without this a second control plane sharing the
	// cluster would delete the first one's namespaces, and vice versa.
	InstanceLabel = "quetzal.dev/instance"
	// ActivatorLabel marks a server's wake-on-connect activator pods (value =
	// slug). It is deliberately distinct from ServerLabel so the real workload's
	// Deployment never adopts activator pods; the Service selector flips between
	// the two.
	ActivatorLabel = "quetzal.dev/activator"
	// BackupJobLabel marks the pods of a server's backup, restore, import and
	// snapshot deletion Jobs (value = the backup's id).
	BackupJobLabel = "quetzal.dev/backup"
	// ActivatorName is the activator Deployment's name within a server namespace.
	ActivatorName = "activator"
	// PodSecurityLabel is the Pod Security Admission level every namespace
	// Quetzal owns is stamped with. Its account may create Deployments there, so
	// without it a stolen token could start a privileged or hostPath pod — root
	// on the node. Baseline still admits everything Quetzal itself runs, the
	// root install container of the eggs included; restricted would not.
	PodSecurityLabel = "pod-security.kubernetes.io/enforce"
	podSecurityLevel = "baseline"
	// PodSecurityVersionLabel pins the level to the checks of a Kubernetes
	// release. Pinned to an old one, baseline lets through what has been added
	// to it since; Quetzal's namespaces leave it unset or at latest.
	PodSecurityVersionLabel = "pod-security.kubernetes.io/enforce-version"
	// DataLabel marks a server's permanent data-manager pod (value = slug). Like
	// ActivatorLabel it is deliberately distinct from ServerLabel so the game
	// Deployment never adopts it and console/status code never mistakes it for the
	// game container. The data-manager mounts the data volume so files and SFTP
	// work whether the game is running or stopped; the game pod is co-located with
	// it (podAffinity) so both can share the ReadWriteOnce volume on one node.
	DataLabel = "quetzal.dev/data"
	// DataDeployName is the data-manager Deployment's name within a server namespace.
	DataDeployName = "data-manager"
	// netpolLabel marks the pods that get the restrictive default NetworkPolicy:
	// the game pod and the data-manager (they run game images / hold untrusted
	// data, so their egress is limited to DNS + the internet, never the cluster).
	// The activator and backup Jobs don't carry it: they need egress this policy
	// does not give (the panel, a private S3 target), and have policies of their
	// own (auxpolicy.go).
	netpolLabel      = "quetzal.dev/netpol"
	netpolRestricted = "restricted"
	// WorkloadName is the Deployment/Service name within a server's namespace.
	WorkloadName = "server"

	// InstallContainer is the init container running the template's install
	// script; RenderCopyContainer and RenderConfigContainer apply config.files.
	// Named here because the API reads their logs: an install that fails leaves
	// its reason nowhere else.
	InstallContainer      = "install"
	RenderCopyContainer   = "render-copy"
	RenderConfigContainer = "render-config"
	// DataVolume is the name of a server's data PVC/volume.
	DataVolume    = "data"
	serverLabel   = ServerLabel
	workloadName  = WorkloadName
	dataVolume    = DataVolume
	envSecretName = "server-env" // per-server Secret holding sensitive env
)

// distrolessNonrootUID is the uid of the "nonroot" user in the Quetzal distroless
// image. It is set numerically wherever that image runs under runAsNonRoot, so
// the kubelet can verify the user is non-root (a non-numeric image USER can't be
// verified and the pod is refused).
var distrolessNonrootUID = int64(65532)

// labelsFor returns the standard labels for a server's objects.
func labelsFor(s *models.Server) map[string]string {
	return map[string]string{
		managedByLabel: managedByValue,
		serverLabel:    s.Slug,
	}
}

// BuildNamespace returns the per-server namespace.
func BuildNamespace(s *models.Server) *corev1.Namespace {
	return &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name:   s.Namespace,
			Labels: stampPodSecurity(labelsFor(s)),
		},
	}
}

// stampPodSecurity sets the namespace's Pod Security level to baseline, unless
// it already enforces something at least as strict: an operator who tightened
// a namespace to restricted keeps it.
func stampPodSecurity(labels map[string]string) map[string]string {
	if labels == nil {
		labels = map[string]string{}
	}
	if l := labels[PodSecurityLabel]; l != "baseline" && l != "restricted" {
		labels[PodSecurityLabel] = podSecurityLevel
	}
	if v, ok := labels[PodSecurityVersionLabel]; ok && v != "latest" {
		labels[PodSecurityVersionLabel] = "latest"
	}
	return labels
}

// podSecurityHolds reports whether labels already enforce what stampPodSecurity
// would: baseline or restricted, at the latest version.
func podSecurityHolds(labels map[string]string) bool {
	if l := labels[PodSecurityLabel]; l != "baseline" && l != "restricted" {
		return false
	}
	v, ok := labels[PodSecurityVersionLabel]
	return !ok || v == "latest"
}

// BuildPVC returns the data PersistentVolumeClaim backing the server.
func BuildPVC(s *models.Server) *corev1.PersistentVolumeClaim {
	size := s.Storage.Size
	if size == "" {
		size = "10Gi"
	}
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      dataVolume,
			Namespace: s.Namespace,
			Labels:    labelsFor(s),
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceStorage: quantity.MustParseStored(size),
				},
			},
		},
	}
	if s.Storage.StorageClass != "" {
		sc := s.Storage.StorageClass
		pvc.Spec.StorageClassName = &sc
	}
	return pvc
}

// BuildSecret returns the per-server Secret holding sensitive env values, or
// nil when there are none.
func BuildSecret(s *models.Server, data map[string]string) *corev1.Secret {
	if len(data) == 0 {
		return nil
	}
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      envSecretName,
			Namespace: s.Namespace,
			Labels:    labelsFor(s),
		},
		StringData: data,
	}
}

// BuildDeployment projects a server (+ template) into a Deployment. secretKeys
// lists env var names sourced from the per-server Secret (via secretKeyRef).
func BuildDeployment(s *models.Server, t *models.Template, systemImage string, secretKeys []string) *appsv1.Deployment {
	labels := labelsFor(s)
	labels[netpolLabel] = netpolRestricted // restrictive egress (runs untrusted game code)
	replicas := s.Replicas()

	dataPath := t.DataPath
	if dataPath == "" {
		dataPath = "/data"
	}

	container := corev1.Container{
		Name:            workloadName,
		Image:           s.RunImage(s.Image),
		ImagePullPolicy: corev1.PullIfNotPresent,
		// Interim startup shim: when the server or its template defines a startup
		// command, run it via a shell with {{VAR}} -> ${VAR} substitution. The full
		// shim (config file rendering + sanitization, per the plan) lands in a
		// later phase. When empty (e.g. itzg images), the image entrypoint is used
		// as-is.
		Command: startupCommand(s, t),
		// Run in the data directory: egg startup commands use paths relative to it
		// (e.g. `java -jar server.jar`), matching how Pterodactyl runs from the
		// server's working dir. Harmless for entrypoint-driven images (itzg /data).
		WorkingDir: dataPath,
		// stdin must stay open so the console can attach to send commands.
		Stdin: true,
		TTY:   false,
		// HOME = the data dir, matching Pterodactyl (where the container's home IS
		// the server dir). Many games resolve files via $HOME — notably SteamCMD
		// titles look up ~/.steam/sdk64/steamclient.so, which the installer places
		// under the data volume; leaving the image default ($HOME=/home/container,
		// not on the volume) makes that lookup fail and segfaults the game.
		Env:       homeEnv(gameEnv(s, t, secretKeys), dataPath),
		Ports:     buildContainerPorts(serverPorts(s, t)),
		Resources: withScratchLimit(buildResources(s.Resources)),
		VolumeMounts: append([]corev1.VolumeMount{
			{Name: dataVolume, MountPath: dataPath},
		}, passwdMounts(t)...),
		SecurityContext: buildContainerSecurityContext(t),
	}

	grace := int64(30)
	if t.StopGraceSeconds > 0 {
		grace = int64(t.StopGraceSeconds)
	}

	noAutomount := false
	initContainers := installInitContainers(s, t, secretKeys)
	containers := []corev1.Container{container}
	volumes := append([]corev1.Volume{buildDataVolume(s)}, passwdVolumes(t)...)

	// config.files are rendered at startup by copy+render init containers (the
	// renderer is copied out of the Quetzal image into a shared volume, then run
	// from the game image so files get the server's ownership). SFTP and offline
	// file access live in the separate, always-on data-manager pod.
	if systemImage != "" && needsConfigRender(s, t) {
		initContainers = append(initContainers, configRenderInitContainers(s, t, systemImage, secretKeys, dataPath)...)
		volumes = append(volumes, corev1.Volume{
			Name:         renderBinVolume,
			VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}},
		})
	}

	pod := corev1.PodSpec{
		Containers:     containers,
		InitContainers: initContainers,
		// Untrusted game code (mods/plugins) has no business talking to the
		// Kubernetes API, so don't mount a ServiceAccount token into the pod.
		AutomountServiceAccountToken: &noAutomount,
		SecurityContext:              buildPodSecurityContext(t),
		Volumes:                      volumes,
		NodeSelector:                 s.NodeSelector,
		// Co-locate the game pod with the data-manager pod so both can mount the
		// ReadWriteOnce data volume on the same node.
		Affinity:                      dataPodAffinity(s),
		TerminationGracePeriodSeconds: &grace,
	}

	return &appsv1.Deployment{
		TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"},
		ObjectMeta: metav1.ObjectMeta{
			Name:      workloadName,
			Namespace: s.Namespace,
			Labels:    labels,
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			// Game servers are stateful: never run two at once on one volume.
			Strategy: appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType},
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{serverLabel: s.Slug}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec:       pod,
			},
		},
	}
}

// dataPodAffinity co-locates a pod with the server's data-manager pod (same
// node), so the game pod and the data-manager can both mount the ReadWriteOnce
// data volume. We enforce this explicitly rather than relying on a local volume's
// node affinity, so it holds for networked RWO storage too.
func dataPodAffinity(s *models.Server) *corev1.Affinity {
	return &corev1.Affinity{
		PodAffinity: &corev1.PodAffinity{
			RequiredDuringSchedulingIgnoredDuringExecution: []corev1.PodAffinityTerm{{
				LabelSelector: &metav1.LabelSelector{MatchLabels: map[string]string{DataLabel: s.Slug}},
				TopologyKey:   "kubernetes.io/hostname",
			}},
		},
	}
}

// preferGamePodNode is the data-manager's soft co-location with the game pod.
// The data-manager is the durable anchor, so this is preferred (not required): a
// cold start (no game pod yet) still schedules, while a data-manager recreated
// on its own — e.g. after an SFTP toggle, which rolls only the data-manager — is
// pulled back to the node where the game pod already holds the ReadWriteOnce
// volume, instead of stranding on another node. (A required reverse affinity
// would deadlock against the game pod's required forward affinity.)
func preferGamePodNode(s *models.Server) *corev1.Affinity {
	return &corev1.Affinity{
		PodAffinity: &corev1.PodAffinity{
			PreferredDuringSchedulingIgnoredDuringExecution: []corev1.WeightedPodAffinityTerm{{
				Weight: 100,
				PodAffinityTerm: corev1.PodAffinityTerm{
					LabelSelector: &metav1.LabelSelector{MatchLabels: map[string]string{serverLabel: s.Slug}},
					TopologyKey:   "kubernetes.io/hostname",
				},
			}},
		},
	}
}

// BuildDataDeployment builds the per-server data-manager Deployment: a small,
// always-on pod that mounts the data volume so files and SFTP work whether the
// game is running or stopped. It runs the game image (same tools and user as the
// server, for correct file ownership) but only sleeps; file operations exec into
// its container (named WorkloadName so console.Exec targets it). When SFTP is
// enabled it also runs the SFTP sidecar. It carries DataLabel (not ServerLabel)
// so the game Deployment never adopts it and status/console code never mistakes
// it for the game container. replicas is normally 1, but the reconciler sets it
// to 0 during a restore (which needs exclusive write access to the volume).
func BuildDataDeployment(s *models.Server, t *models.Template, systemImage string, replicas int32) *appsv1.Deployment {
	dataPath := t.DataPath
	if dataPath == "" {
		dataPath = "/data"
	}
	no := false
	// `sleep` runs as PID 1 and ignores SIGTERM; keep the grace short so the pod
	// releases the data volume promptly when scaled down for a restore.
	grace := int64(5)

	exec := corev1.Container{
		Name:            workloadName,
		Image:           s.Image,
		ImagePullPolicy: corev1.PullIfNotPresent,
		// A large fixed number, not `sleep infinity`: the latter is a GNU
		// coreutils extension that busybox `sleep` rejects (~68 years is plenty).
		Command:      []string{"sleep", "2147483647"},
		Env:          homeEnv(nil, dataPath), // file/SFTP ops land in the data dir
		VolumeMounts: []corev1.VolumeMount{{Name: dataVolume, MountPath: dataPath}},
		Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("50m"),
				corev1.ResourceMemory: resource.MustParse("64Mi"),
			},
			// The CPU of file operations is not in its owner's quota: enough for a
			// compression and another operation at once, not for the whole node.
			Limits: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("2"),
				corev1.ResourceMemory: resource.MustParse("512Mi"),
			},
		},
		SecurityContext: buildContainerSecurityContext(t),
	}

	initContainers := []corev1.Container{}
	volumes := []corev1.Volume{buildDataVolume(s)}
	// HTTP file operations use the same root-confined helper as SFTP, even
	// when the server has no SFTP listener or is suspended.
	if systemImage != "" {
		initContainers = append(initContainers, sftpCopyInitContainer(systemImage, t))
		volumes = append(volumes, corev1.Volume{
			Name:         renderBinVolume,
			VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}},
		})
		exec.VolumeMounts = append(exec.VolumeMounts, corev1.VolumeMount{
			Name: renderBinVolume, MountPath: renderBinMount, ReadOnly: true,
		})
	}
	containers := []corev1.Container{exec}

	// Suspension is an admin-enforced freeze: drop SFTP so a suspended server's
	// owner/subusers can't reach files over SFTP (the HTTP file API already
	// refuses them). Admins can still inspect via the HTTP API,
	// which uses the always-on exec container, so the data-manager stays up.
	if systemImage != "" && s.SFTP.Enabled && !s.Suspended() {
		containers = append(containers, sftpSidecar(s, t, dataPath))
		volumes = append(volumes, sftpVolumes()...)
	}

	podLabels := map[string]string{managedByLabel: managedByValue, DataLabel: s.Slug, netpolLabel: netpolRestricted}
	return &appsv1.Deployment{
		TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"},
		ObjectMeta: metav1.ObjectMeta{
			Name:      DataDeployName,
			Namespace: s.Namespace,
			Labels:    labelsFor(s),
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			// One writer at a time on the RWO volume.
			Strategy: appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType},
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{DataLabel: s.Slug}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: podLabels},
				Spec: corev1.PodSpec{
					Containers:                    containers,
					InitContainers:                initContainers,
					AutomountServiceAccountToken:  &no,
					SecurityContext:               buildPodSecurityContext(t),
					NodeSelector:                  s.NodeSelector,
					Affinity:                      preferGamePodNode(s),
					TerminationGracePeriodSeconds: &grace,
					Volumes:                       volumes,
				},
			},
		},
	}
}

// BuildService projects a server into a Service whose type follows the server's
// exposure (ClusterIP by default, NodePort or LoadBalancer when published). When
// activator is true the selector points at the wake-on-connect activator pods
// instead of the (scaled-to-zero) real workload.
func BuildService(s *models.Server, t *models.Template, activator bool) *corev1.Service {
	selectorLabel, selectorValue := serverLabel, s.Slug
	if activator {
		selectorLabel = ActivatorLabel
	}
	exposeNodePort := s.Expose.ServiceType() == models.ExposeNodePort
	var ports []corev1.ServicePort
	for _, p := range serverPorts(s, t) {
		sp := corev1.ServicePort{
			Name:       p.Name,
			Port:       p.Port,
			TargetPort: intstr.FromInt32(p.Port),
			Protocol:   protocol(p.Protocol),
		}
		// Honour the pool-allocated node port so it stays stable; 0 lets
		// Kubernetes pick one.
		if exposeNodePort && p.NodePort > 0 {
			sp.NodePort = p.NodePort
		}
		ports = append(ports, sp)
	}

	svc := &corev1.Service{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Service"},
		ObjectMeta: metav1.ObjectMeta{
			Name:        workloadName,
			Namespace:   s.Namespace,
			Labels:      labelsFor(s),
			Annotations: s.Expose.Annotations,
		},
		Spec: corev1.ServiceSpec{
			Type:     serviceType(s.Expose.ServiceType()),
			Selector: map[string]string{selectorLabel: selectorValue},
			Ports:    ports,
		},
	}
	// Preserve the client source IP for published game traffic (bans/geo).
	// Invalid for ClusterIP, so only set it when externally exposed.
	if localTraffic(s) {
		svc.Spec.ExternalTrafficPolicy = corev1.ServiceExternalTrafficPolicyLocal
	}
	return svc
}

// localTraffic reports whether a server's Service keeps the player's address
// (externalTrafficPolicy: Local). Only the nodes running one of its pods then
// answer, which decides where the activator runs and which address is shown.
func localTraffic(s *models.Server) bool {
	return s.Expose.External() && s.Expose.LocalTraffic()
}

// systemPullPolicy is the pull policy for the Quetzal image the helper
// containers run (activator, config render, SFTP): the one Kubernetes itself
// defaults to for that reference. A version tag or a digest is pulled once per
// node. "latest", or no tag, moves with every release, and IfNotPresent kept
// whatever a node had pulled first: on a node with no Quetzal pod of its own,
// the helpers ran an old build against a newer controller.
func systemPullPolicy(image string) corev1.PullPolicy {
	if strings.Contains(image, "@") {
		return corev1.PullIfNotPresent
	}
	name := image[strings.LastIndex(image, "/")+1:] // a registry's port is not a tag
	tag := ""
	if i := strings.LastIndex(name, ":"); i >= 0 {
		tag = name[i+1:]
	}
	if tag == "" || tag == "latest" {
		return corev1.PullAlways
	}
	return corev1.PullIfNotPresent
}

// activatorBinary is the activator command inside the Quetzal image.
const activatorBinary = "/usr/local/bin/quetzal-activator"

// InternalServiceName is the per-server ClusterIP Service that always selects the
// real workload, giving the proxy activator a stable backend address.
const InternalServiceName = "server-internal"

// ActivatorParams configures a server's activator Deployment.
type ActivatorParams struct {
	Image     string
	WakeURL   string
	ActiveURL string // proxy mode only
	Token     string
	Proxy     bool // true = always-in-path TCP+UDP proxy; false = lightweight wake-and-drop
}

// BuildActivatorDeployment renders a server's activator. In drop mode it listens
// on the TCP ports and wakes on connect; in proxy mode it forwards TCP+UDP to the
// internal Service and reports activity.
func BuildActivatorDeployment(s *models.Server, t *models.Template, p ActivatorParams) *appsv1.Deployment {
	labels := map[string]string{managedByLabel: managedByValue, ActivatorLabel: s.Slug}
	one := int32(1)
	no := false
	yes := true

	ports := serverPorts(s, t)
	var tcpCSV, udpCSV []string
	var cports []corev1.ContainerPort
	for _, pt := range tcpPorts(ports) {
		tcpCSV = append(tcpCSV, strconv.Itoa(int(pt.Port)))
		cports = append(cports, corev1.ContainerPort{ContainerPort: pt.Port, Protocol: corev1.ProtocolTCP})
	}
	env := []corev1.EnvVar{
		{Name: "QUETZAL_WAKE_URL", Value: p.WakeURL},
		{Name: "QUETZAL_WAKE_SLUG", Value: s.Slug},
		{Name: "QUETZAL_WAKE_TOKEN", Value: p.Token},
		{Name: "QUETZAL_TCP_PORTS", Value: strings.Join(tcpCSV, ",")},
	}
	// A Minecraft server is woken only by a player joining on its game port,
	// never by a scanner's connection (see cmd/activator/minecraft.go).
	if t.EffectiveWakeProtocol() == models.WakeMinecraft {
		if gp, ok := gamePort(ports); ok {
			env = append(env,
				corev1.EnvVar{Name: "QUETZAL_WAKE_PROTOCOL", Value: models.WakeMinecraft},
				corev1.EnvVar{Name: "QUETZAL_GAME_PORT", Value: strconv.Itoa(int(gp))},
			)
		}
	}
	if p.Proxy {
		for _, pt := range udpPorts(ports) {
			udpCSV = append(udpCSV, strconv.Itoa(int(pt.Port)))
			cports = append(cports, corev1.ContainerPort{ContainerPort: pt.Port, Protocol: corev1.ProtocolUDP})
		}
		env = append(env,
			corev1.EnvVar{Name: "QUETZAL_MODE", Value: "proxy"},
			corev1.EnvVar{Name: "QUETZAL_BACKEND", Value: fmt.Sprintf("%s.%s.svc", InternalServiceName, s.Namespace)},
			corev1.EnvVar{Name: "QUETZAL_UDP_PORTS", Value: strings.Join(udpCSV, ",")},
			corev1.EnvVar{Name: "QUETZAL_ACTIVE_URL", Value: p.ActiveURL},
		)
		if n := s.Hibernation.MaxPerAddress; n > 0 {
			env = append(env, corev1.EnvVar{Name: "QUETZAL_MAX_PER_ADDRESS", Value: strconv.Itoa(n)})
		}
		if s.Hibernation.ProxyProtocol {
			env = append(env, corev1.EnvVar{Name: "QUETZAL_PROXY_PROTOCOL", Value: "1"})
		}
	}

	// The Service selects the activator while the game sleeps (always, in proxy
	// mode) and the game once it is up. When only the nodes running its pods
	// answer, both must be on one node, or the address players were given stops
	// answering as the game wakes: the data-manager's, where the game runs too.
	var affinity *corev1.Affinity
	if localTraffic(s) {
		affinity = dataPodAffinity(s)
	}

	return &appsv1.Deployment{
		TypeMeta:   metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"},
		ObjectMeta: metav1.ObjectMeta{Name: ActivatorName, Namespace: s.Namespace, Labels: labels},
		Spec: appsv1.DeploymentSpec{
			Replicas: &one,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{ActivatorLabel: s.Slug}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					Affinity: affinity,
					// The activator authenticates to the apiserver with an HMAC
					// token over HTTP; it needs no Kubernetes API access.
					AutomountServiceAccountToken: &no,
					SecurityContext: &corev1.PodSecurityContext{
						RunAsNonRoot: &yes,
						// The activator runs the Quetzal (distroless nonroot) image,
						// whose USER is non-numeric ("nonroot"); the kubelet then can't
						// verify runAsNonRoot and refuses the pod. Pin the numeric uid.
						RunAsUser:      &distrolessNonrootUID,
						SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
					},
					Containers: []corev1.Container{{
						Name:            "activator",
						Image:           p.Image,
						ImagePullPolicy: systemPullPolicy(p.Image),
						Command:         []string{activatorBinary},
						Ports:           cports,
						Env:             env,
						Resources: corev1.ResourceRequirements{
							Requests: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("10m"),
								corev1.ResourceMemory: resource.MustParse("16Mi"),
							},
							Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("64Mi")},
						},
						SecurityContext: &corev1.SecurityContext{
							AllowPrivilegeEscalation: &no,
							ReadOnlyRootFilesystem:   &yes,
							Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
						},
					}},
				},
			},
		},
	}
}

// gamePort is the TCP port a game's own protocol is spoken on: the primary port,
// or the only TCP port. A primary port shared by TCP and UDP (Minecraft with
// its query enabled) is the TCP one; a primary port on UDP alone (Bedrock) has
// none.
func gamePort(ports []models.PortSpec) (int32, bool) {
	tcp := tcpPorts(ports)
	for _, p := range ports {
		if !p.Primary {
			continue
		}
		for _, t := range tcp {
			if t.Port == p.Port {
				return t.Port, true
			}
		}
		return 0, false
	}
	if len(tcp) == 1 {
		return tcp[0].Port, true
	}
	return 0, false
}

// BuildInternalService is the proxy's stable backend: a ClusterIP Service that
// always selects the real workload (so the proxy can reach it by a fixed DNS
// name regardless of the public Service's selector).
func BuildInternalService(s *models.Server, t *models.Template) *corev1.Service {
	var ports []corev1.ServicePort
	for _, p := range serverPorts(s, t) {
		ports = append(ports, corev1.ServicePort{
			Name:       p.Name,
			Port:       p.Port,
			TargetPort: intstr.FromInt32(p.Port),
			Protocol:   protocol(p.Protocol),
		})
	}
	return &corev1.Service{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Service"},
		ObjectMeta: metav1.ObjectMeta{
			Name:      InternalServiceName,
			Namespace: s.Namespace,
			Labels:    labelsFor(s),
		},
		Spec: corev1.ServiceSpec{
			Type:     corev1.ServiceTypeClusterIP,
			Selector: map[string]string{serverLabel: s.Slug},
			Ports:    ports,
		},
	}
}

// tcpPorts / udpPorts split a port list by protocol (empty protocol = TCP).
func tcpPorts(ports []models.PortSpec) []models.PortSpec {
	var out []models.PortSpec
	for _, p := range ports {
		if !strings.EqualFold(p.Protocol, "UDP") {
			out = append(out, p)
		}
	}
	return out
}

func udpPorts(ports []models.PortSpec) []models.PortSpec {
	var out []models.PortSpec
	for _, p := range ports {
		if strings.EqualFold(p.Protocol, "UDP") {
			out = append(out, p)
		}
	}
	return out
}

func hasTCPPort(ports []models.PortSpec) bool { return len(tcpPorts(ports)) > 0 }

func serviceType(e models.ExposeType) corev1.ServiceType {
	switch e {
	case models.ExposeNodePort:
		return corev1.ServiceTypeNodePort
	case models.ExposeLoadBalancer:
		return corev1.ServiceTypeLoadBalancer
	default:
		return corev1.ServiceTypeClusterIP
	}
}

// EgressPeer is a destination a server's pods may reach on top of DNS and the
// public internet, which the default policy otherwise denies.
type EgressPeer struct {
	// Namespace allows every pod in that namespace. Managed databases get one of
	// their own, and matching the namespace covers a Service in front of it: a
	// ClusterIP is translated to the backing pod before policy is evaluated.
	Namespace string
	// CIDR allows a literal address range. A hostname cannot be expressed in a
	// NetworkPolicy, so an external service named by DNS needs its address here.
	CIDR string
	// Port, when set, narrows the peer to that TCP port: an external database
	// host's, where the server has nothing else to do.
	Port int32
	// DNS makes CIDR a resolver: reachable on port 53 only, as the cluster's
	// own DNS is.
	DNS bool
	// Pods narrows a Namespace peer to the pods with these labels: those behind
	// a Service, rather than everything in its namespace.
	Pods map[string]string
	// Deny takes CIDR out of the internet rule instead: an address of the
	// cluster's that is a public one.
	Deny bool
	// PortName narrows the peer to a named container port, as a Service's
	// targetPort may name one. Port, when both are set.
	PortName string
}

// clusterDNSPeers are where a server's DNS queries may go. The rule used to
// name no peer, which opened port 53 of every address to the servers -- the
// LAN's router and domain controllers, anything listening there in the
// cluster. It is the cluster's resolver now, in the forms it takes:
//
//   - CoreDNS or kube-dns pods, in whatever namespace: kubeadm, kind, k3s,
//     RKE2, EKS, GKE and AKS label them k8s-app=kube-dns, and policy is
//     evaluated on the pod a Service address was translated to;
//   - OpenShift's, which carry a label of their own;
//   - a cache on the node (NodeLocal DNSCache, kubespray's, AKS's), which
//     listens on a link-local address, outside any pod.
//
// The resolver address the controller itself was given joins them (EgressPeer
// DNS), for a node cache that answers on the kube-dns Service address.
// Anything else -- a resolver on the LAN the pods were pointed at -- is what
// QUETZAL_EGRESS_ALLOW is for. Public resolvers stay reachable through the
// internet rule.
func clusterDNSPeers() []networkingv1.NetworkPolicyPeer {
	return []networkingv1.NetworkPolicyPeer{
		{
			NamespaceSelector: &metav1.LabelSelector{},
			PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"k8s-app": "kube-dns"}},
		},
		{
			NamespaceSelector: &metav1.LabelSelector{},
			PodSelector: &metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{{
				Key: "dns.operator.openshift.io/daemonset-dns", Operator: metav1.LabelSelectorOpExists,
			}}},
		},
		{IPBlock: &networkingv1.IPBlock{CIDR: "169.254.0.0/16"}},
	}
}

// privateRanges are the address blocks a game server has no business reaching:
// the cluster's own pod and Service networks live in them, as does the node,
// the control plane, other tenants' servers and the operator's LAN. Link-local
// covers the cloud metadata endpoint.
//
// Excluding them from the egress rule is what makes the policy hold on any CNI.
// Cilium already refuses cluster-internal traffic for a CIDR rule, because its
// ipBlock does not match in-cluster identities — but that is Cilium's semantics,
// not the policy's, and a CNI that reads 0.0.0.0/0 literally (Calico does) let a
// compromised server reach the API server, the panel and every other namespace.
var privateRanges = []string{
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
	"100.64.0.0/10", // CGNAT, used as a pod CIDR by some distributions
	"169.254.0.0/16",
	"127.0.0.0/8",
	"192.0.0.0/24", // these three are nobody's on the internet, and a pod CIDR on some clusters
	"198.18.0.0/15",
	"240.0.0.0/4",
	azureHost,
}

// azureHost is Azure's platform agent: a public number that every virtual
// machine there reaches its own host at, provisioning data included.
const azureHost = "168.63.129.16/32"

// BuildNetworkPolicy returns a secure-by-default policy: ingress only to the
// declared game ports; egress to DNS and the public internet only — no cluster
// network, no node metadata, no private address space. extra carries the
// destinations a particular server legitimately needs on top of that, such as
// the managed database it has been given.
func BuildNetworkPolicy(s *models.Server, t *models.Template, extra []EgressPeer) *networkingv1.NetworkPolicy {
	// A game told players' addresses by the proxy (Hibernation.ProxyProtocol)
	// trusts the header on its TCP ports: those take the activator alone, so
	// nothing else that reaches the pod can claim an address of its choosing.
	viaProxyOnly := s.Hibernation.Enabled && s.Hibernation.Proxy && s.Hibernation.ProxyProtocol
	var ingressPorts, proxiedPorts []networkingv1.NetworkPolicyPort
	for _, p := range serverPorts(s, t) {
		proto := protocol(p.Protocol)
		port := intstr.FromInt32(p.Port)
		np := networkingv1.NetworkPolicyPort{Protocol: &proto, Port: &port}
		if viaProxyOnly && proto == corev1.ProtocolTCP {
			proxiedPorts = append(proxiedPorts, np)
			continue
		}
		ingressPorts = append(ingressPorts, np)
	}
	// SFTP runs in the data-manager pod; allow its port when enabled (otherwise a
	// CNI that enforces NetworkPolicy would block the SFTP NodePort).
	if s.SFTP.Enabled {
		tcp := corev1.ProtocolTCP
		sftpPort := intstr.FromInt32(SFTPPort)
		ingressPorts = append(ingressPorts, networkingv1.NetworkPolicyPort{Protocol: &tcp, Port: &sftpPort})
	}

	dnsUDP := corev1.ProtocolUDP
	dnsTCP := corev1.ProtocolTCP
	dnsPort := intstr.FromInt32(53)

	return &networkingv1.NetworkPolicy{
		TypeMeta: metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "NetworkPolicy"},
		ObjectMeta: metav1.ObjectMeta{
			Name:      "quetzal-default",
			Namespace: s.Namespace,
			Labels:    labelsFor(s),
		},
		Spec: networkingv1.NetworkPolicySpec{
			// Apply to the untrusted workload pods — the game pod and the
			// data-manager (files/SFTP) — which must not reach the cluster (k8s
			// API, node metadata, other tenants). The activator and backup Jobs
			// have policies of their own (auxpolicy.go).
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{netpolLabel: netpolRestricted}},
			PolicyTypes: []networkingv1.PolicyType{
				networkingv1.PolicyTypeIngress,
				networkingv1.PolicyTypeEgress,
			},
			// Ingress only on declared game ports; when a server exposes no
			// ports, leaving this empty denies all ingress (secure default).
			Ingress: append(ingressRules(ingressPorts), proxiedIngress(s, proxiedPorts)...),
			Egress:  egressRules(dnsUDP, dnsTCP, dnsPort, extra),
		},
	}
}

// egressRules builds the egress side: DNS, the public internet, and whatever
// else this server was explicitly given.
func egressRules(dnsUDP, dnsTCP corev1.Protocol, dnsPort intstr.IntOrString, extra []EgressPeer) []networkingv1.NetworkPolicyEgressRule {
	except := append([]string(nil), privateRanges...)
	for _, p := range extra {
		if p.Deny {
			except = append(except, p.CIDR)
		}
	}
	rules := []networkingv1.NetworkPolicyEgressRule{
		dnsRule(dnsUDP, dnsTCP, dnsPort, extra),
		{ // The public internet, and nothing that is not.
			To: []networkingv1.NetworkPolicyPeer{{
				IPBlock: &networkingv1.IPBlock{
					CIDR:   "0.0.0.0/0",
					Except: except,
				},
			}},
		},
	}
	return append(rules, peerRules(extra)...)
}

// dnsRule is the way to DNS. The resolver lives in the cluster, which the
// internet rule denies, so it needs one of its own: the resolver, nothing else
// on port 53.
func dnsRule(dnsUDP, dnsTCP corev1.Protocol, dnsPort intstr.IntOrString, extra []EgressPeer) networkingv1.NetworkPolicyEgressRule {
	dnsPeers := clusterDNSPeers()
	for _, p := range extra {
		if p.DNS && !p.Deny && p.CIDR != "" {
			dnsPeers = append(dnsPeers, networkingv1.NetworkPolicyPeer{IPBlock: &networkingv1.IPBlock{CIDR: p.CIDR}})
		}
	}
	return networkingv1.NetworkPolicyEgressRule{
		To: dnsPeers,
		Ports: []networkingv1.NetworkPolicyPort{
			{Protocol: &dnsUDP, Port: &dnsPort},
			{Protocol: &dnsTCP, Port: &dnsPort},
		},
	}
}

// peerRules are the rules for extra's peers, resolvers aside.
func peerRules(extra []EgressPeer) []networkingv1.NetworkPolicyEgressRule {
	var rules []networkingv1.NetworkPolicyEgressRule
	for _, p := range extra {
		if p.DNS || p.Deny {
			continue // in the DNS and the internet rule
		}
		var ports []networkingv1.NetworkPolicyPort
		if p.Port != 0 || p.PortName != "" {
			tcp := corev1.ProtocolTCP
			port := intstr.FromString(p.PortName)
			if p.Port != 0 {
				port = intstr.FromInt32(p.Port)
			}
			ports = []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &port}}
		}
		switch {
		case p.Namespace != "":
			peer := networkingv1.NetworkPolicyPeer{
				NamespaceSelector: &metav1.LabelSelector{
					MatchLabels: map[string]string{corev1.LabelMetadataName: p.Namespace},
				},
			}
			if len(p.Pods) > 0 {
				peer.PodSelector = &metav1.LabelSelector{MatchLabels: p.Pods}
			}
			rules = append(rules, networkingv1.NetworkPolicyEgressRule{
				To:    []networkingv1.NetworkPolicyPeer{peer},
				Ports: ports,
			})
		case p.CIDR != "":
			rules = append(rules, networkingv1.NetworkPolicyEgressRule{
				To: []networkingv1.NetworkPolicyPeer{{
					IPBlock: &networkingv1.IPBlock{CIDR: p.CIDR},
				}},
				Ports: ports,
			})
		}
	}
	return rules
}

// BuildResourceQuota caps how many objects a server's namespace may hold, to
// bound the blast radius of a compromised workload (it can't spawn many pods or
// claim many volumes). It deliberately does NOT cap total CPU/memory: backup and
// restore run as Jobs in the same namespace, so a tight compute quota would
// break them, and per-pod limits plus per-user quotas already bound compute. The
// pod count uses non-terminal pods, so completed backup Job pods don't count.
func BuildResourceQuota(s *models.Server) *corev1.ResourceQuota {
	return &corev1.ResourceQuota{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ResourceQuota"},
		ObjectMeta: metav1.ObjectMeta{
			Name:      "quetzal-quota",
			Namespace: s.Namespace,
			Labels:    labelsFor(s),
		},
		Spec: corev1.ResourceQuotaSpec{
			Hard: corev1.ResourceList{
				// Recreate strategy => at most one game pod + one data-manager pod
				// (files/SFTP); +1 activator (wake-on-connect) +1 transient
				// backup/restore Job pod, with headroom for a terminating pod.
				corev1.ResourcePods:                   resource.MustParse("7"),
				corev1.ResourceServices:               resource.MustParse("4"),
				corev1.ResourcePersistentVolumeClaims: resource.MustParse("3"),
			},
		},
	}
}

// ---- helpers ----

// proxiedIngress lets the server's activator alone reach ports.
func proxiedIngress(s *models.Server, ports []networkingv1.NetworkPolicyPort) []networkingv1.NetworkPolicyIngressRule {
	if len(ports) == 0 {
		return nil
	}
	return []networkingv1.NetworkPolicyIngressRule{{
		Ports: ports,
		From: []networkingv1.NetworkPolicyPeer{{
			PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{ActivatorLabel: s.Slug}},
		}},
	}}
}

func ingressRules(ports []networkingv1.NetworkPolicyPort) []networkingv1.NetworkPolicyIngressRule {
	if len(ports) == 0 {
		return nil
	}
	return []networkingv1.NetworkPolicyIngressRule{{Ports: ports}}
}

func serverPorts(s *models.Server, t *models.Template) []models.PortSpec {
	if len(s.Ports) > 0 {
		return s.Ports
	}
	return t.Ports
}

func buildEnv(env map[string]string, secretKeys []string) []corev1.EnvVar {
	secretSet := make(map[string]bool, len(secretKeys))
	for _, k := range secretKeys {
		secretSet[k] = true
	}

	keys := make([]string, 0, len(env))
	for k := range env {
		if !secretSet[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys) // deterministic ordering
	out := make([]corev1.EnvVar, 0, len(keys)+len(secretKeys))
	for _, k := range keys {
		out = append(out, corev1.EnvVar{Name: k, Value: env[k]})
	}

	sk := append([]string(nil), secretKeys...)
	sort.Strings(sk)
	for _, k := range sk {
		out = append(out, corev1.EnvVar{
			Name: k,
			ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: envSecretName},
					Key:                  k,
				},
			},
		})
	}
	return out
}

// gameEnv builds the full environment for a server's game, install and
// config-render containers: the resolved template variables (including secret
// values via secretKeyRef) plus the Wings-injected globals that imported eggs
// assume but never declare as variables.
func gameEnv(s *models.Server, t *models.Template, secretKeys []string) []corev1.EnvVar {
	globals := wingsEnv(s, t)
	if s.Env["TZ"] != "" {
		// A zone the template lets its server choose goes before the panel's.
		globals = slices.DeleteFunc(globals, func(e corev1.EnvVar) bool { return e.Name == "TZ" })
	}
	return append(buildEnv(s.Env, secretKeys), globals...)
}

// oneOfEach keeps the last entry of each name. A template may declare a variable
// that is also one of the globals, and Kubernetes refuses a container that names
// one twice.
func oneOfEach(env []corev1.EnvVar) []corev1.EnvVar {
	last := make(map[string]int, len(env))
	for i, e := range env {
		last[e.Name] = i
	}
	out := make([]corev1.EnvVar, 0, len(last))
	for i, e := range env {
		if last[e.Name] == i {
			out = append(out, e)
		}
	}
	return out
}

// literalEnv has Kubernetes give each value as it is written. In a container's
// env, $(NAME) stands for a variable defined before it, a secret one included,
// and $$ for one $: a value typed by a user could show a secret of the server,
// and a password with $$ lost a character. A value with neither is left alone.
// The list is complete by then, and each name is kept once (oneOfEach).
func literalEnv(env []corev1.EnvVar) []corev1.EnvVar {
	env = oneOfEach(env)
	for i, e := range env {
		if strings.Contains(e.Value, "$(") || strings.Contains(e.Value, "$$") {
			env[i].Value = strings.ReplaceAll(e.Value, "$", "$$")
		}
	}
	return env
}

// homeEnv sets HOME to the given path (the data dir at runtime, or the install
// mount during install), overriding the image default so $HOME resolves onto the
// server's volume. This matches Pterodactyl, where the container's home IS the
// server directory. Appended last so it wins over any image/egg HOME, and the
// list is then complete: literalEnv.
func homeEnv(env []corev1.EnvVar, path string) []corev1.EnvVar {
	return literalEnv(append(env, corev1.EnvVar{Name: "HOME", Value: path}))
}

// wingsEnv synthesizes the globals Pterodactyl's Wings daemon injects into every
// server and which imported egg startup/install scripts rely on, but which are
// NOT egg variables (no egg declares them, so resolveEnv never produces them):
//   - SERVER_MEMORY: the memory limit in MiB. Egg startups do `-Xmx{{SERVER_MEMORY}}M`;
//     without it the command expands to `-Xmx M` and the JVM refuses to start.
//   - SERVER_PORT:   the primary allocation port.
//   - SERVER_IP:     the bind address (always 0.0.0.0 here; one Service per server).
//
// SERVER_MEMORY is omitted when the server has no memory limit (unlimited): there
// is no meaningful value, and an egg that needs it should be given a limit.
func wingsEnv(s *models.Server, t *models.Template) []corev1.EnvVar {
	var out []corev1.EnvVar
	if mib, ok := serverMemoryMiB(s.Resources.Memory); ok {
		out = append(out, corev1.EnvVar{Name: "SERVER_MEMORY", Value: strconv.FormatInt(mib, 10)})
	}
	if p := primaryPort(s, t); p > 0 {
		out = append(out, corev1.EnvVar{Name: "SERVER_PORT", Value: strconv.Itoa(int(p))})
	}
	out = append(out, corev1.EnvVar{Name: "SERVER_IP", Value: "0.0.0.0"})
	// TZ: Wings always injects a timezone, its host's; the panel's here
	// (SetServerZone). STARTUP: the resolved invocation, which Wings exports so an
	// image entrypoint or wrapper can `eval "$STARTUP"`. We keep the shell ${VAR}
	// form so it expands against the env injected above (only set when a startup
	// is defined; entrypoint-driven images leave it empty, as Wings does).
	out = append(out, corev1.EnvVar{Name: "TZ", Value: serverZone})
	if startup := serverStartup(s, t); startup != "" {
		out = append(out, corev1.EnvVar{Name: "STARTUP", Value: startupShell(startup)})
	}
	return out
}

// serverZone is the time zone game servers run in, their TZ: UTC until
// SetServerZone sets it.
var serverZone = "UTC"

// SetServerZone gives game servers a time zone, an IANA name: the control
// plane's own, as Wings gives them its host's. They ran in UTC whatever the
// panel's zone, so a game logged 12:36 at 14:36 in Paris and a plugin's daily
// restart or timed message came two hours off. An empty zone keeps UTC, as
// does one this build cannot load, which it returns. It is set once, before
// anything is reconciled.
func SetServerZone(tz string) error {
	tz = strings.TrimSpace(tz)
	serverZone = "UTC"
	if tz == "" {
		return nil
	}
	if _, err := time.LoadLocation(tz); err != nil {
		return err
	}
	serverZone = tz
	return nil
}

// serverMemoryMiB parses a Kubernetes memory quantity (e.g. "4Gi", "512Mi") into
// whole mebibytes, the unit Pterodactyl's SERVER_MEMORY uses. Returns false when
// no limit is set (unlimited) or the value can't be parsed.
func serverMemoryMiB(mem string) (int64, bool) {
	if mem == "" {
		return 0, false
	}
	q, err := quantity.Parse(mem)
	if errors.Is(err, quantity.ErrRange) {
		q, err = quantity.Max(), nil
	}
	if err != nil {
		return 0, false
	}
	return q.Value() / (1024 * 1024), true
}

func buildContainerPorts(ports []models.PortSpec) []corev1.ContainerPort {
	var out []corev1.ContainerPort
	for _, p := range ports {
		out = append(out, corev1.ContainerPort{
			Name:          p.Name,
			ContainerPort: p.Port,
			Protocol:      protocol(p.Protocol),
		})
	}
	return out
}

// buildResources sizes the game's container: the CPU it is set to as its limit,
// a quarter of it as its request (see cpuRequest), and the memory it is set to
// as its request, with Wings' headroom on top as its limit.
//
// The limit was the memory exactly. An egg starting Java with
// -Xmx{{SERVER_MEMORY}}M then had a heap as large as the container, nothing
// left for the JVM's own memory, and was killed as soon as the heap filled;
// one with -XX:MaxRAMPercentage=95 kept a few megabytes. Wings gives a server
// 15 % more than its memory up to 2 GiB, 10 % up to 4 GiB and 5 % beyond, and
// eggs are written for that. SERVER_MEMORY stays the memory set, and so does
// the request: what the node is asked to hold for the server does not change.
func buildResources(r models.Resources) corev1.ResourceRequirements {
	r = withoutBlanks(r)
	limits := corev1.ResourceList{}
	var req corev1.ResourceList
	if r.Memory != "" {
		mem := quantity.MustParseStored(r.Memory)
		req = corev1.ResourceList{corev1.ResourceMemory: mem}
		limits[corev1.ResourceMemory] = withHeadroom(mem)
	}
	if r.CPU != "" {
		cpu := quantity.MustParseStored(r.CPU)
		limits[corev1.ResourceCPU] = cpu
		if req == nil {
			req = corev1.ResourceList{}
		}
		req[corev1.ResourceCPU] = cpuRequest(cpu)
	}
	if len(limits) == 0 {
		return corev1.ResourceRequirements{}
	}
	return corev1.ResourceRequirements{Limits: limits, Requests: req}
}

// withoutBlanks reads a limit stored as spaces alone, which the API once let
// through, as the absent one it was checked as.
func withoutBlanks(r models.Resources) models.Resources {
	r.Memory, r.CPU = strings.TrimSpace(r.Memory), strings.TrimSpace(r.CPU)
	return r
}

// cpuRequest is the CPU a server holds on its node: a quarter of its limit, at
// least 100m, never more than the limit. The CPU set on a server is a ceiling,
// as on Wings, which reserves none: requested whole, it was held whether the
// game used it or not, and an idle server set to six CPUs kept the next one
// from being scheduled on a node using a fraction of its own. The quarter
// keeps each game a fair share of a busy node.
func cpuRequest(limit resource.Quantity) resource.Quantity {
	m := limit.MilliValue() / 4
	if m < 100 {
		m = 100
	}
	if m > limit.MilliValue() {
		m = limit.MilliValue()
	}
	return *resource.NewMilliQuantity(m, resource.DecimalSI)
}

// withHeadroom is a memory limit with Wings' overhead on top: 15 % up to
// 2 GiB, 10 % up to 4 GiB, 5 % beyond.
func withHeadroom(mem resource.Quantity) resource.Quantity {
	mib := mem.Value() / (1 << 20)
	factor := 1.05
	switch {
	case mib <= 2048:
		factor = 1.15
	case mib <= 4096:
		factor = 1.10
	}
	return *resource.NewQuantity(int64(math.Round(float64(mib)*factor))<<20, resource.BinarySI)
}

// installResources bounds the install container, which ran with none: an
// egg's script could take all of its node's memory and CPU. It gets the
// server's own limits, and at least 1 GiB and one CPU as Wings gives an
// installer, since compiling or unpacking can take more than the game will;
// a dimension the server leaves unlimited stays so. It requests what the game
// does, so a server needs no more room on a node to install than to run.
func installResources(r models.Resources) corev1.ResourceRequirements {
	r = withoutBlanks(r)
	out := corev1.ResourceRequirements{}
	floor := map[corev1.ResourceName]resource.Quantity{
		corev1.ResourceMemory: resource.MustParse("1Gi"),
		corev1.ResourceCPU:    resource.MustParse("1"),
	}
	for name, set := range map[corev1.ResourceName]string{corev1.ResourceMemory: r.Memory, corev1.ResourceCPU: r.CPU} {
		if set == "" {
			continue
		}
		q := quantity.MustParseStored(set)
		limit := q
		if limit.Cmp(floor[name]) < 0 {
			limit = floor[name]
		}
		if out.Limits == nil {
			out.Limits, out.Requests = corev1.ResourceList{}, corev1.ResourceList{}
		}
		if name == corev1.ResourceCPU {
			q = cpuRequest(q)
		}
		out.Limits[name], out.Requests[name] = limit, q
	}
	return out
}

// DefaultScratchLimit is what a game or an install may write outside the
// server's volume, unless SetScratchLimit says otherwise.
const DefaultScratchLimit = "10Gi"

// minScratchLimit is the least a limit may be: a console's log alone, which
// counts, takes up to some 50 MiB.
const minScratchLimit = 100 << 20

var scratchLimit = resource.MustParse(DefaultScratchLimit)

// SetScratchLimit bounds what each game and each install writes outside its
// server's volume -- /tmp, the image's own directories, the console's log --
// all of it on the node's disk. Zero sets no bound, empty the default. It is
// set once, before anything is reconciled.
func SetScratchLimit(size string) error {
	if size = strings.TrimSpace(size); size == "" {
		size = DefaultScratchLimit
	}
	q, err := quantity.Parse(size)
	if err != nil {
		return err
	}
	if !q.IsZero() && q.CmpInt64(minScratchLimit) < 0 {
		return errors.New("too small for a game to run, is a unit missing?")
	}
	scratchLimit = q
	return nil
}

// withScratchLimit adds scratchLimit to what a container may use. It requests
// none of it: left out, the request would be the limit, and the node would have
// to have that much to spare for every server.
func withScratchLimit(r corev1.ResourceRequirements) corev1.ResourceRequirements {
	if scratchLimit.IsZero() {
		return r
	}
	if r.Limits == nil {
		r.Limits = corev1.ResourceList{}
	}
	if r.Requests == nil {
		r.Requests = corev1.ResourceList{}
	}
	r.Limits[corev1.ResourceEphemeralStorage] = scratchLimit
	r.Requests[corev1.ResourceEphemeralStorage] = *resource.NewQuantity(0, resource.BinarySI)
	return r
}

// helperResources bounds the short-lived helpers that copy and run Quetzal's
// own binaries before a server starts (render-copy, render-config, sftp-copy),
// which ran with none.
func helperResources() corev1.ResourceRequirements {
	return corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("10m"),
			corev1.ResourceMemory: resource.MustParse("16Mi"),
		},
		Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("128Mi")},
	}
}

func buildDataVolume(s *models.Server) corev1.Volume {
	return corev1.Volume{
		Name: dataVolume,
		VolumeSource: corev1.VolumeSource{
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
				ClaimName: dataVolume,
			},
		},
	}
}

// defaultEggUID is the uid/gid imported eggs run as when they declare no
// securityContext: the one Wings runs its containers as on a typical install.
// fsGroup chowns the data volume to it. The images don't know it (their
// "container" user is 1000), so the pod is given a passwd that does, see
// BuildPasswdConfigMap.
const defaultEggUID = 988

const (
	// PasswdConfigMap holds the /etc/passwd and /etc/group of a game that runs
	// as defaultEggUID.
	PasswdConfigMap = "quetzal-passwd"
	passwdVolume    = "quetzal-passwd"
)

// runsAsEggUser reports whether a template's pods run as defaultEggUID: it
// names no user, as imported eggs don't.
func runsAsEggUser(t *models.Template) bool {
	return t.SecurityContext.RunAsUser == nil
}

// BuildPasswdConfigMap returns the /etc/passwd and /etc/group mounted into a
// game that runs as defaultEggUID, or nil when the template names its own user.
//
// Egg images create their "container" user as 1000, and nothing in them knows
// 988, so a game that asks who it runs as (getpwuid) gets no answer. Most never
// ask; Valheim does, in PlayFab's logger, and segfaulted at every start. Java
// reads user.home the same way. Wings has this problem too and solves it the
// same way (its passwd option); these are its entries, with the home set to
// the data directory, which is also where HOME points.
func BuildPasswdConfigMap(s *models.Server, t *models.Template) *corev1.ConfigMap {
	if !runsAsEggUser(t) {
		return nil
	}
	home := t.DataPath
	// A colon or a line break would add fields or entries. The data path can't
	// hold one in practice, but it is set by whoever edits templates.
	if home == "" || strings.ContainsAny(home, ":\r\n") {
		home = "/home/container"
	}
	uid := strconv.Itoa(defaultEggUID)
	return &corev1.ConfigMap{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
		ObjectMeta: metav1.ObjectMeta{Name: PasswdConfigMap, Namespace: s.Namespace, Labels: labelsFor(s)},
		Data: map[string]string{
			"passwd": "root:x:0:0::/root:/bin/sh\n" +
				"container:x:" + uid + ":" + uid + "::" + home + ":/bin/sh\n" +
				"nobody:x:65534:65534::/var/empty:/bin/sh\n",
			"group": "root:x:0:\n" +
				"container:x:" + uid + ":\n" +
				"nogroup:x:65534:\n",
		},
	}
}

// passwdMounts puts the passwd ConfigMap over the image's /etc/passwd and
// /etc/group, for a game that runs as defaultEggUID.
func passwdMounts(t *models.Template) []corev1.VolumeMount {
	if !runsAsEggUser(t) {
		return nil
	}
	return []corev1.VolumeMount{
		{Name: passwdVolume, MountPath: "/etc/passwd", SubPath: "passwd", ReadOnly: true},
		{Name: passwdVolume, MountPath: "/etc/group", SubPath: "group", ReadOnly: true},
	}
}

func passwdVolumes(t *models.Template) []corev1.Volume {
	if !runsAsEggUser(t) {
		return nil
	}
	return []corev1.Volume{{
		Name: passwdVolume,
		VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
			LocalObjectReference: corev1.LocalObjectReference{Name: PasswdConfigMap},
		}},
	}}
}

func buildPodSecurityContext(t *models.Template) *corev1.PodSecurityContext {
	sc := &corev1.PodSecurityContext{
		SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
	}
	// A template that declares no user (imported eggs) would otherwise run as the
	// image's default user — root for most egg images. Default to a non-root uid
	// and chown the volume to it via fsGroup. Built-in templates set RunAsUser, so
	// they keep their own context.
	if runsAsEggUser(t) {
		def := int64(defaultEggUID)
		yes := true
		sc.RunAsUser, sc.RunAsGroup, sc.FSGroup = &def, &def, &def
		sc.RunAsNonRoot = &yes
		return sc
	}
	sc.RunAsUser = t.SecurityContext.RunAsUser
	if t.SecurityContext.FSGroup != nil {
		sc.FSGroup = t.SecurityContext.FSGroup
	}
	if t.SecurityContext.RunAsGroup != nil {
		sc.RunAsGroup = t.SecurityContext.RunAsGroup
	}
	if t.SecurityContext.RunAsNonRoot != nil {
		sc.RunAsNonRoot = t.SecurityContext.RunAsNonRoot
	}
	return sc
}

func buildContainerSecurityContext(t *models.Template) *corev1.SecurityContext {
	no := false
	return &corev1.SecurityContext{
		AllowPrivilegeEscalation: &no,
		Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
	}
}

// installMountPath is where the data volume is mounted during install, matching
// the Pterodactyl egg convention so imported install scripts work unchanged.
const installMountPath = "/mnt/server"

// installInitContainers runs a template's install script once (egg
// scripts.installation), populating the data volume before the main container
// starts. A marker file makes it a no-op on every subsequent start.
// configRenderInitContainers returns the copy + render init containers that
// apply a template's config.files. The render step uses the game image (s.Image)
// and the same env as the main container, so ${VAR} (including secret env via
// secretKeyRef) resolves and files are written as the server's user.
// eulaSpec renders eula.txt=true when the template declares the "eula" egg
// feature and the user accepted it; otherwise nothing is written (so the server
// keeps asking for acceptance). Mirrors Pterodactyl's eula feature, where the
// daemon writes the file once the user accepts — without modifying the egg.
func eulaSpec(s *models.Server, t *models.Template) []configfile.Spec {
	if !t.HasFeature("eula") || !s.EULAAccepted {
		return nil
	}
	return []configfile.Spec{{Path: "eula.txt", Parser: "properties", Find: map[string]string{"eula": "true"}}}
}

// needsConfigRender reports whether the startup config-render init container is
// needed: the template has config.files to render, or an egg feature (eula) that
// renders a file once accepted.
func needsConfigRender(s *models.Server, t *models.Template) bool {
	return len(t.ConfigFiles) > 0 || len(eulaSpec(s, t)) > 0
}

func configRenderInitContainers(s *models.Server, t *models.Template, systemImage string, secretKeys []string, dataPath string) []corev1.Container {
	primary := primaryPort(s, t)
	specs := make([]configfile.Spec, 0, len(t.ConfigFiles)+1)
	for _, cf := range t.ConfigFiles {
		find := make(map[string]string, len(cf.Find))
		for k, v := range cf.Find {
			find[k] = toShellTemplate(v, primary)
		}
		specs = append(specs, configfile.Spec{Path: cf.Path, Parser: string(cf.Parser), Find: find})
	}
	specs = append(specs, eulaSpec(s, t)...)
	blob, _ := json.Marshal(specs)

	renderEnv := homeEnv(append(gameEnv(s, t, secretKeys),
		corev1.EnvVar{Name: "QUETZAL_DATA_PATH", Value: dataPath},
		corev1.EnvVar{Name: "QUETZAL_CONFIG_FILES", Value: string(blob)},
	), dataPath)
	sc := buildContainerSecurityContext(t)
	return []corev1.Container{
		{
			Name:            RenderCopyContainer,
			Image:           systemImage,
			ImagePullPolicy: systemPullPolicy(systemImage),
			Command:         []string{configRenderBinary},
			Env:             []corev1.EnvVar{{Name: "QUETZAL_INSTALL_TO", Value: renderBinPath}},
			VolumeMounts:    []corev1.VolumeMount{{Name: renderBinVolume, MountPath: renderBinMount}},
			Resources:       helperResources(),
			SecurityContext: sc,
		},
		{
			Name:            RenderConfigContainer,
			Image:           s.RunImage(s.Image),
			ImagePullPolicy: corev1.PullIfNotPresent,
			Command:         []string{renderBinPath},
			Env:             renderEnv,
			VolumeMounts: []corev1.VolumeMount{
				{Name: dataVolume, MountPath: dataPath},
				{Name: renderBinVolume, MountPath: renderBinMount, ReadOnly: true},
			},
			Resources:       helperResources(),
			SecurityContext: sc,
		},
	}
}

// ---- SFTP sidecar ----

const (
	// SFTPServiceName is the per-server NodePort Service exposing SFTP.
	SFTPServiceName = "server-sftp"
	// SFTPPortName is the node-port pool allocation key for the SFTP port.
	SFTPPortName = "sftp"
	// SFTPPort is the in-pod port the SFTP sidecar listens on.
	SFTPPort int32 = 2022
	// SFTPHostKeySecret holds the (stable) SSH host private key.
	SFTPHostKeySecret = "quetzal-sftp-host"
	// SFTPHostKeyField is the key within that Secret.
	SFTPHostKeyField = "host_key"
	// SFTPAuthKeysConfigMap holds the authorized_keys for the server.
	SFTPAuthKeysConfigMap = "quetzal-sftp-authorized"
	// SFTPAuthKeysField is the key within that ConfigMap.
	SFTPAuthKeysField = "authorized_keys"

	sftpBinPath    = "/quetzal-bin/sftp"
	sftpHostKeyVol = "sftp-hostkey"
	sftpAuthKeyVol = "sftp-authkeys"
	sftpSecretDir  = "/quetzal-sftp"
)

// sftpCopyInitContainer installs the sftp binary from the Quetzal image onto the
// shared bin volume (so the sidecar can run it from the game image).
func sftpCopyInitContainer(systemImage string, t *models.Template) corev1.Container {
	return corev1.Container{
		Name:            "sftp-copy",
		Image:           systemImage,
		ImagePullPolicy: systemPullPolicy(systemImage),
		Command:         []string{"/usr/local/bin/quetzal-sftp"},
		Env:             []corev1.EnvVar{{Name: "QUETZAL_INSTALL_TO", Value: sftpBinPath}},
		VolumeMounts:    []corev1.VolumeMount{{Name: renderBinVolume, MountPath: renderBinMount}},
		Resources:       helperResources(),
		SecurityContext: buildContainerSecurityContext(t),
	}
}

// sftpSidecar runs the SFTP server from the game image (same user as the server)
// against the data volume, with the host key and authorized_keys mounted. It
// takes the tag rather than the game's pinned digest: the data manager runs
// whether the game does or not, and a pin that moves on a start would replace
// it, and the file manager with it, under whoever is using them. What it runs
// is Quetzal's own binary, copied in.
func sftpSidecar(s *models.Server, t *models.Template, dataPath string) corev1.Container {
	return corev1.Container{
		Name:            "sftp",
		Image:           s.Image,
		ImagePullPolicy: corev1.PullIfNotPresent,
		Command:         []string{sftpBinPath},
		Env: []corev1.EnvVar{
			{Name: "QUETZAL_SFTP_ADDR", Value: fmt.Sprintf(":%d", SFTPPort)},
			{Name: "QUETZAL_DATA_PATH", Value: dataPath},
			{Name: "QUETZAL_SFTP_HOST_KEY", Value: sftpSecretDir + "/hostkey/" + SFTPHostKeyField},
			{Name: "QUETZAL_SFTP_AUTHORIZED_KEYS", Value: sftpSecretDir + "/auth/" + SFTPAuthKeysField},
			{Name: "HOME", Value: dataPath},
			// Collect garbage before the limit below is reached.
			{Name: "GOMEMLIMIT", Value: "96MiB"},
		},
		Ports: []corev1.ContainerPort{{Name: "sftp", ContainerPort: SFTPPort, Protocol: corev1.ProtocolTCP}},
		VolumeMounts: []corev1.VolumeMount{
			{Name: dataVolume, MountPath: dataPath},
			{Name: renderBinVolume, MountPath: renderBinMount, ReadOnly: true},
			{Name: sftpHostKeyVol, MountPath: sftpSecretDir + "/hostkey", ReadOnly: true},
			{Name: sftpAuthKeyVol, MountPath: sftpSecretDir + "/auth", ReadOnly: true},
		},
		// Gate pod readiness on the listener actually being bound.
		ReadinessProbe: &corev1.Probe{
			ProbeHandler: corev1.ProbeHandler{
				TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromInt32(SFTPPort)},
			},
			PeriodSeconds:    10,
			FailureThreshold: 3,
		},
		Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("10m"),
				corev1.ResourceMemory: resource.MustParse("16Mi"),
			},
			Limits: corev1.ResourceList{
				corev1.ResourceCPU: resource.MustParse("1"), // some 100 MB/s of transfers
				// Above what sshd's limits (internal/sshd/limits.go) add up to.
				corev1.ResourceMemory: resource.MustParse("128Mi"),
			},
		},
		SecurityContext: buildContainerSecurityContext(t),
	}
}

func sftpVolumes() []corev1.Volume {
	return []corev1.Volume{
		{
			Name:         sftpHostKeyVol,
			VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: SFTPHostKeySecret}},
		},
		{
			Name: sftpAuthKeyVol,
			VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
				LocalObjectReference: corev1.LocalObjectReference{Name: SFTPAuthKeysConfigMap},
			}},
		},
	}
}

// BuildSFTPService is the NodePort Service exposing a server's SFTP sidecar,
// which runs in the always-on data-manager pod (so SFTP works whether the game
// is running or stopped). nodePort is drawn from Quetzal's node-port pool — the
// same pool as the game ports — so the two never collide; 0 lets Kubernetes pick.
func BuildSFTPService(s *models.Server, nodePort int32) *corev1.Service {
	sp := corev1.ServicePort{
		Name: "sftp", Port: SFTPPort, TargetPort: intstr.FromInt32(SFTPPort), Protocol: corev1.ProtocolTCP,
	}
	if nodePort > 0 {
		sp.NodePort = nodePort
	}
	return &corev1.Service{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Service"},
		ObjectMeta: metav1.ObjectMeta{Name: SFTPServiceName, Namespace: s.Namespace, Labels: labelsFor(s)},
		Spec: corev1.ServiceSpec{
			Type:     corev1.ServiceTypeNodePort,
			Selector: map[string]string{DataLabel: s.Slug},
			Ports:    []corev1.ServicePort{sp},
		},
	}
}

// BuildSFTPAuthKeysConfigMap renders authorized_keys from the given public keys.
func BuildSFTPAuthKeysConfigMap(s *models.Server, keys []string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
		ObjectMeta: metav1.ObjectMeta{Name: SFTPAuthKeysConfigMap, Namespace: s.Namespace, Labels: labelsFor(s)},
		Data:       map[string]string{SFTPAuthKeysField: strings.Join(keys, "\n") + "\n"},
	}
}

// primaryPort returns the server's primary port (or first, or 0).
func primaryPort(s *models.Server, t *models.Template) int32 {
	ports := serverPorts(s, t)
	for _, p := range ports {
		if p.Primary {
			return p.Port
		}
	}
	if len(ports) > 0 {
		return ports[0].Port
	}
	return 0
}

// pbVarRe matches a {{...}} placeholder in an egg config.files value.
var pbVarRe = regexp.MustCompile(`{{\s*([^}]+?)\s*}}`)

// toShellTemplate converts an egg config.files value's placeholders into a form
// the renderer expands against the container env: env references become ${VAR}
// (so secrets resolve at runtime, not baked into the spec) and the default port
// is substituted literally. Unknown placeholders are left untouched.
func toShellTemplate(v string, primary int32) string {
	return translatePlaceholders(v, strconv.Itoa(int(primary)))
}

// startupShell is the startup command in shell form. The port is left to the
// SERVER_PORT the container is given rather than written in: unlike a config
// file, this string is expanded by a shell at start, so it can follow the env.
func startupShell(startup string) string {
	return translatePlaceholders(startup, "${SERVER_PORT}")
}

// translatePlaceholders rewrites Wings' {{...}} placeholders into their shell
// form, for config.files values and the startup command alike. They used to be
// two tables: config.files understood the dotted forms and the startup only
// {{NAME}}, so the same egg meant different things depending on where it said
// it. port is what {{server.build.default.port}} becomes. A placeholder it does
// not know, or one whose variable name is not a valid identifier, is left as
// written rather than turned into shell that would not parse.
func translatePlaceholders(v, port string) string {
	return pbVarRe.ReplaceAllStringFunc(v, func(m string) string {
		inner := strings.TrimSpace(pbVarRe.FindStringSubmatch(m)[1])
		envRef := func(name string) string {
			if !identRe.MatchString(name) {
				return m
			}
			return "${" + name + "}"
		}
		switch {
		// Wings resolves these against the server's configuration, where the
		// port lives under allocations.default; server.build.default.* is the
		// legacy alias Pterodactyl eggs use, and Pelican's eggs the real path.
		case inner == "server.build.default.port", inner == "server.allocations.default.port":
			return port
		case inner == "server.build.default.ip", inner == "server.allocations.default.ip", inner == "config.docker.interface":
			// The bind address. Wings substitutes its Docker bridge interface here;
			// in Kubernetes each server has its own pod IP and a dedicated Service,
			// so binding to all interfaces is correct (and writing the literal
			// placeholder, as before, broke proxies like Waterfall/Travertine).
			return "0.0.0.0"
		case inner == "server.build.memory", inner == "server.build.memory_limit":
			return "${SERVER_MEMORY}"
		case strings.HasPrefix(inner, "server.build.env."):
			return envRef(strings.TrimPrefix(inner, "server.build.env."))
		case strings.HasPrefix(inner, "server.environment."):
			// Pelican's path to the same variables: its server configuration
			// keeps them under environment, where Pterodactyl had build.env.
			return envRef(strings.TrimPrefix(inner, "server.environment."))
		case strings.HasPrefix(inner, "env."):
			return envRef(strings.TrimPrefix(inner, "env."))
		case identRe.MatchString(inner):
			return "${" + inner + "}"
		default:
			return m
		}
	})
}

var identRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// buildInstallScript wraps a template's install script with the
// generation-marker logic: skip when the marker already records the current
// generation; treat a legacy/empty marker (generation 0) as installed so
// upgrading never re-runs install on existing servers; on a generation mismatch
// (reinstall) optionally wipe the volume, run the script, then record the new
// generation. QUETZAL_INSTALL_GEN / QUETZAL_INSTALL_WIPE are passed as env.
// buildInstallScript is the guard around an egg's install script: run it once
// per generation, take its status, and record the install only if it succeeded.
//
// Its exit status used to be whatever the marker write returned, and then
// whatever the chown appended after it returned -- which ends in `|| true`. So
// the script's own status never reached Kubernetes: an install could not fail.
// Worse, the marker was written either way, so a script that fell over halfway
// was recorded as installed and skipped on every subsequent start, leaving the
// server broken with no retry and nothing saying why.
//
// The egg's script runs as its own process rather than inlined here, and that is
// the whole point of the indirection. Inlined, a top-level `exit` in the egg --
// including a bare `exit`, which yields the status of the previous command and
// so is usually 0 -- ended this guard too, skipping the marker write and the
// ownership handover after it. The install then re-ran on every single start
// (re-downloading everything, for the eggs where that is hours) and the data
// stayed root-owned. Wings has never had this problem because it never inlines
// either: it writes the script to /mnt/install/install.sh and runs it as
// `entrypoint /mnt/install/install.sh`, then reads the container's status.
//
// Running it as a child also gets the non-zero paths their explanation back:
// fifteen of the forty-seven eggs seeded here `exit 1` on an error branch, and
// every one of them used to jump straight over the message below.
//
// What this cannot fix is a script that fails in the middle and still exits 0:
// egg scripts do not set -e, and forcing it would break the many that step over
// a failing command on purpose (an `apk add` that does not apply to the image,
// say). That one is the egg's to get right, and the install log is where it
// shows.
func buildInstallScript(mount string) string {
	return installGuard(mount, fmt.Sprintf(`  rm -rf "%[1]s/"* "%[1]s/".[!.]* 2>/dev/null || true
`, mount))
}

// buildCleanInstallScript is buildInstallScript for a clean reinstall, whose
// wipe spares the paths QUETZAL_INSTALL_KEEP lists. Only a server with one
// pending is given it: every other pod keeps the rendering it had, and is not
// restarted by the release that brought this one.
func buildCleanInstallScript(mount string) string {
	return installGuard(mount, strings.ReplaceAll(keepingWipe, "@MOUNT@", mount))
}

// installGuard is the script buildInstallScript describes, with wipe as the
// body of its wipe step.
func installGuard(mount, wipe string) string {
	return fmt.Sprintf(`marker="%[1]s/.quetzal-installed"
if [ -f "$marker" ]; then
  cur="$(cat "$marker" 2>/dev/null)"
  [ "$cur" = "$QUETZAL_INSTALL_GEN" ] && exit 0
  { [ "$QUETZAL_INSTALL_GEN" = "0" ] || [ -z "$QUETZAL_INSTALL_GEN" ]; } && exit 0
fi
if [ "$QUETZAL_INSTALL_WIPE" = "1" ]; then
%[2]sfi
_qz_egg_sh=${QUETZAL_INSTALL_RESOLVED_SHELL:-sh}
"$_qz_egg_sh" -c "$QUETZAL_INSTALL_USER_SCRIPT"
_qz_rc=$?
if [ "$_qz_rc" -ne 0 ]; then
  echo "quetzal: the install script exited with status $_qz_rc; the server is not marked installed, so it will run again on the next start" >&2
  exit "$_qz_rc"
fi
printf '%%s' "$QUETZAL_INSTALL_GEN" > "$marker"
`, mount, wipe)
}

// keepingWipe empties the volume but for the paths QUETZAL_INSTALL_KEEP lists,
// one per line, each a shell pattern matched from the volume's root.
//
// It deletes rather than moving the kept paths aside and back: a deletion done
// twice is the same deletion, so an install stopped halfway -- a node going
// down, the pod deleted -- picks up where it stopped on the next start, and
// nothing is ever left parked somewhere the server does not look. It walks
// down only into the directories that hold a kept path (keeping
// config/server.toml clears the rest of config/), and takes everything else
// whole. A symbolic link is never followed: one that leads to a kept path is
// kept as it is.
//
// The patterns are expanded with field splitting on newlines only, so a name
// with spaces stays one name; expansion never runs what it expands, so a
// pattern is a pattern and nothing more. Kept paths are compared with
// globbing off, as the names they are.
//
// A path to keep that matches nothing is said in the install log, where a
// mistyped world name shows. The subshell keeps the walk's cd, IFS and set -f
// to itself; it fails only when the volume cannot be entered, and then
// nothing has been deleted and the install does not run.
const keepingWipe = `  ( cd "@MOUNT@" || { echo "quetzal: cannot enter @MOUNT@ to clear it; nothing was deleted" >&2; exit 1; }
    _qz_nl='
'
    _qz_kept=
    set -f
    IFS=$_qz_nl
    for _qz_pat in $QUETZAL_INSTALL_KEEP; do
      set +f
      _qz_hit=
      for _qz_p in $_qz_pat; do
        case $_qz_p in .|..|*/.|*/..) continue ;; esac
        if [ -e "$_qz_p" ] || [ -L "$_qz_p" ]; then
          _qz_kept=$_qz_kept$_qz_nl$_qz_p
          _qz_hit=1
        fi
      done
      set -f
      [ -n "$_qz_hit" ] || printf "quetzal: clean reinstall: nothing matches '%s', so nothing is kept for it\n" "$_qz_pat" >&2
    done
    unset IFS
    set +f
    if [ -n "$_qz_kept" ]; then
      echo "quetzal: clean reinstall: deleting the server's files but these:" >&2
      set -f
      IFS=$_qz_nl
      for _qz_k in $_qz_kept; do printf '  %s\n' "$_qz_k" >&2; done
      unset IFS
      set +f
    else
      echo "quetzal: clean reinstall: none of the paths to keep exists, so all the server's files are deleted" >&2
    fi
    # _qz_state returns 0 for a kept path, 2 for a directory that holds one,
    # and 1 for anything else.
    _qz_state() {
      _qz_r=1
      set -f
      IFS=$_qz_nl
      for _qz_k in $_qz_kept; do
        if [ "$_qz_k" = "$1" ]; then _qz_r=0; break; fi
        case $_qz_k in "$1"/*) _qz_r=2 ;; esac
      done
      unset IFS
      set +f
      return $_qz_r
    }
    _qz_prune() {
      for _qz_e in "${1:+$1/}"* "${1:+$1/}".[!.]* "${1:+$1/}"..?*; do
        [ -e "$_qz_e" ] || [ -L "$_qz_e" ] || continue
        _qz_state "$_qz_e"
        case $? in
          0) ;;
          2) if [ -d "$_qz_e" ] && [ ! -L "$_qz_e" ]; then _qz_prune "$_qz_e"; fi ;;
          *) rm -rf -- "$_qz_e" ;;
        esac
      done
    }
    _qz_prune ""
    exit 0
  ) || exit $?
`

// normalizeScript strips the Windows line endings that Pterodactyl panel egg
// exports routinely carry. A stray \r breaks POSIX shells (`then\r` is not
// `then`, a bare \r line is a "not found" command).
func normalizeScript(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

// installTimeoutSeconds is how long a single install attempt may run before the
// watchdog stops it. It is deliberately far longer than any install should take
// -- a SteamCMD download of a large game (ARK and friends) legitimately runs for
// hours, and failing one of those would destroy real work to catch a hang. It
// matches the backup Job's deadline: the point past which something is wrong,
// not a budget to plan against.
const installTimeoutSeconds = 6 * 60 * 60

// installShellPicker runs the egg's install script under the interpreter the egg
// named, falling back to one the image actually has. The order is deliberate:
// bash before ash before sh, because egg scripts are written for bash or busybox
// and use constructs (`[ x == y ]`) that dash rejects, so the closest available
// shell is likelier to run the script than the most minimal one.
//
// The substitution is reported on stderr so it appears in the install log: a
// script that then fails on `apk: not found` has told the reader that the egg
// expects Alpine and its install image is not Alpine, which is the actual fault.
//
// It also runs the script under a watchdog rather than exec-ing it, because an
// install that hangs used to hang forever: an init container has no deadline of
// its own (ActiveDeadlineSeconds is a pod-level field, and this pod is the game
// server -- setting it there would kill healthy servers on a timer), so a curl
// to a blackholed host or an apt against a dead mirror left the server in
// Installing with nothing to distinguish it from one that was merely slow.
//
// Killing the script's shell is enough even though its own children survive the
// signal: PID 1 of the init container exits, and the kubelet tears the container
// down with everything in it. The flag file only decides the wording -- a script
// killed by the watchdog exits non-zero either way, so a /tmp that cannot be
// written costs the explanation, not the failure.
const installShellPicker = `for _qz_sh in "$QUETZAL_INSTALL_SHELL" bash ash sh; do
  [ -n "$_qz_sh" ] || continue
  if command -v "$_qz_sh" >/dev/null 2>&1; then
    if [ "$_qz_sh" != "$QUETZAL_INSTALL_SHELL" ]; then
      echo "quetzal: this egg asks for '$QUETZAL_INSTALL_SHELL', which its install image does not have; running with '$_qz_sh' instead" >&2
    fi
    # The wrapper runs the egg's script as its own process, so hand it the
    # interpreter resolved here -- otherwise it would fall back to sh and a
    # bash-only egg would break on syntax the picker had already worked around.
    QUETZAL_INSTALL_RESOLVED_SHELL="$_qz_sh"
    export QUETZAL_INSTALL_RESOLVED_SHELL
    _qz_flag=/tmp/.quetzal-install-timed-out
    rm -f "$_qz_flag" 2>/dev/null
    "$_qz_sh" -c "$QUETZAL_INSTALL_SCRIPT" &
    _qz_pid=$!
    # The watchdog polls instead of sleeping the whole deadline in one go, so it
    # leaves on its own once the script is done rather than outliving it; and its
    # output goes nowhere, so its sleep never holds the container's stdout open
    # after the install has finished writing to it.
    ( _qz_left=$QUETZAL_INSTALL_TIMEOUT
      while [ "$_qz_left" -gt 0 ]; do
        kill -0 "$_qz_pid" 2>/dev/null || exit 0
        sleep 5
        _qz_left=$((_qz_left - 5))
      done
      : > "$_qz_flag" 2>/dev/null
      kill -9 "$_qz_pid" 2>/dev/null ) >/dev/null 2>&1 &
    wait "$_qz_pid"
    _qz_rc=$?
    if [ -f "$_qz_flag" ]; then
      echo "quetzal: the install script was still running after $QUETZAL_INSTALL_TIMEOUT seconds and was stopped; the server is not marked installed, so it will run again on the next start" >&2
      [ "$_qz_rc" -eq 0 ] && _qz_rc=124
    fi
    exit "$_qz_rc"
  fi
done
echo "quetzal: no usable shell in this install image (tried '$QUETZAL_INSTALL_SHELL', bash, ash, sh)" >&2
exit 127`

// installImage is the image a template's install step runs in, "" when it has
// none.
func installImage(t *models.Template) string {
	if t.Install == nil || t.Install.Script == "" {
		return ""
	}
	if t.Install.Image == "" {
		return "alpine:3.24"
	}
	return t.Install.Image
}

func installInitContainers(s *models.Server, t *models.Template, secretKeys []string) []corev1.Container {
	image := installImage(t)
	if image == "" {
		return nil
	}
	image = s.RunImage(image)
	entrypoint := t.Install.Entrypoint
	if entrypoint == "" {
		entrypoint = "sh"
	}
	// A clean reinstall pending: the wipe spares what the server keeps. The
	// list goes to the install step only then, so no other pod changes.
	keep := s.InstallWipe && len(s.InstallKeep) > 0
	wrapped := buildInstallScript(installMountPath)
	if keep {
		wrapped = buildCleanInstallScript(installMountPath)
	}
	// Egg install scripts run as root under Wings: their installer images
	// (eclipse-temurin, ghcr.io/ptero-eggs/installers) `apt-get`/`apk add` build
	// dependencies, which non-root can't do. So run install as root, then hand the
	// populated volume to the runtime user by chowning it — the Wings model. The
	// chown is appended after buildInstallScript's marker write, so it runs only on
	// an actual install (the skip paths `exit 0` before reaching it), not on every
	// start. On local-path (where fsGroup is a no-op) this is what actually makes
	// the data readable by the non-root runtime.
	runUID := int64(defaultEggUID)
	if t.SecurityContext.RunAsUser != nil {
		runUID = *t.SecurityContext.RunAsUser
	}
	wrapped += fmt.Sprintf("\nchown -R %d:%d %q 2>/dev/null || true\n", runUID, runUID, installMountPath)

	wipe := "0"
	if s.InstallWipe {
		wipe = "1"
	}
	// The egg install script reads the server's variables (e.g. ${SERVER_JARFILE},
	// ${MINECRAFT_VERSION}) and the Wings globals (${SERVER_MEMORY}, ${SERVER_PORT})
	// just like Pterodactyl runs it. Pass the full resolved env plus install markers.
	// HOME = the install mount (the volume root during install): SteamCMD and other
	// installers write into ~ (e.g. ~/.steam), which must land on the data volume.
	env := append(append(gameEnv(s, t, secretKeys),
		corev1.EnvVar{Name: "QUETZAL_INSTALL_GEN", Value: strconv.Itoa(s.InstallGeneration)},
		corev1.EnvVar{Name: "QUETZAL_INSTALL_WIPE", Value: wipe},
	), corev1.EnvVar{Name: "HOME", Value: installMountPath})
	if keep {
		// .quetzalignore is Quetzal's own control file, not something the pack
		// shipped: a clean reinstall that deleted it changed what the server's
		// backups hold without saying so, and nobody would see that until a
		// restore came up short. It is spared whatever the list says; a wipe
		// with no list still takes it, since that resets the server on purpose.
		spared := slices.Clone(s.InstallKeep)
		if !slices.Contains(spared, models.IgnoreFile) {
			spared = append(spared, models.IgnoreFile)
		}
		env = append(env, corev1.EnvVar{Name: "QUETZAL_INSTALL_KEEP", Value: strings.Join(spared, "\n")})
	}
	rootUID := int64(0)
	no := false
	yes := true
	// The interpreter and the script travel as environment, and the container
	// runs /bin/sh (present in every image that has a package manager) which
	// execs the one the egg asked for. Naming the egg's interpreter directly in
	// Command means an egg that asks for an interpreter its own install image
	// does not carry -- and they exist: pairing "ash" with a Debian image is a
	// common egg mistake -- fails before any process runs, as an exit 128 from
	// runc that mentions neither the egg nor the install. Now the mismatch is a
	// line in the install log, and a script that can still run, runs.
	env = append(env,
		corev1.EnvVar{Name: "QUETZAL_INSTALL_SHELL", Value: entrypoint},
		corev1.EnvVar{Name: "QUETZAL_INSTALL_SCRIPT", Value: wrapped},
		// The egg's own script, travelling separately so the guard can run it as
		// a child rather than inlining it. See buildInstallScript.
		corev1.EnvVar{Name: "QUETZAL_INSTALL_USER_SCRIPT", Value: normalizeScript(t.Install.Script)},
		corev1.EnvVar{Name: "QUETZAL_INSTALL_TIMEOUT", Value: strconv.Itoa(installTimeoutSeconds)},
	)
	return []corev1.Container{{
		Name:            InstallContainer,
		Image:           image,
		ImagePullPolicy: corev1.PullIfNotPresent,
		Command:         []string{"/bin/sh", "-c", installShellPicker},
		Env:             literalEnv(env),
		VolumeMounts:    []corev1.VolumeMount{{Name: dataVolume, MountPath: installMountPath}},
		Resources:       withScratchLimit(installResources(s.Resources)),
		// Run as root even though the pod defaults to non-root: the container-level
		// settings override the pod's runAsNonRoot so apt/apk and writes to
		// root-owned paths in the installer image succeed.
		//
		// The package managers need most of the runtime's default capabilities --
		// dpkg postinst wants CHOWN, DAC_OVERRIDE, FOWNER, FSETID, SETUID/SETGID,
		// and SETFCAP for the packages that put capabilities on a binary (ping).
		// These four it never needs, and they are the ones worth taking away from
		// a script an egg author wrote: raw sockets (spoofing and sniffing the
		// node's network), device nodes, chroot, and writing the audit log.
		SecurityContext: &corev1.SecurityContext{
			RunAsUser:                &rootUID,
			RunAsNonRoot:             &no,
			AllowPrivilegeEscalation: &yes,
			Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{
				"NET_RAW", "MKNOD", "SYS_CHROOT", "AUDIT_WRITE",
			}},
		},
	}}
}

// startupBashWrapper runs the (already-substituted) startup command under bash
// when available, falling back to sh. Pterodactyl runs egg startup under bash and
// many eggs use bash-only syntax — `[[ ]]` (Forge), process substitution and
// `trap`/`wait` for graceful stop + log filtering (Valheim and most SteamCMD
// eggs) — which dash (/bin/sh) rejects ("[[: not found", "redirection
// unexpected"). The user command is passed as a positional arg ($0), so bash/sh
// parse it verbatim with no re-quoting.
const startupBashWrapper = `if command -v bash >/dev/null 2>&1; then exec bash -c "$0"; else exec sh -c "$0"; fi`

// startupCommand builds the container command from the server's startup string,
// substituting {{VAR}} with the shell ${VAR} so env values expand at runtime.
// Returns nil when no startup is defined (use the image entrypoint).
func startupCommand(s *models.Server, t *models.Template) []string {
	startup := serverStartup(s, t)
	if startup == "" {
		return nil
	}
	cmd := startupShell(startup)
	return []string{"/bin/sh", "-c", startupBashWrapper, cmd}
}

// serverStartup is the command a server's game runs: the one an administrator
// gave the server, or else its template's.
func serverStartup(s *models.Server, t *models.Template) string {
	if strings.TrimSpace(s.Startup) != "" {
		return s.Startup
	}
	return t.Startup
}

func protocol(p string) corev1.Protocol {
	if p == "UDP" {
		return corev1.ProtocolUDP
	}
	return corev1.ProtocolTCP
}

// NamespaceFor returns the conventional namespace name for a server slug.
func NamespaceFor(slug string) string {
	return fmt.Sprintf("quetzal-srv-%s", slug)
}
