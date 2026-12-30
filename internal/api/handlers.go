package api

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"math"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/lolozini/quetzal/internal/apierr"
	"github.com/lolozini/quetzal/internal/auth"
	"github.com/lolozini/quetzal/internal/backup"
	"github.com/lolozini/quetzal/internal/console"
	"github.com/lolozini/quetzal/internal/crypto"
	"github.com/lolozini/quetzal/internal/egg"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/note"
	"github.com/lolozini/quetzal/internal/quantity"
	"github.com/lolozini/quetzal/internal/reconciler"
	"github.com/lolozini/quetzal/internal/stats"
	"github.com/lolozini/quetzal/internal/store"
)

// maxServerSlugLen keeps "quetzal-srv-<slug>" within the 63-char namespace limit.
const maxServerSlugLen = 50

// slugSuffixLen is the length of the random suffix that makes a server slug
// unique independently of its (non-unique) display name.
const slugSuffixLen = 4

// serverSlugBase is the readable prefix of a server's slug, derived from the
// display name and capped to leave room for the "-<suffix>". Falls back to
// "server" when the name yields no slug characters (the name is a free label,
// so it may be all emoji/non-latin).
// maxServerNameLen bounds a server's display name, like other names here (an API
// key's, an SSH key's).
const maxServerNameLen = 190

// cleanServerName trims a server's display name and checks it: present, on one
// line, and at most maxServerNameLen characters.
func cleanServerName(name string) (string, error) {
	name = strings.TrimSpace(name)
	switch {
	case name == "":
		return "", apierr.New("name_required", "name is required")
	case utf8.RuneCountInString(name) > maxServerNameLen:
		return "", apierr.Newf("name_too_long", apierr.Params{"max": maxServerNameLen}, "name is longer than %d characters", maxServerNameLen)
	case strings.IndexFunc(name, unicode.IsControl) >= 0:
		return "", apierr.New("name_multiline", "name must be a single line of text")
	}
	return name, nil
}

func serverSlugBase(name string) string {
	b := egg.Slugify(name)
	if max := maxServerSlugLen - slugSuffixLen - 1; len(b) > max {
		b = strings.TrimRight(b[:max], "-")
	}
	if b == "" {
		b = "server"
	}
	return b
}

// randSlugSuffix returns a short DNS-safe random string ([a-z0-9]).
func randSlugSuffix() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, slugSuffixLen)
	if _, err := rand.Read(b); err != nil {
		n := time.Now().UnixNano()
		for i := range b {
			b[i] = byte(n >> (i * 8))
		}
	}
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b)
}

// ---- setup & auth ----

func (s *Server) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	n, err := s.Store.CountUsers()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"needed": n == 0, "codeRequired": n == 0 && s.RequireSetupCode})
}

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
	// Email is optional, captured at first-run setup for password reset.
	Email string `json:"email"`
	// Code is an optional TOTP or recovery code, supplied on the second step of
	// login when the account has two-factor authentication enabled.
	Code string `json:"code"`
	// SetupCode is the code the first-run setup asks for (RequireSetupCode).
	SetupCode string `json:"setupCode"`
}

func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	n, err := s.Store.CountUsers()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if n > 0 {
		writeCode(w, http.StatusConflict, "already_configured", "already configured")
		return
	}
	var req credentials
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	// The first account is a superadmin, and the install guide publishes the
	// panel before anyone has made it: whoever reached the page first could
	// claim the install. The setup asks for a code only the panel's log has.
	if s.RequireSetupCode {
		ip := s.authAddress(r)
		if !s.AuthIPLimiter.Allow(ip) {
			tooManyRequests(w, s.AuthIPLimiter.RetryAfter(ip))
			return
		}
		code, err := s.Store.SetupCode()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if !store.SameSetupCode(req.SetupCode, code) {
			writeCode(w, http.StatusForbidden, "setup_code_invalid", "the setup code is missing or wrong: the panel prints it in its log (kubectl logs deploy/quetzal -c apiserver)")
			return
		}
	}
	req.Username = strings.TrimSpace(req.Username)
	if err := models.ValidUsername(req.Username); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if len(req.Password) < 8 {
		writeCode(w, http.StatusBadRequest, "password_too_short", "a password is at least 8 characters")
		return
	}
	email := strings.TrimSpace(req.Email)
	if email != "" && !looksLikeEmail(email) {
		writeCode(w, http.StatusBadRequest, "email_invalid", "invalid email")
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeCredentialError(w, err)
		return
	}
	u := &models.User{Username: req.Username, PasswordHash: hash, Email: email, IsAdmin: true}
	if err := s.Store.CreateUser(u); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.Store.ClearSetupCode(); err != nil {
		log.Printf("setup: clear the setup code: %v", err)
	}
	if err := s.startSession(w, u); err != nil {
		writeCredentialError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, u)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	ip := s.authAddress(r)
	if !s.AuthIPLimiter.Allow(ip) {
		tooManyRequests(w, s.AuthIPLimiter.RetryAfter(ip))
		return
	}
	var req credentials
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	u, err := s.Store.GetUserByUsername(req.Username)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		// Not a wrong password: neither said as one nor counted.
		refuseUnknown(w, r, err)
		return
	}
	// Brute-force throttle (bounds password and TOTP-code guessing): a browser
	// that signed in to this account before counts on its own, any other
	// against the account (device.go). Cleared on a fully successful login.
	limiter, key := s.LoginLimiter, strings.ToLower(strings.TrimSpace(req.Username))
	if err == nil {
		if dev := s.knownDevice(r, u); dev != "" {
			limiter, key = s.DeviceLimiter, dev
		}
	}
	if !limiter.Allow(key) {
		tooManyRequests(w, limiter.RetryAfter(key))
		return
	}
	if err != nil {
		// Spend the same argon2 work an existing account would, so the answer
		// does not say whether the username exists.
		if err := auth.SpendVerifyBudget(req.Password); err != nil {
			writeCredentialError(w, err)
			return
		}
		writeCode(w, http.StatusUnauthorized, "invalid_credentials", "invalid credentials")
		return
	}
	ok, err := auth.VerifyPassword(u.PasswordHash, req.Password)
	if err != nil {
		writeCredentialError(w, err)
		return
	}
	if !ok {
		writeCode(w, http.StatusUnauthorized, "invalid_credentials", "invalid credentials")
		return
	}
	// Second factor: when 2FA is enabled, the password alone yields no session.
	// A first request without a code gets a challenge; the client resubmits with
	// a TOTP or recovery code.
	if u.TOTPEnabled {
		if strings.TrimSpace(req.Code) == "" {
			writeJSON(w, http.StatusOK, map[string]bool{"twoFactorRequired": true})
			return
		}
		if wait, ok := s.allowTwoFactor(r, u); !ok {
			w.Header().Set("Retry-After", strconv.Itoa(wait))
			writeCode(w, http.StatusTooManyRequests, "two_factor_locked", "too many wrong two-factor codes: new browsers are refused for this account for some days. Sign in from one that signed in before, or ask an administrator to reset two-factor authentication")
			return
		}
		if !s.verifyTwoFactor(u, req.Code) {
			// Whoever this is has the password.
			s.audit(r, 0, "2fa.failed", u.Username)
			writeErrWith(w, http.StatusUnauthorized, apierr.New("two_factor_code_invalid", "invalid two-factor code"),
				map[string]any{"twoFactorRequired": true})
			return
		}
	}
	if err := s.startSession(w, u); err != nil {
		writeCredentialError(w, err)
		return
	}
	// Earlier failures of this browser, or against this account, stop counting.
	// The address's do not: someone with an account of their own would sign in
	// to it between two volleys to clear the count that holds back their
	// guesses at everyone else's.
	limiter.Reset(key)
	if u.TOTPEnabled {
		s.resetTwoFactor(r, u)
	}
	writeJSON(w, http.StatusOK, u)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if token := tokenFromRequest(r); token != "" {
		_ = s.Store.DeleteSession(hashToken(token))
	}
	s.clearSessionCookie(w)
	w.WriteHeader(http.StatusNoContent)
}

// meResponse is the current user plus whether they still owe a second factor.
// Embedding inlines the user's own fields, so the shape only gains a key.
type meResponse struct {
	*models.User
	// TwoFactorRequired is true when the panel's policy applies to this account
	// and it has not enrolled: the session reaches only enrolment until it does,
	// and the UI shows that instead of a wall of 403s.
	TwoFactorRequired bool `json:"twoFactorRequired"`
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	writeJSON(w, http.StatusOK, meResponse{User: u, TwoFactorRequired: s.twoFactorMissing(u)})
}

func (s *Server) startSession(w http.ResponseWriter, u *models.User) error {
	token, err := auth.NewToken()
	if err != nil {
		return err
	}
	exp := time.Now().Add(s.SessionTTL)
	// Store only the hash of the token (like API keys and reset tokens): a
	// read-only DB/backup leak then can't yield replayable live sessions. The
	// cookie carries the plaintext token; lookups hash it before matching.
	if err := s.Store.CreateSession(&models.Session{Token: hashToken(token), UserID: u.ID, ExpiresAt: exp}, u.PasswordHash); err != nil {
		return err
	}
	s.setSessionCookie(w, token, exp)
	s.rememberDevice(w, u)
	return nil
}

// ---- templates ----

func (s *Server) handleListTemplates(w http.ResponseWriter, r *http.Request) {
	ts, err := s.Store.ListTemplates()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for i := range ts {
		ts[i] = templateFor(userFrom(r.Context()), ts[i])
	}
	writeJSON(w, http.StatusOK, ts)
}

// ---- servers ----

func (s *Server) handleListServers(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	// ?q= narrows by slug or display name, in the database. A panel with a few
	// hundred servers was shipping every one of them on every dashboard load.
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	var srvs []models.Server
	var err error
	if u.HasAdminPerm(models.AdminPermServers) {
		srvs, err = s.Store.SearchServers(q)
	} else {
		srvs, err = s.Store.SearchAccessibleServers(u.ID, q)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// The environment only for those who may change it, and a crashed server's
	// log line only for the readers who hold its console (the owner, the
	// servers' administrators and the subusers given it), as viewOf answers.
	shown := s.shownVariables()
	for i := range srvs {
		if !s.can(u, &srvs[i], models.PermSettings) {
			srvs[i].Env = nil
		} else if !u.HasAdminPerm(models.AdminPermServers) {
			srvs[i].Env = shownEnv(srvs[i].Env, shown(srvs[i].TemplateID))
		}
		if srvs[i].Status.CrashLog != "" && !s.can(u, &srvs[i], models.PermConsole) {
			srvs[i].Status.CrashLog = ""
		}
	}
	writeJSON(w, http.StatusOK, srvs)
}

func (s *Server) handleGetServer(w http.ResponseWriter, r *http.Request) {
	srv, ok := s.requireServer(w, r, models.PermView)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.viewOf(userFrom(r.Context()), srv))
}

type createServerRequest struct {
	Name     string         `json:"name"`
	Template string         `json:"template"`
	Image    string         `json:"image"`
	Memory   string         `json:"memory"`
	CPU      string         `json:"cpu"`
	Storage  models.Storage `json:"storage"`
	// Ports, when non-empty, overrides the template's ports (e.g. for imported
	// eggs, which declare none — Pterodactyl allocates ports per server).
	Ports       []models.PortSpec  `json:"ports"`
	Env         map[string]string  `json:"env"`
	Expose      models.Expose      `json:"expose"`
	Hibernation models.Hibernation `json:"hibernation"`
	Cluster     string             `json:"cluster"` // target cluster slug ("" = local)
	Start       bool               `json:"start"`
	// EULAAccepted accepts the Minecraft EULA for templates with the "eula" egg
	// feature (ignored for templates that don't declare it).
	EULAAccepted bool `json:"eulaAccepted"`
}

