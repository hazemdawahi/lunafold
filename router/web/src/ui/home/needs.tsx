import { useOpenRequests } from "../../state/details.ts";
import type { Need } from "../../state/needs.ts";
import { part } from "../shell/part.tsx";
import { SkeletonAsk } from "./skeletons.tsx";

/** The panel of what needs the owner (NeedsPanel.tsx). It is a download of its own: a day without a need needs none of it. */
export const NeedsPanel = part(() => import("./NeedsPanel.tsx"), (m) => m.NeedsPanel, SkeletonAsk);
/** The shell starts this download with the page (shell/screens.tsx) and knows it by this name. */
export { NeedsPanel as NeedItem };

/** Asks for the words of what waits, once the page shows: the first few cards say what is asked (state/details.ts). */
export function useWordsOf(needs: readonly Need[]): void {
  useOpenRequests(needs.flatMap((n) => ("session" in n && n.session && (n.session.pendingInputs > 0 || n.kind === "trust") ? [n.session.sessionId] : [])));
}
