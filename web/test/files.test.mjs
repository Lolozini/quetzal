import assert from "node:assert/strict";
import { test } from "node:test";
import { open, refusal } from "./browser.mjs";
import { load } from "./harness.mjs";

const dir = (name) => ({ name, size: 0, mtime: 0, dir: true });
const file = (name, size = 10) => ({ name, size, mtime: 0, dir: false });

// The pane's listing is asked by the panel, and the tree beside it asks for the
// same folders: an answer is held back for both.
async function files(t, answer) {
  const page = await open(t, "/src/components/Files.tsx", (method, url, body) => {
    const u = new URL(url, "http://panel.test");
    return answer(method, u.pathname.replace("/api/servers/1/files", ""), u.searchParams.get("path"), body, u);
  });
  await page.show("Files", { id: 1, onDirtyChange: () => {} });
  await page.settle();
  page.names = () => page.all("td.file-name a").map((a) => a.textContent.slice(3));
  page.open = (name) => page.click(page.all("td.file-name a").find((a) => a.textContent.endsWith(" " + name)));
  return page;
}

test("a folder's late listing is not shown under another", async (t) => {
  const slow = Promise.withResolvers();
  const page = await files(t, (method, route, path) => {
    if (method !== "GET") return null;
    return path === "backup" ? slow.promise : [dir("backup"), dir("live")];
  });
  await page.open("backup");
  // Nothing of the folder just left is offered under the new one's path.
  assert.deepEqual(page.names(), []);
  assert.ok(!page.text().includes("Empty directory."), "the folder is said empty before it was read");
  await page.click("a", "root");
  await page.settle(() => slow.resolve([dir("world")]));
  assert.deepEqual(page.names(), ["backup", "live"]);
});

test("an operation that ends after the folder was left does not bring it back", async (t) => {
  const slow = Promise.withResolvers();
  const page = await files(t, (method, route, path) => {
    if (route === "/copy") return slow.promise;
    return path === "backup" ? [dir("world")] : [dir("backup"), file("a.txt")];
  });
  await page.click('button[aria-label="Actions for a.txt"]');
  await page.click("button", "Copy");
  await page.open("backup");
  assert.deepEqual(page.names(), ["world"]);
  await page.settle(() => slow.resolve({ name: "a copy.txt" }));
  assert.deepEqual(page.names(), ["world"]);
});

test("a deletion says which folder it is in", async (t) => {
  const page = await files(t, (method, route, path) => (path === "backup" ? [dir("world"), file("a.txt")] : [dir("backup")]));
  await page.open("backup");
  await page.click('button[aria-label="Actions for world"]');
  await page.click(".row-actions button.danger");
  assert.equal(page.asked.at(-1), 'Delete "/backup/world" and everything inside it?');
  assert.equal(page.sent().at(-1).url, "/api/servers/1/files?path=backup%2Fworld");

  await page.click('input[aria-label="Select all"]');
  await page.click(".notice button.danger");
  assert.equal(page.asked.at(-1), "Delete 2 selected items in /backup, folders included?");
});

test("a selection does not outlive its listing", async (t) => {
  let down = false;
  const page = await files(t, () => (down ? new Response("", { status: 502 }) : [dir("world")]));
  await page.click('input[aria-label="world"]');
  assert.ok(page.text().includes("1 selected"));
  down = true;
  await page.click("button", "Refresh");
  assert.ok(!page.text().includes("1 selected"));
});

test("a new file never replaces one", async (t) => {
  const page = await files(t, (method) => (method === "PUT" ? refusal(409, "file_exists") : [dir("config")]));
  page.prompt = "config/server.properties";
  await page.click("button", "New file");
  assert.deepEqual(page.sent().map((c) => c.url), ["/api/servers/1/files/content?create=1&path=config%2Fserver.properties"]);
  assert.equal(page.get('[role="alert"]').textContent, "a file or a folder with this name already exists");
  assert.equal(page.all("textarea").length, 0);
});

