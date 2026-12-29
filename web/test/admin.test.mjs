import assert from "node:assert/strict";
import { test } from "node:test";
import { open } from "./browser.mjs";

// One section of the admin page, as user.
async function admin(t, section, answer, user = { id: 1, username: "root", isAdmin: true }) {
  const page = await open(t, "/src/components/Admin.tsx", answer);
  await page.show("Admin", { user, section });
  await page.settle();
  return page;
}

for (const [section, url, kept] of [
  ["network", "/api/network-settings", { endpointHost: "play.example.com", nodeAddress: "" }],
  ["email", "/api/email-settings", { configured: true, host: "smtp.example.com", port: "587", from: "a@example.com", tls: "starttls", hasPassword: true }],
]) {
  test(`${section}: settings that could not be read cannot be saved over`, async (t) => {
    let down = true;
    const page = await admin(t, section, (method, asked) =>
      asked !== url ? [] : down ? new Response("", { status: 500, statusText: "Server Error" }) : kept);
    assert.equal(page.get('[role="alert"]').textContent, "Server Error");
    assert.equal(page.all("form").length, 0);
    down = false;
    await page.click("button", "Retry");
    assert.equal(page.all("form input")[0].value, kept.endpointHost ?? kept.host);
    assert.equal(page.all('[role="alert"]').length, 0);
  });
}

test("editing a template does not promise to restart its servers", async (t) => {
  const template = { id: 1, slug: "game", name: "Game", version: 1 };
  const page = await admin(t, "templates", (method, url) => (url === "/api/templates" ? [template] : url.startsWith("/api/templates/") ? template : []));
  await page.click("button", "Edit");
  assert.match(page.get('[id$="-edit-help"]').textContent, /a server that is running keeps the one it started with until it restarts/);
});

test("a scoped admin reads the email settings and tests them, without a form to save", async (t) => {
  const page = await admin(t, "email", () => ({ configured: true, host: "smtp.example.com", port: "587", from: "a@example.com", tls: "starttls" }),
    { id: 2, username: "ops", isAdmin: false, adminRoleId: 1, adminPerms: ["settings"] });
  assert.equal(page.all("form input")[0].value, "smtp.example.com");
  assert.equal(page.get("form fieldset").disabled, true);
  assert.equal(page.all("button", "Save").length, 0);
  assert.match(page.text(), /Only a superadmin can change this/);
  assert.equal(page.get("button", "Send test email").disabled, false);
});

const accounts = [
  { id: 1, username: "root", isAdmin: true, twoFactorEnabled: true },
  { id: 2, username: "ops", isAdmin: false, adminRoleId: 5, twoFactorEnabled: true },
  { id: 3, username: "ann", isAdmin: false, twoFactorEnabled: true, maxServers: 2, maxMemoryMB: 4096, maxCpuMilli: 1500, maxStorageMB: 10240 },
];
const listed = (method, url) => (url === "/api/users" ? accounts : url === "/api/admin-roles" ? [{ id: 5, name: "Support", permissions: ["users"] }] : {});
const actions = (page) => page.all("tbody tr").map((r) => [...r.lastChild.querySelectorAll("button")].map((b) => b.textContent));

test("an account offers only what the API lets this admin do to it", async (t) => {
  const scoped = await admin(t, "users", listed, { ...accounts[1], adminPerms: ["users"] });
  assert.deepEqual(actions(scoped), [[], [], ["Quotas", "Reset 2FA", "Delete"]]);
  const full = await admin(t, "users", listed, accounts[0]);
  assert.deepEqual(actions(full), [["Demote"], ["Quotas", "Make admin", "Reset 2FA", "Delete"], ["Quotas", "Make admin", "Reset 2FA", "Delete"]]);
});

test("a change of admin rights is confirmed first", async (t) => {
  const page = await admin(t, "users", listed, accounts[0]);
  const button = (row, text) => [...page.all("tbody tr")[row].querySelectorAll("button")].find((b) => b.textContent === text);
  page.confirm = false;
  await page.click(button(2, "Make admin"));
  await page.click(button(0, "Demote"));
  await page.fill('[aria-label="Admin role for ann"]', "5");
  await page.fill('[aria-label="Admin role for ops"]', "");
  assert.equal(page.asked.length, 4);
  assert.match(page.asked[1], /your own superadmin rights/);
  assert.deepEqual(page.sent(), []);
  assert.equal(page.get('[aria-label="Admin role for ann"]').value, "");
  page.confirm = true;
  await page.click(button(2, "Make admin"));
  await page.fill('[aria-label="Admin role for ann"]', "5");
  assert.deepEqual(page.sent().map((c) => [c.method, c.url, c.body]), [
    ["PATCH", "/api/users/3", '{"isAdmin":true}'],
    ["PUT", "/api/users/3/admin-role", '{"roleId":5}'],
  ]);
});

test("the CPU quota is shown, and set in cores", async (t) => {
  const page = await admin(t, "users", listed, accounts[0]);
  const row = page.all("tbody tr")[2];
  assert.equal(row.children[3].textContent, "2 / 4096 / 1.5 / 10 GiB");
  await page.click([...row.querySelectorAll("button")].find((b) => b.textContent === "Quotas"));
  assert.equal(page.get('td [aria-label="Max CPU cores"]').value, "1.5");
  await page.fill('td [aria-label="Max CPU cores"]', "0.25");
  await page.click(page.get("td form button", "Save"));
  assert.deepEqual(JSON.parse(page.sent()[0].body), { maxServers: 2, maxMemoryMB: 4096, maxCpuMilli: 250, maxStorageMB: 10240 });
  await page.fill('[id$="-username"]', "bob");
  await page.fill('[id$="-password"]', "longenough");
  await page.click("button", "Create user");
  assert.equal(JSON.parse(page.sent()[1].body).maxCpuMilli, -1);
});
