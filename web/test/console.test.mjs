import assert from "node:assert/strict";
import { test } from "node:test";
import { open } from "./browser.mjs";

test("new lines leave a reader who scrolled back where they are", async (t) => {
  let ws;
  globalThis.WebSocket = class { static OPEN = 1; readyState = 1; constructor() { ws = this; } send() {} close() {} };
  const page = await open(t, "/src/components/Console.tsx", () => []);
  globalThis.location = page.window.location;
  await page.show("Console", { id: 1, phase: "Running" });
  await page.settle(() => ws.onopen());
  const log = page.get(".console");
  // A log of 1000 pixels, 100 of them in sight.
  let height = 1000;
  Object.defineProperties(log, { scrollHeight: { get: () => height }, clientHeight: { value: 100 } });
  const line = () => page.settle(() => ws.onmessage({ data: JSON.stringify({ type: "stdout", data: "x\n" }) }));
  const scroll = (top) => page.settle(() => { log.scrollTop = top; log.dispatchEvent(new page.window.Event("scroll")); });

  await line();
  assert.equal(log.scrollTop, 1000);
  await scroll(300);
  await line();
  assert.equal(log.scrollTop, 300);
  // Back at the end, it follows again.
  await scroll(895);
  height = 1020;
  await line();
  assert.equal(log.scrollTop, 1020);
  // So does a command: its answer comes at the end.
  await scroll(300);
  await page.fill(".console-input input", "list");
  await page.click("button", "Send");
  assert.equal(log.scrollTop, 1020);
  // And the keyboard reaches it.
  assert.equal(log.tabIndex, 0);
  assert.equal(log.getAttribute("role"), "log");
});
