package reconciler

import (
	"net"
	"slices"
	"strconv"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/lolozini/quetzal/internal/models"
)

func testServerAndTemplate() (*models.Server, *models.Template) {
	t := &models.Template{
		Slug:     "demo",
		Name:     "Demo",
		Startup:  "echo {{MSG}}; sleep 1",
		DataPath: "/data",
		Console:  models.ConsoleConfig{Type: models.ConsoleAttach},
		Ports:    []models.PortSpec{{Name: "game", Port: 25565, Protocol: "TCP", Primary: true}},
	}
	s := &models.Server{
		Slug:         "s1",
		Image:        "alpine:3.24",
		Namespace:    "quetzal-srv-s1",
		DesiredState: models.StateRunning,
		Resources:    models.Resources{Memory: "1Gi", CPU: "1"},
		Env:          map[string]string{"MSG": "hi"},
		Storage:      models.Storage{Type: models.StoragePVC, Size: "5Gi"},
		Ports:        t.Ports,
	}
	return s, t
}

func TestBuildDeployment(t *testing.T) {
	s, tmpl := testServerAndTemplate()
	dep := BuildDeployment(s, tmpl, "", nil)

	if dep.Spec.Replicas == nil || *dep.Spec.Replicas != 1 {
		t.Fatalf("replicas = %v, want 1", dep.Spec.Replicas)
	}
	c := dep.Spec.Template.Spec.Containers[0]
	if !c.Stdin {
		t.Errorf("container.Stdin must be true for console attach")
	}
	// Startup runs via a bash-preferring wrapper (falls back to sh); the resolved
	// command is passed as $0 so bash-only egg syntax works.
	if len(c.Command) != 4 || c.Command[0] != "/bin/sh" || c.Command[1] != "-c" {
		t.Fatalf("command = %v", c.Command)
	}
	if !strings.Contains(c.Command[2], "bash -c") {
		t.Errorf("startup wrapper should prefer bash, got %q", c.Command[2])
	}
	if c.Command[3] != "echo ${MSG}; sleep 1" {
		t.Errorf("startup cmd = %q, want the substituted startup", c.Command[3])
	}
	env := map[string]string{}
	for _, e := range c.Env {
		env[e.Name] = e.Value
	}
	if env["MSG"] != "hi" {
		t.Errorf("env = %+v, want MSG=hi", c.Env)
	}
	// Wings-injected globals imported eggs assume (memory in MiB, primary port,
	// bind IP). Without SERVER_MEMORY, `-Xmx{{SERVER_MEMORY}}M` expands to `-Xmx M`.
	if env["SERVER_MEMORY"] != "1024" { // 1Gi
		t.Errorf("SERVER_MEMORY = %q, want 1024", env["SERVER_MEMORY"])
	}
	if env["SERVER_PORT"] != "25565" {
		t.Errorf("SERVER_PORT = %q, want 25565", env["SERVER_PORT"])
	}
	if env["SERVER_IP"] != "0.0.0.0" {
		t.Errorf("SERVER_IP = %q, want 0.0.0.0", env["SERVER_IP"])
	}
	// HOME must be the data dir (Pterodactyl parity) so $HOME-relative lookups
	// (e.g. SteamCMD's ~/.steam/sdk64/steamclient.so) resolve onto the volume.
	if env["HOME"] != "/data" {
		t.Errorf("HOME = %q, want /data", env["HOME"])
	}
	if env["TZ"] != "UTC" {
		t.Errorf("TZ = %q, want UTC", env["TZ"])
	}
	// STARTUP is the resolved invocation in shell form (Wings exports it for
	// entrypoints that `eval "$STARTUP"`).
	if env["STARTUP"] != "echo ${MSG}; sleep 1" {
		t.Errorf("STARTUP = %q, want the shell-form startup", env["STARTUP"])
	}
	// The data volume, and the passwd that names the egg user (see
	// TestEggPodKnowsItsUser).
	if len(c.VolumeMounts) != 3 || c.VolumeMounts[0].MountPath != "/data" {
		t.Errorf("volumeMounts = %+v", c.VolumeMounts)
	}
	if c.SecurityContext == nil || c.SecurityContext.AllowPrivilegeEscalation == nil || *c.SecurityContext.AllowPrivilegeEscalation {
		t.Errorf("allowPrivilegeEscalation should be false")
	}

	// Stopped -> 0 replicas
	s.DesiredState = models.StateStopped
	if r := s.Replicas(); r != 0 {
		t.Errorf("stopped replicas = %d, want 0", r)
	}
}

func TestBuildDeploymentInstallInitContainer(t *testing.T) {
	s, tmpl := testServerAndTemplate()
	// No install -> no init container.
	if ics := BuildDeployment(s, tmpl, "", nil).Spec.Template.Spec.InitContainers; len(ics) != 0 {
		t.Fatalf("expected no init containers, got %d", len(ics))
	}
	// With an install script -> a marker-guarded init container mounting the data
	// volume at the egg convention path.
	tmpl.Install = &models.InstallScript{Image: "debian:slim", Script: "echo installing > /mnt/server/world.txt"}
	ics := BuildDeployment(s, tmpl, "", nil).Spec.Template.Spec.InitContainers
	if len(ics) != 1 || ics[0].Name != "install" {
		t.Fatalf("expected one install init container, got %+v", ics)
	}
	ic := ics[0]
	if ic.Image != "debian:slim" {
		t.Errorf("install image = %q", ic.Image)
	}
	// The guard carries the once-per-generation logic; the egg's own script
	// travels beside it so that its `exit` cannot end the guard.
	script := installScriptOf(ic)
	for _, want := range []string{".quetzal-installed", "QUETZAL_INSTALL_GEN", "QUETZAL_INSTALL_USER_SCRIPT"} {
		if !strings.Contains(script, want) {
			t.Errorf("install guard missing %q:\n%s", want, script)
		}
	}
	if egg := eggScriptOf(ic); egg != "echo installing > /mnt/server/world.txt" {
		t.Errorf("egg script = %q", egg)
	}
	// The install generation is passed as env so a bump (reinstall) re-runs it.
	var hasGen bool
	for _, e := range ic.Env {
		if e.Name == "QUETZAL_INSTALL_GEN" {
			hasGen = true
		}
	}
	if !hasGen {
		t.Errorf("install container missing QUETZAL_INSTALL_GEN env: %+v", ic.Env)
	}
	if ic.VolumeMounts[0].MountPath != "/mnt/server" || ic.VolumeMounts[0].Name != "data" {
		t.Errorf("install mount = %+v, want data at /mnt/server", ic.VolumeMounts[0])
	}

	// The egg install script needs the server's variables in env (e.g.
	// ${SERVER_JARFILE}); without them an egg's installer downloads nothing.
	s.Env = map[string]string{"SERVER_JARFILE": "server.jar"}
	ic = BuildDeployment(s, tmpl, "", nil).Spec.Template.Spec.InitContainers[0]
	var jar string
	for _, e := range ic.Env {
		if e.Name == "SERVER_JARFILE" {
			jar = e.Value
		}
	}
	if jar != "server.jar" {
		t.Errorf("install container missing the server's variables (SERVER_JARFILE), env=%+v", ic.Env)
	}
	// Install HOME is the install mount so installers writing to ~ (e.g. SteamCMD's
	// ~/.steam) land on the data volume.
	var home string
	for _, e := range ic.Env {
		if e.Name == "HOME" {
			home = e.Value
		}
	}
	if home != "/mnt/server" {
		t.Errorf("install HOME = %q, want /mnt/server", home)
	}
}

func TestInstallRunsAsRootAndChowns(t *testing.T) {
	s, tmpl := testServerAndTemplate()
	tmpl.Install = &models.InstallScript{Image: "debian:slim", Script: "apt-get update"}
	ic := BuildDeployment(s, tmpl, "", nil).Spec.Template.Spec.InitContainers[0]

	// Install must run as root (overriding the pod's non-root default) so installer
	// images can apt-get/apk and write root-owned paths.
	sc := ic.SecurityContext
	if sc == nil || sc.RunAsUser == nil || *sc.RunAsUser != 0 {
		t.Fatalf("install must run as root, got %+v", sc)
	}
	if sc.RunAsNonRoot == nil || *sc.RunAsNonRoot {
		t.Error("install container must set runAsNonRoot=false to override the pod default")
	}
	// ...then hand the volume to the runtime user (988) so the non-root game pod can
	// read it (fsGroup is a no-op on local-path).
	script := installScriptOf(ic)
	if !strings.Contains(script, "chown -R 988:988") {
		t.Errorf("install script should chown the data to the runtime uid:\n%s", script)
	}
}