func (s *Server) handleCreateServer(w http.ResponseWriter, r *http.Request) {
	var req createServerRequest
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	if strings.TrimSpace(req.Name) == "" || req.Template == "" {
		writeCode(w, http.StatusBadRequest, "server_fields_required", "name and template are required")
		return
	}
	name, err := cleanServerName(req.Name)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	req.Name = name
	tmpl, err := s.Store.GetTemplateBySlug(req.Template)
	if err != nil {
		writeRequestError(w, unlessFailed(err, apierr.New("template_unknown", "unknown template")))
		return
	}
	// The display name is a free, non-unique label (duplicates allowed, like
	// Pterodactyl). The server's stable identity is the slug — a readable prefix
	// derived from the name plus a short random suffix — generated once at create
	// and never changed, so renaming or reusing a name never touches resources.
	slugBase := serverSlugBase(req.Name)

	image := req.Image
	if image == "" {
		image = defaultImage(tmpl)
	} else if u := userFrom(r.Context()); u == nil || (!u.HasAdminPerm(models.AdminPermServers) && !templateOffersImage(tmpl, image)) {
		// A template's image list is the operator's curation, and the UI presents
		// it as a choice among those. Taking whatever the request names would let
		// any account with a quota run any container instead — confined, but not
		// what the operator put on the menu. An admin may still pin something
		// else, which is how a new tag gets tried before it is added.
		writeCode(w, http.StatusBadRequest, "image_not_offered", "image is not one of the template's")
		return
	}

	env, err := resolveEnv(tmpl, withoutHiddenBlanks(tmpl, req.Env, userFrom(r.Context()).HasAdminPerm(models.AdminPermTemplates)))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	// Split sensitive values out of the clear-text env: they are encrypted and
	// materialized into a Kubernetes Secret by the controller.
	secretNames := map[string]bool{}
	for _, v := range tmpl.Variables {
		if v.Secret {
			secretNames[v.EnvVariable] = true
		}
	}
	plainEnv := map[string]string{}
	secretEnv := map[string]string{}
	for k, v := range env {
		if secretNames[k] {
			secretEnv[k] = v
		} else {
			plainEnv[k] = v
		}
	}
	sealed, err := s.Store.SealSecrets(secretEnv)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to seal secrets")
		return
	}

	storage := req.Storage
	if storage.Type == "" {
		storage.Type = models.StoragePVC
	}
	if storage.Type != models.StoragePVC {
		writeCode(w, http.StatusBadRequest, "storage_type_unsupported", "unsupported storage type (only pvc is supported)")
		return
	}
	storage.Size = strings.TrimSpace(storage.Size)
	if storage.Size == "" {
		storage.Size = "10Gi"
	}
	if err := validateStorageSize(storage.Size); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := hibernationProblem(req.Hibernation); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	// Ports: imported eggs declare none (Pterodactyl allocates per server), so the
	// request may supply them; otherwise use the template's.
	ports := tmpl.Ports
	if len(req.Ports) > 0 {
		var perr error
		ports, perr = sanitizePorts(req.Ports)
		if perr != nil {
			writeErr(w, http.StatusBadRequest, perr)
			return
		}
		if err := checkPortCount(userFrom(r.Context()), ports, tmpl.Ports); err != nil {
			writeErr(w, http.StatusForbidden, err)
			return
		}
	} else if len(ports) > 0 {
		// Template-declared ports get the same treatment as user-supplied ones:
		// they end up in a Service, where a blank or duplicated port name is fatal
		// and would leave the server reconciling forever with no networking.
		var perr error
		ports, perr = sanitizePorts(ports)
		if perr != nil {
			writeErr(w, http.StatusBadRequest, apierr.Detail("template_ports_invalid", "template declares invalid ports", perr))
			return
		}
	}

	if err := authorizeExpose(userFrom(r.Context()), &req.Expose, models.Expose{}); err != nil {
		writeErr(w, http.StatusForbidden, err)
		return
	}
	if err := validateExpose(req.Expose, ports); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	// Stored as checked: a blank limit is none.
	req.Memory, req.CPU = strings.TrimSpace(req.Memory), strings.TrimSpace(req.CPU)
	if err := validateResources(models.Resources{Memory: req.Memory, CPU: req.CPU}); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	// Resolve the target cluster (default: the local / in-cluster cluster).
	clusterID, err := s.resolveCluster(req.Cluster)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	// storageClass is admin-controlled per cluster, not chosen by tenants: take
	// the target cluster's default (empty = the cluster's own default class).
	if cl, err := s.Store.GetCluster(clusterID); err == nil {
		storage.StorageClass = cl.DefaultStorageClass
	}

	owner := userFrom(r.Context())
	if err := s.checkVolumeSize(owner, storage.Size); err != nil {
		writeErr(w, http.StatusForbidden, err)
		return
	}
	// Decided on the account as it is when the server is written.
	withinQuota := func(owner *models.User, owned []models.Server) error {
		check, err := creationQuota(owner, req.Memory, req.CPU, storage.Size)
		if err != nil || check == nil {
			return err
		}
		return check(owned)
	}

	state := models.StateStopped
	if req.Start {
		state = models.StateRunning
	}

	srv := &models.Server{
		DisplayName:       req.Name,
		OwnerID:           owner.ID,
		TemplateID:        tmpl.ID,
		TemplateVersion:   tmpl.Version,
		Image:             image,
		ClusterID:         clusterID,
		DesiredState:      state,
		Resources:         models.Resources{Memory: req.Memory, CPU: req.CPU},
		Env:               plainEnv,
		SecretEnvEnc:      sealed,
		InstallGeneration: 1,
		Storage:           storage,
		Ports:             ports,
		Expose:            req.Expose,
		Hibernation:       req.Hibernation,
		EULAAccepted:      req.EULAAccepted,
		Status:            models.Status{Phase: models.PhaseStopped},
	}
	// Assign a unique slug/namespace by inserting; the uniqueIndex on slug is the
	// source of truth, so on the (astronomically rare) random-suffix collision we
	// just regenerate and retry.
	var created bool
	for attempt := 0; attempt < 8; attempt++ {
		srv.ID = 0
		srv.Slug = slugBase + "-" + randSlugSuffix()
		srv.Namespace = reconciler.NamespaceFor(srv.Slug)
		err := s.Store.CreateServerChecked(srv, withinQuota)
		if err == nil {
			created = true
			break
		}
		if errors.Is(err, store.ErrDuplicate) {
			continue
		}
		if errors.Is(err, store.ErrClusterGone) {
			writeErr(w, http.StatusBadRequest, apierr.Newf("cluster_unknown", apierr.Params{"cluster": req.Cluster}, "unknown cluster %q", req.Cluster))
			return
		}
		var refused *quotaError
		if errors.As(err, &refused) {
			writeErr(w, http.StatusForbidden, err)
			return
		}
		if errors.Is(err, store.ErrNotFound) {
			writeCode(w, http.StatusUnauthorized, "authentication_required", "authentication required")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !created {
		writeError(w, http.StatusInternalServerError, "could not allocate a unique server slug")
		return
	}

	// NodePort exposure draws stable ports from the control-plane pool, which
	// needs the server's ID, so allocate after the row exists.
	if req.Expose.ServiceType() == models.ExposeNodePort {
		allocated, err := s.setServerNetworking(s.Store, srv.ID, req.Expose, srv.Ports, nil)
		if err != nil {
			_ = s.Store.DeleteServer(srv.ID) // avoid a half-configured record
			writeErr(w, nodePortStatus(err), err)
			return
		}
		srv.Ports = allocated
	}
	s.audit(r, srv.ID, "server.create", srv.Slug)
	writeJSON(w, http.StatusCreated, s.viewOf(userFrom(r.Context()), srv))
}

// resolveCluster maps a requested cluster slug to its ID, defaulting to the
// control plane's own (local) cluster when none is given.
func (s *Server) resolveCluster(slug string) (uint, error) {
	if strings.TrimSpace(slug) == "" {
		local, err := s.Store.EnsureLocalCluster()
		if err != nil {
			return 0, err
		}
		return local.ID, nil
	}
	c, err := s.Store.GetClusterBySlug(slug)
	if err != nil {
		return 0, unlessFailed(err, apierr.Newf("cluster_unknown", apierr.Params{"cluster": slug}, "unknown cluster %q", slug))
	}
	return c.ID, nil
}

// What a server's variables may hold. Each is copied into every container of
// its pod, and the whole pod has to fit in one Kubernetes object (1.5 MiB) and
// one variable in what Linux passes to a process (128 KiB). A setting takes a
// few hundred bytes; this leaves room for a certificate or a long mod list.
const (
	maxVariableBytes  = 32 << 10
	maxVariablesBytes = 128 << 10
)

// checkVariableSize refuses a value a request sets beyond maxVariableBytes.
func checkVariableSize(name, val string) error {
	if len(val) > maxVariableBytes {
		return apierr.Newf("variable_too_large", apierr.Params{"variable": name, "size": (len(val) + 1023) >> 10, "max": maxVariableBytes >> 10},
			"variable %q is too long: %d KiB, at most %d", name, (len(val)+1023)>>10, maxVariableBytes>>10)
	}
	return nil
}

// checkVariablesSize refuses variables that go beyond maxVariablesBytes
// together, names included.
func checkVariablesSize(env map[string]string) error {
	total := 0
	for k, v := range env {
		total += len(k) + len(v)
	}
	if total > maxVariablesBytes {
		return apierr.Newf("variables_too_large", apierr.Params{"size": (total + 1023) >> 10, "max": maxVariablesBytes >> 10},
			"the server's variables are too long together: %d KiB, at most %d", (total+1023)>>10, maxVariablesBytes>>10)
	}
	return nil
}

// resolveEnv merges template defaults with user-supplied values, enforcing the
// template's variable contract: only editable variables may be set, unknown keys
// are rejected (no arbitrary env injection into the container — e.g. LD_PRELOAD,
// JAVA_TOOL_OPTIONS), enum values must be valid, and required variables must end
// up non-empty.
func resolveEnv(tmpl *models.Template, reqEnv map[string]string) (map[string]string, error) {
	byEnv := make(map[string]models.TemplateVariable, len(tmpl.Variables))
	env := map[string]string{}
	for _, v := range tmpl.Variables {
		byEnv[v.EnvVariable] = v
		if v.Default != "" {
			env[v.EnvVariable] = v.Default
		}
	}
	for k, val := range reqEnv {
		v, ok := byEnv[k]
		if !ok {
			return nil, apierr.Newf("variable_unknown", apierr.Params{"variable": k}, "unknown variable %q", k)
		}
		if !v.Editable {
			// Tolerate a client echoing a non-editable variable back at its
			// default (a no-op); only reject an actual attempt to change it.
			if val == v.Default {
				continue
			}
			return nil, apierr.Newf("variable_not_editable", apierr.Params{"variable": k}, "variable %q is not editable", k)
		}
		if v.Type == models.VarEnum && len(v.Options) > 0 && !slices.Contains(v.Options, val) {
			return nil, apierr.Newf("variable_not_an_option", apierr.Params{"variable": k, "options": strings.Join(v.Options, ", ")}, "variable %q must be one of %v", k, v.Options)
		}
		if err := checkVariableSize(k, val); err != nil {
			return nil, err
		}
		if err := v.Validate(val); err != nil {
			return nil, err
		}
		env[k] = val
	}
	for _, v := range tmpl.Variables {
		if v.Required && strings.TrimSpace(env[v.EnvVariable]) == "" {
			return nil, apierr.Newf("variable_required", apierr.Params{"variable": v.EnvVariable}, "variable %q is required", v.EnvVariable)
		}
	}
	if err := checkVariablesSize(env); err != nil {
		return nil, err
	}
	return env, nil
}

// quotaError is a refusal under a quota, answered 403; failing to check one is
// the panel's own error.
type quotaError struct{ err *apierr.Error }

func (e *quotaError) Error() string { return e.err.Error() }

func (e *quotaError) Unwrap() error { return e.err }

// creationQuota returns what the servers u owns must satisfy for u to create
// one more with these limits, or nil when there is nothing to count. Admins are
// exempt. The rest is checked here; the totals are left to the returned check,
// which the store runs in the transaction that creates the server, so that
// parallel requests cannot all fit in the same room.
func creationQuota(u *models.User, memory, cpu, storage string) (func(owned []models.Server) error, error) {
	if u.HasAdminPerm(models.AdminPermServers) {
		return nil, nil
	}
	if u.MaxServers == 0 {
		return nil, &quotaError{apierr.New("server_creation_disabled", "your account may not create servers; an administrator can allow it")}
	}
	if u.MaxStorageMB == 0 {
		return nil, &quotaError{apierr.New("storage_not_allowed", "your account may not have storage, which every server needs; an administrator can allow it")}
	}
	if err := requireLimits(u, memory, cpu, "your account"); err != nil {
		return nil, err
	}
	if !models.Bounded(u.MaxServers) && !models.Bounded(u.MaxMemoryMB) && !models.Bounded(u.MaxCPUMilli) && !models.Bounded(u.MaxStorageMB) {
		return nil, nil
	}
	return func(owned []models.Server) error {
		if models.Bounded(u.MaxServers) && len(owned)+1 > u.MaxServers {
			return &quotaError{apierr.Newf("quota_servers", apierr.Params{"max": u.MaxServers}, "quota exceeded: at most %d servers", u.MaxServers)}
		}
		if err := withinStorageQuota(u, owned, storage); err != nil {
			return err
		}
		return withinResourceQuota(u, owned, memory, cpu)
	}, nil
}

// withinStorageQuota adds a new volume of size to those of servers and holds
// the sum against u's storage quota. A volume is counted at the size it was
// asked for: what a storage class that does not enforce it lets a server write
// beyond is not seen here (see docs/INSTALL.md).
func withinStorageQuota(u *models.User, servers []models.Server, size string) error {
	if !models.Bounded(u.MaxStorageMB) {
		return nil
	}
	total := storageMB(size)
	for i := range servers {
		total = addCapped(total, storageMB(servers[i].Storage.Size))
	}
	if total > u.MaxStorageMB {
		return &quotaError{apierr.Newf("quota_storage", apierr.Params{"max": u.MaxStorageMB}, "quota exceeded: storage %d MB", u.MaxStorageMB)}
	}
	return nil
}

// storageMB is a volume size in MiB, rounded up; an unreadable size counts as
// nothing (the creation that wrote it validated it), one stored before sizes
// were bounded as the most there is.
func storageMB(size string) int64 {
	q, err := quantity.Parse(strings.TrimSpace(size))
	if errors.Is(err, quantity.ErrRange) {
		return math.MaxInt64
	}
	if err != nil || q.Sign() <= 0 {
		return 0
	}
	const mib = 1 << 20
	b := q.Value()
	return b/mib + min(b%mib, 1)
}

// DefaultMaxVolumeSize bounds the data volume of a server created by someone
// without the servers admin permission, unless QUETZAL_MAX_VOLUME_SIZE sets
// another bound.
var DefaultMaxVolumeSize = resource.MustParse("100Gi")

// checkVolumeSize refuses a data volume larger than the panel's maximum from a
// caller without the servers admin permission. Any size was taken, 50Ti
// included, and provisioned as asked.
func (s *Server) checkVolumeSize(u *models.User, size string) error {
	if u != nil && u.HasAdminPerm(models.AdminPermServers) {
		return nil
	}
	q, err := quantity.Parse(size)
	if err != nil {
		return err
	}
	if q.Cmp(s.MaxVolumeSize) > 0 {
		return apierr.Newf("volume_too_large", apierr.Params{"max": s.MaxVolumeSize.String()}, "a server's volume may be at most %s; an administrator can create a bigger one", s.MaxVolumeSize.String())
	}
	return nil
}

// resourceQuota is creationQuota for new limits on a server u owns: the count
// of servers does not change, and the check is given u's other servers (the
// edited one's old limits are being replaced).
func resourceQuota(u *models.User, memory, cpu string) (func(others []models.Server) error, error) {
	if u.HasAdminPerm(models.AdminPermServers) {
		return nil, nil
	}
	if err := requireLimits(u, memory, cpu, "the owner"); err != nil {
		return nil, err
	}
	if !models.Bounded(u.MaxMemoryMB) && !models.Bounded(u.MaxCPUMilli) {
		return nil, nil
	}
	return func(others []models.Server) error { return withinResourceQuota(u, others, memory, cpu) }, nil
}

// requireLimits refuses a server without the limits its owner must set. Memory
// always: a pod without a limit may take all of its node's memory, Java takes
// 95% of it, and the other tenants' servers pay for it. CPU when the owner has
// a CPU quota, which a server without a limit would count as nothing against.
func requireLimits(u *models.User, memory, cpu, whose string) error {
	if strings.TrimSpace(memory) == "" {
		return &quotaError{apierr.New("memory_required", "a memory limit is required")}
	}
	if models.Bounded(u.MaxCPUMilli) {
		q, err := quantity.Parse(cpu)
		if err != nil || q.Sign() <= 0 {
			return &quotaError{apierr.Newf("cpu_limit_required", nil, "a positive CPU limit is required (%s has a CPU quota)", whose)}
		}
	}
	return nil
}

// withinResourceQuota adds the requested limits to those of servers and holds
// the sums against u's memory and CPU quotas.
func withinResourceQuota(u *models.User, servers []models.Server, memory, cpu string) error {
	memMB, cpuM := int64(0), int64(0)
	for i := range servers {
		mb, c := resourceTotals(servers[i].Resources)
		memMB = addCapped(memMB, mb)
		cpuM = addCapped(cpuM, c)
	}
	nmb, ncpu := resourceTotals(models.Resources{Memory: memory, CPU: cpu})
	if models.Bounded(u.MaxMemoryMB) && addCapped(memMB, nmb) > u.MaxMemoryMB {
		return &quotaError{apierr.Newf("quota_memory", apierr.Params{"max": u.MaxMemoryMB}, "quota exceeded: memory limit %d MB", u.MaxMemoryMB)}
	}
	if models.Bounded(u.MaxCPUMilli) && addCapped(cpuM, ncpu) > u.MaxCPUMilli {
		return &quotaError{apierr.Newf("quota_cpu", apierr.Params{"max": u.MaxCPUMilli}, "quota exceeded: CPU limit %dm", u.MaxCPUMilli)}
	}
	return nil
}

// resourceTotals converts a server's resource limits to (MB, millicores); zero
// when unset/unparseable.
func resourceTotals(rsc models.Resources) (mb, milli int64) {
	if rsc.Memory != "" {
		mb = limitValue(rsc.Memory, 0) / (1024 * 1024)
	}
	if rsc.CPU != "" {
		milli = limitValue(rsc.CPU, resource.Milli)
	}
	return mb, milli
}

// limitValue is a stored or requested limit at the given scale. One out of
// range, stored before limits were bounded, counts as the most it can, so that
// it never leaves a quota room to spare; a negative or unreadable one as
// nothing.
func limitValue(limit string, scale resource.Scale) int64 {
	q, err := quantity.Parse(limit)
	if errors.Is(err, quantity.ErrRange) {
		return math.MaxInt64
	}
	if err != nil || q.Sign() <= 0 {
		return 0
	}
	return q.ScaledValue(scale)
}

// addCapped adds two non-negative totals, held at math.MaxInt64 rather than
// wrapping negative.
func addCapped(a, b int64) int64 {
	if a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}

// httpErr carries a status and the error to answer with it out of the per-field
// update helpers.
type httpErr struct {
	code int
	err  error
}

func (e *httpErr) Error() string { return e.err.Error() }

// updateServerEnv re-resolves the server's startup variables, and returns the
// write that saves them.
// Unspecified known variables keep their current value, and a blank secret
// variable is preserved (so saving the form never wipes a stored password).
func (s *Server) updateServerEnv(r *http.Request, srv *models.Server, reqEnv map[string]string) (serverWrite, *httpErr) {
	tmpl, err := s.Store.GetTemplate(srv.TemplateID)
	if err != nil {
		return nil, &httpErr{http.StatusInternalServerError, errors.New("could not load template")}
	}
	currentSecret, err := s.Store.OpenSecrets(srv.SecretEnvEnc)
	if err != nil {
		return nil, &httpErr{http.StatusInternalServerError, errors.New("could not read current secrets")}
	}
	current := map[string]string{}
	for k, v := range srv.Env {
		current[k] = v
	}
	for k, v := range currentSecret {
		current[k] = v
	}
	merged, verr := resolveEnvUpdate(tmpl, current, withoutHiddenBlanks(tmpl, reqEnv, userFrom(r.Context()).HasAdminPerm(models.AdminPermServers)))
	if verr != nil {
		return nil, &httpErr{http.StatusBadRequest, verr}
	}
	if err := s.addsToStartup(userFrom(r.Context()), srv, tmpl, current, merged); err != nil {
		return nil, &httpErr{http.StatusForbidden, err}
	}
	secretNames := map[string]bool{}
	for _, v := range tmpl.Variables {
		if v.Secret {
			secretNames[v.EnvVariable] = true
		}
	}
	plainEnv, secretEnv := map[string]string{}, map[string]string{}
	for k, v := range merged {
		if secretNames[k] {
			secretEnv[k] = v
		} else {
			plainEnv[k] = v
		}
	}
	sealed, err := s.Store.SealSecrets(secretEnv)
	if err != nil {
		return nil, &httpErr{http.StatusInternalServerError, errors.New("failed to seal secrets")}
	}
	return func() *httpErr {
		if err := s.Store.UpdateServerEnv(srv.ID, plainEnv, sealed); err != nil {
			return &httpErr{http.StatusInternalServerError, err}
		}
		srv.Env = plainEnv
		srv.SecretEnvEnc = sealed
		s.audit(r, srv.ID, "server.env", "")
		return nil
	}, nil
}

// addsToStartup refuses values that would add arguments to a server's startup
// command, from a caller who may not decide what runs in the server: a subuser
// given its settings and not its files. An egg's startup often names a variable
// outside quotes, some of them on purpose, to take a list of options: whoever
// could put a file there to run anyway goes on setting those.
func (s *Server) addsToStartup(u *models.User, srv *models.Server, t *models.Template, current, env map[string]string) error {
	if s.can(u, srv, models.PermFiles) {
		return nil
	}
	split := reconciler.SplitVariables(srv, t)
	for _, v := range t.Variables {
		name := v.EnvVariable
		was, set := current[name]
		if !set {
			was = v.Default
		}
		if split[name] && env[name] != was && !plainArgRe.MatchString(env[name]) {
			return apierr.Newf("variable_adds_arguments", apierr.Params{"variable": name},
				"%q goes into the startup command as it is, where this value could change the command: use letters, digits and ._/,:=+%%@- without a dash at the start, or ask someone with the files permission", name)
		}
	}
	return nil
}

// plainArgRe is a value that a shell takes for one argument, however often it
// reads it, and a program for a value: not empty, which would leave the argument
// out, nor starting as options and lists of them do (-x, +x, @file).
var plainArgRe = regexp.MustCompile(`^(-?[0-9]+(\.[0-9]+)?|[\p{L}\p{N}/._][\p{L}\p{N}/._,:=+%@-]*)$`)

// resolveEnvSwitch builds a server's environment for a template it is being
// moved to. It starts from the new template's defaults and carries over the
// current value of each variable the new template also declares (same env
// name), so moving from one Minecraft egg to another keeps the version, the
// MOTD, the RCON password. A value is not carried where the new template would
// not accept it from the user: a variable it fixes (not editable) keeps the
// template's value, and a value outside a choice list is not forced into it.
// Those come back in reset, so the caller can say which settings changed.
// Explicit values in reqEnv are applied last, with the usual rules.
func resolveEnvSwitch(tmpl *models.Template, current, reqEnv map[string]string) (map[string]string, []string, error) {
	carry := map[string]string{}
	var reset []string
	for _, v := range tmpl.Variables {
		cur, ok := current[v.EnvVariable]
		if !ok || strings.TrimSpace(cur) == "" {
			continue
		}
		switch {
		case !v.Editable:
			if cur != v.Default {
				reset = append(reset, v.EnvVariable)
			}
		case v.Type == models.VarEnum && len(v.Options) > 0 && !slices.Contains(v.Options, cur):
			reset = append(reset, v.EnvVariable)
		case v.Validate(cur) != nil:
			reset = append(reset, v.EnvVariable) // the new template's rules refuse it
		default:
			carry[v.EnvVariable] = cur
		}
	}
	env, err := resolveEnvUpdate(tmpl, carry, reqEnv)
	if err != nil {
		return nil, nil, err
	}
	// A variable the request then set explicitly was not reset.
	reset = slices.DeleteFunc(reset, func(k string) bool { _, set := reqEnv[k]; return set })
	slices.Sort(reset)
	return env, reset, nil
}

// dropRevealed removes from env the variables from does not show its servers'
// owners and to does, and returns their names.
func dropRevealed(env map[string]string, from, to *models.Template) []string {
	shownBefore := map[string]bool{}
	for _, v := range from.Variables {
		shownBefore[v.EnvVariable] = !v.Hidden()
	}
	var dropped []string
	for _, v := range to.Variables {
		if _, set := env[v.EnvVariable]; set && !v.Hidden() && !shownBefore[v.EnvVariable] {
			delete(env, v.EnvVariable)
			dropped = append(dropped, v.EnvVariable)
		}
	}
	return dropped
}

// resolveEnvUpdate is resolveEnv's sibling for edits: it seeds from the server's
// current values (not just template defaults), keeps blank secrets, and enforces
// the same editable/enum/required contract.
func resolveEnvUpdate(tmpl *models.Template, current, reqEnv map[string]string) (map[string]string, error) {
	byEnv := make(map[string]models.TemplateVariable, len(tmpl.Variables))
	env := map[string]string{}
	for _, v := range tmpl.Variables {
		byEnv[v.EnvVariable] = v
		if v.Default != "" {
			env[v.EnvVariable] = v.Default
		}
	}
	for k, v := range current {
		if _, ok := byEnv[k]; ok {
			env[k] = v
		}
	}
	for k, val := range reqEnv {
		v, ok := byEnv[k]
		if !ok {
			return nil, apierr.Newf("variable_unknown", apierr.Params{"variable": k}, "unknown variable %q", k)
		}
		if !v.Editable {
			// Tolerate a client echoing a non-editable variable back at its
			// default (a no-op); only reject an actual attempt to change it.
			if val == v.Default {
				continue
			}
			return nil, apierr.Newf("variable_not_editable", apierr.Params{"variable": k}, "variable %q is not editable", k)
		}
		if v.Secret && strings.TrimSpace(val) == "" {
			continue // keep the current secret
		}
		if v.Type == models.VarEnum && len(v.Options) > 0 && !slices.Contains(v.Options, val) {
			return nil, apierr.Newf("variable_not_an_option", apierr.Params{"variable": k, "options": strings.Join(v.Options, ", ")}, "variable %q must be one of %v", k, v.Options)
		}
		if err := checkVariableSize(k, val); err != nil {
			return nil, err
		}
		if err := v.Validate(val); err != nil {
			return nil, err
		}
		env[k] = val
	}
	for _, v := range tmpl.Variables {
		if v.Required && strings.TrimSpace(env[v.EnvVariable]) == "" {
			return nil, apierr.Newf("variable_required", apierr.Params{"variable": v.EnvVariable}, "variable %q is required", v.EnvVariable)
		}
	}
	if err := checkVariablesSize(env); err != nil {
		return nil, err
	}
	return env, nil
}

// updateServerImage switches the image a server runs to another of its
// template's, as Pterodactyl's startup settings do. It took a reinstall, which
// re-ran the install script -- downloading the game again -- to go from Java 21
// to Java 25. The rule is the creation's: the template's list is the operator's
// curation, and only an administrator goes off it.
func (s *Server) updateServerImage(r *http.Request, srv *models.Server, image string) (serverWrite, *httpErr) {
	if image == "" {
		return nil, &httpErr{http.StatusBadRequest, apierr.New("image_required", "image is empty")}
	}
	if image == srv.Image {
		return nil, nil
	}
	tmpl, err := s.Store.GetTemplate(srv.TemplateID)
	if err != nil {
		return nil, &httpErr{http.StatusInternalServerError, errors.New("could not load template")}
	}
	if u := userFrom(r.Context()); u == nil || (!u.HasAdminPerm(models.AdminPermServers) && !templateOffersImage(tmpl, image)) {
		return nil, &httpErr{http.StatusBadRequest, apierr.New("image_not_offered", "image is not one of the template's")}
	}
	return func() *httpErr {
		if err := s.Store.UpdateServerImage(srv.ID, image); err != nil {
			return &httpErr{http.StatusInternalServerError, err}
		}
		s.audit(r, srv.ID, "server.image", srv.Image+" -> "+image)
		srv.Image = image
		return nil
	}, nil
}

// maxStartupBytes bounds a server's own startup command. Egg startups run to a
// few hundred bytes; this leaves room for a long JVM line and nothing silly.
const maxStartupBytes = 8 << 10

// updateServerStartup gives a server a startup command of its own, or takes it
// back to its template's (empty). It is the administrators' to change, as on
// Pterodactyl, where users see the startup but only edit its variables: the
// command is what runs in the server's container, and a subuser trusted with
// its settings is not thereby trusted to run anything there. A command that is
// the template's own, word for word, is stored as none, so the server goes on
// following the template.
func (s *Server) updateServerStartup(r *http.Request, srv *models.Server, startup string) (serverWrite, *httpErr) {
	if u := userFrom(r.Context()); u == nil || !u.HasAdminPerm(models.AdminPermServers) {
		return nil, &httpErr{http.StatusForbidden, apierr.New("startup_admin_only", "only an administrator can change a server's startup command; its variables are edited with the server's settings")}
	}
	startup = strings.TrimSpace(strings.ReplaceAll(startup, "\r\n", "\n"))
	if len(startup) > maxStartupBytes {
		return nil, &httpErr{http.StatusBadRequest, apierr.Newf("startup_too_long", apierr.Params{"max": maxStartupBytes}, "the startup command is longer than %d bytes", maxStartupBytes)}
	}
	if strings.ContainsRune(startup, 0) {
		return nil, &httpErr{http.StatusBadRequest, apierr.New("startup_invalid", "the startup command contains a NUL byte")}
	}
	tmpl, err := s.Store.GetTemplate(srv.TemplateID)
	if err != nil {
		return nil, &httpErr{http.StatusInternalServerError, errors.New("could not load template")}
	}
	if startup == strings.TrimSpace(tmpl.Startup) {
		startup = ""
	}
	if startup == srv.Startup {
		return nil, nil
	}
	return func() *httpErr {
		if err := s.Store.UpdateServerStartup(srv.ID, startup); err != nil {
			return &httpErr{http.StatusInternalServerError, err}
		}
		detail := note.New("startup_from_template", "back to the template's")
		if startup != "" {
			text := startup
			if len(text) > 300 {
				text = text[:300] + "…"
			}
			detail = note.Text(text)
		}
		s.auditNote(r, srv.ID, "server.startup", detail)
		srv.Startup = startup
		return nil
	}, nil
}

// updateServerResources validates new CPU/memory limits, and returns the write
// that saves them, enforcing the owner's quota (admins bypass), in one
// transaction with what it is given, if anything.
func (s *Server) updateServerResources(r *http.Request, srv *models.Server, rsc models.Resources) (func(with func(*store.Store) error) *httpErr, *httpErr) {
	// Stored as checked: a blank limit is none.
	rsc.Memory, rsc.CPU = strings.TrimSpace(rsc.Memory), strings.TrimSpace(rsc.CPU)
	if err := validateResources(rsc); err != nil {
		return nil, &httpErr{http.StatusBadRequest, err}
	}
	var withinQuota func([]models.Server) error
	if editor := userFrom(r.Context()); !editor.HasAdminPerm(models.AdminPermServers) {
		// The quota belongs to the owner, not the editor, so it has to be loaded.
		// Failing to load it used to skip the check entirely, which turned a
		// server whose owner had been deleted into one with no limit at all.
		owner, err := s.Store.GetUser(srv.OwnerID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, &httpErr{http.StatusConflict, apierr.New("server_without_owner", "this server has no owner; an administrator must reassign it before its resources can change")}
		}
		if err != nil {
			return nil, &httpErr{http.StatusInternalServerError, errors.New("could not load the server's owner")}
		}
		if withinQuota, err = resourceQuota(owner, rsc.Memory, rsc.CPU); err != nil {
			return nil, &httpErr{http.StatusForbidden, err}
		}
		// An administrator's servers answer to no quota: what theirs may use is
		// the limit they set, which a subuser may lower.
		if owner.HasAdminPerm(models.AdminPermServers) && (raisesLimit(srv.Resources.Memory, rsc.Memory) || raisesLimit(srv.Resources.CPU, rsc.CPU)) {
			return nil, &httpErr{http.StatusForbidden, apierr.New("limits_owner_only", "only an administrator can raise or remove the memory and CPU limits of an administrator's server")}
		}
	}
	return func(with func(*store.Store) error) *httpErr {
		err := s.Store.UpdateServerResourcesChecked(srv.ID, srv.OwnerID, rsc, withinQuota, with)
		var refused *quotaError
		switch {
		case errors.As(err, &refused):
			return &httpErr{http.StatusForbidden, err}
		case err != nil:
			return &httpErr{nodePortStatus(err), err}
		}
		srv.Resources = rsc
		s.audit(r, srv.ID, "server.resources", strings.TrimSpace(rsc.Memory+" "+rsc.CPU))
		return nil
	}, nil
}

// raisesLimit reports whether next allows more than cur, a server's current
// limit. None, or zero, is no limit. One that cannot be read is raised by
// anything.
func raisesLimit(cur, next string) bool {
	c, err := storedLimit(cur)
	if err != nil {
		return true
	}
	n, err := storedLimit(next)
	if err != nil {
		return true
	}
	return c.Sign() > 0 && (n.Sign() <= 0 || n.Cmp(c) > 0)
}

// storedLimit reads a limit, zero when there is none. One out of range, stored
// before limits were bounded, is the largest there is.
func storedLimit(limit string) (resource.Quantity, error) {
	limit = strings.TrimSpace(limit)
	if limit == "" {
		return resource.Quantity{}, nil
	}
	q, err := quantity.Parse(limit)
	if errors.Is(err, quantity.ErrRange) {
		return quantity.Max(), nil
	}
	return q, err
}

// minMemoryBytes is the smallest memory limit we accept. A bare number is bytes
// in Kubernetes quantity syntax, so "4" means 4 bytes — almost always a
// forgotten unit. Anything under a few MiB can't run a container and makes the
// kubelet fail the pod sandbox with a cryptic systemd/cgroup error, so we reject
// it up front with a hint instead.
const minMemoryBytes = 4 * 1024 * 1024 // 4Mi

// validateStorageSize checks the exact value persisted for the builders, which
// use resource.MustParse. Callers normalize input before validating and storing.
// hibernationProblem says what is wrong with a hibernation policy a client sent,
// or nil when it is fine.
func hibernationProblem(h models.Hibernation) error {
	if h.MaxPerAddress < 0 || h.MaxPerAddress > models.MaxProxyPerAddress {
		return apierr.Newf("hibernation_address_limit_invalid", apierr.Params{"max": models.MaxProxyPerAddress},
			"hibernation.maxPerAddress must be between 0 (the default) and %d", models.MaxProxyPerAddress)
	}
	if h.WakesPerAddress < 0 || h.WakesPerAddress > models.MaxWakesPerAddress {
		return apierr.Newf("hibernation_wake_limit_invalid", apierr.Params{"max": models.MaxWakesPerAddress},
			"hibernation.wakesPerAddress must be between 0 (no limit) and %d", models.MaxWakesPerAddress)
	}
	// A game set to read the header takes the address it is given: with the
	// proxy out of the way players reach the game themselves, and tell it any
	// address they like.
	if h.ProxyProtocol && !(h.Enabled && h.Proxy) {
		return apierr.New("proxy_protocol_needs_proxy",
			"hibernation.proxyProtocol passes players' addresses through the transparent proxy: it needs hibernation enabled with hibernation.proxy (turn off the game's PROXY setting, then proxyProtocol, before either)")
	}
	return nil
}

func validateStorageSize(size string) error {
	q, err := quantity.Parse(size)
	if errors.Is(err, quantity.ErrRange) {
		return errQuantityRange()
	}
	if err != nil {
		return apierr.Newf("storage_size_invalid", apierr.Params{"size": size}, "invalid storage size %q — use a Kubernetes quantity such as 10Gi or 500Mi", size)
	}
	if q.Sign() <= 0 {
		return apierr.Newf("storage_size_not_positive", apierr.Params{"size": size}, "storage size %q must be greater than zero", size)
	}
	return nil
}

// errQuantityRange refuses an amount beyond what quantity.Parse reads. It does
// not repeat the amount, which may be long.
func errQuantityRange() error {
	limit := quantity.Max()
	return apierr.Newf("quantity_out_of_range", apierr.Params{"max": limit.String()}, "a memory, CPU or storage amount is out of range: at most %s", limit.String())
}

func validateResources(rsc models.Resources) error {
	if strings.TrimSpace(rsc.Memory) != "" {
		q, err := quantity.Parse(rsc.Memory)
		if errors.Is(err, quantity.ErrRange) {
			return errQuantityRange()
		}
		if err != nil {
			return apierr.Newf("memory_invalid", apierr.Params{"memory": rsc.Memory}, "invalid memory %q", rsc.Memory)
		}
		if q.CmpInt64(minMemoryBytes) < 0 {
			return apierr.Newf("memory_too_small", apierr.Params{"memory": rsc.Memory}, "memory limit %q is too small — did you forget a unit? e.g. 4Gi or 512Mi", rsc.Memory)
		}
	}
	if strings.TrimSpace(rsc.CPU) != "" {
		q, err := quantity.Parse(rsc.CPU)
		if errors.Is(err, quantity.ErrRange) {
			return errQuantityRange()
		}
		if err != nil {
			return apierr.Newf("cpu_invalid", apierr.Params{"cpu": rsc.CPU}, "invalid cpu %q", rsc.CPU)
		}
		if q.Sign() < 0 {
			return apierr.Newf("cpu_negative", apierr.Params{"cpu": rsc.CPU}, "cpu limit %q cannot be negative", rsc.CPU)
		}
	}
	return nil
}

// serverWrite is a change to a server whose request has been checked. It may
// still be refused for what only the write can tell: a quota, a node port.
type serverWrite func() *httpErr

type updateServerRequest struct {
	// Name, when present, renames the server. Only the displayed name changes:
	// the slug, and with it every Kubernetes object and address, stays put.
	Name *string `json:"name"`
	// Expose, when present, reconfigures external reachability (and reallocates
	// or frees pool node ports accordingly).
	Expose *models.Expose `json:"expose"`
	// NodePorts moves ports of a server published on node ports to those chosen,
	// by port number (TCP and UDP on one number share theirs). Administrators.
	NodePorts map[int32]int32 `json:"nodePorts"`
	// Hibernation, when present, updates the idle scale-to-zero policy.
	Hibernation *models.Hibernation `json:"hibernation"`
	// SFTP, when present, toggles the SFTP sidecar.
	SFTP *models.SFTPConfig `json:"sftp"`
	// EULAAccepted, when present, sets Minecraft EULA acceptance (templates with
	// the "eula" egg feature). Applied on the next reconcile.
	EULAAccepted *bool `json:"eulaAccepted"`
	// Env, when present, edits the server's startup variables (validated against
	// the template's variable contract). Secret variables left blank are kept.
	Env *map[string]string `json:"env"`
	// Resources, when present, updates the CPU/memory limits (re-checked against
	// the owner's quota). Applied on the next reconcile, which restarts the pod.
	Resources *models.Resources `json:"resources"`
	// Ports, when present, replaces the server's per-server port set (the ports
	// editor for imported eggs). Reallocates pool node ports as needed and rolls
	// the pod on the next reconcile.
	Ports *[]models.PortSpec `json:"ports"`
	// Reaches, when present, replaces the servers this one may reach inside the
	// cluster (models.Server.Reaches), by slug.
	Reaches *[]string `json:"reaches"`
	// Image, when present, switches the image the server runs (one of its
	// template's, unless an administrator names another). Applied on the next
	// reconcile, which restarts the pod.
	Image *string `json:"image"`
	// Startup, when present, gives the server a startup command of its own
	// (administrators only); empty goes back to the template's. Applied on the
	// next reconcile, which restarts the pod.
	Startup *string `json:"startup"`
}

func (s *Server) handleUpdateServer(w http.ResponseWriter, r *http.Request) {
	srv, ok := s.requireServer(w, r, models.PermSettings)
	if !ok {
		return
	}
	if transferInProgress(w, srv) {
		return
	}
	var req updateServerRequest
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	// Everything is checked before anything is written: a request refused for one
	// of its fields used to leave those before it changed. What a write can still
	// refuse, the owner's quota and a node port, comes first and in one go.
	var writes []serverWrite
	var saveLimits func(with func(*store.Store) error) *httpErr
	if req.Resources != nil {
		var err *httpErr
		if saveLimits, err = s.updateServerResources(r, srv, *req.Resources); err != nil {
			writeErr(w, err.code, err.err)
			return
		}
	}
	var saveNetwork func(*store.Store) error
	var networkSaved func()
	// The port set and/or the exposure: recomputed together, so the pool
	// node-port allocations stay consistent with both.
	if req.Ports != nil || req.Expose != nil || len(req.NodePorts) > 0 {
		portsChanged := req.Ports != nil
		newPorts := srv.Ports
		if portsChanged {
			sanitized, perr := sanitizePorts(*req.Ports)
			if perr != nil {
				writeErr(w, http.StatusBadRequest, perr)
				return
			}
			if err := checkPortCount(userFrom(r.Context()), sanitized, srv.Ports); err != nil {
				writeErr(w, http.StatusForbidden, err)
				return
			}
			newPorts = sanitized
		}
		expose := srv.Expose
		if req.Expose != nil {
			expose = patchExpose(srv.Expose, *req.Expose)
		}
		if err := authorizeExpose(userFrom(r.Context()), &expose, srv.Expose); err != nil {
			writeErr(w, http.StatusForbidden, err)
			return
		}
		if err := validateExpose(expose, newPorts); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if len(req.NodePorts) > 0 {
			if !userFrom(r.Context()).HasAdminPerm(models.AdminPermServers) {
				writeCode(w, http.StatusForbidden, "node_ports_admin_only", "only an administrator can choose a node port")
				return
			}
			if err := s.checkNodePorts(req.NodePorts, expose, newPorts); err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
		}
		var ports []models.PortSpec
		saveNetwork = func(st *store.Store) (err error) {
			// The server's node port entries follow the new list in the same
			// transaction that saves it: those of ports it no longer has go back
			// to the pool, the others stay, so unchanged external ports keep their
			// number -- also while the server is not published on node ports,
			// since switching back used to give it new ones, and the address its
			// players, a box's port forwarding and an SRV record knew all to redo.
			// A refused request changes nothing.
			ports, err = s.setServerNetworking(st, srv.ID, expose, newPorts, req.NodePorts)
			return err
		}
		networkSaved = func() {
			srv.Expose = expose
			srv.Ports = ports
			detail := fmt.Sprintf("expose=%s ports=%d", expose.ServiceType(), len(ports))
			params := note.Params{"expose": string(expose.ServiceType()), "ports": len(ports)}
			if len(req.NodePorts) > 0 {
				var chosen []string
				for _, port := range slices.Sorted(maps.Keys(req.NodePorts)) {
					chosen = append(chosen, fmt.Sprintf("%d->%d", port, req.NodePorts[port]))
				}
				detail += " " + strings.Join(chosen, " ")
				params["nodePorts"] = chosen
			}
			s.auditNote(r, srv.ID, "server.update", note.Newf("network_updated", params, "%s", detail))
		}
	}
	if saveLimits != nil {
		writes = append(writes, func() *httpErr { return saveLimits(saveNetwork) })
	} else if saveNetwork != nil {
		writes = append(writes, func() *httpErr {
			if err := saveNetwork(s.Store); err != nil {
				return &httpErr{nodePortStatus(err), err}
			}
			return nil
		})
	}
	if networkSaved != nil {
		writes = append(writes, func() *httpErr { networkSaved(); return nil })
	}
	if req.Name != nil {
		name, err := cleanServerName(*req.Name)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if name != srv.DisplayName {
			writes = append(writes, func() *httpErr {
				if err := s.Store.UpdateServerName(srv.ID, name); err != nil {
					return &httpErr{http.StatusInternalServerError, err}
				}
				s.audit(r, srv.ID, "server.rename", name)
				srv.DisplayName = name
				return nil
			})
		}
	}
	if req.Hibernation != nil {
		if err := hibernationProblem(*req.Hibernation); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		// Turned on, or changed while on: the idle countdown starts now. It used
		// to run from the server's last activity, however long ago, and a server
		// nobody had joined for a day went to sleep seconds after hibernation
		// was turned on.
		var rearm *time.Time
		if req.Hibernation.Enabled && *req.Hibernation != srv.Hibernation {
			now := time.Now()
			rearm = &now
		}
		writes = append(writes, func() *httpErr {
			if err := s.Store.UpdateServerHibernation(srv.ID, *req.Hibernation, rearm); err != nil {
				return &httpErr{http.StatusInternalServerError, err}
			}
			srv.Hibernation = *req.Hibernation
			// The policy write wakes atomically, even if this snapshot was awake.
			if !req.Hibernation.Enabled {
				srv.Hibernated = false
			}
			s.auditNote(r, srv.ID, "server.hibernation", onOff(req.Hibernation.Enabled, "true", "false"))
			return nil
		})
	}
	if req.SFTP != nil {
		writes = append(writes, func() *httpErr {
			if err := s.Store.UpdateServerSFTP(srv.ID, *req.SFTP); err != nil {
				return &httpErr{http.StatusInternalServerError, err}
			}
			srv.SFTP = *req.SFTP
			s.auditNote(r, srv.ID, "server.sftp", onOff(req.SFTP.Enabled, "true", "false"))
			return nil
		})
	}
	if req.Reaches != nil {
		slugs, held, herr := s.checkReaches(r, srv, *req.Reaches)
		if herr != nil {
			writeErr(w, herr.code, herr.err)
			return
		}
		writes = append(writes, func() *httpErr {
			slugs, err := s.Store.UpdateServerReaches(srv.ID, slugs, held)
			if err != nil {
				return &httpErr{http.StatusInternalServerError, err}
			}
			// The other server's owner is told too: its log is where they look.
			for _, slug := range slugs {
				if slices.Contains(srv.Reaches, slug) {
					continue
				}
				if target, err := s.Store.GetServerBySlug(slug); err == nil {
					s.auditNote(r, target.ID, "server.reaches", note.Newf("link_from_added", note.Params{"server": srv.Slug}, "now reached by %s", srv.Slug))
				}
			}
			srv.Reaches = slugs
			s.audit(r, srv.ID, "server.reaches", strings.Join(slugs, ", "))
			// An access that ended between the check and the write did not see
			// these links.
			theirs := slices.DeleteFunc(slices.Clone(slugs), func(slug string) bool { return slices.Contains(held, slug) })
			if u, err := s.resolveCurrentUser(r, false); err != nil || !s.mayReach(u, theirs) {
				s.closeLinksFrom(r, srv)
				if again, err := s.Store.GetServer(srv.ID); err == nil {
					srv.Reaches = again.Reaches
				}
			}
			return nil
		})
	}
	if req.EULAAccepted != nil {
		writes = append(writes, func() *httpErr {
			if err := s.Store.UpdateServerEULA(srv.ID, *req.EULAAccepted); err != nil {
				return &httpErr{http.StatusInternalServerError, err}
			}
			srv.EULAAccepted = *req.EULAAccepted
			s.auditNote(r, srv.ID, "server.eula", onOff(*req.EULAAccepted, "true", "false"))
			return nil
		})
	}
	if req.Env != nil {
		write, err := s.updateServerEnv(r, srv, *req.Env)
		if err != nil {
			writeErr(w, err.code, err.err)
			return
		}
		if write != nil {
			writes = append(writes, write)
		}
	}
	if req.Image != nil {
		write, err := s.updateServerImage(r, srv, strings.TrimSpace(*req.Image))
		if err != nil {
			writeErr(w, err.code, err.err)
			return
		}
		if write != nil {
			writes = append(writes, write)
		}
	}
	if req.Startup != nil {
		write, err := s.updateServerStartup(r, srv, *req.Startup)
		if err != nil {
			writeErr(w, err.code, err.err)
			return
		}
		if write != nil {
			writes = append(writes, write)
		}
	}
	for _, write := range writes {
		if err := write(); err != nil {
			writeErr(w, err.code, err.err)
			return
		}
	}
	writeJSON(w, http.StatusOK, s.viewOf(userFrom(r.Context()), srv))
}

// handleReinstallServer re-runs a server's install script (egg
// scripts.installation), optionally wiping the data volume first -- all of it,
// or all but the paths the request keeps: a clean reinstall. It bumps the
// install generation so the install init container re-runs; the change rolls the
// pod on the next reconcile (and, for a stopped server, runs on next start).
func (s *Server) handleReinstallServer(w http.ResponseWriter, r *http.Request) {
	srv, ok := s.requireServer(w, r, models.PermSettings)
	if !ok {
		return
	}
	if transferInProgress(w, srv) {
		return
	}
	current, err := s.Store.GetTemplate(srv.TemplateID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load template")
		return
	}
	var req struct {
		WipeData bool `json:"wipeData"`
		// Keep spares these paths from the wipe: a clean reinstall, which
		// deletes everything else -- an old modpack's mods, configs and
		// scripts -- before the install puts the new version in. Relative to
		// the server's files, shell patterns allowed. Only with WipeData.
		Keep []string `json:"keep"`
		// Template moves the server to another template (by slug) as part of
		// the reinstall: another egg for the same game -- Paper to Fabric,
		// keeping the world -- or another game altogether. Empty keeps it.
		Template string `json:"template"`
		// Image picks one of the target template's images. Empty keeps the
		// current image when the target offers it, else takes its default.
		Image string `json:"image"`
		// Env sets variables of the new template, on top of what is carried
		// over from the current one. Only with a template change: the current
		// template's variables have their own endpoint.
		Env map[string]string `json:"env"`
	}
	// The body is optional (a bare reinstall keeps the data), but one that does
	// not parse is refused: silently ignoring a misspelt "template" would run a
	// reinstall of the old one instead of the change that was asked for.
	if err := decodeJSON(r, &req); err != nil && !errors.Is(err, io.EOF) {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	keep, err := models.CleanKeepPaths(req.Keep)
	if err != nil {
		writeErr(w, http.StatusBadRequest, apierr.Detail("reinstall_keep_invalid", "", err))
		return
	}
	if len(keep) > 0 && !req.WipeData {
		// Without the wipe nothing is deleted, so there is nothing to keep
		// from it; a list here is a request for a clean reinstall that forgot
		// to ask for one, and running a plain reinstall instead would leave
		// the old files it meant to clear.
		writeCode(w, http.StatusBadRequest, "keep_without_wipe", "keep applies to a reinstall that deletes the files (wipeData); without it they are all kept")
		return
	}
	u := userFrom(r.Context())

	target := current
	switching := req.Template != "" && req.Template != current.Slug
	if switching {
		// Choosing the template is choosing what the server is. A subuser trusted
		// with its settings may reinstall it; changing it into another game is
		// its owner's call, or an administrator's (Pterodactyl leaves egg changes
		// to administrators alone).
		if u == nil || (u.ID != srv.OwnerID && !u.HasAdminPerm(models.AdminPermServers)) {
			writeCode(w, http.StatusForbidden, "template_change_forbidden", "only the server's owner or an administrator can change its template")
			return
		}
		if target, err = s.Store.GetTemplateBySlug(req.Template); err != nil {
			writeRequestError(w, unlessFailed(err, apierr.New("template_unknown", "unknown template")))
			return
		}
	} else if len(req.Env) > 0 {
		writeCode(w, http.StatusBadRequest, "env_without_template_change", "env is only accepted with a template change; set this template's variables through the server's variables instead")
		return
	}
	installs := target.Install != nil && strings.TrimSpace(target.Install.Script) != ""
	if !installs && !switching {
		writeCode(w, http.StatusBadRequest, "template_without_install", "this server's template has no install script to run")
		return
	}
	if !installs && req.WipeData {
		// The wipe is done by the install step, before the script runs.
		writeCode(w, http.StatusBadRequest, "template_without_install_wipe", "the target template has no install step, so nothing would wipe the data; switch without wiping, or delete the files first")
		return
	}

	image := srv.Image
	switch {
	case req.Image != "":
		if u == nil || (!u.HasAdminPerm(models.AdminPermServers) && !templateOffersImage(target, req.Image)) {
			// Same rule as at creation: the template's image list is the
			// operator's curation; only an administrator goes off it.
			writeCode(w, http.StatusBadRequest, "image_not_offered", "image is not one of the template's")
			return
		}
		image = req.Image
	case switching && !templateOffersImage(target, srv.Image):
		image = defaultImage(target)
	}
	if image == "" {
		writeCode(w, http.StatusBadRequest, "template_without_image", "the target template offers no image to run")
		return
	}

	env, secretEnc := srv.Env, srv.SecretEnvEnc
	var reset []string
	if switching {
		cur := map[string]string{}
		for k, v := range srv.Env {
			cur[k] = v
		}
		secrets, err := s.Store.OpenSecrets(srv.SecretEnvEnc)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not read the server's secret variables")
			return
		}
		for k, v := range secrets {
			cur[k] = v
		}
		// A value the current template hides does not move to one that shows it.
		var kept []string
		if !u.HasAdminPerm(models.AdminPermServers) {
			kept = dropRevealed(cur, current, target)
		}
		resolved, rs, err := resolveEnvSwitch(target, cur, withoutHiddenBlanks(target, req.Env, u.HasAdminPerm(models.AdminPermTemplates)))
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		for _, k := range kept {
			if _, set := req.Env[k]; !set {
				rs = append(rs, k)
			}
		}
		slices.Sort(rs)
		reset = rs
		// Split by the new template's idea of what is secret, as at creation.
		plain, secret := map[string]string{}, map[string]string{}
		isSecret := map[string]bool{}
		for _, v := range target.Variables {
			isSecret[v.EnvVariable] = v.Secret
		}
		for k, v := range resolved {
			if isSecret[k] {
				secret[k] = v
			} else {
				plain[k] = v
			}
		}
		if secretEnc, err = s.Store.SealSecrets(secret); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to seal secrets")
			return
		}
		env = plain
	}

	// A startup command of the server's own was written for the template it
	// leaves -- its jar, its arguments -- and would start the new one wrong.
	dropStartup := switching && srv.Startup != ""
	if err := s.Store.ReinstallServer(srv.ID, store.ServerReinstall{
		TemplateID: target.ID, TemplateVersion: target.Version, Image: image,
		Env: env, SecretEnvEnc: secretEnc, Install: installs, Wipe: req.WipeData, Keep: keep,
		DropStartup: dropStartup, EvenSuspended: u.HasAdminPerm(models.AdminPermServers),
	}); err != nil {
		writePowerError(w, err)
		return
	}
	detail, p := fmt.Sprintf("wipeData=%v", req.WipeData), note.Params{"wipe": req.WipeData}
	if len(keep) > 0 {
		detail += " keep=" + strings.Join(keep, ",")
		p["keep"] = keep
	}
	if switching {
		p["fromTemplate"], p["template"], p["image"] = current.Slug, target.Slug, image
		detail = fmt.Sprintf("template %s -> %s, image %s, %s", current.Slug, target.Slug, image, detail)
		if dropStartup {
			detail += ", its own startup command dropped"
			p["startupDropped"] = true
		}
		if len(reset) > 0 {
			detail += ", reset to the template's defaults: " + strings.Join(reset, ", ")
			p["reset"] = reset
		}
	} else if image != srv.Image {
		p["fromImage"], p["image"] = srv.Image, image
		detail = fmt.Sprintf("image %s -> %s, %s", srv.Image, image, detail)
	}
	s.auditNote(r, srv.ID, "server.reinstall", note.Newf("reinstall_requested", p, "%s", detail))
	status := "reinstalling"
	if !installs {
		status = "switched"
	}
	if reset == nil {
		reset = []string{}
	}
	if keep == nil {
		keep = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": status, "wipeData": req.WipeData, "template": target.Slug, "image": image,
		// What the wipe spares; empty when it takes everything, or there is none.
		"keep": keep,
		// Variables of the new template whose current value was not carried over
		// and took the template's default instead.
		"reset": reset,
		// The server had a startup command of its own, and runs the new
		// template's from now on.
		"startupDropped": dropStartup,
	})
}

