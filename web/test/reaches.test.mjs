import assert from "node:assert/strict";
import { test } from "node:test";
import { open } from "./browser.mjs";

const server = { id: 1, slug: "proxy", displayName: "proxy", templateId: 7, env: {}, ports: [], resources: {}, reaches: ["lobby-xyz"] };

test("a linked server is not said deleted when it is only not shown", async (t) => {
  const list = Promise.withResolvers();
  const page = await open(t, "/src/components/ServerSettings.tsx", (method, url) => (url.startsWith("/api/servers") ? list.promise : []));
  await page.show("ServerSettings", { server, onSaved: () => {}, canSwitchTemplate: true, canEditStartup: false });
  await page.settle();
  assert.ok(!page.text().includes("lobby-xyz"), "said before the servers are known");
  await page.settle(() => list.resolve([]));
  assert.ok(page.text().includes("lobby-xyz (deleted, or not visible to you)"));
});

test("a list that failed says so, and nothing of the linked servers", async (t) => {
  const page = await open(t, "/src/components/ServerSettings.tsx", (method, url) => (url.startsWith("/api/servers") ? new Response("", { status: 502, statusText: "Bad Gateway" }) : []));
  await page.show("ServerSettings", { server, onSaved: () => {}, canSwitchTemplate: true, canEditStartup: false });
  await page.settle();
  assert.ok(!page.text().includes("lobby-xyz"));
  assert.ok(page.all('[role="alert"]').some((e) => e.textContent === "Bad Gateway"));
});
