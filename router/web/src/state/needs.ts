import { useEffect, useMemo } from "react";
import { D, type DeploymentStatus, type Entry, type GuardConfirmation, type JoinRequest, type PendingElicitation, type PendingPermission, type ServerAdd, type SessionDetail, type SessionRequest, type SessionSummary, type TrustCard, type WarningCode } from "../contract.ts";
import { isApiError } from "../api/errors.ts";
import { filesApi } from "../api/routes.ts";
import { backoffDelay } from "../lib/backoff.ts";
import { addsOf, asksOwner, stoppedOnItsWay, useAdds } from "./adds.ts";
import { app, filesChanged, whenSignedOut } from "./app.ts";
import { openRequests } from "./details.ts";
import { joins } from "./joins.ts";
import { continueOn, machinesOf, startWaitsFor, waitsFor, type Machine } from "./machines.ts";
import { turnsOn } from "./powerState.ts";
import { pauseNeedsOwner, requestNeedsOwner, type SessionMap } from "./sessions.ts";
import { createStore, useStore } from "./store.ts";
import { diskFull, placeWarnings, type PlacedWarning } from "./warnings.ts";

// What needs the owner, in one list: Home shows it, and its length is the one count of the app (contracts/DECISIONS.md
// D-410). A session has one card however many requests it has open: the oldest is asked first, the next one comes after
// it. So the count is the same before and after the requests' own words have arrived.

export type Need = { key: string; at: number } & (
  /** A new computer shows a number and waits for it. */
  | { kind: "join"; join: JoinRequest }
  /**
   * A session that waits for a machine that is away, and the one that could go on with it now. Where there is none (`to`
   * is null) only waking the computer helps: that is one card for all that wait for it, `more` beside this session.
   */
  | { kind: "asleep"; session: SessionSummary; waitsFor: Machine | null; to: Machine | null; more: number }
  | { kind: "permission"; session: SessionSummary; request: PendingPermission; more: number }
  | { kind: "question"; session: SessionSummary; request: PendingElicitation; more: number }
  /** An agent waits, and what it asks is not here (yet). */
  | { kind: "asks"; session: SessionSummary; more: number }
  | { kind: "asks_in_terminal"; session: SessionSummary; ask: string }
  /** A folder with commands of its own: of a session, or of a new session that has not started. */
  | { kind: "trust"; session: SessionSummary | null; request: SessionRequest | null; trust: TrustCard | null }
  /** Paused for a reason only the owner can end, or stopped by an error. */
  | { kind: "stopped"; session: SessionSummary }
  /**
   * A new session that waits: for what only the owner can change (Claude's sign-in, today's limit), or for its machine,
   * where he can take it back. No other place of the page has it. `on` is the machine, where it is known.
   */
  | { kind: "start_waits"; request: SessionRequest; on: Machine | null }
  /** A new session that could not start. A hub that lists it keeps it until the owner has closed it. */
  | { kind: "not_started"; request: SessionRequest }
  /** A new server that shows its word and waits for the owner, and one whose add stopped on its way (adds.ts). */
  | { kind: "server_asks" | "server_stopped"; add: ServerAdd }
  | { kind: "held_delete"; guard: GuardConfirmation }
  | { kind: "two_versions"; ns: string; copy: Entry }
  | { kind: "many_versions"; copies: ReadonlyArray<{ ns: string; copy: Entry }> }
  | { kind: "warning"; warning: PlacedWarning }
);

export type NeedKind = Need["kind"];

/** What an agent asks has one rank, so that a card stays where it is when the words of its request arrive. */
const RANK: Record<NeedKind, number> = { join: -1, asleep: 0, permission: 1, question: 1, asks: 1, asks_in_terminal: 1, trust: 2, server_asks: 2, stopped: 3, start_waits: 3, not_started: 3, server_stopped: 3, held_delete: 4, two_versions: 5, many_versions: 5, warning: 6 };
/** What only a machine can set going again comes after what a tap here can. */
const rankOf = (n: Need): number => ((n.kind === "asleep" && n.to === null) || (n.kind === "start_waits" && !requestNeedsOwner(n.request)) ? RANK.stopped + 0.5 : RANK[n.kind]);

/** The sign-in of an agent: the page without sessions of our own starts none, and asks nothing about it. */
const ABOUT_SIGN_IN: ReadonlySet<string> = new Set<WarningCode>(["multiple_credentials", "agent_auth_failed"]);