// setServerNetworking saves a server's exposure and ports, publishing them on
// stable node ports from the control-plane pool when it is exposed that way.
// Ports sharing a number (TCP + UDP) resolve to the same pool entry, so they
// publish the same external port -- which is the point of exposing both
// protocols on one number. The SFTP port's entry is the reconciler's to keep.
func (s *Server) setServerNetworking(st *store.Store, serverID uint, expose models.Expose, ports []models.PortSpec, chosen map[int32]int32) ([]models.PortSpec, error) {
	return st.SetServerNetworking(serverID, expose, ports,
		expose.ServiceType() == models.ExposeNodePort, chosen,
		[]string{reconciler.SFTPPortName}, s.NodePortMin, s.NodePortMax)
}

// checkNodePorts checks the node ports chosen for a server: for ports it has,
// published that way, and in the panel's range -- the one the firewall is open
// for, and that nothing else is meant to draw from.
func (s *Server) checkNodePorts(chosen map[int32]int32, expose models.Expose, ports []models.PortSpec) error {
	if expose.ServiceType() != models.ExposeNodePort {
		return apierr.New("node_ports_unused", "this server is not published on node ports")
	}
	lo, hi := cmp.Or(s.NodePortMin, store.DefaultNodePortMin), cmp.Or(s.NodePortMax, store.DefaultNodePortMax)
	for _, port := range slices.Sorted(maps.Keys(chosen)) {
		if !slices.ContainsFunc(ports, func(p models.PortSpec) bool { return p.Port == port }) {
			return apierr.Newf("node_port_unknown_port", apierr.Params{"port": port}, "this server has no port %d to give a node port", port)
		}
		if n := chosen[port]; n < lo || n > hi {
			return apierr.Newf("node_port_out_of_range", apierr.Params{"min": lo, "max": hi}, "a node port is chosen in the panel's range, %d to %d", lo, hi)
		}
	}
	return nil
}

