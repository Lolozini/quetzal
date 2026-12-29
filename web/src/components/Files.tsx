import { Fragment, useCallback, useEffect, useRef, useState } from "react";
import { api, FileEntry, errorMessage } from "../api";
import { useT, formatWhen } from "../i18n";
import { decodeText, keepLineEndings, plainLineEndings } from "../text";
import { forgetUpload, sendInPieces, UploadTarget } from "../upload";

const EDIT_MAX = 1 << 20; // 1 MiB: larger files are download-only

function join(dir: string, name: string): string {
  return dir ? `${dir}/${name}` : name;
}

// Archives the server can extract in place (the API decides; this only
// decides where the button shows).
const ARCHIVE_RE = /\.(zip|tar|tar\.gz|tgz|tar\.bz2|tbz2|tar\.xz|txz)$/i;

type SortKey = "name" | "size" | "mtime";

export function Files({ id, offline = false, visible = true, onDirtyChange }: { id: number; offline?: boolean; visible?: boolean; onDirtyChange: (dirty: boolean) => void }) {
  const { t, tn } = useT();
  const [path, setPath] = useState(""); // relative to the data root
  const [listing, setListing] = useState<FileEntry[] | null>(null); // null until the folder is read
  const entries = listing ?? [];
  const [error, setError] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);
  // Only a write in flight holds the editor: a listing refresh must not.
  const [saving, setSaving] = useState(false);
  // content is what the text field holds, onDisk the file as it was last read or
  // written: the field knows no line ending but its own.
  const [editing, setEditing] = useState<{ path: string; content: string; onDisk: string } | null>(null);
  const [saved, setSaved] = useState("");
  // The file last opened, when the editor cannot hold it.
  const [notText, setNotText] = useState("");
  const [original, setOriginal] = useState("");
  const dirty = editing !== null && editing.content !== original;
  useEffect(() => {
    onDirtyChange(dirty);
    return () => onDirtyChange(false);
  }, [dirty, onDirtyChange]);

  // The number of what the editor was last given: a file asked for, or text typed
  // meanwhile, which that file must not replace when it comes.
  const edits = useRef(0);
  function mayDiscard() {
    return !saving && (!dirty || window.confirm(t("Discard unsaved changes?")));
  }
  const [mut, setMut] = useState(0); // bumped on changes so the tree refreshes
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [sort, setSort] = useState<{ key: SortKey; desc: boolean }>({ key: "name", desc: false });
  // The entry whose actions are shown, on a line of their own below it: as
  // buttons at the end of every row they made the table wider than the page,
  // on a desktop too.
  const [actionsFor, setActionsFor] = useState<string | null>(null);
  const uploadRef = useRef<HTMLInputElement>(null);
  const archiveRef = useRef<HTMLInputElement>(null);
  // The upload in progress, if any: what is sent, how far, and how to stop it.
  const [transfer, setTransfer] = useState<{
    name: string; sent: number; total: number; resumed: boolean; uploadId: string; abort: AbortController;
  } | null>(null);

  // The folder shown, which an operation that started in another one reads too
  // when it ends, and the number of the last listing asked for. A listing is only
  // shown if none was asked since: under another folder's path, its names would
  // be deleted there.
  const shown = useRef(path);
  const asked = useRef(0);
  const load = useCallback(async () => {
    const n = ++asked.current;
    setError("");
    setBusy(true);
    try {
      const got = await api.listFiles(id, shown.current);
      if (n !== asked.current) return;
      setListing(got);
    } catch (e) {
      if (n !== asked.current) return;
      setListing([]);
      setError(e);
    }
    setSelected(new Set());
    setBusy(false);
  }, [id]);

  useEffect(() => {
    load();
  }, [load, path]);
  // The tab stays mounted while hidden; coming back to it re-reads the folder,
  // which the console or SFTP may have changed meanwhile.
  const wasVisible = useRef(visible);
  useEffect(() => {
    if (visible && !wasVisible.current) load();
    wasVisible.current = visible;
  }, [visible, load]);

  function nav(p: string) {
    if (!mayDiscard()) return;
    edits.current++;
    setEditing(null);
    setNotText("");
    if (p === path) return;
    setActionsFor(null);
    setListing(null);
    setSelected(new Set());
    shown.current = p;
    setPath(p);
  }
  function changed() {
    setMut((n) => n + 1);
    load();
  }

  async function open(e: FileEntry) {
    if (e.dir) {
      nav(join(path, e.name));
      return;
    }
    const p = join(path, e.name);
    if (e.size > EDIT_MAX) {
      window.location.href = api.fileDownloadUrl(id, p);
      return;
    }
    if (!mayDiscard()) return;
    const n = ++edits.current;
    setError("");
    setNotText("");
    try {
      const onDisk = decodeText(await api.readFile(id, p));
      if (n !== edits.current) return;
      if (onDisk === null) {
        setEditing(null);
        setNotText(p);
        return;
      }
      const content = plainLineEndings(onDisk);
      setEditing({ path: p, content, onDisk });
      setOriginal(content);
      setSaved("");
    } catch (err) {
      if (n === edits.current) setError(err);
    }
  }

  async function save() {
    if (!editing) return;
    edits.current++;
    setSaving(true);
    setError("");
    try {
      const onDisk = keepLineEndings(editing.onDisk, editing.content);
      await api.writeFile(id, editing.path, onDisk);
      setEditing({ ...editing, onDisk });
      setOriginal(editing.content);
      setSaved(t("Saved."));
    } catch (err) {
      setError(err);
    } finally {
      setSaving(false);
    }
  }

  // newFile creates an empty file and opens it in the editor: a config file a
  // game needs (TeamSpeak's ts3db_mariadb.ini) had to be written elsewhere and
  // uploaded.
  async function newFile() {
    if (!mayDiscard()) return;
    const name = window.prompt(t("New file name:"))?.trim();
    if (!name) return;
    if (entries.some((e) => e.name === name)) {
      setError(t('"{name}" already exists.', { name }));
      return;
    }
    const p = join(path, name);
    const n = ++edits.current;
    setError("");
    try {
      await api.createFile(id, p);
      changed();
      if (n !== edits.current) return;
      setNotText("");
      setEditing({ path: p, content: "", onDisk: "" });
      setOriginal("");
      setSaved("");
    } catch (e) {
      setError(e);
    }
  }

  async function newFolder() {
    const name = window.prompt(t("New folder name:"));
    if (!name) return;
    try {
      await api.mkdir(id, join(path, name));
      changed();
    } catch (e) {
      setError(e);
    }
  }

  async function rename(e: FileEntry) {
    const to = window.prompt(t('Rename "{name}" to:', { name: e.name }), e.name);
    if (!to || to === e.name) return;
    try {
      await api.renameFile(id, join(path, e.name), join(path, to));
      changed();
    } catch (err) {
      setError(err);
    }
  }

  async function remove(e: FileEntry) {
    const name = "/" + join(path, e.name);
    if (!window.confirm(e.dir ? t('Delete "{name}" and everything inside it?', { name }) : t('Delete "{name}"?', { name }))) return;
    try {
      await api.deleteFile(id, join(path, e.name));
      const removed = join(path, e.name);
      if (editing && (editing.path === removed || editing.path.startsWith(removed + "/"))) setEditing(null);
      changed();
    } catch (err) {
      setError(err);
    }
  }

  // send uploads a file in pieces (see upload.ts), showing how far it got. A
  // file of any size gets through the proxy in front of the panel, and choosing
  // the same file again after an interruption resumes it.
  async function send(file: File, target: UploadTarget) {
    const abort = new AbortController();
    setError("");
    setTransfer({ name: file.name, sent: 0, total: file.size, resumed: false, uploadId: "", abort });
    try {
      await sendInPieces(id, file, target, (p) => setTransfer((cur) => cur && { ...cur, ...p }), abort.signal);
      changed();
    } catch (err) {
      if (!abort.signal.aborted) setError(err);
    } finally {
      setTransfer(null);
    }
  }

  async function cancelTransfer() {
    if (!transfer) return;
    transfer.abort.abort();
    if (transfer.uploadId) {
      await api.cancelUpload(id, transfer.uploadId).catch(() => {});
      forgetUpload(transfer.uploadId);
    }
  }

  async function upload(ev: React.ChangeEvent<HTMLInputElement>) {
    const file = ev.target.files?.[0];
    ev.target.value = "";
    if (!file) return;
    await send(file, { path: join(path, file.name), kind: "file" });
  }

  async function uploadArchive(ev: React.ChangeEvent<HTMLInputElement>) {
    const file = ev.target.files?.[0];
    ev.target.value = "";
    if (!file) return;
    const format = /\.zip$/i.test(file.name) ? "zip" : "tar";
    if (!window.confirm(t('Extract "{file}" into /{path}? Existing files with the same names are overwritten.', { file: file.name, path: path || "" }))) return;
    await send(file, { path, kind: "archive", format });
  }

  // run wraps an action: busy flag, error display, refresh on success.
  async function run(fn: () => Promise<unknown>) {
    setBusy(true);
    setError("");
    try {
      await fn();
      changed();
    } catch (err) {
      setError(err);
    } finally {
      setBusy(false);
    }
  }

  function copy(e: FileEntry) {
    run(() => api.copyFile(id, join(path, e.name)));
  }

  function extract(e: FileEntry) {
    if (!window.confirm(t('Extract "{file}" here? Existing files with the same names are overwritten.', { file: e.name }))) return;
    run(() => api.decompressFile(id, join(path, e.name)));
  }

  const sel = [...selected];

  function removeSelected() {
    if (!window.confirm(tn("Delete the item selected in {folder}, and what it holds if it is a folder?", "Delete {n} selected items in {folder}, folders included?", sel.length, { folder: "/" + path }))) return;
    const closesEditor = editing && sel.some((n) => {
      const removed = join(path, n);
      return editing.path === removed || editing.path.startsWith(removed + "/");
    });
    run(async () => {
      await api.deleteFiles(id, path, sel);
      if (closesEditor) setEditing(null);
    });
  }

  function moveSelected() {
    const to = window.prompt(tn("Move the selected item to which folder? (path from the root)", "Move {n} items to which folder? (path from the root)", sel.length), path);
    if (to === null) return;
    const dest = to.trim().replace(/^\/+|\/+$/g, "");
    if (dest === path) return;
    run(() => api.moveFiles(id, path, sel, dest));
  }

  function archiveSelected() {
    run(() => api.compressFiles(id, path, sel));
  }

  function toggle(name: string) {
    setSelected((prev) => {
      const n = new Set(prev);
      if (n.has(name)) n.delete(name);
      else n.add(name);
      return n;
    });
  }

  function sortBy(key: SortKey) {
    setSort((cur) => (cur.key === key ? { key, desc: !cur.desc } : { key, desc: key !== "name" }));
  }

  const sorted = entries.slice().sort((a, b) => {
    if (a.dir !== b.dir) return a.dir ? -1 : 1;
    let c = 0;
    if (sort.key === "size") c = a.size - b.size;
    else if (sort.key === "mtime") c = (a.mtime ?? 0) - (b.mtime ?? 0);
    if (c === 0) c = a.name.localeCompare(b.name);
    return sort.desc ? -c : c;
  });
  const allSelected = entries.length > 0 && selected.size === entries.length;
  const arrow = (key: SortKey) => (sort.key === key ? (sort.desc ? " ▾" : " ▴") : "");

  const segs = path ? path.split("/") : [];

  return (
    <div className="card">
      <h2>{t("Files")}</h2>

      {offline && (
        <p className="muted" style={{ marginTop: 0 }}>
          {t("Server is stopped — files are served by a temporary maintenance pod. The first action may take a few seconds while it starts.")}
        </p>
      )}

      {/* Breadcrumb */}
      <div className="row" style={{ gap: 4, flexWrap: "wrap", alignItems: "center" }}>
        <a href="#" onClick={(e) => { e.preventDefault(); nav(""); }}>{t("root")}</a>
        {segs.map((seg, i) => {
          const p = segs.slice(0, i + 1).join("/");
          return (
            <span key={p}>
              <span className="muted"> / </span>
              <a href="#" onClick={(e) => { e.preventDefault(); nav(p); }}>{seg}</a>
            </span>
          );
        })}
        <span style={{ flex: 1 }} />
        <button onClick={load} disabled={busy}>{t("Refresh")}</button>
        <button onClick={newFile}>{t("New file")}</button>
        <button onClick={newFolder}>{t("New folder")}</button>
        <button onClick={() => uploadRef.current?.click()} disabled={!!transfer}>{t("Upload")}</button>
        <button onClick={() => archiveRef.current?.click()} disabled={busy || !!transfer}>{t("Upload archive")}</button>
        <a href={api.fileArchiveUrl(id, path)}><button type="button">{t("Download folder")}</button></a>
        <input aria-label={t("Upload")} ref={uploadRef} type="file" style={{ display: "none" }} onChange={upload} />
        <input aria-label={t("Upload archive")} ref={archiveRef} type="file" accept=".zip,.tar,.gz,.tgz,.bz2,.xz" style={{ display: "none" }} onChange={uploadArchive} />
      </div>

      {transfer && (
        <div className="notice upload-progress" style={{ marginTop: 8 }}>
          <div className="row" style={{ gap: 8, alignItems: "center", flexWrap: "wrap" }}>
            <span style={{ flex: 1, minWidth: 0, overflowWrap: "anywhere" }}>
              {transfer.sent >= transfer.total && transfer.total > 0
                ? t("Finishing {name}…", { name: transfer.name })
                : transfer.resumed
                  ? t("Resuming {name}: {sent} of {total}", { name: transfer.name, sent: humanSize(transfer.sent), total: humanSize(transfer.total) })
                  : t("Sending {name}: {sent} of {total}", { name: transfer.name, sent: humanSize(transfer.sent), total: humanSize(transfer.total) })}
            </span>
            <button type="button" onClick={cancelTransfer}>{t("Cancel")}</button>
          </div>
          <progress max={transfer.total || 1} value={transfer.sent} style={{ width: "100%", marginTop: 6 }} />
        </div>
      )}
      {!!error && <div className="error" role="alert" style={{ marginTop: 8 }}>{errorMessage(error, t)}</div>}

      {selected.size > 0 && (
        <div className="row notice" style={{ gap: 6, marginTop: 8, alignItems: "center", flexWrap: "wrap" }}>
          <span>{t("{n} selected", { n: selected.size })}</span>
          <button onClick={moveSelected} disabled={busy}>{t("Move to…")}</button>
          <button onClick={archiveSelected} disabled={busy}>{t("Archive")}</button>
          <button className="danger" onClick={removeSelected} disabled={busy}>{t("Delete")}</button>
          <button onClick={() => setSelected(new Set())}>{t("Clear selection")}</button>
        </div>
      )}

      <div className="row" style={{ alignItems: "flex-start", gap: 12, marginTop: 8 }}>
        {/* Tree sidebar */}
        <div className="files-tree" style={{ width: 240, minWidth: 200, maxHeight: 420, overflow: "auto", borderRight: "1px solid var(--line)", paddingRight: 8 }}>
          <DirTree id={id} current={path} onNavigate={nav} reload={mut} />
        </div>

        {/* Current directory */}
        <div style={{ flex: 1, minWidth: 0 }}>
          <div className="table-scroll">
            <table>
              <thead>
                <tr>
                  <th style={{ width: 24 }}>
                    <input
                      type="checkbox"
                      style={{ width: "auto" }}
                      aria-label={t("Select all")}
                      checked={allSelected}
                      onChange={() => setSelected(allSelected ? new Set() : new Set(entries.map((e) => e.name)))}
                    />
                  </th>
                  <th aria-sort={sort.key === "name" ? (sort.desc ? "descending" : "ascending") : "none"}>
                    <button type="button" className="table-sort" onClick={() => sortBy("name")}>
                      {t("Name")}<span aria-hidden="true">{arrow("name")}</span>
                    </button>
                  </th>
                  <th aria-sort={sort.key === "size" ? (sort.desc ? "descending" : "ascending") : "none"}>
                    <button type="button" className="table-sort" onClick={() => sortBy("size")}>
                      {t("Size")}<span aria-hidden="true">{arrow("size")}</span>
                    </button>
                  </th>
                  <th className="hide-narrow" aria-sort={sort.key === "mtime" ? (sort.desc ? "descending" : "ascending") : "none"}>
                    <button type="button" className="table-sort" onClick={() => sortBy("mtime")}>
                      {t("Modified")}<span aria-hidden="true">{arrow("mtime")}</span>
                    </button>
                  </th>
                  <th><span className="sr-only">{t("Actions")}</span></th>
                </tr>
              </thead>
              <tbody>
                {sorted.map((e) => (
                  <Fragment key={e.name}>
                    <tr>
                      <td>
                        <input
                          type="checkbox"
                          style={{ width: "auto" }}
                          aria-label={e.name}
                          checked={selected.has(e.name)}
                          onChange={() => toggle(e.name)}
                        />
                      </td>
                      <td className="file-name">
                        <a href="#" onClick={(ev) => { ev.preventDefault(); open(e); }}>
                          {e.dir ? "📁 " : "📄 "}{e.name}
                        </a>
                      </td>
                      <td style={{ whiteSpace: "nowrap" }}>{e.dir ? "" : humanSize(e.size)}</td>
                      <td className="muted hide-narrow" style={{ whiteSpace: "nowrap" }}>
                        {e.mtime ? formatWhen(e.mtime * 1000) : ""}
                      </td>
                      <td style={{ width: 1 }}>
                        <button
                          type="button"
                          className="row-toggle"
                          aria-expanded={actionsFor === e.name}
                          aria-label={t("Actions for {name}", { name: e.name })}
                          title={t("Actions")}
                          onClick={() => setActionsFor(actionsFor === e.name ? null : e.name)}
                        >
                          ⋯
                        </button>
                      </td>
                    </tr>
                    {actionsFor === e.name && (
                      <tr className="row-menu">
                        <td colSpan={5}>
                          <div className="row-actions">
                            <a href={e.dir ? api.fileArchiveUrl(id, join(path, e.name)) : api.fileDownloadUrl(id, join(path, e.name))}>{t("Download")}</a>
                            <button onClick={() => rename(e)}>{t("Rename")}</button>
                            <button onClick={() => copy(e)} disabled={busy}>{t("Copy")}</button>
                            {!e.dir && ARCHIVE_RE.test(e.name) && (
                              <button onClick={() => extract(e)} disabled={busy}>{t("Extract")}</button>
                            )}
                            <button className="danger" onClick={() => remove(e)}>{t("Delete")}</button>
                          </div>
                        </td>
                      </tr>
                    )}
                  </Fragment>
                ))}
                {entries.length === 0 && !error && (
                  <tr><td colSpan={5} className="muted">{listing ? t("Empty directory.") : t("Loading…")}</td></tr>
                )}
              </tbody>
            </table>
          </div>

          {notText && (
            <p className="notice" role="status">
              {t("/{path} is not UTF-8 text: saving it from here would damage it.", { path: notText })}{" "}
              <a href={api.fileDownloadUrl(id, notText)}>{t("Download")}</a>
            </p>
          )}
          {editing && (
            <div style={{ marginTop: 12 }}>
              <h3>{t("Editing")} <code>/{editing.path}</code></h3>
              <textarea aria-label={t("Editing") + " /" + editing.path}
                value={editing.content}
                onChange={(e) => { edits.current++; setEditing({ ...editing, content: e.target.value }); setSaved(""); }}
                spellCheck={false}
                disabled={saving}
                style={{ width: "100%", minHeight: 320, fontFamily: "var(--font-mono)" }}
              />
              <div className="row" style={{ marginTop: 8 }}>
                <button className="primary" onClick={save} disabled={saving || !dirty}>{t("Save")}</button>
                <button disabled={saving} onClick={() => { if (mayDiscard()) { edits.current++; setEditing(null); } }}>{t("Close")}</button>
                {saved && <span className="notice">{saved}</span>}
              </div>
            </div>
          )}
        </div>
      </div>
    </div>
  );
}

