import type { DeploymentStatus, JoinRequest } from "../contract.ts";
import { app, whenSignedOut } from "./app.ts";
import { createStore } from "./store.ts";

// The computers that ask to join (contracts/auth.md §4.7), as the hub's status lists them. One card at a time asks for the
// number, over whatever the page shows (ui/machines/JoinCard.tsx); one that was closed waits on Home (needs.ts). Here is
// what every page has from its start; joining.ts, with what becomes of them, comes with the first computer that asks.

export interface Joins {
  /** Those whose time is not over, the oldest number first: one that shows a new number goes behind the others. */
  list: readonly JoinRequest[];
  /** The owner closed their card on this page. */
  closed: ReadonlySet<string>;
  /** Answered on this page: it goes on saying what becomes of them. */
  mine: ReadonlySet<string>;
}

const NOTHING: Joins = { list: [], closed: new Set(), mine: new Set() };
export const joins = createStore<Joins>(NOTHING);

/** The one whose card shows now: first what this page has just answered, then whose number is the oldest. */
export function joinShown({ list, closed, mine }: Joins): JoinRequest | null {
  const open = list.filter((j) => !closed.has(j.requestId));
  return open.find((j) => j.state === "approved" && mine.has(j.requestId)) ?? open.find((j) => j.state === "asks") ?? null;
}

/** Follows the hub's list from the first computer that asks on. The page calls it once (ui/App.tsx). */
export function watchJoins(): () => void {
  let ends: (() => void) | undefined;
  let seen: DeploymentStatus | null = null;
  let loads = false;
  let over = false;
  const look = (): void => {
    const { status } = app.get();
    if (loads || status === seen) return;
    seen = status;
    if (!status?.joins?.length) return;
    loads = true;
    // A download that failed is tried again with the hub's next status.
    void import("./joining.ts").then((m) => void (over || (ends = m.follow())), () => void (loads = false));
  };
  look();
  const off = app.subscribe(look);
  return () => {
    over = true;
    off();
    ends?.();
  };
}

whenSignedOut(() => joins.set(NOTHING));
