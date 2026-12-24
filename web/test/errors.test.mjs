import assert from "node:assert/strict";
import { test } from "node:test";
import { load, translator } from "./harness.mjs";

function answer(status, body) {
  globalThis.fetch = async () =>
    new Response(typeof body === "string" ? body : JSON.stringify(body), { status });
}

// A wrong current password answers 401 like an expired session does, and threw
// whoever mistyped it out to the login screen, with nothing said.
test("only a session that ended goes back to the login screen", async (t) => {
  const [{ api }] = await load(t, "/src/api.ts");
  let left = 0;
  globalThis.window = new EventTarget();
  window.addEventListener("quetzal:unauthorized", () => left++);

  answer(401, { error: "current password is incorrect", code: "current_password_incorrect" });
  await assert.rejects(api.changePassword("wrong", "new-password"), { code: "current_password_incorrect" });
  assert.equal(left, 0, "a mistyped password ended the session");

  answer(401, { error: "authentication required", code: "authentication_required" });
  await assert.rejects(api.me());
  assert.equal(left, 1, "an ended session did not");

  answer(401, "<html>a proxy's own page</html>");
  await assert.rejects(api.me());
  assert.equal(left, 2, "a 401 without a code did not");
});

test("what another program said follows in the language's punctuation", async (t) => {
  const [{ ApiError, errorMessage }, { fr }] = await load(t, "/src/api.ts", "/src/locales/fr.ts");
  const err = new ApiError(400, "invalid cron expression: expected exactly 5 fields", {
    error: "invalid cron expression: expected exactly 5 fields",
    code: "cron_invalid",
    params: { detail: "expected exactly 5 fields" },
  });
  assert.equal(errorMessage(err, translator({})), "invalid cron expression: expected exactly 5 fields");
  assert.match(errorMessage(err, translator(fr)), /^Expression cron invalide\u00a0: expected/);
});

test("a console's refusal reads in the page's language", async (t) => {
  const [{ consoleError }, { fr }] = await load(t, "/src/api.ts", "/src/locales/fr.ts");
  const m = { type: "error", data: "said in English", code: "console_limit_reached", params: { max: 20 } };
  assert.match(consoleError(m, translator(fr)), /^Vous avez déjà 20 consoles ouvertes/);
  assert.equal(consoleError({ type: "error", data: "as it came" }, translator(fr)), "as it came");
});
