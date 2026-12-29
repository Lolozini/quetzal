import { useId, FormEvent, ReactNode, useEffect, useState } from "react";
import { AdminPermInfo, AdminRole, api, AuditEntry, EmailSettingsInput, hasAdminPerm, NetworkSettings, SecuritySettings, User, errorMessage } from "../api";
import { useT, formatWhen } from "../i18n";
import { noteText } from "../notes";
import { tlsHint } from "../smtp";
import { Collapsible } from "./Collapsible";
import { Clusters } from "./Clusters";
import { DatabaseHosts } from "./DatabaseHosts";
import { Notifications } from "./Notifications";
import { Templates } from "./Templates";

// The administration is in tabs, each with its own address (#/admin/<section>),
// as a server's page is: its eleven cards made one page over 5,000 pixels high,
// with nothing to find one by. #/admin/templates is where the create form
// sends an admin while there is no template to create a server from.
export function Admin({ user, section }: { user: User; section?: string }) {
  const { t } = useT();
  const can = (p: string) => hasAdminPerm(user, p);
  const sections: { key: string; label: string; show: boolean; body: () => ReactNode }[] = [
    { key: "users", label: t("Users"), show: can("users"), body: () => <Users me={user} /> },
    { key: "roles", label: t("Admin roles"), show: user.isAdmin, body: () => <Roles /> },
    { key: "templates", label: t("Eggs / templates"), show: can("templates"), body: () => <Templates open /> },
    {
      key: "security", label: t("Security"), show: can("settings"),
      body: () => <SecuritySection isSuperadmin={user.isAdmin} hasTwoFactor={!!user.twoFactorEnabled} />,
    },
    { key: "network", label: t("Network"), show: can("settings"), body: () => <NetworkSettingsCard /> },
    { key: "email", label: t("Email"), show: can("settings"), body: () => <EmailSettingsCard isSuperadmin={user.isAdmin} /> },
    { key: "databases", label: t("Database hosts"), show: can("database-hosts"), body: () => <DatabaseHosts isSuperadmin={user.isAdmin} /> },
    { key: "clusters", label: t("Clusters"), show: can("clusters"), body: () => <Clusters isSuperadmin={user.isAdmin} /> },
    { key: "notifications", label: t("Notifications"), show: can("notifications"), body: () => <Notifications serverId={0} /> },
    { key: "activity", label: t("Activity log"), show: can("audit"), body: () => <GlobalAudit /> },
  ].filter((x) => x.show);
  if (sections.length === 0) return null;
  // An address for a section this admin does not have lands on the first one.
  const current = sections.find((x) => x.key === section) ?? sections[0];
  return (
    <>
      <nav className="tabs" aria-label={t("Administration")}>
        {sections.map((x) => (
          <a key={x.key} href={`#/admin/${x.key}`} aria-current={x.key === current.key ? "page" : undefined}>
            {x.label}
          </a>
        ))}
      </nav>
      {current.body()}
    </>
  );
}

// A quota as the API holds it: -1 is unlimited, 0 none, anything else a bound.
// The forms show unlimited as an empty field.
const UNLIMITED = -1;
const quotaField = (v: number | undefined) => (v === undefined || v === UNLIMITED ? "" : String(v));
const quotaValue = (s: string) => (s.trim() === "" ? UNLIMITED : Number(s));
const quotaText = (v: number | undefined) => (v === undefined || v === UNLIMITED ? "∞" : String(v));
// The storage quota is kept in MiB and typed in GiB.
const storageField = (v: number | undefined) => (v === undefined || v === UNLIMITED ? "" : String(Math.ceil(v / 1024)));
const storageValue = (s: string) => (s.trim() === "" ? UNLIMITED : Math.round(Number(s) * 1024));
const storageText = (v: number | undefined) => (v === undefined || v === UNLIMITED ? "∞" : `${Math.ceil(v / 1024)} GiB`);
// The CPU quota is kept in thousandths of a core and typed in cores.
const cpuField = (v: number | undefined) => (v === undefined || v === UNLIMITED ? "" : String(v / 1000));
const cpuValue = (s: string) => (s.trim() === "" ? UNLIMITED : Math.round(Number(s) * 1000));
const cpuText = (v: number | undefined) => (v === undefined || v === UNLIMITED ? "∞" : String(v / 1000));

