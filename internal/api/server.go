// Package api is the Quetzal HTTP API: auth, server CRUD/power, and the live
// console WebSocket. The database is the source of truth; power actions update
// desired state which the controller reconciles.
package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/lolozini/quetzal/internal/apierr"
	"github.com/lolozini/quetzal/internal/cluster"
	"github.com/lolozini/quetzal/internal/dbprovision"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/notify"
	"github.com/lolozini/quetzal/internal/objectstore"
	"github.com/lolozini/quetzal/internal/ratelimit"
	"github.com/lolozini/quetzal/internal/safefetch"
	"github.com/lolozini/quetzal/internal/store"
	"github.com/lolozini/quetzal/internal/version"
)

const sessionCookie = "quetzal_session"

// Server holds the API dependencies.
type Server struct {
	Store      *store.Store
	Clientset  kubernetes.Interface
	RestConfig *rest.Config
	// Namespace is the control plane's own namespace, for the few Jobs that must
	// outlive the namespace they act on (purging a deleted server's snapshots).
	// Empty when it could not be determined, in which case those Jobs are
	// skipped and logged rather than created somewhere arbitrary.
	Namespace string
	// Registry resolves per-cluster k8s clients (the passed-in clientset is the
	// local cluster). Server-scoped handlers route to the server's own cluster.
	Registry *cluster.Registry
	// SessionTTL controls how long a login lasts.
	SessionTTL time.Duration
	// DataReadyTimeout bounds how long file access waits for the data-manager pod
	// to be ready (0 = defaultDataReadyTimeout). Overridable in tests.
	DataReadyTimeout time.Duration
	// execHook replaces console.Exec for the file handlers; tests run the
	// scripts locally with it.
	execHook func(ctx context.Context, cs kubernetes.Interface, cfg *rest.Config, ns, pod string, cmd []string, stdin io.Reader, stdout io.Writer) error
	// work counts what is under way, to bound it (filelimits.go).
	work workLimits
	// Secure marks cookies Secure (set when served over HTTPS).
	Secure bool
	// NodePortMin/NodePortMax bound the control-plane node port pool (0 = use
	// the Kubernetes default range 30000-32767).
	NodePortMin int32
	NodePortMax int32
	// MaxVolumeSize bounds the data volume of a server created by someone
	// without the servers admin permission (DefaultMaxVolumeSize unless
	// QUETZAL_MAX_VOLUME_SIZE says otherwise).
	MaxVolumeSize resource.Quantity
	// WakeKey signs/verifies per-server wake-on-connect callback tokens (shared
	// with the controller via QUETZAL_SECRET_KEY).
	WakeKey []byte
	// Dispatch delivers events to notification channels. When set, emit() nudges
	// it for prompt delivery; nil disables notifications (events are still
	// recorded for the activity feed).
	Dispatch *notify.Dispatcher

	// Rate limiters (per-process). LoginLimiter is keyed by username and counts
	// the browsers that never signed in to the account, DeviceLimiter by device
	// cookie and counts those that did (see device.go), AuthIPLimiter by client
	// address, InternalLimiter by server (see callbackServer), ForgotLimiter by the account to reset,
	// InviteLimiter by the account sending invitations.
	// Replaceable in tests.
	LoginLimiter  *ratelimit.Limiter
	DeviceLimiter *ratelimit.Limiter
	// TwoFactorLimiter counts the two-factor codes given with the right
	// password since the last one accepted, by account (twoFactorKey).
	TwoFactorLimiter *ratelimit.Limiter
	// TwoFactorAccountLimiter counts those of new browsers by account alone:
	// a new password, which whoever reads the account's mail can set, does
	// not start it afresh.
	TwoFactorAccountLimiter *ratelimit.Limiter
	AuthIPLimiter           *ratelimit.Limiter
	InternalLimiter         *ratelimit.Limiter
	// WakeLimiter counts, by server and source address, the wakes of a server
	// that has a limit of them (models.Hibernation.WakesPerAddress).
	WakeLimiter   *ratelimit.Limiter
	ForgotLimiter *ratelimit.Limiter
	InviteLimiter *ratelimit.Limiter
	// SensitiveAuthLimiter bounds password changes and second-factor removal
	// by account, regardless of the session or API key presenting the attempt.
	SensitiveAuthLimiter *ratelimit.Limiter
	// TestMailLimiter counts, by account, the test mails it has the panel
	// send: a request the panel makes, from its own address, where the caller
	// says.
	TestMailLimiter *ratelimit.Limiter
	// ChannelTestLimiter counts, by account, the test deliveries it has a
	// notification channel make.
	ChannelTestLimiter *ratelimit.Limiter
	// ChannelRecipientLimiter counts, by account, the addresses it has a
	// server's channel checked against those of the server's members.
	ChannelRecipientLimiter *ratelimit.Limiter
	// ConfirmMailLimiter counts, by account, the confirmation links it has
	// the panel mail to an address of its choosing.
	ConfirmMailLimiter *ratelimit.Limiter

	// RequireSetupCode makes the first-run setup ask for the code the store
	// keeps (Store.SetupCode), which the apiserver prints in its log. Off in
	// tests that drive the setup themselves.
	RequireSetupCode bool
	// DevOrigin accepts WebSocket upgrades from localhost on top of same-origin,
	// for a web dev server running against this API. Off by default: a deployed
	// panel has no reason to take them.
	DevOrigin bool
	// Mailer sends outbound system email (password reset). Defaults to
	// notify.SendMail; overridable in tests.
	Mailer MailSender
	// Fetch performs SSRF-guarded outbound GETs (egg import). Defaults to
	// safefetch.Get; overridable in tests.
	Fetch Fetcher
	// CheckBucket confirms a backup target exists before it is stored. Defaults
	// to objectstore.CheckBucket; overridable in tests so they need no network.
	CheckBucket BucketChecker
	// CheckDatabaseHost records whether an external database host answers, as
	// soon as it is added or changed, so the list shows it without waiting for
	// the controller's next check. Defaults to dbprovision's Prober.Check.
	CheckDatabaseHost func(ctx context.Context, h *models.DatabaseHost)
	// TrustProxy honors X-Forwarded-For when deriving the client IP (set when
	// served behind a reverse proxy such as Traefik).
	TrustProxy bool
	// TrustedHops is how many proxies a request goes through on its way here,
	// each trusted to add the address it was reached from (0 = one).
	TrustedHops int

	upgrader websocket.Upgrader
	// processKey signs device cookies when there is no secret key (deviceKey).
	processKey []byte

	// diskUsageMu guards diskUsage, a short-TTL cache of per-server data-volume
	// usage (du) so the 4s stats poll doesn't walk the whole volume every time.
	diskUsageMu sync.Mutex
	diskUsage   map[uint]diskSample

	// ioReadingsMu guards ioReadings, the stats readings under way by server.
	ioReadingsMu sync.Mutex
	ioReadings   map[uint]*ioReading

	// nodeAddrMu guards nodeAddr, a per-cluster cache of the detected node
	// address so repeated lookups (the SFTP panel polls while a port is being
	// provisioned) don't list every node in the cluster each time.
	nodeAddrMu sync.Mutex
	nodeAddr   map[uint]nodeAddrEntry
}

