package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/lolozini/quetzal/internal/apierr"
	"github.com/lolozini/quetzal/internal/dbprovision"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/note"
	"github.com/lolozini/quetzal/internal/reconciler"
	"github.com/lolozini/quetzal/internal/store"
)

// Kept as functions so tests can control remote completion without a live host.
var provisionDatabase = dbprovision.Provision
var deprovisionDatabase = dbprovision.Deprovision
var rotateDatabasePassword = dbprovision.RotatePassword

// ---- database hosts (admin registry) ----

func (s *Server) handleListDatabaseHosts(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminPerm(w, r, models.AdminPermDatabaseHosts) {
		return
	}
	hs, err := s.Store.ListDatabaseHosts()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Annotate each host with how many databases it holds (for the admin UI).
	type hostView struct {
		models.DatabaseHost
		Databases int64 `json:"databases"`
	}
	out := make([]hostView, 0, len(hs))
	for i := range hs {
		n, _ := s.Store.CountDatabasesOnHost(hs[i].ID)
		out = append(out, hostView{DatabaseHost: hs[i], Databases: n})
	}
	writeJSON(w, http.StatusOK, out)
}

type databaseHostRequest struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"` // external | managed
	Host        string `json:"host"`
	Port        int    `json:"port"`
	ConnectHost string `json:"connectHost"`
	ConnectPort int    `json:"connectPort"`
	// ApproveAddress, from a superadmin, trusts the host's addresses as they
	// stand (models.DatabaseHost.AddressTrusted).
	ApproveAddress bool    `json:"approveAddress"`
	AdminUser      string  `json:"adminUser"`
	AdminPassword  *string `json:"adminPassword"` // nil keeps existing on update
	MaxDatabases   int     `json:"maxDatabases"`
	// External-only: models.DBTLS* ("" keeps existing on update) and a PEM CA
	// bundle (nil keeps existing on update, "" clears it).
	TLSMode string  `json:"tlsMode"`
	TLSCA   *string `json:"tlsCA"`
	// Managed-only.
	ClusterID   uint   `json:"clusterId"`
	Namespace   string `json:"namespace"`
	Image       string `json:"image"`
	StorageSize string `json:"storageSize"`
}

