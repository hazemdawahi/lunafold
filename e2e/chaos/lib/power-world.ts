// Shared steps and checks of the chaos-power scenarios (docs/chaos/chaos-power.md): sessions, the scripted "tick" turn
// that writes one file at a time, per-side file trees under a scenario folder, and the invariants checked after
// every recovery (no lost or partial files, every turn once, one runner per epoch, convergence).
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { expect } from "vitest";
import type { Laptop, Runner } from "../../src/instances.ts";
import type { CanonicalEvent, Entry, Phone } from "../../src/phone.ts";
import { isAwake } from "../../src/position.ts";
import type { LocalProviderServer } from "../../src/provider-server.ts";
import { CONFLICT_COPY, CONFLICT_WARNINGS, eventRecords, findTranscript, localTree, renderMap, sameTree, sha256, transcriptRecords, treeString, unmatchedViewerPrompts } from "../../src/scenario.ts";
import type { Stack } from "../../src/stack.ts";
import type { Viewer } from "../../src/viewer.ts";
import { sleep, waitFor } from "../../src/wait.ts";
import { expectPromptsRanOnce } from "./network-checks.ts";

export const SYNC_MS = 60_000;
export const HANDOFF_MS = 90_000;
/**
 * How long a frozen or dead laptop can keep a session: leaseTtlMs (60 s) after its last renew, the DO alarm, then the
 * machine's grant and acquire (config.md §9).
 */
export const EXPIRY_MS = 150_000;

export interface LeaseView {
  holderDeviceId: string;
  epoch: number;
  status: string;
  revoke?: { reason: string; when: string } | null;
  /** Router time (ms) the lease expires unless renewed (stream.md Lease). */
  expiresAt?: number;
}

export interface Summary {
  sessionId: string;
  state: string;
  pausedReason: string | null;
  errorReason: string | null;
  where: string;
  runnerDeviceId: string | null;
  lastHolderDeviceId: string | null;
  epoch: number;
  lease: LeaseView | null;
  queueLength: number;
  /** stream.md §7.1: the session's place is the machine and "Switch to laptop" would move it now. */
  canSwitchToLaptop?: boolean;
  /** stream.md §7.1 (D-129): a move to the laptop waits for the running reply to end. */
  switchAtTurnEnd?: boolean;
}

/** The devices of a stack, and the phone. */
export interface Devices {
  s: Stack;
  laptop: Laptop;
  runner: Runner;
  provider: LocalProviderServer;
  phone: Phone;
  laptopId: string;
  machineId: string;
  machineRoot: string;
}

export interface World extends Devices {
  v: Viewer;
}

export async function makeWorld(s: Stack): Promise<World> {
  const { laptop, runner, provider } = s;
  if (laptop === null || runner === null || provider === null) throw new Error("the stack has no devices");
  const v = await s.viewer(["sessions", "status", `files:${s.spaceNs}`]);
  return {
    s,
    laptop,
    runner,
    provider,
    phone: s.phone,
    v,
    laptopId: s.boot.laptop.device.deviceId,
    machineId: s.machine.device.deviceId,
    machineRoot: runner.spaceRoot(s.space.davName),
  };
}

export async function summary(w: World, sid: string): Promise<Summary> {
  return (await w.phone.session(sid)) as unknown as Summary;
}

/** The conversation that the hub holds of a session: its size and version, null while it has none. */
export async function storedConversation(w: World, sid: string): Promise<{ size: number; version: number } | null> {
  type Stored = { size: number; version: number };
  const path = encodeURIComponent(`sessions/${sid}/transcript.jsonl`);
  const r = await w.phone.bearer<Stored & { entry?: Stored }>(w.laptop.deviceToken(), "GET", `/v1/ns/agt_claude/entry?path=${path}`, undefined, [404]);
  return r.status === 404 ? null : (r.body.entry ?? r.body);
}

export async function presence(w: Devices, deviceId: string): Promise<string | undefined> {
  return (await w.phone.devices()).find((d) => d.deviceId === deviceId)?.presence as string | undefined;
}

