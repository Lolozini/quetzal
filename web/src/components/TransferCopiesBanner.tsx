import { useEffect, useState } from "react";
import { api, hasAdminPerm, TransferCopy, User } from "../api";
import { useT } from "../i18n";

const REFRESH_MS = 60_000;

/**
 * TransferCopiesBanner tells an administrator that a server moved to another
 * cluster still has its old copy on the one it came from, once that lasts. The
 * controller goes on trying; a cluster that is gone for good is removed from
 * the panel. Renders nothing for anyone who cannot act on it.
 */
export function TransferCopiesBanner({ user }: { user: User }) {
  const { t } = useT();
  const allowed = hasAdminPerm(user, "servers");
  const [copies, setCopies] = useState<TransferCopy[]>([]);

  useEffect(() => {
    if (!allowed) return;
    let live = true;
    const load = () => {
      api.transferCopies().then((r) => live && setCopies(r.filter((c) => c.late))).catch(() => {
        // The banner is a courtesy: a failed read leaves the last answer.
      });
    };
    load();
    const id = window.setInterval(load, REFRESH_MS);
    return () => {
      live = false;
      window.clearInterval(id);
    };
  }, [allowed]);

  if (!allowed || copies.length === 0) return null;
  return (
    <div className="container">
      <div className="notice warn" role="alert">
        <strong>{t("Servers moved to another cluster still have their old copy")}</strong>
        <div>{copies.map((c) => `${c.server} (${c.cluster})`).join(", ")}</div>
        <div>
          {t("These copies are stopped, and the controller goes on trying to delete them. If a cluster is gone for good, remove it from the clusters.")}
        </div>
      </div>
    </div>
  );
}
