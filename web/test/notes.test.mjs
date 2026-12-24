import assert from "node:assert/strict";
import { test } from "node:test";
import { load, translator } from "./harness.mjs";

test("a message reads in the page's language, its cause included", async (t) => {
  const [{ noteText }, { fr }] = await load(t, "/src/notes.ts", "/src/locales/fr.ts");
  const notes = [
    {
      code: "schedule_ran",
      params: { schedule: "nightly" },
      cause: [
        { code: "schedule_task", params: { step: 1, action: "stop" }, cause: [{ code: "task_ok" }] },
        {
          code: "schedule_task",
          params: { step: 2, action: "backup", aborted: true },
          cause: [{ code: "task_failed", cause: [{ code: "task_backup_failed", cause: [{ code: "database_not_dumped", params: { database: "s1_a" } }] }] }],
        },
      ],
    },
  ];
  const said = noteText(translator(fr), "the server's own sentence", notes).replace(/\u00a0|\u202f/g, " ");
  assert.match(said, /^« nightly » : #1 .+ : ok; #2 .+ : erreur : la sauvegarde a échoué : la base s1_a n’a pas pu être copiée \(suite abandonnée\)$/);
  assert.equal(noteText(translator({}), "", [{ code: "files_selected", params: { files: ["a", "b"], more: 3, to: "old" } }]), "a, b and 3 more -> old");
  assert.equal(noteText(translator({}), "", [{ code: "backup_completed", params: { backup: 4, bytes: 306184192, databases: ["s1_a"] } }]), "backup #4 completed, 292 MiB, with s1_a");
});

test("a message with a code this panel does not know stays whole", async (t) => {
  const [{ noteText }, { fr }] = await load(t, "/src/notes.ts", "/src/locales/fr.ts");
  const say = (notes) => noteText(translator(fr), "in English", notes);
  assert.equal(say([{ code: "server_running" }, { code: "from_a_newer_version" }]), "in English");
  assert.equal(say([{ code: "import_failed", params: {}, cause: [{ code: "from_a_newer_version" }] }]), "in English");
  assert.equal(say(undefined), "in English");
  assert.equal(noteText(translator(fr), undefined, []), "");
});
