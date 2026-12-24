package reconciler

import (
	"context"
	"errors"
	"net"
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/lolozini/quetzal/internal/models"
)

func internetExcept(t *testing.T, cl client.Client, ns, name string) []string {
	t.Helper()
	var np networkingv1.NetworkPolicy
	if err := cl.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: name}, &np); err != nil {
		t.Fatal(err)
	}
	for _, rule := range np.Spec.Egress {
		for _, to := range rule.To {
			if to.IPBlock != nil && to.IPBlock.CIDR == "0.0.0.0/0" {
				return to.IPBlock.Except
			}
		}
	}
	t.Fatalf("%s has no internet rule", name)
	return nil
}

// A node with a public address is still the cluster's, not the internet's.
func TestNodesAreNotPartOfTheInternet(t *testing.T) {
	_, st, cl, srv, _ := runningServer(t)
	node := func(name string, addrs ...string) *corev1.Node {
		n := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}}
		for _, a := range addrs {
			n.Status.Addresses = append(n.Status.Addresses, corev1.NodeAddress{Type: corev1.NodeExternalIP, Address: a})
		}
		return n
	}
	for _, n := range []*corev1.Node{node("b", "203.0.113.9", "10.0.0.9", "2001:db8::9", "b.example.org"), node("a", "203.0.113.4", "203.0.113.9")} {
		if err := cl.Create(context.Background(), n); err != nil {
			t.Fatal(err)
		}
	}
	r := New(cl, st) // as each pass makes it
	reconcileOK(t, r, srv.ID)
	want := append(slices.Clone(privateRanges), "203.0.113.4/32", "203.0.113.9/32")
	for _, name := range []string{"quetzal-default", JobsPolicyName} {
		if got := internetExcept(t, cl, srv.Namespace, name); !slices.Equal(got, want) {
			t.Errorf("%s leaves out %v, want %v", name, got, want)
		}
	}
	// A database there is reached like one at a private address, on its port.
	host := &models.DatabaseHost{Name: "on-the-node", Host: "203.0.113.4", Port: 3306, AddressTrusted: true}
	if peers := r.dbHostPeers(host); len(peers) != 1 || peers[0].CIDR != "203.0.113.4/32" || peers[0].Port != 3306 {
		t.Errorf("the way to a database on a node = %+v", peers)
	}
	if _, ok := r.dbHostPeer(net.ParseIP("198.51.100.1"), 3306); ok {
		t.Error("a public address that is no node's got a rule")
	}
}

// Nodes that cannot be read stop the pass, as a policy that cannot be written.
func TestUnreadableNodesStopThePass(t *testing.T) {
	_, st, cl, srv, _ := runningServer(t)
	broken := interceptor.NewClient(cl.(client.WithWatch), interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if _, ok := list.(*corev1.NodeList); ok {
				return errors.New("timeout")
			}
			return c.List(ctx, list, opts...)
		},
	})
	if err := New(broken, st).ReconcileServer(context.Background(), srv.ID); err == nil {
		t.Error("the pass went on without knowing the nodes")
	}
}
