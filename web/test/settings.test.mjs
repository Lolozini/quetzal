import assert from "node:assert/strict";
import { test } from "node:test";
import { open } from "./browser.mjs";

const template = {
  id: 7, name: "Game", variables: [
    { envVariable: "A", name: "A", editable: true, viewable: true, type: "string", default: "1" },
    { envVariable: "B", name: "B", editable: true, viewable: true, type: "string", default: "2" },
    { envVariable: "MODE", name: "MODE", editable: true, viewable: true, type: "enum", options: ["easy", "hard"], default: "easy" },
    { envVariable: "HIDDEN", name: "HIDDEN", editable: true, viewable: false, type: "string", default: "" },
  ],
};
const server = { id: 1, slug: "proxy", displayName: "proxy", templateId: 7, env: { A: "1", B: "2", MODE: "insane" }, ports: [], resources: {} };

async function settings(t, answer, shown = server) {
  const page = await open(t, "/src/components/ServerSettings.tsx", (method, url, body) => {
    const got = answer(method, url, body);
    return got !== undefined ? got : url === "/api/templates" ? [template] : [];
  });
  page.put = (s) => page.show("ServerSettings", { server: s, onSaved: (x) => { page.saved = x; }, canSwitchTemplate: true, canEditStartup: false });
  await page.put(shown);
  await page.settle();
  return page;
}
const field = (page, name) => page.get(`[id$="-variable-${name}"]`);

test("only the variables changed are sent", async (t) => {
  const page = await settings(t, (method, url, body) => (method === "PATCH" ? { ...server, env: { ...server.env, ...JSON.parse(body).env } } : undefined));
  const save = () => page.get("button", "Save variables");
  assert.equal(save().disabled, true);
  await page.fill(field(page, "A"), "9");
  // Another account changes B meanwhile: the page's next poll brings it.
  await page.put({ ...server, env: { ...server.env, B: "theirs" } });
  assert.equal(field(page, "B").value, "theirs");
  assert.equal(field(page, "A").value, "9");
  await page.click(save());
  assert.deepEqual(JSON.parse(page.sent()[0].body), { env: { A: "9" } });
});

test("a choice the template no longer offers is shown as it is", async (t) => {
  const page = await settings(t, () => undefined);
  assert.equal(field(page, "MODE").value, "insane");
  assert.equal(field(page, "MODE").selectedOptions[0].textContent, "insane (no longer offered)");
});
