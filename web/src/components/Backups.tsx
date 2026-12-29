import { useId, FormEvent, useEffect, useState } from "react";
import { api, Backup, BackupConfig, BackupConfigInput, errorMessage } from "../api";
import { useT, formatWhen } from "../i18n";
import { noteText } from "../notes";

// readOnly lists the backups without the means to make, restore or delete one,
// for a server an administrator has suspended. canDatabases: the user may load
// a backup's databases back (the databases permission).
export function Backups({ id, readOnly = false, canDatabases = false }: { id: number; readOnly?: boolean; canDatabases?: boolean }) {
  const { t, tn } = useT();
  const [cfg, setCfg] = useState<BackupConfig | null>(null);
  const [list, setList] = useState<Backup[]>([]);
  const [error, setError] = useState("");
  const [showCfg, setShowCfg] = useState(false);
  const [busy, setBusy] = useState("");
  // The backup about to be restored, asked for confirmation in the page: the
  // choice of its databases does not fit a browser dialog.
  const [restoring, setRestoring] = useState<Backup | null>(null);
  const [withDatabases, setWithDatabases] = useState(true);

  async function load() {
    try {
      const [c, bs] = await Promise.all([api.backupConfig(), api.backups(id)]);
      setCfg(c);
      setList(bs);
      if (!c.configured && c.targetEditable) setShowCfg(true);
    } catch (e) {
      setError(errorMessage(e, t));
    }
  }
  useEffect(() => {
    load();
    const t = setInterval(() => api.backups(id).then(setList).catch(() => {}), 4000);
    return () => clearInterval(t);
  }, [id]);

  async function backupNow() {
    setBusy("backup");
    setError("");
    try {
      await api.createBackup(id);
      await load();
    } catch (e) {
      setError(errorMessage(e, t));
    } finally {
      setBusy("");
    }
  }

  async function restore(b: Backup, databases: boolean) {
    setError("");
    setBusy("restore");
    try {
      await api.restoreBackup(id, b.id, databases);
      setRestoring(null);
      await load();
    } catch (e) {
      setError(errorMessage(e, t));
    } finally {
      setBusy("");
    }
  }

  async function remove(b: Backup) {
    // A succeeded backup owns a snapshot in the repository, and deleting it now
    // really removes that data — say so rather than calling it a "record".
    const msg =
      b.phase === "Pending"
        ? t("Cancel this operation? It has not started yet.")
        : b.direction === "backup" && b.phase === "Succeeded"
          ? t("Delete this backup? Its snapshot is removed from the repository and the data cannot be recovered.")
          : t("Delete this record?");
    if (!window.confirm(msg)) return;
    setError("");
    try {
      await api.deleteBackup(id, b.id);
      await load();
    } catch (e) {
      setError(errorMessage(e, t));
    }
  }

  return (
    <div className="card">
      <div className="row">
        <h3>{t("Backups")}</h3>
        <div className="spacer" />
        {cfg?.editable && (cfg.configured || cfg.targetEditable) && (
          <button onClick={() => setShowCfg((v) => !v)}>{showCfg ? t("Hide target") : t("Backup target")}</button>
        )}
        {!readOnly && (
          <button className="primary" disabled={busy !== "" || !cfg?.configured} onClick={backupNow}>
            {busy === "backup" ? t("Queuing…") : t("Backup now")}
          </button>
        )}
      </div>

      {cfg && !cfg.configured && (
        <p className="muted">
          {cfg.targetEditable
            ? t("No backup target configured yet — set one below to enable backups.")
            : t("Backups are not set up on this panel yet; an administrator has to configure a backup target first.")}
        </p>
      )}

      {cfg?.configured && (
        <p className="muted" style={{ fontSize: 12 }}>
          {t("Paths listed in .quetzalignore, at the root of the server's files, are left out of its backups (one pattern per line, as in a .gitignore). A restore leaves them as they are.")}
        </p>
      )}

      {showCfg && cfg?.editable && <BackupConfigForm cfg={cfg} onSaved={load} />}

      {list.length === 0 ? (
        <p className="muted">{t("No backups yet.")}</p>
      ) : (
        <div className="table-scroll">
          <table>
            <thead>
              <tr><th>#</th><th>{t("Type")}</th><th>{t("Status")}</th><th>{t("Size")}</th><th>{t("When")}</th><th><span className="sr-only">{t("Actions")}</span></th></tr>
            </thead>
            <tbody>
              {list.map((b) => (
                <tr key={b.id}>
                  <td>{b.id}</td>
                  <td>
                    {b.direction === "restore" ? t("Restore") : t("Backup")}{b.direction === "restore" && b.sourceId ? ` ←#${b.sourceId}` : ""}
                    {(b.databases?.length ?? 0) > 0 && (
                      <div className="muted" style={{ fontSize: 11, marginTop: 2 }} title={b.databases!.join(", ")}>
                        {b.direction === "backup"
                          ? tn("+ {n} database", "+ {n} databases", b.databases!.length)
                          : t("+ databases loaded back: {names}", { names: b.databases!.join(", ") })}
                      </div>
                    )}
                    {b.ignored && (
                      <div className="muted" style={{ fontSize: 11, marginTop: 2 }} title={b.ignored}>
                        {t("without the paths of .quetzalignore")}
                      </div>
                    )}
                  </td>
                  <td title={noteText(t, b.message, b.notes)}>
                    <span className={`badge ${phaseClass(b.phase)}`}>{t(b.phase)}</span>
                    {b.message && (
                      <div className={b.phase === "Failed" || b.notes?.[0]?.code === "backup_deletion_failed" ? "error" : "muted"} style={{ fontSize: 11, marginTop: 2, maxWidth: 260 }}>
                        {noteText(t, b.message, b.notes)}
                      </div>
                    )}
                    {b.otherTarget && (
                      <div className="muted" style={{ fontSize: 11, marginTop: 2, maxWidth: 260 }}>
                        {t("Made to a previous backup target: it can't be restored from the current one.")}
                      </div>
                    )}
                  </td>
                  <td>{b.sizeBytes ? fmtBytes(b.sizeBytes) : "—"}</td>
                  <td>{formatWhen(b.createdAt)}</td>
                  <td style={{ whiteSpace: "nowrap" }}>
                    {!readOnly && (
                      <>
                    {b.direction === "backup" && b.phase === "Succeeded" && !b.otherTarget && (
                      <button
                        onClick={() => {
                          setRestoring(b);
                          setWithDatabases(true);
                        }}
                      >
                        {t("Restore")}
                      </button>
                    )}{" "}
                    {/* A running operation owns a Job (and, for a restore, the
                        exclusive write mount); the API refuses to drop it. One
                        still pending has neither, and can be called off. */}
                    <button
                      className="danger"
                      disabled={inFlight(b)}
                      title={inFlight(b) ? t("Wait for this operation to finish.") : ""}
                      onClick={() => remove(b)}
                    >
                      {b.phase === "Deleting" && inFlight(b) ? t("Deleting…") : b.phase === "Pending" ? t("Cancel") : t("Delete")}
                    </button>
                      </>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {restoring && (
        <div className="notice warn" style={{ marginTop: 12 }}>
          <strong>{t("Restore backup #{id}?", { id: restoring.id })}</strong>
          <p style={{ margin: "6px 0" }}>
            {t("Current data will be overwritten by the snapshot. The server must be stopped first (a live restore would corrupt the data), and cannot be started again until the restore has finished or been cancelled.")}
          </p>
          {restoring.ignored && (
            <p className="muted" style={{ margin: "6px 0" }} title={restoring.ignored}>
              {t("This backup left out the paths of .quetzalignore: they stay as they are on the server.")}
            </p>
          )}
          {(restoring.databases?.length ?? 0) > 0 &&
            (canDatabases ? (
              <label className="row" style={{ alignItems: "flex-start" }}>
                <input type="checkbox" style={{ width: "auto" }} checked={withDatabases} onChange={(e) => setWithDatabases(e.target.checked)} />
                &nbsp;{t("Also restore its databases ({names}): each is emptied, then loaded from the backup.", { names: restoring.databases!.join(", ") })}
              </label>
            ) : (
              <p className="muted" style={{ margin: "6px 0" }}>
                {t("Its databases are left as they are: restoring them takes the databases permission.")}
              </p>
            ))}
          <div className="row" style={{ gap: 8, marginTop: 8 }}>
            <button className="danger" disabled={busy !== ""} onClick={() => restore(restoring, canDatabases && withDatabases && (restoring.databases?.length ?? 0) > 0)}>
              {busy === "restore" ? t("Queuing…") : t("Restore")}
            </button>
            <button onClick={() => setRestoring(null)}>{t("Cancel")}</button>
          </div>
        </div>
      )}
      {error && <div className="error" role="alert">{error}</div>}
    </div>
  );
}

function BackupConfigForm({ cfg, onSaved }: { cfg: BackupConfig | null; onSaved: () => void }) {
  const fieldId = useId();
  const { t } = useT();
  const [f, setF] = useState<BackupConfigInput>({
    endpoint: cfg?.endpoint ?? "",
    bucket: cfg?.bucket ?? "",
    prefix: cfg?.prefix ?? "",
    region: cfg?.region ?? "",
    useSSL: cfg?.useSSL ?? true,
    keepLast: cfg?.keepLast ?? 7,
    runnerImage: cfg?.runnerImage ?? "",
  });
  const [error, setError] = useState("");
  const [saved, setSaved] = useState(false);
  const [warning, setWarning] = useState("");
  const [busy, setBusy] = useState(false);
  const readOnly = !cfg?.targetEditable;
  const set = (k: keyof BackupConfigInput, v: string | number | boolean) => setF({ ...f, [k]: v });

  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    setSaved(false);
    setWarning("");
    try {
      const res = await api.setBackupConfig(f);
      setSaved(true);
      setWarning(res?.warning ?? "");
      onSaved();
    } catch (err) {
      setError(errorMessage(err, t));
    } finally {
      setBusy(false);
    }
  }

  return (
    <form onSubmit={submit} style={{ borderBottom: "1px solid var(--line)", paddingBottom: 12, marginBottom: 12 }}>
      {readOnly && <p className="muted">{t("Only a superadmin can change the target. You can change how many snapshots are kept.")}</p>}
      <div className="grid2">
        <div><label htmlFor={`${fieldId}-endpoint`}>{t("S3 endpoint (host:port)")}</label>
          <input id={`${fieldId}-endpoint`} disabled={readOnly} value={f.endpoint} onChange={(e) => set("endpoint", e.target.value)} placeholder="s3.gra.io.cloud.ovh.net" required /></div>
        <div><label htmlFor={`${fieldId}-bucket`}>{t("Bucket")}</label>
          <input id={`${fieldId}-bucket`} disabled={readOnly} value={f.bucket} onChange={(e) => set("bucket", e.target.value)} placeholder="quetzal-backups" required /></div>
      </div>
      <div className="grid2">
        <div><label htmlFor={`${fieldId}-prefix`}>{t("Prefix (optional)")}</label>
          <input id={`${fieldId}-prefix`} disabled={readOnly} value={f.prefix} onChange={(e) => set("prefix", e.target.value)} placeholder="games" /></div>
        <div><label htmlFor={`${fieldId}-region`}>{t("Region (optional)")}</label>
          <input id={`${fieldId}-region`} disabled={readOnly} value={f.region} onChange={(e) => set("region", e.target.value)} placeholder="gra" /></div>
      </div>
      <div className="grid2">
        <div><label htmlFor={`${fieldId}-keep-last`}>{t("Keep last (snapshots)")}</label>
          <input id={`${fieldId}-keep-last`} type="number" min={1} value={f.keepLast} onChange={(e) => set("keepLast", Number(e.target.value))} /></div>
        <div><label htmlFor={`${fieldId}-runner-image`}>{t("Runner image (optional, restic 0.17 or later)")}</label>
          <input id={`${fieldId}-runner-image`} disabled={readOnly} value={f.runnerImage} onChange={(e) => set("runnerImage", e.target.value)} placeholder="restic/restic:0.20.0" /></div>
      </div>
      <label className="row"><input type="checkbox" style={{ width: "auto" }} checked={f.useSSL} disabled={readOnly} onChange={(e) => set("useSSL", e.target.checked)} />&nbsp;{t("Use TLS (https)")}</label>
      <div className="grid2" style={{ marginTop: 8 }}>
        <div><label htmlFor={`${fieldId}-access-key`}>{t("Access key")} {cfg?.hasCredentials ? t("(set — leave blank to keep)") : ""}</label>
          <input id={`${fieldId}-access-key`} disabled={readOnly} value={f.accessKey ?? ""} autoComplete="off" onChange={(e) => set("accessKey", e.target.value)} /></div>
        <div><label htmlFor={`${fieldId}-secret-key`}>{t("Secret key")} {cfg?.hasCredentials ? t("(set — leave blank to keep)") : ""}</label>
          <input id={`${fieldId}-secret-key`} disabled={readOnly} type="password" value={f.secretKey ?? ""} autoComplete="new-password" onChange={(e) => set("secretKey", e.target.value)} /></div>
      </div>
      <label htmlFor={`${fieldId}-repository-password`}>{t("Repository password")} {cfg?.hasPassword ? t("(set — leave blank to keep)") : t("(restic encryption key)")}</label>
      <input id={`${fieldId}-repository-password`} disabled={readOnly} type="password" value={f.repoPassword ?? ""} autoComplete="new-password" onChange={(e) => set("repoPassword", e.target.value)} />
      {error && <div className="error" role="alert">{error}</div>}
      {saved && !warning && <div className="notice">{t("Backup target saved.")}</div>}
      {warning && (
        <div className="notice warn">
          {t("Saved without being checked: the panel could not reach the object store. If the backup jobs cannot reach it either, the first backup will fail.")}
          <div style={{ fontSize: 11, marginTop: 4 }}>{warning}</div>
        </div>
      )}
      <button className="primary" style={{ marginTop: 12 }} disabled={busy}>{busy ? t("Saving…") : t("Save target")}</button>
    </form>
  );
}

// Phases that own a live Job: nothing may be deleted while one is in flight.
// A pending operation has none yet, and is cancelled instead.
const IN_FLIGHT = ["Running", "Deleting"];

// inFlight says whether a record is held by its operation. One left deleting in
// a target the panel no longer uses is not: nothing can delete its snapshot, and
// the record alone goes.
function inFlight(b: Backup): boolean {
  return IN_FLIGHT.includes(b.phase) && !(b.phase === "Deleting" && b.otherTarget);
}

function phaseClass(p: string): string {
  if (p === "Succeeded") return "Running";
  if (p === "Failed") return "Crashed";
  return "Starting";
}

function fmtBytes(n: number): string {
  if (n >= 1 << 30) return `${(n / (1 << 30)).toFixed(2)} GiB`;
  if (n >= 1 << 20) return `${(n / (1 << 20)).toFixed(1)} MiB`;
  if (n >= 1 << 10) return `${(n / (1 << 10)).toFixed(0)} KiB`;
  return `${n} B`;
}
