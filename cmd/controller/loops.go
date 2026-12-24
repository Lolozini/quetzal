package main

import (
	"context"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lolozini/quetzal/internal/backup"
	"github.com/lolozini/quetzal/internal/cluster"
	"github.com/lolozini/quetzal/internal/clusterloop"
	"github.com/lolozini/quetzal/internal/hibernate"
	"github.com/lolozini/quetzal/internal/metrics"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/reconciler"
	"github.com/lolozini/quetzal/internal/registry"
	"github.com/lolozini/quetzal/internal/scheduler"
	"github.com/lolozini/quetzal/internal/startup"
	"github.com/lolozini/quetzal/internal/store"
	"github.com/lolozini/quetzal/internal/transfer"
)

const (
	// checkTimeout bounds asking a cluster whether it is there.
	checkTimeout = 10 * time.Second
	// serverBudget bounds one server's reconcile. It makes some fifteen calls,
	// each of which may take the client's timeout, on a cluster that answers
	// just enough not to be found down.
	serverBudget = 2 * time.Minute
)

// deps is what the controller's loops work with.
type deps struct {
	st             *store.Store
	reg            *cluster.Registry
	resync         time.Duration
	activator      activatorConfig
	egressAllow    []string
	dnsServers     []string
	clusterDomain  string
	namespacedRole string
	policyCheck    bool // find out, at the start, whether clusters apply NetworkPolicies
}

// run runs the controller's loops until ctx ends: one per cluster, which does
// everything that asks something of that cluster, one for the schedules, which
// ask nothing of any, and one for the transfers, which work on two.
func (d *deps) run(ctx context.Context) {
	loop.Start()
	defer loop.Stop()

	clusters := &clusterloop.Runner{
		Interval: d.resync, Loop: loop,
		List: d.clusters, Check: d.check, Start: d.clusterPass,
	}
	sched := scheduler.New(d.st, &executor{st: d.st, reg: d.reg})
	sched.Hold = max(scheduler.DefaultHold, 2*d.resync)
	tmgr := transfer.NewManager(d.st, d.reg)
	tmgr.Lock = clusters.Lock
	tmgr.ClientsFor = func(id uint) (cluster.Clients, error) {
		if clusters.Down(id) {
			return cluster.Clients{}, errDown // a transfer waits for it, without its timeouts
		}
		return d.reg.For(id)
	}

	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() { clusters.Run(ctx) })
	wg.Go(func() {
		d.every(ctx, "schedules", func(*metrics.Line) { sched.Tick(ctx) })
	})
	wg.Go(func() {
		d.every(ctx, "transfers", func(line *metrics.Line) {
			tmgr.Beat, tmgr.Wait = line.Beat, line.Wait
			tmgr.Process(ctx)
		})
	})
}