// Users is shown to admins holding the "users" permission. Admin-status and
// admin-role controls are superadmin-only (me.isAdmin) — a scoped users-admin
// manages regular accounts but can't escalate privileges.
function Users({ me }: { me: User }) {
  const fieldId = useId();
  const { t } = useT();
  const [users, setUsers] = useState<User[]>([]);
  const [roles, setRoles] = useState<AdminRole[]>([]);
  const [error, setError] = useState("");
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [email, setEmail] = useState("");
  const [isAdmin, setIsAdmin] = useState(false);
  // A new account may create no server until it is given some.
  const [maxServers, setMaxServers] = useState("0");
  const [maxMemoryMB, setMaxMemoryMB] = useState("");
  const [maxCpu, setMaxCpu] = useState("");
  const [maxStorageGB, setMaxStorageGB] = useState("");
  const [busy, setBusy] = useState(false);
  // The account whose quotas are being edited, and the values in its form.
  const [quotaOf, setQuotaOf] = useState<number | null>(null);
  const [editServers, setEditServers] = useState("");
  const [editMemory, setEditMemory] = useState("");
  const [editCpu, setEditCpu] = useState("");
  const [editStorage, setEditStorage] = useState("");

  async function load() {
    try {
      setUsers(await api.users());
      if (me.isAdmin) setRoles(await api.adminRoles());
    } catch (e) {
      setError(errorMessage(e, t));
    }
  }
  useEffect(() => {
    load();
  }, []);

  // Describe a user's administrative standing for the Role column.
  function roleLabel(u: User): string {
    if (u.isAdmin) return t("superadmin");
    if (u.adminRoleId != null) {
      // roles are only loaded for superadmins; fall back to a generic label.
      const r = roles.find((x) => x.id === u.adminRoleId);
      return r ? t("admin: {role}", { role: r.name }) : t("scoped admin");
    }
    return t("user");
  }

  // The API keeps the accounts with admin standing to superadmins.
  const mayManage = (u: User) => me.isAdmin || (!u.isAdmin && u.adminRoleId == null);

  async function setAdminRole(u: User, roleId: number | null) {
    const role = roles.find((x) => x.id === roleId);
    const question = role
      ? t('Give "{name}" the admin role "{role}"?', { name: u.username, role: role.name })
      : t('Take the admin role of "{name}" away?', { name: u.username });
    if (!window.confirm(question)) return;
    setError("");
    try {
      await api.setUserAdminRole(u.id, roleId);
      await load();
    } catch (e) {
      setError(errorMessage(e, t));
    }
  }

  async function add(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      await api.createUser({
        username, password, email: email.trim(), isAdmin,
        maxServers: quotaValue(maxServers), maxMemoryMB: quotaValue(maxMemoryMB),
        maxCpuMilli: cpuValue(maxCpu), maxStorageMB: storageValue(maxStorageGB),
      });
      setUsername("");
      setPassword("");
      setEmail("");
      setIsAdmin(false);
      setMaxServers("0");
      setMaxMemoryMB("");
      setMaxCpu("");
      setMaxStorageGB("");
      await load();
    } catch (err) {
      setError(errorMessage(err, t));
    } finally {
      setBusy(false);
    }
  }

  async function toggleAdmin(u: User) {
    const question = !u.isAdmin
      ? t('Make "{name}" a superadmin? They will control the whole panel: every server, every account, yours included.', { name: u.username })
      : u.id === me.id
        ? t("Give up your own superadmin rights? Only another superadmin can give them back.")
        : t('Take the superadmin rights of "{name}" away?', { name: u.username });
    if (!window.confirm(question)) return;
    setError("");
    try {
      await api.updateUser(u.id, { isAdmin: !u.isAdmin });
      await load();
    } catch (e) {
      setError(errorMessage(e, t));
    }
  }

  function editQuotas(u: User) {
    setQuotaOf(u.id);
    setEditServers(quotaField(u.maxServers));
    setEditMemory(quotaField(u.maxMemoryMB));
    setEditCpu(cpuField(u.maxCpuMilli));
    setEditStorage(storageField(u.maxStorageMB));
  }

  async function saveQuotas(e: FormEvent) {
    e.preventDefault();
    if (quotaOf === null) return;
    setError("");
    try {
      await api.updateUser(quotaOf, {
        maxServers: quotaValue(editServers), maxMemoryMB: quotaValue(editMemory),
        maxCpuMilli: cpuValue(editCpu), maxStorageMB: storageValue(editStorage),
      });
      setQuotaOf(null);
      await load();
    } catch (err) {
      setError(errorMessage(err, t));
    }
  }

  async function remove(u: User) {
    // Their servers outlive them: they go to whoever deletes the account.
    const question = u.servers
      ? t('Delete user "{name}"? Their {count} server(s) are not deleted: they will be yours, {me}.', {
          name: u.username,
          count: u.servers,
          me: me.username,
        })
      : t('Delete user "{name}"?', { name: u.username });
    if (!window.confirm(question)) return;
    try {
      await api.deleteUser(u.id);
      await load();
    } catch (e) {
      setError(errorMessage(e, t));
    }
  }

  async function reset2FA(u: User) {
    if (!window.confirm(t('Reset two-factor authentication for "{name}"? They will sign in with just their password until they re-enable it.', { name: u.username }))) return;
    try {
      await api.adminDisable2FA(u.id);
      await load();
    } catch (e) {
      setError(errorMessage(e, t));
    }
  }

  return (
    <div className="card">
      <h2>{t("Users")}</h2>
      <div className="table-scroll">
        <table>
          <thead>
            <tr><th>{t("User")}</th><th>{t("Role")}</th><th>{t("2FA")}</th><th>{t("Quota (servers / mem MB / CPU cores / storage)")}</th><th><span className="sr-only">{t("Actions")}</span></th></tr>
          </thead>
          <tbody>
            {users.map((u) => (
              <tr key={u.id}>
                <td>{u.username}</td>
                <td>
                  {roleLabel(u)}
                  {/* Superadmins assign scoped admin roles to non-superadmin users. */}
                  {me.isAdmin && !u.isAdmin && (
                    <>
                      {" "}
                      <select aria-label={t("Admin role for {name}", { name: u.username })}
                        value={u.adminRoleId ?? ""}
                        onChange={(e) => setAdminRole(u, e.target.value ? Number(e.target.value) : null)}
                        style={{ width: "auto" }}
                      >
                        <option value="">{t("user (no admin)")}</option>
                        {roles.map((r) => (
                          <option key={r.id} value={r.id}>{r.name}</option>
                        ))}
                      </select>
                    </>
                  )}
                </td>
                <td>{u.twoFactorEnabled ? t("on") : <span className="muted">{t("off")}</span>}</td>
                <td>
                  {quotaOf === u.id ? (
                    <form onSubmit={saveQuotas} className="row" style={{ gap: 6, flexWrap: "wrap" }}>
                      <input
                        type="number" min={0} value={editServers} placeholder="∞" style={{ width: 70 }}
                        aria-label={t("Max servers")} onChange={(e) => setEditServers(e.target.value)}
                      />
                      <input
                        type="number" min={0} value={editMemory} placeholder="∞" style={{ width: 90 }}
                        aria-label={t("Max memory MB")} onChange={(e) => setEditMemory(e.target.value)}
                      />
                      <input
                        type="number" min={0} step="any" value={editCpu} placeholder="∞" style={{ width: 70 }}
                        aria-label={t("Max CPU cores")} onChange={(e) => setEditCpu(e.target.value)}
                      />
                      <input
                        type="number" min={0} value={editStorage} placeholder="∞" style={{ width: 80 }}
                        aria-label={t("Max storage GiB")} onChange={(e) => setEditStorage(e.target.value)}
                      />
                      <button className="primary">{t("Save")}</button>
                      <button type="button" onClick={() => setQuotaOf(null)}>{t("Cancel")}</button>
                    </form>
                  ) : u.isAdmin ? (
                    <span className="muted">—</span>
                  ) : (
                    quotaText(u.maxServers) + " / " + quotaText(u.maxMemoryMB) + " / " + cpuText(u.maxCpuMilli) + " / " + storageText(u.maxStorageMB)
                  )}
                </td>
                <td style={{ whiteSpace: "nowrap" }}>
                  {/* Admins are exempt from quotas; a scoped users-admin can't edit an admin's account. */}
                  {!u.isAdmin && mayManage(u) && quotaOf !== u.id && (
                    <><button onClick={() => editQuotas(u)}>{t("Quotas")}</button>{" "}</>
                  )}
                  {me.isAdmin && (
                    <><button onClick={() => toggleAdmin(u)}>{u.isAdmin ? t("Demote") : t("Make admin")}</button>{" "}</>
                  )}
                  {/* One's own second factor is switched off from one's account page, with a code. */}
                  {u.twoFactorEnabled && u.id !== me.id && mayManage(u) && <><button onClick={() => reset2FA(u)}>{t("Reset 2FA")}</button>{" "}</>}
                  {u.id !== me.id && mayManage(u) && <button className="danger" onClick={() => remove(u)}>{t("Delete")}</button>}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      <form onSubmit={add} style={{ marginTop: 12 }}>
        <h3>{t("New user")}</h3>
        <div className="grid2">
          <div><label htmlFor={`${fieldId}-username`}>{t("Username")}</label><input id={`${fieldId}-username`} value={username} onChange={(e) => setUsername(e.target.value)} required /></div>
          <div>
            <label htmlFor={`${fieldId}-password`}>{t("Password")}</label>
            <input id={`${fieldId}-password`} type="password" autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)} required minLength={8} aria-describedby={`${fieldId}-password-help`} />
            <p id={`${fieldId}-password-help`} className="muted">{t("Password must be at least 8 characters.")}</p>
          </div>
        </div>
        <div><label htmlFor={`${fieldId}-email`}>{t("Email (optional, for password reset)")}</label><input id={`${fieldId}-email`} type="email" value={email} onChange={(e) => setEmail(e.target.value)} placeholder="user@example.com" /></div>
        <div className="grid2">
          <div><label htmlFor={`${fieldId}-max-servers`}>{t("Max servers")}</label><input aria-describedby={`${fieldId}-quota-help`} id={`${fieldId}-max-servers`} type="number" min={0} value={maxServers} placeholder="∞" onChange={(e) => setMaxServers(e.target.value)} /></div>
          <div><label htmlFor={`${fieldId}-max-memory`}>{t("Max memory MB")}</label><input aria-describedby={`${fieldId}-quota-help`} id={`${fieldId}-max-memory`} type="number" min={0} value={maxMemoryMB} placeholder="∞" onChange={(e) => setMaxMemoryMB(e.target.value)} /></div>
          <div><label htmlFor={`${fieldId}-max-cpu`}>{t("Max CPU cores")}</label><input aria-describedby={`${fieldId}-quota-help`} id={`${fieldId}-max-cpu`} type="number" min={0} step="any" value={maxCpu} placeholder="∞" onChange={(e) => setMaxCpu(e.target.value)} /></div>
          <div><label htmlFor={`${fieldId}-max-storage`}>{t("Max storage GiB")}</label><input aria-describedby={`${fieldId}-quota-help`} id={`${fieldId}-max-storage`} type="number" min={0} value={maxStorageGB} placeholder="∞" onChange={(e) => setMaxStorageGB(e.target.value)} /></div>
        </div>
        <p id={`${fieldId}-quota-help`} className="muted" style={{ fontSize: 13, marginTop: 4 }}>
          {t("0 servers: the account creates none until you change it. Empty: no limit. Servers created by users always need a memory limit, and a CPU limit once the account has a CPU quota.")}
        </p>
        {me.isAdmin && (
          <label className="row"><input type="checkbox" style={{ width: "auto" }} checked={isAdmin} onChange={(e) => setIsAdmin(e.target.checked)} />&nbsp;{t("Administrator (superadmin)")}</label>
        )}
        {error && <div className="error" role="alert">{error}</div>}
        <button className="primary" style={{ marginTop: 12 }} disabled={busy || !username || !password}>
          {busy ? t("Creating…") : t("Create user")}
        </button>
      </form>
    </div>
  );
}

