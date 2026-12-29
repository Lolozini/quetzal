package reconciler

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/lolozini/quetzal/internal/models"
)

// A database on an external host at a private address -- a MariaDB on the LAN,
// or in the cluster -- was out of reach of the servers given a database on it:
// the default policy denies the private address space, and only a host named
// by a literal address got a way through, on every port of it. A host named by
// DNS got none, and nothing said so: the user was handed an address that never
// answered.
//
// Servers now reach an external host's database port, and nothing else of it,
// however it is named. A public address needs nothing: the internet rule
// covers it.

// neverReached are addresses no database is given a way to, whatever a host
// says: link-local, which holds the cloud metadata endpoint, and loopback.
// fd00:ec2::254 is the instance metadata endpoint over IPv6 on EC2, inside the
// unique-local range a private network otherwise uses.
var neverReached = mustCIDRs("169.254.0.0/16", "127.0.0.0/8", "fe80::/10", "::1/128", "fd00:ec2::254/128", azureHost)

// neverReachedNamespace reports namespaces whose Services no database host
// leads to, whoever set its address: the cluster's own, the control plane's,
// and the other servers'. A host named <service>.kube-system.svc gave a game
// server a way into kube-system on the port of the host's choosing.
func (r *Reconciler) neverReachedNamespace(ns string) bool {
	switch {
	case ns == "kube-system", ns == "kube-public", ns == "kube-node-lease":
		return true
	case r.ControlPlaneNamespace != "" && ns == r.ControlPlaneNamespace:
		return true
	}
	return strings.HasPrefix(ns, "quetzal-srv-")
}

// needsPeer are the addresses the internet rule does not cover: the private
// ranges it excludes, and IPv6, which it does not include at all.
var needsPeer = mustCIDRs(privateRanges...)

func mustCIDRs(cidrs ...string) []*net.IPNet {
	out := make([]*net.IPNet, 0, len(cidrs))
	for _, c := range cidrs {
		_, n, err := net.ParseCIDR(c)
		if err != nil {
			panic(err)
		}
		out = append(out, n)
	}
	return out
}

func inAny(ip net.IP, nets []*net.IPNet) bool {
	for _, n := range nets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// outsideInternetRule reports whether an IPv4 address is one the internet rule
// leaves out: a private one, or a node's own.
func (r *Reconciler) outsideInternetRule(ip net.IP) bool {
	r.nodesMu.Lock()
	defer r.nodesMu.Unlock()
	return inAny(ip, needsPeer) || inAny(ip, r.nodes)
}

// readNodes reads the public IPv4 addresses of the cluster's nodes, once a pass.
// A machine rented with a public address has it for its node's: the kubelet, the
// API server and whatever else listens there would be part of the internet.
func (r *Reconciler) readNodes(ctx context.Context) error {
	r.nodesMu.Lock()
	defer r.nodesMu.Unlock()
	if r.nodesRead {
		return nil
	}
	var list corev1.NodeList
	if err := r.Client.List(ctx, &list); err != nil {
		if !apierrors.IsForbidden(err) {
			return fmt.Errorf("list nodes: %w", err)
		}
		r.warnOnce("nodes-forbidden", "cannot list the cluster's nodes (%v): if they have public addresses, game servers can reach them", err)
	}
	seen := map[string]bool{}
	var found []string
	for i := range list.Items {
		for _, a := range list.Items[i].Status.Addresses {
			ip := net.ParseIP(a.Address).To4()
			if ip == nil || inAny(ip, needsPeer) || seen[ip.String()] {
				continue
			}
			seen[ip.String()] = true
			found = append(found, ip.String()+"/32")
		}
	}
	sort.Strings(found) // the same policy whatever the order they are listed in
	r.nodes, r.nodesRead = mustCIDRs(found...), true
	return nil
}

// nodePeers takes the nodes readNodes found out of the internet rule.
func (r *Reconciler) nodePeers() []EgressPeer {
	r.nodesMu.Lock()
	defer r.nodesMu.Unlock()
	var peers []EgressPeer
	for _, n := range r.nodes {
		peers = append(peers, EgressPeer{CIDR: n.String(), Deny: true})
	}
	return peers
}

// dbHostPeer is the way to one address of a database host, if it needs one.
func (r *Reconciler) dbHostPeer(ip net.IP, port int32) (EgressPeer, bool) {
	if inAny(ip, neverReached) || (ip.To4() != nil && !r.outsideInternetRule(ip)) {
		return EgressPeer{}, false
	}
	bits := 128
	if ip.To4() != nil {
		ip, bits = ip.To4(), 32
	}
	return EgressPeer{CIDR: (&net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)}).String(), Port: port}, true
}