// installScriptOf returns the egg script the install container will run. It
// travels as environment rather than in Command so a missing interpreter is a
// log line instead of a container that never starts.
func installScriptOf(c corev1.Container) string {
	for _, e := range c.Env {
		if e.Name == "QUETZAL_INSTALL_SCRIPT" {
			return e.Value
		}
	}
	return ""
}

// eggScriptOf returns the template's own install script, which travels separately
// from the guard that runs it.
func eggScriptOf(c corev1.Container) string {
	for _, e := range c.Env {
		if e.Name == "QUETZAL_INSTALL_USER_SCRIPT" {
			return e.Value
		}
	}
	return ""
}

func TestInstallChownsDeclaredUID(t *testing.T) {
	s, tmpl := testServerAndTemplate()
	uid := int64(1000)
	tmpl.SecurityContext = models.SecurityContext{RunAsUser: &uid}
	tmpl.Install = &models.InstallScript{Image: "debian:slim", Script: "true"}
	ic := BuildDeployment(s, tmpl, "", nil).Spec.Template.Spec.InitContainers[0]
	script := installScriptOf(ic)
	if !strings.Contains(script, "chown -R 1000:1000") {
		t.Errorf("install should chown to the template's declared uid:\n%s", script)
	}
}

func TestWingsEnvOmitsMemoryWhenUnlimited(t *testing.T) {
	s, tmpl := testServerAndTemplate()
	s.Resources.Memory = "" // unlimited
	for _, e := range wingsEnv(s, tmpl) {
		if e.Name == "SERVER_MEMORY" {
			t.Errorf("SERVER_MEMORY should be omitted when no limit is set, got %q", e.Value)
		}
	}
}

func TestIsConsoleStop(t *testing.T) {
	if !isConsoleStop("stop") || !isConsoleStop("end") {
		t.Error("plain console commands should be sent to stdin")
	}
	if isConsoleStop("^C") || isConsoleStop("") {
		t.Error("signal tokens and empty commands must not be written to stdin")
	}
}

func TestBuildPVCAndService(t *testing.T) {
	s, tmpl := testServerAndTemplate()
	pvc := BuildPVC(s)
	if pvc == nil {
		t.Fatal("expected PVC for pvc storage")
	}
	if got := pvc.Spec.Resources.Requests.Storage().String(); got != "5Gi" {
		t.Errorf("pvc size = %s, want 5Gi", got)
	}

	svc := BuildService(s, tmpl, false)
	if len(svc.Spec.Ports) != 1 || svc.Spec.Ports[0].Port != 25565 {
		t.Errorf("service ports = %+v", svc.Spec.Ports)
	}
}

func TestBuildServiceClusterIPDefault(t *testing.T) {
	s, tmpl := testServerAndTemplate()
	svc := BuildService(s, tmpl, false)
	if svc.Spec.Type != corev1.ServiceTypeClusterIP {
		t.Errorf("default type = %q, want ClusterIP", svc.Spec.Type)
	}
	if svc.Spec.ExternalTrafficPolicy != "" {
		t.Errorf("ClusterIP must not set externalTrafficPolicy, got %q", svc.Spec.ExternalTrafficPolicy)
	}
}

func TestBuildServiceNodePort(t *testing.T) {
	s, tmpl := testServerAndTemplate()
	s.Expose = models.Expose{Type: models.ExposeNodePort}
	s.Ports = []models.PortSpec{{Name: "game", Port: 25565, Protocol: "TCP", Primary: true, NodePort: 30123}}

	svc := BuildService(s, tmpl, false)
	if svc.Spec.Type != corev1.ServiceTypeNodePort {
		t.Fatalf("type = %q, want NodePort", svc.Spec.Type)
	}
	if svc.Spec.Ports[0].NodePort != 30123 {
		t.Errorf("nodePort = %d, want 30123", svc.Spec.Ports[0].NodePort)
	}
	// Defaults to preserving the client source IP for external exposure.
	if svc.Spec.ExternalTrafficPolicy != corev1.ServiceExternalTrafficPolicyLocal {
		t.Errorf("externalTrafficPolicy = %q, want Local", svc.Spec.ExternalTrafficPolicy)
	}
}

func TestBuildServiceLoadBalancerAnnotationsAndOptOut(t *testing.T) {
	s, tmpl := testServerAndTemplate()
	cluster := false
	s.Expose = models.Expose{
		Type:             models.ExposeLoadBalancer,
		Annotations:      map[string]string{"external-dns.alpha.kubernetes.io/hostname": "mc.example.com"},
		PreserveClientIP: &cluster,
	}
	svc := BuildService(s, tmpl, false)
	if svc.Spec.Type != corev1.ServiceTypeLoadBalancer {
		t.Fatalf("type = %q, want LoadBalancer", svc.Spec.Type)
	}
	if svc.Annotations["external-dns.alpha.kubernetes.io/hostname"] != "mc.example.com" {
		t.Errorf("annotations not propagated: %+v", svc.Annotations)
	}
	// PreserveClientIP=false opts out of externalTrafficPolicy: Local.
	if svc.Spec.ExternalTrafficPolicy != "" {
		t.Errorf("externalTrafficPolicy = %q, want unset (opted out)", svc.Spec.ExternalTrafficPolicy)
	}
}

func TestBuildNetworkPolicyBlocksMetadata(t *testing.T) {
	s, tmpl := testServerAndTemplate()
	np := BuildNetworkPolicy(s, tmpl, nil)

	// Selects the restricted (untrusted) workload pods by the netpol label.
	if np.Spec.PodSelector.MatchLabels[netpolLabel] != netpolRestricted {
		t.Errorf("podSelector = %+v, want %s=%s", np.Spec.PodSelector, netpolLabel, netpolRestricted)
	}
	// The game pod and data-manager carry that label; the activator does not (it
	// needs apiserver egress the restrictive policy would block).
	if BuildDeployment(s, tmpl, "", nil).Spec.Template.Labels[netpolLabel] != netpolRestricted {
		t.Error("game pod should carry the restricted netpol label")
	}
	if BuildDataDeployment(s, tmpl, "", 1).Spec.Template.Labels[netpolLabel] != netpolRestricted {
		t.Error("data-manager pod should carry the restricted netpol label")
	}
	if _, ok := BuildActivatorDeployment(s, tmpl, ActivatorParams{Image: "x", WakeURL: "u"}).Spec.Template.Labels[netpolLabel]; ok {
		t.Error("activator must NOT carry the restricted netpol label (it needs apiserver egress)")
	}
	if len(np.Spec.Ingress) != 1 || len(np.Spec.Ingress[0].Ports) != 1 {
		t.Fatalf("ingress = %+v", np.Spec.Ingress)
	}
	// Egress reaches the public internet and nothing else: the cluster network,
	// the node and the operator's LAN all live in private space, and so does the
	// metadata endpoint. Cilium happens to refuse cluster-internal traffic for a
	// CIDR rule whatever it says, but a CNI that reads 0.0.0.0/0 literally does
	// not, so the exclusions have to be in the policy.
	var internet *networkingv1.IPBlock
	for _, rule := range np.Spec.Egress {
		for _, peer := range rule.To {
			if peer.IPBlock != nil && peer.IPBlock.CIDR == "0.0.0.0/0" {
				internet = peer.IPBlock
			}
		}
	}
	if internet == nil {
		t.Fatalf("no internet egress rule: %+v", np.Spec.Egress)
	}
	blocked := func(addr string) bool {
		ip := net.ParseIP(addr)
		for _, ex := range internet.Except {
			if _, n, err := net.ParseCIDR(ex); err == nil && n.Contains(ip) {
				return true
			}
		}
		return false
	}
	for _, addr := range []string{
		"169.254.169.254", // cloud metadata
		"10.96.0.1",       // in-cluster API server / Services
		"10.0.0.5",        // another tenant's pod
		"192.168.1.13",    // the node, and the operator's LAN
		"172.20.4.4",      // pod CIDR on other distributions
		"100.64.1.1",      // CGNAT range some distributions use
		"127.0.0.1",
		"198.18.3.4", "240.0.0.9", "192.0.0.8", // pod CIDRs that are not RFC 1918
		"168.63.129.16", // Azure's host agent
	} {
		if !blocked(addr) {
			t.Errorf("egress reaches %s; except = %v", addr, internet.Except)
		}
	}
	if blocked("1.1.1.1") || blocked("140.82.121.4") {
		t.Errorf("egress no longer reaches the public internet; except = %v", internet.Except)
	}
}