// Roles manages named bundles of admin permissions (superadmin only). Assigning
// a role to a user happens in the Users card.
function Roles() {
  const fieldId = useId();
  const { t } = useT();
  const [roles, setRoles] = useState<AdminRole[]>([]);
  const [catalog, setCatalog] = useState<AdminPermInfo[]>([]);
  const [error, setError] = useState("");
  const [editing, setEditing] = useState<number | null>(null); // role id, or null for the create form
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [perms, setPerms] = useState<Set<string>>(new Set());
  const [busy, setBusy] = useState(false);

  async function load() {
    try {
      setRoles(await api.adminRoles());
      setCatalog(await api.adminPermissions());
    } catch (e) {
      setError(errorMessage(e, t));
    }
  }
  useEffect(() => {
    load();
  }, []);

  function resetForm() {
    setEditing(null);
    setName("");
    setDescription("");
    setPerms(new Set());
  }

  function startEdit(r: AdminRole) {
    setEditing(r.id);
    setName(r.name);
    setDescription(r.description);
    setPerms(new Set(r.permissions));
  }

  function togglePerm(p: string) {
    setPerms((prev) => {
      const n = new Set(prev);
      if (n.has(p)) n.delete(p);
      else n.add(p);
      return n;
    });
  }

  async function save(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    const body = { name: name.trim(), description: description.trim(), permissions: [...perms] };
    try {
      if (editing != null) await api.updateAdminRole(editing, body);
      else await api.createAdminRole(body);
      resetForm();
      await load();
    } catch (err) {
      setError(errorMessage(err, t));
    } finally {
      setBusy(false);
    }
  }

  async function remove(r: AdminRole) {
    if (!window.confirm(t('Delete role "{name}"?', { name: r.name }))) return;
    setError("");
    try {
      await api.deleteAdminRole(r.id);
      if (editing === r.id) resetForm();
      await load();
    } catch (e) {
      setError(errorMessage(e, t));
    }
  }

  return (
    <div className="card">
      <h2>{t("Admin roles")}</h2>
      <p className="muted">
        {t("Bundles of admin permissions you can assign to users for scoped admin access.")}{" "}
        <a href="#/admin/users">{t("Assign roles in Users.")}</a>
      </p>
      <div className="table-scroll">
        <table>
          <thead>
            <tr><th>{t("Name")}</th><th>{t("Permissions")}</th><th><span className="sr-only">{t("Actions")}</span></th></tr>
          </thead>
          <tbody>
            {roles.map((r) => (
              <tr key={r.id}>
                <td>{r.name}{r.description && <div className="muted" style={{ fontSize: 12 }}>{r.description}</div>}</td>
                <td>{r.permissions.length ? r.permissions.join(", ") : <span className="muted">{t("none")}</span>}</td>
                <td style={{ whiteSpace: "nowrap" }}>
                  <button onClick={() => startEdit(r)}>{t("Edit")}</button>{" "}
                  <button className="danger" onClick={() => remove(r)}>{t("Delete")}</button>
                </td>
              </tr>
            ))}
            {roles.length === 0 && <tr><td colSpan={3} className="muted">{t("No roles yet.")}</td></tr>}
          </tbody>
        </table>
      </div>

      <form onSubmit={save} style={{ marginTop: 12 }}>
        <h3>{editing != null ? t("Edit role") : t("New role")}</h3>
        <div className="grid2">
          <div><label htmlFor={`${fieldId}-name`}>{t("Name")}</label><input id={`${fieldId}-name`} value={name} onChange={(e) => setName(e.target.value)} required /></div>
          <div><label htmlFor={`${fieldId}-description`}>{t("Description")}</label><input id={`${fieldId}-description`} value={description} onChange={(e) => setDescription(e.target.value)} /></div>
        </div>
        <div id={`${fieldId}-permissions-label`} className="field-label">{t("Permissions")}</div>
        <div role="group" aria-labelledby={`${fieldId}-permissions-label`} className="perm-list">
          {catalog.map((p) => (
            <label key={p.key}>
              <input type="checkbox" checked={perms.has(p.key)} onChange={() => togglePerm(p.key)} />
              <span>
                <b>{p.key}</b> <span className="muted">{adminPermHelp(t, p.key) || p.description}</span>
              </span>
            </label>
          ))}
        </div>
        {error && <div className="error" role="alert">{error}</div>}
        <div className="row" style={{ marginTop: 12 }}>
          <button className="primary" disabled={busy || !name.trim()}>
            {busy ? t("Saving…") : editing != null ? t("Save role") : t("Create role")}
          </button>
          {editing != null && <button type="button" onClick={resetForm}>{t("Cancel")}</button>}
        </div>
      </form>
    </div>
  );
}