test("a file that is not UTF-8 text is not opened in the editor", async (t) => {
  const contents = {
    "level.dat": [0x1f, 0x8b, 0x08, 0x00, 0xe9, 0xff, 0x41],
    "zeros.dat": [0x41, 0x00, 0x42],
    "latin1.cfg": [0x6d, 0x6f, 0x74, 0x64, 0x3d, 0xe9],
  };
  const page = await files(t, (method, route, path) =>
    route === "/content" ? new Response(new Uint8Array(contents[path])) : Object.keys(contents).map((n) => file(n)));
  for (const name of Object.keys(contents)) {
    await page.open(name);
    assert.equal(page.all("textarea").length, 0, name);
    assert.equal(page.get('[role="status"] a').getAttribute("href"), `/api/servers/1/files/content?path=${name}&download=1`);
  }
});

test("a text file is saved as it was read, once something changed", async (t) => {
  const page = await files(t, (method, route) =>
    method === "PUT" ? null : route === "/content" ? new Response("\uFEFFmotd=été\n") : [file("a.cfg")]);
  await page.open("a.cfg");
  assert.equal(page.get("button.primary").disabled, true);
  await page.fill("textarea", page.get("textarea").value + "x=1\n");
  await page.click("button.primary");
  assert.equal(page.sent()[0].body, "\uFEFFmotd=été\nx=1\n");
  assert.equal(page.get("button.primary").disabled, true);
});

test("a file slow to open does not replace what was typed since", async (t) => {
  const slow = Promise.withResolvers();
  const page = await files(t, (method, route, path) =>
    route !== "/content" ? [file("fast.txt"), file("slow.txt")] : path === "slow.txt" ? slow.promise : new Response("fast"));
  await page.open("slow.txt");
  await page.open("fast.txt");
  await page.fill("textarea", "fast, and mine");
  await page.settle(() => slow.resolve(new Response("slow")));
  assert.equal(page.get("textarea").value, "fast, and mine");
});

test("typing in the open file gives up the one asked for before", async (t) => {
  const slow = Promise.withResolvers();
  const page = await files(t, (method, route, path) =>
    route !== "/content" ? [file("fast.txt"), file("slow.txt")] : path === "slow.txt" ? slow.promise : new Response("fast"));
  await page.open("fast.txt");
  await page.open("slow.txt");
  await page.fill("textarea", "fast, and mine");
  await page.settle(() => slow.resolve(new Response("slow")));
  assert.equal(page.get("textarea").value, "fast, and mine");
});

test("a file saved from the editor keeps its line endings", async (t) => {
  let disk = "motd=hi\r\nport=1\r\nseed=2\r\n";
  const page = await files(t, (method, route, path, body) =>
    method === "PUT" ? void (disk = body) : route === "/content" ? new Response(disk) : [file("a.cfg")]);
  await page.open("a.cfg");
  assert.equal(page.get("textarea").value, "motd=hi\nport=1\nseed=2\n");
  await page.fill("textarea", "motd=hi\nport=9\nmore=3\nseed=2\n");
  await page.click("button.primary");
  assert.equal(disk, "motd=hi\r\nport=9\r\nmore=3\r\nseed=2\r\n");
  // A second save goes from what the first wrote.
  await page.fill("textarea", "motd=hi\nport=9\nmore=3\nseed=2\nlast");
  // What was typed and taken back leaves nothing to save.
  await page.fill("textarea", "motd=hi\nport=9\nmore=3\nseed=2\n");
  assert.equal(page.get("button.primary").disabled, true);
  await page.fill("textarea", "port=9\nmore=3\nseed=2\nlast");
  await page.click("button.primary");
  assert.equal(disk, "port=9\r\nmore=3\r\nseed=2\r\nlast");
});

test("lines that were not changed keep each their own ending", async (t) => {
  const [{ keepLineEndings: keep }] = await load(t, "/src/text.ts");
  assert.equal(keep("a\r\nb\nc\rd\n", "a\nb\nx\nc\nd\n"), "a\r\nb\nx\nc\rd\n");
  assert.equal(keep("a\nb\n", "a\nc\n"), "a\nc\n");
  assert.equal(keep("a\r\nb", "a\nb\nc"), "a\r\nb\r\nc");
  assert.equal(keep("a\r\na\r\na\r\n", "a\na\n"), "a\r\na\r\n");
  assert.equal(keep("a\r\nb\r\n", ""), "");
});