// maxTenantPortNumbers caps the port numbers of a server whose ports someone
// without the servers admin permission sets. Published on node ports, each
// number takes an entry of the pool that every server shares, which a single
// tenant's list of thousands used to empty for all the others. An
// administrator, or a template they wrote, may go beyond it.
const maxTenantPortNumbers = 32

// checkPortCount refuses a port list with more than maxTenantPortNumbers
// numbers from a caller without the servers admin permission, unless it has no
// more than prev, the list it replaces (or the template's): editing a server
// an administrator set up with more stays possible.
func checkPortCount(u *models.User, ports, prev []models.PortSpec) error {
	if u != nil && u.HasAdminPerm(models.AdminPermServers) {
		return nil
	}
	n := portNumbers(ports)
	if n <= maxTenantPortNumbers || n <= portNumbers(prev) {
		return nil
	}
	return apierr.Newf("ports_too_many", apierr.Params{"max": maxTenantPortNumbers}, "a server may have at most %d port numbers; an administrator can give it more", maxTenantPortNumbers)
}

// portNumbers counts the distinct numbers of a port list: TCP and UDP on one
// number share a node port.
func portNumbers(ports []models.PortSpec) int {
	seen := map[int32]bool{}
	for _, p := range ports {
		seen[p.Port] = true
	}
	return len(seen)
}