/** The machine runs and is online (it syncs every space even without a session). */
export async function machineUp(w: Devices): Promise<void> {
  if ((await presence(w, w.machineId)) === "online") return;
  if (isAwake("power")) await w.phone.machineAction("start", {}, [200, 202, 409]);
  else w.provider.start(); // the hub starts no server in this version
  await waitFor(
    "the machine is online",
    async (seen) => {
      const p = await presence(w, w.machineId);
      seen.value = { presence: p, machine: await w.phone.machine() };
      return p === "online" ? true : undefined;
    },
    { timeoutMs: HANDOFF_MS },
  );
}

export async function laptopPresent(w: World, timeoutMs = 60_000): Promise<void> {
  await waitFor(
    "the laptop is present (online and awake)",
    async (seen) => {
      const p = await presence(w, w.laptopId);
      seen.value = p;
      return p === "online" ? true : undefined;
    },
    { timeoutMs },
  );
}

/** The lid closes: the laptop saves and gives back what it runs (test hook will_sleep, handoff.md §3), then its network goes. */
export async function lidCloses(w: World): Promise<void> {
  await w.laptop.control.power("will_sleep");
  await w.laptop.control.network(false);
}

/** The lid opens: the laptop is awake, connected and present again. */
export async function lidOpens(w: World): Promise<void> {
  await w.laptop.control.power("did_wake");
  await w.laptop.control.network(true);
  await w.laptop.waitConnected();
  await laptopPresent(w);
}

/** Waits until the session is idle on `side`, last held there, with an empty queue; an error state fails at once. */
export async function settled(w: World, sid: string, side: "laptop" | "cloud", timeoutMs = HANDOFF_MS): Promise<Summary> {
  const id = side === "laptop" ? w.laptopId : w.machineId;
  return waitFor(
    `session ${sid} idle on the ${side}`,
    async (seen) => {
      const ss = await summary(w, sid);
      seen.value = ss;
      if (ss.state === "error") throw new Error(`session ${sid} is in error: ${JSON.stringify(ss)}`);
      return ss.state === "idle" && ss.lastHolderDeviceId === id && ss.where === side && ss.queueLength === 0 ? ss : undefined;
    },
    { timeoutMs, intervalMs: 250 },
  );
}

/**
 * D-450 (modes.md §1): with the laptop present again the session stays on the machine. It offers "Switch to laptop", and
 * held for `holdMs` nothing moves it: no revoke of the machine's lease, no grant to the laptop.
 */
export async function staysOnMachine(w: World, sid: string, holdMs = 3_000): Promise<Summary> {
  const ss = await waitFor(
    `session ${sid} stays on the machine and offers Switch to laptop`,
    async (seen) => {
      const x = await summary(w, sid);
      seen.value = x;
      if (x.state === "error") throw new Error(`session ${sid} is in error: ${JSON.stringify(x)}`);
      return x.canSwitchToLaptop === true && x.where === "cloud" && x.lastHolderDeviceId === w.machineId ? x : undefined;
    },
    { timeoutMs: 30_000, intervalMs: 250 },
  );
  const until = Date.now() + holdMs;
  while (Date.now() < until) {
    const x = await summary(w, sid);
    expect([x.where, x.lastHolderDeviceId], "the session stays on the machine").toEqual(["cloud", w.machineId]);
    expect(x.lease === null || x.lease.status === "active", `no revoke of the machine's lease: ${JSON.stringify(x.lease)}`).toBe(true);
    await sleep(250);
  }
  return ss;
}

/** The owner's "Switch to laptop" (bring-back, handoff.md §6): accepted (202), then the session settles on the laptop. */
export async function switchBack(w: World, sid: string, when: "now" | "turn_end" = "turn_end", timeoutMs = HANDOFF_MS): Promise<Summary> {
  const res = await w.phone.switchToLaptop(sid, when);
  expect(res.status, "Switch to laptop is accepted").toBe(202);
  return settled(w, sid, "laptop", timeoutMs);
}