// SecuritySection loads the security settings once, for the two cards that each
// edit a part of them.
function SecuritySection({ isSuperadmin, hasTwoFactor }: { isSuperadmin: boolean; hasTwoFactor: boolean }) {
  const { t } = useT();
  const [settings, setSettings] = useState<SecuritySettings | null>(null);
  const [failed, setFailed] = useState(false);

  async function load() {
    setFailed(false);
    try {
      setSettings(await api.securitySettings());
    } catch {
      setFailed(true);
    }
  }

  useEffect(() => {
    void load();
  }, []);

  if (!settings) {
    return (
      <div className="card">
        <h3>{t("Security")}</h3>
        {!failed ? <p role="status">{t("Loading…")}</p> : (
          <>
            <p className="error" role="alert">{t("Could not load security settings. No policy is shown until they are available.")}</p>
            <button onClick={load}>{t("Retry")}</button>
          </>
        )}
      </div>
    );
  }
  return (
    <>
      <SecuritySettingsCard settings={settings} isSuperadmin={isSuperadmin} hasTwoFactor={hasTwoFactor} />
      <InviteSettingsCard settings={settings} isSuperadmin={isSuperadmin} />
    </>
  );
}

// SecuritySettingsCard sets who must hold a second factor. Readable by any
// settings-admin, writable only by a superadmin: the policy decides who gets in,
// which is the same reason the email relay is superadmin-only.
function SecuritySettingsCard({ settings, isSuperadmin, hasTwoFactor }: { settings: SecuritySettings; isSuperadmin: boolean; hasTwoFactor: boolean }) {
  const fieldId = useId();
  const { t } = useT();
  const [mode, setMode] = useState(settings.requireTwoFactor);
  const [saved, setSaved] = useState(settings.requireTwoFactor);
  const impact = settings.impact ?? {};
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  // A policy covers the superadmin who sets it, and the API refuses it until
  // they have a second factor of their own.
  const coversMe = mode !== "off" && !hasTwoFactor;
  const held = impact[mode];
  const heldBack =
    held && held.accounts > 0
      ? t("Accounts it covers without a second factor: {accounts}. Until they add one, they reach only the enrolment page, and their API keys ({keys}) are refused.", {
          accounts: String(held.accounts),
          keys: String(held.apiKeys),
        })
      : "";

  async function save() {
    if (heldBack && !window.confirm(`${t("Require a second factor?")}\n\n${heldBack}`)) return;
    setError("");
    setBusy(true);
    try {
      const res = await api.setSecuritySettings({ requireTwoFactor: mode });
      setSaved(res.requireTwoFactor);
    } catch (e) {
      setError(errorMessage(e, t));
    } finally {
      setBusy(false);
    }
  }

  const labels: Record<string, string> = {
    off: t("Not required"),
    admins: t("Administrators only"),
    all: t("Everyone"),
  };
  return (
    <div className="card">
      <h3>{t("Two-factor policy")}</h3>
      <p id={`${fieldId}-policy-help`} className="muted">
        {t("Accounts covered by this keep their session but reach only the enrolment page until they have a second factor, and their API keys are refused meanwhile.")}
      </p>
      <select aria-label={t("Two-factor policy")} aria-describedby={`${fieldId}-policy-help`} value={mode} onChange={(e) => setMode(e.target.value)} disabled={!isSuperadmin}>
        {["off", "admins", "all"].map((m) => (
          <option key={m} value={m}>{labels[m]}</option>
        ))}
      </select>
      {mode !== "off" && held && (
        <p className={heldBack ? "notice warn" : "muted"}>
          {heldBack || t("Every account it covers already has a second factor.")}
        </p>
      )}
      {isSuperadmin && coversMe && (
        <p className="error">{t("This covers you, and your account has no second factor: enable one in Account first.")}</p>
      )}
      {!isSuperadmin && <p className="muted">{t("Only a superadmin can change this.")}</p>}
      {isSuperadmin && (
        <button className="primary" style={{ marginTop: 8 }} onClick={save} disabled={busy || mode === saved || coversMe}>
          {busy ? t("Saving…") : t("Save")}
        </button>
      )}
      {error && <p className="error" role="alert">{error}</p>}
    </div>
  );
}