// A server given a managed database has to reach it, and it lives in the very
// address space the rule above denies. Matching its namespace covers the
// Service in front of it: a ClusterIP is translated to the backing pod before
// policy is evaluated.
func TestBuildNetworkPolicyAllowsGrantedPeers(t *testing.T) {
	s, tmpl := testServerAndTemplate()
	np := BuildNetworkPolicy(s, tmpl, []EgressPeer{
		{Namespace: "quetzal-db-2"},
		{CIDR: "10.1.2.3/32"},
	})
	var gotNS, gotCIDR bool
	for _, rule := range np.Spec.Egress {
		for _, peer := range rule.To {
			if peer.NamespaceSelector != nil &&
				peer.NamespaceSelector.MatchLabels[corev1.LabelMetadataName] == "quetzal-db-2" {
				gotNS = true
			}
			if peer.IPBlock != nil && peer.IPBlock.CIDR == "10.1.2.3/32" {
				gotCIDR = true
			}
		}
	}
	if !gotNS {
		t.Error("a granted managed-database namespace is not reachable")
	}
	if !gotCIDR {
		t.Error("a granted private CIDR is not reachable")
	}
	// Granting one peer must not reopen the rest of the private space.
	if len(BuildNetworkPolicy(s, tmpl, nil).Spec.Egress) != 2 {
		t.Error("the default policy should carry exactly DNS + internet")
	}
}

func TestBuildDeploymentSecretEnv(t *testing.T) {
	s, tmpl := testServerAndTemplate()
	s.Env = map[string]string{"PUBLIC": "ok"}
	dep := BuildDeployment(s, tmpl, "", []string{"RCON_PASSWORD"})
	c := dep.Spec.Template.Spec.Containers[0]

	var public, secret *struct{}
	for _, e := range c.Env {
		switch e.Name {
		case "PUBLIC":
			if e.Value != "ok" || e.ValueFrom != nil {
				t.Errorf("PUBLIC should be a plain value, got %+v", e)
			}
			public = &struct{}{}
		case "RCON_PASSWORD":
			if e.Value != "" || e.ValueFrom == nil || e.ValueFrom.SecretKeyRef == nil {
				t.Errorf("RCON_PASSWORD should use secretKeyRef, got %+v", e)
			} else if e.ValueFrom.SecretKeyRef.Name != "server-env" {
				t.Errorf("secret name = %q, want server-env", e.ValueFrom.SecretKeyRef.Name)
			}
			secret = &struct{}{}
		}
	}
	if public == nil || secret == nil {
		t.Fatalf("missing env entries: %+v", c.Env)
	}
}

func TestBuildSecret(t *testing.T) {
	s, _ := testServerAndTemplate()
	if BuildSecret(s, nil) != nil {
		t.Error("no data -> nil secret")
	}
	sec := BuildSecret(s, map[string]string{"RCON_PASSWORD": "x"})
	if sec == nil || sec.Name != "server-env" || sec.StringData["RCON_PASSWORD"] != "x" {
		t.Errorf("unexpected secret: %+v", sec)
	}
}

func TestBuildNetworkPolicyPortlessDeniesIngress(t *testing.T) {
	s, tmpl := testServerAndTemplate()
	s.Ports = nil
	tmpl.Ports = nil
	np := BuildNetworkPolicy(s, tmpl, nil)
	if len(np.Spec.Ingress) != 0 {
		t.Errorf("portless server should have no ingress rules (deny-all), got %+v", np.Spec.Ingress)
	}
}

func TestBuildNetworkPolicyAllowsSFTPPort(t *testing.T) {
	s, tmpl := testServerAndTemplate()
	s.Ports = nil
	tmpl.Ports = nil // no game ports, so any ingress port is the SFTP one
	s.SFTP = models.SFTPConfig{Enabled: true}
	np := BuildNetworkPolicy(s, tmpl, nil)
	var sawSFTP bool
	for _, rule := range np.Spec.Ingress {
		for _, p := range rule.Ports {
			if p.Port != nil && p.Port.IntVal == SFTPPort {
				sawSFTP = true
			}
		}
	}
	if !sawSFTP {
		t.Errorf("expected an ingress rule allowing the SFTP port %d, got %+v", SFTPPort, np.Spec.Ingress)
	}
}

func TestEULARendering(t *testing.T) {
	s, tmpl := testServerAndTemplate()
	tmpl.ConfigFiles = nil // isolate: only the eula feature can trigger a render

	// No eula feature -> no eula spec, no config render.
	if len(eulaSpec(s, tmpl)) != 0 || needsConfigRender(s, tmpl) {
		t.Error("no eula feature -> nothing to render")
	}

	tmpl.Features = []string{"eula"}
	// Feature present but not accepted -> still nothing (server keeps asking).
	if len(eulaSpec(s, tmpl)) != 0 || needsConfigRender(s, tmpl) {
		t.Error("eula not accepted -> nothing rendered")
	}

	// Accepted -> render eula.txt=true and the render init runs (even with no
	// config.files) when a system image is configured.
	s.EULAAccepted = true
	spec := eulaSpec(s, tmpl)
	if len(spec) != 1 || spec[0].Path != "eula.txt" || spec[0].Find["eula"] != "true" {
		t.Fatalf("eulaSpec = %+v, want eula.txt eula=true", spec)
	}
	if !needsConfigRender(s, tmpl) {
		t.Error("accepted eula should require a config render")
	}
	var hasRender bool
	for _, ic := range BuildDeployment(s, tmpl, "quetzal:test", nil).Spec.Template.Spec.InitContainers {
		if ic.Name == "render-config" {
			hasRender = true
		}
	}
	if !hasRender {
		t.Error("accepted eula + system image should add the config-render init container")
	}
}

func TestPodSecurityContextDefaultsNonRoot(t *testing.T) {
	_, tmpl := testServerAndTemplate()
	// A template with a declared user keeps it (built-in templates).
	declared := int64(1000)
	tmpl.SecurityContext = models.SecurityContext{RunAsUser: &declared}
	if sc := buildPodSecurityContext(tmpl); sc.RunAsUser == nil || *sc.RunAsUser != 1000 {
		t.Errorf("declared runAsUser should be kept, got %+v", sc.RunAsUser)
	}
	// An imported egg declares no securityContext -> default to non-root 988 with
	// fsGroup so the volume is writable (it must not run as root).
	tmpl.SecurityContext = models.SecurityContext{}
	sc := buildPodSecurityContext(tmpl)
	if sc.RunAsUser == nil || *sc.RunAsUser != defaultEggUID {
		t.Errorf("default runAsUser = %v, want %d", sc.RunAsUser, defaultEggUID)
	}
	if sc.FSGroup == nil || *sc.FSGroup != defaultEggUID {
		t.Errorf("default fsGroup = %v, want %d", sc.FSGroup, defaultEggUID)
	}
	if sc.RunAsNonRoot == nil || !*sc.RunAsNonRoot {
		t.Error("default must set runAsNonRoot")
	}
}

