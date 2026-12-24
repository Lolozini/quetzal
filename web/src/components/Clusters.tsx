import { useId, FormEvent, useEffect, useState } from "react";
import { api, Cluster, ClusterNode, ClusterSetup, StorageClassInfo, errorMessage } from "../api";
import { useT } from "../i18n";

// isSuperadmin: the viewer is one, who alone can register a cluster.
export function Clusters({ isSuperadmin = false }: { isSuperadmin?: boolean }) {
  const fieldId = useId();
  const { t } = useT();
  const [clusters, setClusters] = useState<Cluster[]>([]);
  const [error, setError] = useState("");
  const [name, setName] = useState("");
  const [kubeconfig, setKubeconfig] = useState("");
  const [setup, setSetup] = useState<ClusterSetup | null>(null);
  const [busy, setBusy] = useState(false);
  const [nodesFor, setNodesFor] = useState<number | null>(null);
  const [nodes, setNodes] = useState<ClusterNode[]>([]);
  const [scFor, setScFor] = useState<number | null>(null);
  const [scList, setScList] = useState<StorageClassInfo[]>([]);
  const [scValue, setScValue] = useState("");
  const [ehFor, setEhFor] = useState<number | null>(null);
  const [ehValue, setEhValue] = useState("");

  async function load() {
    try {
      setClusters(await api.clusters());
    } catch (e) {
      setError(errorMessage(e, t));
    }
  }
  useEffect(() => {
    load();
  }, []);

  // Fetched when the section is first opened rather than on every page load:
  // most visits to this page are not registering a cluster.
  async function loadSetup(e: { currentTarget: HTMLDetailsElement }) {
    if (!e.currentTarget.open || setup) return;
    try {
      setSetup(await api.clusterSetupManifest());
    } catch (err) {
      setError(errorMessage(err, t));
    }
  }

  async function add(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      await api.createCluster(name, kubeconfig);
      setName("");
      setKubeconfig("");
      await load();
    } catch (err) {
      setError(errorMessage(err, t));
    } finally {
      setBusy(false);
    }
  }

  async function test(c: Cluster) {
    setError("");
    try {
      await api.testCluster(c.id);
      await load();
    } catch (e) {
      setError(errorMessage(e, t));
    }
  }

  async function remove(c: Cluster) {
    if (!window.confirm(t('Remove cluster "{name}"? Servers on it must be deleted first.', { name: c.name }))) return;
    setError("");
    try {
      await api.deleteCluster(c.id);
      await load();
    } catch (e) {
      setError(errorMessage(e, t));
    }
  }

  async function showNodes(c: Cluster) {
    if (nodesFor === c.id) {
      setNodesFor(null);
      return;
    }
    setError("");
    try {
      setNodes(await api.clusterNodes(c.id));
      setNodesFor(c.id);
    } catch (e) {
      setError(errorMessage(e, t));
    }
  }

  async function showEndpointHost(c: Cluster) {
    if (ehFor === c.id) {
      setEhFor(null);
      return;
    }
    setError("");
    setEhValue(c.endpointHost ?? "");
    setEhFor(c.id);
  }

  async function saveEndpointHost(c: Cluster) {
    setError("");
    try {
      await api.updateCluster(c.id, { endpointHost: ehValue.trim() });
      setEhFor(null);
      await load();
    } catch (e) {
      setError(errorMessage(e, t));
    }
  }

  async function showStorageClasses(c: Cluster) {
    if (scFor === c.id) {
      setScFor(null);
      return;
    }
    setError("");
    try {
      setScList(await api.clusterStorageClasses(c.id));
      setScValue(c.defaultStorageClass ?? "");
      setScFor(c.id);
    } catch (e) {
      setError(errorMessage(e, t));
    }
  }

  async function saveStorageClass(c: Cluster) {
    setError("");
    try {
      await api.updateCluster(c.id, { defaultStorageClass: scValue });
      setScFor(null);
      await load();
    } catch (e) {
      setError(errorMessage(e, t));
    }
  }

  return (
    <div className="card">
      <h2>{t("Clusters")}</h2>
      <p className="muted">
        {t("Deploy targets. The local cluster is the one the control plane runs in; add remote clusters by registering their kubeconfig (stored encrypted).")}
      </p>
      <div className="table-scroll">
        <table>
          <thead>
            <tr><th>{t("Name")}</th><th>{t("Type")}</th><th>{t("Status")}</th><th>{t("Nodes")}</th><th>{t("Storage class")}</th><th>{t("Hostname")}</th><th><span className="sr-only">{t("Actions")}</span></th></tr>
          </thead>
          <tbody>
            {clusters.map((c) => (
              <tr key={c.id}>
                <td>{c.name}<div className="muted" style={{ fontSize: 12 }}>{c.slug}</div></td>
                <td>{c.inCluster ? t("local") : t("remote")}</td>
                <td>
                  <span className={`badge ${c.reachable ? "Running" : "Crashed"}`}>
                    {c.reachable ? t("reachable") : t("unreachable")}
                  </span>
                  {c.version && <span className="muted" style={{ fontSize: 12 }}> {c.version}</span>}
                  {c.statusMessage && <div className="muted" style={{ fontSize: 12 }} title={c.statusMessage}>{c.statusMessage.slice(0, 60)}</div>}
                  {c.networkPolicies === "ignored" && (
                    <div className="notice warn" style={{ marginTop: 8, whiteSpace: "normal", maxWidth: 360 }}>
                      {t("This cluster does not apply NetworkPolicies: every server on it can reach the others and the cluster's network. Install a network plugin that applies them, then restart the controller.")}
                    </div>
                  )}
                </td>
                <td>{c.nodeCount ?? "—"}</td>
                <td>{c.defaultStorageClass || <span className="muted">{t("(cluster default)")}</span>}</td>
                <td>{c.endpointHost || <span className="muted">{t("(panel default)")}</span>}</td>
                <td style={{ whiteSpace: "nowrap" }}>
                  <button onClick={() => test(c)}>{t("Test")}</button>{" "}
                  <button onClick={() => showNodes(c)}>{nodesFor === c.id ? t("Hide") : t("Nodes")}</button>{" "}
                  <button onClick={() => showStorageClasses(c)}>{scFor === c.id ? t("Hide") : t("Storage class")}</button>{" "}
                  <button onClick={() => showEndpointHost(c)}>{ehFor === c.id ? t("Hide") : t("Hostname")}</button>{" "}
                  {!c.inCluster && <button className="danger" onClick={() => remove(c)}>{t("Remove")}</button>}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      {nodesFor !== null && (
        <div className="table-scroll">
          <table style={{ marginTop: 8 }}>
            <thead>
              <tr><th>{t("Node")}</th><th>{t("Ready")}</th><th>{t("Version")}</th><th>{t("CPU")}</th><th>{t("Memory")}</th><th>{t("IP")}</th></tr>
            </thead>
            <tbody>
              {nodes.length === 0 ? (
                <tr><td colSpan={6} className="muted">{t("No nodes (or not listable).")}</td></tr>
              ) : (
                nodes.map((n) => (
                  <tr key={n.name}>
                    <td>{n.name}</td>
                    <td>{n.ready ? "✓" : "✗"}</td>
                    <td>{n.version}</td>
                    <td>{n.cpu}</td>
                    <td>{n.memory}</td>
                    <td>{n.internalIP || "—"}</td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      )}

      {scFor !== null && (
        <div className="card" style={{ marginTop: 8 }}>
          <h3>{t("Default storage class")}</h3>
          <p id={`${fieldId}-storage-help`} className="muted">
            {t("New servers on this cluster use this storageClass for their data volume. Leave it as the cluster default unless you have a reason to pin one.")}
          </p>
          <div className="row" style={{ gap: 8, alignItems: "center" }}>
            <select aria-label={t("Default storage class")} aria-describedby={`${fieldId}-storage-help`} value={scValue} onChange={(e) => setScValue(e.target.value)} style={{ width: "auto" }}>
              <option value="">{t("(cluster default)")}</option>
              {scList.map((sc) => (
                <option key={sc.name} value={sc.name}>
                  {sc.name}
                  {sc.isDefault ? t(" (default)") : ""} — {sc.provisioner}
                </option>
              ))}
            </select>
            <button
              className="primary"
              onClick={() => {
                const c = clusters.find((x) => x.id === scFor);
                if (c) saveStorageClass(c);
              }}
            >
              {t("Save")}
            </button>
          </div>
          {scList.length === 0 && <p className="muted">{t("No storage classes found on this cluster.")}</p>}
        </div>
      )}

      {ehFor !== null && (
        <div className="card" style={{ marginTop: 8 }}>
          <h3>{t("Endpoint hostname")}</h3>
          <p id={`${fieldId}-endpoint-help`} className="muted">
            {t("Hostname published to players for servers on this cluster. Each cluster fronts its own nodes, so set it per cluster; leave it blank to use the panel-wide hostname from Network settings.")}
          </p>
          <div className="row" style={{ gap: 8, alignItems: "center" }}>
            <input aria-label={t("Endpoint hostname")} aria-describedby={`${fieldId}-endpoint-help`}
              value={ehValue}
              onChange={(e) => setEhValue(e.target.value)}
              placeholder="play.example.com"
              style={{ flex: 1 }}
            />
            <button
              className="primary"
              onClick={() => {
                const c = clusters.find((x) => x.id === ehFor);
                if (c) saveEndpointHost(c);
              }}
            >
              {t("Save")}
            </button>
          </div>
        </div>
      )}

      {/* The form shows the errors of the table's buttons too. */}
      {!isSuperadmin && (
        <>
          {error && <div className="error" role="alert">{error}</div>}
          <p className="muted">{t("Only a superadmin can register a cluster.")}</p>
        </>
      )}
      {isSuperadmin && <form onSubmit={add} style={{ marginTop: 12 }}>
        <h3>{t("Register a remote cluster")}</h3>
        <label htmlFor={`${fieldId}-name`}>{t("Name")}</label>
        <input id={`${fieldId}-name`} value={name} onChange={(e) => setName(e.target.value)} placeholder="edge-1" required />
        <details style={{ margin: "10px 0" }} onToggle={loadSetup}>
          <summary style={{ cursor: "pointer" }}>
            {t("Prepare the remote cluster first (recommended)")}
          </summary>
          <p className="muted">
            {t("An admin kubeconfig would give Quetzal — and anyone who reaches it — everything on that cluster. Run this there instead: it creates a service account with only the access Quetzal needs, then prints the kubeconfig to paste below.")}
          </p>
          {setup ? (
            <>
              <label htmlFor={`${fieldId}-manifest`}>{t("1. Apply on the remote cluster")}</label>
              <textarea id={`${fieldId}-manifest`}
                readOnly
                value={setup.manifest}
                rows={10}
                style={{ width: "100%", fontFamily: "var(--font-mono)", fontSize: 12 }}
                onFocus={(e) => e.currentTarget.select()}
              />
              <label htmlFor={`${fieldId}-kubeconfig-script`}>{t("2. Print the kubeconfig")}</label>
              <textarea aria-describedby={`${fieldId}-kubeconfig-help`} id={`${fieldId}-kubeconfig-script`}
                readOnly
                value={setup.kubeconfigScript}
                rows={8}
                style={{ width: "100%", fontFamily: "var(--font-mono)", fontSize: 12 }}
                onFocus={(e) => e.currentTarget.select()}
              />
              <p id={`${fieldId}-kubeconfig-help`} className="muted">
                {t("The script takes the cluster's address from your kubectl context. If that is an address only your machine reaches (127.0.0.1, a tunnel, a port-forward), replace it in the server line with one that Quetzal can reach.")}
              </p>
            </>
          ) : (
            <p className="muted">{t("Loading…")}</p>
          )}
        </details>
        <label htmlFor={`${fieldId}-kubeconfig`}>{t("Kubeconfig (YAML)")}</label>
        <textarea id={`${fieldId}-kubeconfig`}
          value={kubeconfig}
          onChange={(e) => setKubeconfig(e.target.value)}
          rows={8}
          style={{ width: "100%", fontFamily: "var(--font-mono)", fontSize: 12 }}
          placeholder="apiVersion: v1&#10;kind: Config&#10;clusters: ..."
          required
        />
        {error && <div className="error" role="alert">{error}</div>}
        <button className="primary" style={{ marginTop: 12 }} disabled={busy || !name || !kubeconfig}>
          {busy ? t("Registering…") : t("Register cluster")}
        </button>
      </form>}
    </div>
  );
}