// InviteSettingsCard says whether an invitation may create the account it is
// accepted from. Superadmin-only to change, like the two-factor policy: it
// decides who can get in.
function InviteSettingsCard({ settings, isSuperadmin }: { settings: SecuritySettings; isSuperadmin: boolean }) {
  const { t } = useT();
  const [on, setOn] = useState(settings.inviteSignup);
  const [saved, setSaved] = useState(settings.inviteSignup);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  async function save() {
    setError("");
    setBusy(true);
    try {
      const res = await api.setSecuritySettings({ inviteSignup: on });
      setSaved(res.inviteSignup);
    } catch (e) {
      setError(errorMessage(e, t));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="card">
      <h3>{t("Invitations")}</h3>
      <p className="muted">
        {t("A server's owner can invite someone by email. The link lets them accept from their account, and, if this is on, create one: it may own no server until you allow it, and reaches only the servers it is invited to.")}
      </p>
      <label className="row" style={{ gap: 6 }}>
        <input type="checkbox" style={{ width: "auto" }} checked={on} onChange={(e) => setOn(e.target.checked)} disabled={!isSuperadmin} />
        {t("An invitation can create an account")}
      </label>
      {!isSuperadmin && <p className="muted">{t("Only a superadmin can change this.")}</p>}
      {isSuperadmin && (
        <button className="primary" style={{ marginTop: 8 }} onClick={save} disabled={busy || on === saved}>
          {busy ? t("Saving…") : t("Save")}
        </button>
      )}
      {error && <p className="error" role="alert">{error}</p>}
    </div>
  );
}

// SettingsUnread stands for a settings form until its values are read. Empty, the
// form would be saved over them.
function SettingsUnread({ error, retry }: { error: string; retry: () => void }) {
  const { t } = useT();
  if (!error) return <p className="muted">{t("Loading…")}</p>;
  return (
    <>
      <div className="error" role="alert">{error}</div>
      <button style={{ marginTop: 8 }} onClick={retry}>{t("Retry")}</button>
    </>
  );
}

function NetworkSettingsCard() {
  const fieldId = useId();
  const { t } = useT();
  const [settings, setSettings] = useState<NetworkSettings | null>(null);
  const [host, setHost] = useState("");
  const [msg, setMsg] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  async function load() {
    setError("");
    try {
      const s = await api.networkSettings();
      setSettings(s);
      setHost(s.endpointHost || "");
    } catch (e) {
      setError(errorMessage(e, t));
    }
  }
  useEffect(() => {
    load();
  }, []);

  async function save(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setMsg("");
    setError("");
    try {
      await api.setNetworkSettings(host.trim());
      setMsg(t("Saved. New endpoints use it on the next reconcile."));
      await load();
    } catch (err) {
      setError(errorMessage(err, t));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="card">
      <h2>{t("Network")}</h2>
      <p className="muted">
        {t("Public hostname shown to players in server endpoints and the SFTP connection, instead of the raw node IP. Point a DNS record at your node, then enter it here.")}
      </p>
      {!settings ? <SettingsUnread error={error} retry={load} /> : <form onSubmit={save}>
        <label htmlFor={`${fieldId}-endpoint-host`}>{t("Endpoint hostname (blank = use node IP)")}</label>
        <input aria-describedby={!!settings.nodeAddress ? `${fieldId}-endpoint-help` : undefined} id={`${fieldId}-endpoint-host`} value={host} onChange={(e) => setHost(e.target.value)} placeholder="play.example.com" />
        {settings.nodeAddress && (
          <p id={`${fieldId}-endpoint-help`} className="muted" style={{ marginTop: 4 }}>
            {t("Detected node address:")} <code>{settings.nodeAddress}</code> — {t("your DNS record should point here.")}
          </p>
        )}
        {msg && <div className="notice">{msg}</div>}
        {error && <div className="error" role="alert">{error}</div>}
        <button className="primary" style={{ marginTop: 12 }} disabled={busy}>{busy ? t("Saving…") : t("Save")}</button>
      </form>}
    </div>
  );
}

function EmailSettingsCard({ isSuperadmin }: { isSuperadmin: boolean }) {
  const fieldId = useId();
  const { t } = useT();
  const empty: EmailSettingsInput = {
    host: "", port: "", username: "", password: "", from: "", replyTo: "", tls: "starttls", publicUrl: "",
  };
  const [form, setForm] = useState<EmailSettingsInput>(empty);
  const [read, setRead] = useState(false);
  const [hasPassword, setHasPassword] = useState(false);
  const [configured, setConfigured] = useState(false);
  const [testTo, setTestTo] = useState("");
  const [msg, setMsg] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  async function load() {
    setError("");
    try {
      const s = await api.emailSettings();
      setRead(true);
      setConfigured(s.configured);
      setHasPassword(s.hasPassword);
      setForm({
        host: s.host || "", port: s.port || "", username: s.username || "", password: "",
        from: s.from || "", replyTo: s.replyTo || "", tls: s.tls || "starttls", publicUrl: s.publicUrl || "",
      });
    } catch (e) {
      setError(errorMessage(e, t));
    }
  }
  useEffect(() => {
    load();
  }, []);

  const set = (k: keyof EmailSettingsInput) => (e: { target: { value: string } }) =>
    setForm({ ...form, [k]: e.target.value });

  async function save(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setMsg("");
    setError("");
    try {
      await api.setEmailSettings(form);
      setMsg(t("Saved."));
      await load();
    } catch (err) {
      setError(errorMessage(err, t));
    } finally {
      setBusy(false);
    }
  }

  async function test() {
    setMsg("");
    setError("");
    try {
      await api.testEmail(testTo.trim() || undefined);
      setMsg(t("Test email sent."));
    } catch (err) {
      setError(errorMessage(err, t));
    }
  }

  return (
    <div className="card">
      <h2>{t("Email (SMTP)")}</h2>
      <p className="muted">
        {t("Outbound email for self-service password reset.")}{" "}
        {!read ? null : configured ? t("Currently configured.") : t("Not configured — password reset is disabled.")}
      </p>
      {!read ? <SettingsUnread error={error} retry={load} /> : <><form onSubmit={save}>
        <fieldset style={{ border: 0, margin: 0, padding: 0, minWidth: 0 }} disabled={!isSuperadmin}>
        <div className="grid2">
          <div><label htmlFor={`${fieldId}-smtp-host`}>{t("SMTP host (blank = disable)")}</label><input id={`${fieldId}-smtp-host`} value={form.host} onChange={set("host")} placeholder="smtp.example.com" /></div>
          <div><label htmlFor={`${fieldId}-smtp-port`}>{t("Port")}</label><input aria-describedby={!!tlsHint(t, form.port, form.tls) ? `${fieldId}-tls-help` : undefined} id={`${fieldId}-smtp-port`} value={form.port} onChange={set("port")} placeholder="587" /></div>
        </div>
        <div className="grid2">
          <div><label htmlFor={`${fieldId}-smtp-username`}>{t("Username")}</label><input id={`${fieldId}-smtp-username`} value={form.username} onChange={set("username")} autoComplete="off" /></div>
          <div>
            <label htmlFor={`${fieldId}-smtp-password`}>{t("Password")}</label>
            <input id={`${fieldId}-smtp-password`} type="password" value={form.password} onChange={set("password")} autoComplete="new-password"
              placeholder={hasPassword ? t("•••••• (leave blank to keep)") : ""} />
          </div>
        </div>
        <div className="grid2">
          <div><label htmlFor={`${fieldId}-smtp-from`}>{t("From address")}</label><input id={`${fieldId}-smtp-from`} value={form.from} onChange={set("from")} placeholder="Quetzal <quetzal@example.com>" /></div>
          <div>
            <label htmlFor={`${fieldId}-smtp-reply-to`}>{t("Reply-To (optional)")}</label>
            <input aria-describedby={`${fieldId}-reply-to-help`} id={`${fieldId}-smtp-reply-to`} value={form.replyTo ?? ""} onChange={set("replyTo")} placeholder="you@example.com" />
            <div id={`${fieldId}-reply-to-help`} className="muted" style={{ fontSize: 12 }}>
              {t("Where an answer goes. Mail from an address that answers nothing is read as less legitimate, by people and by spam filters.")}
            </div>
          </div>
          <div>
            <label htmlFor={`${fieldId}-smtp-tls`}>{t("TLS")}</label>
            <select aria-describedby={!!tlsHint(t, form.port, form.tls) ? `${fieldId}-tls-help` : undefined} id={`${fieldId}-smtp-tls`} value={form.tls} onChange={set("tls")}>
              <option value="starttls">STARTTLS</option>
              <option value="tls">{t("Implicit TLS")}</option>
              <option value="none">{t("None (cleartext)")}</option>
            </select>
          </div>
        </div>
        {tlsHint(t, form.port, form.tls) && <div id={`${fieldId}-tls-help`} className="notice warn">{tlsHint(t, form.port, form.tls)}</div>}
        <div><label htmlFor={`${fieldId}-public-url`}>{t("Panel public URL (for reset links)")}</label><input id={`${fieldId}-public-url`} value={form.publicUrl} onChange={set("publicUrl")} placeholder="https://quetzal.example.com" /></div>
        </fieldset>
        {msg && <div className="notice">{msg}</div>}
        {error && <div className="error" role="alert">{error}</div>}
        {isSuperadmin ? (
          <button className="primary" style={{ marginTop: 12 }} disabled={busy}>{busy ? t("Saving…") : t("Save")}</button>
        ) : (
          <p className="muted">{t("Only a superadmin can change this.")}</p>
        )}
      </form>
      <div className="row" style={{ marginTop: 12 }}>
        <input aria-label={t("test recipient (or your email)")} value={testTo} onChange={(e) => setTestTo(e.target.value)} placeholder={t("test recipient (or your email)")} style={{ flex: 1 }} />
        <button type="button" onClick={test} disabled={!configured}>{t("Send test email")}</button>
      </div></>}
    </div>
  );
}

// adminPermHelp says what an admin permission allows, as the Access tab does
// for a server's: it was a tooltip, in English, over the bare key, and nothing
// said that managing accounts includes resetting a user's password, which opens
// that user's servers.
function adminPermHelp(t: ReturnType<typeof useT>["t"], key: string): string {
  switch (key) {
    case "servers":
      return t("every server: its page, power, console, files, settings, suspension and deletion");
    case "users":
      return t("user accounts and their quotas, not admin status; resetting a password gives access to that user's servers");
    case "templates":
      return t("importing, editing and deleting templates (eggs)");
    case "clusters":
      return t("the registered clusters; registering one or replacing its kubeconfig is for superadmins");
    case "database-hosts":
      return t("database hosts; the image of a managed one is for superadmins to choose");
    case "notifications":
      return t("the panel-wide notification channels");
    case "settings":
      return t("how many backups are kept and the network settings; the backup target and the email settings read-only, as changing them is for superadmins");
    case "audit":
      return t("the panel-wide activity log");
  }
  return "";
}

function GlobalAudit() {
  const { t } = useT();
  const [entries, setEntries] = useState<AuditEntry[]>([]);
  // `end` is set once a page comes back short: there is nothing older to fetch.
  const [end, setEnd] = useState(false);
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    api.globalAudit().then((e) => { setEntries(e); setEnd(e.length === 0); }).catch(() => {});
  }, []);
  async function more() {
    if (busy || end || entries.length === 0) return;
    setBusy(true);
    try {
      const page = await api.globalAudit(entries[entries.length - 1].id);
      setEntries((prev) => [...prev, ...page]);
      if (page.length === 0) setEnd(true);
    } catch {
      // Leave what is already shown; the button stays available.
    } finally {
      setBusy(false);
    }
  }
  return (
    <div className="card">
      <Collapsible title={t("Activity log")} count={entries.length}>
        {entries.length === 0 ? (
          <p className="muted">{t("No activity yet.")}</p>
        ) : (
          <table>
            <thead><tr><th>{t("When")}</th><th>{t("User")}</th><th>{t("Server")}</th><th>{t("Action")}</th><th>{t("Detail")}</th></tr></thead>
            <tbody>
              {entries.map((e) => (
                <tr key={e.id}>
                  <td>{formatWhen(e.createdAt)}</td>
                  <td>{e.username || t("system")}</td>
                  <td>{e.serverName || (e.serverId ? `#${e.serverId}` : "—")}</td>
                  <td><code>{e.action}</code></td>
                  <td>{noteText(t, e.detail, e.notes)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
        {entries.length > 0 && !end && (
          <button type="button" onClick={more} disabled={busy}>
            {busy ? t("Loading…") : t("Load older")}
          </button>
        )}
        {end && entries.length > 0 && <p className="muted">{t("That is the whole log.")}</p>}
      </Collapsible>
    </div>
  );
}
