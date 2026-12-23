import { ReactNode } from "react";
import { Lockup } from "./Brand";

// EntryPage is a page seen before the panel itself: signing in, a link from a
// mail. Its title is for a screen reader's outline, the card below saying it
// already.
export function EntryPage({ title, children }: { title: string; children: ReactNode }) {
  return (
    <main className="center auth">
      <h1 className="sr-only">{title}</h1>
      <Lockup stacked />
      {children}
    </main>
  );
}
