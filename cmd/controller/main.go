// Command controller reconciles the Quetzal database (source of truth) into
// native Kubernetes objects, across one or more registered clusters. It supports
// optional leader election for HA and exposes health + Prometheus metrics.
package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"
	// Embed the IANA zone database: the runtime image is distroless and has
	// no /usr/share/zoneinfo, so a schedule's named time zone would not load.
	_ "time/tzdata"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/leaderelection"
	"k8s.io/client-go/tools/leaderelection/resourcelock"
	"k8s.io/client-go/tools/remotecommand"
	ctrlconfig "sigs.k8s.io/controller-runtime/pkg/client/config"

	"github.com/lolozini/quetzal/internal/backup"
	"github.com/lolozini/quetzal/internal/cluster"
	"github.com/lolozini/quetzal/internal/console"
	"github.com/lolozini/quetzal/internal/crypto"
	"github.com/lolozini/quetzal/internal/dbprovision"
	"github.com/lolozini/quetzal/internal/hibernate"
	"github.com/lolozini/quetzal/internal/metrics"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/reconciler"
	"github.com/lolozini/quetzal/internal/registry"
	"github.com/lolozini/quetzal/internal/scheduler"
	"github.com/lolozini/quetzal/internal/sftpactivity"
	"github.com/lolozini/quetzal/internal/startup"
	"github.com/lolozini/quetzal/internal/store"
	"github.com/lolozini/quetzal/internal/transfer"
	"github.com/lolozini/quetzal/internal/version"
)

