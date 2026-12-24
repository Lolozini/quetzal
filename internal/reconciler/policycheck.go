package reconciler

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/lolozini/quetzal/internal/models"
)

const (
	// PolicyCheckNamespace is where the check of NetworkPolicies runs. It has the
	// prefix the control plane's account is held to; a slug never begins with a
	// hyphen, so no server's namespace can have this name.
	PolicyCheckNamespace = "quetzal-srv--network-check"
	policyCheckName      = "network-check"
	// policyCheckControl is the same pod without the policy.
	policyCheckControl = policyCheckName + "-control"
	policyCheckLabel   = "quetzal.io/network-check"

	// PolicyCheckMode is the QUETZAL_MODE that makes the activator's binary the
	// check: it dials the API server, which its policy denies it, and writes
	// what came of it as its termination message.
	PolicyCheckMode = "policy-check"
	// What it writes: the last dials were all refused passage, or all got
	// through.
	PolicyCheckBlocked = "blocked"
	PolicyCheckOpen    = "open"
)

// policyCheckDeadline bounds the pod: image pull and dials.
const policyCheckDeadline = 5 * time.Minute

// policyCheckLimit bounds the whole check, so that a namespace older than this
// is one a check left.
const policyCheckLimit = policyCheckDeadline + time.Minute

// errPolicyCheckElsewhere is another instance's check, which may be under way.
var errPolicyCheckElsewhere = errors.New("another instance is checking")

// CheckNetworkPolicies finds out whether the cluster applies NetworkPolicies. A
// network plugin that does not accepts them all the same, and every server is
// then open to the others and to the cluster, with nothing to show for it.
//
// A pod under a policy that denies it everything dials the API server. Getting
// through is proof that policies are not applied. Not getting through is proof
// that they are only if the policy is what stopped it: a second pod, on the same
// node and under no policy, has to get through at the same time. When it does not
// either, the check cannot tell.
//
// It blocks until the pods are done, poll being the time between two looks, and
// removes what it made.
func (r *Reconciler) CheckNetworkPolicies(ctx context.Context, poll time.Duration) (models.PolicyEnforcement, error) {
	if r.ActivatorImage == "" {
		return "", nil // no image to run it with
	}
	labels := map[string]string{managedByLabel: managedByValue}
	// One left by a check that was cut short goes away first: a Job is not run
	// twice, and a namespace being deleted takes nothing new.
	if err := r.removePolicyCheck(ctx, poll); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, policyCheckLimit)
	defer cancel()
	if err := r.ensureOwnedNamespace(ctx, PolicyCheckNamespace, labels); err != nil {
		return "", err
	}
	defer func() {
		// Even when ctx is over, but not for long.
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		_ = r.deletePolicyCheckNamespace(dctx)
	}()
	r.ensureRoleBinding(ctx, PolicyCheckNamespace)
	// The policy first: the pod never runs without it.
	if err := r.Client.Create(ctx, buildPolicyCheckPolicy(labels)); err != nil {
		return "", fmt.Errorf("create the policy: %w", err)
	}
	for _, name := range []string{policyCheckControl, policyCheckName} {
		if err := r.Client.Create(ctx, buildPolicyCheckJob(name, labels, r.ActivatorImage)); err != nil {
			return "", fmt.Errorf("create job %s: %w", name, err)
		}
	}
	for {
		said, done, err := r.policyCheckResult(ctx)
		if err != nil || done {
			return said, err
		}
		if err := sleep(ctx, poll); err != nil {
			return "", fmt.Errorf("the check's pods did not finish: %w", err)
		}
	}
}

// policyCheckResult reads what the check's pods wrote, once that settles it.
func (r *Reconciler) policyCheckResult(ctx context.Context) (said models.PolicyEnforcement, done bool, err error) {
	var pods corev1.PodList
	if err := r.Client.List(ctx, &pods, client.InNamespace(PolicyCheckNamespace)); err != nil {
		return "", false, err
	}
	wrote := map[string]string{}
	for i := range pods.Items {
		p := &pods.Items[i]
		for _, cs := range p.Status.ContainerStatuses {
			end := cs.State.Terminated
			if end == nil {
				continue
			}
			m := strings.TrimSpace(end.Message)
			if m != PolicyCheckBlocked && m != PolicyCheckOpen {
				return "", true, fmt.Errorf("the check's pod %s ended with %d and %.200q", p.Name, end.ExitCode, end.Message)
			}
			wrote[p.Labels[policyCheckLabel]] = m
		}
		if p.Status.Phase == corev1.PodFailed {
			return "", true, fmt.Errorf("the check's pod %s failed: %s %.200s", p.Name, p.Status.Reason, p.Status.Message)
		}
	}
	switch fenced, control := wrote[policyCheckName], wrote[policyCheckControl]; {
	case fenced == PolicyCheckOpen:
		return models.PoliciesIgnored, true, nil
	case control == PolicyCheckBlocked:
		return "", true, fmt.Errorf("a pod under no policy does not reach the API server either")
	case fenced == PolicyCheckBlocked && control == PolicyCheckOpen:
		return models.PoliciesEnforced, true, nil
	}
	return "", false, nil
}

