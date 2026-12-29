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