export async function newSession(w: World, name: string): Promise<string> {
  const req = await w.phone.createSession(w.s.space.spaceId, `fake:echo ready ${name}`);
  const sid = await waitFor(
    `${name}: the session is created`,
    async (seen) => {
      const r = await w.phone.sessionRequest(req.requestId);
      seen.value = r;
      if (r.state === "failed" || r.state === "cancelled") throw new Error(`session request ${r.state}: ${JSON.stringify(r.error)}`);
      return r.state === "created" && r.sessionId !== null ? r.sessionId : undefined;
    },
    { timeoutMs: 60_000 },
  );
  await settled(w, sid, "laptop");
  await w.v.subscribeSession(sid, 0);
  return sid;
}

// ---- The tick turn: one small file every `everyMs`, then a closing line it never reaches when cut ----

export const tickName = (i: number): string => `t${String(i).padStart(3, "0")}.md`;
export const tickText = (dir: string, i: number): string => `tick ${i} of ${dir}`;
export const finishedText = (dir: string): string => `${dir} finished`;

export function ticksPrompt(dir: string, n: number, everyMs: number): string {
  const lines: string[] = [];
  for (let i = 1; i <= n; i++) {
    lines.push(`fake:write ${dir}/${tickName(i)} ${tickText(dir, i)}`);
    if (i < n) lines.push(`fake:sleep ${everyMs}`);
  }
  lines.push(`fake:echo ${finishedText(dir)}`);
  return lines.join("\n");
}

export interface Ticks {
  /** Tick numbers present at their own path with the right content. */
  regular: number[];
  /** Conflict copies of ticks (state.md §8): path → tick number. */
  conflicts: Map<string, number>;
  /** Anything else under the folder, or a tick whose content is wrong (partial or corrupt). */
  bad: string[];
}

/** Classifies `files` (space-relative path → sha256) under `dir`. */
export function ticksIn(files: Map<string, string>, dir: string): Ticks {
  const out: Ticks = { regular: [], conflicts: new Map(), bad: [] };
  for (const [path, hash] of files) {
    if (!path.startsWith(`${dir}/`)) continue;
    const name = path.slice(dir.length + 1);
    const m = /^t(\d{3})(.*)\.md$/.exec(name);
    const n = m === null ? NaN : Number(m[1]);
    if (m === null || hash !== sha256(tickText(dir, n))) {
      out.bad.push(path);
    } else if (m[2] === "") {
      out.regular.push(n);
    } else if (CONFLICT_COPY.test(m[2] ?? "")) {
      out.conflicts.set(path, n);
    } else {
      out.bad.push(path);
    }
  }
  out.regular.sort((a, b) => a - b);
  return out;
}

// ---- File trees under a scenario folder ----

/**
 * space-relative path → sha256 of every file under `root/dir`. A daemon renaming a file while the folder is read (a
 * conflict copy, a download moved into place) makes a listed name vanish before it is read: the folder is read again,
 * so the result is one consistent listing.
 */
export function localUnder(root: string, dir: string): Map<string, string> {
  for (let attempt = 1; ; attempt++) {
    try {
      const out = new Map<string, string>();
      for (const [p, h] of localTree(join(root, dir))) out.set(`${dir}/${p}`, h);
      return out;
    } catch (e) {
      if ((e as NodeJS.ErrnoException).code !== "ENOENT" || attempt === 20) throw e;
    }
  }
}

/** Live entries of a space namespace under `dir` (files-api.md §7.2); a missing folder is empty. */
export async function entriesUnder(phone: Phone, ns: string, dir: string): Promise<Map<string, Entry>> {
  const files = new Map<string, Entry>();
  const walk = async (d: string): Promise<void> => {
    let cursor: string | null = null;
    do {
      const q: string = `path=${encodeURIComponent(d)}${cursor === null ? "" : `&cursor=${encodeURIComponent(cursor)}`}`;
      const res = await phone.web<{ entries: Entry[]; nextCursor: string | null }>("GET", `/v1/ns/${ns}/entries?${q}`, undefined, [200, 404]);
      if (res.status === 404) return;
      for (const e of res.body.entries) {
        if (e.deleted === true) continue;
        if (e.kind === "dir") await walk(e.path);
        else files.set(e.path, e);
      }
      cursor = res.body.nextCursor;
    } while (cursor !== null);
  };
  await walk(dir);
  return files;
}

