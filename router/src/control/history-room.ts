// Earlier versions of files give way before anything waits (state.md §7.2, D-808): how far the one time of the log,
// `from`, goes when the stored bytes near the budget. What gave way is hidden from then on, and GC takes its contents.
import { DEFAULTS, type CommitRequest } from "../../../contracts/ts/src/index.ts";
import { DAY_MS } from "../lib/clock.ts";
import type { App } from "./app.ts";

/** Whether the stored bytes are so near the budget that history gives way. */
export function historyIsDue(app: App): boolean {
  return app.storageBytes() * 100 >= app.settings().storageBudgetBytes * DEFAULTS.historyGivePercent;
}

/**
 * Moves the time forward by a day at once, until what stays would be under historyGiveUntilPercent of the budget. A day
 * whose versions free nothing keeps them. `held` are the requests of pending guards. Returns whether something gave way.
 */
export function giveWay(app: App, held: CommitRequest[], at: number): boolean {
  const { log } = app.files;
  const { from } = log;
  const latest = at - DEFAULTS.historyGiveMinDays * DAY_MS;
  const stays = app.maintenance.namedNow(held);
  /** Blobs that only replaced versions name: their size, and when the last of those was replaced. */
  const old = new Map<string, { size: number; until: number }>();
  log.eachVersion((e, beyond, replacedAt) => {
    if (beyond || replacedAt < from) return;
    for (const c of e.chunks ?? []) {
      if (replacedAt === Infinity) stays.add(c.sha256);
      else if (!stays.has(c.sha256)) old.set(c.sha256, { size: c.size, until: Math.max(old.get(c.sha256)?.until ?? 0, replacedAt) });
    }
  });
  const free = [...old].filter(([sha, b]) => !stays.has(sha) && b.until < latest).map(([, b]) => b).sort((a, b) => a.until - b.until);
  if (free.length === 0) return false;
  const enough = (app.settings().storageBudgetBytes * DEFAULTS.historyGiveUntilPercent) / 100;
  let left = app.storageBytes();
  let to = from;
  let next = Math.max(from, free[0]!.until);
  for (let i = 0; i < free.length && left >= enough; ) {
    next = Math.min(next + DAY_MS, latest);
    for (; i < free.length && free[i]!.until < next; i++) {
      left -= free[i]!.size;
      to = next;
    }
  }
  if (to === from) return false;
  log.from = to;
  app.statusChanged();
  return true;
}
