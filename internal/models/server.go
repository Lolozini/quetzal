package models

import (
	"fmt"
	"strings"
	"time"

	"github.com/lolozini/quetzal/internal/note"
)

// DesiredState is the power state requested by the user.
type DesiredState string

const (
	StateRunning   DesiredState = "Running"
	StateStopped   DesiredState = "Stopped"
	StateSuspended DesiredState = "Suspended" // admin-enforced stop
)

// Phase is the observed lifecycle phase, written by the controller.
type Phase string

const (
	PhaseInstalling Phase = "Installing"
	PhaseStarting   Phase = "Starting"
	PhaseRunning    Phase = "Running"
	PhaseStopping   Phase = "Stopping"
	PhaseStopped    Phase = "Stopped"
	PhaseCrashed    Phase = "Crashed"
	PhaseSuspended  Phase = "Suspended"
	PhaseHibernated Phase = "Hibernated"
	PhaseError      Phase = "Error"
)

// Hibernation configures automatic scale-to-zero of an idle server (no active
// player connections). Waking is manual (start); wake-on-connect is a future
// shared-proxy enhancement.
type Hibernation struct {
	Enabled     bool `json:"enabled"`
	IdleMinutes int  `json:"idleMinutes"` // 0 falls back to a default
	// WakeOnConnect deploys a tiny activator while hibernated that listens on the
	// server's TCP ports and wakes it when a client connects, then drops the
	// connection (clients reconnect). Out of the data path when awake. TCP only.
	WakeOnConnect bool `json:"wakeOnConnect"`
	// Proxy uses an always-in-path TCP+UDP proxy instead: it wakes the server on
	// a new flow and forwards traffic transparently (no reconnect), supports UDP,
	// and reports activity so UDP servers can auto-hibernate too. Trade-offs: a
	// small extra hop and the server sees the proxy's IP, not the client's.
	// When set, it supersedes WakeOnConnect.
	Proxy bool `json:"proxy"`
	// MaxPerAddress is how many connections (and UDP flows) the proxy accepts from
	// one source address. 0 is the proxy's own default. Players behind a Velocity or
	// BungeeCord proxy, a NAT or a DDoS filter all arrive from one address, so a
	// server that has them wants it as high as the proxy's total (MaxProxyPerAddress).
	MaxPerAddress int `json:"maxPerAddress,omitempty"`
	// WakesPerAddress is how many times an hour TCP connections from one source
	// address may wake the server; 0 is no limit. UDP is not counted: its source
	// can be forged, and a player locked out by whoever writes their address. Off by default, since whoever
	// shares an address shares the count, and that may be every player: behind a
	// Velocity or BungeeCord proxy, a NAT, or a Service that does not keep the
	// client's address.
	WakesPerAddress int `json:"wakesPerAddress,omitempty"`
	// ProxyProtocol, with Proxy, starts each TCP connection the proxy opens to
	// the game with a PROXY protocol v2 header carrying the player's address:
	// without it the game sees every player as the proxy, so its IP bans and
	// per-address limits (Paper's connection throttle) apply to all of them
	// at once. Only for a game set to expect the header (Paper's
	// proxies.proxy-protocol, Velocity's haproxy-protocol, BungeeCord's
	// proxy_protocol), on a Minecraft server's game port and on every TCP
	// port of any other: one that does not expect it refuses the connection.
	ProxyProtocol bool `json:"proxyProtocol,omitempty"`
}

// MaxProxyPerAddress is the highest per-address limit worth setting: the proxy
// holds no more than this many TCP connections in all.
const MaxProxyPerAddress = 256

// MaxWakesPerAddress is the highest limit of wakes an hour for one address: a
// server sleeps for a minute at least between two.
const MaxWakesPerAddress = 60

// WakesOnConnect reports whether a connection should wake this server, in either
// activator mode (drop or proxy).
func (h Hibernation) WakesOnConnect() bool {
	return h.Enabled && (h.WakeOnConnect || h.Proxy)
}

// ExposeType selects how a server's ports are made reachable. It maps directly
// to a Kubernetes Service type and is game-agnostic.
type ExposeType string

