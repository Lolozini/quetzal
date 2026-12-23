// The front's tests run on Node's own runner. Vite, which builds the panel, loads
// its modules, so that they are compiled as they are for the browser.
import { fileURLToPath } from "node:url";
import { createServer } from "vite";

// load returns the modules at these paths ("/src/api.ts"), from one graph: a
// module two of them import is the same for both. t is the running test.
export async function load(t, ...paths) {
  const server = await createServer({
    root: fileURLToPath(new URL("..", import.meta.url)),
    server: { middlewareMode: true, ws: false, watch: null },
    appType: "custom",
    logLevel: "error",
  });
  t.after(() => server.close());
  return Promise.all(paths.map((p) => server.ssrLoadModule(p)));
}

// translator is t() in French, as the panel has it.
export function translator(fr) {
  return (key, vars = {}) =>
    Object.entries(vars).reduce((s, [k, v]) => s.replaceAll(`{${k}}`, String(v)), fr[key] ?? key);
}
