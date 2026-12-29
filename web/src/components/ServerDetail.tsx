import { useEffect, useRef, useState } from "react";
import { api, Cluster, endpointLines, MAX_WAKES_PER_ADDRESS, PROXY_MAX_PER_ADDRESS, EventEntry, ExposeType, hasAdminPerm, InstallLog, OFFLINE_PHASES, PowerAction, Server, ServerStats, User, wakesOnMinecraftLogin, errorMessage } from "../api";
import { useT, formatWhen } from "../i18n";
import { noteText } from "../notes";
import { Access } from "./Access";
import { Backups } from "./Backups";
import { Collapsible } from "./Collapsible";
import { Console } from "./Console";
import { installState } from "../installstate";
import { Databases } from "./Databases";
import { Files } from "./Files";
import { Notifications } from "./Notifications";
import { Schedules } from "./Schedules";
import { ServerSettings } from "./ServerSettings";
import { ExposeAdmin } from "./ExposeAdmin";

function formatMem(bytes: number): string {
  if (bytes <= 0) return "0 MiB";
  const mib = bytes / (1024 * 1024);
  if (mib >= 1024) return `${(mib / 1024).toFixed(2)} GiB`;
  return `${mib.toFixed(0)} MiB`;
}

function formatRate(bps: number): string {
  if (!isFinite(bps) || bps <= 0) return "0 B/s";
  const units = ["B", "KiB", "MiB", "GiB"];
  let v = bps;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${v.toFixed(i === 0 ? 0 : 1)} ${units[i]}/s`;
}

// parseCpuMillis parses a Kubernetes CPU quantity to millicores ("2" -> 2000,
// "1500m" -> 1500); null when empty/unparseable (no limit set).
function parseCpuMillis(q?: string): number | null {
  if (!q) return null;
  const s = q.trim();
  const n = s.endsWith("m") ? parseFloat(s.slice(0, -1)) : parseFloat(s) * 1000;
  return isNaN(n) ? null : n;
}

// parseMemBytes parses a Kubernetes memory quantity to bytes (Ki/Mi/Gi/Ti or
// k/M/G/T, or plain bytes); null when empty/unparseable.
function parseMemBytes(q?: string): number | null {
  if (!q) return null;
  const m = q.trim().match(/^(\d+(?:\.\d+)?)([EPTGMK]i?)?$/i);
  if (!m) return null;
  const f: Record<string, number> = {
    "": 1,
    ki: 2 ** 10, mi: 2 ** 20, gi: 2 ** 30, ti: 2 ** 40, pi: 2 ** 50, ei: 2 ** 60,
    k: 1e3, m: 1e6, g: 1e9, t: 1e12, p: 1e15, e: 1e18,
  };
  const u = (m[2] || "").toLowerCase();
  return u in f ? parseFloat(m[1]) * f[u] : null;
}

// formatCores renders millicores as human cores: 12 -> "0.01", 1500 -> "1.5".
function formatCores(millicores: number): string {
  const cores = millicores / 1000;
  if (cores >= 10) return cores.toFixed(0);
  if (cores >= 1) return cores.toFixed(1);
  return cores.toFixed(2);
}

// A rolling sample of a server's live resource usage, kept client-side to draw
// the time-series charts (CPU/RAM/network); rx/tx are cumulative counters.
interface Sample {
  t: number;
  cpu: number;
  mem: number;
  rx?: number;
  tx?: number;
}

// Roughly 4 minutes of history at the 4s poll interval.
const MAX_SAMPLES = 60;

// Chart is a dependency-free SVG sparkline (filled area + line) for one series.
function Chart({ label, value, points, color }: { label: string; value: string; points: number[]; color: string }) {
  const w = 240;
  const h = 48;
  const max = Math.max(1, ...points);
  const path = points
    .map((p, i) => {
      const x = points.length <= 1 ? 0 : (i / (points.length - 1)) * w;
      const y = h - (Math.max(0, p) / max) * (h - 2) - 1;
      return `${i === 0 ? "M" : "L"}${x.toFixed(1)},${y.toFixed(1)}`;
    })
    .join(" ");
  return (
    <div className="chart">
      <div className="chart-head">
        <span className="muted">{label}</span>
        <strong>{value}</strong>
      </div>
      <svg viewBox={`0 0 ${w} ${h}`} preserveAspectRatio="none" className="spark">
        {points.length > 1 && <path d={`${path} L${w},${h} L0,${h} Z`} fill={color} fillOpacity={0.15} />}
        {points.length > 1 && <path d={path} fill="none" stroke={color} strokeWidth={1.5} vectorEffect="non-scaling-stroke" />}
      </svg>
    </div>
  );
}

function DiskBar({ used, total }: { used: number; total: number }) {
  const { t } = useT();
  const pct = total > 0 ? Math.min(100, (used / total) * 100) : 0;
  return (
    <div className="chart">
      <div className="chart-head">
        <span className="muted">{t("Disk")}</span>
        <strong>{`${formatMem(used)} / ${formatMem(total)} (${pct.toFixed(0)}%)`}</strong>
      </div>
      <div className="diskbar-track">
        <div className="diskbar-fill" style={{ width: `${pct}%`, background: pct > 90 ? "var(--danger)" : "var(--accent)" }} />
      </div>
    </div>
  );
}

// A server with no usage to show -- no pod yet, or no metrics on its cluster --
// still has the limits it is set to, and those are shown. It used to say
// "Resources —" while 1536Mi and one CPU were set further down the page. The
// note next to them stays generic: a raw "no pod found" or a crashloop belongs
// in the activity log.
function StatsPanel({ stats, history, phase, limits }: { stats: ServerStats | null; history: Sample[]; phase: string; limits?: { memory?: string; cpu?: string } }) {
  const { t } = useT();
  if (!stats || stats.available === false) {
    const mem = parseMemBytes(limits?.memory);
    const cpu = parseCpuMillis(limits?.cpu);
    const set = [mem ? formatMem(mem) : "", cpu ? `${formatCores(cpu)} ${t("cores")}` : ""].filter(Boolean).join(" · ");
    return (
      <div className="kv">
        <span className="k">{t("Resources")}</span>
        <span>
          {set || t("no limit")}{" "}
          <span className="muted">— {OFFLINE_PHASES.includes(phase) ? t("not running") : t("usage unavailable")}</span>
        </span>
      </div>
    );
  }
  // Derive network rates from successive cumulative counters. Only rate a pair
  // when both samples carry counters (a gap from an intermittent exec failure
  // would otherwise read as a huge spike on recovery); a counter reset from a
  // pod restart shows as a negative delta, clamped to 0.
  const rxRate: number[] = [];
  const txRate: number[] = [];
  for (let i = 1; i < history.length; i++) {
    const a = history[i - 1];
    const b = history[i];
    if (a.rx === undefined || b.rx === undefined || a.tx === undefined || b.tx === undefined) continue;
    const dt = (b.t - a.t) / 1000;
    if (dt <= 0) continue;
    const drx = b.rx - a.rx;
    const dtx = b.tx - a.tx;
    rxRate.push(drx >= 0 ? drx / dt : 0);
    txRate.push(dtx >= 0 ? dtx / dt : 0);
  }
  const hasNet = history.some((s) => s.rx !== undefined);
  // Show CPU in cores (millicores aren't meaningful to most users) and, when a
  // limit is set, usage vs. limit with a percentage — like the memory and disk
  // readouts.
  const cpuLimM = parseCpuMillis(stats.cpuLimit);
  const cpuUsed = stats.cpuMillicores ?? 0;
  const cpuVal = cpuLimM
    ? `${formatCores(cpuUsed)} / ${formatCores(cpuLimM)} ${t("cores")} (${Math.min(100, Math.round((cpuUsed / cpuLimM) * 100))}%)`
    : `${formatCores(cpuUsed)} ${t("cores")}`;
  const memLimB = parseMemBytes(stats.memoryLimit);
  const memUsed = stats.memoryBytes ?? 0;
  const memVal = memLimB
    ? `${formatMem(memUsed)} / ${formatMem(memLimB)} (${Math.min(100, Math.round((memUsed / memLimB) * 100))}%)`
    : formatMem(memUsed);
  return (
    <div className="charts">
      <Chart
        label={t("CPU")}
        value={cpuVal}
        points={history.map((s) => s.cpu)}
        color="var(--accent)"
      />
      <Chart
        label={t("Memory")}
        value={memVal}
        points={history.map((s) => s.mem)}
        color="var(--accent)"
      />
      {hasNet && <Chart label={t("Net in")} value={formatRate(rxRate[rxRate.length - 1] ?? 0)} points={rxRate} color="var(--accent)" />}
      {hasNet && <Chart label={t("Net out")} value={formatRate(txRate[txRate.length - 1] ?? 0)} points={txRate} color="var(--accent)" />}
      {stats.diskTotalBytes ? <DiskBar used={stats.diskUsedBytes ?? 0} total={stats.diskTotalBytes} /> : null}
    </div>
  );
}

// The sections of a server's page, one tab each.
type ServerTab = "console" | "files" | "backups" | "schedules" | "databases" | "access" | "settings" | "activity";

export function ServerDetail({ id, tab, user, onBack, onDirtyChange }: { id: number; tab?: string; user: User; onBack: () => void; onDirtyChange: (dirty: boolean) => void }) {
  const { t } = useT();
  const [srv, setSrv] = useState<Server | null>(null);
  const [clusters, setClusters] = useState<Cluster[]>([]);
  const [stats, setStats] = useState<ServerStats | null>(null);
  const [history, setHistory] = useState<Sample[]>([]);
  const [error, setError] = useState<unknown>(null);
  // The last poll that failed, cleared by the next one that answers. Apart from
  // error, which a refused action leaves until the next action.
  const [unread, setUnread] = useState<unknown>(null);
  const [notice, setNotice] = useState("");
  const [busy, setBusy] = useState("");
  const [idleDraft, setIdleDraft] = useState<string | null>(null);
  const [perAddressDraft, setPerAddressDraft] = useState<string | null>(null);
  const [wakesDraft, setWakesDraft] = useState<string | null>(null);
  const [hibBusy, setHibBusy] = useState(false);
  const hibSaving = useRef(false);
  const hibRevision = useRef(0);
  // Whether only a Minecraft login wakes this server (see the hibernation hint).
  const [mcWake, setMcWake] = useState(false);
  const [fileDirty, setFileDirty] = useState(false);
  const [scheduleDirty, setScheduleDirty] = useState(false);
  const [visitedTabs, setVisitedTabs] = useState(() => new Set([tab]));
  useEffect(() => {
    if (tab === "files" || tab === "schedules") {
      setVisitedTabs((seen) => seen.has(tab) ? seen : new Set([...seen, tab]));
    }
  }, [tab]);
  useEffect(() => {
    onDirtyChange(fileDirty || scheduleDirty);
    return () => onDirtyChange(false);
  }, [fileDirty, scheduleDirty, onDirtyChange]);

  useEffect(() => {
    if (!srv?.templateId) return;
    api
      .templates()
      .then((ts) => {
        const tmpl = ts.find((x) => x.id === srv.templateId);
        setMcWake(!!tmpl && wakesOnMinecraftLogin(tmpl));
      })
      .catch(() => {});
  }, [srv?.templateId]);

  useEffect(() => {
    let active = true;
    setHistory([]); // fresh buffer per server
    const load = async () => {
      let phase = "";
      try {
        const revision = hibRevision.current;
        const s = await api.server(id);
        if (!active) return;
        setUnread(null);
        // A poll begun before a policy save must not put its old value back.
        if (revision === hibRevision.current && !hibSaving.current) setSrv(s);
        phase = s.status?.phase ?? "";
      } catch (e) {
        if (active) setUnread(e);
      }
      // No pod when the server is offline: skip the stats call entirely (avoids a
      // pointless "no pod found" every poll) and clear the panel.
      if (OFFLINE_PHASES.includes(phase)) {
        if (active) setStats(null);
        return;
      }
      try {
        const st = await api.stats(id);
        if (active) {
          setStats(st);
          if (st.available !== false) {
            setHistory((h) =>
              [...h, { t: Date.now(), cpu: st.cpuMillicores ?? 0, mem: st.memoryBytes ?? 0, rx: st.rxBytes, tx: st.txBytes }].slice(-MAX_SAMPLES),
            );
          }
        }
      } catch {
        // A running server whose metrics are momentarily unavailable: leave the
        // panel to show a soft note rather than a raw error.
        if (active) setStats(null);
      }
    };
    load();
    api.clusters().then((cs) => active && setClusters(cs)).catch(() => {});
    const timer = setInterval(load, 4000);
    return () => {
      active = false;
      clearInterval(timer);
    };
  }, [id]);

  const clusterName = (cid?: number) => clusters.find((c) => c.id === cid)?.name;

  // saveHib patches the hibernation policy while preserving the unspecified
  // fields (so toggling one control never silently clears the others).
  async function saveHib(patch: Partial<NonNullable<Server["hibernation"]>>) {
    if (hibSaving.current) return;
    hibSaving.current = true;
    hibRevision.current++;
    setHibBusy(true);
    setError("");
    const cur = srv?.hibernation;
    try {
      const saved = await api.setHibernation(id, {
        enabled: cur?.enabled ?? false,
        idleMinutes: cur?.idleMinutes || 15,
        wakeOnConnect: cur?.wakeOnConnect ?? false,
        proxy: cur?.proxy ?? false,
        maxPerAddress: cur?.maxPerAddress ?? 0,
        wakesPerAddress: cur?.wakesPerAddress ?? 0,
        proxyProtocol: cur?.proxyProtocol ?? false,
        ...patch,
      });
      hibRevision.current++;
      setSrv(saved);
      if (patch.idleMinutes !== undefined) setIdleDraft(null);
      if (patch.maxPerAddress !== undefined) setPerAddressDraft(null);
      if (patch.wakesPerAddress !== undefined) setWakesDraft(null);
    } catch (err) {
      setError(err);
    } finally {
      hibSaving.current = false;
      setHibBusy(false);
    }
  }

  async function changeExpose(type: ExposeType) {
    setError("");
    try {
      setSrv(await api.setExpose(id, { type }));
    } catch (e) {
      setError(e);
    }
  }

  async function suspend(want: boolean) {
    setError("");
    try {
      await (want ? api.suspend(id) : api.unsuspend(id));
      setSrv(await api.server(id));
    } catch (e) {
      setError(e);
    }
  }

  async function transfer(targetCluster: number) {
    const name = clusters.find((c) => c.id === targetCluster)?.name || `cluster ${targetCluster}`;
    if (
      !window.confirm(
        t(
          "Transfer this server to {name}?\n\nIt will be stopped, its data backed up and restored on the destination, then the source removed. This can take a while.",
          { name },
        ),
      )
    )
      return;
    setError("");
    try {
      await api.transferServer(id, targetCluster);
      setSrv(await api.server(id));
    } catch (e) {
      setError(e);
    }
  }

  // A server an administrator suspended is frozen for everyone else: they may
  // look at it, and the API refuses the rest.
  // A transfer sets the state aside, not the suspension.
  const suspended = !!srv && (srv.desiredState === "Suspended" || srv.transfer?.prevState === "Suspended");
  const frozen = suspended && !hasAdminPerm(user, "servers");
  // What this user may do here, as the API decides it: the page used to be the
  // owner's for everyone, hiding the files from a subuser given them and
  // showing power buttons to one without power.
  const may = (perm: string) => !!srv && !frozen && (srv.myPermissions ?? []).includes(perm);
  // Each address with the port it reaches: what a box's port forwarding needs.
  const endpoints = srv ? endpointLines(srv.status) : [];
  const primaryPort = endpoints.find((e) => e.primary && e.address === srv?.status.address);
  // Who has access, and what the server is (its template), are the owner's
  // business, or an administrator's.
  const isOwnerOrAdmin = !!srv && !frozen && (hasAdminPerm(user, "servers") || srv.ownerId === user.id);
  const transferring = !!srv?.transfer;
  const hasPorts = !!srv?.ports && srv.ports.length > 0;
  // TCP-only servers can use the lightweight wake-on-connect; UDP needs the proxy.
  const tcpOnly = hasPorts && srv!.ports!.every((p) => p.protocol.toUpperCase() !== "UDP");

  const powerNotice: Record<PowerAction, string> = {
    start: "Start requested — the server is spinning up.",
    stop: "Stop requested — the server is shutting down gracefully.",
    restart: "Restart requested — the game gets its stop command, and starts again once it is down.",
    kill: "Kill requested — forcing the pod to stop immediately.",
  };

  async function power(action: PowerAction) {
    setBusy(action);
    setError("");
    setNotice("");
    try {
      await api.power(id, action);
      setSrv(await api.server(id));
      setNotice(t(powerNotice[action]));
      window.setTimeout(() => setNotice(""), 6000);
    } catch (e) {
      setError(e);
    } finally {
      setBusy("");
    }
  }

  async function remove() {
    if (
      !window.confirm(
        t("Delete this server? Its pod, service, config, data volume and every backup snapshot it owns are permanently removed. This cannot be undone."),
      )
    )
      return;
    try {
      await api.deleteServer(id);
      onBack();
    } catch (e) {
      setError(e);
    }
  }

  if (!srv) {
    return (
      <div className="card">
        <button onClick={onBack}>← {t("Back")}</button>
        {!!(error || unread) && <div className="error" role="alert">{errorMessage(error || unread, t)}</div>}
        {!error && !unread && <p className="muted">{t("Loading…")}</p>}
      </div>
    );
  }

  const phase = srv.status?.phase ?? "";
  const running = srv.desiredState === "Running";
  // The page is in tabs, the console first: it is what a server is opened for,
  // and it used to come last, below everything else on a page 7,000 to 10,000
  // pixels high. Each tab has its own address, so a reload stays on it.
  const tabs: { key: ServerTab; label: string }[] = [];
  if (!frozen) tabs.push({ key: "console", label: t("Console") });
  if (may("files")) tabs.push({ key: "files", label: t("Files") });
  tabs.push({ key: "backups", label: t("Backups") }, { key: "schedules", label: t("Schedules") });
  if (may("databases")) tabs.push({ key: "databases", label: t("Databases") });
  if (isOwnerOrAdmin) tabs.push({ key: "access", label: t("Access") });
  tabs.push({ key: "settings", label: t("Settings") }, { key: "activity", label: t("Activity") });
  // An address for a tab this user does not have lands on the first one.
  const current = tabs.find((x) => x.key === tab)?.key ?? tabs[0].key;
  const wakesValid = wakesDraft !== null && wakesDraft !== "" && Number.isSafeInteger(Number(wakesDraft)) && Number(wakesDraft) >= 0 && Number(wakesDraft) <= MAX_WAKES_PER_ADDRESS;
  // While it installs, or once the install failed, the setup log is what
  // explains the server; the console has nothing to say yet.
  const setupFirst = phase === "Installing" || phase === "Error";

  return (
    <>
      <div className="card">
        <button onClick={onBack}>← {t("Back")}</button>
        <h2 style={{ marginTop: 12 }}>
          {srv.displayName}{" "}
          <span className={`badge ${srv.status.phase}`}>{t(srv.status.phase)}</span>
        </h2>
        {frozen && (
          <div className="notice warn">
            {t("An administrator has suspended this server. You can look at it, but it cannot be started, changed or deleted until the suspension is lifted.")}
          </div>
        )}
        {srv.status.address && (
          <div className="kv">
            <span className="k">{t("Connect")}</span>
            <span>
              <code>{srv.status.address}</code>
              {primaryPort && (
                <span className="muted"> {t("port {port}", { port: `${primaryPort.port}/${primaryPort.protocols.join("+")}` })}</span>
              )}
            </span>
          </div>
        )}
        {srv.status.message && (
          <div className="kv">
            <span className="k">{t("Message")}</span>
            <span>{noteText(t, srv.status.message, srv.status.notes)}</span>
          </div>
        )}
        {srv.status.crashLog && (
          <div className="kv">
            <span className="k">{t("Its log ends with")}</span>
            <code>{srv.status.crashLog}</code>
          </div>
        )}
        {srv.transfer && (
          <div className="notice" style={{ marginTop: 12 }}>
            {t("Transferring to {cluster} ({phase})… power and edits are paused until it finishes.", {
              cluster: clusters.find((c) => c.id === srv.transfer!.targetCluster)?.name || `cluster ${srv.transfer.targetCluster}`,
              phase: srv.transfer.phase === "Committing" ? t("Finalizing") : srv.transfer.phase,
            })}{" "}
            {/* Cancellation closes before source deletion begins. */}
            {srv.transfer.cancelled ? (
              <span className="muted">{t("Cancelling…")}</span>
            ) : (
              hasAdminPerm(user, "servers") && srv.transfer.phase !== "Committing" && (
                <button
                  type="button"
                  onClick={async () => {
                    try {
                      await api.cancelTransfer(id);
                      setSrv(await api.server(id));
                    } catch (e) {
                      setError(e);
                    }
                  }}
                >
                  {t("Cancel transfer")}
                </button>
              )
            )}
          </div>
        )}
        <div className="row" style={{ marginTop: 12 }}>
          {may("power") && (
            <>
              {/* Each action is offered when it does something: Start was
                  live next to a server already running. */}
              <button className="primary" disabled={busy !== "" || transferring || (running && !srv.hibernated)} onClick={() => power("start")}>
                {busy === "start" ? t("Starting…") : t("Start")}
              </button>
              <button disabled={busy !== "" || transferring || !running} onClick={() => power("stop")}>
                {busy === "stop" ? t("Stopping…") : t("Stop")}
              </button>
              <button disabled={busy !== "" || transferring || !running || !!srv.hibernated} onClick={() => power("restart")}>
                {busy === "restart" ? t("Restarting…") : t("Restart")}
              </button>
              <button className="danger" disabled={busy !== "" || transferring || OFFLINE_PHASES.includes(phase)} onClick={() => power("kill")}>
                {busy === "kill" ? t("Killing…") : t("Kill")}
              </button>
              {srv.hibernated && (
                <button className="primary" disabled={busy !== "" || transferring} onClick={() => power("start")}>{t("Wake")}</button>
              )}
            </>
          )}
          {hasAdminPerm(user, "servers") && (
            <>
              <div className="spacer" />
              {srv.desiredState === "Suspended" ? (
                <button onClick={() => suspend(false)}>{t("Unsuspend")}</button>
              ) : (
                <button className="danger" disabled={transferring} onClick={() => suspend(true)}>{t("Suspend")}</button>
              )}
            </>
          )}
        </div>
        {notice && <div className="notice">{notice}</div>}
        {!!(error || unread) && <div className="error" role="alert">{errorMessage(error || unread, t)}</div>}
      </div>

      <nav className="tabs" aria-label={t("Server sections")}>
        {tabs.map((x) => (
          <a key={x.key} href={`#/servers/${id}/${x.key}`} aria-current={x.key === current ? "page" : undefined}>
            {x.label}
          </a>
        ))}
      </nav>

      {/* The console stays mounted behind the other tabs: coming back to it
          finds the same session and scrollback, not a reconnect. */}
      {!frozen && (
        <div hidden={current !== "console"}>
          {may("console") && setupFirst && <SetupLog id={id} phase={phase} />}
          <div className="card">
            {may("console") ? (
              <Console id={id} phase={phase} visible={current === "console"} />
            ) : (
              <p className="muted">{t("You were not given this server's console.")}</p>
            )}
          </div>
          <div className="card">
            <StatsPanel stats={stats} history={history} phase={phase} limits={srv.resources} />
          </div>
          {may("console") && !setupFirst && <SetupLog id={id} phase={phase} />}
        </div>
      )}
      {may("files") && (current === "files" || visitedTabs.has("files")) && (
        <div hidden={current !== "files"}>
          <Files id={id} offline={["Stopped", "Suspended", "Hibernated"].includes(phase)} visible={current === "files"} onDirtyChange={setFileDirty} />
          <SFTPCard id={id} initialEnabled={!!srv.sftp?.enabled} username={user.username} canToggle={may("settings")} />
        </div>
      )}
      {current === "backups" && <Backups id={id} readOnly={!may("backups")} canDatabases={may("databases")} />}
      {(current === "schedules" || visitedTabs.has("schedules")) && (
        <div hidden={current !== "schedules"}>
          <Schedules id={id} readOnly={!may("schedules")} canSetRetention={hasAdminPerm(user, "servers")} visible={current === "schedules"} onDirtyChange={setScheduleDirty} />
        </div>
      )}
      {current === "databases" && <Databases serverId={id} canImport={may("files")} />}
      {current === "access" && <Access id={id} />}
      {current === "settings" && (
        <>
          <div className="card">
            <h2>{t("Deployment")}</h2>
            <div className="kv">
              <span className="k">{t("Desired state")}</span>
              <span>{t(srv.desiredState)}</span>
            </div>
            <div className="kv">
              <span className="k">{t("Image")}</span>
              <span>{srv.image}</span>
            </div>
            <div className="kv">
              <span className="k">{t("Namespace")}</span>
              <span>{srv.namespace}</span>
            </div>
            {clusterName(srv.clusterId) && (
              <div className="kv">
                <span className="k">{t("Cluster")}</span>
                <span>{clusterName(srv.clusterId)}</span>
              </div>
            )}
            <div className="kv">
              <span className="k">{t("Endpoints")}</span>
              {endpoints.length > 0 ? (
                <span>
                  {endpoints.map((e) => (
                    <div key={`${e.port}-${e.address}`}>
                      {e.port}/{e.protocols.join("+")} → <code>{e.address}</code>
                      {e.primary && endpoints.length > 1 && <span className="muted"> · {t("primary")}</span>}
                    </div>
                  ))}
                </span>
              ) : (
                <span>{(srv.status.endpoints || []).join(", ") || "—"}</span>
              )}
            </div>
            {hasPorts && (
              <div className="kv">
                <span className="k">{t("Exposure")}</span>
                <span>
                  <select aria-label={t("Exposure")}
                    value={srv.expose?.type || "ClusterIP"}
                    disabled={!may("settings")}
                    onChange={(e) => changeExpose(e.target.value as ExposeType)}
                  >
                    <option value="ClusterIP">ClusterIP</option>
                    <option value="NodePort">NodePort</option>
                    {(hasAdminPerm(user, "servers") || srv.expose?.type === "LoadBalancer") && (
                      <option value="LoadBalancer">LoadBalancer</option>
                    )}
                  </select>
                </span>
              </div>
            )}
            {hasPorts && hasAdminPerm(user, "servers") && <ExposeAdmin server={srv} onSaved={setSrv} />}
            {hasAdminPerm(user, "servers") && clusters.length > 1 && !srv.transfer && (
              <div className="kv">
                <span className="k">{t("Transfer")}</span>
                <span>
                  <select aria-label={t("Transfer")}
                    defaultValue=""
                    onChange={(e) => { const v = Number(e.target.value); e.currentTarget.value = ""; if (v) transfer(v); }}
                  >
                    <option value="">{t("move to another cluster…")}</option>
                    {clusters.filter((c) => c.id !== (srv.clusterId || 0)).map((c) => (
                      <option key={c.id} value={c.id}>{c.name}</option>
                    ))}
                  </select>
                </span>
              </div>
            )}
            {may("settings") && hasPorts && (
              <div className="kv">
                <span className="k">{t("Hibernation")}</span>
                <span>
                  <label className="row" style={{ width: "auto" }}>
                    <input
                      type="checkbox"
                      style={{ width: "auto" }}
                      checked={!!srv.hibernation?.enabled}
                      disabled={hibBusy}
                      onChange={(e) => saveHib(e.target.checked ? { enabled: true } : { enabled: false, proxyProtocol: false })}
                    />
                    &nbsp;{t("auto-sleep when idle after")}&nbsp;
                  </label>
                  <form className="row" onSubmit={(e) => {
                    e.preventDefault();
                    const minutes = Number(idleDraft);
                    if (idleDraft !== null && Number.isSafeInteger(minutes) && minutes >= 1) {
                      void saveHib({ idleMinutes: minutes });
                    }
                  }}>
                    <input
                      type="number"
                      min={1}
                      step={1}
                      required
                      aria-label={t("Idle timeout (minutes)")}
                      style={{ width: 90 }}
                      value={idleDraft ?? String(srv.hibernation?.idleMinutes || 15)}
                      onChange={(e) => setIdleDraft(e.target.value)}
                      disabled={hibBusy}
                    />
                    <span>{t("min")}</span>
                    <button disabled={hibBusy || idleDraft === null || !Number.isSafeInteger(Number(idleDraft)) || Number(idleDraft) < 1}>
                      {hibBusy ? t("Saving…") : t("Save")}
                    </button>
                  </form>
                  {srv.hibernation?.enabled && (
                    <>
                      {tcpOnly && (
                        <label className="row" style={{ width: "auto", marginTop: 4 }}>
                          <input
                            type="checkbox"
                            style={{ width: "auto" }}
                            checked={!!srv.hibernation?.wakeOnConnect && !srv.hibernation?.proxy}
                            disabled={hibBusy || !!srv.hibernation?.proxy}
                            onChange={(e) => saveHib({ wakeOnConnect: e.target.checked })}
                          />
                          &nbsp;{t("wake when a player connects (TCP)")}
                        </label>
                      )}
                      <label className="row" style={{ width: "auto", marginTop: 4 }}>
                        <input
                          type="checkbox"
                          style={{ width: "auto" }}
                          checked={!!srv.hibernation?.proxy}
                          disabled={hibBusy}
                          onChange={(e) => saveHib(e.target.checked ? { proxy: true } : { proxy: false, proxyProtocol: false })}
                        />
                        &nbsp;{t("transparent proxy (TCP+UDP, no reconnect)")}
                      </label>
                      {srv.hibernation?.proxy && (
                        <>
                          <label className="row" style={{ width: "auto", marginTop: 4 }}>
                            <input
                              type="checkbox"
                              style={{ width: "auto" }}
                              checked={!!srv.hibernation?.proxyProtocol}
                              disabled={hibBusy}
                              onChange={(e) => saveHib({ proxyProtocol: e.target.checked })}
                            />
                            &nbsp;{t("pass the player's address to the game (PROXY protocol)")}
                          </label>
                          <div className={srv.hibernation?.proxyProtocol ? "muted" : "error"} style={{ fontSize: 12, marginTop: 4 }}>
                            {srv.hibernation?.proxyProtocol
                              ? t("The game must be set to expect it, or it refuses every player: Paper's proxies.proxy-protocol, Velocity's haproxy-protocol, BungeeCord's proxy_protocol. It is sent on a Minecraft server's game port, and on every TCP port of other games, which only the proxy reaches then. Turn the game's setting off before the proxy or sleeping: players would reach the game themselves, and it would take any address they claim.")
                              : t("The game sees every player with the proxy's address: its IP bans and per-address limits, such as Paper's connection throttle, apply to all players at once. Pass the player's address if the game can read it.")}
                          </div>
                        </>
                      )}
                      {!tcpOnly && !srv.hibernation?.proxy && (
                        <div className="error" style={{ fontSize: 12 }}>
                          {t("UDP servers need the transparent proxy to auto-sleep.")}
                        </div>
                      )}
                      {mcWake && (srv.hibernation?.wakeOnConnect || srv.hibernation?.proxy) && (
                        <div className="muted" style={{ fontSize: 12, marginTop: 4 }}>
                          {t("Only a player joining wakes it: the server list shows it asleep, and port scanners are ignored.")}
                        </div>
                      )}
                      {!mcWake && (srv.hibernation?.wakeOnConnect || srv.hibernation?.proxy) && (
                        <div className="muted" style={{ fontSize: 12, marginTop: 4 }}>
                          {t("Port scans and server-list queries do not wake it; any other connection to its ports does.")}
                        </div>
                      )}
                      {(srv.hibernation?.wakeOnConnect || srv.hibernation?.proxy) && (
                        <details style={{ marginTop: 6 }}>
                          <summary className="muted">{t("Limits per address")}</summary>
                          {srv.hibernation?.proxy && (
                            <>
                              <form className="row" style={{ marginTop: 4 }} onSubmit={(e) => {
                                e.preventDefault();
                                const n = Number(perAddressDraft);
                                if (perAddressDraft !== null && Number.isSafeInteger(n) && n >= 1 && n <= PROXY_MAX_PER_ADDRESS) {
                                  void saveHib({ maxPerAddress: n });
                                }
                              }}>
                                <span>{t("connections allowed per address")}</span>
                                <input
                                  type="number"
                                  min={1}
                                  max={PROXY_MAX_PER_ADDRESS}
                                  step={1}
                                  required
                                  aria-label={t("Connections allowed per address")}
                                  style={{ width: 90 }}
                                  value={perAddressDraft ?? String(srv.hibernation?.maxPerAddress || PROXY_MAX_PER_ADDRESS)}
                                  onChange={(e) => setPerAddressDraft(e.target.value)}
                                  disabled={hibBusy}
                                />
                                <button disabled={hibBusy || perAddressDraft === null || !Number.isSafeInteger(Number(perAddressDraft)) || Number(perAddressDraft) < 1 || Number(perAddressDraft) > PROXY_MAX_PER_ADDRESS}>
                                  {hibBusy ? t("Saving…") : t("Save")}
                                </button>
                              </form>
                              <div className="muted" style={{ fontSize: 12, marginTop: 4 }}>
                                {t("Players behind a Velocity or BungeeCord proxy, a NAT or a DDoS filter all reach the server from one address, so leave this high. Lower it to stop one address from taking every connection the proxy can hold ({max}).", { max: PROXY_MAX_PER_ADDRESS })}
                              </div>
                            </>
                          )}
                          <form className="row" style={{ marginTop: 4 }} onSubmit={(e) => {
                            e.preventDefault();
                            if (wakesValid) void saveHib({ wakesPerAddress: Number(wakesDraft) });
                          }}>
                            <span>{t("wakes an hour per address (0: no limit)")}</span>
                            <input
                              type="number"
                              min={0}
                              max={MAX_WAKES_PER_ADDRESS}
                              step={1}
                              required
                              aria-label={t("Wakes an hour per address (0: no limit)")}
                              style={{ width: 90 }}
                              value={wakesDraft ?? String(srv.hibernation?.wakesPerAddress ?? 0)}
                              onChange={(e) => setWakesDraft(e.target.value)}
                              disabled={hibBusy}
                            />
                            <button disabled={hibBusy || !wakesValid}>
                              {hibBusy ? t("Saving…") : t("Save")}
                            </button>
                          </form>
                          <div className="muted" style={{ fontSize: 12, marginTop: 4 }}>
                            {t("Stops one address from waking the server over and over. Leave 0 if players reach it through a Velocity or BungeeCord proxy, a NAT, or a cluster that hides their address: they would all share the count. TCP only: the address of a UDP packet can be forged.")}
                          </div>
                        </details>
                      )}
                    </>
                  )}
                </span>
              </div>
            )}
          </div>
          {may("settings") && (
            <ServerSettings server={srv} onSaved={setSrv} canSwitchTemplate={isOwnerOrAdmin} canEditStartup={hasAdminPerm(user, "servers")} />
          )}
          {may("settings") && <Notifications serverId={id} />}
          {may("delete") && (
            <div className="card">
              <h2>{t("Delete this server")}</h2>
              <p className="muted">{t("Its data volume and every backup snapshot it owns go with it. This cannot be undone.")}</p>
              <button className="danger" onClick={remove}>
                {t("Delete")}
              </button>
            </div>
          )}
        </>
      )}
      {current === "activity" && <ServerActivity id={id} slug={srv.slug} />}
    </>
  );
}