const (
	// ExposeClusterIP keeps the server reachable only inside the cluster (default).
	ExposeClusterIP ExposeType = "ClusterIP"
	// ExposeNodePort publishes each port on every node's IP at an allocated port.
	ExposeNodePort ExposeType = "NodePort"
	// ExposeLoadBalancer requests an external load balancer (MetalLB / cloud LB).
	ExposeLoadBalancer ExposeType = "LoadBalancer"
)

// SFTPConfig configures opt-in SFTP access to a server's data volume. When
// enabled, the controller runs a key-only SFTP sidecar (in the game image, so
// files are owned by the server's user) and exposes it on a NodePort.
type SFTPConfig struct {
	Enabled bool `json:"enabled"`
}

// Expose configures external reachability for a server's ports.
type Expose struct {
	Type ExposeType `json:"type,omitempty"`
	// Annotations are copied onto the Service. They stay provider-neutral: use
	// them for external-dns hostnames, MetalLB address pools, cloud LB hints,
	// etc. Nothing is hardcoded.
	Annotations map[string]string `json:"annotations,omitempty"`
	// PreserveClientIP sets externalTrafficPolicy: Local so the game server sees
	// the real player IP (matters for bans, geo, anti-abuse). Defaults to true
	// for NodePort/LoadBalancer when unset; ignored for ClusterIP.
	PreserveClientIP *bool `json:"preserveClientIP,omitempty"`
	// Public is the address players use when something between them and the
	// cluster changes it: a router forwarding 9987 to the node port, a name
	// external-dns or the operator gave the server. The panel shows it in
	// place of the address it works out; nothing in the cluster acts on it.
	Public *PublicAddress `json:"public,omitempty"`
}

// PublicAddress is how players reach a server from outside.
type PublicAddress struct {
	// Host replaces the host of every address shown. Empty keeps the one the
	// panel works out.
	Host string `json:"host,omitempty"`
	// Ports maps a server port, as PublicPortKey names it ("9987/UDP"), to the
	// port players connect to. A port not listed keeps the one worked out.
	Ports map[string]int32 `json:"ports,omitempty"`
}

// PublicPortKey names a server port in PublicAddress.Ports: its number and
// protocol, TCP when none is given.
func PublicPortKey(port int32, protocol string) string {
	p := strings.ToUpper(protocol)
	if p != "UDP" {
		p = "TCP"
	}
	return fmt.Sprintf("%d/%s", port, p)
}

// ServiceType returns the effective exposure type, defaulting to ClusterIP.
func (e Expose) ServiceType() ExposeType {
	if e.Type == "" {
		return ExposeClusterIP
	}
	return e.Type
}

// External reports whether this exposure publishes the server outside the cluster.
func (e Expose) External() bool {
	t := e.ServiceType()
	return t == ExposeNodePort || t == ExposeLoadBalancer
}

// LocalTraffic reports whether externalTrafficPolicy should be Local.
func (e Expose) LocalTraffic() bool {
	if e.PreserveClientIP != nil {
		return *e.PreserveClientIP
	}
	return e.External()
}

// StorageType selects how persistent data is backed.
type StorageType string

const (
	StoragePVC StorageType = "pvc" // dynamic PVC via storageClass
)

// Storage describes a server's persistent data backing. Data is always a PVC:
// hostPath was removed because it lets a tenant mount arbitrary node paths (a
// host-escape vector for the untrusted code game pods run, and forbidden by the
// baseline/restricted Pod Security Standards) and has no scheduling affinity,
// which breaks rescheduling and cross-cluster transfer. Single-node setups use a
// local provisioner (e.g. local-path) as the storageClass.
type Storage struct {
	Type         StorageType `json:"type"`
	Size         string      `json:"size,omitempty"`         // e.g. "20Gi"
	StorageClass string      `json:"storageClass,omitempty"` // empty = cluster default
}

// Resources holds the container resource limits/requests.
type Resources struct {
	Memory string `json:"memory,omitempty"` // e.g. "8Gi"
	CPU    string `json:"cpu,omitempty"`    // e.g. "4"
}