// nodeAddrEntry is a cached node address with the time it was read.
type nodeAddrEntry struct {
	addr string
	at   time.Time
}

// diskSample is a cached data-volume usage reading (du) with its timestamp.
type diskSample struct {
	usedBytes int64
	at        time.Time
}

// New builds an API server.
func New(st *store.Store, cs kubernetes.Interface, cfg *rest.Config) *Server {
	s := &Server{
		Store:      st,
		Clientset:  cs,
		RestConfig: cfg,
		Registry:   cluster.New(st, cluster.Clients{Clientset: cs, Config: cfg}),
		SessionTTL: 7 * 24 * time.Hour,
		// Brute-force defaults: 10 login attempts / 15 min per username from
		// unknown browsers, and as many per browser that signed in before
		// (covers password and TOTP-code guessing), a broader per-address cap,
		// and a generous cap on the in-cluster wake/active callbacks.
		LoginLimiter:  ratelimit.New(10, 15*time.Minute),
		DeviceLimiter: ratelimit.New(10, 15*time.Minute),
		// Ten tries a quarter of an hour, for ever, is a thousand a day at a
		// code that is right three times in a million.
		TwoFactorLimiter:        ratelimit.New(30, 7*24*time.Hour),
		TwoFactorAccountLimiter: ratelimit.New(100, 30*24*time.Hour),
		AuthIPLimiter:           ratelimit.New(60, 15*time.Minute),
		InternalLimiter:         ratelimit.New(120, time.Minute),
		WakeLimiter:             ratelimit.New(models.MaxWakesPerAddress, time.Hour),
		SensitiveAuthLimiter:    ratelimit.New(10, 15*time.Minute),
		// Password-reset requests: cap per identifier to avoid emailing-bombing a
		// victim and to blunt account enumeration via repeated probing.
		ForgotLimiter: ratelimit.New(3, time.Hour),
		// Invitations: each is a mail to an address of the sender's choosing.
		InviteLimiter:      ratelimit.New(20, time.Hour),
		MaxVolumeSize:      DefaultMaxVolumeSize,
		TestMailLimiter:    ratelimit.New(10, time.Hour),
		ChannelTestLimiter: ratelimit.New(20, time.Hour),
		ConfirmMailLimiter: ratelimit.New(5, time.Hour),
		// A channel to every member of a large server fits several times over.
		ChannelRecipientLimiter: ratelimit.New(60, time.Hour),
		Mailer:                  notify.Send,
		processKey:              newProcessKey(),
		Fetch:                   safefetch.Get,
		CheckBucket: func(ctx context.Context, t objectstore.Target) error {
			return objectstore.CheckBucket(ctx, t, nil)
		},
		CheckDatabaseHost: dbprovision.NewProber(st).Check,
	}
	s.upgrader = websocket.Upgrader{CheckOrigin: s.checkOrigin}
	return s
}

// MailSender sends an email; see notify.Send.
type MailSender func(ctx context.Context, cfg map[string]string, to []string, m notify.Mail) error