/** space-relative path → sha256 of every router file under `dir` (downloaded through the phone). */
export async function routerUnder(phone: Phone, ns: string, dir: string): Promise<Map<string, string>> {
  const out = new Map<string, string>();
  for (const path of [...(await entriesUnder(phone, ns, dir)).keys()].sort()) out.set(path, sha256(await phone.download(ns, path)));
  return out;
}

/** Waits until the laptop, the machine and the router hold the same files under `dir`; returns them. */
export async function sameUnder(w: Devices, dir: string, timeoutMs = SYNC_MS): Promise<Map<string, string>> {
  return waitFor(
    `${dir}: the same files on the laptop, the machine and the router`,
    async (seen) => {
      const r = await routerUnder(w.phone, w.s.spaceNs, dir);
      const l = localUnder(w.laptop.spacePath, dir);
      const m = localUnder(w.machineRoot, dir);
      seen.value = { router: treeString(r), laptop: treeString(l), machine: treeString(m) };
      return sameTree(r, l) && sameTree(r, m) ? r : undefined;
    },
    { timeoutMs, intervalMs: 1_000 },
  );
}

// ---- Events ----

export function turnStarted(events: CanonicalEvent[], promptId: string): CanonicalEvent | undefined {
  return events.find((e) => e.type === "turn.started" && e.data.promptId === promptId);
}

export function turnEnded(events: CanonicalEvent[], turnId: unknown): CanonicalEvent[] {
  return events.filter((e) => e.type === "turn.ended" && e.data.turnId === turnId);
}

export function agentTexts(events: CanonicalEvent[]): string {
  return events
    .filter((e) => e.type === "acp.update")
    .map((e) => (e.data.update ?? {}) as { sessionUpdate?: string; content?: { type?: string; text?: string } })
    .filter((u) => u.sessionUpdate === "agent_message_chunk" && u.content?.type === "text")
    .map((u) => u.content?.text ?? "")
    .join("");
}

/**
 * The invariants of a session after recovery:
 * - every viewer prompt ran once (no prompt doubled, none lost);
 * - one runner: within one epoch, every device-sent event comes from one device;
 * - the phone's render map (stream.md §8.5) is the last holder's transcript: each record once, in order; the
 *   machine's transcript, when it has one, is a prefix of the laptop's.
 */
export async function checkSession(
  w: World,
  sid: string,
  promptIds: string[],
  lastSide: "laptop" | "cloud" = "laptop",
  opts: { killedMachine?: boolean } = {},
): Promise<CanonicalEvent[]> {
  const holderConfig = lastSide === "laptop" ? w.laptop.claudeConfigDir : w.runner.claudeConfigDir;
  await waitFor(
    "the phone sees the last holder's transcript, each record once and in order",
    (seen) => {
      const rendered = renderMap(w.v.sessionEvents(sid) as CanonicalEvent[]);
      const shown = eventRecords(rendered).map((r) => r.uuid);
      const file = findTranscript(holderConfig, sid);
      const records = file === null ? [] : transcriptRecords(file).map((r) => r.uuid);
      seen.value = { shown: shown.length, records: records.length, unmatched: unmatchedViewerPrompts(rendered) };
      const same = shown.length === records.length && shown.every((u, i) => u === records[i]);
      return same && new Set(records).size === records.length && unmatchedViewerPrompts(rendered).length === 0 ? true : undefined;
    },
    { timeoutMs: 30_000, intervalMs: 500 },
  );
  const events = await w.phone.allEvents(sid);
  expectPromptsRanOnce(events, promptIds);
  const byEpoch = new Map<number, Set<string>>();
  for (const e of events) {
    const dev = e.deviceId;
    const ep = e.epoch;
    if (typeof dev !== "string" || dev === "router" || typeof ep !== "number") continue;
    const set = byEpoch.get(ep) ?? new Set<string>();
    set.add(dev);
    byEpoch.set(ep, set);
  }
  for (const [ep, devs] of byEpoch) expect([...devs], `devices that wrote events of epoch ${ep}`).toHaveLength(1);
  const lt = findTranscript(w.laptop.claudeConfigDir, sid);
  const mt = findTranscript(w.runner.claudeConfigDir, sid);
  if (lt !== null && mt !== null) {
    const l = transcriptRecords(lt).map((r) => r.uuid);
    const m = transcriptRecords(mt).map((r) => r.uuid);
    if (opts.killedMachine === true) {
      // A runner killed mid-turn keeps an unsynced tail on its disk that is no part of the session (handoff.md §4; a
      // conflict branch once it runs again, state.md §13.4): up to that tail it agrees with the laptop, and no record of
      // the tail shows up in the laptop's transcript.
      let k = 0;
      while (k < l.length && k < m.length && l[k] === m[k]) k++;
      expect(m.slice(k).filter((u) => l.includes(u)), "records of the killed runner's tail in the session").toEqual([]);
    } else {
      const [short, long] = l.length <= m.length ? [l, m] : [m, l];
      expect(long.slice(0, short.length), "one transcript is a prefix of the other").toEqual(short);
    }
  }
  return events;
}