// SetupLog shows what the install script and the config render wrote. It is the
// answer to "why won't this server start": an egg whose install fails leaves the
// pod in Init:Error, and the reason is only ever in that container's log. Opened
// by default while installing or after a failure, collapsed otherwise.
function SetupLog({ id, phase }: { id: number; phase: string }) {
  const { t, dt } = useT();
  const [log, setLog] = useState<InstallLog | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);
  const relevant = phase === "Installing" || phase === "Error";

  async function load() {
    setBusy(true);
    setError("");
    try {
      setLog(await api.installLog(id));
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  }

  // Load without being asked when the phase says something went wrong, and keep
  // polling while it is still installing so a long modpack shows progress.
  useEffect(() => {
    if (!relevant) return;
    load();
    if (phase !== "Installing") return;
    const h = setInterval(load, 5000);
    return () => clearInterval(h);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [id, phase, relevant]);

  // Every step the pod actually has is shown, with or without output: a step
  // that failed to start wrote nothing, and hiding it was how this panel came to
  // claim there was no install step while one was sitting there failing.
  const steps = log?.steps ?? [];
  return (
    <div className="card">
      <Collapsible title={t("Setup log")} defaultOpen={relevant} onOpen={load}>
        <p className="muted">
          {t("Output of the install script and the config render. A server stuck on Installing, or in Error, explains itself here.")}
        </p>
        <button type="button" onClick={load} disabled={busy}>
          {busy ? t("Loading…") : t("Refresh")}
        </button>
        {!!error && <p className="error" role="alert">{errorMessage(error, t)}</p>}
        {log && steps.length === 0 && !log.last && !error && (
          <p className="muted">{t("This template has no install step.")}</p>
        )}
        {steps.map((st) => (
          <div key={st.step}>
            <h4>
              {st.step}{" "}
              {st.state && <span className="muted">— {installState(st.state, t)}</span>}
            </h4>
            {st.message && <p className="error">{st.message}</p>}
            {(st.log ?? "").trim() !== "" ? (
              <pre className="log">{st.log}</pre>
            ) : (
              <p className="muted">
                {st.error
                  ? t("No output: {reason}", { reason: st.error })
                  : t("This step produced no output.")}
              </p>
            )}
          </div>
        ))}
        {log?.last && (
          <div>
            <h4>
              {t("Last install, {date}", { date: dt(log.last.endedAt) })}{" "}
              <span className="muted">— {installState(log.last.state, t)}</span>
            </h4>
            {log.last.message && <p className="error">{log.last.message}</p>}
            {log.last.log.trim() !== "" ? <pre className="log">{log.last.log}</pre> : <p className="muted">{t("This step produced no output.")}</p>}
          </div>
        )}
      </Collapsible>
    </div>
  );
}

// canToggle: turning SFTP on or off is a setting of the server; reaching its
// files over SFTP comes with the files.
function SFTPCard({ id, initialEnabled, username, canToggle }: { id: number; initialEnabled: boolean; username: string; canToggle: boolean }) {
  const { t } = useT();
  const [enabled, setEnabled] = useState(initialEnabled);
  const [port, setPort] = useState(0);
  const [host, setHost] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);

  async function refresh() {
    try {
      const info = await api.sftpInfo(id);
      setEnabled(info.enabled);
      setPort(info.port);
      setHost(info.host);
    } catch (e) {
      setError(e);
    }
  }
  useEffect(() => {
    if (initialEnabled) refresh();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // While SFTP is enabled but the node port hasn't been allocated yet, poll for
  // it so the connection details appear on their own — no manual refresh needed.
  useEffect(() => {
    if (!enabled || port > 0) return;
    let tries = 0;
    const iv = setInterval(() => {
      if (tries++ >= 20) {
        clearInterval(iv);
        return;
      }
      refresh();
    }, 2000);
    return () => clearInterval(iv);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [enabled, port]);

  async function toggle() {
    setBusy(true);
    setError("");
    try {
      const next = !enabled;
      await api.setSFTP(id, next);
      setEnabled(next);
      // The controller frees the node port on disable and draws a fresh one on
      // enable, so the port we are showing is stale either way: clear it and let
      // the poll above pick up whatever the new service ends up with.
      setPort(0);
      setHost("");
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="card">
      <h2>SFTP</h2>
      <p className="muted">
        {t("Access this server's files over SFTP using an SSH key from your Account → SSH keys, whether the server is running or not.")}
      </p>
      <label className="row">
        <input type="checkbox" style={{ width: "auto" }} checked={enabled} disabled={busy || !canToggle} onChange={toggle} />
        &nbsp;{t("Enable SFTP")}
      </label>
      {enabled && (
        <div style={{ marginTop: 8 }}>
          <div className="kv"><span className="k">{t("Port")}</span><span>{port > 0 ? port : t("provisioning…")}</span></div>
          <div className="kv"><span className="k">{t("Username")}</span><span>{username}</span></div>
          {port > 0 && (
            <div className="kv">
              <span className="k">{t("Connect")}</span>
              <code>sftp -P {port} {username}@{host || <>&lt;node-ip&gt;</>}</code>
            </div>
          )}
        </div>
      )}
      {!!error && <div className="error" role="alert">{errorMessage(error, t)}</div>}
    </div>
  );
}

// joinEntries puts the newest page on top of the entries already read. A page
// that shares none of them may have left some out in between: the list begins
// again from it, and "Load older" fetches the rest.
function joinEntries(had: EventEntry[], page: EventEntry[]): EventEntry[] {
  const last = page[page.length - 1];
  if (!last) return had;
  const at = had.findIndex((e) => e.id === last.id);
  return at < 0 ? page : [...page, ...had.slice(at + 1)];
}

// ServerActivity is the per-server timeline. It reads the events feed (a superset
// of the audit log: every audited action emits an event, plus the controller's
// own lifecycle events) so crashes, OOM kills and restarts show up alongside user
// actions — not just in notifications.
function ServerActivity({ id, slug }: { id: number; slug: string }) {
  const { t } = useT();
  // Every entry read so far, newest first; null until the first answer.
  const [entries, setEntries] = useState<EventEntry[] | null>(null);
  const [unread, setUnread] = useState<unknown>(null);
  // The last entry of the whole log, once nothing was found before it.
  const [oldest, setOldest] = useState<number | null>(null);
  const [busy, setBusy] = useState(false);
  // The newest page is polled and joined to what is already there: an entry it
  // no longer holds stays, whether or not older pages were asked for.
  useEffect(() => {
    let active = true;
    const load = async () => {
      try {
        const page = await api.serverEvents(id);
        if (!active) return;
        setEntries((had) => joinEntries(had ?? [], page));
        setUnread(null);
      } catch (e) {
        if (active) setUnread(e);
      }
    };
    load();
    const iv = setInterval(load, 5000);
    return () => {
      active = false;
      clearInterval(iv);
    };
  }, [id]);
  const shown = entries ?? [];
  const end = shown.length > 0 && shown[shown.length - 1].id === oldest;
  async function more() {
    if (busy || end || shown.length === 0) return;
    setBusy(true);
    const cursor = shown[shown.length - 1].id;
    try {
      const page = await api.serverEvents(id, cursor);
      // The list began again meanwhile (see joinEntries): this page is not what
      // follows it.
      setEntries((had) => (had?.length && had[had.length - 1].id === cursor ? [...had, ...page] : had));
      if (page.length === 0) setOldest(cursor);
    } catch (e) {
      setUnread(e);
    } finally {
      setBusy(false);
    }
  }
  // Event messages are prefixed with the server slug ("slug: …"); drop it in this
  // already server-scoped view.
  // Messages are prefixed with the server slug ("slug: detail"), and an action
  // with no detail records the slug alone. Both are noise in a view that is
  // already scoped to one server.
  const strip = (m: string) => {
    if (!slug) return m;
    if (m.startsWith(slug + ": ")) return m.slice(slug.length + 2);
    return m === slug ? "" : m;
  };
  return (
    <div className="card">
      <Collapsible title={t("Activity")} count={shown.length}>
        {!!unread && <div className="error" role="alert">{errorMessage(unread, t)}</div>}
        {!entries ? (
          !unread && <p className="muted">{t("Loading…")}</p>
        ) : shown.length === 0 ? (
          <p className="muted">{t("No activity yet.")}</p>
        ) : (
          <table>
            <thead><tr><th>{t("When")}</th><th>{t("User")}</th><th>{t("Event")}</th><th>{t("Detail")}</th></tr></thead>
            <tbody>
              {shown.map((e) => (
                <tr key={e.id}>
                  <td>{formatWhen(e.createdAt)}</td>
                  <td>{e.username || t("system")}</td>
                  <td><code>{e.type}</code></td>
                  <td>{noteText(t, strip(e.message), e.notes)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
        {shown.length > 0 && !end && (
          <button type="button" onClick={more} disabled={busy}>
            {busy ? t("Loading…") : t("Load older")}
          </button>
        )}
        {end && shown.length > 0 && <p className="muted">{t("That is the whole log.")}</p>}
      </Collapsible>
    </div>
  );
}