// Fetcher performs an SSRF-guarded outbound GET; see safefetch.Get.
type Fetcher func(ctx context.Context, url string, maxBytes int64) ([]byte, error)

// BucketChecker reports whether a backup target exists and answers to its
// credentials; see objectstore.CheckBucket.
type BucketChecker func(ctx context.Context, t objectstore.Target) error

// GCRateLimiters drops expired counters from all limiters; call periodically.
func (s *Server) GCRateLimiters() {
	s.LoginLimiter.GC()
	s.DeviceLimiter.GC()
	s.TwoFactorLimiter.GC()
	s.TwoFactorAccountLimiter.GC()
	s.AuthIPLimiter.GC()
	s.SensitiveAuthLimiter.GC()
	s.InternalLimiter.GC()
	s.WakeLimiter.GC()
	s.ForgotLimiter.GC()
	s.InviteLimiter.GC()
	s.TestMailLimiter.GC()
	s.ChannelTestLimiter.GC()
	s.ChannelRecipientLimiter.GC()
}

// clientIP returns the caller's IP, honoring X-Forwarded-For only when behind a
// trusted proxy (it is attacker-spoofable otherwise). When trusted, it takes the
// RIGHTMOST entry: a proxy that appends (Traefik, nginx) puts the real client
// last, so any client-supplied X-Forwarded-For sits to the left and is ignored.
// A proxy may instead add its own X-Forwarded-For header line (HAProxy's
// "option forwardfor"), so the rightmost entry is read from the LAST line: the
// first line may be entirely the client's.
//
// Behind several trusted proxies (TrustedHops), each adds the address it was
// reached from, and the client's is as many entries from the right. A request
// with fewer entries than that did not come through all of them: its leftmost
// one is the closest to the client there is.
func (s *Server) clientIP(r *http.Request) string {
	if s.TrustProxy {
		var hops []string
		for _, a := range strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",") {
			if a = strings.TrimSpace(a); a != "" {
				hops = append(hops, a)
			}
		}
		if len(hops) > 0 {
			return hops[max(0, len(hops)-max(1, s.TrustedHops))]
		}
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

func tooManyRequests(w http.ResponseWriter, retryAfter int) {
	if retryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
	}
	writeCode(w, http.StatusTooManyRequests, "rate_limited", "too many requests, slow down")
}

// clientsFor returns the Kubernetes clientset + rest config for a server's
// target cluster.
func (s *Server) clientsFor(srv *models.Server) (kubernetes.Interface, *rest.Config, error) {
	c, err := s.Registry.For(srv.ClusterID)
	if err != nil {
		return nil, nil, err
	}
	return c.Clientset, c.Config, nil
}