func main() {
	version.HandleFlag()
	log.Printf("starting %s", version.String())
	dbDriver, dbDSN, err := store.DatabaseFromEnv(os.Getenv, "quetzal-controller")
	if err != nil {
		log.Fatalf("database settings: %v", err)
	}
	resync := envDuration("QUETZAL_RESYNC", 15*time.Second)
	metricsAddr := env("QUETZAL_METRICS_ADDR", ":9090")
	leaderEnabled := env("QUETZAL_LEADER_ELECTION", "false") == "true"
	namespace := env("POD_NAMESPACE", "quetzal-system")

	secretKey, err := crypto.KeyFromEnv("QUETZAL_SECRET_KEY")
	if err != nil {
		log.Fatalf("secret key: %v", err)
	}
	st, err := store.Open(store.Config{
		Driver:    dbDriver,
		DSN:       dbDSN,
		Silent:    true,
		SecretKey: secretKey,
	})
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	if err := st.Migrate(); err != nil {
		log.Fatalf("migrate: %v", err)
	}

	cfg, err := ctrlconfig.GetConfig()
	if err != nil {
		log.Fatalf("kube config: %v", err)
	}
	// Bound every API call so an unreachable cluster can't wedge a reconcile
	// tick. The one stream the controller opens, a starting game's log, is made
	// on a copy without this bound (see startupSeenFor); console log/attach live
	// in the apiserver, which keeps its clients timeout-free.
	clusterTimeout := envDuration("QUETZAL_CLUSTER_TIMEOUT", 30*time.Second)
	cfg.Timeout = clusterTimeout
	local, err := cluster.FromConfig(cfg)
	if err != nil {
		log.Fatalf("kube clients: %v", err)
	}
	reg := cluster.New(st, local)
	reg.RequestTimeout = clusterTimeout
	if _, err := st.EnsureLocalCluster(); err != nil {
		log.Fatalf("ensure local cluster: %v", err)
	}

	// Wake-on-connect: the activator runs as the Quetzal image (QUETZAL_IMAGE)
	// and calls back to the apiserver (QUETZAL_APISERVER_URL) to wake a server.
	// Disabled when either is unset.
	apiBase := env("QUETZAL_APISERVER_URL", "")
	actCfg := activatorConfig{
		image:       env("QUETZAL_IMAGE", ""),
		wakeURL:     apiCallbackURL(apiBase, "wake"),
		activeURL:   apiCallbackURL(apiBase, "active"),
		key:         secretKey,
		nodePortMin: envInt32("QUETZAL_NODEPORT_MIN", 0),
		nodePortMax: envInt32("QUETZAL_NODEPORT_MAX", 0),
	}
	// Resolve (and, on a fresh database, create) this control plane's instance
	// id up front. Namespaces are stamped with it so orphan collection can tell
	// this instance's servers from those of another sharing the cluster; without
	// it collection is skipped, which would silently stop tearing down deleted
	// servers. Fail loudly rather than run half-blind.
	if _, err := st.InstanceID(); err != nil {
		log.Fatalf("resolve instance id: %v", err)
	}
	// Private ranges every server may reach on top of the public internet. The
	// per-server policy denies private address space so the cluster network is
	// out of reach; this is the operator's way to allow what their servers
	// genuinely need there.
	// Game servers run in the control plane's zone, as Wings's run in its host's.
	if err := reconciler.SetServerZone(os.Getenv("TZ")); err != nil {
		log.Printf("TZ %q: %v; game servers run in UTC", os.Getenv("TZ"), err)
	}
	egressAllow := parseCIDRList(env("QUETZAL_EGRESS_ALLOW", ""))
	// The resolver this pod was given is the one game servers are given too.
	var dnsServers []string
	var clusterDomain string
	if b, err := os.ReadFile("/etc/resolv.conf"); err == nil {
		dnsServers = reconciler.Nameservers(string(b))
		clusterDomain = reconciler.ClusterDomain(string(b))
	}
	// The ClusterRole to bind to ourselves in each namespace we create, rather
	// than holding that access across the whole cluster. Empty on an install
	// that predates the split, and on a cluster registered with an
	// administrator's kubeconfig, where there is no role of ours to bind.
	namespacedRole := env("QUETZAL_NAMESPACED_ROLE", "")

	sched := scheduler.New(st, &executor{st: st, reg: reg})
	bmgr := backup.NewManager(st, reg)
	tmgr := transfer.NewManager(st, reg)
	hmgr := hibernate.New(st, connProbe(reg))
	hmgr.Beat = loop.Beat

	go serveOps(metricsAddr, st)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	run := func(ctx context.Context) {
		log.Printf("quetzal-controller reconciling (db=%s, resync=%s)", dbDriver, resync)
		// Database hosts are checked on their own clock: a host that does not
		// answer costs its timeout, which the reconcile loop should not wait on.
		go dbprovision.NewProber(st).Run(ctx, 30*time.Second)
		// So are the databases that deleted servers left there.
		go dbprovision.NewCleaner(st).Run(ctx, 30*time.Second)
		ticker := time.NewTicker(resync)
		defer ticker.Stop()
		// A game printing its done line kicks a reconcile, so "Running" shows
		// when the console says so rather than up to a resync later.
		kick := make(chan struct{}, 1)
		watcher := startup.NewWatcher(ctx)
		watcher.Kick = func() {
			select {
			case kick <- struct{}{}:
			default:
			}
		}
		// What was written to each cluster, kept from one pass to the next for
		// as long as this replica leads: a new term starts from nothing.
		memos := map[uint]*reconciler.Memo{}
		// step runs one independent part of a pass: timed, its failure counted, and
		// its end a sign of life for the liveness probe.
		step := func(name string, fn func() error) {
			start := time.Now()
			loop.Beat() // so a long step is measured from its start, not from the last one's end
			err := guarded(name, fn)
			loop.Step(name, time.Since(start), err)
		}
		reconcile := func() {
			step("reconcile", func() error {
				reconcileAll(ctx, reg, st, actCfg, egressAllow, dnsServers, clusterDomain, namespacedRole, watcher, memos)
				return nil
			})
		}
		tick := func() {
			start := time.Now()
			// Each step is independent, and none of them is worth the whole
			// controller: a panic anywhere below would end the process, which
			// Kubernetes restarts straight back into the row that caused it.
			reconcile()
			step("schedules", func() error { sched.Tick(ctx); return nil })
			// Transfers advance after reconcile (which creates the destination
			// namespace/volume post cluster-flip) and before the backup manager
			// (so the backup/restore jobs they enqueue run in the same tick).
			step("transfers", func() error { tmgr.Process(ctx); return nil })
			step("backups", func() error { bmgr.Process(ctx); return nil })
			step("hibernation", func() error { hmgr.Tick(ctx); return nil })
			step("sftp activity", func() error { collectSFTPActivity(ctx, reg, st); return nil })
			step("cluster refresh", func() error { refreshClusters(ctx, reg, st); return nil })
			loop.TickDone(time.Since(start))
		}
		loop.Start()
		defer loop.Stop()
		tick()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				tick()
			case <-kick:
				reconcile()
				loop.Wait()
			}
		}
	}

	if leaderEnabled {
		runWithLeaderElection(ctx, local.Clientset, namespace, run)
	} else {
		run(ctx)
	}
	log.Printf("shutting down")
}

