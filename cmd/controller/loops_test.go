package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/lolozini/quetzal/internal/cluster"
	"github.com/lolozini/quetzal/internal/clusterloop"
	"github.com/lolozini/quetzal/internal/metrics"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/reconciler"
	"github.com/lolozini/quetzal/internal/store"
	"github.com/lolozini/quetzal/internal/testdb"
)

func kubeconfig(url string) string {
	return fmt.Sprintf(`apiVersion: v1
kind: Config
clusters: [{name: c, cluster: {server: %q}}]
users: [{name: u, user: {token: t}}]
contexts: [{name: x, context: {cluster: c, user: u}}]
current-context: x
`, url)
}

// A cluster that accepts connections and never answers cost every call its
// timeout, fifteen a server, on the one loop that all the clusters shared.
func TestAMuteClusterDoesNotStopTheOthers(t *testing.T) {
	st, err := store.Open(store.Config{Driver: store.Driver(testdb.Driver()), DSN: testdb.DSN(t, "c.db"), Silent: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}

	// Takes connections, says nothing.
	mute, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer mute.Close()
	// Refuses whatever it is asked, which is an answer: its passes go on.
	var reconciled atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/version" {
			fmt.Fprint(w, `{"gitVersion":"v1.37.0"}`)
			return
		}
		if r.URL.Path != "/api/v1/nodes" {
			reconciled.Add(1)
		}
		http.Error(w, "no", http.StatusForbidden)
	}))
	defer up.Close()

	tmpl, err := st.UpsertTemplate(&models.Template{Slug: "game", Name: "Game"})
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]uint{}
	for slug, url := range map[string]string{"mute": "http://" + mute.Addr().String(), "up": up.URL} {
		c := &models.Cluster{Slug: slug, Name: slug}
		if err := st.CreateCluster(c, kubeconfig(url)); err != nil {
			t.Fatal(err)
		}
		ids[slug] = c.ID
		for i := range 3 {
			s := fmt.Sprintf("%s-%d", slug, i)
			if err := st.CreateServer(&models.Server{Slug: s, Namespace: "quetzal-srv-" + s, ClusterID: c.ID,
				TemplateID: tmpl.ID, TemplateVersion: tmpl.Version}); err != nil {
				t.Fatal(err)
			}
		}
	}

	reg := cluster.New(st, cluster.Clients{})
	reg.RequestTimeout = 30 * time.Second
	d := &deps{st: st, reg: reg, resync: 20 * time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { d.run(ctx); close(done) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("the loops did not stop")
		}
	}()

	// Well under the ten seconds the mute cluster takes to be found so.
	var c *models.Cluster
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if c, err = st.GetCluster(ids["up"]); err == nil && c.Reachable && reconciled.Load() > 20 {
			return
		}
	}
	t.Errorf("the cluster that answers: reachable=%v, %d calls; the mute one held it back", c.Reachable, reconciled.Load())
}

// What the check finds is what the panel shows of the cluster; one that could
// not tell leaves a warning up, and takes an assurance away.
func TestThePolicyCheckIsRecorded(t *testing.T) {
	st, err := store.Open(store.Config{Driver: store.Driver(testdb.Driver()), DSN: testdb.DSN(t, "check.db"), Silent: true, SecretKey: []byte("0123456789abcdef0123456789abcdef")})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	c, err := st.EnsureLocalCluster()
	if err != nil {
		t.Fatal(err)
	}
	d := &deps{st: st, activator: activatorConfig{image: "quetzal:test"}}
	said := ""
	clients := cluster.Clients{Client: fake.NewClientBuilder().WithScheme(clientgoscheme.Scheme).WithInterceptorFuncs(interceptor.Funcs{
		Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if _, ok := obj.(*batchv1.Job); !ok {
				return cl.Create(ctx, obj, opts...)
			}
			message := said
			if strings.HasSuffix(obj.GetName(), "-control") {
				message = reconciler.PolicyCheckOpen
			}
			return cl.Create(ctx, &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: obj.GetName(), Namespace: obj.GetNamespace(), Labels: obj.(*batchv1.Job).Spec.Template.Labels},
				Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
					State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Message: message}},
				}}},
			})
		},
	}).Build()}
	for _, step := range []struct {
		said string
		want models.PolicyEnforcement
	}{
		{reconciler.PolicyCheckOpen, models.PoliciesIgnored},
		{"", models.PoliciesIgnored},
		{reconciler.PolicyCheckBlocked, models.PoliciesEnforced},
		{"", ""},
	} {
		said = step.said
		now, err := st.GetCluster(c.ID)
		if err != nil {
			t.Fatal(err)
		}
		d.checkPolicies(context.Background(), *now, clients)
		// The fake keeps the objects of a namespace that is deleted.
		if err := clients.Client.DeleteAllOf(context.Background(), &corev1.Pod{}, client.InNamespace(reconciler.PolicyCheckNamespace)); err != nil {
			t.Fatal(err)
		}
		if err := clients.Client.DeleteAllOf(context.Background(), &networkingv1.NetworkPolicy{}, client.InNamespace(reconciler.PolicyCheckNamespace)); err != nil {
			t.Fatal(err)
		}
		if got, _ := st.GetCluster(c.ID); got.NetworkPolicies != step.want {
			t.Errorf("after %q: %q, want %q", step.said, got.NetworkPolicies, step.want)
		}
	}
}

// The check runs once for as long as this replica leads, again on the cluster new
// credentials lead to, and only when asked to.
func TestThePolicyCheckRunsOnce(t *testing.T) {
	for _, asked := range []bool{true, false} {
		st, err := store.Open(store.Config{Driver: store.Driver(testdb.Driver()), DSN: testdb.DSN(t, "once.db"), Silent: true, SecretKey: []byte("0123456789abcdef0123456789abcdef")})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Migrate(); err != nil {
			t.Fatal(err)
		}
		c, err := st.EnsureLocalCluster()
		if err != nil {
			t.Fatal(err)
		}
		var looks atomic.Int32
		clients := cluster.Clients{Client: fake.NewClientBuilder().WithScheme(clientgoscheme.Scheme).WithInterceptorFuncs(interceptor.Funcs{
			Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if key.Name == reconciler.PolicyCheckNamespace {
					looks.Add(1)
					return errors.New("no")
				}
				return cl.Get(ctx, key, obj, opts...)
			},
		}).Build()}
		d := &deps{st: st, reg: cluster.New(st, clients), activator: activatorConfig{image: "quetzal:test"}, policyCheck: asked}
		ctx, cancel := context.WithCancel(context.Background())
		pass := d.clusterPass(ctx, *c, metrics.NewLoop().NewLine(c.Slug), func() {})
		for range 5 {
			pass(ctx, &clusterloop.Turn{Kicked: true})
		}
		time.Sleep(200 * time.Millisecond) // it runs beside the loop
		if got, want := looks.Load(), map[bool]int32{true: 1}[asked]; got != want {
			t.Errorf("asked %v: %d checks in five passes, want %d", asked, got, want)
		}
		if err := st.UpdateCluster(c.ID, c.Name, "another", nil, nil); err != nil {
			t.Fatal(err)
		}
		for range 5 {
			pass(ctx, &clusterloop.Turn{Kicked: true})
		}
		time.Sleep(200 * time.Millisecond)
		cancel()
		if got, want := looks.Load(), map[bool]int32{true: 2}[asked]; got != want {
			t.Errorf("asked %v: %d checks once the credentials changed, want %d", asked, got, want)
		}
	}
}