// dbHostPeers lists the ways servers reach an external database host: its
// database port at each private address it has. A Service of the cluster
// named in full (<service>.<namespace>.svc...) is reached through its
// namespace, a ClusterIP being translated to the pod behind it before policy
// applies; any other name is looked up, and again on later passes, since what
// it points to may move.
//
// Only a host whose addresses a superadmin set (AddressTrusted) is reached
// at a private address or a Service; a public one needs nothing. A Service in
// a managed database's namespace is a database by construction, and one in
// a namespace never reached is refused to every host.
func (r *Reconciler) dbHostPeers(h *models.DatabaseHost) []EgressPeer {
	host, port := strings.TrimSpace(h.ConnectHost), h.ConnectPort
	if host == "" {
		host = strings.TrimSpace(h.Host)
	}
	if port == 0 {
		port = h.Port
	}
	if host == "" || port <= 0 || port > 65535 {
		return nil
	}
	p := int32(port)
	// Refused under any domain, a cluster's own being whatever it was given.
	if ns, _, ok := splitService(host); ok && r.neverReachedNamespace(ns) {
		r.warnOnce("dbhost-ns-"+ns, "database host %q names a Service in namespace %s, which servers are never given a way to", h.Name, ns)
		return nil
	}
	if ns, ok := r.serviceNamespace(host); ok {
		switch {
		case models.IsManagedDBNamespace(ns), h.AddressTrusted:
			return []EgressPeer{{Namespace: ns, Port: p}}
		}
		r.warnUntrusted(h)
		return nil
	}
	if !h.AddressTrusted {
		// A public address needs no rule; a private one is not opened.
		if ip := net.ParseIP(host); ip == nil || r.outsideInternetRule(ip) {
			r.warnUntrusted(h)
		}
		return nil
	}
	if ip := net.ParseIP(host); ip != nil {
		if peer, ok := r.dbHostPeer(ip, p); ok {
			return []EgressPeer{peer}
		}
		return nil
	}
	var peers []EgressPeer
	for _, ip := range r.lookup(host) {
		if peer, ok := r.dbHostPeer(ip, p); ok {
			peers = append(peers, peer)
		}
	}
	return peers
}

// warnUntrusted says, once per host, why servers do not reach it.
func (r *Reconciler) warnUntrusted(h *models.DatabaseHost) {
	r.warnOnce(fmt.Sprintf("dbhost-untrusted-%d", h.ID),
		"database host %q: servers are not given a way to its private or in-cluster address until a superadmin saves its addresses", h.Name)
}

// serviceNamespace returns the namespace of a Service named in full:
// <service>.<namespace>.svc, possibly followed by the cluster's domain. Under
// any other domain it is a name like another, looked up like one: whoever owns
// svc.example.com chose what comes before it, and that opened the way to a
// namespace of this cluster.
func (r *Reconciler) serviceNamespace(host string) (string, bool) {
	ns, domain, ok := splitService(host)
	if !ok || (domain != "" && domain != "cluster.local" && domain != r.ClusterDomain) {
		return "", false
	}
	return ns, true
}

// splitService reads <service>.<namespace>.svc[.<domain>].
func splitService(host string) (ns, domain string, ok bool) {
	labels := strings.SplitN(strings.TrimSuffix(strings.ToLower(host), "."), ".", 4)
	if len(labels) < 3 || labels[2] != "svc" || labels[0] == "" || labels[1] == "" {
		return "", "", false
	}
	if len(labels) == 4 {
		domain = labels[3]
	}
	return labels[1], domain, true
}

// hostLookupTTL is how long a database host's addresses are reused, so a
// resync of every server does not ask DNS for each of them.
const hostLookupTTL = time.Minute

type hostAddrs struct {
	ips     []net.IP
	expires time.Time
}

// lookup resolves a host's name -- a database host's, the backup target's, the
// panel's -- through a short cache. A name that does not resolve gives no way
// through, and is said in the log. A lookup that fails otherwise, as when the
// DNS server restarts, says nothing of the host: the addresses known last stand.
func (r *Reconciler) lookup(host string) []net.IP {
	r.lookupMu.Lock()
	known, ok := r.lookups[host]
	r.lookupMu.Unlock()
	if ok && time.Now().Before(known.expires) {
		return known.ips
	}

	resolve := r.Resolve
	if resolve == nil {
		resolve = func(ctx context.Context, host string) ([]net.IP, error) {
			return net.DefaultResolver.LookupIP(ctx, "ip", host)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ips, err := resolve(ctx, host)
	var said *net.DNSError
	if err != nil && len(known.ips) > 0 && !(errors.As(err, &said) && said.IsNotFound) {
		log.Printf("host %q could not be looked up, its last known addresses stand: %v", host, err)
		ips = known.ips
	} else if err != nil {
		log.Printf("host %q does not resolve, so no pod of a server can reach it: %v", host, err)
		ips = nil
	}
	r.lookupMu.Lock()
	if r.lookups == nil {
		r.lookups = map[string]hostAddrs{}
	}
	r.lookups[host] = hostAddrs{ips: ips, expires: time.Now().Add(hostLookupTTL)}
	r.lookupMu.Unlock()
	return ips
}

// lookupState holds the lookup cache; embedded in Reconciler.
type lookupState struct {
	lookupMu sync.Mutex
	lookups  map[string]hostAddrs
	// Resolve looks a host name up; net.DefaultResolver when nil. Replaceable
	// in tests.
	Resolve func(ctx context.Context, host string) ([]net.IP, error)
}