// Handler returns the configured HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Public (no auth).
	mux.HandleFunc("GET /api/setup/status", s.handleSetupStatus)
	mux.HandleFunc("POST /api/setup", s.handleSetup)
	mux.HandleFunc("POST /api/login", s.handleLogin)
	mux.HandleFunc("POST /api/logout", s.handleLogout)
	// Self-service password reset (rate-limited; always responds uniformly).
	mux.HandleFunc("POST /api/forgot-password", s.handleForgotPassword)
	mux.HandleFunc("POST /api/reset-password", s.handleResetPassword)
	// An invitation link: what it offers, and the account it may create. The
	// token is the credential, as for a reset.
	mux.HandleFunc("POST /api/invites/inspect", s.handleInspectInvite)
	mux.HandleFunc("POST /api/invites/register", s.handleRegisterFromInvite)
	mux.Handle("POST /api/invites/accept", s.auth(s.handleAcceptInvite))
	// Wake-on-connect callbacks from a server's activator (token-authenticated,
	// no session). Reachable in-cluster from server namespaces.
	mux.HandleFunc("POST /api/internal/wake", s.handleWake)
	mux.HandleFunc("POST /api/internal/active", s.handleActive)
	mux.HandleFunc("GET /api/healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /api/version", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, version.Get())
	})
	// Public API documentation: the machine-readable spec and a rendered viewer.
	mux.HandleFunc("GET /api/openapi.yaml", s.handleOpenAPISpec)
	mux.HandleFunc("GET /api/docs", s.handleDocs)
	mux.HandleFunc("GET /api/docs/redoc.js", s.handleDocsScript)

	// Protected.
	mux.Handle("GET /api/me", s.auth(s.handleMe))
	mux.Handle("PUT /api/me/lang", s.auth(s.handleSetMyLang))
	mux.Handle("PUT /api/me/email", s.sessionAuth(s.handleSetMyEmail))
	mux.Handle("POST /api/me/email/confirmation", s.sessionAuth(s.handleResendEmailConfirmation))
	mux.Handle("DELETE /api/me/email/pending", s.sessionAuth(s.handleCancelPendingEmail))
	mux.HandleFunc("POST /api/confirm-email", s.handleConfirmEmail)
	mux.Handle("GET /api/templates", s.auth(s.handleListTemplates))
	mux.Handle("GET /api/templates/{slug}", s.auth(s.handleGetTemplate))
	mux.Handle("POST /api/templates/import", s.auth(s.handleImportEgg))
	mux.Handle("POST /api/templates/import-url", s.auth(s.handleImportEggURL))
	mux.Handle("PUT /api/templates/{slug}", s.auth(s.handleUpdateTemplate))
	mux.Handle("DELETE /api/templates/{slug}", s.auth(s.handleDeleteTemplate))
	mux.Handle("GET /api/templates/{slug}/export", s.auth(s.handleExportTemplate))
	mux.Handle("GET /api/servers", s.auth(s.handleListServers))
	mux.Handle("POST /api/servers", s.auth(s.handleCreateServer))
	mux.Handle("GET /api/servers/{id}", s.auth(s.handleGetServer))
	mux.Handle("PATCH /api/servers/{id}", s.auth(s.handleUpdateServer))
	mux.Handle("DELETE /api/servers/{id}", s.auth(s.handleDeleteServer))
	mux.Handle("POST /api/servers/{id}/power", s.auth(s.handlePower))
	mux.Handle("POST /api/servers/{id}/reinstall", s.auth(s.handleReinstallServer))
	mux.Handle("GET /api/servers/{id}/stats", s.auth(s.handleServerStats))
	mux.Handle("GET /api/servers/{id}/install-log", s.auth(s.handleInstallLog))
	mux.Handle("GET /api/servers/{id}/console", s.auth(s.handleConsole))
	// File manager (exec into the running pod; requires the files permission).
	mux.Handle("GET /api/servers/{id}/files", s.fileAuth(s.handleListFiles))
	mux.Handle("GET /api/servers/{id}/files/content", s.fileAuth(downloadOnly(s.handleReadFile)))
	mux.Handle("GET /api/servers/{id}/files/archive", s.fileAuth(downloadOnly(s.handleArchiveFile)))
	mux.Handle("PUT /api/servers/{id}/files/content", s.fileAuth(s.handleWriteFile))
	mux.Handle("POST /api/servers/{id}/files/extract", s.fileAuth(s.handleExtractArchive))
	mux.Handle("POST /api/servers/{id}/files/mkdir", s.fileAuth(s.handleMkdir))
	mux.Handle("POST /api/servers/{id}/files/rename", s.fileAuth(s.handleRenameFile))
	mux.Handle("DELETE /api/servers/{id}/files", s.fileAuth(s.handleDeleteFile))
	mux.Handle("POST /api/servers/{id}/files/copy", s.fileAuth(s.handleCopyFile))
	mux.Handle("POST /api/servers/{id}/files/delete", s.fileAuth(s.handleBulkDelete))
	mux.Handle("POST /api/servers/{id}/files/move", s.fileAuth(s.handleBulkMove))
	mux.Handle("POST /api/servers/{id}/files/compress", s.fileAuth(s.handleCompressFiles))
	mux.Handle("POST /api/servers/{id}/files/decompress", s.fileAuth(s.handleDecompressFile))
	// Uploads in pieces, each short enough for any proxy in front of the panel.
	mux.Handle("GET /api/servers/{id}/uploads", s.fileAuth(s.handleListUploads))
	mux.Handle("POST /api/servers/{id}/uploads", s.fileAuth(s.handleCreateUpload))
	mux.Handle("GET /api/servers/{id}/uploads/{uid}", s.fileAuth(s.handleGetUpload))
	mux.Handle("PUT /api/servers/{id}/uploads/{uid}", s.fileAuth(s.handlePutUploadChunk))
	mux.Handle("POST /api/servers/{id}/uploads/{uid}/complete", s.fileAuth(s.handleCompleteUpload))
	mux.Handle("DELETE /api/servers/{id}/uploads/{uid}", s.fileAuth(s.handleDeleteUpload))
	mux.Handle("GET /api/servers/{id}/schedules", s.auth(s.handleListSchedules))
	mux.Handle("POST /api/servers/{id}/schedules", s.auth(s.handleCreateSchedule))
	mux.Handle("PATCH /api/servers/{id}/schedules/{sid}", s.auth(s.handleUpdateSchedule))
	mux.Handle("DELETE /api/servers/{id}/schedules/{sid}", s.auth(s.handleDeleteSchedule))

	// Backups.
	mux.Handle("GET /api/backup-config", s.auth(s.handleGetBackupConfig))
	mux.Handle("PUT /api/backup-config", s.auth(s.handleSetBackupConfig))
	mux.Handle("GET /api/servers/{id}/backups", s.auth(s.handleListBackups))
	mux.Handle("POST /api/servers/{id}/backups", s.auth(s.handleCreateBackup))
	mux.Handle("POST /api/servers/{id}/backups/{bid}/restore", s.auth(s.handleRestoreBackup))
	mux.Handle("DELETE /api/servers/{id}/backups/{bid}", s.auth(s.handleDeleteBackup))

	// Multi-tenant: suspend (admin), subuser access, audit.
	mux.Handle("POST /api/servers/{id}/suspend", s.auth(s.handleSuspend))
	mux.Handle("POST /api/servers/{id}/unsuspend", s.auth(s.handleUnsuspend))
	mux.Handle("POST /api/servers/{id}/transfer", s.auth(s.handleTransferServer))
	mux.Handle("DELETE /api/servers/{id}/transfer", s.auth(s.handleCancelTransfer))
	mux.Handle("GET /api/servers/{id}/access", s.auth(s.handleListAccess))
	mux.Handle("POST /api/servers/{id}/access", s.auth(s.handleGrantAccess))
	mux.Handle("DELETE /api/servers/{id}/access/{uid}", s.auth(s.handleRevokeAccess))
	mux.Handle("GET /api/servers/{id}/invites", s.auth(s.handleListInvites))
	mux.Handle("POST /api/servers/{id}/invites", s.auth(s.handleCreateInvite))
	mux.Handle("DELETE /api/servers/{id}/invites/{iid}", s.auth(s.handleDeleteInvite))
	mux.Handle("GET /api/servers/{id}/audit", s.auth(s.handleServerAudit))
	mux.Handle("GET /api/audit", s.auth(s.handleGlobalAudit))

	// Users (admin) + self password change.
	mux.Handle("GET /api/users", s.auth(s.handleListUsers))
	mux.Handle("POST /api/users", s.auth(s.handleCreateUser))
	mux.Handle("PATCH /api/users/{uid}", s.auth(s.handleUpdateUser))
	mux.Handle("DELETE /api/users/{uid}", s.auth(s.handleDeleteUser))
	mux.Handle("PUT /api/users/{uid}/admin-role", s.auth(s.handleSetUserAdminRole))
	mux.Handle("POST /api/me/password", s.sessionAuth(s.handleChangePassword))

	// Admin roles (scoped admin permission bundles; superadmin only).
	mux.Handle("GET /api/admin-permissions", s.auth(s.handleAdminPermissionCatalog))
	mux.Handle("GET /api/admin-roles", s.auth(s.handleListAdminRoles))
	mux.Handle("POST /api/admin-roles", s.auth(s.handleCreateAdminRole))
	mux.Handle("PUT /api/admin-roles/{rid}", s.auth(s.handleUpdateAdminRole))
	mux.Handle("DELETE /api/admin-roles/{rid}", s.auth(s.handleDeleteAdminRole))

	// System email settings (admin) — drives password-reset delivery.
	mux.Handle("GET /api/email-settings", s.auth(s.handleGetEmailSettings))
	mux.Handle("PUT /api/email-settings", s.auth(s.handleSetEmailSettings))
	mux.Handle("POST /api/email-settings/test", s.auth(s.handleTestEmail))

	mux.Handle("GET /api/security-settings", s.auth(s.handleGetSecuritySettings))
	mux.Handle("PUT /api/security-settings", s.auth(s.handleSetSecuritySettings))

	mux.Handle("GET /api/network-settings", s.auth(s.handleGetNetworkSettings))
	mux.Handle("PUT /api/network-settings", s.auth(s.handleSetNetworkSettings))

	// Database hosts (admin registry) + per-server databases.
	mux.Handle("GET /api/database-hosts", s.auth(s.handleListDatabaseHosts))
	mux.Handle("POST /api/database-hosts", s.auth(s.handleCreateDatabaseHost))
	mux.Handle("PATCH /api/database-hosts/{hid}", s.auth(s.handleUpdateDatabaseHost))
	mux.Handle("DELETE /api/database-hosts/{hid}", s.auth(s.handleDeleteDatabaseHost))
	mux.Handle("POST /api/database-hosts/{hid}/test", s.auth(s.handleTestDatabaseHost))
	mux.Handle("GET /api/servers/{id}/database-hosts", s.auth(s.handleListServerDatabaseHosts))
	mux.Handle("GET /api/servers/{id}/databases", s.auth(s.handleListServerDatabases))
	mux.Handle("POST /api/servers/{id}/databases", s.auth(s.handleCreateServerDatabase))
	mux.Handle("GET /api/servers/{id}/databases/{dbid}", s.auth(s.handleGetServerDatabase))
	mux.Handle("POST /api/servers/{id}/databases/{dbid}/rotate", s.auth(s.handleRotateServerDatabase))
	mux.Handle("DELETE /api/servers/{id}/databases/{dbid}", s.auth(s.handleDeleteServerDatabase))
	mux.Handle("POST /api/servers/{id}/databases/{dbid}/import", s.auth(s.handleImportDatabase))
	mux.Handle("DELETE /api/servers/{id}/databases/{dbid}/import", s.auth(s.handleCancelDatabaseImport))

	// Two-factor authentication (opt-in TOTP) for the current user, plus an
	// admin reset for the lost-device lockout case.
	mux.Handle("GET /api/me/sshkeys", s.auth(s.handleListSSHKeys))
	mux.Handle("POST /api/me/sshkeys", s.sessionAuth(s.handleAddSSHKey))
	mux.Handle("DELETE /api/me/sshkeys/{kid}", s.sessionAuth(s.handleDeleteSSHKey))
	mux.Handle("GET /api/servers/{id}/sftp", s.auth(s.handleServerSFTP))
	mux.Handle("POST /api/me/2fa/setup", s.sessionAuth(s.handle2FASetup))
	mux.Handle("POST /api/me/2fa/enable", s.sessionAuth(s.handle2FAEnable))
	mux.Handle("POST /api/me/2fa/disable", s.sessionAuth(s.handle2FADisable))
	mux.Handle("POST /api/users/{uid}/2fa/disable", s.auth(s.handleAdminDisable2FA))

	// API keys (scoped bearer tokens for the public API).
	mux.Handle("GET /api/apikeys", s.auth(s.handleListAPIKeys))
	mux.Handle("POST /api/apikeys", s.sessionAuth(s.handleCreateAPIKey))
	mux.Handle("DELETE /api/apikeys/{kid}", s.sessionAuth(s.handleDeleteAPIKey))

	// Clusters (multi-cluster registry). Listing is open to any authenticated
	// user (to pick a deploy target); mutations are admin-only.
	mux.Handle("GET /api/clusters", s.auth(s.handleListClusters))
	mux.Handle("GET /api/orphan-namespaces", s.auth(s.handleListOrphanNamespaces))
	mux.Handle("GET /api/transfer-copies", s.auth(s.handleListTransferCopies))
	mux.Handle("GET /api/clusters/setup-manifest", s.auth(s.handleClusterSetupManifest))
	mux.Handle("POST /api/clusters", s.auth(s.handleCreateCluster))
	mux.Handle("PATCH /api/clusters/{cid}", s.auth(s.handleUpdateCluster))
	mux.Handle("DELETE /api/clusters/{cid}", s.auth(s.handleDeleteCluster))
	mux.Handle("POST /api/clusters/{cid}/test", s.auth(s.handleTestCluster))
	mux.Handle("GET /api/clusters/{cid}/nodes", s.auth(s.handleClusterNodes))
	mux.Handle("GET /api/clusters/{cid}/storageclasses", s.auth(s.handleClusterStorageClasses))

	// Notification channels (Discord/webhook/email) + activity feed. Global
	// channels are admin-only; server-scoped ones need PermSettings on the server.
	mux.Handle("GET /api/notifications/event-types", s.auth(s.handleEventTypes))
	mux.Handle("GET /api/notifications/channels", s.auth(s.handleListChannels))
	mux.Handle("POST /api/notifications/channels", s.auth(s.handleCreateChannel))
	mux.Handle("GET /api/notifications/channels/{nid}", s.auth(s.handleGetChannel))
	mux.Handle("PATCH /api/notifications/channels/{nid}", s.auth(s.handleUpdateChannel))
	mux.Handle("DELETE /api/notifications/channels/{nid}", s.auth(s.handleDeleteChannel))
	mux.Handle("POST /api/notifications/channels/{nid}/test", s.auth(s.handleTestChannel))
	mux.Handle("GET /api/servers/{id}/notifications", s.auth(s.handleListServerChannels))
	mux.Handle("GET /api/servers/{id}/events", s.auth(s.handleServerEvents))
	mux.Handle("GET /api/events", s.auth(s.handleGlobalEvents))

	return logRequests(s.csrf(jsonMisses(mux)))
}

