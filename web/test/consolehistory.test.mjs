import assert from "node:assert/strict";
import { test } from "node:test";
import { load } from "./harness.mjs";

// storage is a browser's, whose keys are its own properties.
function storage(entries) {
  const s = Object.create({
    getItem(k) { return Object.hasOwn(this, k) ? this[k] : null; },
    setItem(k, v) { this[k] = String(v); },
    removeItem(k) { delete this[k]; },
  });
  return Object.assign(s, entries);
}

// A console command can hold a password: it goes with the session.
test("console commands do not outlast the session", async (t) => {
  globalThis.localStorage = storage({ "quetzal.console-history.7": '["op admin"]', "quetzal.lang": "fr" });
  globalThis.sessionStorage = storage({ other: "x" });
  globalThis.window = new EventTarget();
  globalThis.fetch = async () => new Response(null, { status: 204 });
  const [history, { api }] = await load(t, "/src/consoleHistory.ts", "/src/api.ts");
  assert.deepEqual(Object.keys(localStorage), ["quetzal.lang"], "what an earlier version kept");

  history.saveHistory(7, ["login hunter2"]);
  assert.deepEqual(history.loadHistory(7), ["login hunter2"]);
  assert.deepEqual(Object.keys(localStorage), ["quetzal.lang"], "kept for the tab only");
  await api.logout();
  assert.deepEqual(history.loadHistory(7), [], "after a sign-out");

  history.saveHistory(7, ["login hunter2"]);
  globalThis.fetch = async () => new Response('{"error":"authentication required"}', { status: 401 });
  await api.me().catch(() => {});
  assert.deepEqual(history.loadHistory(7), [], "after the session ended");
  assert.deepEqual(Object.keys(sessionStorage), ["other"]);
});
