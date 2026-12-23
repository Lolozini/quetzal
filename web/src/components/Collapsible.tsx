import { ReactNode, useState } from "react";

/**
 * Collapsible is a disclosure section (native <details>) with a styled header.
 * It owns its open/closed state so it survives parent re-renders (e.g. the
 * activity log polls every few seconds). Long lists — activity logs, the egg
 * catalog — default to collapsed so they don't stretch the page.
 */
export function Collapsible({
  title,
  count,
  defaultOpen = false,
  onOpen,
  children,
}: {
  title: string;
  count?: number;
  defaultOpen?: boolean;
  onOpen?: () => void; // the reader opens it: not called for one open from the start
  children: ReactNode;
}) {
  const [open, setOpen] = useState(defaultOpen);
  return (
    <details
      className="collapsible"
      open={open}
      onToggle={(e) => {
        const now = e.currentTarget.open;
        if (now && !open) onOpen?.();
        setOpen(now);
      }}
    >
      <summary>
        <span>{title}</span>
        {count != null && <span className="collapsible-count">{count}</span>}
      </summary>
      <div className="collapsible-body">{children}</div>
    </details>
  );
}