// Status is the controller-written observed state.
type Status struct {
	Phase Phase `json:"phase"`
	// Endpoints lists reachable addresses (external when exposed, otherwise the
	// in-cluster DNS names).
	Endpoints []string `json:"endpoints,omitempty"`
	// Address is the primary address players connect to (the primary port's
	// external endpoint when exposed).
	Address string `json:"address,omitempty"`
	// PortEndpoints says which of the server's ports each address reaches:
	// 9987/UDP at lolozini.fr:30025. Endpoints lists the addresses alone, and a
	// server published on node ports showed lolozini.fr:30025, lolozini.fr:30023
	// with nothing to tell the voice port from the file transfer one.
	PortEndpoints []PortEndpoint `json:"portEndpoints,omitempty"`
	Message       string         `json:"message,omitempty"`
	// Notes is the message as codes (note.Note), none when it has a part
	// without one.
	Notes      note.List `json:"notes,omitempty"`
	CrashCount int       `json:"crashCount,omitempty"`
	DiskUsed   int64     `json:"diskUsed,omitempty"` // bytes
	// InstalledGeneration is the install generation last seen come up: a pod of
	// the current Deployment revision reached Ready, so its install step either
	// ran for that generation or found it already done. The controller uses it
	// to retire a one-shot wipe once the reinstall that asked for it happened.
	InstalledGeneration int `json:"installedGeneration,omitempty"`
	// StartedContainer is the game container (by its runtime ID, which changes
	// on every restart) that printed one of the template's done lines. The
	// server is Running while that container is the one up.
	StartedContainer string `json:"startedContainer,omitempty"`
	// StartupMissed records that the game's last start went without a done
	// line: it was reported Running once the wait for one ran out. The next
	// start is then reported Running as soon as its container is up, rather
	// than after the same long wait, until a done line shows again.
	StartupMissed bool `json:"startupMissed,omitempty"`
	// CrashLog is the last error line of a crashed run's log, kept out of
	// Message: a log can echo the server's secret variables, so the API gives
	// it only to readers who hold the console, and no event carries it.
	CrashLog string `json:"crashLog,omitempty"`
}

// PortEndpoint is where one of a server's ports is reached from.
type PortEndpoint struct {
	Port     int32  `json:"port"`
	Protocol string `json:"protocol"`
	Address  string `json:"address"`
	Primary  bool   `json:"primary,omitempty"`
}