/** Tool-use records of `Write` in a transcript, by the file name they wrote (the tick turn's own record of its work). */
export function writesIn(transcript: string, dir: string): number[] {
  const out: number[] = [];
  for (const line of readFileSync(transcript, "utf8").split("\n")) {
    if (line.trim() === "") continue;
    const r = JSON.parse(line) as { type?: string; message?: { content?: unknown } };
    if (r.type !== "assistant" || !Array.isArray(r.message?.content)) continue;
    for (const c of r.message.content as { type?: string; name?: string; input?: { file_path?: string } }[]) {
      const p = c.type === "tool_use" && c.name === "Write" ? (c.input?.file_path ?? "") : "";
      const m = new RegExp(`${dir.replace(/[/.]/g, "\\$&")}/t(\\d{3})\\.md$`).exec(p.split("\\").join("/"));
      if (m !== null) out.push(Number(m[1]));
    }
  }
  return out;
}

/**
 * Nothing to resolve for this scenario: no conflict copy under `dir` on any side or in the router's conflicts, no
 * agent-state conflict (item or branch) for `sid`, no guard, and no conflict warning naming `dir` or `sid`.
 */
export async function expectCleanFor(w: World, dir: string, sid: string, trees: Map<string, string>[]): Promise<void> {
  const found: string[] = [];
  const names = (x: unknown): boolean => {
    const j = JSON.stringify(x);
    return j.includes(dir) || j.includes(sid);
  };
  const spaceItems = (await w.phone.web<{ items: unknown[] }>("GET", `/v1/ns/${w.s.spaceNs}/conflicts`)).body.items;
  for (const it of spaceItems) if (names(it)) found.push(`space conflict ${JSON.stringify(it)}`);
  const token = w.laptop.deviceToken();
  const agentItems = (await w.phone.bearer<{ items: unknown[] }>(token, "GET", "/v1/ns/agt_claude/conflicts")).body.items;
  for (const it of agentItems) if (names(it)) found.push(`agent conflict ${JSON.stringify(it)}`);
  const branches = await w.phone.bearer<{ entries?: { path: string; deleted?: boolean }[] }>(token, "GET", `/v1/ns/agt_claude/entries?path=${encodeURIComponent(`conflicts/sessions/${sid}`)}`, undefined, [404]);
  if (branches.status === 200 && (branches.body.entries ?? []).some((e) => e.deleted !== true)) found.push(`conflict branch of ${sid}`);
  for (const t of trees) for (const p of t.keys()) if (p.startsWith(`${dir}/`) && CONFLICT_COPY.test(p)) found.push(`conflict copy ${p}`);
  const guards = (await w.phone.web<{ guards: unknown[] }>("GET", "/v1/guards?state=all")).body.guards;
  if (guards.length > 0) found.push(`router guards: ${JSON.stringify(guards)}`);
  const status = (await w.phone.status()) as { warnings?: { code: string }[] };
  for (const wn of status.warnings ?? []) if (CONFLICT_WARNINGS.includes(wn.code) && names(wn)) found.push(`warning ${JSON.stringify(wn)}`);
  expect(found, "nothing to resolve").toEqual([]);
}

export async function warnings(w: World): Promise<{ code: string; [k: string]: unknown }[]> {
  return ((await w.phone.status()) as { warnings?: { code: string }[] }).warnings ?? [];
}