/** More files than this that changed on two machines are one card. */
const COPIES_MAX = 3;

export interface NeedsInput {
  sessions: SessionMap;
  requests: readonly SessionRequest[];
  details: Readonly<Record<string, SessionDetail>>;
  machines: readonly Machine[];
  guards: readonly GuardConfirmation[];
  /** Files that two machines changed at once, by space. */
  copies: Readonly<Record<string, readonly Entry[]>>;
  warnings: readonly PlacedWarning[];
  /** The computers that ask to join. */
  joins?: readonly JoinRequest[];
  /** The new servers that are not there yet. */
  adds: readonly ServerAdd[];
}

function ofSession(s: SessionSummary, input: NeedsInput): Need | null {
  const [key, at] = [`session:${s.sessionId}`, s.lastActivityAt];
  if (s.pausedReason === "trust_needed") return { key, at, kind: "trust", session: s, request: null, trust: input.details[s.sessionId]?.trust ?? null };
  const { terminalAsk } = s;
  if (s.pendingInputs > 0) {
    const detail = input.details[s.sessionId];
    // More requests in the detail than wait now: some are answered, and only a newer detail says which.
    const d = detail && detail.permissions.length + detail.elicitations.length <= s.pendingInputs ? detail : undefined;
    const more = s.pendingInputs - 1;
    const [permission, question] = [d?.permissions[0], d?.elicitations[0]];
    if (permission && (!question || permission.requestedAt <= question.requestedAt)) return { key, at, kind: "permission", session: s, request: permission, more };
    if (question) return { key, at, kind: "question", session: s, request: question, more };
    return { key, at, kind: "asks", session: s, more };
  }
  if (terminalAsk) return { key, at, kind: "asks_in_terminal", session: s, ask: terminalAsk };
  if (s.state === "paused") {
    if (pauseNeedsOwner(s.pausedReason)) return { key, at, kind: "stopped", session: s };
    // It waits for a machine. It can go on somewhere else, or the owner wakes his computer; for a server he can only wait.
    const [on, to] = [waitsFor(s, input.machines), continueOn(s, input.machines)];
    // The owner switched it off or on himself: the session waits for that, and its row says so.
    if (on?.power && (!turnsOn(on.power) || on.power.state === "off")) return null;
    if (to) return { key, at, kind: "asleep", session: s, waitsFor: on, to, more: 0 };
    const away = s.pausedReason === "laptop_away" && (on?.state === "asleep" || on?.state === "offline");
    return away ? { key: `away:${on.id}`, at, kind: "asleep", session: s, waitsFor: on, to: null, more: 0 } : null;
  }
  return s.state === "error" ? { key, at, kind: "stopped", session: s } : null;
}

/** Two sessions that wait for the same computer: one card, which names the one used last and stands where the first one did. */
function together(a: Need, b: Need): Need {
  if (a.kind !== "asleep" || b.kind !== "asleep") return b;
  const last = a.session.lastActivityAt >= b.session.lastActivityAt ? a : b;
  return { ...last, at: Math.min(a.at, b.at), more: a.more + b.more + 1 };
}

/** Everything that waits for the owner, by kind and, inside a kind, the oldest first: a card never moves under a finger. */
export function needsOf(input: NeedsInput): Need[] {
  const ofSessions = new Map<string, Need>();
  for (const s of Object.values(input.sessions)) {
    const need = s.archived ? null : ofSession(s, input);
    const same = need && ofSessions.get(need.key);
    if (need) ofSessions.set(need.key, same ? together(same, need) : need);
  }
  const out = [...ofSessions.values()];
  for (const r of input.requests) {
    const [key, at] = [`request:${r.requestId}`, r.updatedAt];
    if (r.state === "failed") out.push({ key, at, kind: "not_started", request: r });
    else if (r.pausedReason && r.pausedReason !== "trust_needed") {
      const on = startWaitsFor(r, input.machines);
      // A server that the owner has just started has it in a moment.
      if (on?.power?.state !== "starting") out.push({ key, at, kind: "start_waits", request: r, on });
    }
    else out.push({ key, at, kind: "trust", session: null, request: r, trust: r.trust ?? null });
  }
  for (const j of input.joins ?? []) if (j.state === "asks") out.push({ key: `join:${j.requestId}`, at: j.expiresAt, kind: "join", join: j });
  for (const add of input.adds) if (asksOwner(add) || stoppedOnItsWay(add)) out.push({ key: `add:${add.addId}`, at: add.createdAt, kind: asksOwner(add) ? "server_asks" : "server_stopped", add });
  for (const g of input.guards) out.push({ key: `guard:${g.confirmationId}`, at: g.createdAt, kind: "held_delete", guard: g });
  const copies = Object.entries(input.copies).flatMap(([ns, list]) => list.map((copy) => ({ ns, copy })));
  if (copies.length > COPIES_MAX) out.push({ key: "copies", at: 0, kind: "many_versions", copies });
  else for (const { ns, copy } of copies) out.push({ key: `copy:${ns}:${copy.path}`, at: copy.conflictOf?.at ?? copy.committedAt, kind: "two_versions", ns, copy });
  // The hub gives a warning no time: they keep its order.
  input.warnings.forEach((warning, i) => warning.place.at === "needs" && out.push({ key: `warning:${warning.key}`, at: diskFull(warning.seen) ? -1 : i, kind: "warning", warning }));
  return out.sort((a, b) => rankOf(a) - rankOf(b) || a.at - b.at || a.key.localeCompare(b.key));
}