// jsonMisses answers a request no route takes -- an unknown path, or a known
// one with a method it does not have -- in JSON, as every other error of the
// API is. The mux answered those in plain text ("404 page not found"), which a
// client reading {"error": …} could not.
func jsonMisses(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h, pattern := mux.Handler(r)
		if pattern != "" {
			mux.ServeHTTP(w, r)
			return
		}
		rec := &missRecorder{header: http.Header{}}
		h.ServeHTTP(rec, r)
		if allow := rec.header.Get("Allow"); allow != "" {
			w.Header().Set("Allow", allow)
		}
		switch rec.code {
		case http.StatusMethodNotAllowed:
			writeErr(w, rec.code, apierr.Newf("method_not_allowed", apierr.Params{"method": r.Method}, "this route does not take %s", r.Method))
		default:
			writeCode(w, http.StatusNotFound, "route_not_found", "no such API route")
		}
	})
}

// missRecorder keeps the status and headers the mux's own answer to a miss
// would have had, and drops its text.
type missRecorder struct {
	header http.Header
	code   int
}

func (m *missRecorder) Header() http.Header         { return m.header }
func (m *missRecorder) Write(b []byte) (int, error) { return len(b), nil }
func (m *missRecorder) WriteHeader(code int)        { m.code = code }

// csrf blocks state-changing requests whose Origin/Referer is cross-origin. The
// session cookie is SameSite=Lax (already blocking most cross-site sends); this
// is defense-in-depth. Non-browser clients send neither header and authenticate
// with bearer tokens (not ambient cookies), so they are unaffected.
func (s *Server) csrf(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			// safe, no state change
		default:
			if !s.sameOriginRequest(r) {
				writeCode(w, http.StatusForbidden, "cross_origin_blocked", "cross-origin request blocked")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// sameOriginRequest reports whether an unsafe request's Origin (or, failing that,
// Referer) matches the request Host. A request with neither header is allowed.
func (s *Server) sameOriginRequest(r *http.Request) bool {
	src := r.Header.Get("Origin")
	if src == "" {
		src = r.Header.Get("Referer")
	}
	if src == "" {
		return true
	}
	u, err := url.Parse(src)
	if err != nil || u.Host == "" {
		return false
	}
	return u.Host == r.Host
}

// ---- auth middleware & helpers ----

type ctxKey string

const userCtxKey ctxKey = "user"

// ShareLimits keeps the brute-force counters in the database: they then survive
// a restart (an upgrade would otherwise hand out a fresh budget) and are shared,
// so the configured limit stays the limit however many replicas run. The keys
// are named in docs/INSTALL.md, for whoever has to clear them by hand.
func (s *Server) ShareLimits() {
	s.LoginLimiter.Share(s.Store, "login:")
	s.DeviceLimiter.Share(s.Store, "device:")
	s.TwoFactorLimiter.Share(s.Store, "2fa:")
	s.TwoFactorAccountLimiter.Share(s.Store, "2fa-account:")
	s.AuthIPLimiter.Share(s.Store, "ip:")
	s.WakeLimiter.Share(s.Store, "wake:")
	s.ForgotLimiter.Share(s.Store, "forgot-user:")
	s.InviteLimiter.Share(s.Store, "invite:")
	s.ChannelRecipientLimiter.Share(s.Store, "channel-to:")
	s.SensitiveAuthLimiter.Share(s.Store, "sensitive-auth:")
}

func (s *Server) auth(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, ok := s.admit(w, r, true)
		if !ok {
			return
		}
		// Whoever sends a request decides when its body ends. It is received
		// first and the account read again, so that what the handler checks --
		// the account, its rights, the server -- is as of the whole request.
		waited, err := receiveBody(r)
		if err != nil {
			writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
			return
		}
		if waited {
			if user, ok = s.admit(w, r, false); !ok {
				return
			}
		}
		ctx := context.WithValue(r.Context(), userCtxKey, user)
		next(w, r.WithContext(ctx))
	})
}

