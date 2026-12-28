// Chaos (docs/PLAN.md "Chaos test", Agent 3 second half; docs/chaos/chaos-sessions.md): two sides running one session,
// compaction across a handoff, and phone edits against the agent's writes to the same file. Each scenario waits for a
// proven point, injects the fault, checks that it landed there, then checks the invariants after recovery: nothing
// lost, nothing doubled, one runner per epoch, convergence, and guards/conflict copies only where the contracts say.
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { harnessEnv } from "../src/paths.ts";
import type { CanonicalEvent } from "../src/phone.ts";
import {
  agentText,
  CONFLICT_COPY,
  continueOnMachine,
  eventRecords,
  eventsOf,
  findTranscript,
  localTree,
  renderMap,
  routerTree,
  sha256,
  step,
  transcriptRecords,
  treeString,
  unmatchedViewerPrompts,
  waitForSameFiles,
} from "../src/scenario.ts";
import { startStack, type Stack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import type { Viewer } from "../src/viewer.ts";
import { waitFor } from "../src/wait.ts";
import {
  agentWrites,
  branchTranscripts,
  contentIdOfText,
  contextLabels,
  type AgentWrite,
  editorOpen,
  editorSave,
  epochsWithTwoRunners,
  eventsAfterLeaseLost,
  expectedContext,
  historyContentIds,
  lastContext,
  lastList,
  lastRead,
  leaseLostEnds,
  openCompaction,
} from "./lib/sessions-checks.ts";
import { agentsOf, alive, freeze, startCloneRunner, thaw, thawAgentsFirst, type Frozen, type Proc } from "./lib/sessions-faults.ts";
import { recoverAfterFailure } from "./lib/recover.ts";
import type { ManagedProcess } from "../src/proc.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const SYNC_MS = 60_000;
/** Lease expiry (leaseTtlMs 60 s after the last renew) plus the machine's grant and continuation. */
const EXPIRY_MS = 150_000;

if (gate.binaries === null) {
  it.skip(`chaos sessions wait for: ${gate.missing.join("; ")}`, () => {});
}

interface World {
  s: Stack;
  laptopId: string;
  machineId: string;
  machineRoot: string;
  v: Viewer;
}

function world(s: Stack, v: Viewer): World {
  if (s.laptop === null || s.runner === null) throw new Error("the stack has no devices");
  return { s, laptopId: s.boot.laptop.device.deviceId, machineId: s.machine.device.deviceId, machineRoot: s.runner.spaceRoot(s.space.davName), v };
}

function laptopOf(w: World) {
  const l = w.s.laptop;
  if (l === null) throw new Error("no laptop");
  return l;
}

function runnerOf(w: World) {
  const r = w.s.runner;
  if (r === null) throw new Error("no runner");
  return r;
}

/** The session's events without ACP updates, as `seq:type:device:epoch[:stopReason]` (R router, L laptop, M machine). */
function timeline(w: World, events: CanonicalEvent[]): string {
  const who = (d: string | null | undefined) => (d === "router" ? "R" : d === w.laptopId ? "L" : d === w.machineId ? "M" : String(d));
  return events
    .filter((e) => e.type !== "acp.update")
    .map((e) => `${e.seq}:${e.type}:${who(e.deviceId)}:e${String(e.epoch)}${e.type === "turn.ended" ? `:${String(e.data.stopReason)}` : ""}`)
    .join(" ");
}

async function presence(w: World, deviceId: string): Promise<string | undefined> {
  return (await w.s.phone.devices()).find((d) => d.deviceId === deviceId)?.presence;
}

async function createOnLaptop(w: World, prompt: string): Promise<string> {
  const req = await w.s.phone.createSession(w.s.space.spaceId, prompt);
  const id = await waitFor(
    "the session request is created",
    async (seen) => {
      const r = await w.s.phone.sessionRequest(req.requestId);
      seen.value = r;
      if (r.state === "failed" || r.state === "cancelled") throw new Error(`session request ${r.state}: ${JSON.stringify(r.error)}`);
      return r.state === "created" && r.sessionId !== null ? r.sessionId : undefined;
    },
    { timeoutMs: 60_000 },
  );
  await idleOn(w, id, w.laptopId, "the first turn ran on the laptop");
  await w.v.subscribeSession(id, 0);
  return id;
}

async function idleOn(w: World, sid: string, deviceId: string, what: string, timeoutMs = 90_000): Promise<void> {
  await waitFor(
    what,
    async (seen) => {
      const ss = await w.s.phone.session(sid);
      seen.value = ss;
      return ss.state === "idle" && ss.lastHolderDeviceId === deviceId && ss.queueLength === 0 ? true : undefined;
    },
    { timeoutMs },
  );
}

/** The turn a viewer prompt started (`turn.started {promptId}`) and how it ended, from the router's events. */
function turnOf(events: CanonicalEvent[], promptId: string): { started: CanonicalEvent | undefined; ended: CanonicalEvent[] } {
  const started = events.find((e) => e.type === "turn.started" && e.data.promptId === promptId);
  const turnId = started?.data.turnId;
  return { started, ended: events.filter((e) => e.type === "turn.ended" && turnId !== undefined && e.data.turnId === turnId) };
}

/** Prompts the session and waits until that very turn ran on `deviceId` and ended, and the session is idle there. */
async function runPrompt(w: World, sid: string, text: string, deviceId: string, what: string, timeoutMs = 90_000): Promise<CanonicalEvent[]> {
  const { prompt } = await w.s.phone.prompt(sid, text);
  return waitTurn(w, sid, prompt.promptId, deviceId, what, timeoutMs);
}

/** Waits until the turn of `promptId` ran on `deviceId` and ended, and the session is idle there. */
async function waitTurn(w: World, sid: string, promptId: string, deviceId: string, what: string, timeoutMs = 90_000): Promise<CanonicalEvent[]> {
  return waitFor(
    what,
    async (seen) => {
      const ss = await w.s.phone.session(sid);
      const events = await w.s.phone.allEvents(sid);
      const t = turnOf(events, promptId);
      seen.value = { state: ss.state, holder: ss.lastHolderDeviceId, started: t.started?.deviceId, ended: t.ended.map((e) => e.data.stopReason) };
      return t.started?.deviceId === deviceId && t.ended.length > 0 && ss.state === "idle" && ss.lastHolderDeviceId === deviceId ? events : undefined;
    },
    { timeoutMs, intervalMs: 250 },
  );
}

/**
 * D-450 (modes.md §1): a session the owner put on the machine stays there when the laptop is back; the phone's "Switch to
 * laptop" moves it (handoff.md §6).
 */
async function switchToLaptop(w: World, sid: string, when: "now" | "turn_end" = "turn_end"): Promise<void> {
  await waitFor(
    "the session stays on the machine and offers Switch to laptop",
    async (seen) => {
      const ss = await w.s.phone.session(sid);
      seen.value = ss;
      return ss.canSwitchToLaptop === true && ss.where === "cloud" ? true : undefined;
    },
    { timeoutMs: 60_000 },
  );
  const res = await w.s.phone.switchToLaptop(sid, when);
  expect(res.status, "Switch to laptop is accepted").toBe(202);
}

async function routerHas(w: World, path: string, text: string): Promise<boolean> {
  const t = await w.s.phone.tree(w.s.spaceNs);
  if (!t.has(path)) return false;
  return (await w.s.phone.download(w.s.spaceNs, path)).toString("utf8") === text;
}

/**
 * Waits for the three sides to hold the same files and returns the router's tree (path → sha256). No scenario edits a
 * conflict copy, so none is copied again (one lease loss reported twice, at the self-fence and at `lease.lost`, makes
 * one copy: state.md §8.2).
 */
async function converged(w: World): Promise<Map<string, string>> {
  const tree = await waitForSameFiles({ laptop: laptopOf(w).spacePath, machine: w.machineRoot }, w.s.phone, w.s.spaceNs, SYNC_MS);
  const copiedTwice = [...tree.keys()].filter((p) => p.split(" (conflict from ").length > 2);
  expect(copiedTwice, `conflict copies of conflict copies: ${treeString(tree)}`).toEqual([]);
  return tree;
}

/** Conflict copies of `rel` (same folder, state.md §8 name) in a tree. */
function copiesOf(tree: Map<string, string>, rel: string): string[] {
  const dot = rel.lastIndexOf(".");
  const stem = dot > rel.lastIndexOf("/") ? rel.slice(0, dot) : rel;
  return [...tree.keys()].filter((p) => p !== rel && p.startsWith(`${stem} (conflict from `) && CONFLICT_COPY.test(p));
}

/** Every agent write survives: its bytes are a current file (any path) or a version in its path's history. */
async function expectWritesSurvive(w: World, writes: AgentWrite[], tree: Map<string, string>): Promise<void> {
  const current = new Set(tree.values());
  for (const wr of writes) {
    if (current.has(sha256(wr.content))) continue;
    const history = await historyContentIds(w.s.phone, w.s.spaceNs, wr.rel);
    expect(history.includes(await contentIdOfText(wr.content)), `the agent's write of ${wr.rel} (${JSON.stringify(wr.content)}) is lost`).toBe(true);
  }
}

async function warningCodes(w: World): Promise<{ code: string; details?: Record<string, unknown>; deviceId?: string | null }[]> {
  const st = (await w.s.phone.status()) as { warnings?: { code: string; details?: Record<string, unknown>; deviceId?: string | null }[] };
  return st.warnings ?? [];
}

/** The paths a device's `lease_lost_edits` warnings list (state.md §8.2). */
async function leaseLostEditPaths(w: World, deviceId: string): Promise<string[]> {
  return (await warningCodes(w))
    .filter((wa) => wa.code === "lease_lost_edits" && wa.deviceId === deviceId)
    .flatMap((wa) => (Array.isArray(wa.details?.paths) ? (wa.details.paths as unknown[]).map(String) : []));
}

/** Waits until a device reported `path` in a `lease_lost_edits` warning (its status reaches the router a moment later). */
async function expectLeaseLostEdit(w: World, deviceId: string, path: string, what: string): Promise<void> {
  await waitFor(what, async (seen) => {
    const paths = await leaseLostEditPaths(w, deviceId);
    seen.value = paths;
    return paths.includes(path) ? true : undefined;
  }, { timeoutMs: 30_000, intervalMs: 250 });
}

/**
 * The phone saw every transcript record once, in record order, and each of its prompts once (stream.md §8.5). The
 * tailer sends a turn's records after the turn ended, so this waits for them first.
 */
async function expectOneCopyOfEachRecord(w: World, sid: string, transcriptPath: string): Promise<void> {
  const ok = () => {
    const r = renderMap(w.v.sessionEvents(sid) as CanonicalEvent[]);
    const ids = eventRecords(r).map((e) => e.uuid);
    return unmatchedViewerPrompts(r).length === 0 && ids.join() === transcriptRecords(transcriptPath).map((e) => e.uuid).join() ? true : undefined;
  };
  await waitFor("the phone has every transcript record", ok, { timeoutMs: 30_000 }).catch(() => undefined);
  const rendered = renderMap(w.v.sessionEvents(sid) as CanonicalEvent[]);
  const unmatched = unmatchedViewerPrompts(rendered);
  if (unmatched.length > 0) {
    const chunks: Record<string, number> = {};
    for (const e of rendered) {
      const u = (e.data.update ?? {}) as { sessionUpdate?: string };
      if (e.type === "acp.update" && u.sessionUpdate === "user_message_chunk") {
        const k = `${String(e.data.promptId)}/${e.data.recordUuid === undefined ? "live" : "record"}`;
        chunks[k] = (chunks[k] ?? 0) + 1;
      }
    }
    console.info(`[chaos] unmatched prompts of ${sid}: user chunks ${JSON.stringify(chunks)}; transcript ${transcriptRecords(transcriptPath).length} records; ${timeline(w, rendered)}`);
    // Every user message event as received (not the render map): who sent which copy, and with which promptId.
    const who = (d: unknown) => (d === "router" ? "R" : d === w.laptopId ? "L" : "M");
    const raw = (w.v.sessionEvents(sid) as CanonicalEvent[]).filter((e) => e.type === "acp.update" && ((e.data.update ?? {}) as { sessionUpdate?: string }).sessionUpdate === "user_message_chunk");
    console.info(`[chaos] user message events of ${sid}: ${raw.map((e) => `${e.seq}:${who(e.deviceId)}:e${String(e.epoch)}:${e.eventKey}:${String(e.data.promptId)}`).join(" ")}`);
  }
  expect(unmatched, "viewer prompts the page shows twice").toEqual([]);
  const seen = eventRecords(rendered).map((r) => r.uuid);
  expect(new Set(seen).size, "a record rendered twice").toBe(seen.length);
  expect(seen).toEqual(transcriptRecords(transcriptPath).map((r) => r.uuid));
}

async function viewerHasAll(w: World, sid: string): Promise<CanonicalEvent[]> {
  const events = await w.s.phone.allEvents(sid);
  await waitFor("the viewer has every event", () => (w.v.sessionEvents(sid).length === events.length ? true : undefined), { timeoutMs: 30_000 });
  expect(w.v.sessionEvents(sid).map((e) => e.eventKey)).toEqual(events.map((e) => e.eventKey));
  return events;
}

describe.skipIf(gate.binaries === null)("chaos: sessions", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));
  recoverAfterFailure(stack);
  let w: World | null = null;
  const W = async (): Promise<World> => {
    if (w !== null) return w;
    const s = stack();
    const v = await s.viewer(["sessions", "status", `files:${s.spaceNs}`]);
    w = world(s, v);
    await waitFor("laptop presence online", async () => ((await presence(w as World, (w as World).laptopId)) === "online" ? true : undefined), { timeoutMs: 30_000 });
    // The machine runs from the start, so every scenario can check all three sides.
    expect((await s.phone.machineAction("start")).status).toBe(202);
    await waitFor("the machine device is online", async () => ((await presence(w as World, (w as World).machineId)) === "online" ? true : undefined), { timeoutMs: 60_000 });
    return w;
  };

  it("S3: phone edits over WebDAV and the page's editor against the agent's writes to the same file", async () => {
    const x = await W();
    const s = x.s;
    const laptop = laptopOf(x);
    const doc = "s3/doc.md";
    const sid = await step("S3 setup: a session on the laptop wrote s3/doc.md", "session create; A1", async () => {
      const id = await createOnLaptop(x, `fake:write ${doc} original text\nfake:echo s3 ready`);
      await waitFor("doc.md in the router", async () => ((await routerHas(x, doc, "original text")) ? true : undefined), { timeoutMs: SYNC_MS });
      return id;
    });
    const lt = () => findTranscript(laptop.claudeConfigDir, sid) as string;
    const holdUpload = async (what: string, text: string): Promise<void> => {
      // The agent's write is on the laptop's disk, its upload held: the router still has the old version.
      await waitFor(what, () => (localTree(laptop.spacePath).get(doc) === sha256(text) ? true : undefined), { timeoutMs: 30_000 });
    };
    const agentReads = async (label: string, expectText: string, listed: string[]): Promise<void> => {
      await runPrompt(x, sid, `fake:read ${doc}\nfake:ls s3\nfake:echo ${label}`, x.laptopId, `the agent's next turn (${label})`);
      const read = lastRead(lt(), doc);
      expect(read?.result, `${label}: the agent read ${doc}`).toBe(expectText);
      const names = lastList(lt(), "s3") ?? [];
      for (const n of listed) expect(names, `${label}: the agent lists ${n}`).toContain(n);
    };

    // S3a: the WebDAV PUT lands while the agent's write is in flight (upload held by a network loss on the laptop).
    const phoneA = "phone edit A (no lock, no condition)";
    const agentA = "agent edit A";
    await step("S3a: WebDAV PUT without lock or condition while the agent's write is held", "webdav.md §6 base 7; state.md §8 (the laptop's copy: before applying the phone's version over its unsynced edit, or as the CAS loser)", async () => {
      const got = await s.dav.get(doc); // the phone app read it (records `seen`)
      expect(got.status).toBe(200);
      const { prompt } = await s.phone.prompt(sid, `fake:sleep 1500\nfake:write ${doc} ${agentA}\nfake:echo agent wrote A`);
      await waitFor("the turn runs on the laptop", async () => ((await s.phone.session(sid)).state === "running" ? true : undefined), { timeoutMs: 30_000 });
      await laptop.control.network(false);
      try {
        await holdUpload("the agent's write A on the laptop", agentA);
        expect(await routerHas(x, doc, "original text"), "proven point: the router still has the old version").toBe(true);
        const put = await s.dav.put(doc, phoneA);
        expect(put.status, "PUT over the agent's unsynced write").toBe(204);
      } finally {
        await laptop.control.network(true);
      }
      await laptop.waitConnected();
      await waitTurn(x, sid, prompt.promptId, x.laptopId, "the turn ended on the laptop");
      const tree = await converged(x);
      expect(tree.get(doc)).toBe(sha256(phoneA));
      const copies = copiesOf(tree, doc);
      expect(copies.length, `one conflict copy: ${treeString(tree)}`).toBe(1);
      expect(tree.get(copies[0] as string)).toBe(sha256(agentA));
      await agentReads("s3a checked", phoneA, [(copies[0] as string).slice("s3/".length)]);
    });

    // S3b: the PUT lands just after the agent's write committed; its implied base is stale.
    const agentB = "agent edit B";
    const phoneB = "phone edit B (stale implied base)";
    await step("S3b: WebDAV PUT just after the agent's write committed", "webdav.md §6 base 7 → conflict copy, 201 + Location", async () => {
      expect((await s.dav.get(doc)).status).toBe(200);
      await runPrompt(x, sid, `fake:write ${doc} ${agentB}\nfake:echo agent wrote B`, x.laptopId, "the agent's turn B ended");
      await waitFor("the agent's write B committed", async () => ((await routerHas(x, doc, agentB)) ? true : undefined), { timeoutMs: SYNC_MS });
      const before = await routerTree(s.phone, s.spaceNs);
      const res = await s.dav.request("PUT", doc, { headers: { "content-type": "application/octet-stream" }, body: phoneB });
      expect(res.status, "PUT with a stale implied base").toBe(201);
      const location = res.headers.get("location");
      expect(location, "Location names the conflict copy").not.toBeNull();
      const tree = await converged(x);
      expect(tree.get(doc), "the agent's version stays").toBe(sha256(agentB));
      const fresh = copiesOf(tree, doc).filter((p) => !before.has(p));
      expect(fresh.length, `one new conflict copy: ${treeString(tree)}`).toBe(1);
      expect(tree.get(fresh[0] as string)).toBe(sha256(phoneB));
      expect(decodeURIComponent(new URL(location as string, s.router.url).pathname)).toBe(`/dav/${s.space.davName}/${fresh[0] as string}`);
      await agentReads("s3b checked", agentB, [(fresh[0] as string).slice("s3/".length)]);
    });

    // S3c: a WebDAV lock blocks the laptop's commit; the phone saves with the lock token, then unlocks.
    const agentC = "agent edit C";
    const phoneC = "phone edit C (with the lock token)";
    await step("S3c: LOCK, the agent writes, PUT with If: (<token>), UNLOCK", "webdav.md §7.3, §6 base 3; state.md §11.3 (device commit blocked, then CAS loser)", async () => {
      const lock = await s.dav.lock(doc, 600);
      expect(lock.status).toBe(200);
      expect(lock.token).not.toBeNull();
      const before = await routerTree(s.phone, s.spaceNs);
      await runPrompt(x, sid, `fake:write ${doc} ${agentC}\nfake:echo agent wrote C`, x.laptopId, "the agent's turn C ended");
      await holdUpload("the agent's write C on the laptop", agentC);
      await waitFor("the laptop holds the blocked change", async (seen) => {
        const st = await laptop.control.status();
        seen.value = st.spaces;
        return (st.spaces.find((sp) => sp.spaceId === s.space.spaceId)?.pendingUploads ?? 0) > 0 ? true : undefined;
      }, { timeoutMs: 30_000 });
      expect(await routerHas(x, doc, agentB), "proven point: the lock held the agent's write back").toBe(true);
      const put = await s.dav.put(doc, phoneC, { if: `(<${lock.token as string}>)` });
      expect(put.status, "PUT with the lock token").toBe(204);
      expect(await s.dav.unlock(doc, lock.token as string)).toBe(204);
      const tree = await converged(x);
      expect(tree.get(doc), "the phone's locked save is current").toBe(sha256(phoneC));
      const fresh = copiesOf(tree, doc).filter((p) => !before.has(p));
      expect(fresh.length, `one new conflict copy: ${treeString(tree)}`).toBe(1);
      expect(tree.get(fresh[0] as string), "the agent's blocked write became the copy").toBe(sha256(agentC));
      await agentReads("s3c checked", phoneC, [(fresh[0] as string).slice("s3/".length)]);
    });

    // S3d: If-Match with the etag the phone read before the agent's write.
    const agentD = "agent edit D";
    await step("S3d: PUT If-Match with a stale etag gets 412 and overwrites nothing", "webdav.md §6 base 1, §9, §10", async () => {
      const got = await s.dav.get(doc);
      await runPrompt(x, sid, `fake:write ${doc} ${agentD}\nfake:echo agent wrote D`, x.laptopId, "the agent's turn D ended");
      await waitFor("the agent's write D committed", async () => ((await routerHas(x, doc, agentD)) ? true : undefined), { timeoutMs: SYNC_MS });
      const before = await routerTree(s.phone, s.spaceNs);
      const stale = await s.dav.put(doc, "phone edit D on a stale etag", { ifMatch: got.etag ?? "" });
      expect(stale.status).toBe(412);
      const after = await routerTree(s.phone, s.spaceNs);
      expect([...after.keys()].sort(), "412 made no conflict copy").toEqual([...before.keys()].sort());
      expect(after.get(doc)).toBe(sha256(agentD));
      const fresh = await s.dav.get(doc);
      const merged = `${agentD}\nphone edit D after a re-read`;
      expect((await s.dav.put(doc, merged, { ifMatch: fresh.etag ?? "" })).status).toBe(204);
      await converged(x);
      await agentReads("s3d checked", merged, []);
    });

    // S3e: the page's editor against the agent.
    const agentE = "agent edit E";
    const agentF = "agent edit F";
    await step("S3e: the editor saves over the agent's write (409, then merge) and while the agent's write is held", "files-api.md §11.2; state.md §8", async () => {
      const opened = await editorOpen(s.phone, s.spaceNs, doc);
      await runPrompt(x, sid, `fake:write ${doc} ${agentE}\nfake:echo agent wrote E`, x.laptopId, "the agent's turn E ended");
      await waitFor("the agent's write E committed", async () => ((await routerHas(x, doc, agentE)) ? true : undefined), { timeoutMs: SYNC_MS });
      const stale = await editorSave(s.phone, s.spaceNs, doc, `${opened.text}\nedited in the browser`, { etag: opened.etag });
      expect(stale.status, "the editor's stale save").toBe(409);
      const conflicts = stale.body.error?.details?.conflicts ?? [];
      expect(conflicts.length).toBe(1);
      expect(conflicts[0]?.current?.contentId, "the 409 names the agent's version").toBeDefined();
      expect(await routerHas(x, doc, agentE), "nothing overwritten").toBe(true);
      const current = await editorOpen(s.phone, s.spaceNs, doc);
      const merged = `${current.text}\nmerged in the browser`;
      expect((await editorSave(s.phone, s.spaceNs, doc, merged, { etag: current.etag })).status).toBe(200);
      await converged(x);
      await agentReads("s3e merge checked", merged, []);

      // (ii) the editor saves while the agent's write is in flight.
      const before = await routerTree(s.phone, s.spaceNs);
      const opened2 = await editorOpen(s.phone, s.spaceNs, doc);
      const held = await s.phone.prompt(sid, `fake:sleep 1500\nfake:write ${doc} ${agentF}\nfake:echo agent wrote F`);
      await waitFor("the turn runs on the laptop", async () => ((await s.phone.session(sid)).state === "running" ? true : undefined), { timeoutMs: 30_000 });
      await laptop.control.network(false);
      const editorText = `${opened2.text}\nsaved in the browser while the agent wrote`;
      try {
        await holdUpload("the agent's write F on the laptop", agentF);
        expect(await routerHas(x, doc, opened2.text), "proven point: the router still has the opened version").toBe(true);
        expect((await editorSave(s.phone, s.spaceNs, doc, editorText, { etag: opened2.etag })).status).toBe(200);
      } finally {
        await laptop.control.network(true);
      }
      await laptop.waitConnected();
      await waitTurn(x, sid, held.prompt.promptId, x.laptopId, "the turn F ended on the laptop");
      const tree = await converged(x);
      expect(tree.get(doc)).toBe(sha256(editorText));
      const fresh = copiesOf(tree, doc).filter((p) => !before.has(p));
      expect(fresh.length, `one new conflict copy: ${treeString(tree)}`).toBe(1);
      expect(tree.get(fresh[0] as string)).toBe(sha256(agentF));
      await agentReads("s3e held checked", editorText, [(fresh[0] as string).slice("s3/".length)]);
    });

    await step("S3: every version survives on 3 sides; the transcript once; one runner", "state.md §8; stream.md §8.5", async () => {
      const tree = await converged(x);
      // Every write survives: as a current file (the path or a conflict copy), or in the path's history when a later
      // edit replaced it in order.
      const current = new Set(tree.values());
      const history = new Set(await historyContentIds(s.phone, s.spaceNs, doc));
      for (const t of [agentA, phoneA, agentB, phoneB, agentC, phoneC, agentD, agentE, agentF]) {
        expect(current.has(sha256(t)) || history.has(await contentIdOfText(t)), `${t} survives`).toBe(true);
      }
      const events = await viewerHasAll(x, sid);
      expect(epochsWithTwoRunners(events)).toEqual([]);
      await expectOneCopyOfEachRecord(x, sid, lt());
      const unexpected = (await warningCodes(x)).filter((wa) => ["lease_lost_edits", "conflict_branch", "duplicate_instance"].includes(wa.code));
      expect(unexpected, `warnings ${JSON.stringify(unexpected)}; events ${JSON.stringify(timeline(x, events))}`).toEqual([]);
    });
  });

  it("S1a: a frozen laptop past its lease while the machine goes on after Continue, then thawed", async () => {
    const x = await W();
    const s = x.s;
    const laptop = laptopOf(x);
    const shared = "s1a/shared.md";
    const agentsBefore = new Set(agentsOf(laptop.daemon).map((p) => p.pid));
    let laptopAgents: Proc[] = [];
    const sid = await step("S1a setup: a session on the laptop wrote s1a/shared.md", "session create; A1", async () => {
      const id = await createOnLaptop(x, `fake:write ${shared} v1 from the laptop\nfake:echo s1a ready`);
      await waitFor("shared.md in the router", async () => ((await routerHas(x, shared, "v1 from the laptop")) ? true : undefined), { timeoutMs: SYNC_MS });
      return id;
    });
    const lateText = "written by the frozen laptop after it woke";
    const lateShared = "late edit by the frozen laptop";
    let epoch = 0;
    let longPrompt = "";
    let frozen: Frozen | null = null;
    try {
      await step("S1a: proven point: a turn runs on the laptop, its first file is in the router", "router prompt delivery; A1", async () => {
        const res = await s.phone.prompt(
          sid,
          ["fake:write s1a/before.md written before the freeze", "fake:sleep 30000", `fake:write s1a/late.md ${lateText}`, `fake:write ${shared} ${lateShared}`, "fake:echo laptop turn finished"].join("\n"),
        );
        longPrompt = res.prompt.promptId;
        await waitFor("before.md in the router while the turn runs", async (seen) => {
          const ss = await s.phone.session(sid);
          seen.value = ss;
          return ss.state === "running" && ss.runnerDeviceId === x.laptopId && (await routerHas(x, "s1a/before.md", "written before the freeze")) ? true : undefined;
        }, { timeoutMs: SYNC_MS });
        epoch = (await s.phone.session(sid)).epoch;
        laptopAgents = agentsOf(laptop.daemon).filter((p) => !agentsBefore.has(p.pid));
        expect(laptopAgents.length, `the laptop runs one agent for the session: ${JSON.stringify(laptopAgents)}`).toBe(1);
      });

      frozen = freeze(laptop.daemon);
      await step("S1a: while the laptop is frozen the router expires its lease, and after one Continue the machine goes on", "handoff.md §4; modes.md §5.5, §4.1 (run-on, D-452); router alarm; runner continuation", async () => {
        await waitFor("turn.ended {lease_lost} for the laptop's epoch", async (seen) => {
          const ends = leaseLostEnds(await s.phone.allEvents(sid));
          seen.value = ends.map((e) => e.epoch);
          return ends.some((e) => e.epoch === epoch) ? true : undefined;
        }, { timeoutMs: EXPIRY_MS, intervalMs: 1_000 });
        await continueOnMachine(s.phone, sid, x.machineId);
        await waitFor("the machine continued the cut turn", async (seen) => {
          const ss = await s.phone.session(sid);
          seen.value = ss;
          return ss.state === "idle" && ss.where === "cloud" && ss.lastHolderDeviceId === x.machineId ? true : undefined;
        }, { timeoutMs: 90_000 });
        const events = await s.phone.allEvents(sid);
        const handoff = eventsOf(events, "handoff").at(-1);
        expect(handoff?.data).toMatchObject({ from: { deviceId: x.laptopId }, to: { deviceId: x.machineId, where: "cloud" }, continued: true });
        expect(eventsOf(events, "turn.started").some((e) => e.deviceId === x.machineId && e.data.source === "continuation")).toBe(true);
        expect(frozen?.thawedAt, "the laptop stayed frozen").toBeNull();
      });
      await step("S1a: the phone makes the machine edit the file the frozen laptop will write", "prompt delivery to the machine", async () => {
        await runPrompt(x, sid, `fake:write ${shared} v2 from the machine\nfake:echo machine wrote shared`, x.machineId, "the machine's turn ended");
        await waitFor("v2 in the router", async () => ((await routerHas(x, shared, "v2 from the machine")) ? true : undefined), { timeoutMs: SYNC_MS });
      });
      await step("S1a: proven point: the laptop's agent wakes first and makes its late edits, then the daemon", "state.md §8.2 (edits after the last acknowledged renew)", async () => {
        const f = frozen as Frozen;
        await thawAgentsFirst(f, "the laptop's agent wrote late.md and shared.md after its lease ended", () =>
          readIfExists(join(laptop.spacePath, "s1a", "late.md")) === lateText && readIfExists(join(laptop.spacePath, shared)) === lateShared);
      });
    } finally {
      if (frozen !== null) thaw(frozen);
    }

    await step("S1a: the thawed laptop stops driving the session on its own", "modes.md §5.5 self-fence / welcome; state.md §8.2", async () => {
      await laptop.waitConnected();
      await waitFor("laptop presence online", async () => ((await presence(x, x.laptopId)) === "online" ? true : undefined), { timeoutMs: 60_000 });
      await waitFor("the laptop holds no lease of the session", async (seen) => {
        const st = await laptop.control.status();
        seen.value = st.leases;
        return st.leases.some((l) => l.sessionId === sid && l.epoch === epoch) ? undefined : true;
      }, { timeoutMs: 60_000 });
      // Proven: the daemon stopped the session's agent by itself. It learns of the loss from its own fence (§5.5) or
      // from the lease.lost / revoke the router left in its socket, whichever it reads first after the thaw.
      await waitFor("the laptop stopped the session's agent", (seen) => {
        seen.value = laptopAgents.filter((p) => alive(p.pid));
        return laptopAgents.every((p) => !alive(p.pid)) ? true : undefined;
      }, { timeoutMs: 30_000 });
      const log = readFileSync(join(laptop.home, ".lunafold", "logs", "daemon.log"), "utf8");
      console.info(`[chaos] S1a: the laptop self-fenced: ${String(log.includes(`"msg":"lease self-fenced","component":"leases","sessionId":"${sid}"`))}`);
    });

    await step("S1a: the session stays on the machine; Switch to laptop, and the next prompt runs on the laptop and sees the machine's version", "modes.md §1 (D-450), handoff.md §6; A2 materialize; A1", async () => {
      await switchToLaptop(x, sid);
      await runPrompt(x, sid, `fake:read ${shared}\nfake:ls s1a\nfake:echo back on the laptop`, x.laptopId, "the session runs on the laptop again", 120_000);
      const lt = findTranscript(laptop.claudeConfigDir, sid) as string;
      expect(lastRead(lt, shared)?.result).toBe("v2 from the machine");
    });

    await step("S1a: invariants: one runner per epoch, nothing late accepted, nothing lost, converged", "modes.md §5.3 (CR-28); state.md §8.2, §13.4", async () => {
      const events = await viewerHasAll(x, sid);
      expect(epochsWithTwoRunners(events), "two devices under one epoch").toEqual([]);
      expect(eventsAfterLeaseLost(events), "device events accepted after lease_lost").toEqual([]);
      expect(agentText(events).includes("laptop turn finished"), "the fenced turn's output reached the router").toBe(false);
      // The frozen turn was ended by the router (lease_lost) and never by the laptop.
      const frozenTurn = turnOf(events, longPrompt);
      expect(frozenTurn.started?.deviceId).toBe(x.laptopId);
      expect(frozenTurn.ended.map((e) => [e.deviceId, e.data.stopReason]), "how the frozen turn ended").toEqual([["router", "lease_lost"]]);
      console.info(`[chaos] S1a events: ${events.filter((e) => e.type !== "acp.update").map((e) => `${e.seq}:${e.type}:${e.deviceId === "router" ? "R" : e.deviceId === x.laptopId ? "L" : "M"}:e${String(e.epoch)}${e.type === "turn.ended" ? `:${String(e.data.stopReason)}` : ""}`).join(" ")}`);
      const tree = await converged(x);
      expect(tree.get(shared), "the machine's edit is current").toBe(sha256("v2 from the machine"));
      expect(tree.get("s1a/before.md")).toBe(sha256("written before the freeze"));
      expect(tree.has("s1a/late.md"), `the fenced laptop's late write landed as a regular file: ${treeString(tree)}`).toBe(false);
      // Both late edits survive as one conflict copy each (state.md §8.2): a new file, and the file the machine changed
      // meanwhile (its v2 stays current). Only the loss handling can make the new file's copy: it is listed in the
      // laptop's lease_lost_edits warning.
      expect(copiesOf(tree, "s1a/late.md").map((p) => tree.get(p)), `the late new file is one conflict copy: ${treeString(tree)}`).toEqual([sha256(lateText)]);
      expect(copiesOf(tree, shared).map((p) => tree.get(p)), `the late edit of shared.md is one conflict copy: ${treeString(tree)}`).toEqual([sha256(lateShared)]);
      await expectLeaseLostEdit(x, x.laptopId, "s1a/late.md", "the laptop's lease_lost_edits warning lists s1a/late.md");
      // Whatever the thawed laptop's agent wrote before it stopped is in its divergent transcript (a conflict branch)
      // and must survive as a file: a conflict copy, or history (nothing an agent made is lost).
      const branches = await branchTranscripts(s.phone, laptop.deviceToken(), sid);
      const writes = branches.flatMap((b) => agentWrites(b.text));
      console.info(`[chaos] S1a: conflict branches ${branches.map((b) => b.path).join(", ")}; their writes ${JSON.stringify(writes)}`);
      await expectWritesSurvive(x, writes, tree);
      const lt = findTranscript(laptop.claudeConfigDir, sid) as string;
      await expectOneCopyOfEachRecord(x, sid, lt);
      console.info(`[chaos] S1a: tree ${treeString(tree)}; warnings ${JSON.stringify(await warningCodes(x))}`);
    });
  });

  it("S2: compact on the laptop, resume in the cloud and back; a compaction cut by sleep", async () => {
    const x = await W();
    const s = x.s;
    const laptop = laptopOf(x);
    const runner = runnerOf(x);
    const sleepLaptop = async (): Promise<void> => {
      await laptop.control.power("will_sleep");
      await laptop.control.network(false);
    };
    const wakeLaptop = async (): Promise<void> => {
      await laptop.control.power("did_wake");
      await laptop.control.network(true);
      await laptop.waitConnected();
      await waitFor("laptop presence online", async () => ((await presence(x, x.laptopId)) === "online" ? true : undefined), { timeoutMs: 60_000 });
    };
    /** The resumed agent's context must be the previous holder's conversation plus the new prompt, uuid for uuid. */
    const expectContext = (reported: ReturnType<typeof lastContext>, before: ReturnType<typeof expectedContext>, what: string): void => {
      expect(reported, `${what}: the agent reported its context`).not.toBeNull();
      const got = reported ?? [];
      expect(contextLabels(got.slice(0, -1)), `${what}: labels`).toEqual(contextLabels(before));
      expect(got.slice(0, -1).map((r) => r.uuid), `${what}: the same records`).toEqual(before.map((r) => r.uuid));
      expect(got.slice(0, -1).map((r) => r.text), `${what}: the same texts (the summary's included)`).toEqual(before.map((r) => r.text));
      expect(contextLabels(got.slice(-1)), `${what}: then the new prompt`).toEqual(["user:fake:context"]);
    };

    const sid = await step("S2a setup: a conversation compacted on the laptop, turns after it", "fake:compact (agents.md §6); A2 tailer", async () => {
      const id = await createOnLaptop(x, "fake:echo s2 before compaction one");
      await runPrompt(x, id, "fake:echo s2 before compaction two", x.laptopId, "turn 2");
      await runPrompt(x, id, "fake:compact\nfake:echo s2 compacted on the laptop", x.laptopId, "the compaction turn");
      await runPrompt(x, id, "fake:echo s2 after compaction", x.laptopId, "turn after the compaction");
      return id;
    });
    const lt = () => findTranscript(laptop.claudeConfigDir, sid) as string;
    const mt = () => findTranscript(runner.claudeConfigDir, sid) as string;

    await step("S2a: the laptop sleeps with a prompt queued; after one Continue the machine resumes from the compacted transcript", "modes.md §4.1 (run-on, D-452); handoff.md §3, §2.2 A2-A5; state.md §13, §15", async () => {
      const onLaptop = expectedContext(lt());
      expect(contextLabels(onLaptop).slice(0, 2), "the laptop's context starts at the compaction").toEqual(["boundary", "summary"]);
      expect(contextLabels(onLaptop).some((l) => l.includes("before compaction")), "nothing before the compaction").toBe(false);
      await sleepLaptop();
      const { prompt } = await s.phone.prompt(sid, "fake:context");
      await continueOnMachine(s.phone, sid, x.machineId);
      await waitTurn(x, sid, prompt.promptId, x.machineId, "the machine ran fake:context", 120_000);
      expectContext(lastContext(mt()), onLaptop, "the machine");
    });

    await step("S2a: compact on the machine; the laptop wakes, Switch to laptop takes the session back with the same context", "modes.md §1 (D-450), handoff.md §6; A2 return", async () => {
      await runPrompt(x, sid, "fake:compact\nfake:echo s2 compacted on the machine", x.machineId, "the machine's compaction turn");
      await runPrompt(x, sid, "fake:echo s2 after the second compaction", x.machineId, "a turn after it");
      const onMachine = expectedContext(mt());
      expect(contextLabels(onMachine).slice(0, 2)).toEqual(["boundary", "summary"]);
      await wakeLaptop();
      await switchToLaptop(x, sid);
      await runPrompt(x, sid, "fake:context", x.laptopId, "the laptop ran fake:context", 120_000);
      expectContext(lastContext(lt()), onMachine, "the laptop");
      await viewerHasAll(x, sid);
      await expectOneCopyOfEachRecord(x, sid, lt());
    });

    const sid2 = await step("S2b setup: a session on the laptop", "session create", async () => {
      const id = await createOnLaptop(x, "fake:echo s2b start");
      await runPrompt(x, id, "fake:echo s2b before", x.laptopId, "turn 2");
      return id;
    });
    const lt2 = () => findTranscript(laptop.claudeConfigDir, sid2) as string;
    const mt2 = () => findTranscript(runner.claudeConfigDir, sid2) as string;
    let boundary = "";
    await step("S2b: proven point: the laptop's transcript has a compact_boundary without its summary; the laptop sleeps", "fake:compact <ms>; handoff.md §2.1 R4 (CR-8)", async () => {
      await s.phone.prompt(sid2, "fake:echo s2b compacting\nfake:compact 60000\nfake:echo s2b never");
      await waitFor("an open compaction on the laptop", async () => ((await s.phone.session(sid2)).state === "running" && openCompaction(lt2()) ? true : undefined), { timeoutMs: 30_000 });
      const ctx = expectedContext(lt2());
      boundary = ctx.find((r) => r.boundary === true)?.uuid ?? "";
      expect(boundary).not.toBe("");
      await sleepLaptop();
    });

    await step("S2b: after one Continue the machine goes on from the prefix before the boundary; the boundary is never split off", "modes.md §4.1 (run-on, D-452); handoff.md §2.1 R4 (CR-8), §11 rule 11", async () => {
      await continueOnMachine(s.phone, sid2, x.machineId);
      await waitFor("the machine continued the cut turn", async (seen) => {
        const ss = await s.phone.session(sid2);
        seen.value = ss;
        return ss.state === "idle" && ss.where === "cloud" && ss.lastHolderDeviceId === x.machineId ? true : undefined;
      }, { timeoutMs: 120_000 });
      expect(openCompaction(mt2()), "the machine's transcript has a boundary without summary").toBe(false);
      expect(readFileSync(mt2(), "utf8").includes(boundary), "the abandoned boundary reached the machine").toBe(false);
      await runPrompt(x, sid2, "fake:context", x.machineId, "the machine ran fake:context");
      const ctx = lastContext(mt2()) ?? [];
      const labels = contextLabels(ctx);
      expect(labels[0], "the context starts at the session's first record").toBe("user:fake:echo s2b start");
      expect(labels.includes("boundary") || labels.includes("summary"), `no compaction in the machine's context: ${labels.join(" | ")}`).toBe(false);
      expect(labels).toContain("assistant:s2b compacting");
      const events = await viewerHasAll(x, sid2);
      const rendered = renderMap(events);
      expect(rendered.some((e) => e.eventKey === `compact:${boundary}`), "the phone still shows the abandoned compaction").toBe(false);
    });

    await step("S2b: the laptop wakes and Switch to laptop takes it back; the cut compaction is gone without a word, the context matches", "modes.md §1 (D-450); handoff.md §2.2 A3, §6; state.md §15.4 (D-409)", async () => {
      const onMachine = expectedContext(mt2());
      await wakeLaptop();
      await switchToLaptop(x, sid2);
      await runPrompt(x, sid2, "fake:context", x.laptopId, "the laptop ran fake:context", 120_000);
      expectContext(lastContext(lt2()), onMachine, "the laptop after the cut compaction");
      await viewerHasAll(x, sid2);
      await expectOneCopyOfEachRecord(x, sid2, lt2());
      // Nothing of the conversation is in an abandoned compaction, so it is no divergent copy either.
      const branches = await branchTranscripts(s.phone, laptop.deviceToken(), sid2);
      expect(branches.map((b) => b.path), "an abandoned compaction leaves no conflict branch").toEqual([]);
      expect((await warningCodes(x)).filter((wa) => wa.code === "conflict_branch" && wa.details?.sessionId === sid2), "and no warning").toEqual([]);
    });
  });

  it("S2c: the agent dies in the middle of a compaction and the same computer starts the next one", async () => {
    const x = await W();
    const laptop = laptopOf(x);
    const id = await createOnLaptop(x, "fake:echo s2c start");
    await runPrompt(x, id, "fake:echo s2c an hour of work", x.laptopId, "turn 2");
    const file = () => findTranscript(laptop.claudeConfigDir, id) as string;
    await x.s.phone.prompt(id, "fake:echo s2c compacting\nfake:compact 60000\nfake:echo s2c never");
    await waitFor("an open compaction", async () => (openCompaction(file()) ? true : undefined), { timeoutMs: 30_000 });
    for (const p of agentsOf(laptop.daemon)) process.kill(p.pid, "SIGKILL");
    await idleOn(x, id, x.laptopId, "the laptop goes on after the crash");
    await runPrompt(x, id, "fake:context", x.laptopId, "the laptop ran fake:context", 120_000);
    const labels = contextLabels(lastContext(file()) ?? []);
    expect(labels, "the whole conversation").toContain("assistant:s2c an hour of work");
  });

  it("S1b: the machine frozen mid-turn; Switch to laptop now; the machine thawed after the laptop took the session", async () => {
    const x = await W();
    const s = x.s;
    const laptop = laptopOf(x);
    const runner = runnerOf(x);
    const provider = s.provider;
    if (provider === null) throw new Error("no provider");
    const shared = "s1b/shared.md";
    const sid = await step("S1b setup: a session on the laptop wrote s1b/shared.md", "session create; A1", async () => {
      const id = await createOnLaptop(x, `fake:write ${shared} v1 from the laptop\nfake:echo s1b ready`);
      await waitFor("shared.md in the router", async () => ((await routerHas(x, shared, "v1 from the laptop")) ? true : undefined), { timeoutMs: SYNC_MS });
      return id;
    });
    const lateText = "written by the frozen machine after it woke";
    const lateShared = "late edit by the frozen machine";
    let epoch = 0;
    let longPrompt = "";
    let frozen: Frozen | null = null;
    let machineAgents: Proc[] = [];
    try {
      await step("S1b: proven point: after Continue the machine runs a long turn (its first file in the router), the laptop wakes, the session stays on the machine", "handoff.md §3; modes.md §1 (D-450), §4.1 (D-452)", async () => {
        const agentsBefore = new Set(agentsOf(provider.current).map((p) => p.pid));
        await laptop.control.power("will_sleep");
        await laptop.control.network(false);
        const res = await s.phone.prompt(
          sid,
          ["fake:write s1b/m-before.md written by the machine before the freeze", "fake:sleep 30000", `fake:write s1b/m-late.md ${lateText}`, `fake:write ${shared} ${lateShared}`, "fake:echo machine turn finished"].join("\n"),
        );
        longPrompt = res.prompt.promptId;
        await continueOnMachine(s.phone, sid, x.machineId);
        await waitFor("m-before.md in the router while the machine's turn runs", async (seen) => {
          const ss = await s.phone.session(sid);
          seen.value = ss;
          return ss.state === "running" && ss.runnerDeviceId === x.machineId && (await routerHas(x, "s1b/m-before.md", "written by the machine before the freeze")) ? true : undefined;
        }, { timeoutMs: 120_000 });
        epoch = (await s.phone.session(sid)).epoch;
        machineAgents = agentsOf(provider.current).filter((p) => !agentsBefore.has(p.pid));
        expect(machineAgents.length, `the machine started one agent for the session: ${JSON.stringify(machineAgents)}`).toBe(1);
        await laptop.control.power("did_wake");
        await laptop.control.network(true);
        await laptop.waitConnected();
        await waitFor("laptop presence online", async () => ((await presence(x, x.laptopId)) === "online" ? true : undefined), { timeoutMs: 60_000 });
        // D-450 (modes.md §1): the owner put the session there, so it stays with the laptop back; nothing revokes it.
        const ss = await waitFor("the session stays on the machine and offers Switch to laptop", async (seen) => {
          const cur = await s.phone.session(sid);
          seen.value = cur;
          return cur.canSwitchToLaptop === true ? cur : undefined;
        }, { timeoutMs: 30_000 });
        expect(ss.runnerDeviceId, "the machine still holds the lease").toBe(x.machineId);
        expect([ss.state, (ss.lease as { status?: string } | null)?.status], "the reply runs on, no revoke").toEqual(["running", "active"]);
        expect(turnOf(await s.phone.allEvents(sid), longPrompt).ended, "the machine's turn still runs").toEqual([]);
      });

      frozen = freeze(provider.current);
      await step("S1b: Switch to laptop now while the machine is frozen: the revoke deadline passes, the laptop continues", "handoff.md §6 (bring-back when: now); modes.md §5.6 (revokeDeadlineMs), §5.5", async () => {
        const res = await s.phone.switchToLaptop(sid, "now");
        expect(res.status).toBe(202);
        await waitFor("turn.ended {lease_lost} for the machine's epoch", async (seen) => {
          const ends = leaseLostEnds(await s.phone.allEvents(sid));
          seen.value = ends.map((e) => e.epoch);
          return ends.some((e) => e.epoch === epoch) ? true : undefined;
        }, { timeoutMs: EXPIRY_MS, intervalMs: 1_000 });
        await waitFor("the laptop continued the cut turn", async (seen) => {
          const ss = await s.phone.session(sid);
          seen.value = ss;
          return ss.state === "idle" && ss.where === "laptop" && ss.lastHolderDeviceId === x.laptopId ? true : undefined;
        }, { timeoutMs: 90_000 });
        const events = await s.phone.allEvents(sid);
        expect(eventsOf(events, "handoff").at(-1)?.data).toMatchObject({ from: { deviceId: x.machineId }, to: { deviceId: x.laptopId, where: "laptop" }, reason: "bring_back", continued: true });
        expect(frozen?.thawedAt, "the machine stayed frozen").toBeNull();
        await runPrompt(x, sid, `fake:write ${shared} v2 from the laptop\nfake:echo laptop wrote shared`, x.laptopId, "the laptop's turn");
        await waitFor("v2 in the router", async () => ((await routerHas(x, shared, "v2 from the laptop")) ? true : undefined), { timeoutMs: SYNC_MS });
      });
      await step("S1b: proven point: the machine's agent wakes first and makes its late edits, then the runner", "state.md §8.2 (edits after the last acknowledged renew)", async () => {
        const f = frozen as Frozen;
        await thawAgentsFirst(f, "the machine's agent wrote m-late.md and shared.md after its lease ended", () =>
          readIfExists(join(x.machineRoot, "s1b", "m-late.md")) === lateText && readIfExists(join(x.machineRoot, shared)) === lateShared);
      });
    } finally {
      if (frozen !== null) thaw(frozen);
    }

    await step("S1b: the thawed machine stops driving the session on its own", "modes.md §5.5; state.md §8.2", async () => {
      // The machine learns of the loss from the buffered lease.lost {superseded} (modes.md §5.6) or its own fence
      // (§5.5), whichever it reads first; either way it stops the session's agent (handoff.md §4).
      await waitFor("the machine stopped the session's agent", (seen) => {
        seen.value = machineAgents.filter((p) => alive(p.pid));
        return machineAgents.every((p) => !alive(p.pid)) ? true : undefined;
      }, { timeoutMs: 30_000 });
      const fenced = readFileSync(runner.o.logFile, "utf8").includes(`"msg":"lease self-fenced","component":"leases","sessionId":"${sid}"`);
      console.info(`[chaos] S1b: the machine was frozen ${String((frozen?.thawedAt ?? 0) - (frozen?.at ?? 0))} ms; it self-fenced: ${String(fenced)}`);
      await waitFor("the machine device is online", async () => ((await presence(x, x.machineId)) === "online" ? true : undefined), { timeoutMs: 90_000 });
    });

    await step("S1b: invariants: one runner per epoch, nothing late accepted, nothing lost, converged", "modes.md §5.3 (CR-28); state.md §8.2, §13.4", async () => {
      await runPrompt(x, sid, `fake:read ${shared}\nfake:ls s1b\nfake:echo s1b checked`, x.laptopId, "the laptop's next turn");
      const lt = findTranscript(laptop.claudeConfigDir, sid) as string;
      expect(lastRead(lt, shared)?.result).toBe("v2 from the laptop");
      const events = await viewerHasAll(x, sid);
      console.info(`[chaos] S1b events: ${events.filter((e) => e.type !== "acp.update").map((e) => `${e.seq}:${e.type}:${e.deviceId === "router" ? "R" : e.deviceId === x.laptopId ? "L" : "M"}:e${String(e.epoch)}${e.type === "turn.ended" ? `:${String(e.data.stopReason)}` : ""}`).join(" ")}`);
      expect(epochsWithTwoRunners(events)).toEqual([]);
      expect(eventsAfterLeaseLost(events)).toEqual([]);
      expect(agentText(events).includes("machine turn finished")).toBe(false);
      const frozenTurn = turnOf(events, longPrompt);
      expect(frozenTurn.started?.deviceId).toBe(x.machineId);
      expect(frozenTurn.ended.map((e) => [e.deviceId, e.data.stopReason])).toEqual([["router", "lease_lost"]]);
      const tree = await converged(x);
      expect(tree.get(shared)).toBe(sha256("v2 from the laptop"));
      expect(tree.get("s1b/m-before.md")).toBe(sha256("written by the machine before the freeze"));
      expect(tree.has("s1b/m-late.md"), `the fenced machine's late write landed as a regular file: ${treeString(tree)}`).toBe(false);
      // The thawed machine's late edits survive as one conflict copy each (state.md §8.2); the laptop's v2 stays current.
      expect(copiesOf(tree, "s1b/m-late.md").map((p) => tree.get(p)), `the late new file is one conflict copy: ${treeString(tree)}`).toEqual([sha256(lateText)]);
      expect(copiesOf(tree, shared).map((p) => tree.get(p)), `the late edit of shared.md is one conflict copy: ${treeString(tree)}`).toEqual([sha256(lateShared)]);
      await expectLeaseLostEdit(x, x.machineId, "s1b/m-late.md", "the machine's lease_lost_edits warning lists s1b/m-late.md");
      const branches = await branchTranscripts(s.phone, laptop.deviceToken(), sid);
      const writes = branches.flatMap((b) => agentWrites(b.text));
      console.info(`[chaos] S1b: conflict branches ${branches.map((b) => b.path).join(", ")}; their writes ${JSON.stringify(writes)}; tree ${treeString(tree)}`);
      await expectWritesSurvive(x, writes, tree);
      await expectOneCopyOfEachRecord(x, sid, lt);
    });
  });

  it("S1c: two runners for one machine: a second runner starts while the first runs a turn", async () => {
    const x = await W();
    const s = x.s;
    const laptop = laptopOf(x);
    const runner = runnerOf(x);
    const provider = s.provider;
    if (provider === null) throw new Error("no provider");
    const shared = "s1c/shared.md";
    const lateText = "written by runner one after the second runner took over";
    const lateShared = "late edit by runner one";
    const agentsBefore = new Set(agentsOf(provider.current).map((p) => p.pid));
    const sid = await step("S1c setup: the laptop sleeps with the session at rest; the owner picks the machine, which runs it", "handoff.md §3; modes.md §4.1 (run-on, D-452)", async () => {
      const id = await createOnLaptop(x, `fake:write ${shared} v1 from the laptop\nfake:echo s1c ready`);
      await waitFor("shared.md in the router", async () => ((await routerHas(x, shared, "v1 from the laptop")) ? true : undefined), { timeoutMs: SYNC_MS });
      await laptop.control.power("will_sleep");
      await laptop.control.network(false);
      expect((await s.phone.runOn(id, x.machineId)).status, "the pick is accepted").toBe(202);
      await runPrompt(x, id, "fake:echo s1c on the machine", x.machineId, "a first machine turn", 120_000);
      return id;
    });
    const first = provider.current;
    let epoch = 0;
    let longPrompt = "";
    let clone: ManagedProcess | null = null;
    const cloneDir = join(s.runDir, "m2");
    let runnerOneAgents: Proc[] = [];
    let lateDueAt = 0;
    try {
      await step("S1c: proven point: runner #1 runs a long turn (its first file in the router)", "modes.md §2 Instances", async () => {
        lateDueAt = Date.now() + 12_000;
        const res = await s.phone.prompt(
          sid,
          ["fake:write s1c/a-before.md written by runner one", "fake:sleep 12000", `fake:write s1c/a-late.md ${lateText}`, `fake:write ${shared} ${lateShared}`, "fake:echo runner one finished"].join("\n"),
        );
        longPrompt = res.prompt.promptId;
        await waitFor("a-before.md in the router while runner #1's turn runs", async (seen) => {
          const ss = await s.phone.session(sid);
          seen.value = ss;
          return ss.state === "running" && (await routerHas(x, "s1c/a-before.md", "written by runner one")) ? true : undefined;
        }, { timeoutMs: 60_000 });
        epoch = (await s.phone.session(sid)).epoch;
        runnerOneAgents = agentsOf(first).filter((p) => !agentsBefore.has(p.pid));
        expect(runnerOneAgents.length, `runner #1 started one agent for the session: ${JSON.stringify(runnerOneAgents)}`).toBe(1);
      });

      clone = startCloneRunner(runner, cloneDir, join(s.runDir, "logs", "runner-clone.log"));
      await step("S1c: the second runner's hello ends runner #1's lease; it continues the cut turn", "modes.md §2 Instances (CR-4), §5.5; stream.md §4.3", async () => {
        await waitFor("turn.ended {lease_lost} for runner #1's epoch", async (seen) => {
          const ends = leaseLostEnds(await s.phone.allEvents(sid));
          seen.value = ends.map((e) => e.epoch);
          return ends.some((e) => e.epoch === epoch) ? true : undefined;
        }, { timeoutMs: 60_000 });
        await waitFor("the second runner continued the cut turn", async (seen) => {
          const ss = await s.phone.session(sid);
          seen.value = ss;
          return ss.state === "idle" && ss.epoch > epoch && ss.lastHolderDeviceId === x.machineId && findTranscript(join(cloneDir, "h", ".claude"), sid) !== null ? true : undefined;
        }, { timeoutMs: 120_000 });
      });

      await step("S1c: runner #1 stops its agent on its own; the second runner writes shared.md", "modes.md §2 Instances (CR-4), §5.5; state.md §8.2", async () => {
        await waitFor("runner #1 stopped the session's agent", (seen) => {
          seen.value = runnerOneAgents.filter((p) => alive(p.pid));
          return runnerOneAgents.every((p) => !alive(p.pid)) ? true : undefined;
        }, { timeoutMs: 15_000 });
        await runPrompt(x, sid, `fake:write ${shared} v2 from runner two\nfake:echo runner two wrote shared`, x.machineId, "the second runner's turn");
        await waitFor("v2 in the router", async () => ((await routerHas(x, shared, "v2 from runner two")) ? true : undefined), { timeoutMs: SYNC_MS });
        // The two runners stay up until runner #1's turn would have written its late files (the fault is held).
        await waitFor("runner #1's late writes would have landed", () => (Date.now() > lateDueAt + 5_000 ? true : undefined), { timeoutMs: 30_000, intervalMs: 500 });
        expect(readIfExists(join(x.machineRoot, "s1c", "a-late.md")), "runner #1's agent wrote after the 4409").toBeNull();
      });

      // A runner that was killed is silent. Runner #1 speaks again, after reconnectMaxMs (30 s) at the latest: two run.
      await step("S1c: runner #1 says hello again beside the second runner, and the hub warns of two", "modes.md §2 Instances", async () => {
        await waitFor("warning duplicate_instance", async (seen) => {
          const codes = (await warningCodes(x)).map((wa) => wa.code);
          seen.value = codes;
          return codes.includes("duplicate_instance") ? true : undefined;
        }, { timeoutMs: 60_000 });
      });
    } finally {
      if (clone !== null) await (clone as ManagedProcess).stop({ graceMs: 20_000 });
    }

    await step("S1c: runner #1 reconnects alone, finds its lease gone and stops driving the session", "modes.md §5.5; handoff.md §9", async () => {
      expect(first?.running, "runner #1 is still running").toBe(true);
      await waitFor("the machine device is online again", async () => ((await presence(x, x.machineId)) === "online" ? true : undefined), { timeoutMs: 90_000 });
      await runPrompt(x, sid, `fake:read ${shared}\nfake:ls s1c\nfake:echo s1c checked`, x.machineId, "runner #1 takes the session again", 120_000);
      await laptop.control.power("did_wake");
      await laptop.control.network(true);
      await laptop.waitConnected();
    });

    await step("S1c: invariants: nothing of runner #1 after its loss accepted as current, nothing lost, converged", "modes.md §5.3 (CR-28), §5.5; state.md §8.2", async () => {
      const events = await viewerHasAll(x, sid);
      console.info(`[chaos] S1c events: ${events.filter((e) => e.type !== "acp.update").map((e) => `${e.seq}:${e.type}:${e.deviceId === "router" ? "R" : e.deviceId === x.laptopId ? "L" : "M"}:e${String(e.epoch)}${e.type === "turn.ended" ? `:${String(e.data.stopReason)}` : ""}`).join(" ")}`);
      expect(eventsAfterLeaseLost(events)).toEqual([]);
      expect(agentText(events).includes("runner one finished")).toBe(false);
      const cut = turnOf(events, longPrompt);
      expect(cut.ended.map((e) => [e.deviceId, e.data.stopReason])).toEqual([["router", "lease_lost"]]);
      const mt = findTranscript(runner.claudeConfigDir, sid) as string;
      expect(lastRead(mt, shared)?.result, "runner #1's agent reads the second runner's shared.md").toBe("v2 from runner two");
      const tree = await converged(x);
      expect(tree.get(shared)).toBe(sha256("v2 from runner two"));
      expect(tree.get("s1c/a-before.md")).toBe(sha256("written by runner one"));
      expect(tree.has("s1c/a-late.md"), `runner #1's write after its loss landed as a regular file: ${treeString(tree)}`).toBe(false);
      const copies = [...copiesOf(tree, "s1c/a-late.md"), ...copiesOf(tree, shared)];
      const copyTexts = await Promise.all(copies.map(async (p) => (await s.phone.download(s.spaceNs, p)).toString("utf8")));
      console.info(`[chaos] S1c: tree ${treeString(tree)}; warnings ${JSON.stringify(await warningCodes(x))}`);
      // Runner #1 stopped at the 4409, before its late writes; a conflict copy could only hold one of them.
      for (const t of copyTexts) expect([lateText, lateShared], "an unexpected conflict copy").toContain(t);
      const branches = await branchTranscripts(s.phone, laptop.deviceToken(), sid);
      // Runner #1 branches its cut turn while its socket is down: the branch still carries its name (state.md §13.4).
      for (const b of branches) expect(b.path, "a conflict branch named after the device").toMatch(/\/e2e-(machine|laptop)-\d{8}T\d{6}Z\/transcript\.jsonl$/);
      await expectWritesSurvive(x, branches.flatMap((b) => agentWrites(b.text)), tree);
    });
  });
});

function readIfExists(path: string): string | null {
  try {
    return readFileSync(path, "utf8");
  } catch {
    return null;
  }
}
