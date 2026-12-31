// How far a device is behind and why (files-api.md §12, D-682): from its newest report, its connection and the hub's own
// positions. It writes nothing.
import { DEFAULTS, type DeviceAgentFiles, type DeviceSync, type DeviceSyncState, type SyncWaiting } from "../../../contracts/ts/src/index.ts";
import { type NsReport, onlyHowMuch, type SyncReport } from "./reports.ts";

export interface SyncFacts {
  /** The device has a connection, and is awake and heard on it. */
  there: boolean;
  /** Its report is too old to say that it is in sync. */
  old: boolean;
  /** Whoever asks may read names of files. */
  names: boolean;
  /** What waits there for room or for the day, all namespaces together. */
  waiting: SyncWaiting | undefined;
  /** The newest commit of a namespace and how many changes the hub counted in it; null for one that has none yet. */
  position(ns: string): { head_seq: number; changes: number } | null;
  /** When the commit after `applied` was made; null when nobody knows any more. */
  missedAt(ns: string, applied: number): number | null;
}

/** What a namespace can say, the first that counts first. A held delete comes before an error, first copies that wait after all else. */
const SAID = ["folder_missing", "paused", "held", "error", "moving", "waits", "unknown", "in_sync"] as const;
type Said = (typeof SAID)[number];
const stateOf = (said: Said): DeviceSyncState => (said === "held" || said === "waits" ? "waiting" : said);

function say(n: NsReport, level: boolean, old: boolean): Said {
  if (n.state === "paused_root_missing") return "folder_missing";
  if (n.state === "paused") return "paused";
  if (n.state === "guard_pending") return "held";
  // A device of before the rule of config.md §3 names its error, and no state.
  if (n.state === "error" || n.problemCount !== undefined || (n.state === undefined && n.errorCode !== undefined)) return "error";
  if (n.state === "syncing" || !level) return "moving";
  if (n.waits) return "waits";
  return n.state === "idle" && !old ? "in_sync" : "unknown";
}

const least = (times: (number | null | undefined)[]): number | undefined => {
  const known = times.filter((t) => t != null);
  return known.length === 0 ? undefined : Math.min(...known);
};
const sum = (counts: number[]): number => counts.reduce((a, b) => a + b, 0);

export function syncView(report: SyncReport, facts: SyncFacts): DeviceSync {
  const all = report.namespaces.map((n) => {
    const { head_seq: head, changes } = facts.position(n.ns) ?? { head_seq: 0, changes: 0 };
    const lacks = n.applied < head;
    const down = Math.max(n.down + Math.max(0, changes - n.changes), lacks ? 1 : 0);
    const said = say(n, n.up === 0 && down === 0 && n.applied === head, facts.old);
    const state: DeviceSyncState = facts.there ? stateOf(said) : n.up + down > 0 ? "behind" : "unknown";
    return { n, up: n.up, down, said, state, missedAt: lacks ? facts.missedAt(n.ns, n.applied) : null, space: !n.ns.startsWith("agt_") };
  });
  const view: DeviceSync = { reportedAt: report.at, state: "unknown", up: sum(all.map((x) => x.up)), down: sum(all.map((x) => x.down)) };
  if (!facts.there) view.state = view.up + view.down > 0 ? "behind" : "unknown";
  else {
    const first = SAID.find((said) => all.some((x) => x.said === said)) ?? "unknown";
    // Without a folder in it the report says nothing of the owner's files, as when the device refuses the linked one (D-190).
    view.state = first === "in_sync" && !all.some((x) => x.space) ? "unknown" : stateOf(first);
    const about = all.filter((x) => x.said === first);
    const one = about.find((x) => x.space) ?? about[0];
    if (one?.space && !["moving", "unknown", "in_sync"].includes(first)) view.spaceId = one.n.ns;
    if (first === "error" && one?.n.errorCode !== undefined) view.errorCode = one.n.errorCode;
  }
  const noRoom = all.find((x) => x.n.noRoom !== undefined)?.n.noRoom;
  const paused = all.find((x) => x.n.pausedReason !== undefined)?.n;
  const problems = all.flatMap(({ n, space }) => (space ? (n.problems ?? []).map((p) => ({ spaceId: n.ns, ...p })) : [])).sort((a, b) => a.since - b.since);
  const problemCount = sum(all.map((x) => x.n.problemCount ?? 0));
  const agentFiles = all
    .filter((x) => !x.space && x.state !== "in_sync" && x.state !== "unknown")
    .map(({ n, state, up, down }): DeviceAgentFiles => ({ agent: n.ns.slice("agt_".length), state, up, down, ...(state === "error" && n.errorCode !== undefined && { errorCode: n.errorCode }) }));
  const oldestUpAt = least(all.map((x) => (x.up > 0 ? x.n.oldestUpAt : undefined)));
  const behindSince = least(all.map((x) => x.missedAt));
  // The whole device was level when the last of its folders was, so a folder that never was leaves it out.
  const lastSyncAt = all.every((x) => x.n.lastSyncAt !== undefined) ? least(all.map((x) => x.n.lastSyncAt)) : undefined;
  return {
    ...view,
    ...(oldestUpAt !== undefined && { oldestUpAt }),
    ...(behindSince !== undefined && { behindSince }),
    ...(lastSyncAt !== undefined && { lastSyncAt }),
    ...(paused?.pausedUntil !== undefined && { pausedUntil: paused.pausedUntil }),
    ...(paused?.pausedReason !== undefined && { pausedReason: paused.pausedReason }),
    ...(facts.waiting !== undefined && { waiting: facts.names ? facts.waiting : onlyHowMuch(facts.waiting) }),
    ...(facts.names && problems.length > 0 && { problems: problems.slice(0, DEFAULTS.syncProblemsMax) }),
    ...(problemCount > 0 && { problemCount }),
    ...(agentFiles.length > 0 && { agentFiles }),
    ...(noRoom !== undefined && { noRoom }),
  };
}