// Server is a deployable game server instance. The database row is the source
// of truth; the controller projects it into native Kubernetes objects.
type Server struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	Slug      string    `gorm:"uniqueIndex;size:190" json:"slug"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`

	DisplayName string `json:"displayName"`
	OwnerID     uint   `json:"ownerId,omitempty"`

	TemplateID      uint `gorm:"index" json:"templateId"`
	TemplateVersion int  `json:"templateVersion"`
	// Image is the selected template image ref.
	Image string `json:"image"`
	// ImagePins are the digests the tags of the game pod's images -- the game's
	// and the install step's -- pointed at when the game last started, looked
	// up in their registries by the controller. The pod runs ref@digest, so a
	// tag moved upstream is pulled on the next start, and a registry that does
	// not answer then leaves the digest that was. See RunImage.
	ImagePins map[string]string `gorm:"serializer:json" json:"imagePins,omitempty"`
	// Startup is the server's own startup command, run in place of its
	// template's: an argument the template has no variable for, given to one
	// server -- TeamSpeak on MariaDB, a JVM flag -- without copying the
	// template for it. An administrator sets it, as on Pterodactyl. Empty runs
	// the template's. Its {{VARIABLES}} are filled in as the template's are.
	Startup string `json:"startup,omitempty"`

	// Namespace is the per-server Kubernetes namespace the controller manages.
	Namespace string `gorm:"size:253" json:"namespace"`

	// ClusterID is the target cluster (from the cluster registry). 0 / the
	// in-cluster cluster means the control plane's own cluster.
	ClusterID uint `gorm:"index" json:"clusterId"`

	DesiredState DesiredState `gorm:"default:Stopped" json:"desiredState"`

	Resources Resources         `gorm:"serializer:json" json:"resources"`
	Env       map[string]string `gorm:"serializer:json" json:"env"`
	// SecretEnvEnc holds sensitive env values, encrypted at rest (never clear
	// text in the DB, never serialized to API clients).
	SecretEnvEnc string            `json:"-"`
	Storage      Storage           `gorm:"serializer:json" json:"storage"`
	Ports        []PortSpec        `gorm:"serializer:json" json:"ports,omitempty"`
	Expose       Expose            `gorm:"serializer:json" json:"expose"`
	NodeSelector map[string]string `gorm:"serializer:json" json:"nodeSelector,omitempty"`

	// SFTP, when enabled, adds a key-only SFTP sidecar exposing the data volume.
	SFTP SFTPConfig `gorm:"serializer:json" json:"sftp"`

	// Reaches names, by slug, the servers of the same cluster this one may
	// reach inside it, which a game server otherwise cannot: a proxy
	// (Velocity, BungeeCord) and the servers behind it, kept off the internet.
	// A slug rather than an id, which a server created later may be given.
	Reaches []string `gorm:"serializer:json" json:"reaches,omitempty"`

	// EULAAccepted records the user's acceptance of the Minecraft EULA for
	// templates that declare the "eula" egg feature. When true, the controller
	// renders eula.txt=true into the data volume at startup; when false it writes
	// nothing, so the server stops asking for acceptance (matching Pterodactyl's
	// eula feature, where the daemon writes the file once the user accepts).
	EULAAccepted bool `json:"eulaAccepted"`

	// InstallGeneration drives reinstall: the install init container writes it to
	// the install marker and re-runs the install script whenever the marker's
	// generation differs (so bumping it triggers a reinstall on the next start).
	// New servers start at 1; a 0/legacy marker is treated as installed.
	InstallGeneration int `json:"installGeneration"`
	// InstallWipe, when set, makes the next install run wipe the data volume
	// first (reinstall-from-scratch). It only takes effect when the install
	// actually re-runs (generation mismatch).
	InstallWipe bool `json:"-"`
	// InstallKeep spares these paths from that wipe: a clean reinstall, which
	// deletes everything else -- an old modpack's mods and scripts -- before
	// the install runs. Relative to the data volume, shell patterns allowed.
	// Retired with the wipe; empty, the wipe takes everything.
	InstallKeep []string `gorm:"serializer:json" json:"-"`
	// ReinstallKeep is what the server's last clean reinstall kept, offered
	// again for its next one: a modpack's next update keeps the same world.
	ReinstallKeep []string `gorm:"serializer:json" json:"reinstallKeep,omitempty"`

	// Hibernation policy and system-managed state.
	Hibernation Hibernation `gorm:"serializer:json" json:"hibernation"`
	// Hibernated is set by the controller when an idle server is scaled to zero.
	Hibernated   bool       `json:"hibernated"`
	LastActiveAt *time.Time `json:"lastActiveAt,omitempty"`

	// RestartRequestedAt is a restart under way: the game is stopped, its stop
	// command included, and started again once its pod is gone. Nil otherwise.
	RestartRequestedAt *time.Time `json:"restartRequestedAt,omitempty"`

	// Transfer is the in-progress migration to another cluster (nil when none).
	// Driven by the controller's transfer manager.
	Transfer *TransferState `gorm:"serializer:json" json:"transfer,omitempty"`

	Status Status `gorm:"serializer:json" json:"status"`
}

// RunImage is ref as the game's pod runs it: at the digest its tag pointed at
// when the game last started, when that is known.
func (s *Server) RunImage(ref string) string {
	if d := s.ImagePins[ref]; d != "" && !strings.Contains(ref, "@") {
		return ref + "@" + d
	}
	return ref
}

// Suspended reports whether an administrator has suspended the server. A
// transfer to another cluster holds it stopped meanwhile and gives it its state
// back at the end; a server suspended before is suspended all along.
func (s *Server) Suspended() bool {
	return s.DesiredState == StateSuspended || (s.Transfer != nil && s.Transfer.PrevState == StateSuspended)
}

// Replicas returns the desired pod replica count. A server runs only when the
// user wants it Running, it isn't hibernated (scaled to zero on idle), and it
// is not on the stopping half of a restart.
func (s *Server) Replicas() int32 {
	if s.DesiredState == StateRunning && !s.Hibernated && s.RestartRequestedAt == nil {
		return 1
	}
	return 0
}
