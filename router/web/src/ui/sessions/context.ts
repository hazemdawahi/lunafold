import { createContext, useContext } from "react";
import type { SessionSummary } from "../../contract.ts";
import type { Machine } from "../../state/machines.ts";

/** What a card or a line in the conversation needs to know of its session. The passages themselves do not read it, so a
 *  change of the session draws only the cards again. */
export interface HereValue {
  sessionId: string;
  session: SessionSummary | null;
  machines: readonly Machine[];
}

export const Here = createContext<HereValue>({ sessionId: "", session: null, machines: [] });
export const useHere = (): HereValue => useContext(Here);