// DirTree is a lazily-loaded folder tree. Directories expand on click and their
// children are fetched on demand; navigating selects the folder in the main pane.
function DirTree({
  id, current, onNavigate, reload,
}: {
  id: number;
  current: string;
  onNavigate: (p: string) => void;
  reload: number;
}) {
  const { t } = useT();
  const [open, setOpen] = useState<Set<string>>(() => new Set([""]));
  const [kids, setKids] = useState<Record<string, FileEntry[]>>({});

  const loadKids = useCallback(async (p: string) => {
    try {
      const all = await api.listFiles(id, p);
      setKids((prev) => ({ ...prev, [p]: all.filter((e) => e.dir) }));
    } catch {
      setKids((prev) => ({ ...prev, [p]: [] }));
    }
  }, [id]);

  // (Re)load the root and any open folders when the tree or data changes.
  useEffect(() => {
    setOpen((cur) => {
      cur.forEach((p) => loadKids(p));
      return cur;
    });
  }, [reload, loadKids]);

  // Expand and load the ancestors of the current path so the selection is shown.
  useEffect(() => {
    const anc = [""];
    let acc = "";
    for (const seg of current ? current.split("/") : []) {
      acc = acc ? `${acc}/${seg}` : seg;
      anc.push(acc);
    }
    setOpen((prev) => {
      const n = new Set(prev);
      anc.forEach((p) => n.add(p));
      return n;
    });
    anc.forEach((p) => loadKids(p));
  }, [current, loadKids]);

  function toggle(p: string) {
    setOpen((prev) => {
      const n = new Set(prev);
      if (n.has(p)) {
        n.delete(p);
      } else {
        n.add(p);
        loadKids(p);
      }
      return n;
    });
  }

  function node(p: string, name: string, depth: number) {
    const isOpen = open.has(p);
    return (
      <div key={p || "/"}>
        <div
          className="row"
          style={{ gap: 2, paddingLeft: depth * 12, cursor: "pointer", fontWeight: p === current ? 600 : 400 }}
        >
          <span onClick={() => toggle(p)} style={{ width: 14, display: "inline-block", textAlign: "center" }}>
            {isOpen ? "▾" : "▸"}
          </span>
          <span onClick={() => { onNavigate(p); if (!isOpen) toggle(p); }} style={{ whiteSpace: "nowrap" }}>
            📁 {name || t("root")}
          </span>
        </div>
        {isOpen && (kids[p] || []).map((c) => node(p ? `${p}/${c.name}` : c.name, c.name, depth + 1))}
      </div>
    );
  }

  return <div style={{ fontSize: 14 }}>{node("", "", 0)}</div>;
}

function humanSize(n: number): string {
  if (n < 1024) return `${n} B`;
  const units = ["KiB", "MiB", "GiB"];
  let v = n / 1024;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) { v /= 1024; i++; }
  return `${v.toFixed(1)} ${units[i]}`;
}