func runWithLeaderElection(ctx context.Context, cs kubernetes.Interface, namespace string, run func(context.Context)) {
	id, _ := os.Hostname()
	if id == "" {
		id = "quetzal-controller"
	}
	lock := &resourcelock.LeaseLock{
		LeaseMeta:  metav1.ObjectMeta{Name: "quetzal-controller", Namespace: namespace},
		Client:     cs.CoordinationV1(),
		LockConfig: resourcelock.ResourceLockConfig{Identity: id},
	}
	leaderelection.RunOrDie(ctx, leaderelection.LeaderElectionConfig{
		Lock:            lock,
		ReleaseOnCancel: true,
		LeaseDuration:   15 * time.Second,
		RenewDeadline:   10 * time.Second,
		RetryPeriod:     2 * time.Second,
		Callbacks: leaderelection.LeaderCallbacks{
			OnStartedLeading: run,
			OnStoppedLeading: func() { log.Printf("lost leadership") },
			OnNewLeader: func(leader string) {
				if leader != id {
					log.Printf("now following leader %s", leader)
				}
			},
		},
	})
}

// executor implements scheduler.Executor against the cluster registry + store.
type executor struct {
	st  *store.Store
	reg *cluster.Registry
}

func (e *executor) Start(_ context.Context, srv *models.Server) error {
	return e.st.StartServer(srv.ID, time.Now())
}

func (e *executor) Stop(_ context.Context, srv *models.Server) error {
	return e.st.SetDesiredState(srv.ID, models.StateStopped)
}

// Restart stops the game with its stop command and starts it again once it is
// down, as the panel's restart does (Store.RequestRestart).
func (e *executor) Restart(_ context.Context, srv *models.Server) error {
	_, err := e.st.RequestRestart(srv.ID, time.Now())
	return err
}

