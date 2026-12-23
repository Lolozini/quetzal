import type { TFunc } from "./i18n";

// installState says a setup step's state in the active language: the API gives
// it in English, with the reason Kubernetes recorded, which stays as it is.
export function installState(state: string, t: TFunc): string {
  const waiting = /^waiting: (.*)$/.exec(state);
  if (waiting) return t("waiting: {reason}", { reason: waiting[1] });
  const failed = /^failed: (.*) \(exit code (\d+)\)$/.exec(state);
  if (failed) return t("failed: {reason} (exit code {code})", { reason: failed[1], code: failed[2] });
  if (state === "running") return t("running");
  if (state === "completed") return t("completed");
  return state;
}