// removePolicyCheck deletes a namespace an earlier check left, and waits for it
// to be gone, or for the check of another instance to end.
func (r *Reconciler) removePolicyCheck(ctx context.Context, poll time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, policyCheckLimit+time.Minute)
	defer cancel()
	for {
		err := r.deletePolicyCheckNamespace(ctx)
		if apierrors.IsNotFound(err) {
			return nil
		}
		if err != nil && !errors.Is(err, errPolicyCheckElsewhere) {
			return err
		}
		if err := sleep(ctx, poll); err != nil {
			return fmt.Errorf("namespace %s is still there: %w", PolicyCheckNamespace, err)
		}
	}
}

// deletePolicyCheckNamespace deletes the check's namespace, and returns the API's
// not-found once there is none. Another instance's is left to it for as long as
// its check may last. After that nobody else will: an uninstall takes the
// controller's rights away with it, and so leaves the namespace of a check that
// was under way.
func (r *Reconciler) deletePolicyCheckNamespace(ctx context.Context) error {
	var ns corev1.Namespace
	if err := r.Client.Get(ctx, client.ObjectKey{Name: PolicyCheckNamespace}, &ns); err != nil {
		return err
	}
	if ns.Labels[managedByLabel] != managedByValue {
		return fmt.Errorf("namespace %s exists and Quetzal did not make it", PolicyCheckNamespace)
	}
	if err := r.checkNamespaceOwner(&ns, nil); err != nil && time.Since(ns.CreationTimestamp.Time) < policyCheckLimit {
		return fmt.Errorf("%w: %w", errPolicyCheckElsewhere, err)
	}
	if ns.DeletionTimestamp != nil {
		return nil
	}
	return client.IgnoreNotFound(r.Client.Delete(ctx, &ns, client.Preconditions{UID: &ns.UID}))
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// buildPolicyCheckPolicy denies the check's pod everything, and its control
// nothing.
func buildPolicyCheckPolicy(labels map[string]string) *networkingv1.NetworkPolicy {
	return &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: policyCheckName, Namespace: PolicyCheckNamespace, Labels: labels},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{policyCheckLabel: policyCheckName}},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress},
		},
	}
}

func buildPolicyCheckJob(name string, labels map[string]string, image string) *batchv1.Job {
	podLabels := maps.Clone(labels)
	podLabels[policyCheckLabel] = name
	var affinity *corev1.Affinity
	if name != policyCheckControl {
		// Another node's network would prove nothing of this one's.
		affinity = &corev1.Affinity{PodAffinity: &corev1.PodAffinity{
			RequiredDuringSchedulingIgnoredDuringExecution: []corev1.PodAffinityTerm{{
				LabelSelector: &metav1.LabelSelector{MatchLabels: map[string]string{policyCheckLabel: policyCheckControl}},
				TopologyKey:   corev1.LabelHostname,
			}},
		}}
	}
	no, yes := false, true
	once, deadline := int32(0), int64(policyCheckDeadline/time.Second)
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: PolicyCheckNamespace, Labels: labels},
		Spec: batchv1.JobSpec{
			BackoffLimit:          &once,
			ActiveDeadlineSeconds: &deadline,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: podLabels},
				Spec: corev1.PodSpec{
					Affinity:                     affinity,
					RestartPolicy:                corev1.RestartPolicyNever,
					AutomountServiceAccountToken: &no,
					SecurityContext: &corev1.PodSecurityContext{
						RunAsNonRoot:   &yes,
						RunAsUser:      &distrolessNonrootUID,
						SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
					},
					Containers: []corev1.Container{{
						Name:            policyCheckName,
						Image:           image,
						ImagePullPolicy: systemPullPolicy(image),
						Command:         []string{activatorBinary},
						Env:             []corev1.EnvVar{{Name: "QUETZAL_MODE", Value: PolicyCheckMode}},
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