// Files that two machines changed at once: one list a space, asked for once the page shows and again when the hub says
// that another one appeared, or when this page has settled one.

interface TwoVersionsState {
  byNs: Readonly<Record<string, readonly Entry[]>>;
  /** The files themselves, by `fileKey`: null for one that is gone, "unknown" when the hub did not say. */
  files: Readonly<Record<string, Entry | null | "unknown">>;
}

export const twoVersions = createStore<TwoVersionsState>({ byNs: {}, files: {} });

export async function loadTwoVersions(ns: string): Promise<void> {
  const items: Entry[] = [];
  let cursor: string | null = null;
  do {
    const page = await filesApi.conflicts(ns, cursor);
    items.push(...page.items);
    cursor = page.nextCursor;
  } while (cursor);
  twoVersions.set((s) => ({ byNs: { ...s.byNs, [ns]: items } }));
  // The few that have a card each name both machines: the other one is known before the card opens.
  if (items.length <= COPIES_MAX) for (const copy of items) void fileOf(ns, copy).catch(() => undefined);
}

const pathOf = (copy: Entry): string => copy.conflictOf?.path ?? copy.path;
const fileKey = (ns: string, copy: Entry): string => `${ns}:${pathOf(copy)}`;

/** Asks the hub for the file itself of a copy; null when it is gone, and the copy is the only version left. */
export async function fileOf(ns: string, copy: Entry): Promise<Entry | null> {
  const say = (file: Entry | null | "unknown") => twoVersions.set((s) => ({ files: { ...s.files, [fileKey(ns, copy)]: file } }));
  try {
    const file = await filesApi.entry(ns, pathOf(copy));
    say(file);
    return file;
  } catch (e) {
    const gone = isApiError(e, "not_found");
    say(gone ? null : "unknown");
    if (gone) return null;
    throw e;
  }
}

/** The same for a card: undefined while it is on its way. */
export function useFileOf(ns: string, copy: Entry): Entry | null | "unknown" | undefined {
  const files = useStore(twoVersions, (s) => s.files);
  const key = fileKey(ns, copy);
  useEffect(() => {
    if (!(key in twoVersions.get().files)) void fileOf(ns, copy).catch(() => undefined);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- `key` stands for the file
  }, [key]);
  return files[key];
}

/** Takes a settled copy off the list at once; what comes back puts it there again. */
export function takeCopy(ns: string, path: string): () => void {
  const before = twoVersions.get().byNs[ns];
  if (!before) return () => undefined;
  twoVersions.set((s) => ({ byNs: { ...s.byNs, [ns]: before.filter((e) => e.path !== path) } }));
  return () => twoVersions.set((s) => ({ byNs: { ...s.byNs, [ns]: before } }));
}

const watched = new Set<string>();
/** The next try of a folder whose list did not come. */
const again = new Map<string, ReturnType<typeof setTimeout>>();

export function forgetTwoVersions(): void {
  for (const t of again.values()) clearTimeout(t);
  again.clear();
  watched.clear();
  twoVersions.set({ byNs: {}, files: {} });
}
whenSignedOut(forgetTwoVersions);

/** `files.conflict` reaches this page as a change without a number (state/app.ts). */
const NEW_COPY = -1;

