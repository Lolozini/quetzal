import assert from "node:assert/strict";
import { test } from "node:test";
import { load } from "./harness.mjs";

const answer = (status, body) => new Response(JSON.stringify(body), { status });

// An upload that cannot be looked at for now is not one that ended: what was
// sent of it is kept for the next try.
test("an upload out of reach is resumed later, one that expired starts again", async (t) => {
  const kept = {};
  globalThis.localStorage = { getItem: (k) => kept[k] ?? null, setItem: (k, v) => { kept[k] = v; } };
  globalThis.window = new EventTarget();
  const [{ sendInPieces }] = await load(t, "/src/upload.ts");
  const file = new File(["abcdef"], "a.jar", { lastModified: 1 });
  const key = [7, "file", "", "a.jar", "a.jar", 6, 1].join("\u0000");
  const stored = () => JSON.parse(kept["quetzal.uploads"])[key];
  let looked = 503;
  let started = 0;
  globalThis.fetch = async (url, init) => {
    const method = init?.method ?? "GET";
    if (method === "GET") return answer(looked, { error: "x" });
    if (String(url).endsWith("/uploads")) {
      started++;
      return answer(201, { id: "new", received: 0, chunkMax: 100 });
    }
    return String(url).includes("complete") ? new Response(null, { status: 204 }) : answer(200, { received: 6 });
  };
  const send = () => sendInPieces(7, file, { path: "a.jar", kind: "file" }, () => {}, new AbortController().signal);

  kept["quetzal.uploads"] = JSON.stringify({ [key]: "old" });
  await assert.rejects(send());
  assert.equal(stored(), "old");
  assert.equal(started, 0);

  looked = 404;
  await send();
  assert.equal(started, 1);
  assert.equal(stored(), undefined);
});
