package models

import "time"

// Cluster is a Kubernetes cluster Quetzal can deploy servers to. The local
// cluster (InCluster) is the one the control plane itself runs in / is
// configured for and stores no credentials; remote clusters are reached via a
// stored kubeconfig, encrypted at rest and never returned by the API.
type Cluster struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`

	Slug string `gorm:"uniqueIndex;size:190" json:"slug"`
	Name string `json:"name"`

	// InCluster marks the control plane's own cluster: it uses the process's
	// in-cluster / default kubeconfig, so no credentials are stored.
	InCluster bool `json:"inCluster"`

	// KubeconfigEnc holds a remote cluster's kubeconfig, encrypted at rest.
	// Never serialized to API clients.
	KubeconfigEnc string `json:"-"`

	// DefaultStorageClass is the storageClass new servers on this cluster use for
	// their data PVC. Empty means the cluster's own default storageClass. It is
	// admin-controlled (chosen from the cluster's actual storageClasses), not set
	// per server by tenants.
	DefaultStorageClass string `json:"defaultStorageClass,omitempty"`

	// EndpointHost is the hostname published to players for servers on this
	// cluster, overriding the panel-wide setting. Each cluster has its own nodes,
	// so a single global name would send players on one cluster to another's.
	// Empty falls back to the global setting, then to the detected node address.
	EndpointHost string `json:"endpointHost,omitempty"`

	// Observed status, refreshed on demand and periodically by the controller.
	Reachable     bool       `json:"reachable"`
	Version       string     `json:"version,omitempty"`
	NodeCount     int        `json:"nodeCount,omitempty"`
	LastCheckedAt *time.Time `json:"lastCheckedAt,omitempty"`
	StatusMessage string     `json:"statusMessage,omitempty"`

	// NetworkPolicies is whether the cluster applies NetworkPolicies, found out
	// by the controller when it starts (reconciler.CheckNetworkPolicies). Empty
	// until it could tell.
	NetworkPolicies PolicyEnforcement `gorm:"size:16" json:"networkPolicies,omitempty"`
}

// PolicyEnforcement is what a cluster does of its NetworkPolicies.
type PolicyEnforcement string

const (
	PoliciesEnforced PolicyEnforcement = "enforced"
	// PoliciesIgnored is a network plugin that takes the policies and does not
	// apply them: nothing separates the servers.
	PoliciesIgnored PolicyEnforcement = "ignored"
)