/** Follows the copies of every linked folder; the shell calls it once, when its first screen shows. */
export function watchTwoVersions(): () => void {
  let live = true;
  const load = (ns: string, tries = 0) => {
    clearTimeout(again.get(ns));
    again.delete(ns);
    void loadTwoVersions(ns).catch(() => {
      if (!live) return void watched.delete(ns);
      if (!watched.has(ns)) return;
      // Asked, and no answer: the count goes on without them, and the page asks again after a while, not at its next change.
      if (!twoVersions.get().byNs[ns]) twoVersions.set((s) => ({ byNs: { ...s.byNs, [ns]: [] } }));
      again.set(
        ns,
        setTimeout(() => load(ns, tries + 1), Math.max(D.reconnectBaseMs, backoffDelay(tries + 1))),
      );
    });
  };
  const all = () => {
    if (app.get().stale || app.get().auth !== "signed_in") return;
    for (const { spaceId } of app.get().status?.spaces ?? []) {
      if (watched.has(spaceId)) continue;
      watched.add(spaceId);
      load(spaceId);
    }
  };
  all();
  let was = app.get().conn.kind;
  let lost = false;
  const offStatus = app.subscribe((s) => {
    all();
    if (s.conn.kind === was) return;
    if (was === "open") lost = true;
    was = s.conn.kind;
    // Back after a break: what the hub said meanwhile did not reach this page.
    if (was !== "open" || !lost) return;
    lost = false;
    for (const ns of watched) load(ns);
  });
  const offFiles = filesChanged.on((e) => {
    if (e.seq === NEW_COPY && watched.has(e.namespace)) load(e.namespace);
  });
  return () => {
    live = false;
    for (const [ns, t] of again) {
      clearTimeout(t);
      watched.delete(ns);
    }
    again.clear();
    offStatus();
    offFiles();
  };
}

const NO_GUARDS: GuardConfirmation[] = [];

/**
 * The one count. Until the hub has answered it is last time's. The files that two machines changed are asked for a
 * moment later: until they are known the count does not fall under last time's, or it would go from 7 to 6 and back at
 * every start.
 */
export function countOf(needs: number, last: number, loading: boolean, copiesKnown: boolean): number {
  return loading ? last : copiesKnown ? needs : Math.max(last, needs);
}

/**
 * What needs the owner now. `loading` until the hub has answered; `copiesKnown` once it has also said which files two
 * machines changed. While `count` is more than there are needs, the rest is on its way.
 */
export function useNeeds(): { needs: Need[]; count: number; loading: boolean; copiesKnown: boolean } {
  const status = useStore(app, (s) => s.status);
  const sessions = useStore(app, (s) => s.sessions);
  const requests = useStore(app, (s) => s.requests);
  const ours = useStore(app, (s) => s.ourSessions);
  const loading = useStore(app, (s) => s.stale || !s.sessionsLoaded || s.status === null);
  const last = useStore(app, (s) => s.lastNeeds);
  const details = useStore(openRequests, (s) => s.byId);
  const copies = useStore(twoVersions, (s) => s.byNs);
  const asking = useStore(joins, (s) => s.list);
  const adds = useAdds();
  const needs = useMemo(() => listOf(ours, status, sessions, requests, details, copies, asking, adds), [ours, status, sessions, requests, details, copies, asking, adds]);
  const copiesKnown = status !== null && status.spaces.every((s) => copies[s.spaceId] !== undefined);
  return { needs, count: countOf(needs.length, last, loading, copiesKnown), loading, copiesKnown };
}

/** The same list outside of a component. */
export function needsNow(): Need[] {
  const s = app.get();
  return listOf(s.ourSessions, s.status, s.sessions, s.requests, openRequests.get().byId, twoVersions.get().byNs, joins.get().list, addsOf(s.status));
}

function listOf(ours: boolean, status: DeploymentStatus | null, sessions: SessionMap, requests: readonly SessionRequest[], details: NeedsInput["details"], copies: NeedsInput["copies"], asking: readonly JoinRequest[], adds: NeedsInput["adds"]): Need[] {
  const machines = machinesOf(status, sessions);
  const warnings = placeWarnings(status, { machines, sessions, now: Date.now() }).filter((w) => ours || !ABOUT_SIGN_IN.has(w.warning.code));
  return needsOf({ sessions, requests, details, copies, joins: asking, adds, machines, guards: status?.guards ?? NO_GUARDS, warnings });
}
