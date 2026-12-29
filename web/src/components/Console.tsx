import { FormEvent, KeyboardEvent, useEffect, useRef, useState } from "react";
import { consoleError, ConsoleMessage, consoleSocket, OFFLINE_PHASES } from "../api";
import { HISTORY_MAX, loadHistory, saveHistory } from "../consoleHistory";
import { useT } from "../i18n";

interface Line {
  n: number; // the line's own, so that dropping the oldest moves none of the others
  cls: string;
  text: string;
}

// How far from its end, in pixels, the log still counts as read to the end.
const END_MARGIN = 24;

// visible is false while the console sits behind another tab of the server's
// page: it stays connected there, and scrolls back to the latest line when shown.
export function Console({ id, phase, visible = true }: { id: number; phase: string; visible?: boolean }) {
  const { t } = useT();
  const [lines, setLines] = useState<Line[]>([]);
  const [input, setInput] = useState("");
  const [history, setHistory] = useState<string[]>(() => loadHistory(id));
  // Position in the history while browsing it (-1: editing a new command), and
  // what was being typed before browsing started, restored on the way back down.
  const [historyPos, setHistoryPos] = useState(-1);
  const [draft, setDraft] = useState("");
  const [connected, setConnected] = useState(false);
  const wsRef = useRef<WebSocket | null>(null);
  const boxRef = useRef<HTMLDivElement | null>(null);
  const nextLine = useRef(0);
  // Whether new lines bring the log to its end: not while someone reads back.
  const following = useRef(true);
  // A server with no pod has nothing to stream, so we hold no socket against it.
  const live = !OFFLINE_PHASES.includes(phase);

  function append(cls: string, text: string) {
    const line = { n: nextLine.current++, cls, text };
    setLines((prev) => [...prev, line].slice(-1000));
  }

  useEffect(() => {
    if (!live) return;
    let stopped = false;
    let retry: ReturnType<typeof setTimeout> | undefined;
    let wasOpen = false;
    // Back off between attempts so a server that never comes up (a crash loop, a
    // slow image pull) doesn't hammer the apiserver from every open tab. Reset
    // once a session actually establishes, so a normal restart reconnects fast.
    let delay = 1000;
    const maxDelay = 30000;

    // Self-healing connection: while the server is live we keep a socket open,
    // reconnecting after a short delay if it drops (e.g. the pod is still coming
    // up after a start). "— disconnected —" is only shown once an established
    // console actually drops, so silent reconnect attempts don't spam the log.
    const connect = () => {
      const ws = consoleSocket(id);
      wsRef.current = ws;
      ws.onopen = () => {
        wasOpen = true;
        delay = 1000;
        setConnected(true);
      };
      ws.onclose = () => {
        setConnected(false);
        if (stopped) return;
        if (wasOpen) append("sys", t("— disconnected —") + "\n");
        wasOpen = false;
        retry = setTimeout(connect, delay);
        delay = Math.min(delay * 2, maxDelay);
      };
      ws.onmessage = (ev) => {
        try {
          const m: ConsoleMessage = JSON.parse(ev.data);
          if (m.type === "stdout") append("", m.data);
          else if (m.type === "status") append("sys", m.data + "\n");
          else if (m.type === "error") {
            append("err", consoleError(m, t) + "\n");
            // Trying again would be refused again, until the reader acts.
            if (m.code === "console_limit_reached") stopped = true;
          }
        } catch {
          /* ignore non-JSON frames */
        }
      };
    };
    connect();
    return () => {
      stopped = true;
      clearTimeout(retry);
      wsRef.current?.close();
    };
  }, [id, live]);

  useEffect(() => {
    if (visible) following.current = true;
  }, [visible]);

  useEffect(() => {
    const el = boxRef.current;
    if (el && visible && following.current) el.scrollTop = el.scrollHeight;
  }, [lines, visible]);

  useEffect(() => {
    setHistory(loadHistory(id));
    setHistoryPos(-1);
  }, [id]);

  function send(e: FormEvent) {
    e.preventDefault();
    const ws = wsRef.current;
    if (!ws || ws.readyState !== WebSocket.OPEN || !input) return;
    ws.send(JSON.stringify({ type: "stdin", data: input }));
    following.current = true; // the answer comes at the end
    append("sys", "> " + input + "\n");
    // The same command sent twice in a row is kept once.
    const next = (history[0] === input ? history : [input, ...history]).slice(0, HISTORY_MAX);
    setHistory(next);
    saveHistory(id, next);
    setHistoryPos(-1);
    setDraft("");
    setInput("");
  }

  function browseHistory(e: KeyboardEvent<HTMLInputElement>) {
    if (e.nativeEvent.isComposing) return;
    if (e.key === "ArrowUp") {
      e.preventDefault();
      if (historyPos + 1 >= history.length) return;
      if (historyPos === -1) setDraft(input);
      setHistoryPos(historyPos + 1);
      setInput(history[historyPos + 1]);
    } else if (e.key === "ArrowDown") {
      if (historyPos === -1) return;
      e.preventDefault();
      setHistoryPos(historyPos - 1);
      setInput(historyPos - 1 === -1 ? draft : history[historyPos - 1]);
    }
  }

  return (
    <div>
      <div className="row">
        <h3>{t("Console")}</h3>
        <span className={`badge ${connected ? "Running" : "Stopped"}`}>
          {connected ? t("connected") : t("disconnected")}
        </span>
      </div>
      <div className="console" ref={boxRef} role="log" aria-label={t("Console")} tabIndex={0}
        onScroll={(e) => {
          const el = e.currentTarget;
          following.current = el.scrollHeight - el.scrollTop - el.clientHeight < END_MARGIN;
        }}
      >
        {lines.map((l) => (
          <span key={l.n} className={l.cls}>
            {l.text}
          </span>
        ))}
      </div>
      <form className="console-input" onSubmit={send}>
        <input aria-label={t("Command")}
          placeholder={t("type a command and press Enter…")}
          value={input}
          onChange={(e) => setInput(e.target.value)}
          onKeyDown={browseHistory}
          disabled={!connected}
        />
        <button className="primary" disabled={!connected}>
          {t("Send")}
        </button>
      </form>
    </div>
  );
}
