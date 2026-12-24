package reconciler

import (
	"context"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/lolozini/quetzal/internal/egg"
	"github.com/lolozini/quetzal/internal/models"
)

// checkCluster is a cluster whose check pod ends with the message said, and the
// one under no policy with control.
func checkCluster(t *testing.T, said, control string, objs ...client.Object) client.Client {
	t.Helper()
	return fake.NewClientBuilder().WithScheme(clientgoscheme.Scheme).WithObjects(objs...).
		WithInterceptorFuncs(interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if err := c.Create(ctx, obj, opts...); err != nil {
					return err
				}
				job, ok := obj.(*batchv1.Job)
				if !ok {
					return nil
				}
				// What the pod is denied is there before it is.
				var policies networkingv1.NetworkPolicyList
				if err := c.List(ctx, &policies, client.InNamespace(job.Namespace)); err != nil {
					return err
				}
				if len(policies.Items) != 1 || len(policies.Items[0].Spec.PolicyTypes) != 2 || policies.Items[0].Spec.Egress != nil {
					t.Errorf("the check's pod starts under %+v", policies.Items)
				}
				sel, err := metav1.LabelSelectorAsSelector(&policies.Items[0].Spec.PodSelector)
				if err != nil {
					return err
				}
				said, tmpl := said, job.Spec.Template
				if !sel.Matches(labels.Set(tmpl.Labels)) {
					said = control
				} else if a := tmpl.Spec.Affinity; a == nil || a.PodAffinity == nil {
					t.Error("the check's pod may run on another node than its control")
				}
				return c.Create(ctx, &corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{Name: job.Name, Namespace: job.Namespace, Labels: tmpl.Labels},
					Spec:       job.Spec.Template.Spec,
					Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
						State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Message: said}},
					}}},
				})
			},
		}).Build()
}

func TestCheckNetworkPolicies(t *testing.T) {
	for said, want := range map[string]models.PolicyEnforcement{
		"blocked": models.PoliciesEnforced,
		"open\n":  models.PoliciesIgnored,
	} {
		cl := checkCluster(t, said, "open")
		r := &Reconciler{Client: cl, InstanceID: "me", ActivatorImage: "quetzal:test"}
		got, err := r.CheckNetworkPolicies(context.Background(), time.Millisecond)
		if err != nil || got != want {
			t.Errorf("%q: %q, %v; want %q", said, got, err, want)
		}
		var ns corev1.Namespace
		if err := cl.Get(context.Background(), client.ObjectKey{Name: PolicyCheckNamespace}, &ns); !apierrors.IsNotFound(err) {
			t.Errorf("the check left its namespace: %v", err)
		}
	}
}

// A pod that could not say is not one that found the policies applied.
func TestCheckNetworkPoliciesThatCannotTell(t *testing.T) {
	for _, c := range []struct{ said, control string }{
		{"", "open"},
		{"blocked", ""},
		// A cluster where nothing gets through shows nothing of its policies.
		{"blocked", "blocked"},
	} {
		r := &Reconciler{Client: checkCluster(t, c.said, c.control), InstanceID: "me", ActivatorImage: "quetzal:test"}
		if got, err := r.CheckNetworkPolicies(context.Background(), time.Millisecond); err == nil || got != "" {
			t.Errorf("%+v: %q, %v", c, got, err)
		}
	}
	r := &Reconciler{Client: checkCluster(t, "blocked", "open"), InstanceID: "me"}
	if got, err := r.CheckNetworkPolicies(context.Background(), time.Millisecond); err != nil || got != "" {
		t.Errorf("without an image: %q, %v", got, err)
	}
}

