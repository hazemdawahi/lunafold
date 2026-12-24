import type { MachineStatus, Settings } from "../../contract.ts";
import type { Fact } from "./facts.ts";

// The daily limit on servers in words: what their API key may cost. A day starts at midnight UTC (contracts/modes.md §11).
// How long a server is on has no limit here: it is the owner's own.

type Limits = Pick<Settings, "apiSpendDailyMaxUsd">;

const dollars = (n: number, cents = false): string => `$${cents || !Number.isInteger(n) ? n.toFixed(2) : n.toLocaleString("en-US")}`;

/** "$25 of API spend": "a day" is in the name of its row. */
export const limitsWords = (l: Limits): string => (l.apiSpendDailyMaxUsd > 0 ? `${dollars(l.apiSpendDailyMaxUsd)} of API spend` : "None");

/** What an API key has paid for on a server today, against the limit: "$1.25 of $25 API". Nothing where it paid for nothing. */
export function todayFacts(s: MachineStatus, l: Limits): Fact[] {
  const spent = s.usageToday?.apiCostUsd ?? 0;
  if (!(spent > 0)) return [];
  return [{ label: "Today", value: `${dollars(spent, true)}${l.apiSpendDailyMaxUsd > 0 ? ` of ${dollars(l.apiSpendDailyMaxUsd)}` : ""} API` }];
}