// nodePortStatus is the status for a failed node-port allocation: a conflict
// when the range is used up or the port chosen is taken, the panel's own
// failure otherwise. Every failure used to be a 409, a database error included.
func nodePortStatus(err error) int {
	if errors.Is(err, store.ErrNoFreeNodePort) || errors.Is(err, store.ErrNodePortTaken) {
		return http.StatusConflict
	}
	return http.StatusInternalServerError
}

// authorizeExpose settles what of a server's exposure only an administrator
// may change. Annotations are copied onto the Service verbatim, and other
// controllers act on them: external-dns creates the record a hostname
// annotation names, MetalLB hands out the address one asks for, a cloud
// provider bills for the load balancer. That is the operator's business, and the
// panel does not offer it — but the endpoint did, to anyone who could create a
// server, which on a shared install means a player claiming a record in the
// operator's DNS zone.
//
// prev is what is already stored, so a non-admin editing anything else about the
// exposure keeps annotations an admin set rather than silently dropping them.
func authorizeExpose(u *models.User, e *models.Expose, prev models.Expose) error {
	if u != nil && u.HasAdminPerm(models.AdminPermServers) {
		return nil
	}
	// A load balancer is an address out of the operator's pool, or one their
	// cloud bills by the month: a server's owner, or a subuser allowed its
	// settings, could take one per click. Keeping one an admin gave, or giving
	// it up, is theirs to do.
	if e.ServiceType() == models.ExposeLoadBalancer && prev.ServiceType() != models.ExposeLoadBalancer {
		return apierr.New("load_balancer_admin_only", "only an administrator can expose a server through a load balancer")
	}
	if len(e.Annotations) > 0 && !sameAnnotations(e.Annotations, prev.Annotations) {
		return apierr.New("annotations_admin_only", "only an administrator can set service annotations")
	}
	// The public address says where the operator's network sends players: a
	// player who could set it could point everyone sharing the server at an
	// address of their choosing.
	if !samePublicAddress(e.Public, prev.Public) {
		return apierr.New("public_address_admin_only", "only an administrator can set the public address")
	}
	e.Annotations, e.Public = prev.Annotations, prev.Public
	return nil
}