func (s *Server) handleCreateDatabaseHost(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminPerm(w, r, models.AdminPermDatabaseHosts) {
		return
	}
	var req databaseHostRequest
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	name, err := cleanServerName(req.Name)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	kind := req.Kind
	if kind == "" {
		kind = models.DBHostExternal
	}
	if kind != models.DBHostExternal && kind != models.DBHostManaged {
		writeCode(w, http.StatusBadRequest, "database_host_kind_invalid", "kind must be 'external' or 'managed'")
		return
	}

	h := &models.DatabaseHost{
		Name: name, Kind: kind,
		ConnectHost: strings.TrimSpace(req.ConnectHost), ConnectPort: req.ConnectPort,
		MaxDatabases: req.MaxDatabases,
	}
	adminPassword := ""
	if req.AdminPassword != nil {
		adminPassword = *req.AdminPassword
	}

	if kind == models.DBHostExternal {
		h.Host = strings.TrimSpace(req.Host)
		h.Port = req.Port
		// Servers reach a private or in-cluster address only when a superadmin
		// set it: the database-hosts permission alone would open their egress
		// to any namespace or private address (models.DatabaseHost).
		h.AddressTrusted = userFrom(r.Context()).IsAdmin
		h.AdminUser = strings.TrimSpace(req.AdminUser)
		if h.Host == "" || h.Port == 0 || h.AdminUser == "" || adminPassword == "" {
			writeCode(w, http.StatusBadRequest, "database_host_fields_required", "host, port, adminUser and adminPassword are required for an external host")
			return
		}
		h.TLSMode = strings.TrimSpace(req.TLSMode)
		if req.TLSCA != nil {
			h.TLSCA = strings.TrimSpace(*req.TLSCA)
		}
		if err := dbprovision.CheckTLS(h.TLSMode, h.TLSCA); err != nil {
			writeErr(w, http.StatusBadRequest, apierr.Detail("database_host_tls_invalid", "", err))
			return
		}
	} else {
		// Managed: Quetzal owns the workload and root credentials; the admin only
		// chooses where/how big. The controller reconciles the MariaDB; the admin
		// password is a generated root password. Host/Namespace derive from the ID
		// (assigned on create), so they're filled in just below.
		h.ClusterID = req.ClusterID
		// The namespace is Quetzal's to choose, not the caller's. It creates this
		// namespace and deletes it when the host goes, so a name pointing at one
		// that already exists would place a workload in someone else's namespace
		// and then collect it — kube-system included. An explicit name is accepted
		// only when it is one Quetzal could have picked itself.
		if n := strings.TrimSpace(req.Namespace); n != "" {
			if !models.IsManagedDBNamespace(n) {
				writeCode(w, http.StatusBadRequest, "database_host_namespace_invalid", `namespace must be named "quetzal-db-<name>" — Quetzal owns and deletes the namespace of a managed host, so it will not take over one it did not create`)
				return
			}
			h.Namespace = n
		}
		h.Image = strings.TrimSpace(req.Image)
		if h.Image == "" {
			h.Image = reconciler.DefaultMariaDBImage
		}
		// That image holds the databases of every server given one here, and
		// runs beside those servers' files when they are backed up, restored
		// or imported into: like the backup runner image, a superadmin picks it.
		if h.Image != reconciler.DefaultMariaDBImage && !isSuperadmin(r) {
			writeCode(w, http.StatusForbidden, "database_host_image_superadmin_only", "only a superadmin can choose the image of a managed database host")
			return
		}
		h.StorageSize = strings.TrimSpace(req.StorageSize)
		if h.StorageSize == "" {
			h.StorageSize = "1Gi"
		}
		// Lands in the same resource.MustParse as a server's volume, in the same
		// reconcile loop; see validateStorageSize.
		if err := validateStorageSize(h.StorageSize); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		h.AdminUser = "root"
		h.Port = 3306
		adminPassword = dbprovision.GeneratePassword()
	}

	if err := s.Store.CreateDatabaseHost(h, adminPassword); err != nil {
		if errors.Is(err, store.ErrDatabaseHostNamespaceInUse) {
			writeErr(w, http.StatusConflict, err)
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	// Managed hosts: the namespace/Service DNS depend on the assigned ID.
	if kind == models.DBHostManaged {
		if h.Namespace == "" {
			h.Namespace = h.ManagedNamespace()
		}
		h.Host = reconciler.ManagedDBServiceHost(h)
		if err := s.Store.UpdateDatabaseHost(h, nil); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	detail := note.Text(h.Name)
	if h.Image != "" && h.Image != reconciler.DefaultMariaDBImage {
		detail = hostImage(h)
	}
	s.auditNote(r, 0, "dbhost.create", detail)
	writeJSON(w, http.StatusCreated, s.checkedHost(r, h))
}

// tlsStrength orders an external host's TLS modes from none to a verified
// certificate.
func tlsStrength(mode string) int {
	switch mode {
	case models.DBTLSDisabled:
		return 0
	case models.DBTLSSkipVerify:
		return 1
	default: // "" and models.DBTLSVerify
		return 2
	}
}

// checkedHost checks an external host at once and returns it as stored, status
// included. A managed one is not up yet when it is created: the controller
// checks it on each pass until it answers.
func (s *Server) checkedHost(r *http.Request, h *models.DatabaseHost) *models.DatabaseHost {
	if h.Kind != models.DBHostExternal || s.CheckDatabaseHost == nil {
		return h
	}
	s.CheckDatabaseHost(r.Context(), h)
	if got, err := s.Store.GetDatabaseHost(h.ID); err == nil {
		return got
	}
	return h
}

func (s *Server) handleUpdateDatabaseHost(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminPerm(w, r, models.AdminPermDatabaseHosts) {
		return
	}
	// The body first: the host is saved whole, and one read before a body that
	// is slow to come would put back what someone else changed meanwhile.
	var req databaseHostRequest
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	h, ok := s.lookupDatabaseHost(w, r)
	if !ok {
		return
	}
	if n := strings.TrimSpace(req.Name); n != "" && n != h.Name {
		n, err := cleanServerName(n)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		h.Name = n
	}
	detail := note.Text(h.Name) // for the audit log
	oldHost, oldPort := h.Host, h.Port
	oldConnectHost, oldConnectPort := h.ConnectHost, h.ConnectPort
	h.ConnectHost = strings.TrimSpace(req.ConnectHost)
	h.ConnectPort = req.ConnectPort
	h.MaxDatabases = req.MaxDatabases
	if h.Kind == models.DBHostExternal {
		if hh := strings.TrimSpace(req.Host); hh != "" {
			h.Host = hh
		}
		if req.Port != 0 {
			h.Port = req.Port
		}
	}
	changed := h.Host != oldHost || h.Port != oldPort || h.ConnectHost != oldConnectHost || h.ConnectPort != oldConnectPort
	// The servers' databases, their logins and the content of their dumps and
	// imports go to that address: once a host holds some, moving it is the
	// superadmin's.
	if changed && !isSuperadmin(r) {
		n, err := s.Store.CountDatabasesOnHost(h.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if n > 0 {
			writeCode(w, http.StatusForbidden, "database_host_address_superadmin_only", "only a superadmin can change the address of a host that holds databases")
			return
		}
	}
	if h.Kind == models.DBHostExternal {
		oldUser := h.AdminUser
		oldTLSMode, oldTLSCA := h.TLSMode, h.TLSCA
		if au := strings.TrimSpace(req.AdminUser); au != "" {
			h.AdminUser = au
		}
		// The stored admin password was entered for one server and one account.
		// Pointing the host elsewhere while keeping it would hand that secret,
		// unseen by whoever edits the host, to the new address on the next check.
		if (h.Host != oldHost || h.Port != oldPort || h.AdminUser != oldUser) && req.AdminPassword == nil {
			writeCode(w, http.StatusBadRequest, "database_host_password_required", "adminPassword is required when host, port or adminUser changes")
			return
		}
		if m := strings.TrimSpace(req.TLSMode); m != "" {
			h.TLSMode = m
		}
		if req.TLSCA != nil {
			h.TLSCA = strings.TrimSpace(*req.TLSCA)
		}
		if err := dbprovision.CheckTLS(h.TLSMode, h.TLSCA); err != nil {
			writeErr(w, http.StatusBadRequest, apierr.Detail("database_host_tls_invalid", "", err))
			return
		}
		// Checking the server's certificate less, or against another CA, lets
		// whoever can intercept the connection pose as the server. Like a new
		// address, that must come with the password, not reuse the stored one.
		if (tlsStrength(h.TLSMode) < tlsStrength(oldTLSMode) || h.TLSCA != oldTLSCA) && req.AdminPassword == nil {
			writeCode(w, http.StatusBadRequest, "database_host_tls_password_required", "adminPassword is required when tlsMode is weakened or tlsCA changes")
			return
		}
		// A superadmin who sets an address, or approves them as they stand,
		// trusts them; anyone else changing one takes the trust away. Saving
		// the host for something else -- its name, its database cap -- leaves
		// the trust as it is, so an address someone else set is not approved
		// unseen (models.DatabaseHost).
		// An approval names the addresses it approves, as they were shown:
		// if someone changed one meanwhile, it is not approved unseen.
		if req.ApproveAddress && userFrom(r.Context()).IsAdmin && (changed ||
			strings.TrimSpace(req.Host) != oldHost || req.Port != oldPort) {
			writeCode(w, http.StatusConflict, "database_host_address_changed", "the host's addresses are not the ones approved: reload them and approve again")
			return
		}
		switch superadmin := userFrom(r.Context()).IsAdmin; {
		case superadmin && (changed || req.ApproveAddress):
			h.AddressTrusted = true
		case changed:
			h.AddressTrusted = false
		}
	} else {
		if size := strings.TrimSpace(req.StorageSize); size != "" {
			if err := validateStorageSize(size); err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
			h.StorageSize = size
		}
		if img := strings.TrimSpace(req.Image); img != "" && img != h.Image {
			// See handleCreateDatabaseHost.
			if !isSuperadmin(r) {
				writeCode(w, http.StatusForbidden, "database_host_image_superadmin_only", "only a superadmin can choose the image of a managed database host")
				return
			}
			h.Image = img
			detail = hostImage(h)
		}
	}
	// Only external hosts accept an admin-password change (managed roots are
	// Quetzal-owned). A nil password keeps the stored one.
	var pw *string
	if h.Kind == models.DBHostExternal {
		pw = req.AdminPassword
	}
	if err := s.Store.UpdateDatabaseHost(h, pw); err != nil {
		if errors.Is(err, store.ErrDatabaseHostNamespaceInUse) {
			writeErr(w, http.StatusConflict, err)
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	s.auditNote(r, 0, "dbhost.update", detail)
	writeJSON(w, http.StatusOK, s.checkedHost(r, h))
}

func (s *Server) handleDeleteDatabaseHost(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminPerm(w, r, models.AdminPermDatabaseHosts) {
		return
	}
	h, ok := s.lookupDatabaseHost(w, r)
	if !ok {
		return
	}
	n, err := s.Store.CountDatabasesOnHost(h.ID)
	if err == nil && n == 0 {
		if err = s.Store.DeleteDatabaseHost(h.ID); errors.Is(err, store.ErrDatabaseHostInUse) {
			n, err = s.Store.CountDatabasesOnHost(h.ID) // added meanwhile
		}
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if n > 0 {
		writeErr(w, http.StatusConflict, apierr.Newf("database_host_in_use", apierr.Params{"databases": n}, "host still has %d database(s); delete them first", n))
		return
	}
	// The controller GCs the managed workload once the row is gone.
	s.audit(r, 0, "dbhost.delete", h.Name)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleTestDatabaseHost(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminPerm(w, r, models.AdminPermDatabaseHosts) {
		return
	}
	h, ok := s.lookupDatabaseHost(w, r)
	if !ok {
		return
	}
	conn, err := s.adminConn(h)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	pingErr := dbprovision.Ping(ctx, conn)
	msg := ""
	if pingErr != nil {
		msg = pingErr.Error()
	}
	_ = s.Store.SetDatabaseHostStatus(h.ID, pingErr == nil, msg)
	updated, _ := s.Store.GetDatabaseHost(h.ID)
	writeJSON(w, http.StatusOK, updated)
}

// ---- per-server databases ----

func (s *Server) handleListServerDatabases(w http.ResponseWriter, r *http.Request) {
	srv, ok := s.requireServer(w, r, models.PermDatabases)
	if !ok {
		return
	}
	ds, err := s.Store.ListServerDatabases(srv.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	imports, err := s.Store.LatestDatabaseImports(srv.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]map[string]any, 0, len(ds))
	for i := range ds {
		v := s.databaseView(&ds[i], false)
		if b, ok := imports[ds[i].ID]; ok {
			v["lastImport"] = importView(b)
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, out)
}

// handleListServerDatabaseHosts returns the hosts a server may create databases
// on (minimal view, no admin secrets), for users with the databases permission
// who aren't admins and so can't read the full host registry.
func (s *Server) handleListServerDatabaseHosts(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireServer(w, r, models.PermDatabases); !ok {
		return
	}
	hs, err := s.Store.ListDatabaseHosts()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]map[string]any, 0, len(hs))
	for i := range hs {
		n, _ := s.Store.DatabaseSlotsUsed(hs[i].ID)
		out = append(out, map[string]any{
			"id":   hs[i].ID,
			"name": hs[i].Name,
			"kind": hs[i].Kind,
			"full": hs[i].MaxDatabases > 0 && n >= int64(hs[i].MaxDatabases),
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateServerDatabase(w http.ResponseWriter, r *http.Request) {
	srv, ok := s.requireServer(w, r, models.PermDatabases)
	if !ok {
		return
	}
	var req struct {
		HostID uint `json:"hostId"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	host, err := s.Store.GetDatabaseHost(req.HostID)
	if err != nil {
		writeRequestError(w, unlessFailed(err, apierr.New("database_host_unknown", "unknown database host")))
		return
	}
	conn, err := s.adminConn(host)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Remote is MySQL's "may connect from" and stays "%" deliberately. Narrowing
	// it would have to separate one tenant from another by source address, and
	// there is nothing to separate them by: every pod draws from one cluster-wide
	// CIDR and its address changes on each restart. A range covering the pod
	// network would admit exactly the same set while being one more thing to get
	// wrong. What keeps tenants apart is the grant — each user is granted only
	// its own database (see internal/dbprovision) — and, for a managed host, the
	// ingress NetworkPolicy that admits only the namespaces holding a database
	// there (see reconciler.BuildManagedDBNetworkPolicy).
	d := &models.ServerDatabase{
		ServerID:     srv.ID,
		HostID:       host.ID,
		DatabaseName: dbprovision.GenerateName("s", srv.ID),
		Username:     dbprovision.GenerateName("u", srv.ID),
		Remote:       "%",
	}
	password := dbprovision.GeneratePassword()
	// Commit the reservation first, so every replica counts it while the
	// remote operation is in flight (and after an uncertain remote failure).
	if err := s.Store.CreateServerDatabase(d, password); err != nil {
		if errors.Is(err, store.ErrTooManyDatabases) {
			writeErr(w, http.StatusConflict, apierr.Newf("database_limit_reached", apierr.Params{"max": models.MaxDatabasesPerServer},
				"a server can have at most %d databases; delete one first", models.MaxDatabasesPerServer))
		} else if errors.Is(err, store.ErrDatabaseHostFull) {
			writeErr(w, http.StatusConflict, err)
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := provisionDatabase(ctx, conn, d.DatabaseName, d.Username, d.Remote, password); err != nil {
		// A failed response does not prove that CREATE failed. Only release the
		// reservation after confirmed cleanup, using a fresh bounded context
		// even when the requesting client has disconnected.
		cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(r.Context()), 20*time.Second)
		defer cleanupCancel()
		cleanupErr := deprovisionDatabase(cleanupCtx, conn, d.DatabaseName, d.Username, d.Remote)
		if cleanupErr != nil {
			writeErr(w, http.StatusBadGateway, databaseHostError(r, apierr.New("database_provision_failed", "could not provision database"),
				fmt.Errorf("%w; cleanup failed: %v; database reservation %d retained", err, cleanupErr, d.ID)))
			return
		}
		if cleanupErr := s.Store.DeleteServerDatabase(d.ID); cleanupErr != nil {
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("could not release database reservation %d: %v", d.ID, cleanupErr))
			return
		}
		writeErr(w, http.StatusBadGateway, databaseHostError(r, apierr.New("database_provision_failed", "could not provision database"), err))
		return
	}
	s.audit(r, srv.ID, "database.create", d.DatabaseName)
	resp := s.databaseView(d, true)
	resp["password"] = password
	writeJSON(w, http.StatusCreated, resp)
}

func (s *Server) handleGetServerDatabase(w http.ResponseWriter, r *http.Request) {
	srv, ok := s.requireServer(w, r, models.PermDatabases)
	if !ok {
		return
	}
	d, ok := s.lookupServerDatabase(w, r, srv.ID)
	if !ok {
		return
	}
	pw, err := s.Store.ServerDatabasePassword(d)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not read credentials")
		return
	}
	resp := s.databaseView(d, true)
	resp["password"] = pw
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleRotateServerDatabase(w http.ResponseWriter, r *http.Request) {
	srv, ok := s.requireServer(w, r, models.PermDatabases)
	if !ok {
		return
	}
	d, ok := s.lookupServerDatabase(w, r, srv.ID)
	if !ok {
		return
	}
	host, err := s.Store.GetDatabaseHost(d.HostID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "host unavailable")
		return
	}
	conn, err := s.adminConn(host)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	password := dbprovision.GeneratePassword()
	connectionsKept := false
	err = s.Store.RotateServerDatabasePassword(d.ID, password, func(current *models.ServerDatabase, next string) error {
		ctx := r.Context()
		if next != password {
			ctx = context.WithoutCancel(ctx) // compensation must survive disconnects
		}
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		err := rotateDatabasePassword(ctx, conn, current.Username, current.Remote, next)
		if errors.Is(err, dbprovision.ErrSessionsOpen) {
			log.Printf("database %s: %v", current.DatabaseName, err)
			connectionsKept = true
			return nil
		}
		return err
	})
	if err != nil {
		if errors.Is(err, store.ErrDatabaseRotationActive) {
			writeErr(w, http.StatusConflict, err)
		} else if errors.Is(err, store.ErrDatabaseRotationRemote) {
			writeErr(w, http.StatusBadGateway, databaseHostError(r, apierr.New("database_rotation_failed", "could not rotate database password"), err))
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	s.audit(r, srv.ID, "database.rotate", d.DatabaseName)
	resp := s.databaseView(d, true)
	resp["password"] = password
	if connectionsKept {
		resp["connectionsKept"] = true
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleDeleteServerDatabase(w http.ResponseWriter, r *http.Request) {
	srv, ok := s.requireServer(w, r, models.PermDatabases)
	if !ok {
		return
	}
	d, ok := s.lookupServerDatabase(w, r, srv.ID)
	if !ok {
		return
	}
	if active, err := s.Store.DatabaseImportActive(d.ID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	} else if active {
		writeCode(w, http.StatusConflict, "database_import_active", "an import into this database is waiting or running; cancel it, or wait for it to finish")
		return
	}
	left, err := s.Store.QueueDatabaseDrop(d.ID)
	if errors.Is(err, store.ErrNotFound) {
		writeCode(w, http.StatusNotFound, "database_not_found", "database not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Dropped at once if the host answers, whether or not the client waits;
	// the controller keeps trying otherwise.
	s.databaseCleaner().Drop(context.WithoutCancel(r.Context()), []models.DatabaseCleanup{*left})
	s.audit(r, srv.ID, "database.delete", d.DatabaseName)
	w.WriteHeader(http.StatusNoContent)
}

// dropServerDatabases drops the databases a deleted server left on their hosts.
// Best-effort: the controller keeps trying what fails here, or what a client
// that went away cut short.
func (s *Server) dropServerDatabases(ctx context.Context, slug string) {
	left, err := s.Store.DatabaseCleanupsOf(slug)
	if err != nil {
		log.Printf("delete server %s: its databases are left to the controller: %v", slug, err)
		return
	}
	s.databaseCleaner().Drop(ctx, left)
}

func (s *Server) databaseCleaner() *dbprovision.Cleaner {
	c := dbprovision.NewCleaner(s.Store)
	c.Deprovision = deprovisionDatabase
	return c
}

// ---- helpers ----

// databaseHostError is said, with what a database host answered when it failed
// after it for the administrators of database hosts alone: that names its
// administration address and account. The log has it.
func databaseHostError(r *http.Request, said *apierr.Error, err error) error {
	detail := strings.TrimPrefix(err.Error(), said.Message+": ")
	log.Printf("%s: %s", said.Message, detail)
	if userFrom(r.Context()).HasAdminPerm(models.AdminPermDatabaseHosts) {
		return &apierr.Error{Code: said.Code, Message: said.Message + ": " + detail, Params: apierr.Params{"detail": detail}}
	}
	return said
}

// adminConn builds an admin connection to a host, decrypting its password.
func (s *Server) adminConn(h *models.DatabaseHost) (dbprovision.Conn, error) {
	pw, err := s.Store.DatabaseHostAdminPassword(h)
	if err != nil {
		return dbprovision.Conn{}, err
	}
	return dbprovision.HostConn(h, pw), nil
}

// databaseView renders a database for the API. Connection details point at the
// host's client address; the password is added by the caller when allowed.
func (s *Server) databaseView(d *models.ServerDatabase, withConn bool) map[string]any {
	v := map[string]any{
		"id":           d.ID,
		"serverId":     d.ServerID,
		"hostId":       d.HostID,
		"databaseName": d.DatabaseName,
		"username":     d.Username,
		"remote":       d.Remote,
		"createdAt":    d.CreatedAt,
	}
	if host, err := s.Store.GetDatabaseHost(d.HostID); err == nil {
		v["host"] = host.ClientHost()
		v["port"] = host.ClientPort()
		v["hostName"] = host.Name
	}
	_ = withConn
	return v
}

func (s *Server) lookupDatabaseHost(w http.ResponseWriter, r *http.Request) (*models.DatabaseHost, bool) {
	id, ok := pathID(r, "hid")
	if !ok {
		writeCode(w, http.StatusBadRequest, "invalid_id", "invalid host id")
		return nil, false
	}
	h, err := s.Store.GetDatabaseHost(id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeCode(w, http.StatusNotFound, "database_host_not_found", "host not found")
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return nil, false
	}
	return h, true
}

// lookupServerDatabase loads a database by path id and confirms it belongs to
// the given server (so one server can't touch another's databases).
func (s *Server) lookupServerDatabase(w http.ResponseWriter, r *http.Request, serverID uint) (*models.ServerDatabase, bool) {
	id, ok := pathID(r, "dbid")
	if !ok {
		writeCode(w, http.StatusBadRequest, "invalid_id", "invalid database id")
		return nil, false
	}
	d, err := s.Store.GetServerDatabase(id)
	if err != nil || d.ServerID != serverID {
		writeMissing(w, err, "database_not_found", "database not found")
		return nil, false
	}
	return d, true
}

// hostImage is what the activity says of a managed host with an image of its own.
func hostImage(h *models.DatabaseHost) note.Note {
	return note.Newf("database_host_image", note.Params{"host": h.Name, "image": h.Image}, "%s (image %s)", h.Name, h.Image)
}
