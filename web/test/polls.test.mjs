import assert from "node:assert/strict";
import { test } from "node:test";
import { open, refusal } from "./browser.mjs";

const down = () => new Response("", { status: 503, statusText: "Unavailable" });
const alerts = (page) => page.all('[role="alert"]').map((e) => e.textContent);
const root = { id: 1, username: "root", isAdmin: true };
const server = { id: 1, slug: "s", displayName: "s", desiredState: "Stopped", ports: [], resources: {}, myPermissions: ["view", "power"], status: { phase: "Offline", endpoints: [] } };

// The page at path, whose polls run when the test says so.
async function polled(t, path, name, answer, props) {
  t.mock.timers.enable({ apis: ["setInterval"] });
  const page = await open(t, path, answer);
  page.poll = () => page.settle(() => t.mock.timers.tick(5000));
  await page.show(name, props);
  await page.settle();
  return page;
}

test("the server list says neither that it is empty nor that it failed once it is read", async (t) => {
  let answer = () => down();
  let first;
  const waiting = new Promise((r) => (first = r));
  let held = true;
  const page = await polled(t, "/src/components/ServerList.tsx", "ServerList", () => (held ? waiting : answer()),
    { canCreate: true, onOpen() {}, onCreate() {}, onUserRefresh() {} });
  assert.doesNotMatch(page.text(), /No servers yet/);
  assert.match(page.text(), /Loading/);
  held = false;
  await page.settle(() => first(down()));
  assert.deepEqual(alerts(page), ["Unavailable"]);
  assert.doesNotMatch(page.text(), /No servers yet/);
  answer = () => [server];
  await page.poll();
  assert.deepEqual(alerts(page), []);
  assert.equal(page.all("tbody tr").length, 1);
  answer = () => [];
  await page.poll();
  assert.match(page.text(), /No servers yet/);
});

test("a server's page drops the error of a poll once another answers", async (t) => {
  let up = true;
  const page = await polled(t, "/src/components/ServerDetail.tsx", "ServerDetail", (method, url) =>
    method === "POST" ? refusal(409, "", "refused") : url !== "/api/servers/1" ? [] : up ? server : down(),
  { id: 1, tab: "activity", user: root, onBack() {}, onDirtyChange() {} });
  up = false;
  await page.poll();
  assert.deepEqual(alerts(page), ["Unavailable"]);
  up = true;
  await page.poll();
  assert.deepEqual(alerts(page), []);
  // A refused action is not the poll's to forget.
  await page.click("button", "Start");
  assert.deepEqual(alerts(page), ["refused"]);
  await page.poll();
  assert.deepEqual(alerts(page), ["refused"]);
});

test("the schedules drop the error of a poll once another answers", async (t) => {
  let up = false;
  const page = await polled(t, "/src/components/Schedules.tsx", "Schedules", () => (up ? [] : down()),
    { id: 1, canSetRetention: true, visible: true, onDirtyChange() {} });
  assert.deepEqual(alerts(page), ["Unavailable"]);
  up = true;
  await page.poll();
  assert.deepEqual(alerts(page), []);
});

test("the activity keeps every entry between the pages read", async (t) => {
  let last = 250;
  let up = true;
  const page = await polled(t, "/src/components/ServerDetail.tsx", "ServerDetail", (method, url) => {
    if (url === "/api/servers/1") return server;
    if (!url.startsWith("/api/servers/1/events")) return [];
    if (!up) return down();
    const before = Number(new URL(url, "http://x").searchParams.get("before")) || last + 1;
    return Array.from({ length: Math.min(100, before - 1) }, (_, i) => ({ id: before - 1 - i, type: "t", message: `n${before - 1 - i}.` }));
  }, { id: 1, tab: "activity", user: root, onBack() {}, onDirtyChange() {} });
  const ids = () => page.all("tbody tr").map((r) => Number(r.lastChild.textContent.slice(1, -1)));
  const descending = (from, to) => Array.from({ length: from - to + 1 }, (_, i) => from - i);
  assert.deepEqual(ids(), descending(250, 151));
  await page.click("button", "Load older");
  // New entries push the first page down.
  last = 260;
  await page.poll();
  assert.deepEqual(ids(), descending(260, 51));
  await page.click("button", "Load older");
  await page.click("button", "Load older");
  assert.deepEqual(ids(), descending(260, 1));
  assert.match(page.text(), /That is the whole log/);
  up = false;
  await page.poll();
  assert.deepEqual(alerts(page), ["Unavailable"]);
  assert.equal(ids().length, 260);
  // More of them than a page came in since: the rest is there to be asked for.
  up = true;
  last = 400;
  await page.poll();
  assert.deepEqual(ids(), descending(400, 301));
  await page.click("button", "Load older");
  assert.deepEqual(ids(), descending(400, 201));
});

test("an activity that cannot be read is not an empty one", async (t) => {
  const page = await polled(t, "/src/components/ServerDetail.tsx", "ServerDetail", (method, url) =>
    url === "/api/servers/1" ? server : url.startsWith("/api/servers/1/events") ? down() : [],
  { id: 1, tab: "activity", user: root, onBack() {}, onDirtyChange() {} });
  assert.deepEqual(alerts(page), ["Unavailable"]);
  assert.doesNotMatch(page.text(), /No activity yet/);
});