func samePublicAddress(a, b *models.PublicAddress) bool {
	empty := func(p *models.PublicAddress) bool { return p == nil || (p.Host == "" && len(p.Ports) == 0) }
	if empty(a) || empty(b) {
		return empty(a) && empty(b)
	}
	if a.Host != b.Host || len(a.Ports) != len(b.Ports) {
		return false
	}
	for k, v := range a.Ports {
		if w, ok := b.Ports[k]; !ok || w != v {
			return false
		}
	}
	return true
}

// patchExpose applies an exposure PATCH field by field: what the request
// leaves out keeps its value. The panel sends the type alone when it switches
// it, and replacing the whole exposure dropped the annotations an admin had
// set (external-dns then deleted the server's record) and a preserveClientIP
// turned off. An empty annotations object clears them.
func patchExpose(cur, req models.Expose) models.Expose {
	if req.Type != "" {
		cur.Type = req.Type
	}
	if req.Annotations != nil {
		cur.Annotations = req.Annotations
	}
	if req.PreserveClientIP != nil {
		cur.PreserveClientIP = req.PreserveClientIP
	}
	// The public address is edited as a whole; an empty one clears it.
	if req.Public != nil {
		cur.Public = req.Public
		if cur.Public.Host == "" && len(cur.Public.Ports) == 0 {
			cur.Public = nil
		}
	}
	return cur
}