func (e *executor) Command(ctx context.Context, srv *models.Server, cmd string) error {
	clients, err := e.reg.For(srv.ClusterID)
	if err != nil {
		return err
	}
	pod, err := console.FindRunningPod(ctx, clients.Clientset, srv.Namespace, srv.Slug)
	if err != nil {
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return console.SendStdin(cctx, clients.Clientset, clients.Config, srv.Namespace, pod, cmd+"\n")
}

// Backup enqueues a backup operation; the backup Manager picks it up.
func (e *executor) Backup(_ context.Context, srv *models.Server) (uint, error) {
	b := &models.Backup{
		ServerID:  srv.ID,
		Direction: models.DirBackup,
		Phase:     models.BackupPending,
	}
	if err := e.st.CreateBackup(b); err != nil {
		return 0, err
	}
	return b.ID, nil
}

// connProbe returns a hibernation probe that counts ESTABLISHED connections on a
// server's game ports by reading /proc/net/tcp inside its running container, on
// whichever cluster the server lives.
func connProbe(reg *cluster.Registry) hibernate.ConnProbe {
	return func(ctx context.Context, srv *models.Server) (int, error) {
		clients, err := reg.For(srv.ClusterID)
		if err != nil {
			return 0, err
		}
		pod, err := console.FindRunningPod(ctx, clients.Clientset, srv.Namespace, srv.Slug)
		if err != nil {
			return 0, err
		}
		out, err := execCapture(ctx, clients.Clientset, clients.Config, srv.Namespace, pod, reconciler.WorkloadName,
			[]string{"sh", "-c", "cat /proc/net/tcp /proc/net/tcp6 2>/dev/null"})
		if err != nil {
			return 0, err
		}
		ports := map[int32]bool{}
		for _, p := range srv.Ports {
			ports[p.Port] = true
		}
		return hibernate.CountEstablished(out, ports), nil
	}
}

// execTimeout bounds one command run in a pod.
const execTimeout = 15 * time.Second

// execCapture runs a command in a pod container and returns its stdout.
func execCapture(ctx context.Context, cs kubernetes.Interface, cfg *rest.Config, ns, pod, container string, cmd []string) (string, error) {
	req := cs.CoreV1().RESTClient().Post().Resource("pods").Name(pod).Namespace(ns).SubResource("exec").
		VersionedParams(&corev1.PodExecOptions{
			Container: container, Command: cmd, Stdout: true, Stderr: true,
		}, scheme.ParameterCodec)
	// A cluster that stops answering would hold the pass on this call for as long
	// as the connection lasts, and every server behind it with it.
	ctx, cancel := context.WithTimeout(ctx, execTimeout)
	defer cancel()
	ex, err := remotecommand.NewSPDYExecutor(cfg, "POST", req.URL())
	if err != nil {
		return "", err
	}
	var stdout, stderr bytes.Buffer
	if err := ex.StreamWithContext(ctx, remotecommand.StreamOptions{Stdout: &stdout, Stderr: &stderr}); err != nil {
		return "", err
	}
	return stdout.String(), nil
}

// reconcileAll reconciles every server against its target cluster, then garbage
// collects orphan namespaces per cluster. Servers are grouped by cluster so each
// cluster's GC only ever sees its own servers' slugs.
// activatorConfig carries the wake-on-connect settings applied to each
// per-cluster reconciler.
type activatorConfig struct {
	image       string
	wakeURL     string
	activeURL   string
	key         []byte
	nodePortMin int32
	nodePortMax int32
}

// apiCallbackURL builds an activator callback URL from the apiserver base URL
// ("" when unset, which disables wake-on-connect).
func apiCallbackURL(base, kind string) string {
	if base == "" {
		return ""
	}
	for len(base) > 0 && base[len(base)-1] == '/' {
		base = base[:len(base)-1]
	}
	return base + "/api/internal/" + kind
}

func reconcileAll(ctx context.Context, reg *cluster.Registry, st *store.Store, actCfg activatorConfig, egressAllow, dnsServers []string, clusterDomain, namespacedRole string, watcher *startup.Watcher, memos map[uint]*reconciler.Memo) {
	servers, err := st.ListServers()
	if err != nil {
		log.Printf("list servers: %v", err)
		return
	}
	byCluster := map[uint][]models.Server{}
	// allSlugs is the GC valid-set used on EVERY cluster. Slugs are globally
	// unique, so a managed namespace whose slug has no server row is always an
	// orphan. Using the global set (rather than a per-cluster set) makes GC safe
	// even if the same physical cluster is registered twice — a row with no
	// servers won't delete the other row's namespaces on the shared cluster.
	// During a cross-cluster transfer a server's slug is briefly valid on two
	// clusters; that's intentional (the source copy is kept until the restore
	// succeeds), and the transfer manager deletes the leftover namespace
	// explicitly rather than relying on this GC.
	allSlugs := make(map[string]bool, len(servers))
	for i := range servers {
		s := servers[i]
		byCluster[s.ClusterID] = append(byCluster[s.ClusterID], s)
		allSlugs[s.Slug] = true
	}
	clusters, err := st.ListClusters()
	if err != nil {
		log.Printf("list clusters: %v", err)
		return
	}
	for ci := range clusters {
		c := &clusters[ci]
		clients, err := reg.For(c.ID)
		if err != nil {
			log.Printf("cluster %s unreachable, skipping reconcile: %v", c.Slug, err)
			delete(byCluster, c.ID)
			continue
		}
		rec := reconciler.New(clients.Client, st)
		if memos[c.ID] == nil {
			memos[c.ID] = reconciler.NewMemo()
		}
		rec.Memo = memos[c.ID]
		rec.OnStop = onStopFor(clients)
		rec.StartupSeen = startupSeenFor(watcher, clients)
		rec.LogTail = logTailFor(clients)
		rec.ResolveImage = (&registry.Resolver{}).Digest
		rec.ActivatorImage = actCfg.image
		rec.WakeURL = actCfg.wakeURL
		rec.ActiveURL = actCfg.activeURL
		rec.WakeKey = actCfg.key
		rec.NodePortMin = actCfg.nodePortMin
		rec.NodePortMax = actCfg.nodePortMax
		rec.ExtraEgressCIDRs = egressAllow
		rec.DNSServers = dnsServers
		rec.ClusterDomain = clusterDomain
		rec.NamespacedRole = cluster.NamespacedRole(c, namespacedRole)
		// Read straight from the environment rather than reusing `namespace`,
		// which carries a default: a managed database's ingress policy has to
		// name the real namespace, and guessing wrong would lock the control
		// plane out of the database it provisions. Unset means unset.
		rec.ControlPlaneNamespace = env("POD_NAMESPACE", "")
		rec.ClusterID = c.ID
		for _, s := range byCluster[c.ID] {
			if err := guarded("reconcile server "+s.Slug, func() error { return rec.ReconcileServer(ctx, s.ID) }); err != nil {
				log.Printf("reconcile server %s (cluster %s): %v", s.Slug, c.Slug, err)
				loop.Error("reconcile server")
			}
			loop.Beat() // a pass over many servers is progress, not a stall
		}
		if err := rec.GCOrphanNamespaces(ctx, allSlugs); err != nil {
			log.Printf("gc orphan namespaces (cluster %s): %v", c.Slug, err)
			loop.Error("gc orphan namespaces")
		}
		// Managed (Quetzal-owned) database hosts live on the local cluster.
		if c.InCluster {
			if err := rec.ReconcileDatabaseHosts(ctx); err != nil {
				log.Printf("reconcile database hosts: %v", err)
			}
		}
		delete(byCluster, c.ID)
	}
	for id, group := range byCluster {
		for _, s := range group {
			log.Printf("server %s references unknown cluster %d; skipping", s.Slug, id)
		}
	}
}

// onStopFor delivers a template's stop command to a running container (via the
// console attach path) before the workload scales down, on the given cluster.
func onStopFor(clients cluster.Clients) func(ctx context.Context, ns, slug, stopCommand string) error {
	return func(ctx context.Context, ns, slug, stopCommand string) error {
		pod, err := console.FindRunningPod(ctx, clients.Clientset, ns, slug)
		if err != nil {
			return err
		}
		cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		return console.SendStdin(cctx, clients.Clientset, clients.Config, ns, pod, stopCommand+"\n")
	}
}

// startupSeenFor answers whether a game container printed its done line, by
// following the container's log on the given cluster. The controller's clients
// cut every request after QUETZAL_CLUSTER_TIMEOUT, a log stream included, so the
// log is read on a copy without it: the watcher's own deadline bounds it, and
// it runs in its own goroutine, so a slow cluster cannot hold up a tick.
func startupSeenFor(w *startup.Watcher, clients cluster.Clients) func(ns, pod, containerID string, deadline time.Time, ms []startup.Matcher) bool {
	return func(ns, pod, containerID string, deadline time.Time, ms []startup.Matcher) bool {
		return w.Seen(containerID, deadline, ms, func(ctx context.Context) (io.ReadCloser, error) {
			cfg := rest.CopyConfig(clients.Config)
			cfg.Timeout = 0
			cs, err := kubernetes.NewForConfig(cfg)
			if err != nil {
				return nil, err
			}
			return cs.CoreV1().Pods(ns).GetLogs(pod, &corev1.PodLogOptions{
				Container: reconciler.WorkloadName,
				Follow:    true,
			}).Stream(ctx)
		})
	}
}

// logTailFor reads the last lines of a container's log on the given cluster.
func logTailFor(clients cluster.Clients) func(ctx context.Context, ns, pod, container string, previous bool, lines int64) (string, error) {
	return func(ctx context.Context, ns, pod, container string, previous bool, lines int64) (string, error) {
		limit := int64(64 << 10)
		b, err := clients.Clientset.CoreV1().Pods(ns).GetLogs(pod, &corev1.PodLogOptions{
			Container: container, Previous: previous, TailLines: &lines, LimitBytes: &limit,
		}).DoRaw(ctx)
		return string(b), err
	}
}

// collectSFTPActivity records what SFTP sessions changed, read from each
// sidecar's log, in the servers' activity.
func collectSFTPActivity(ctx context.Context, reg *cluster.Registry, st *store.Store) {
	servers, err := st.ListServers()
	if err != nil {
		return
	}
	collectors := map[uint]*sftpactivity.Collector{}
	for i := range servers {
		loop.Beat() // a pass over many servers is progress, not a stall
		s := &servers[i]
		if !s.SFTP.Enabled || s.Namespace == "" {
			continue
		}
		c, ok := collectors[s.ClusterID]
		if !ok {
			clients, err := reg.For(s.ClusterID)
			if err != nil {
				collectors[s.ClusterID] = nil
				continue
			}
			c = sftpCollectorFor(st, clients)
			collectors[s.ClusterID] = c
		}
		if c == nil {
			continue
		}
		if err := c.Collect(ctx, s, s.Namespace); err != nil {
			log.Printf("sftp activity of %s: %v", s.Slug, err)
		}
	}
}

// sftpCollectorFor reads the SFTP sidecars' logs on the given cluster.
func sftpCollectorFor(st *store.Store, clients cluster.Clients) *sftpactivity.Collector {
	return &sftpactivity.Collector{
		Store: st,
		Pods: func(ctx context.Context, ns, slug string) ([]string, error) {
			pods, err := clients.Clientset.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{
				LabelSelector: reconciler.DataLabel + "=" + slug,
			})
			if err != nil {
				return nil, err
			}
			var names []string
			for _, p := range pods.Items {
				// A sidecar still waiting to start has no log to read yet.
				for _, cs := range p.Status.ContainerStatuses {
					if cs.Name == "sftp" && (cs.State.Running != nil || cs.State.Terminated != nil) {
						names = append(names, p.Name)
					}
				}
			}
			return names, nil
		},
		Logs: func(ctx context.Context, ns, pod string, since time.Time) (string, error) {
			// A long session's worth at most; the rest is read on the next pass,
			// from the last change this one found.
			limit := int64(1 << 20)
			opts := &corev1.PodLogOptions{Container: "sftp", Timestamps: true, LimitBytes: &limit}
			if !since.IsZero() {
				t := metav1.NewTime(since)
				opts.SinceTime = &t
			}
			b, err := clients.Clientset.CoreV1().Pods(ns).GetLogs(pod, opts).DoRaw(ctx)
			return string(b), err
		},
	}
}

