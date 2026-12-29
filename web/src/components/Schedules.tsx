import { useId, FormEvent, useEffect, useState } from "react";
import { api, browserTimeZone, Schedule, ScheduleAction, ScheduleInput, ScheduleTask, errorMessage } from "../api";
import { useT, formatWhen } from "../i18n";
import { noteText } from "../notes";

// chainOf normalizes a schedule into its task list (legacy single-action
// schedules carry action/payload instead of tasks).
function chainOf(s: Schedule): ScheduleTask[] {
  if (s.tasks && s.tasks.length) return s.tasks;
  if (s.action) return [{ action: s.action, payload: s.payload, timeOffset: 0 }];
  return [];
}

function newTask(): ScheduleTask {
  return { action: "restart", timeOffset: 0 };
}

// readOnly shows the schedules without the means to change them, for a server
// an administrator has suspended. canSetRetention offers a schedule's own backup
// retention, which is an administrator's to give.
export function Schedules({ id, readOnly = false, canSetRetention, visible, onDirtyChange }: { id: number; readOnly?: boolean; canSetRetention: boolean; visible: boolean; onDirtyChange: (dirty: boolean) => void }) {
  const fieldId = useId();
  const { t } = useT();
  const actionLabels: Record<ScheduleAction, string> = {
    start: t("Start"),
    stop: t("Stop"),
    restart: t("Restart"),
    command: t("Command"),
    backup: t("Backup"),
  };
  const [list, setList] = useState<Schedule[]>([]);
  const [error, setError] = useState<unknown>(null);
  // Apart from error, which a refused action leaves until the next one.
  const [unread, setUnread] = useState<unknown>(null);
  const [name, setName] = useState("");
  const [cron, setCron] = useState("0 5 * * *");
  // Prefilled with the reader's zone, so an hour typed here means that hour
  // where they are rather than wherever the control plane runs.
  const [timezone, setTimezone] = useState(browserTimeZone());
  const [tasks, setTasks] = useState<ScheduleTask[]>([newTask()]);
  const [keepLast, setKeepLast] = useState(""); // empty: the panel's retention
  const [busy, setBusy] = useState(false);
  const [dirty, setDirty] = useState(false);
  useEffect(() => {
    onDirtyChange(dirty);
    return () => onDirtyChange(false);
  }, [dirty, onDirtyChange]);

  async function load() {
    try {
      setList(await api.schedules(id));
      setUnread(null);
    } catch (e) {
      setUnread(e);
    }
  }
  useEffect(() => {
    if (!visible) return;
    load();
    const t = setInterval(load, 5000);
    return () => clearInterval(t);
  }, [id, visible]);

  function patchTask(i: number, patch: Partial<ScheduleTask>) {
    setTasks((ts) => ts.map((t, j) => (j === i ? { ...t, ...patch } : t)));
  }
  function addTask() {
    setDirty(true);
    setTasks((ts) => [...ts, newTask()]);
  }
  function removeTask(i: number) {
    setDirty(true);
    setTasks((ts) => (ts.length > 1 ? ts.filter((_, j) => j !== i) : ts));
  }

  const hasBackup = tasks.some((x) => x.action === "backup");

  async function add(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      const clean = tasks.map((t) => ({
        action: t.action,
        payload: t.action === "command" ? t.payload : undefined,
        timeOffset: Number(t.timeOffset) || 0,
        continueOnFailure: t.continueOnFailure || undefined,
      }));
      const body: ScheduleInput = { name, cron, tasks: clean, enabled: true, timezone };
      if (canSetRetention && keepLast && hasBackup) body.keepLast = Number(keepLast);
      await api.createSchedule(id, body);
      setName("");
      setTasks([newTask()]);
      setKeepLast("");
      setDirty(false);
      await load();
    } catch (err) {
      setError(err);
    } finally {
      setBusy(false);
    }
  }

  async function toggle(s: Schedule) {
    setError("");
    try {
      await api.updateSchedule(id, s.id, { enabled: !s.enabled });
      await load();
    } catch (e) {
      setError(e);
    }
  }

  async function remove(s: Schedule) {
    if (!window.confirm(t('Delete schedule "{name}"?', { name: s.name }))) return;
    try {
      await api.deleteSchedule(id, s.id);
      await load();
    } catch (e) {
      setError(e);
    }
  }

  return (
    <div className="card">
      <h3>{t("Scheduled tasks")}</h3>
      {list.length === 0 ? (
        <p className="muted">{t("No schedules yet.")}</p>
      ) : (
        <div className="table-scroll">
          <table>
            <thead>
              <tr>
                <th>{t("Name")}</th>
                <th>{t("Cron")}</th>
                <th>{t("Time zone")}</th>
                <th>{t("Tasks")}</th>
                <th>{t("Next run")}</th>
                <th>{t("Last")}</th>
                <th><span className="sr-only">{t("Actions")}</span></th>
              </tr>
            </thead>
            <tbody>
              {list.map((s) => (
                <tr key={s.id}>
                  <td>{s.name}</td>
                  <td><code>{s.cron}</code></td>
                  <td className="muted">{s.timezone || t("UTC (default)")}</td>
                  <td><TaskChain tasks={chainOf(s)} labels={actionLabels} />
                    {!!s.keepLast && <div className="muted" style={{ fontSize: 12 }}>{t("keeps its last {n} backups", { n: s.keepLast })}</div>}
                  </td>
                  <td>{s.enabled ? fmt(s.nextRun) : "—"}</td>
                  <td title={noteText(t, s.lastStatus, s.lastNotes)}>{s.lastRun ? fmt(s.lastRun) : t("never")}</td>
                  <td style={{ whiteSpace: "nowrap" }}>
                    {!readOnly && (
                      <>
                        <button onClick={() => toggle(s)}>{s.enabled ? t("Disable") : t("Enable")}</button>{" "}
                        <button className="danger" onClick={() => remove(s)}>{t("Delete")}</button>
                      </>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      {readOnly ? (
        !!(error || unread) && <div className="error" style={{ marginTop: 8 }}>{errorMessage(error || unread, t)}</div>
      ) : (
      <form onSubmit={add} onChange={() => setDirty(true)} style={{ marginTop: 12 }}>
        <div className="grid2">
          <div>
            <label htmlFor={`${fieldId}-name`}>{t("Name")}</label>
            <input id={`${fieldId}-name`} value={name} onChange={(e) => setName(e.target.value)} required placeholder={t("nightly restart")} />
          </div>
          <div>
            <label htmlFor={`${fieldId}-cron`}>{t("Cron (5 fields)")}</label>
            <input id={`${fieldId}-cron`} value={cron} onChange={(e) => setCron(e.target.value)} required placeholder="0 5 * * *" />
          </div>
          <div>
            <label htmlFor={`${fieldId}-timezone`}>{t("Time zone")}</label>
            <input aria-describedby={`${fieldId}-timezone-help`} id={`${fieldId}-timezone`} value={timezone} onChange={(e) => setTimezone(e.target.value)} placeholder="Europe/Paris" />
            <p id={`${fieldId}-timezone-help`} className="muted">{t("IANA name. Leave empty to use the control plane's zone, which is usually UTC.")}</p>
          </div>
        </div>

        <div id={`${fieldId}-tasks-label`} className="field-label" style={{ marginTop: 8 }}>{t("Tasks (run in order)")}</div>
        <div role="group" aria-labelledby={`${fieldId}-tasks-label`}>
        {tasks.map((task, i) => (
          <div key={i} className="row" style={{ gap: 6, alignItems: "center", marginTop: 4, flexWrap: "wrap" }}>
            <span className="muted" style={{ width: 18 }}>{i + 1}.</span>
            <select aria-label={t("Action for task {number}", { number: i + 1 })} value={task.action} onChange={(e) => patchTask(i, { action: e.target.value as ScheduleAction })} style={{ width: "auto" }}>
              {Object.entries(actionLabels).map(([action, label]) => <option key={action} value={action}>{label}</option>)}
            </select>
            {task.action === "command" && (
              <input aria-label={t("Command for task {number}", { number: i + 1 })}
                value={task.payload || ""}
                onChange={(e) => patchTask(i, { payload: e.target.value })}
                placeholder={t("say restarting soon")}
                style={{ flex: 1, minWidth: 160 }}
              />
            )}
            {i > 0 && (
              <label className="row" style={{ gap: 2, whiteSpace: "nowrap" }} title={t("Seconds to wait after the previous task")}>
                {t("wait")}
                <input
                  type="number"
                  min={0}
                  value={task.timeOffset}
                  onChange={(e) => patchTask(i, { timeOffset: Number(e.target.value) })}
                  style={{ width: 72 }}
                />
                s
              </label>
            )}
            <label className="row" style={{ gap: 2, whiteSpace: "nowrap" }} title={t("Keep going even if this task fails")}>
              <input type="checkbox" style={{ width: "auto" }} checked={!!task.continueOnFailure} onChange={(e) => patchTask(i, { continueOnFailure: e.target.checked })} />
              {t("continue on fail")}
            </label>
            {tasks.length > 1 && <button type="button" onClick={() => removeTask(i)}>✕</button>}
          </div>
        ))}
        <button type="button" onClick={addTask} style={{ marginTop: 6 }}>+ {t("Add task")}</button>
        {hasBackup && (
          <p className="muted">
            {t("A backup step ends when its backup does, so the next step runs after it. To copy a Minecraft world without stopping the server, send save-off and save-all flush before the backup and save-on after it, with \"continue on fail\" ticked on the backup so that saving always resumes.")}
          </p>
        )}
        </div>
        {hasBackup && canSetRetention && (
          <div style={{ maxWidth: 420 }}>
            <label htmlFor={`${fieldId}-keep-last`}>{t("Backups of this schedule to keep")}</label>
            <input id={`${fieldId}-keep-last`} aria-describedby={`${fieldId}-keep-last-help`} type="number" min={1} max={365} value={keepLast} onChange={(e) => setKeepLast(e.target.value)} placeholder={t("The panel's retention")} />
            <p id={`${fieldId}-keep-last-help`} className="muted">{t("They are then counted apart from the server's other backups, e.g. 12 for a monthly one. Those of a deleted schedule stay until you delete them.")}</p>
          </div>
        )}

        {!!(error || unread) && <div className="error" role="alert" style={{ marginTop: 8 }}>{errorMessage(error || unread, t)}</div>}
        <div>
          <button className="primary" style={{ marginTop: 12 }} disabled={busy || !name || !cron}>
            {busy ? t("Adding…") : t("Add schedule")}
          </button>
        </div>
      </form>
      )}
    </div>
  );
}

// TaskChain renders a compact, ordered view of a schedule's tasks.
function TaskChain({ tasks, labels }: { tasks: ScheduleTask[]; labels: Record<ScheduleAction, string> }) {
  const { t: tr } = useT();
  if (tasks.length === 0) return <span className="muted">—</span>;
  return (
    <span style={{ fontSize: 13 }}>
      {tasks.map((t, i) => (
        <span key={i}>
          {i > 0 && <span className="muted"> → </span>}
          {t.timeOffset > 0 && <span className="muted">+{t.timeOffset}s </span>}
          {labels[t.action]}
          {t.action === "command" && t.payload ? `: ${t.payload}` : ""}
          {t.continueOnFailure ? <span className="muted" title={tr("Keep going even if this task fails")}>*</span> : ""}
        </span>
      ))}
    </span>
  );
}

function fmt(iso?: string): string {
  if (!iso) return "—";
  const d = new Date(iso);
  return formatWhen(d);
}
