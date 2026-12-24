import { useId, FormEvent, useEffect, useState } from "react";
import { api, DatabaseHost, errorMessage } from "../api";
import { useT } from "../i18n";

// DatabaseHosts is the admin registry of MySQL/MariaDB hosts: external servers
// the panel provisions on, or MariaDB instances Quetzal deploys and manages.
// isSuperadmin: the viewer is one, who alone can approve an external host's
// addresses for servers to reach at a private or in-cluster address, and choose
// the image of a managed host.
export function DatabaseHosts({ isSuperadmin = false }: { isSuperadmin?: boolean }) {
  const fieldId = useId();
  const { t } = useT();
  const [hosts, setHosts] = useState<DatabaseHost[]>([]);
  const [error, setError] = useState("");
  const [kind, setKind] = useState<"external" | "managed">("external");
  const [form, setForm] = useState({
    name: "", host: "", port: 3306, adminUser: "root", adminPassword: "",
    tlsMode: "verify", tlsCA: "",
    connectHost: "", connectPort: 0, maxDatabases: 0,
    namespace: "", image: "", storageSize: "1Gi",
  });
  const [busy, setBusy] = useState(false);

  async function load() {
    try {
      setHosts(await api.databaseHosts());
    } catch (e) {
      setError(errorMessage(e, t));
    }
  }
  useEffect(() => {
    load();
  }, []);

  const set = (k: keyof typeof form) => (e: { target: { value: string } }) =>
    setForm({ ...form, [k]: k === "port" || k === "connectPort" || k === "maxDatabases" ? Number(e.target.value) : e.target.value });

  async function add(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      const body: Record<string, unknown> = {
        name: form.name, kind, connectHost: form.connectHost, connectPort: form.connectPort, maxDatabases: form.maxDatabases,
      };
      if (kind === "external") {
        Object.assign(body, {
          host: form.host, port: form.port, adminUser: form.adminUser, adminPassword: form.adminPassword,
          tlsMode: form.tlsMode, tlsCA: form.tlsMode === "verify" ? form.tlsCA : "",
        });
      } else {
        Object.assign(body, { namespace: form.namespace, image: form.image, storageSize: form.storageSize });
      }
      await api.createDatabaseHost(body);
      setForm({ ...form, name: "", host: "", adminPassword: "", tlsMode: "verify", tlsCA: "", connectHost: "", namespace: "" });
      await load();
    } catch (err) {
      setError(errorMessage(err, t));
    } finally {
      setBusy(false);
    }
  }

  async function test(h: DatabaseHost) {
    setError("");
    try {
      await api.testDatabaseHost(h.id);
      await load();
    } catch (e) {
      setError(errorMessage(e, t));
    }
  }

  async function approve(h: DatabaseHost) {
    const address = `${h.connectHost || h.host}:${h.connectPort || h.port}`;
    if (!window.confirm(t('Let the panel, and the servers given a database there, reach {address}, even at a private or in-cluster address? Database host: "{name}"', { name: h.name, address }))) return;
    try {
      // The addresses shown are the ones approved: the panel refuses (409)
      // if one has changed since.
      await api.updateDatabaseHost(h.id, {
        host: h.host, port: h.port, connectHost: h.connectHost, connectPort: h.connectPort,
        maxDatabases: h.maxDatabases, approveAddress: true,
      });
      await load();
    } catch (e) {
      setError(errorMessage(e, t));
    }
  }

  async function remove(h: DatabaseHost) {
    if (!window.confirm(t('Delete database host "{name}"?', { name: h.name }))) return;
    setError("");
    try {
      await api.deleteDatabaseHost(h.id);
      await load();
    } catch (e) {
      setError(errorMessage(e, t));
    }
  }

  return (
    <div className="card">
      <h2>{t("Database hosts")}</h2>
      <p className="muted">
        {t("MySQL/MariaDB servers the panel provisions databases on. Register an external server, or have Quetzal deploy and manage a MariaDB in-cluster.")}
      </p>
      {hosts.length > 0 && (
        <div className="table-scroll">
          <table>
            <thead>
              <tr><th>{t("Name")}</th><th>{t("Kind")}</th><th>{t("Address")}</th><th>{t("DBs")}</th><th>{t("Status")}</th><th><span className="sr-only">{t("Actions")}</span></th></tr>
            </thead>
            <tbody>
              {hosts.map((h) => (
                <tr key={h.id}>
                  <td>{h.name}</td>
                  <td>{h.kind === "managed" ? t("managed") : t("external")}</td>
                  <td>
                    <code>{h.host}:{h.port}</code>
                    {(h.connectHost || h.connectPort > 0) && (
                      <div className="muted">{t("servers reach it at")} <code>{h.connectHost || h.host}:{h.connectPort || h.port}</code></div>
                    )}
                  </td>
                  <td>{h.databases ?? 0}{h.maxDatabases ? ` / ${h.maxDatabases}` : ""}</td>
                  <td>
                    {/* Checked by the controller every few minutes, and at once for an
                        external host when it is added or changed. */}
                    {h.reachable ? (
                      <span className="badge Running">{t("reachable")}</span>
                    ) : h.lastCheckedAt ? (
                      <span className="badge Error" title={h.statusMessage}>{t("unreachable")}</span>
                    ) : (
                      <span className="muted">{t("not checked yet")}</span>
                    )}
                    {h.kind === "external" && h.addressTrusted === false && (
                      <> <span className="badge" title={t("The panel and the servers reach this host at a private or in-cluster address only once a superadmin approves it.")}>{t("address not approved")}</span></>
                    )}
                  </td>
                  <td style={{ whiteSpace: "nowrap" }}>
                    <button onClick={() => test(h)}>{t("Test")}</button>{" "}
                    {isSuperadmin && h.kind === "external" && h.addressTrusted === false && (
                      <><button onClick={() => approve(h)}>{t("Approve address")}</button>{" "}</>
                    )}
                    <button className="danger" onClick={() => remove(h)}>{t("Delete")}</button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      <form onSubmit={add} style={{ marginTop: 12 }}>
        <h3>{t("Add a host")}</h3>
        <div className="grid2">
          <div><label htmlFor={`${fieldId}-name`}>{t("Name")}</label><input id={`${fieldId}-name`} value={form.name} onChange={set("name")} required /></div>
          <div>
            <label htmlFor={`${fieldId}-kind`}>{t("Kind")}</label>
            <select id={`${fieldId}-kind`} value={kind} onChange={(e) => setKind(e.target.value as "external" | "managed")}>
              <option value="external">{t("External (existing server)")}</option>
              <option value="managed">{t("Managed (Quetzal deploys MariaDB)")}</option>
            </select>
          </div>
        </div>
        {kind === "external" ? (
          <>
            <div className="grid2">
              <div><label htmlFor={`${fieldId}-host`}>{t("Host")}</label><input id={`${fieldId}-host`} value={form.host} onChange={set("host")} placeholder="db.example.com" required /></div>
              <div><label htmlFor={`${fieldId}-port`}>{t("Port")}</label><input id={`${fieldId}-port`} type="number" value={form.port} onChange={set("port")} /></div>
            </div>
            <div className="grid2">
              <div><label htmlFor={`${fieldId}-admin-user`}>{t("Admin user")}</label><input id={`${fieldId}-admin-user`} value={form.adminUser} onChange={set("adminUser")} autoComplete="off" /></div>
              <div><label htmlFor={`${fieldId}-admin-password`}>{t("Admin password")}</label><input id={`${fieldId}-admin-password`} type="password" value={form.adminPassword} onChange={set("adminPassword")} autoComplete="new-password" required /></div>
            </div>
            <div className="grid2">
              <div>
                <label htmlFor={`${fieldId}-tls-mode`}>{t("TLS")}</label>
                <select aria-describedby={`${fieldId}-tls-help`} id={`${fieldId}-tls-mode`} value={form.tlsMode} onChange={set("tlsMode")}>
                  <option value="verify">{t("Required, certificate verified")}</option>
                  <option value="skip-verify">{t("Required, any certificate (unsafe)")}</option>
                  <option value="disabled">{t("Off, passwords sent in plaintext (unsafe)")}</option>
                </select>
              </div>
              <div>
                <label htmlFor={`${fieldId}-tls-ca`}>{t("CA certificate, PEM (optional)")}</label>
                <textarea aria-describedby={`${fieldId}-tls-help`} id={`${fieldId}-tls-ca`} value={form.tlsCA} onChange={set("tlsCA")} disabled={form.tlsMode !== "verify"} rows={3} placeholder="-----BEGIN CERTIFICATE-----" />
              </div>
            </div>
            <p id={`${fieldId}-tls-help`} className="muted">
              {t("The panel logs in to this server as its administrator and sends it every database password it sets. Without a verified certificate, anyone on the network between them can read those or take over the session. Give the CA that signed the server's certificate if it is not publicly trusted.")}
            </p>
            <div className="grid2">
              <div><label htmlFor={`${fieldId}-connect-host`}>{t("Advertised host (optional)")}</label><input aria-describedby={`${fieldId}-connect-help`} id={`${fieldId}-connect-host`} value={form.connectHost} onChange={set("connectHost")} placeholder={t("defaults to host")} /></div>
              <div><label htmlFor={`${fieldId}-connect-port`}>{t("Advertised port (optional)")}</label><input aria-describedby={`${fieldId}-connect-help`} id={`${fieldId}-connect-port`} type="number" value={form.connectPort} onChange={set("connectPort")} /></div>
            </div>
            <p id={`${fieldId}-connect-help`} className="muted">
              {t("Servers given a database here reach this port of the host, and nothing else of it. Name a Service of the cluster in full: <service>.<namespace>.svc.cluster.local.")}
            </p>
          </>
        ) : (
          <>
            <p className="muted">{t("Quetzal deploys a MariaDB (Deployment + PVC + Service) on the local cluster and owns the root password. Game servers reach it via the in-cluster DNS name.")}</p>
            <div className="grid2">
              <div><label htmlFor={`${fieldId}-image`}>{t("Image")}</label><input id={`${fieldId}-image`} value={form.image} onChange={set("image")} placeholder="mariadb:12.3" disabled={!isSuperadmin} title={isSuperadmin ? undefined : t("Only a superadmin can change this.")} /></div>
              <div><label htmlFor={`${fieldId}-storage-size`}>{t("Storage size")}</label><input id={`${fieldId}-storage-size`} value={form.storageSize} onChange={set("storageSize")} placeholder="1Gi" /></div>
            </div>
            <div>
              <label htmlFor={`${fieldId}-namespace`}>{t("Namespace (optional)")}</label>
              <input aria-describedby={`${fieldId}-namespace-help`} id={`${fieldId}-namespace`} value={form.namespace} onChange={set("namespace")} placeholder="quetzal-db-<id>" />
              <p id={`${fieldId}-namespace-help`} className="muted">
                {t("Must start with \"quetzal-db-\". Quetzal creates this namespace and deletes it with the host, so it will not take over one it did not create. Leave blank to name it after the host.")}
              </p>
            </div>
          </>
        )}
        <div><label htmlFor={`${fieldId}-max-databases`}>{t("Max databases (0 = ∞)")}</label><input id={`${fieldId}-max-databases`} type="number" min={0} value={form.maxDatabases} onChange={set("maxDatabases")} /></div>
        {error && <div className="error" role="alert">{error}</div>}
        <button className="primary" style={{ marginTop: 12 }} disabled={busy || !form.name}>
          {busy ? t("Adding…") : t("Add host")}
        </button>
      </form>
    </div>
  );
}