func TestBuildDeploymentWorkingDir(t *testing.T) {
	s, tmpl := testServerAndTemplate()
	tmpl.DataPath = "/data"
	c := BuildDeployment(s, tmpl, "", nil).Spec.Template.Spec.Containers[0]
	// Egg startup commands use paths relative to the data dir (e.g. `-jar
	// server.jar`), so the game container must run there.
	if c.WorkingDir != "/data" {
		t.Errorf("game container WorkingDir = %q, want /data", c.WorkingDir)
	}
}

func TestBuildInstallScriptStripsCRLF(t *testing.T) {
	// A template stored with CRLF (imported before normalization) must still run:
	// \r is stripped so POSIX shells don't choke on `then\r`. The script now
	// travels to the container in its own variable, so that is where to look.
	s, tmpl := testServerAndTemplate()
	tmpl.Install = &models.InstallScript{
		Image:  "alpine:3.24",
		Script: "if [ -n \"$X\" ]; then\r\n echo hi\r\nfi\r\n",
	}
	var got string
	for _, e := range installInitContainers(s, tmpl, nil)[0].Env {
		if e.Name == "QUETZAL_INSTALL_USER_SCRIPT" {
			got = e.Value
		}
	}
	if got == "" {
		t.Fatal("the egg's script never reached the container")
	}
	if strings.Contains(got, "\r") {
		t.Errorf("install script still contains CR: %q", got)
	}
	if !strings.Contains(got, "echo hi") {
		t.Errorf("normalization mangled the script: %q", got)
	}
}

func TestBuildActivatorRunsAsNumericNonroot(t *testing.T) {
	s, tmpl := testServerAndTemplate()
	dep := BuildActivatorDeployment(s, tmpl, ActivatorParams{Image: "quetzal:test", WakeURL: "http://x/wake", Token: "tok"})
	sc := dep.Spec.Template.Spec.SecurityContext
	// The Quetzal distroless image has a non-numeric USER (nonroot); without a
	// numeric runAsUser the kubelet refuses the pod under runAsNonRoot.
	if sc == nil || sc.RunAsUser == nil || *sc.RunAsUser == 0 {
		t.Fatalf("activator must set a numeric non-zero runAsUser, got %+v", sc)
	}
	if sc.RunAsNonRoot == nil || !*sc.RunAsNonRoot {
		t.Error("activator should run as non-root")
	}
}

func TestBuildDataDeploymentDropsSFTPWhenSuspended(t *testing.T) {
	s, tmpl := testServerAndTemplate()
	s.SFTP = models.SFTPConfig{Enabled: true}
	s.DesiredState = models.StateSuspended
	dep := BuildDataDeployment(s, tmpl, "quetzal:test", 1)
	for _, c := range dep.Spec.Template.Spec.Containers {
		if c.Name == "sftp" {
			t.Error("a suspended server's data-manager must not run the sftp sidecar")
		}
	}
}

func TestBuildDeploymentDropsServiceAccountToken(t *testing.T) {
	s, tmpl := testServerAndTemplate()
	dep := BuildDeployment(s, tmpl, "", nil)
	got := dep.Spec.Template.Spec.AutomountServiceAccountToken
	if got == nil || *got {
		t.Errorf("AutomountServiceAccountToken = %v, want false (untrusted game code)", got)
	}
}

func TestBuildResourceQuotaCapsCountsNotCompute(t *testing.T) {
	s, _ := testServerAndTemplate()
	q := BuildResourceQuota(s)
	if q.Namespace != s.Namespace {
		t.Errorf("quota namespace = %q, want %q", q.Namespace, s.Namespace)
	}
	hard := q.Spec.Hard
	if _, ok := hard[corev1.ResourcePods]; !ok {
		t.Error("quota should cap pod count")
	}
	// Must NOT cap total CPU/memory: backup/restore Jobs share the namespace and
	// a tight compute quota would also force every pod to declare limits.
	for _, r := range []corev1.ResourceName{corev1.ResourceLimitsCPU, corev1.ResourceLimitsMemory, corev1.ResourceRequestsCPU, corev1.ResourceRequestsMemory} {
		if _, ok := hard[r]; ok {
			t.Errorf("quota must not cap compute resource %q", r)
		}
	}
}

