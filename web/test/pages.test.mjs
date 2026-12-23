import assert from "node:assert/strict";
import { test } from "node:test";
import { createElement } from "react";
import { renderToString } from "react-dom/server";
import { load } from "./harness.mjs";

// What a page needs from a browser to be written out once.
globalThis.localStorage = { getItem: () => null, setItem: () => {} };
globalThis.window = globalThis;

// The pages seen before the panel had no main region and no heading: a screen
// reader had nothing to go to, and no word of where it was.
test("the entry pages have a main region, one heading and a named language menu", async (t) => {
  const [{ LocaleProvider }, { Auth }, { ResetPassword }, { ConfirmEmail }, { Invite }] =
    await load(t, "/src/i18n.tsx", "/src/components/Auth.tsx",
      "/src/components/ResetPassword.tsx", "/src/components/ConfirmEmail.tsx", "/src/components/Invite.tsx");
  const nothing = () => {};
  for (const [lang, name, page, title] of [
    ["en-US", "sign in", createElement(Auth, { setupNeeded: false, onAuthed: nothing }), "Sign in"],
    ["fr-FR", "sign in", createElement(Auth, { setupNeeded: false, onAuthed: nothing }), "Se connecter"],
    ["fr-FR", "setup", createElement(Auth, { setupNeeded: true, onAuthed: nothing }), "Créer le compte administrateur"],
    ["fr-FR", "reset", createElement(ResetPassword, { token: "x", onDone: nothing }), "Choisissez un nouveau mot de passe"],
    ["fr-FR", "confirmation", createElement(ConfirmEmail, { token: "x", onDone: nothing }), "Confirmer cette adresse e-mail"],
    ["fr-FR", "invitation", createElement(Invite, { token: "x", user: null, onAuthed: nothing, onDone: nothing }), "Invitation"],
  ]) {
    Object.defineProperty(globalThis, "navigator", { value: { language: lang }, configurable: true });
    const html = renderToString(createElement(LocaleProvider, null, page));
    assert.equal(html.match(/<main/g)?.length, 1, `${name}: main regions`);
    assert.deepEqual([...html.matchAll(/<h1[^>]*>([^<]*)</g)].map((m) => m[1]), [title], `${name}: headings`);
    if (html.includes("<select")) {
      assert.ok(html.includes(lang === "fr-FR" ? 'aria-label="Langue"' : 'aria-label="Language"'), `${name}: language menu`);
    }
  }
});