// refreshClusters probes each cluster and records its reachability/status.
func refreshClusters(ctx context.Context, reg *cluster.Registry, st *store.Store) {
	clusters, err := st.ListClusters()
	if err != nil {
		return
	}
	for ci := range clusters {
		loop.Beat()
		c := &clusters[ci]
		clients, err := reg.For(c.ID)
		if err != nil {
			_ = st.SetClusterStatus(c.ID, false, "", 0, err.Error())
			continue
		}
		version, nodes, err := cluster.Probe(ctx, clients)
		if err != nil {
			_ = st.SetClusterStatus(c.ID, false, "", 0, err.Error())
			continue
		}
		_ = st.SetClusterStatus(c.ID, true, version, nodes, "")
	}
}

// loop is what the controller reports about its own resync loop: metrics, and the
// liveness probe's answer (metrics.Loop).
var loop = metrics.NewLoop()

func serveOps(addr string, st *store.Store) {
	mux := http.NewServeMux()
	mux.Handle("/metrics", metrics.Handler(st, loop))
	// Liveness: a controller whose loop is stuck on one call serves HTTP happily
	// and leaves every game server unattended, so the answer follows the loop.
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		if err := loop.Healthy(); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Printf("metrics server: %v", err)
	}
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt32(key string, def int32) int32 {
	if v := os.Getenv(key); v != "" {
		// ParseInt with bitSize 32, not Atoi: this reads the node port pool,
		// which the apiserver reads too. Atoi would wrap an out-of-range value
		// into a negative floor here while the apiserver fell back to its
		// default, and the two would allocate from different pools.
		if n, err := strconv.ParseInt(v, 10, 32); err == nil {
			return int32(n)
		}
	}
	return def
}

func envDuration(key string, def time.Duration) time.Duration {
	if v := os.Getenv(key); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return def
}

// parseCIDRList reads a comma-separated list of CIDRs, dropping anything that
// is not one — a typo must not silently widen the policy, and it is reported so
// it can be fixed.
func parseCIDRList(v string) []string {
	var out []string
	for _, part := range strings.Split(v, ",") {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		if _, _, err := net.ParseCIDR(p); err != nil {
			log.Printf("QUETZAL_EGRESS_ALLOW: ignoring %q (not a CIDR): %v", p, err)
			continue
		}
		out = append(out, p)
	}
	return out
}

// guarded runs fn, turning a panic into an error.
//
// The controller reconciles rows it did not write, and a value that reaches
// something like resource.MustParse takes the process with it. Kubernetes then
// restarts it straight back into the same row, so a single bad field stops
// reconciliation for every server until someone edits the database. Containing
// it costs one failed item instead.
//
// The panic is still a bug and is logged as one, with its stack.
func guarded(what string, fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
			log.Printf("%s panicked (this is a bug, please report it): %v\n%s", what, r, debug.Stack())
		}
	}()
	return fn()
}
