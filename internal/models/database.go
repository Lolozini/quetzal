package models

import (
	"fmt"
	"regexp"
	"time"
)

// Database host kinds.
const (
	// DBHostExternal is a pre-existing MySQL/MariaDB server the admin registers
	// with admin credentials; Quetzal only provisions databases/users on it.
	DBHostExternal = "external"
	// DBHostManaged is a MariaDB instance Quetzal deploys and owns in-cluster
	// (Deployment + PVC + Service + Secret), exposed as a host of the registry.
	DBHostManaged = "managed"
)

// TLS modes of the control plane's admin connection to an external host
// (DatabaseHost.TLSMode). That connection carries the host administrator's
// login and every database password the panel sets, so anything short of a
// verified certificate is an administrator's explicit choice.
const (
	// DBTLSVerify, the default (also when empty), requires TLS and verifies the
	// server's certificate and name, against TLSCA when set.
	DBTLSVerify = "verify"
	// DBTLSSkipVerify requires TLS but accepts any certificate: it keeps out a
	// passive observer, not someone who can intercept the connection.
	DBTLSSkipVerify = "skip-verify"
	// DBTLSDisabled connects without TLS: the admin login and every database
	// password cross the network in plaintext.
	DBTLSDisabled = "disabled"
)

// MaxDatabaseConnections is how many connections the account of one database
// may have open at a time. The servers given a database on a host share its
// connections, 151 on a MariaDB left as it comes: without a limit, one server
// could take them all. A plugin's pool is 10 connections, as a rule.
const MaxDatabaseConnections = 50

// MaxDatabasesPerServer bounds how many databases one server may have, on all
// hosts together: they are shared by every tenant, and a host has no limit of
// its own unless its administrator sets one.
const MaxDatabasesPerServer = 10

// DatabaseHost is a MySQL/MariaDB server Quetzal can provision databases on.
// Admin credentials are stored encrypted at rest and never returned by the API.
type DatabaseHost struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`

	Name string `json:"name"`
	Kind string `gorm:"size:16" json:"kind"` // external | managed

	// Host/Port the control plane uses to administer the server. For a managed
	// host this is the in-cluster Service DNS name.
	Host string `json:"host"`
	Port int    `json:"port"`

	// ConnectHost/ConnectPort is what is handed to game servers and shown to
	// users. Defaults to Host/Port; lets an admin advertise a different address
	// (e.g. a public name) than the one used to administer.
	ConnectHost string `json:"connectHost"`
	ConnectPort int    `json:"connectPort"`

	// Admin credentials used to CREATE DATABASE/USER. AdminPasswordEnc is
	// encrypted at rest and never serialized.
	AdminUser        string `json:"adminUser"`
	AdminPasswordEnc string `json:"-"`

	// TLSMode is how the admin connection to an external host is protected:
	// DBTLSVerify (empty means the same), DBTLSSkipVerify or DBTLSDisabled. A
	// managed host is reached in-cluster and ignores it.
	TLSMode string `gorm:"size:16" json:"tlsMode"`
	// TLSCA is PEM CA certificates the host's certificate must chain to in
	// DBTLSVerify mode, in place of the system roots (e.g. a private CA).
	TLSCA string `json:"tlsCA,omitempty"`

	// MaxDatabases caps how many databases may live on this host (0 = unlimited).
	MaxDatabases int `json:"maxDatabases"`

	// AddressTrusted is set when a superadmin last set the host's addresses
	// (Host, Port, ConnectHost, ConnectPort): only then do servers given a
	// database on it reach it at a private address or a Service of the cluster.
	// An administrator holding only the database-hosts permission otherwise
	// opened the servers' egress, deny-by-default, to any namespace or private
	// address on a port of their choosing. Read-only in the API.
	AddressTrusted bool `json:"addressTrusted"`

	// Managed-host fields (Kind == managed): the controller reconciles a MariaDB
	// workload from these. ClusterID selects the target cluster.
	ClusterID   uint   `json:"clusterId,omitempty"`
	Namespace   string `json:"namespace,omitempty"`
	Image       string `json:"image,omitempty"`
	StorageSize string `json:"storageSize,omitempty"`

	// Observed status, refreshed on test/connect.
	Reachable     bool       `json:"reachable"`
	StatusMessage string     `json:"statusMessage,omitempty"`
	LastCheckedAt *time.Time `json:"lastCheckedAt,omitempty"`
}

var managedDBNamespacePattern = regexp.MustCompile(`^quetzal-db-[a-z0-9][a-z0-9-]{0,48}$`)

// ManagedNamespace preserves a valid stored namespace, including legacy names.
// Invalid names fall back to the host ID rather than targeting another workload.
// Store reservations and reconciliation must use the same effective name.
func (h *DatabaseHost) ManagedNamespace() string {
	if IsManagedDBNamespace(h.Namespace) {
		return h.Namespace
	}
	return fmt.Sprintf("quetzal-db-%d", h.ID)
}

// IsManagedDBNamespace reports whether Quetzal may own this database namespace.
func IsManagedDBNamespace(name string) bool {
	return managedDBNamespacePattern.MatchString(name)
}

// AdminAddr returns the host:port the control plane administers the server on.
func (h *DatabaseHost) AdminAddr() (string, int) {
	return h.Host, h.Port
}

// ClientHost/ClientPort return the address handed to servers/users (falls back
// to the admin address when no separate connect address is set).
func (h *DatabaseHost) ClientHost() string {
	if h.ConnectHost != "" {
		return h.ConnectHost
	}
	return h.Host
}

func (h *DatabaseHost) ClientPort() int {
	if h.ConnectPort != 0 {
		return h.ConnectPort
	}
	return h.Port
}

// ServerDatabase is a database (schema + scoped user) provisioned for a server
// on a DatabaseHost. The user password is stored encrypted (reversible, so it
// can be shown again to authorized users) and never serialized directly.
type ServerDatabase struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	CreatedAt time.Time `json:"createdAt"`

	ServerID uint `gorm:"index" json:"serverId"`
	HostID   uint `json:"hostId"`

	DatabaseName string `json:"databaseName"`
	Username     string `json:"username"`
	PasswordEnc  string `json:"-"`
	// Remote is the MySQL "host" part of the user (allowed-from pattern). "%" by
	// default (connect from anywhere with the credentials).
	Remote string `json:"remote"`

	// RotatingUntil, in Unix nanoseconds, is when the password rotation under
	// way gives up its claim on the row; 0 when there is none.
	RotatingUntil int64 `gorm:"not null;default:0" json:"-"`
}
