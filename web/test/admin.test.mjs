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