// admit returns the account a request comes from, or answers it when it may not
// go further. recordUse is resolveCurrentUser's.
func (s *Server) admit(w http.ResponseWriter, r *http.Request, recordUse bool) (*models.User, bool) {
	user, err := s.resolveCurrentUser(r, recordUse)
	if err != nil {
		refuseUnknown(w, r, err)
		return nil, false
	}
	// A panel that requires a second factor must not be usable without one.
	// The session stays valid so the account can enrol; everything else is
	// refused with a code the UI turns into an enrolment prompt.
	if twoFactorExempt(r.URL.Path) {
		return user, true
	}
	owed, err := s.twoFactorOwed(user)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not read the panel's two-factor policy")
		return nil, false
	}
	if owed {
		writeCode(w, http.StatusForbidden, "two_factor_enrollment_required", "this panel requires two-factor authentication — enable it in Account to continue")
		return nil, false
	}
	return user, true
}

// refuseUnknown answers a request whose sender could not be read. A database
// that did not answer is not a session that ended: said as one, the page sends
// its reader back to the sign-in form, and drops the upload it was sending in
// pieces, for the time of a restart.
func refuseUnknown(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, store.ErrNotFound) {
		writeCode(w, http.StatusUnauthorized, "authentication_required", "authentication required")
		return
	}
	log.Printf("could not read who sends %s %s: %v", r.Method, r.URL.EscapedPath(), err)
	w.Header().Set("Retry-After", "5")
	writeError(w, http.StatusServiceUnavailable, "the panel's database is not answering; try again in a moment")
}