func sameAnnotations(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

func validateExpose(e models.Expose, ports []models.PortSpec) error {
	switch e.ServiceType() {
	case models.ExposeClusterIP, models.ExposeNodePort, models.ExposeLoadBalancer:
	default:
		return apierr.Newf("expose_type_invalid", apierr.Params{"type": e.Type}, "invalid expose type %q", e.Type)
	}
	if e.External() && len(ports) == 0 {
		return apierr.New("expose_without_ports", "cannot publish a server that declares no ports")
	}
	return validatePublicAddress(e.Public, ports)
}

// publicHostRe is a host name or an IPv4 address: what players type, without
// a scheme, a port or a path.
var publicHostRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*$`)

// validatePublicAddress checks a public address against the server's ports: a
// host players can type, and public ports for ports the server has.
func validatePublicAddress(pub *models.PublicAddress, ports []models.PortSpec) error {
	if pub == nil {
		return nil
	}
	if h := pub.Host; h != "" {
		if len(h) > 253 || (!publicHostRe.MatchString(h) && net.ParseIP(h) == nil) {
			return apierr.Newf("public_host_invalid", apierr.Params{"host": h}, "public host %q is not a host name or an IP address", h)
		}
	}
	have := map[string]bool{}
	for _, p := range ports {
		have[models.PublicPortKey(p.Port, p.Protocol)] = true
	}
	for k, v := range pub.Ports {
		if !have[k] {
			return apierr.Newf("public_port_unknown", apierr.Params{"port": k}, "public port given for %s, which the server does not have", k)
		}
		if v < 1 || v > 65535 {
			return apierr.Newf("public_port_out_of_range", apierr.Params{"value": v, "port": k}, "public port %d for %s is out of range", v, k)
		}
	}
	return nil
}

// sanitizePorts validates and normalizes user-supplied per-server ports (used by
// servers created from eggs, which declare none): valid port range, TCP/UDP
// protocol (default TCP), a generated name when blank, and exactly one primary
// (the first when none is marked). The NodePort field is ignored — it is
// allocated server-side from the pool.
// portNameRe is what Kubernetes accepts for a port name. The Service side takes
// an RFC 1123 label, but the same name goes on the container port, which is
// stricter, so this is the stricter of the two.
var portNameRe = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

// validatePortName rejects a name Kubernetes will not take. Without this the
// server was created happily and its Service was then refused on every reconcile
// for good: no networking, nothing in the panel to say why, and the reason only
// in the controller's log.
func validatePortName(name string) error {
	switch {
	case len(name) > 15:
		return apierr.Newf("port_name_too_long", apierr.Params{"name": name}, "port name %q is too long (15 characters at most)", name)
	case !portNameRe.MatchString(name):
		return apierr.Newf("port_name_invalid", apierr.Params{"name": name}, "port name %q must be lowercase letters, digits and dashes, starting and ending with a letter or digit", name)
	case !strings.ContainsAny(name, "abcdefghijklmnopqrstuvwxyz"):
		return apierr.Newf("port_name_invalid", apierr.Params{"name": name}, "port name %q must contain at least one letter", name)
	}
	return nil
}

func sanitizePorts(in []models.PortSpec) ([]models.PortSpec, error) {
	out := make([]models.PortSpec, 0, len(in))
	primaries := 0
	seen := map[string]bool{}
	seenName := map[string]int32{} // name -> the port that has it
	// A port number carrying both TCP and UDP (e.g. Minecraft Java game 25565/TCP
	// + query 25565/UDP, or a Source game 27015/UDP + RCON 27015/TCP) needs its
	// auto-generated names disambiguated by protocol, since Kubernetes requires
	// unique ServicePort/containerPort names. Single-protocol ports keep the bare
	// "p<port>" so existing servers aren't renamed (which would reallocate their
	// node port).
	portCount := map[int32]int{}
	for _, p := range in {
		portCount[p.Port]++
	}
	for _, p := range in {
		if p.Port < 1 || p.Port > 65535 {
			return nil, apierr.Newf("port_invalid", apierr.Params{"port": p.Port}, "invalid port %d (want 1-65535)", p.Port)
		}
		proto := strings.ToUpper(strings.TrimSpace(p.Protocol))
		if proto == "" {
			proto = "TCP"
		}
		if proto != "TCP" && proto != "UDP" {
			return nil, apierr.Newf("protocol_invalid", apierr.Params{"protocol": p.Protocol}, "invalid protocol %q (want TCP or UDP)", p.Protocol)
		}
		key := fmt.Sprintf("%d/%s", p.Port, proto)
		if seen[key] {
			return nil, apierr.Newf("port_duplicate", apierr.Params{"port": key}, "duplicate port %s", key)
		}
		seen[key] = true
		name := strings.TrimSpace(p.Name)
		if name == "" {
			if portCount[p.Port] > 1 {
				name = fmt.Sprintf("p%d-%s", p.Port, strings.ToLower(proto))
			} else {
				name = fmt.Sprintf("p%d", p.Port)
			}
		}
		if err := validatePortName(name); err != nil {
			return nil, err
		}
		if other, dup := seenName[name]; dup {
			if other == p.Port {
				// One port on TCP and UDP is two entries, which Kubernetes
				// needs to tell apart by name.
				return nil, apierr.Newf("port_name_duplicate", apierr.Params{"name": name}, "duplicate port name %q: the TCP and UDP entries of port %d need a name each, or none (they are then named p%d-tcp and p%d-udp)",
					name, p.Port, p.Port, p.Port)
			}
			return nil, apierr.Newf("port_name_duplicate", apierr.Params{"name": name}, "duplicate port name %q", name)
		}
		seenName[name] = p.Port
		if p.Primary {
			primaries++
		}
		out = append(out, models.PortSpec{Name: name, Port: p.Port, Protocol: proto, Primary: p.Primary})
	}
	if primaries > 1 {
		return nil, apierr.New("port_primary_duplicate", "only one port can be primary")
	}
	if primaries == 0 && len(out) > 0 {
		out[0].Primary = true
	}
	return out, nil
}

func (s *Server) handleDeleteServer(w http.ResponseWriter, r *http.Request) {
	srv, ok := s.requireServer(w, r, models.PermDelete)
	if !ok {
		return
	}
	cs, _, err := s.clientsFor(srv)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, kubeError("cluster_unavailable", "target cluster unavailable", err))
		return
	}
	// Work out what purging the server's snapshots would take while its rows are
	// still there to read — but do not act on it yet. Destroying snapshots is the
	// one step here that cannot be undone, so it waits until the delete has
	// actually committed below.
	purge := s.planBackupPurge(srv)
	// Remove the DB rows, all of them at once, BEFORE the namespace. Once the server row is gone the
	// reconciler won't recreate the workload, closing the window where a
	// concurrent reconcile could re-materialize the namespace between teardown
	// and row deletion. GCOrphanNamespaces is the backstop for the namespace.
	if err := s.Store.DeleteServer(srv.ID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, 0, "server.delete", srv.Slug)
	// Past the point of no return: the server is gone, so nothing references its
	// repository any more and it would sit in the bucket for good — unreachable
	// from the panel and still billed. Asynchronous (the Job outlives this
	// request); a failure is logged rather than silent.
	if purge != nil {
		s.runBackupPurge(r.Context(), srv.Slug, *purge)
	}
	// Delete the namespace, cascading its pod, service, config AND the data PVC —
	// so the volume and its data are reclaimed and no orphaned resources are left.
	// Best-effort; if it fails, GCOrphanNamespaces (which deletes managed
	// namespaces with no matching server row) cleans up.
	if err := s.deleteNamespace(r.Context(), cs, srv.Namespace); err != nil {
		log.Printf("delete server %s: namespace teardown deferred to GC: %v", srv.Slug, err)
	}
	// Last, since a database host that does not answer costs its timeout.
	s.dropServerDatabases(r.Context(), srv.Slug)
	w.WriteHeader(http.StatusNoContent)
}

// planBackupPurge works out what it would take to drop every snapshot a server
// owns, returning nil when there is nothing to purge. It only reads, so it is
// safe to call before the server is deleted — and it has to be, since it reads
// rows the delete removes.
func (s *Server) planBackupPurge(srv *models.Server) *backup.Params {
	cfg, err := s.Store.GetBackupConfig()
	if err != nil || strings.TrimSpace(cfg.Bucket) == "" {
		return nil // no target configured: there is nothing in a bucket to purge
	}
	// Skip servers that never completed a backup: their repository was never
	// initialised, so a Job would have nothing to do.
	backups, err := s.Store.ListBackupsForServer(srv.ID)
	if err != nil {
		log.Printf("purge backups for %s: list: %v", srv.Slug, err)
		return nil
	}
	snapshots := 0
	for i := range backups {
		if backups[i].Direction == models.DirBackup && backups[i].Phase == models.BackupSucceeded {
			snapshots++
		}
	}
	if snapshots == 0 {
		return nil
	}
	if s.Namespace == "" {
		log.Printf("purge backups for %s: control-plane namespace unknown; %d snapshot(s) left in the bucket", srv.Slug, snapshots)
		return nil
	}
	access, secret, pass, err := s.Store.BackupSecrets(cfg)
	if err != nil {
		log.Printf("purge backups for %s: decrypt credentials: %v", srv.Slug, err)
		return nil
	}
	return &backup.Params{
		Image: backup.Image(cfg), Namespace: s.Namespace, Slug: srv.Slug, Purge: true,
		Repository: backup.Repository(cfg, srv.Slug), Region: cfg.Region,
		AccessKey: access, SecretKey: secret, RepoPassword: pass,
	}
}

// runBackupPurge starts the Job planned above.
//
// It runs in the control plane's namespace, not the server's: the server's
// namespace is about to be torn down and would take the Job with it. That is
// only possible because a purge talks to nothing but the object store — no data
// volume, no node placement — so it has no affinity to the cluster the server
// lived on either.
//
// Nothing tracks the outcome, because by design there is nothing left to track
// it against: the backup rows are gone by now, and keeping them would show a
// deleted server's backups in the panel. A failure therefore leaves the
// snapshots behind — what happened unconditionally before any of this existed —
// so it is logged with the server it belongs to.
//
// It is started whether or not whoever deleted the server waits for the answer:
// nothing else would, and a Secret made for no Job would stay.
func (s *Server) runBackupPurge(ctx context.Context, slug string, p backup.Params) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	// The Secret goes in first: a Job whose pod starts before its credentials
	// exist burns its retry budget on CreateContainerConfigError.
	secrets := s.Clientset.CoreV1().Secrets(p.Namespace)
	sec := backup.BuildSecret(p)
	if _, err := secrets.Create(ctx, sec, metav1.CreateOptions{}); err != nil {
		if !apierrors.IsAlreadyExists(err) {
			log.Printf("purge backups for %s: creds secret: %v", slug, err)
			return
		}
		if _, err := secrets.Update(ctx, sec, metav1.UpdateOptions{}); err != nil {
			log.Printf("purge backups for %s: creds secret: %v", slug, err)
			return
		}
	}
	job, err := s.Clientset.BatchV1().Jobs(p.Namespace).Create(ctx, backup.BuildJob(p), metav1.CreateOptions{})
	if err != nil && !apierrors.IsAlreadyExists(err) {
		log.Printf("purge backups for %s: create job: %v; its snapshots stay in the bucket", slug, err)
		// Don't leave the credentials behind for a Job that will never read them.
		if delErr := secrets.Delete(ctx, sec.Name, metav1.DeleteOptions{}); delErr != nil && !apierrors.IsNotFound(delErr) {
			log.Printf("purge backups for %s: remove unused creds secret: %v", slug, delErr)
		}
		return
	}
	// Hand the Secret to the Job so it is collected with it. Everywhere else
	// these Secrets live in the server's own namespace and go when it is deleted;
	// this one sits in the control plane's, which nothing tears down, so without
	// an owner every deleted server would leave its object-store credentials
	// behind for good.
	if job != nil && job.UID != "" {
		sec.OwnerReferences = []metav1.OwnerReference{{
			APIVersion: "batch/v1", Kind: "Job", Name: job.Name, UID: job.UID,
		}}
		if _, err := secrets.Update(ctx, sec, metav1.UpdateOptions{}); err != nil {
			log.Printf("purge backups for %s: could not tie the creds secret to its job (it will need removing by hand): %v", slug, err)
		}
	}
}

// deleteNamespace removes a server's namespace (cascading its objects), treating
// an already-absent namespace as success.
func (s *Server) deleteNamespace(ctx context.Context, cs kubernetes.Interface, ns string) error {
	err := cs.CoreV1().Namespaces().Delete(ctx, ns, metav1.DeleteOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	return nil
}

type powerRequest struct {
	Action string `json:"action"` // start | stop | restart | kill
}

func (s *Server) handlePower(w http.ResponseWriter, r *http.Request) {
	srv, ok := s.requireServer(w, r, models.PermPower)
	if !ok {
		return
	}
	// A suspended server is frozen by an admin; ordinary power actions are blocked
	// until an admin lifts the suspension.
	if srv.Suspended() {
		writeCode(w, http.StatusConflict, "server_suspended", "server is suspended by an administrator")
		return
	}
	if transferInProgress(w, srv) {
		return
	}
	var req powerRequest
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	switch req.Action {
	case "start":
		// StartServer also wakes a hibernated server and rearms its idle timer.
		if err := s.Store.StartServer(srv.ID, time.Now()); err != nil {
			if errors.Is(err, store.ErrRestoreActive) {
				writeCode(w, http.StatusConflict, "restore_active", restoreActiveMessage)
				return
			}
			if errors.Is(err, store.ErrDatabaseImportActive) {
				writeCode(w, http.StatusConflict, "database_import_running", databaseImportActiveMessage)
				return
			}
			writePowerError(w, err)
			return
		}
	case "stop":
		if err := s.Store.StopServer(srv.ID); err != nil {
			writePowerError(w, err)
			return
		}
	case "restart":
		// The controller stops the game -- its stop command first, as a stop
		// does -- and starts it once its pod is gone. Deleting the pod gave it
		// SIGTERM alone, and the next pod could start on the volume while the
		// old one was still saving to it. A server that is not running has
		// nothing to restart.
		if _, err := s.Store.RequestRestart(srv.ID, time.Now()); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	case "kill":
		zero := int64(0)
		if err := s.deletePods(r, srv, &zero); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	default:
		writeCode(w, http.StatusBadRequest, "power_action_invalid", "action must be start|stop|restart|kill")
		return
	}
	s.auditNote(r, srv.ID, "server.power", note.Newf("power_requested", note.Params{"action": req.Action}, "%s", req.Action))
	writeJSON(w, http.StatusOK, map[string]string{"action": req.Action, "result": "accepted"})
}

// writePowerError answers a change the server's power state or a transfer did
// not allow: its row is read again when the change is written.
func writePowerError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeCode(w, http.StatusNotFound, "server_not_found", "server not found")
	case errors.Is(err, store.ErrServerSuspended):
		writeCode(w, http.StatusConflict, "server_suspended", "server is suspended by an administrator")
	case errors.Is(err, store.ErrServerNotSuspended):
		writeCode(w, http.StatusConflict, "server_not_suspended", "server is not suspended")
	case errors.Is(err, store.ErrTransferActive):
		writeCode(w, http.StatusConflict, "transfer_active", "a cluster transfer is in progress for this server")
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

type wakeRequest struct {
	Slug  string `json:"slug"`
	Token string `json:"token"`
	// Source is the address, or IPv6 /64, whose TCP connection wakes the server.
	// Left out for UDP, where it proves nothing, and by an activator from before
	// it was sent.
	Source string `json:"source"`
}

// callbackServer reads an activator's callback and returns the server it is
// for, or answers it: with 204 when the token is not that server's, or there is
// no such server any more, so that a pod on the cluster (an untrusted game
// container, say) cannot probe which servers exist.
//
// The token is checked before anything is counted or read. Calls with a good
// one count for their server; the others for their address, which activators
// may share with whoever sends them.
func (s *Server) callbackServer(w http.ResponseWriter, r *http.Request, what string) (srv *models.Server, source string) {
	var req wakeRequest
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return nil, ""
	}
	good := hmac.Equal([]byte(req.Token), []byte(crypto.WakeToken(s.WakeKey, req.Slug)))
	key := "server:" + req.Slug
	if !good {
		key = "address:" + s.clientIP(r)
	}
	if !s.InternalLimiter.Allow(key) {
		tooManyRequests(w, s.InternalLimiter.RetryAfter(key))
		return nil, ""
	}
	if !good {
		log.Printf("%s: invalid token for %.63q", what, req.Slug)
		w.WriteHeader(http.StatusNoContent)
		return nil, ""
	}
	srv, err := s.Store.GetServerBySlug(req.Slug)
	if err != nil {
		w.WriteHeader(http.StatusNoContent)
		return nil, ""
	}
	return srv, req.Source
}

// handleWake is the wake-on-connect callback from a server's activator: a valid
// per-server token wakes a hibernated, wake-on-connect server.
func (s *Server) handleWake(w http.ResponseWriter, r *http.Request) {
	srv, source := s.callbackServer(w, r, "wake")
	if srv == nil {
		return
	}
	if srv.Hibernation.WakesOnConnect() && srv.Hibernated {
		// Only what does wake the server counts. The activator takes this answer
		// for that address alone, and goes on for the others.
		if source != "" {
			key := strconv.FormatUint(uint64(srv.ID), 10) + " " + source
			if !s.WakeLimiter.AllowUpTo(key, srv.Hibernation.WakesPerAddress) {
				w.Header().Set("Retry-After", strconv.Itoa(max(1, s.WakeLimiter.RetryAfter(key))))
				writeCode(w, http.StatusTooManyRequests, "wake_limit_reached", "this address has woken the server as often as it may in an hour")
				return
			}
		}
		if err := s.Store.Wake(srv.ID, time.Now()); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.auditNote(r, srv.ID, "server.wake", note.New("woken_by_connection", "wake-on-connect"))
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleActive is the proxy's activity heartbeat: a valid token bumps the
// server's idle timer (LastActiveAt). This is how UDP activity is measured —
// /proc/net/tcp can't see it.
func (s *Server) handleActive(w http.ResponseWriter, r *http.Request) {
	srv, _ := s.callbackServer(w, r, "active")
	if srv == nil {
		return
	}
	_ = s.Store.UpdateLastActive(srv.ID, time.Now())
	w.WriteHeader(http.StatusNoContent)
}

// handleSuspend / handleUnsuspend are admin-only: a suspended server is scaled
// to zero by the reconciler and its owner cannot power it back on.
func (s *Server) handleSuspend(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminPerm(w, r, models.AdminPermServers) {
		return
	}
	srv, ok := s.lookupServer(w, r)
	if !ok {
		return
	}
	if transferInProgress(w, srv) {
		return
	}
	if err := s.Store.SuspendServer(srv.ID); err != nil {
		writePowerError(w, err)
		return
	}
	s.audit(r, srv.ID, "server.suspend", "")
	if err := s.Store.CallOffPendingOperations(srv.ID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"result": "suspended"})
}

func (s *Server) handleUnsuspend(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminPerm(w, r, models.AdminPermServers) {
		return
	}
	srv, ok := s.lookupServer(w, r)
	if !ok {
		return
	}
	if transferInProgress(w, srv) {
		return
	}
	if err := s.Store.UnsuspendServer(srv.ID); err != nil {
		writePowerError(w, err)
		return
	}
	s.audit(r, srv.ID, "server.unsuspend", "")
	writeJSON(w, http.StatusOK, map[string]string{"result": "unsuspended"})
}

func (s *Server) deletePods(r *http.Request, srv *models.Server, grace *int64) error {
	cs, _, err := s.clientsFor(srv)
	if err != nil {
		return err
	}
	return cs.CoreV1().Pods(srv.Namespace).DeleteCollection(
		r.Context(),
		metav1.DeleteOptions{GracePeriodSeconds: grace},
		metav1.ListOptions{LabelSelector: reconciler.ServerLabel + "=" + srv.Slug},
	)
}

// ---- console ----

func (s *Server) handleConsole(w http.ResponseWriter, r *http.Request) {
	srv, ok := s.requireServer(w, r, models.PermConsole)
	if !ok {
		return
	}
	// A console only makes sense for a running server; otherwise there is no
	// (and will be no) pod to attach to. The stream itself tolerates a pod that
	// is still starting or crash-looping.
	if srv.DesiredState != models.StateRunning {
		writeCode(w, http.StatusConflict, "server_not_running", "server is not running")
		return
	}
	cs, cfg, err := s.clientsFor(srv)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, kubeError("cluster_unavailable", "target cluster unavailable", err))
		return
	}
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return // Upgrade already wrote the response
	}
	defer conn.Close()
	account := userFrom(r.Context()).ID
	if !s.work.consoles.take(account, 1, maxConsoles) {
		refuseConsole(conn)
		return
	}
	defer s.work.consoles.give(account, 1)
	authorize := func() bool {
		u, err := s.resolveCurrentUser(r, false)
		if err != nil || s.twoFactorMissing(u) {
			return false
		}
		current, err := s.Store.GetServer(srv.ID)
		return err == nil && current.ClusterID == srv.ClusterID &&
			current.DesiredState == models.StateRunning && current.Transfer == nil &&
			s.can(u, current, models.PermConsole)
	}
	_ = console.Stream(r.Context(), conn, cs, cfg, srv.Namespace, srv.Slug, authorize)
}

// installLogTail bounds what the endpoint returns. An install script is chatty
// (apt, curl) and the useful part is always the end.
const installLogTail = 500

// handleInstallLog returns the output of a server's setup steps: the template's
// install script and the config render. It is the answer to "why is this server
// not coming up", which the panel could not give at all — a failing install left
// the pod in Init:Error while the status said "Starting".
//
// Gated on the console permission, not view: an install script runs with the
// server's environment, secret variables included, and a script that echoes one
// would put it here. That is the same exposure the live console carries, so it
// takes the same permission.
//
// The output is the pod's, and goes with it. The controller keeps that of the
// last install (models.InstallLog): it is the answer once there is no pod, and
// "last" beside the steps of a pod that found the server already installed.
func (s *Server) handleInstallLog(w http.ResponseWriter, r *http.Request) {
	srv, ok := s.requireServer(w, r, models.PermConsole)
	if !ok {
		return
	}
	cs, _, err := s.clientsFor(srv)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, kubeError("cluster_unavailable", "target cluster unavailable", err))
		return
	}
	kept, err := s.Store.GetInstallLog(srv.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		// The live log does not need it.
		log.Printf("server %s: kept install log: %v", srv.Slug, err)
	}
	podName, err := console.FindRunningPod(r.Context(), cs, srv.Namespace, srv.Slug)
	if err != nil {
		if kept != nil {
			writeJSON(w, http.StatusOK, map[string]any{"pod": "", "steps": []any{}, "last": kept})
			return
		}
		writeCode(w, http.StatusConflict, "server_no_pod", "no pod for this server yet — start it to run the install")
		return
	}
	pod, err := cs.CoreV1().Pods(srv.Namespace).Get(r.Context(), podName, metav1.GetOptions{})
	if err != nil {
		writeCode(w, http.StatusBadGateway, "pod_unreadable", kubeNotice("could not read the pod", err))
		return
	}
	type step struct {
		Step string `json:"step"`
		Log  string `json:"log,omitempty"`
		// State is what Kubernetes says about the container, and it is the whole
		// answer when there is no log: a step that never started wrote nothing,
		// and reporting only its empty output reads as "there was no install".
		State   string `json:"state,omitempty"`
		Message string `json:"message,omitempty"`
		Err     string `json:"error,omitempty"`
	}
	// Only the setup containers this pod actually has. A template with no
	// config.files has no render step, and asking for its log yields an error
	// about a container that was never meant to exist.
	present := map[string]bool{}
	for _, c := range pod.Spec.InitContainers {
		present[c.Name] = true
	}
	states := map[string]corev1.ContainerStatus{}
	for _, cs := range pod.Status.InitContainerStatuses {
		states[cs.Name] = cs
	}

	steps := make([]step, 0, len(console.SetupContainers))
	for _, name := range console.SetupContainers {
		if !present[name] {
			continue
		}
		st := step{Step: name}
		st.State, st.Message = describeContainerState(states[name])
		if out, err := console.ContainerLog(r.Context(), cs, srv.Namespace, podName, name, installLogTail); err != nil {
			st.Err = kubeNotice("could not read its log", err)
		} else {
			st.Log = out
		}
		steps = append(steps, st)
	}
	answer := map[string]any{"pod": podName, "steps": steps}
	if kept != nil && !ranHere(states[reconciler.InstallContainer], kept.RunID) {
		answer["last"] = kept
	}
	writeJSON(w, http.StatusOK, answer)
}

// ranHere says whether run is the attempt whose output a container's live log
// holds.
func ranHere(cs corev1.ContainerStatus, run string) bool {
	if cs.State.Running != nil {
		return false // the log is the new attempt's
	}
	if t := cs.State.Terminated; t != nil && t.ContainerID == run {
		return true
	}
	last := cs.LastTerminationState.Terminated
	return cs.ContainerID == run || cs.State.Waiting != nil && last != nil && last.ContainerID == run
}

// describeContainerState turns a container status into a short state and the
// reason Kubernetes recorded. An install that could not start — a missing
// interpreter, an image that will not pull — leaves its explanation only here.
func describeContainerState(cs corev1.ContainerStatus) (state, message string) {
	switch {
	case cs.State.Waiting != nil:
		return "waiting: " + cs.State.Waiting.Reason, strings.TrimSpace(cs.State.Waiting.Message)
	case cs.State.Running != nil:
		return "running", ""
	case cs.State.Terminated != nil:
		t := cs.State.Terminated
		if t.ExitCode == 0 {
			return "completed", ""
		}
		return fmt.Sprintf("failed: %s (exit code %d)", t.Reason, t.ExitCode), strings.TrimSpace(t.Message)
	}
	return "", ""
}

// ---- observability ----

func (s *Server) handleServerStats(w http.ResponseWriter, r *http.Request) {
	srv, ok := s.requireServer(w, r, models.PermView)
	if !ok {
		return
	}
	cs, cfg, err := s.clientsFor(srv)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, kubeError("cluster_unavailable", "target cluster unavailable", err))
		return
	}
	// A server with nothing to measure -- stopped, installing, just started, or
	// on a cluster without metrics-server -- is not an error: it answers
	// available: false and why, next to the limits it is set to. It used to be
	// a 409 or a 503, which the panel, polling every four seconds, turned into
	// a red line in the browser console each time.
	resp := map[string]any{
		"available":   false,
		"cpuLimit":    srv.Resources.CPU,
		"memoryLimit": srv.Resources.Memory,
	}
	pod, err := console.FindRunningPod(r.Context(), cs, srv.Namespace, srv.Slug)
	switch {
	case errors.Is(err, console.ErrNoPod):
		resp["reason"] = "the server is not running"
		writeJSON(w, http.StatusOK, resp)
		return
	case err != nil:
		writeErr(w, http.StatusServiceUnavailable, kubeError("pod_unreadable", "could not read the server's pods", err))
		return
	}
	u, err := stats.PodUsage(r.Context(), cs, srv.Namespace, pod)
	switch {
	case errors.Is(err, stats.ErrUnavailable):
		resp["reason"] = err.Error()
	case err != nil:
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	default:
		resp["available"] = true
		resp["cpuMillicores"] = u.CPUMillicores
		resp["memoryBytes"] = u.MemoryBytes
	}
	// Network + disk aren't in metrics-server, so read them from the pod in one
	// exec: cumulative net counters (the client derives a rate) and df of the
	// data volume. Best-effort — a distroless image without a shell just omits
	// these fields rather than failing the whole stats call.
	s.addIOStats(r.Context(), cs, cfg, srv, pod, resp)
	writeJSON(w, http.StatusOK, resp)
}

// ioSample is one reading of a server's network counters and of the size of its
// files, taken from its running pod.
type ioSample struct {
	ok       bool
	rx, tx   int64
	disk     int64
	diskRead bool
}

// ioReading is a reading under way: done is closed once sample is there.
type ioReading struct {
	done   chan struct{}
	sample ioSample
}

const (
	// ioStatsTimeout bounds a reading, and maxIOStats what it may answer: a line
	// for each network interface, and one for the files. Both commands run in
	// the game's container, which has the last word on what they print.
	ioStatsTimeout = 5 * time.Second
	maxIOStats     = 64 << 10
)

// readIO takes a reading of a server, or waits for the one under way: however
// many ask at once, one command runs in its container.
func (s *Server) readIO(ctx context.Context, cs kubernetes.Interface, cfg *rest.Config, srv *models.Server, pod string) ioSample {
	s.ioReadingsMu.Lock()
	rd := s.ioReadings[srv.ID]
	if rd == nil {
		rd = &ioReading{done: make(chan struct{})}
		if s.ioReadings == nil {
			s.ioReadings = map[uint]*ioReading{}
		}
		s.ioReadings[srv.ID] = rd
		// It outlives a request that leaves: others may be waiting for it.
		go func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ioStatsTimeout)
			defer cancel()
			defer func() {
				s.ioReadingsMu.Lock()
				delete(s.ioReadings, srv.ID)
				s.ioReadingsMu.Unlock()
				close(rd.done)
			}()
			rd.sample = s.sampleIO(ctx, cs, cfg, srv, pod)
		}()
	}
	s.ioReadingsMu.Unlock()
	select {
	case <-rd.done:
		return rd.sample
	case <-ctx.Done():
		return ioSample{}
	}
}

// sampleIO runs the reading's command. du is walked at most once per
// diskUsageTTL (cached), so the 4s stats poll stays cheap; net counters are
// still read every poll.
func (s *Server) sampleIO(ctx context.Context, cs kubernetes.Interface, cfg *rest.Config, srv *models.Server, pod string) ioSample {
	used, fresh := s.cachedDiskUsage(srv.ID)
	script := `cat /proc/net/dev 2>/dev/null`
	if !fresh {
		script += `; echo "@@DU@@"; du -sk "$1" 2>/dev/null`
	}
	out := &cappedText{max: maxIOStats}
	if err := s.podExec(ctx, cs, cfg, srv.Namespace, pod, []string{"sh", "-c", script, "_", s.dataRoot(srv)}, nil, out); err != nil {
		return ioSample{}
	}
	netPart, duPart, hasDU := strings.Cut(out.String(), "@@DU@@")
	got := ioSample{ok: true, disk: used, diskRead: fresh}
	got.rx, got.tx = stats.ParseNetDev([]byte(netPart))
	if !fresh && hasDU {
		if u := stats.ParseDuUsed([]byte(duPart)); u >= 0 {
			got.disk, got.diskRead = u, true
			s.setDiskUsage(srv.ID, u)
		}
	}
	return got
}

// cappedText is a buffer that refuses to hold more than max bytes, which ends
// the command writing to it. A command cut short by its context may still be
// writing when its caller reads.
type cappedText struct {
	mu  sync.Mutex
	b   strings.Builder
	max int
}

func (c *cappedText) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.b.Len()+len(p) > c.max {
		return 0, errors.New("the command says too much")
	}
	return c.b.Write(p)
}

func (c *cappedText) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.b.String()
}

// addIOStats augments resp with rxBytes/txBytes (cumulative) and data-volume
// disk usage, read from the running pod. Errors are swallowed by design.
//
// Disk is reported as actual usage of the data volume (du) against the PVC's
// declared size — NOT df: on local-path (hostPath-backed) PVCs df reports the
// whole host filesystem, not the per-server volume.
func (s *Server) addIOStats(ctx context.Context, cs kubernetes.Interface, cfg *rest.Config, srv *models.Server, pod string, resp map[string]any) {
	got := s.readIO(ctx, cs, cfg, srv, pod)
	if !got.ok {
		return
	}
	resp["rxBytes"], resp["txBytes"] = got.rx, got.tx
	if got.diskRead {
		resp["diskUsedBytes"] = got.disk
		// Total = the PVC's declared size (there is no per-volume quota to read on
		// local-path). Omitted when unparseable, so the UI just hides the bar.
		if q, err := quantity.Parse(srv.Storage.Size); err == nil && q.Value() > 0 {
			resp["diskTotalBytes"] = q.Value()
		}
	}
}

// diskUsageTTL bounds how often du walks a server's data volume for the stats
// endpoint (usage changes slowly; the poll runs every few seconds).
const diskUsageTTL = 30 * time.Second

// cachedDiskUsage returns a server's last du reading if still within the TTL.
func (s *Server) cachedDiskUsage(id uint) (int64, bool) {
	s.diskUsageMu.Lock()
	defer s.diskUsageMu.Unlock()
	if smp, ok := s.diskUsage[id]; ok && time.Since(smp.at) < diskUsageTTL {
		return smp.usedBytes, true
	}
	return 0, false
}

// setDiskUsage records a fresh du reading for a server.
func (s *Server) setDiskUsage(id uint, used int64) {
	s.diskUsageMu.Lock()
	defer s.diskUsageMu.Unlock()
	if s.diskUsage == nil {
		s.diskUsage = map[uint]diskSample{}
	}
	s.diskUsage[id] = diskSample{usedBytes: used, at: time.Now()}
}

// ---- helpers ----

func (s *Server) lookupServer(w http.ResponseWriter, r *http.Request) (*models.Server, bool) {
	id, ok := pathID(r, "id")
	if !ok {
		writeCode(w, http.StatusBadRequest, "invalid_id", "invalid server id")
		return nil, false
	}
	srv, err := s.Store.GetServer(id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeCode(w, http.StatusNotFound, "server_not_found", "server not found")
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return nil, false
	}
	return srv, true
}

// templateOffersImage reports whether an image is one the template declares.
func templateOffersImage(t *models.Template, ref string) bool {
	for _, img := range t.Images {
		if img.Ref == ref {
			return true
		}
	}
	return false
}

func defaultImage(t *models.Template) string {
	for _, img := range t.Images {
		if img.Default {
			return img.Ref
		}
	}
	if len(t.Images) > 0 {
		return t.Images[0].Ref
	}
	return ""
}
