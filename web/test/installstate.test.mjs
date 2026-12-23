import assert from "node:assert/strict";
import { test } from "node:test";
import { load, translator } from "./harness.mjs";

// The states of internal/api (describeContainerState) and of the kept log.
test("a setup step's state is in the panel's language", async (t) => {
  const [{ installState }, { fr }] = await load(t, "/src/installstate.ts", "/src/locales/fr.ts");
  for (const [state, want] of [
    ["running", "en cours"],
    ["completed", "terminé"],
    ["waiting: PodInitializing", "en attente : PodInitializing"],
    ["failed: Error (exit code 22)", "échec : Error (code de sortie 22)"],
    ["failed:  (exit code 1)", "échec :  (code de sortie 1)"],
    ["something new", "something new"],
  ]) {
    assert.equal(installState(state, translator(fr)), want);
    assert.equal(installState(state, translator({})), state);
  }
});
