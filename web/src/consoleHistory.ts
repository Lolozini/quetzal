// Sent commands are kept per server, newest first, for the arrow keys to bring
// back, as in a shell or Pterodactyl's console. A command can hold a password, so
// they last as long as the tab, and no longer than the session.
export const HISTORY_MAX = 50;
const PREFIX = "quetzal.console-history.";

export function loadHistory(id: number): string[] {
  try {
    const v: unknown = JSON.parse(sessionStorage.getItem(PREFIX + id) ?? "[]");
    return Array.isArray(v) ? v.filter((c): c is string => typeof c === "string").slice(0, HISTORY_MAX) : [];
  } catch {
    return [];
  }
}

export function saveHistory(id: number, history: string[]) {
  try {
    sessionStorage.setItem(PREFIX + id, JSON.stringify(history));
  } catch {
    /* storage unavailable: the history lasts as long as the page */
  }
}

// forgetConsoleHistory drops every server's, at the end of a session.
export function forgetConsoleHistory() {
  forget(() => sessionStorage);
}

// They used to be kept in the browser for good.
forget(() => localStorage);

function forget(storage: () => Storage) {
  try {
    const s = storage();
    for (const key of Object.keys(s)) if (key.startsWith(PREFIX)) s.removeItem(key);
  } catch {
    /* storage unavailable: nothing was kept */
  }
}