// streamedBodies are the routes whose body is a file, passed on as it comes.
var streamedBodies = map[string]bool{
	"PUT /api/servers/{id}/files/content":  true,
	"POST /api/servers/{id}/files/extract": true,
	"PUT /api/servers/{id}/uploads/{uid}":  true,
}

// receiveBody reads a request's body into memory, for its handler to read from
// there, and reports whether there was one to wait for. Past what any handler
// takes, the rest is left where it is: the handler refuses it.
func receiveBody(r *http.Request) (bool, error) {
	if r.Body == nil || r.Body == http.NoBody || streamedBodies[r.Pattern] {
		return false, nil
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, maxTemplateBody+1))
	if err != nil {
		return true, err
	}
	r.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(b), r.Body), r.Body}
	return true, nil
}

// sessionAuth is auth for what only a signed-in person may do: an API key is refused.
// A key is a long-lived token made for scripts and carries no second factor, so one
// that leaks must not be able to take the account over: change the address password
// resets go to, change the password, switch two-factor off, or mint other keys and
// SFTP keys that outlive its own revocation.
func (s *Server) sessionAuth(next http.HandlerFunc) http.Handler {
	inner := s.auth(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if viaAPIKey(r) {
			if _, err := s.resolveCurrentUser(r, false); err != nil {
				refuseUnknown(w, r, err)
				return
			}
			writeCode(w, http.StatusForbidden, "session_required", "this needs a signed-in session: an API key cannot change the account's address, password, two-factor setting or keys")
			return
		}
		inner.ServeHTTP(w, r)
	})
}

// viaAPIKey reports whether the request authenticated with an API key rather
// than a signed-in session.
func viaAPIKey(r *http.Request) bool {
	return strings.HasPrefix(tokenFromRequest(r), apiKeyPrefix)
}