// every runs a step of its own on every resync.
func (d *deps) every(ctx context.Context, name string, fn func(line *metrics.Line)) {
	line := loop.NewLine(name)
	defer line.Close()
	ticker := time.NewTicker(d.resync)
	defer ticker.Stop()
	for {
		step(line, name, func() error { fn(line); return nil })
		line.Wait()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// step runs one independent part of a pass: timed, its failure counted, and its
// end a sign of life for the liveness probe. None is worth the whole controller:
// a panic would end the process, which Kubernetes restarts straight back into the
// row that caused it.
func step(line *metrics.Line, name string, fn func() error) {
	start := time.Now()
	line.Beat() // so a long step is measured from its start, not from the last one's end
	err := guarded(name, fn)
	line.Step(name, time.Since(start), err)
}

type downError struct{}

func (downError) Error() string { return "the cluster does not answer" }

var errDown error = downError{}

// clusters lists the registered clusters, and says which servers are on none.
func (d *deps) clusters() ([]models.Cluster, error) {
	clusters, err := d.st.ListClusters()
	if err != nil {
		return nil, err
	}
	known := make(map[uint]bool, len(clusters))
	for i := range clusters {
		known[clusters[i].ID] = true
	}
	servers, err := d.st.ListServers()
	if err != nil {
		return nil, err
	}
	for i := range servers {
		if s := &servers[i]; !known[s.ClusterID] {
			log.Printf("server %s references unknown cluster %d; skipping", s.Slug, s.ClusterID)
		}
	}
	return clusters, nil
}

// check asks a cluster whether it is there, and records the answer for the
// panel. A cluster that refuses the question is there.
func (d *deps) check(ctx context.Context, id uint) error {
	return guarded("cluster check", func() error {
		clients, err := d.reg.For(id)
		if err != nil {
			_ = d.st.SetClusterStatus(id, false, "", 0, err.Error())
			return err
		}
		cctx, cancel := context.WithTimeout(ctx, checkTimeout)
		defer cancel()
		version, nodes, err := cluster.Probe(cctx, clients)
		if ctx.Err() != nil {
			return ctx.Err() // shutting down: that says nothing about the cluster
		}
		if err != nil {
			_ = d.st.SetClusterStatus(id, false, "", 0, err.Error())
			if cluster.Answered(err) {
				return nil
			}
			return err
		}
		_ = d.st.SetClusterStatus(id, true, version, nodes, "")
		return nil
	})
}

// clusterPass prepares the loop of one cluster.
func (d *deps) clusterPass(ctx context.Context, c models.Cluster, line *metrics.Line, kick func()) func(context.Context, *clusterloop.Turn) {
	// A game printing its done line kicks a reconcile, so "Running" shows when
	// the console says so rather than up to a resync later.
	watcher := startup.NewWatcher(ctx)
	watcher.Kick = kick
	// What was written to the cluster, kept from one pass to the next for as long
	// as this replica leads: a new term starts from nothing.
	memo := reconciler.NewMemo()
	// An operation whose server is gone belongs to no cluster; the control
	// plane's own takes it.
	only := func(id uint) bool { return id == c.ID || id == 0 && c.InCluster }
	bmgr := backup.NewManager(d.st, d.reg)
	bmgr.Only = only
	hmgr := hibernate.New(d.st, connProbe(d.reg))
	hmgr.Only, hmgr.Beat = only, line.Beat
	// The credentials the check of NetworkPolicies last ran with: new ones may
	// lead to another cluster. One check at a time, for they share a namespace.
	var checkedWith *string
	var checking atomic.Bool

	return func(pass context.Context, t *clusterloop.Turn) {
		// Read before its clients are made: were the credentials replaced in
		// between, what the check finds is not recorded, and it runs again.
		now, err := d.st.GetCluster(c.ID)
		if err != nil {
			log.Printf("cluster %s: %v", c.Slug, err)
			return
		}
		clients, err := d.reg.For(c.ID)
		if err != nil {
			log.Printf("cluster %s: %v", c.Slug, err)
			return
		}
		if d.policyCheck && (checkedWith == nil || *checkedWith != now.KubeconfigEnc) && checking.CompareAndSwap(false, true) {
			// Beside the loop, which waits for nothing it finds.
			checkedWith = &now.KubeconfigEnc
			go func() {
				defer checking.Store(false)
				_ = guarded("network policy check", func() error { d.checkPolicies(ctx, *now, clients); return nil })
			}()
		}
		step(line, "reconcile", func() error {
			return d.reconcileCluster(pass, c.ID, clients, memo, watcher, line, t)
		})
		if t.Kicked {
			return
		}
		// Each step is independent, but none is worth starting on a cluster that
		// stopped answering during the one before.
		for _, s := range []struct {
			name string
			fn   func()
		}{
			{"backups", func() { bmgr.Process(pass) }},
			{"hibernation", func() { hmgr.Tick(pass) }},
			{"sftp activity", func() { collectSFTPActivity(pass, clients, d.st, c.ID, line) }},
		} {
			if t.IsDown() {
				return
			}
			step(line, s.name, func() error { s.fn(); return nil })
		}
	}
}

// checkPolicies records whether a cluster applies NetworkPolicies, and says so
// when it does not. It stops nothing: the servers of a cluster that never did
// ran the day before.
func (d *deps) checkPolicies(ctx context.Context, c models.Cluster, clients cluster.Clients) {
	rec := reconciler.New(clients.Client, d.st)
	rec.Memo = reconciler.NewMemo()
	rec.ActivatorImage = d.activator.image
	rec.NamespacedRole = cluster.NamespacedRole(&c, d.namespacedRole)
	found, err := rec.CheckNetworkPolicies(ctx, 2*time.Second)
	switch {
	case ctx.Err() != nil:
		return
	case err != nil:
		log.Printf("cluster %s: could not tell whether it applies NetworkPolicies: %v", c.Slug, err)
		// A warning stands until a check says otherwise; an assurance does not.
		if c.NetworkPolicies != models.PoliciesEnforced {
			return
		}
		found = ""
	case found == "":
		return
	case found == models.PoliciesIgnored:
		log.Printf("WARNING: cluster %s does not apply NetworkPolicies: its network plugin ignores them, so every server can reach the others, the cluster's network and its API. Install one that applies them (Calico, Cilium, kube-router...) before giving servers to people you do not trust; see docs/INSTALL.md", c.Slug)
	}
	if err := d.st.SetClusterPolicies(&c, found); err != nil {
		log.Printf("cluster %s: record whether it applies NetworkPolicies: %v", c.Slug, err)
	}
}

// reconcileCluster reconciles the servers of one cluster, then collects its
// orphan namespaces.
func (d *deps) reconcileCluster(ctx context.Context, id uint, clients cluster.Clients, memo *reconciler.Memo, watcher *startup.Watcher, line *metrics.Line, t *clusterloop.Turn) error {
	c, err := d.st.GetCluster(id) // its settings may have changed since the last pass
	if err != nil {
		return err
	}
	servers, err := d.st.ListServers()
	if err != nil {
		return err
	}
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
		allSlugs[servers[i].Slug] = true
	}

	rec := reconciler.New(clients.Client, d.st)
	rec.Memo = memo
	rec.OnStop = onStopFor(clients)
	rec.StartupSeen = startupSeenFor(watcher, clients)
	rec.LogTail = logTailFor(clients)
	rec.ResolveImage = (&registry.Resolver{}).Digest
	rec.ActivatorImage = d.activator.image
	rec.WakeURL = d.activator.wakeURL
	rec.ActiveURL = d.activator.activeURL
	rec.WakeKey = d.activator.key
	rec.NodePortMin = d.activator.nodePortMin
	rec.NodePortMax = d.activator.nodePortMax
	rec.ExtraEgressCIDRs = d.egressAllow
	rec.DNSServers = d.dnsServers
	rec.ClusterDomain = d.clusterDomain
	rec.NamespacedRole = cluster.NamespacedRole(c, d.namespacedRole)
	// Read straight from the environment rather than reusing `namespace`,
	// which carries a default: a managed database's ingress policy has to
	// name the real namespace, and guessing wrong would lock the control
	// plane out of the database it provisions. Unset means unset.
	rec.ControlPlaneNamespace = env("POD_NAMESPACE", "")
	rec.ClusterID = c.ID

	for i := range servers {
		s := &servers[i]
		if s.ClusterID != c.ID {
			continue
		}
		err := guarded("reconcile server "+s.Slug, func() error {
			sctx, cancel := context.WithTimeout(ctx, serverBudget)
			defer cancel()
			return rec.ReconcileServer(sctx, s.ID)
		})
		line.Beat() // a pass over many servers is progress, not a stall
		if err == nil {
			continue
		}
		log.Printf("reconcile server %s (cluster %s): %v", s.Slug, c.Slug, err)
		line.Error("reconcile server")
		// The next server would fail the same way, a timeout at a time.
		if t.Down(ctx) {
			return nil
		}
	}
	if err := rec.GCOrphanNamespaces(ctx, allSlugs); err != nil {
		log.Printf("gc orphan namespaces (cluster %s): %v", c.Slug, err)
		line.Error("gc orphan namespaces")
	}
	// Managed (Quetzal-owned) database hosts live on the local cluster.
	if c.InCluster {
		if err := rec.ReconcileDatabaseHosts(ctx); err != nil {
			log.Printf("reconcile database hosts: %v", err)
		}
	}
	return nil
}