func TestToShellTemplate(t *testing.T) {
	cases := map[string]string{
		"{{server.build.default.port}}":        "25565",
		"{{server.build.env.RCON_PASSWORD}}":   "${RCON_PASSWORD}",
		"{{ server.build.default.ip }}":        "0.0.0.0",
		"{{config.docker.interface}}":          "0.0.0.0", // Wings bridge IP -> bind-all in k8s
		"{{MOTD}}":                             "${MOTD}",
		"{{env.FOO}}":                          "${FOO}",
		"prefix-{{server.build.default.port}}": "prefix-25565",
		"{{unknown.thing}}":                    "{{unknown.thing}}", // left untouched
		"literal":                              "literal",
	}
	for in, want := range cases {
		if got := toShellTemplate(in, 25565); got != want {
			t.Errorf("toShellTemplate(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBuildDeploymentConfigFilesInitContainers(t *testing.T) {
	s, tmpl := testServerAndTemplate()
	tmpl.ConfigFiles = []models.ConfigFile{{
		Path:   "server.properties",
		Parser: "properties",
		Find: map[string]string{
			"server-port":   "{{server.build.default.port}}",
			"rcon.password": "{{server.build.env.RCON_PASSWORD}}",
			"motd":          "{{MOTD}}",
		},
	}}
	s.Env = map[string]string{"MOTD": "hi"}

	// Without a system image, no render init containers are added.
	if ics := BuildDeployment(s, tmpl, "", nil).Spec.Template.Spec.InitContainers; len(ics) != 0 {
		t.Fatalf("expected no init containers without a system image, got %d", len(ics))
	}

	dep := BuildDeployment(s, tmpl, "quetzal:test", []string{"RCON_PASSWORD"})
	ics := dep.Spec.Template.Spec.InitContainers
	var copyC, renderC *corev1.Container
	for i := range ics {
		switch ics[i].Name {
		case "render-copy":
			copyC = &ics[i]
		case "render-config":
			renderC = &ics[i]
		}
	}
	if copyC == nil || renderC == nil {
		t.Fatalf("expected render-copy and render-config init containers, got %+v", ics)
	}
	if copyC.Image != "quetzal:test" {
		t.Errorf("copy image = %q, want the system image", copyC.Image)
	}
	if renderC.Image != s.Image {
		t.Errorf("render image = %q, want the game image %q (correct file ownership)", renderC.Image, s.Image)
	}

	// The spec carries shell templates, never the secret value.
	var blob string
	for _, e := range renderC.Env {
		if e.Name == "QUETZAL_CONFIG_FILES" {
			blob = e.Value
		}
	}
	if !strings.Contains(blob, `"server-port":"25565"`) {
		t.Errorf("port not substituted in spec: %s", blob)
	}
	if !strings.Contains(blob, `"rcon.password":"${RCON_PASSWORD}"`) {
		t.Errorf("secret should be a ${VAR} template, not a value: %s", blob)
	}
	if !strings.Contains(blob, `"motd":"${MOTD}"`) {
		t.Errorf("env ref not converted: %s", blob)
	}

	// The secret reaches the renderer via secretKeyRef (resolves ${RCON_PASSWORD}).
	var hasSecretRef bool
	for _, e := range renderC.Env {
		if e.Name == "RCON_PASSWORD" && e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil {
			hasSecretRef = true
		}
	}
	if !hasSecretRef {
		t.Error("render-config should receive RCON_PASSWORD via secretKeyRef")
	}

	// The shared bin volume exists.
	var hasBinVol bool
	for _, v := range dep.Spec.Template.Spec.Volumes {
		if v.Name == renderBinVolume && v.EmptyDir != nil {
			hasBinVol = true
		}
	}
	if !hasBinVol {
		t.Error("expected the shared render-bin emptyDir volume")
	}
}

func TestBuildDeploymentGamePod(t *testing.T) {
	s, tmpl := testServerAndTemplate()
	s.SFTP = models.SFTPConfig{Enabled: true}

	// SFTP lives in the data-manager pod now, so the game pod never carries it.
	dep := BuildDeployment(s, tmpl, "quetzal:test", nil)
	for _, c := range dep.Spec.Template.Spec.Containers {
		if c.Name == "sftp" {
			t.Error("game pod must not carry the sftp sidecar (it's in the data-manager pod)")
		}
	}

	// The game pod is co-located with the data-manager pod via podAffinity so they
	// can share the ReadWriteOnce data volume on one node.
	aff := dep.Spec.Template.Spec.Affinity
	if aff == nil || aff.PodAffinity == nil || len(aff.PodAffinity.RequiredDuringSchedulingIgnoredDuringExecution) == 0 {
		t.Fatal("expected podAffinity to the data-manager pod")
	}
	term := aff.PodAffinity.RequiredDuringSchedulingIgnoredDuringExecution[0]
	if term.TopologyKey != "kubernetes.io/hostname" || term.LabelSelector.MatchLabels[DataLabel] != s.Slug {
		t.Errorf("podAffinity term = %+v, want same-host affinity to DataLabel=%s", term, s.Slug)
	}
}

func TestBuildDataDeployment(t *testing.T) {
	s, tmpl := testServerAndTemplate()

	dep := BuildDataDeployment(s, tmpl, "quetzal:test", 1)
	if dep.Name != DataDeployName || dep.Namespace != s.Namespace {
		t.Fatalf("name/ns = %s/%s", dep.Name, dep.Namespace)
	}
	if dep.Spec.Replicas == nil || *dep.Spec.Replicas != 1 {
		t.Errorf("replicas = %v, want 1", dep.Spec.Replicas)
	}
	pt := dep.Spec.Template
	// Must carry DataLabel and NOT ServerLabel (so the game Deployment never
	// adopts it and console/status code never mistakes it for the game container).
	if pt.Labels[DataLabel] != s.Slug {
		t.Errorf("data label = %q, want %q", pt.Labels[DataLabel], s.Slug)
	}
	if _, ok := pt.Labels[ServerLabel]; ok {
		t.Error("data-manager pod must not carry ServerLabel")
	}
	if dep.Spec.Selector.MatchLabels[DataLabel] != s.Slug {
		t.Errorf("selector = %v", dep.Spec.Selector.MatchLabels)
	}
	// Soft (preferred) co-location back to the game pod, so a data-manager-only
	// reschedule returns to the node holding the RWO volume (required would
	// deadlock against the game pod's required forward affinity).
	aff := pt.Spec.Affinity
	if aff == nil || aff.PodAffinity == nil || len(aff.PodAffinity.PreferredDuringSchedulingIgnoredDuringExecution) == 0 {
		t.Fatal("data-manager should prefer the game pod's node")
	}
	if aff.PodAffinity.PreferredDuringSchedulingIgnoredDuringExecution[0].PodAffinityTerm.LabelSelector.MatchLabels[ServerLabel] != s.Slug {
		t.Error("data-manager preferred affinity should target the game pod (ServerLabel)")
	}
	if len(aff.PodAffinity.RequiredDuringSchedulingIgnoredDuringExecution) != 0 {
		t.Error("data-manager reverse affinity must be preferred, not required (deadlock)")
	}
	if pt.Spec.AutomountServiceAccountToken == nil || *pt.Spec.AutomountServiceAccountToken {
		t.Error("service account token must not be automounted")
	}
	if len(pt.Spec.Containers) != 1 {
		t.Fatalf("containers = %d, want 1 (no sftp without it enabled)", len(pt.Spec.Containers))
	}
	c := pt.Spec.Containers[0]
	// Container name must match the workload so console.Exec targets it.
	if c.Name != WorkloadName {
		t.Errorf("container name = %q, want %q", c.Name, WorkloadName)
	}
	if c.Image != s.Image {
		t.Errorf("image = %q, want game image %q", c.Image, s.Image)
	}
	if len(c.Command) == 0 || c.Command[0] != "sleep" {
		t.Errorf("command = %v, want sleep keepalive", c.Command)
	}

	// The reconciler passes 0 replicas during a restore (exclusive volume access).
	if zero := BuildDataDeployment(s, tmpl, "quetzal:test", 0); zero.Spec.Replicas == nil || *zero.Spec.Replicas != 0 {
		t.Errorf("replicas = %v, want 0", zero.Spec.Replicas)
	}

	// With SFTP enabled + a system image: the sftp sidecar + copy init + volumes
	// live here (not in the game pod).
	s.SFTP = models.SFTPConfig{Enabled: true}
	sftpDep := BuildDataDeployment(s, tmpl, "quetzal:test", 1)
	var sidecar, copyInit bool
	for _, c := range sftpDep.Spec.Template.Spec.Containers {
		if c.Name == "sftp" {
			sidecar = true
			if c.Image != s.Image {
				t.Errorf("sftp image = %q, want game image %q", c.Image, s.Image)
			}
		}
	}
	for _, c := range sftpDep.Spec.Template.Spec.InitContainers {
		if c.Name == "sftp-copy" {
			copyInit = true
		}
	}
	if !sidecar || !copyInit {
		t.Fatalf("expected sftp sidecar (%v) and sftp-copy init (%v)", sidecar, copyInit)
	}
	vols := map[string]bool{}
	for _, v := range sftpDep.Spec.Template.Spec.Volumes {
		vols[v.Name] = true
	}
	for _, want := range []string{sftpHostKeyVol, sftpAuthKeyVol, renderBinVolume} {
		if !vols[want] {
			t.Errorf("missing volume %q", want)
		}
	}

	// Without a system image, no sftp sidecar even when enabled.
	for _, c := range BuildDataDeployment(s, tmpl, "", 1).Spec.Template.Spec.Containers {
		if c.Name == "sftp" {
			t.Error("no sftp sidecar expected without a system image")
		}
	}
}

func TestBuildSFTPServiceAndAuthKeys(t *testing.T) {
	s, _ := testServerAndTemplate()
	svc := BuildSFTPService(s, 31234)
	if svc.Spec.Type != corev1.ServiceTypeNodePort {
		t.Errorf("sftp service type = %v, want NodePort", svc.Spec.Type)
	}
	if len(svc.Spec.Ports) != 1 || svc.Spec.Ports[0].Port != SFTPPort {
		t.Errorf("sftp service ports = %+v", svc.Spec.Ports)
	}
	// The NodePort is the one allocated from Quetzal's pool (not k8s auto-assign).
	if svc.Spec.Ports[0].NodePort != 31234 {
		t.Errorf("sftp nodePort = %d, want 31234 (from the pool)", svc.Spec.Ports[0].NodePort)
	}
	// 0 leaves it to Kubernetes (fallback).
	if BuildSFTPService(s, 0).Spec.Ports[0].NodePort != 0 {
		t.Error("nodePort 0 should leave the field unset")
	}
	// SFTP runs in the data-manager pod, so the Service selects it by DataLabel.
	if svc.Spec.Selector[DataLabel] != s.Slug {
		t.Errorf("sftp service selector = %v, want DataLabel=%s", svc.Spec.Selector, s.Slug)
	}
	cm := BuildSFTPAuthKeysConfigMap(s, []string{"ssh-ed25519 AAAA alice", "ssh-ed25519 BBBB bob"})
	got := cm.Data[SFTPAuthKeysField]
	if !strings.Contains(got, "alice") || !strings.Contains(got, "bob") {
		t.Errorf("authorized_keys = %q", got)
	}
}

// The install container runs as root because egg scripts do apt/apk, and that is
// a deliberate, documented posture. It is not a reason to hand the script every
// capability the runtime happens to offer: these four are ones no package
// manager uses, and the first of them is what lets a compromised install script
// spoof and sniff on the node's network.
func TestInstallDropsTheCapabilitiesPackageManagersNeverUse(t *testing.T) {
	s, tmpl := testServerAndTemplate()
	tmpl.Install = &models.InstallScript{Image: "debian:slim", Script: "apt-get update"}
	ic := BuildDeployment(s, tmpl, "", nil).Spec.Template.Spec.InitContainers[0]

	sc := ic.SecurityContext
	if sc == nil || sc.Capabilities == nil {
		t.Fatal("install container declares no capabilities at all: it keeps the image default")
	}
	dropped := map[corev1.Capability]bool{}
	for _, c := range sc.Capabilities.Drop {
		dropped[c] = true
	}
	for _, want := range []corev1.Capability{"NET_RAW", "MKNOD", "SYS_CHROOT", "AUDIT_WRITE"} {
		if !dropped[want] {
			t.Errorf("install container keeps %s", want)
		}
	}
	// And it still keeps what dpkg needs, or every Debian-based egg breaks.
	for _, keep := range []corev1.Capability{"CHOWN", "DAC_OVERRIDE", "SETUID", "SETGID", "FOWNER", "SETFCAP"} {
		if dropped[keep] {
			t.Errorf("install container drops %s, which package managers need", keep)
		}
	}
	if len(sc.Capabilities.Add) != 0 {
		t.Errorf("install container adds capabilities: %v", sc.Capabilities.Add)
	}
	// Still root: dropping caps must not have quietly changed the posture.
	if sc.RunAsUser == nil || *sc.RunAsUser != 0 {
		t.Error("install container no longer runs as root")
	}
}

// A managed database must only accept connections from the tenants that hold a
// database on it, plus the control plane that provisions them. Before this, any
// pod able to route to the namespace could open 3306 — other tenants' servers
// and unrelated workloads sharing the cluster alike.
func TestManagedDBNetworkPolicyNamesOnlyItsTenants(t *testing.T) {
	h := &models.DatabaseHost{ID: 7, Name: "shared", Kind: models.DBHostManaged}
	np := BuildManagedDBNetworkPolicy(h, []string{"quetzal-srv-a", "quetzal-srv-b", "quetzal"})

	if np.Namespace != h.ManagedNamespace() {
		t.Errorf("policy namespace = %q, want the database's own", np.Namespace)
	}
	if len(np.Spec.Ingress) != 1 {
		t.Fatalf("want one ingress rule, got %d", len(np.Spec.Ingress))
	}
	rule := np.Spec.Ingress[0]
	// An empty From means "from anywhere" in NetworkPolicy — the one shape this
	// must never take.
	if len(rule.From) == 0 {
		t.Fatal("an ingress rule with no peers allows every source")
	}
	got := map[string]bool{}
	for _, p := range rule.From {
		if p.NamespaceSelector == nil {
			t.Errorf("peer %+v is not scoped to a namespace", p)
			continue
		}
		got[p.NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"]] = true
	}
	for _, want := range []string{"quetzal-srv-a", "quetzal-srv-b", "quetzal"} {
		if !got[want] {
			t.Errorf("%s should be allowed to reach the database", want)
		}
	}
	if len(got) != 3 {
		t.Errorf("peers = %v, want exactly the three named", got)
	}
	if len(rule.Ports) != 1 || rule.Ports[0].Port.IntVal != ManagedDBPort {
		t.Errorf("ports = %+v, want only %d", rule.Ports, ManagedDBPort)
	}
}

// A managed database opens no connections of its own, yet its egress was left
// open: a compromised MariaDB, or a plugin like FederatedX, could reach the
// cluster, the LAN and the internet from there. DNS was kept for its lookups of
// clients' names, and was a way out of its own (a tunnel through the resolver);
// it runs with --skip-name-resolve now, and nothing goes out.
func TestManagedDBNetworkPolicyDeniesAllEgress(t *testing.T) {
	h := &models.DatabaseHost{ID: 7, Name: "shared", Kind: models.DBHostManaged, Image: "mariadb:12.3", StorageSize: "1Gi", Namespace: "quetzal-db-7"}
	np := BuildManagedDBNetworkPolicy(h, []string{"quetzal"})

	hasEgress := false
	for _, pt := range np.Spec.PolicyTypes {
		hasEgress = hasEgress || pt == networkingv1.PolicyTypeEgress
	}
	if !hasEgress {
		t.Fatalf("policy types = %v: without Egress the database may connect anywhere", np.Spec.PolicyTypes)
	}
	if len(np.Spec.Egress) != 0 {
		t.Errorf("egress rules = %+v, want none", np.Spec.Egress)
	}

	objs, err := buildManagedDB(h, "pw", "inst")
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range objs {
		if d, ok := o.(*appsv1.Deployment); ok {
			if args := d.Spec.Template.Spec.Containers[0].Args; !slices.Contains(args, "--skip-name-resolve") {
				t.Errorf("args = %v: without --skip-name-resolve every login waits for a resolver it cannot reach", args)
			}
		}
	}
}

// A Minecraft template's activator is told the game's protocol and port, so
// only a player joining wakes the server; other games keep waking on any
// connection.
func TestBuildActivatorGatesMinecraftOnItsGamePort(t *testing.T) {
	env := func(s *models.Server, tmpl *models.Template) map[string]string {
		dep := BuildActivatorDeployment(s, tmpl, ActivatorParams{Image: "quetzal:test", WakeURL: "http://x/wake", Token: "tok"})
		out := map[string]string{}
		for _, e := range dep.Spec.Template.Spec.Containers[0].Env {
			out[e.Name] = e.Value
		}
		return out
	}

	s, tmpl := testServerAndTemplate()
	tmpl.Features = []string{"eula"}
	// Minecraft with its query enabled: 25565 on both protocols, plus RCON.
	s.Ports = []models.PortSpec{
		{Name: "p25565-udp", Port: 25565, Protocol: "UDP", Primary: true},
		{Name: "p25565-tcp", Port: 25565, Protocol: "TCP"},
		{Name: "rcon", Port: 25575, Protocol: "TCP"},
	}
	e := env(s, tmpl)
	if e["QUETZAL_WAKE_PROTOCOL"] != models.WakeMinecraft || e["QUETZAL_GAME_PORT"] != "25565" {
		t.Errorf("eula template: protocol %q port %q, want minecraft on 25565", e["QUETZAL_WAKE_PROTOCOL"], e["QUETZAL_GAME_PORT"])
	}

	// An admin can turn it off for a template, or on for one without the feature.
	tmpl.WakeProtocol = models.WakeAnyConnection
	if e := env(s, tmpl); e["QUETZAL_WAKE_PROTOCOL"] != "" {
		t.Errorf("wakeProtocol any still gates on %q", e["QUETZAL_WAKE_PROTOCOL"])
	}
	tmpl.Features, tmpl.WakeProtocol = nil, models.WakeMinecraft
	if e := env(s, tmpl); e["QUETZAL_GAME_PORT"] != "25565" {
		t.Errorf("wakeProtocol minecraft: port %q", e["QUETZAL_GAME_PORT"])
	}

	// A game without the feature, and Bedrock (UDP only), wake on any connection.
	s2, other := testServerAndTemplate()
	if e := env(s2, other); e["QUETZAL_WAKE_PROTOCOL"] != "" {
		t.Errorf("another game gates on %q", e["QUETZAL_WAKE_PROTOCOL"])
	}
	s2.Ports = []models.PortSpec{{Name: "game", Port: 19132, Protocol: "UDP", Primary: true}}
	other.Features = []string{"eula"}
	if e := env(s2, other); e["QUETZAL_GAME_PORT"] != "" {
		t.Errorf("a UDP-only server got game port %q", e["QUETZAL_GAME_PORT"])
	}
}

// The helpers run the Quetzal image. Pinned to IfNotPresent, a node kept the
// first "latest" it pulled, and ran an old activator or config render against a
// newer controller. They now follow Kubernetes' own default for the reference.
func TestSystemPullPolicy(t *testing.T) {
	for image, want := range map[string]corev1.PullPolicy{
		"ghcr.io/lolozini/quetzal:latest":                        corev1.PullAlways,
		"ghcr.io/lolozini/quetzal":                               corev1.PullAlways,
		"registry.local:5000/quetzal":                            corev1.PullAlways,
		"registry.local:5000/quetzal:v0.2.0":                     corev1.PullIfNotPresent,
		"ghcr.io/lolozini/quetzal:v0.2.0":                        corev1.PullIfNotPresent,
		"ghcr.io/lolozini/quetzal@sha256:0123456789abcdef":       corev1.PullIfNotPresent,
		"ghcr.io/lolozini/quetzal:latest@sha256:0123456789abcde": corev1.PullIfNotPresent,
	} {
		if got := systemPullPolicy(image); got != want {
			t.Errorf("%s: %s, want %s", image, got, want)
		}
	}

	s, tmpl := testServerAndTemplate()
	dep := BuildActivatorDeployment(s, tmpl, ActivatorParams{Image: "ghcr.io/lolozini/quetzal:latest"})
	if got := dep.Spec.Template.Spec.Containers[0].ImagePullPolicy; got != corev1.PullAlways {
		t.Errorf("activator on latest: %s", got)
	}
	// The game's own image keeps its policy: a game on "latest" is not pulled
	// again on every start.
	if got := BuildDeployment(s, tmpl, "ghcr.io/lolozini/quetzal:latest", nil).Spec.Template.Spec.Containers[0].ImagePullPolicy; got != corev1.PullIfNotPresent {
		t.Errorf("game container: %s", got)
	}
}

// The DNS rule named no peer, which opened port 53 of every address to the
// servers: the LAN's router and domain controllers, anything in the cluster
// listening there. It is the cluster's resolver now -- its pods, a cache on the
// node, and the address the controller was given -- and nothing else.
func TestDNSGoesToTheClusterResolverOnly(t *testing.T) {
	s, tmpl := testServerAndTemplate()
	np := BuildNetworkPolicy(s, tmpl, []EgressPeer{{CIDR: "10.96.0.10/32", DNS: true}, {CIDR: "192.168.1.0/24"}})
	var dns *networkingv1.NetworkPolicyEgressRule
	for i, rule := range np.Spec.Egress {
		for _, p := range rule.Ports {
			if p.Port != nil && p.Port.IntValue() == 53 {
				dns = &np.Spec.Egress[i]
			}
		}
	}
	if dns == nil {
		t.Fatalf("no DNS rule: %+v", np.Spec.Egress)
	}
	if len(dns.To) == 0 {
		t.Fatal("the DNS rule names no peer: port 53 of every address is open")
	}
	var kubeDNS, nodeCache, given bool
	for _, p := range dns.To {
		switch {
		case p.PodSelector != nil && p.PodSelector.MatchLabels["k8s-app"] == "kube-dns" && p.NamespaceSelector != nil && len(p.NamespaceSelector.MatchLabels) == 0:
			kubeDNS = true
		case p.IPBlock != nil && p.IPBlock.CIDR == "169.254.0.0/16":
			nodeCache = true
		case p.IPBlock != nil && p.IPBlock.CIDR == "10.96.0.10/32":
			given = true
		case p.IPBlock != nil:
			t.Errorf("the DNS rule reaches %s", p.IPBlock.CIDR)
		}
	}
	if !kubeDNS || !nodeCache || !given {
		t.Errorf("DNS peers: kube-dns pods %v, node cache %v, the controller's resolver %v -- want all three", kubeDNS, nodeCache, given)
	}
	// The resolver is not given every port, and the operator's range still is.
	for _, rule := range np.Spec.Egress {
		for _, p := range rule.To {
			if p.IPBlock != nil && p.IPBlock.CIDR == "10.96.0.10/32" && len(rule.Ports) != 2 {
				t.Errorf("the resolver's address is open beyond port 53: %+v", rule.Ports)
			}
		}
	}
	if len(np.Spec.Egress) != 3 {
		t.Errorf("want DNS, internet and the operator's range, got %d rules", len(np.Spec.Egress))
	}
}

func TestNameservers(t *testing.T) {
	conf := "search qz-a.svc.cluster.local svc.cluster.local\nnameserver 10.96.0.10\nnameserver 127.0.0.53\nnameserver fd00::a\noptions ndots:5\n"
	if got := strings.Join(Nameservers(conf), " "); got != "10.96.0.10 fd00::a" {
		t.Errorf("nameservers = %q, want the cluster's, without loopback", got)
	}
	r := &Reconciler{DNSServers: []string{"10.96.0.10", "fd00::a"}}
	var cidrs []string
	for _, p := range r.egressPeersFor(&models.Server{}) {
		if p.DNS {
			cidrs = append(cidrs, p.CIDR)
		}
	}
	if strings.Join(cidrs, " ") != "10.96.0.10/32 fd00::a/128" {
		t.Errorf("DNS peers = %v", cidrs)
	}
}

// The game's memory limit was the memory set, exactly: an egg starting Java
// with -Xmx{{SERVER_MEMORY}}M had a heap as large as its container, and was
// killed once the heap filled. Wings gives 15 % more up to 2 GiB, 10 % up to
// 4 GiB and 5 % beyond, and eggs are written for that; the request, and
// SERVER_MEMORY, stay the memory set.
func TestTheGameGetsWingsHeadroom(t *testing.T) {
	for _, c := range []struct{ memory, limit string }{
		{"1536Mi", "1766Mi"}, {"2Gi", "2355Mi"}, {"4Gi", "4506Mi"}, {"8Gi", "8602Mi"},
	} {
		s, tmpl := testServerAndTemplate()
		s.Resources = models.Resources{Memory: c.memory, CPU: "1"}
		d := BuildDeployment(s, tmpl, "", nil)
		res := d.Spec.Template.Spec.Containers[0].Resources
		if got := res.Limits.Memory(); got.Cmp(resource.MustParse(c.limit)) != 0 {
			t.Errorf("%s: memory limit %s, want %s", c.memory, got, c.limit)
		}
		if got := res.Requests.Memory(); got.Cmp(resource.MustParse(c.memory)) != 0 {
			t.Errorf("%s: memory request %s, want the memory set", c.memory, got)
		}
		if res.Limits.Cpu().String() != "1" || res.Requests.Cpu().String() != "250m" {
			t.Errorf("%s: cpu %s/%s, want 250m/1", c.memory, res.Requests.Cpu(), res.Limits.Cpu())
		}
		mib, _ := serverMemoryMiB(c.memory)
		if env := envValue(d.Spec.Template.Spec.Containers[0].Env, "SERVER_MEMORY"); env != strconv.FormatInt(mib, 10) {
			t.Errorf("%s: SERVER_MEMORY %s, want %d", c.memory, env, mib)
		}
	}
	s, tmpl := testServerAndTemplate()
	s.Resources = models.Resources{}
	if res := BuildDeployment(s, tmpl, "", nil).Spec.Template.Spec.Containers[0].Resources; hasComputeLimit(res) {
		t.Errorf("a server without limits got some: %+v", res)
	}
}

// hasComputeLimit reports whether a container has a memory or CPU limit or request.
func hasComputeLimit(r corev1.ResourceRequirements) bool {
	for _, l := range []corev1.ResourceList{r.Limits, r.Requests} {
		if !l.Memory().IsZero() || !l.Cpu().IsZero() {
			return true
		}
	}
	return false
}

// The install container ran without limits: an egg's script could take all of
// its node's memory and CPU, and the helpers before the game had none either.
// The install gets the server's limits, at least 1 GiB and one CPU as Wings
// gives an installer, and requests what the game does.
func TestTheInstallIsBounded(t *testing.T) {
	s, tmpl := testServerAndTemplate()
	tmpl.Install = &models.InstallScript{Script: "echo installing"}
	tmpl.ConfigFiles = []models.ConfigFile{{Path: "server.properties", Parser: models.ParserProperties, Find: map[string]string{"motd": "hi"}}}
	s.SFTP.Enabled = true
	container := func(d *appsv1.Deployment, name string) corev1.Container {
		for _, c := range d.Spec.Template.Spec.InitContainers {
			if c.Name == name {
				return c
			}
		}
		t.Fatalf("no %s container", name)
		return corev1.Container{}
	}
	for _, c := range []struct {
		memory, cpu, memLimit, cpuLimit string
	}{
		{"512Mi", "500m", "1Gi", "1"},
		{"4Gi", "2", "4Gi", "2"},
	} {
		s.Resources = models.Resources{Memory: c.memory, CPU: c.cpu}
		res := container(BuildDeployment(s, tmpl, "panel:1", nil), InstallContainer).Resources
		if res.Limits.Memory().Cmp(resource.MustParse(c.memLimit)) != 0 || res.Limits.Cpu().Cmp(resource.MustParse(c.cpuLimit)) != 0 {
			t.Errorf("%s/%s: install limits %s/%s, want %s/%s", c.memory, c.cpu, res.Limits.Memory(), res.Limits.Cpu(), c.memLimit, c.cpuLimit)
		}
		game := BuildDeployment(s, tmpl, "panel:1", nil).Spec.Template.Spec.Containers[0].Resources
		if res.Requests.Memory().Cmp(*game.Requests.Memory()) != 0 || res.Requests.Cpu().Cmp(*game.Requests.Cpu()) != 0 {
			t.Errorf("%s/%s: install requests %s/%s, want the game's %s/%s", c.memory, c.cpu, res.Requests.Memory(), res.Requests.Cpu(), game.Requests.Memory(), game.Requests.Cpu())
		}
	}
	s.Resources = models.Resources{}
	if res := container(BuildDeployment(s, tmpl, "panel:1", nil), InstallContainer).Resources; hasComputeLimit(res) {
		t.Errorf("a server without limits got an install with some: %+v", res)
	}
	for _, name := range []string{RenderCopyContainer, RenderConfigContainer} {
		if limits := container(BuildDeployment(s, tmpl, "panel:1", nil), name).Resources.Limits; limits.Memory().IsZero() {
			t.Errorf("%s has no memory limit", name)
		}
	}
	if limits := container(BuildDataDeployment(s, tmpl, "panel:1", 1), "sftp-copy").Resources.Limits; limits.Memory().IsZero() {
		t.Error("sftp-copy has no memory limit")
	}
}

func envValue(env []corev1.EnvVar, name string) string {
	for _, e := range env {
		if e.Name == name {
			return e.Value
		}
	}
	return ""
}

// Limits stored before the API bounded them still give objects Kubernetes
// accepts: a negative limit has the whole Deployment refused, the one that
// stops the server included.
func TestStoredLimitsOutOfRange(t *testing.T) {
	for _, amount := range []string{"9E", "12345678901234567890e0", "1e2000000000"} {
		s, tmpl := testServerAndTemplate()
		s.Resources = models.Resources{Memory: amount, CPU: amount}
		s.Storage.Size = amount
		game := BuildDeployment(s, tmpl, "", nil).Spec.Template.Spec.Containers[0].Resources
		install := installResources(s.Resources)
		pvc := BuildPVC(s).Spec.Resources.Requests
		for name, q := range map[string]*resource.Quantity{
			"memory limit": game.Limits.Memory(), "memory request": game.Requests.Memory(),
			"cpu limit": game.Limits.Cpu(), "cpu request": game.Requests.Cpu(),
			"install memory": install.Limits.Memory(), "install cpu": install.Requests.Cpu(), "volume": pvc.Storage(),
		} {
			if q.Sign() <= 0 {
				t.Errorf("%s: %s = %s, want a positive amount", amount, name, q)
			}
		}
		if game.Limits.Memory().Cmp(*game.Requests.Memory()) < 0 {
			t.Errorf("%s: memory request %s above its limit %s", amount, game.Requests.Memory(), game.Limits.Memory())
		}
		if mib, ok := serverMemoryMiB(amount); !ok || mib <= 0 {
			t.Errorf("%s: SERVER_MEMORY = %d, %v", amount, mib, ok)
		}
	}
}

// The CPU set on a server is a ceiling, as on Wings: what it holds on its node
// is a quarter of it, so an idle server set to six CPUs no longer keeps the
// next one from being scheduled.
func TestCPUIsACeiling(t *testing.T) {
	for limit, want := range map[string]string{"6": "1500m", "4": "1", "1": "250m", "200m": "100m", "50m": "50m"} {
		if got := cpuRequest(resource.MustParse(limit)); got.Cmp(resource.MustParse(want)) != 0 {
			t.Errorf("limit %s: request %s, want %s", limit, got.String(), want)
		}
	}
	s, tmpl := testServerAndTemplate()
	s.Resources = models.Resources{CPU: "6"}
	res := BuildDeployment(s, tmpl, "", nil).Spec.Template.Spec.Containers[0].Resources
	if res.Limits.Cpu().String() != "6" || res.Requests.Cpu().String() != "1500m" {
		t.Errorf("cpu alone: %s/%s, want 1500m/6", res.Requests.Cpu(), res.Limits.Cpu())
	}
}

// A proxy-mode server that wants more than the default connections per address (its
// players share one, behind Velocity or a NAT) hands the setting to its activator.
func TestBuildActivatorCarriesThePerAddressLimit(t *testing.T) {
	env := func(s *models.Server) map[string]string {
		s2, tmpl := testServerAndTemplate()
		s2.Hibernation = s.Hibernation
		out := map[string]string{}
		for _, e := range BuildActivatorDeployment(s2, tmpl, ActivatorParams{Image: "x", WakeURL: "u", Proxy: s.Hibernation.Proxy}).Spec.Template.Spec.Containers[0].Env {
			out[e.Name] = e.Value
		}
		return out
	}
	mk := func(proxy bool, n int) *models.Server {
		return &models.Server{Hibernation: models.Hibernation{Enabled: true, Proxy: proxy, MaxPerAddress: n}}
	}
	if got := env(mk(true, 64))["QUETZAL_MAX_PER_ADDRESS"]; got != "64" {
		t.Errorf("QUETZAL_MAX_PER_ADDRESS = %q, want 64", got)
	}
	if _, ok := env(mk(true, 0))["QUETZAL_MAX_PER_ADDRESS"]; ok {
		t.Error("the default limit was written into the activator's environment")
	}
	if _, ok := env(mk(false, 64))["QUETZAL_MAX_PER_ADDRESS"]; ok {
		t.Error("a server that is not in proxy mode got a per-address limit")
	}
	pp := mk(true, 0)
	pp.Hibernation.ProxyProtocol = true
	if got := env(pp)["QUETZAL_PROXY_PROTOCOL"]; got != "1" {
		t.Errorf("QUETZAL_PROXY_PROTOCOL = %q, want 1 for a server that asks for it", got)
	}
	if _, ok := env(mk(true, 0))["QUETZAL_PROXY_PROTOCOL"]; ok {
		t.Error("a server that did not ask for it got the PROXY protocol")
	}
}

// A game told players' addresses by the proxy trusts the header on its TCP
// ports: only the server's activator reaches them, while its UDP ports and
// SFTP stay as they were.
func TestAGameReadingTheProxyHeaderTakesTheActivatorAlone(t *testing.T) {
	s, tmpl := testServerAndTemplate()
	s.Ports = []models.PortSpec{{Name: "game", Port: 25565, Protocol: "TCP"}, {Name: "voice", Port: 24454, Protocol: "UDP"}}
	s.SFTP.Enabled = true
	open := func(pol *networkingv1.NetworkPolicy) (any, restricted map[int32]bool) {
		any, restricted = map[int32]bool{}, map[int32]bool{}
		for _, rule := range pol.Spec.Ingress {
			for _, p := range rule.Ports {
				if len(rule.From) == 0 {
					any[p.Port.IntVal] = true
					continue
				}
				if len(rule.From) == 1 && rule.From[0].PodSelector != nil && rule.From[0].PodSelector.MatchLabels[ActivatorLabel] == s.Slug {
					restricted[p.Port.IntVal] = true
				}
			}
		}
		return any, restricted
	}
	s.Hibernation = models.Hibernation{Enabled: true, Proxy: true}
	if anyp, r := open(BuildNetworkPolicy(s, tmpl, nil)); !anyp[25565] || len(r) != 0 {
		t.Errorf("without the header: open %v, activator-only %v; want the game port open", anyp, r)
	}
	s.Hibernation.ProxyProtocol = true
	anyp, r := open(BuildNetworkPolicy(s, tmpl, nil))
	if anyp[25565] || !r[25565] {
		t.Errorf("with the header: open %v, activator-only %v; want the TCP game port for the activator alone", anyp, r)
	}
	if !anyp[24454] || !anyp[SFTPPort] {
		t.Errorf("with the header: open %v; want the UDP port and SFTP as before", anyp)
	}
}