// What a check cut short left is replaced, another instance's too once its check
// can no longer be running; what is not Quetzal's is left alone.
func TestCheckNetworkPoliciesFindsANamespace(t *testing.T) {
	ns := func(labels map[string]string) *corev1.Namespace {
		return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: PolicyCheckNamespace, Labels: labels}}
	}
	mine := ns(map[string]string{managedByLabel: managedByValue, InstanceLabel: "me"})
	r := &Reconciler{Client: checkCluster(t, "blocked", "open", mine), InstanceID: "me", ActivatorImage: "quetzal:test"}
	if got, err := r.CheckNetworkPolicies(context.Background(), time.Millisecond); err != nil || got != models.PoliciesEnforced {
		t.Errorf("with a leftover: %q, %v", got, err)
	}
	others := func(age time.Duration) *corev1.Namespace {
		n := ns(map[string]string{managedByLabel: managedByValue, InstanceLabel: "other"})
		n.CreationTimestamp = metav1.NewTime(time.Now().Add(-age))
		return n
	}
	r.Client = checkCluster(t, "blocked", "open", others(policyCheckLimit+time.Second))
	if got, err := r.CheckNetworkPolicies(context.Background(), time.Millisecond); err != nil || got != models.PoliciesEnforced {
		t.Errorf("with what an uninstalled instance left: %q, %v", got, err)
	}
	for name, n := range map[string]*corev1.Namespace{
		"someone else's": ns(nil),
		"another's":      others(policyCheckLimit - time.Minute),
	} {
		cl := checkCluster(t, "blocked", "open", n)
		r := &Reconciler{Client: cl, InstanceID: "me", ActivatorImage: "quetzal:test"}
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		if _, err := r.CheckNetworkPolicies(ctx, time.Millisecond); err == nil {
			t.Errorf("%s namespace was used", name)
		}
		cancel()
		if err := cl.Get(context.Background(), client.ObjectKey{Name: PolicyCheckNamespace}, &corev1.Namespace{}); err != nil {
			t.Errorf("%s namespace: %v", name, err)
		}
	}
}

// Two instances that start together check one after the other.
func TestCheckNetworkPoliciesWaitsForAnother(t *testing.T) {
	n := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: PolicyCheckNamespace, CreationTimestamp: metav1.Now(),
		Labels: map[string]string{managedByLabel: managedByValue, InstanceLabel: "other"},
	}}
	cl := checkCluster(t, "blocked", "open", n)
	time.AfterFunc(50*time.Millisecond, func() { _ = cl.Delete(context.Background(), n) })
	r := &Reconciler{Client: cl, InstanceID: "me", ActivatorImage: "quetzal:test"}
	if got, err := r.CheckNetworkPolicies(context.Background(), time.Millisecond); err != nil || got != models.PoliciesEnforced {
		t.Errorf("after another instance's check: %q, %v", got, err)
	}
}

// The namespace is one the control plane's account may make, and no server's.
func TestPolicyCheckNamespaceIsNoServers(t *testing.T) {
	if !strings.HasPrefix(PolicyCheckNamespace, NamespaceFor("")) {
		t.Errorf("%s is outside what the admission policy allows", PolicyCheckNamespace)
	}
	if slug := strings.TrimPrefix(PolicyCheckNamespace, NamespaceFor("")); egg.Slugify(slug) == slug {
		t.Errorf("a server may be called %q", slug)
	}
}

// A pod that was stopped proves nothing until the one under no policy has got
// through: it is waited for, however long it takes, and a check that said
// "applied" meanwhile would say it of a cluster where nothing reaches the API.
func TestThePolicyCheckWaitsForItsControl(t *testing.T) {
	pod := func(name, said string) *corev1.Pod {
		p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: PolicyCheckNamespace, Labels: map[string]string{policyCheckLabel: name},
		}}
		state := corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}
		if said != "" {
			state = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Message: said}}
		}
		p.Status.ContainerStatuses = []corev1.ContainerStatus{{State: state}}
		return p
	}
	for _, c := range []struct {
		fenced, control string
		want            models.PolicyEnforcement
		done, fails     bool
	}{
		{fenced: PolicyCheckBlocked, control: ""},
		{fenced: "", control: PolicyCheckOpen},
		{fenced: "", control: ""},
		{fenced: PolicyCheckBlocked, control: PolicyCheckOpen, want: models.PoliciesEnforced, done: true},
		{fenced: PolicyCheckBlocked, control: PolicyCheckBlocked, done: true, fails: true},
		// Getting through needs no witness.
		{fenced: PolicyCheckOpen, control: "", want: models.PoliciesIgnored, done: true},
	} {
		r := &Reconciler{Client: fake.NewClientBuilder().WithScheme(clientgoscheme.Scheme).
			WithObjects(pod(policyCheckName, c.fenced), pod(policyCheckControl, c.control)).Build()}
		got, done, err := r.policyCheckResult(context.Background())
		if got != c.want || done != c.done || (err != nil) != c.fails {
			t.Errorf("pod %q, control %q: %q, done %v, %v; want %q, done %v, an error: %v",
				c.fenced, c.control, got, done, err, c.want, c.done, c.fails)
		}
	}
}