// adminStandingNeedsSession refuses an API key what would hand an account
// administrator standing, or the credentials of an account that has it: the
// panel's mail relay and public address, which reset links go through, and its
// two-factor policy included. A
// key, leaked, could otherwise make a superadmin of its own or take one over,
// a login that outlives the key's revocation; managing ordinary accounts by
// key, as scripts do, is unchanged.
func adminStandingNeedsSession(w http.ResponseWriter, r *http.Request) bool {
	if viaAPIKey(r) {
		writeRefusal(w, errSessionRequiredAdmin)
		return false
	}
	return true
}

var errSessionRequiredAdmin = &httpErr{http.StatusForbidden, apierr.New("session_required_admin", "this needs a signed-in session: an API key cannot change who administers the panel, their credentials, or the panel's mail and sign-in settings")}

func userFrom(ctx context.Context) *models.User {
	u, _ := ctx.Value(userCtxKey).(*models.User)
	return u
}

func (s *Server) currentUser(r *http.Request) (*models.User, error) {
	return s.resolveCurrentUser(r, true)
}

// resolveCurrentUser revalidates credentials without recording repeated use
// when called by a live console's revocation checks.
func (s *Server) resolveCurrentUser(r *http.Request, recordUse bool) (*models.User, error) {
	token := tokenFromRequest(r)
	if token == "" {
		return nil, store.ErrNotFound
	}
	// API keys (long-lived bearer tokens) are identified by their prefix.
	if strings.HasPrefix(token, apiKeyPrefix) {
		key, err := s.Store.GetAPIKeyByHash(hashToken(token))
		if err != nil {
			return nil, err
		}
		if recordUse {
			_ = s.Store.TouchAPIKey(key.ID, time.Now())
		}
		return s.Store.GetUser(key.UserID)
	}
	// Sessions are stored by token hash (see startSession), so hash before lookup.
	sessKey := hashToken(token)
	sess, err := s.Store.GetSession(sessKey)
	if err != nil {
		return nil, err
	}
	if time.Now().After(sess.ExpiresAt) {
		if recordUse {
			_ = s.Store.DeleteSession(sessKey)
		}
		return nil, store.ErrNotFound
	}
	return s.Store.GetUser(sess.UserID)
}

func tokenFromRequest(r *http.Request) string {
	if c, err := r.Cookie(sessionCookie); err == nil && c.Value != "" {
		return c.Value
	}
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		return strings.TrimPrefix(h, "Bearer ")
	}
	return ""
}

func (s *Server) setSessionCookie(w http.ResponseWriter, token string, exp time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		Expires:  exp,
		HttpOnly: true,
		Secure:   s.Secure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: s.Secure, SameSite: http.SameSiteLaxMode,
	})
}

// checkOrigin permits same-origin WebSocket upgrades, and localhost ones only
// when DevOrigin says so.
//
// A cross-site upgrade cannot carry the session cookie anyway (SameSite=Lax, and
// a browser will not let a page set headers on a WebSocket), so the localhost
// exception was never a way in. It was a permanent hole in a check that exists
// to be strict, kept for a dev server that a production install never runs --
// so it is off unless asked for.
func (s *Server) checkOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true // non-browser client
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if u.Host == r.Host {
		return true
	}
	if !s.DevOrigin {
		return false
	}
	host := u.Hostname()
	return host == "localhost" || host == "127.0.0.1"
}

// ---- JSON helpers ----

// pathID reads an unsigned id out of a path parameter.
//
// The bit size is 0, not 64, and that is the whole point: it makes ParseUint
// refuse anything that would not survive the conversion to uint. Parsed as 64
// bits and converted, "4294967297" becomes 1 on a 32-bit build -- the caller
// then loads, and happily acts on, a different row than the one asked for.
// Nor is a number beyond what the database counts to an id.
func pathID(r *http.Request, name string) (uint, bool) {
	n, err := strconv.ParseUint(strings.TrimSpace(r.PathValue(name)), 10, 0)
	if err != nil || n > math.MaxInt64 {
		return 0, false
	}
	return uint(n), true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeCount reports how many rows exist behind a paged response, so a client
// can tell a page from the whole set. Set before the body is written.
func writeCount(w http.ResponseWriter, total int64) {
	w.Header().Set("X-Total-Count", strconv.FormatInt(total, 10))
}

// listWindow reads the cursor and page size shared by the log endpoints:
// ?before=<id> asks for entries older than that id (the id of the oldest row a
// client already holds), ?limit=<n> sizes the page. Both absent means the newest
// page at the default size.
func listWindow(r *http.Request) (before uint, limit int) {
	if n, err := strconv.ParseUint(strings.TrimSpace(r.URL.Query().Get("before")), 10, 0); err == nil {
		before = uint(n)
	}
	if n, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("limit"))); err == nil {
		limit = n
	}
	return before, limit
}

func decodeJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// statusWriter records the response status while preserving Hijacker (needed
// for the console WebSocket upgrade) and Flusher.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("response writer does not support hijacking")
	}
	return h.Hijack()
}

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the connection's writer, for the
// write deadline a file listing sets.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		start := time.Now()
		next.ServeHTTP(sw, r)
		// Escaped, as it was sent: decoded, a path may hold a line break, and
		// write a line of its own.
		log.Printf("%s %s %d %s", r.Method, r.URL.EscapedPath(), sw.status, time.Since(start).Round(time.Millisecond))
	})
}
