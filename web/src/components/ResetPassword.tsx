import { useId, FormEvent, useState } from "react";
import { api, errorMessage } from "../api";
import { useT } from "../i18n";
import { EntryPage } from "./EntryPage";

// ResetPassword is shown when the app loads with a #reset=<token> link from a
// password-reset email. On success it returns to the login screen.
export function ResetPassword({ token, onDone }: { token: string; onDone: () => void }) {
  const fieldId = useId();
  const { t } = useT();
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const [error, setError] = useState("");
  const [done, setDone] = useState(false);
  const [busy, setBusy] = useState(false);

  async function submit(e: FormEvent) {
    e.preventDefault();
    setError("");
    if (password.length < 8) {
      setError(t("Password must be at least 8 characters."));
      return;
    }
    if (password !== confirm) {
      setError(t("Passwords don't match."));
      return;
    }
    setBusy(true);
    try {
      await api.resetPassword(token, password);
      setDone(true);
    } catch (err) {
      setError(errorMessage(err, t));
    } finally {
      setBusy(false);
    }
  }

  return (
    <EntryPage title={t("Choose a new password")}>
      <form className="card" style={{ width: 360 }} onSubmit={submit}>
        {done ? (
          <>
            <p className="muted">{t("Your password has been reset.")}</p>
            <button type="button" className="primary" style={{ marginTop: 16, width: "100%" }} onClick={onDone}>
              {t("Back to sign in")}
            </button>
          </>
        ) : (
          <>
            <p className="muted">{t("Choose a new password")}</p>
            <label htmlFor={`${fieldId}-password`}>{t("New password")}</label>
            <input id={`${fieldId}-password`}
              type="password"
              autoComplete="new-password"
              minLength={8}
              required
              aria-describedby={`${fieldId}-password-help`}
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              autoFocus
            />
            <p id={`${fieldId}-password-help`} className="muted">{t("Password must be at least 8 characters.")}</p>
            <label htmlFor={`${fieldId}-confirm-password`}>{t("Confirm password")}</label>
            <input id={`${fieldId}-confirm-password`}
              type="password"
              autoComplete="new-password"
              value={confirm}
              onChange={(e) => setConfirm(e.target.value)}
            />
            {error && <div className="error" role="alert">{error}</div>}
            <button className="primary" style={{ marginTop: 16, width: "100%" }} disabled={busy}>
              {busy ? "…" : t("Reset password")}
            </button>
            <button
              type="button"
              className="link"
              style={{ marginTop: 8, width: "100%" }}
              onClick={onDone}
            >
              {t("Cancel")}
            </button>
          </>
        )}
      </form>
    </EntryPage>
  );
}
