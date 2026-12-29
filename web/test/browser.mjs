// A page for the tests that use a component: they click and type in it, and
// choose what the API answers, and when.
import { act, createElement } from "react";
import { JSDOM } from "jsdom";
import { load } from "./harness.mjs";

// open loads the module at path and puts up an empty page. answer(method, url,
// body) says what the API gives: a value, sent as JSON, a Response, or a promise
// of either. The page's dialogs give back page.confirm and page.prompt, and what
// they asked is in page.asked.
export async function open(t, path, answer, { lang = "en-US" } = {}) {
  const dom = new JSDOM('<!doctype html><body><div id="root"></div></body>', { url: "http://panel.test/", pretendToBeVisual: true });
  const { window } = dom;
  const page = { window, document: window.document, asked: [], calls: [], confirm: true, prompt: null };
  window.confirm = (q) => (page.asked.push(q), page.confirm);
  window.prompt = (q) => (page.asked.push(q), page.prompt);
  Object.defineProperty(window.navigator, "language", { value: lang });
  for (const name of ["window", "document", "navigator", "localStorage", "sessionStorage", "HTMLElement", "Element", "Node", "Event", "CustomEvent"]) {
    Object.defineProperty(globalThis, name, { value: name === "window" ? window : window[name], configurable: true, writable: true });
  }
  globalThis.IS_REACT_ACT_ENVIRONMENT = true;
  globalThis.fetch = async (url, { method = "GET", body } = {}) => {
    page.calls.push({ method, url: String(url), body });
    const got = await answer(method, String(url), body);
    return got instanceof Response ? got : Response.json(got ?? null);
  };

  // React looks for the page when it is loaded.
  const { createRoot } = await import("react-dom/client");
  const [{ LocaleProvider }, module] = await load(t, "/src/i18n.tsx", path);
  const root = createRoot(page.document.getElementById("root"));
  t.after(async () => {
    await act(async () => root.unmount());
    window.close();
  });

  page.module = module;
  page.show = (name, props) => act(async () => root.render(createElement(LocaleProvider, null, createElement(module[name], props))));
  // settle runs what is under way: a promise the test has just resolved.
  page.settle = (fn = () => {}) => act(async () => { await fn(); await new Promise((r) => setTimeout(r)); });
  page.all = (selector, text) => [...page.document.querySelectorAll(selector)].filter((e) => text === undefined || e.textContent.trim() === text);
  page.get = (selector, text) => {
    const [found, ...more] = page.all(selector, text);
    if (!found || more.length) throw new Error(`${more.length + (found ? 1 : 0)} × ${selector} ${text ?? ""}\n${page.text()}`);
    return found;
  };
  page.click = (selector, text) => {
    const e = typeof selector === "string" ? page.get(selector, text) : selector;
    return page.settle(() => e.click());
  };
  // fill types value in a field, or picks it in a list.
  page.fill = (selector, value) => {
    const e = typeof selector === "string" ? page.get(selector) : selector;
    return page.settle(() => {
      Object.getOwnPropertyDescriptor(Object.getPrototypeOf(e), "value").set.call(e, value);
      e.dispatchEvent(new window.Event(e.tagName === "SELECT" ? "change" : "input", { bubbles: true }));
    });
  };
  page.text = () => page.document.body.textContent;
  // sent lists the requests that change something.
  page.sent = () => page.calls.filter((c) => c.method !== "GET");
  return page;
}

// refusal is an error of the API.
export const refusal = (status, code, error = code, params) => Response.json({ error, code, params }, { status });
