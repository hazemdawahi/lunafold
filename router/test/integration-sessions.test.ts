// Integration phase 2 (docs/integration/router.md, worklist-device router items 1–7): laptop shutdown (S1), metadata
// sessions waiting for the laptop's upload (S5), the stale terminal pause (S6), prompt delivery only to acp or
// prompt-injecting holders (S20), snapshot markers (S19), retry eligibility (modes.md §3.3) and space_too_large (CR-15).
// FakeMachineProvider under a fake clock; one deployment for the file, tests run in order.
import { runDurableObjectAlarm, runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS, type PausedReason } from "../../contracts/ts/src/index.ts";
import { FakeMachineProvider } from "../../contracts/ts/src/machine-provider.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { setProviderFactory } from "../src/control/provider.ts";
import { newSessionRec } from "../src/control/sessions/model.ts";
import { setClock } from "../src/lib/clock.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { bootstrap, call, device, fails, key, ok, registers, runOn, sleep, viewer, webLogin, type Deployment, type Json, type Peer, type Web } from "./helpers/client.ts";

const clock = { t: Date.now() + 3_600_000 };
const fake = new FakeMachineProvider("fly", "paid");
let dep: Deployment;
let web: Web;
let runner: Peer | null = null;
let k = 70_000;
const nextKey = () => key(++k);
const stub = () => env.CONTROL.getByName("control");
const sid = (n: number) => `c1c1c1c1-0000-4000-8000-${String(n).padStart(12, "0")}`;
const RESUME_FROM = { agentSeq: 0, spaceSeqs: {}, transcript: null };

async function withApp<T>(fn: (app: App) => T | Promise<T>): Promise<T> {
  return runInDurableObject(stub(), async (instance: Control) => fn((instance as unknown as { app: App }).app));
}

async function until(cond: () => Promise<boolean>, what: string): Promise<void> {
  for (let i = 0; i < 200; i++) {
    if (await cond()) return;
    await sleep(5);
  }
  throw new Error(`timed out: ${what}`);
}

const session = (id: string) => ok(call("GET", `/v1/sessions/${id}`, { cookie: web.cookie }));
const prompt = (id: string, text: string) => call("POST", `/v1/sessions/${id}/prompt`, { cookie: web.cookie }, { idempotencyKey: nextKey(), content: [{ type: "text", text }] });
const retry = (id: string) => call("POST", `/v1/sessions/${id}/retry`, { cookie: web.cookie }, {});
const toMachine = (id: string) => ok(runOn(web, id, dep.machine.device.deviceId), 202);
const grantsFor = (p: Peer, id: string) => p.messages.filter((m) => m.type === "lease.granted" && m.lease.sessionId === id);
const grantOf = (p: Peer, id: string) => p.wait((m) => m.type === "lease.granted" && m.lease.sessionId === id, `lease.granted for ${id}`);

function registration(id: string, extra: Json = {}): Json {
  return { sessionId: id, agent: "claude", spaceId: dep.space.spaceId, cwd: "", title: null, kind: "tui", stateSync: "full", stateBytes: null, updatedAt: clock.t, createdAt: clock.t, attached: null, ...extra };
}

async function register(p: Peer, id: string, extra: Json = {}): Promise<void> {
  expect((await registers(p, registration(id, extra))).type).toBe("ack");
}

async function event(eventKey: string, type: string, data: Json): Promise<Json> {
  return { eventKey, type, ts: clock.t, contentHash: await sha256Hex(JSON.stringify(data)), data };
}

beforeAll(async () => {
  setClock(() => clock.t);
  fake.now = () => clock.t;
  setProviderFactory(() => fake);
  dep = await bootstrap("fly");
  web = await webLogin(dep.admin.token);
});

afterAll(() => {
  runner?.close();
  setClock(null);
  setProviderFactory(null);
});

describe("snapshot marker (S19, stream.md sessions.changed)", () => {
  it("sends an empty snapshot as one page with snapshot.done = true", async () => {
    const { peer } = await viewer(web.cookie, ["sessions"]);
    const page = await peer.next("sessions.changed");
    expect([page.sessions, page.removed, page.snapshot]).toEqual([[], [], { done: true }]);
    peer.close();
  });
});

describe("device worklist router items (modes.md §3–§7)", () => {
  it("1: handles a laptop's presence.sleeping {reason: shutdown} like system_sleep; its busy session waits, and moves to the machine on the owner's pick", async () => {
    const id = sid(1);
    const { peer } = await device(dep.laptop.token, "laptop");
    await register(peer, id);
    const lease = (await peer.request({ type: "lease.request", sessionId: id, kind: "tui", reason: "tui_started" })).result.lease;
    await peer.request({ type: "session.state", sessionId: id, epoch: lease.epoch, state: "running" });
    expect((await peer.request({ type: "presence.sleeping", reason: "shutdown" })).type).toBe("ack");
    const devices = (await ok(call("GET", "/v1/devices", { cookie: web.cookie }))).devices as Json[];
    expect(devices.find((d) => d.deviceId === dep.laptop.device.deviceId).presence).toBe("sleeping");
    const continuation = { needed: true, reason: "shutdown", turnState: "mid_turn" };
    expect((await peer.request({ type: "lease.release", sessionId: id, epoch: lease.epoch, continuation, resumeFrom: RESUME_FROM })).type).toBe("ack");
    const waits = await session(id);
    expect([waits.state, waits.pausedReason, waits.continueOn]).toEqual(["paused", "laptop_away", dep.machine.device.deviceId]);
    expect(fake.calls).not.toContain("start");
    await toMachine(id);
    await until(async () => fake.calls.includes("start"), "machine start");
    runner = (await device(dep.machine.token, "machine")).peer;
    const granted = await grantOf(runner, id);
    expect(granted.continuation).toMatchObject({ needed: true, reason: "shutdown" });
    runner.send({ type: "ack", replyTo: granted.id });
    peer.close();
  });

  it("2: asks the laptop for a metadata session's state once and grants the machine only after the re-register", async () => {
    const id = sid(2);
    const { peer } = await device(dep.laptop.token, "laptop");
    await register(peer, id, { stateSync: "metadata" });
    await toMachine(id);
    await ok(prompt(id, "continue"), 202);
    const upload = await peer.next("session.upload_request");
    expect(upload).toMatchObject({ sessionId: id, scope: "resume" });
    clock.t += DEFAULTS.presenceCheckIntervalMs;
    await runDurableObjectAlarm(stub());
    await sleep(20);
    expect(grantsFor(runner!, id)).toEqual([]);
    expect(peer.messages.filter((m) => m.type === "session.upload_request")).toEqual([]);
    expect((await session(id)).state).toBe("handoff");
    peer.send({ type: "ack", replyTo: upload.id });
    await register(peer, id, { stateSync: "full" });
    await grantOf(runner!, id);
    peer.close();
  });

  it("2: an error answer to the upload request pauses with state_unavailable; a retry sends the request again", async () => {
    const id = sid(3);
    const { peer } = await device(dep.laptop.token, "laptop");
    await register(peer, id, { stateSync: "metadata" });
    await toMachine(id);
    await ok(prompt(id, "continue"), 202);
    const upload = await peer.next("session.upload_request");
    peer.send({ type: "error", replyTo: upload.id, code: "internal", message: "the upload failed", retryable: false });
    await until(async () => (await session(id)).pausedReason === "state_unavailable", "paused(state_unavailable)");
    expect((await session(id)).state).toBe("paused");
    expect(grantsFor(runner!, id)).toEqual([]);
    expect((await ok(retry(id), 202)).session.state).toBe("handoff");
    expect(await peer.next("session.upload_request")).toMatchObject({ sessionId: id, scope: "resume" });
    peer.close();
  });

  it("3: pauses with open_in_stale_terminal while an unwrapped terminal has the session, until the attachment clears", async () => {
    const id = sid(4);
    const { peer } = await device(dep.laptop.token, "laptop");
    await peer.request({ type: "presence.sleeping", reason: "system_sleep" });
    await register(peer, id);
    await ok(prompt(id, "hello"), 202);
    expect((await session(id)).pausedReason).toBe("laptop_away");
    await register(peer, id, { attached: { kind: "tui", wrapped: false } });
    await peer.request({ type: "presence.awake" });
    const s = await session(id);
    expect([s.state, s.pausedReason]).toEqual(["paused", "open_in_stale_terminal"]);
    await sleep(20);
    expect(grantsFor(peer, id)).toEqual([]);
    await fails(prompt(id, "more"), 409, "open_in_terminal");
    expect((await fails(retry(id), 409, "invalid_state")).details).toEqual({ state: "paused" });
    await register(peer, id, { attached: null });
    await grantOf(peer, id);
    peer.close();
  });

  it("4: sends no session.prompt to a tui lease without a prompt-injecting wrapper", async () => {
    const id = sid(5);
    const { peer } = await device(dep.laptop.token, "laptop");
    await register(peer, id);
    const lease = (await peer.request({ type: "lease.request", sessionId: id, kind: "tui", reason: "tui_started" })).result.lease;
    await peer.request({ type: "session.state", sessionId: id, epoch: lease.epoch, state: "idle" });
    await ok(prompt(id, "queued"), 202);
    await sleep(50);
    expect(peer.messages.filter((m) => m.type === "session.prompt")).toEqual([]);
    expect((await session(id)).queue).toHaveLength(1);
    peer.close();
  });

  it("6: retries error and the retryable pauses only; other pauses answer 409 invalid_state", async () => {
    const id = sid(6);
    const { peer } = await device(dep.laptop.token, "laptop");
    await peer.request({ type: "presence.sleeping", reason: "system_sleep" });
    await register(peer, id);
    await ok(prompt(id, "waiting"), 202);
    const retryable: Record<PausedReason, boolean> = {
      laptop_away: false,
      machine_not_configured: false,
      machine_start_failed: true,
      machine_offline: false,
      agent_auth_missing: false,
      state_unavailable: true,
      open_in_stale_terminal: false,
      space_too_large: true,
      agent_auth_failed: true,
      input_timeout: true,
      budget_exceeded: false,
      trust_needed: false,
      agent_not_available: false,
    };
    const patch = (p: { stickyPause?: PausedReason | null; errorReason?: string | null }) =>
      withApp((app) => {
        const s = app.sessions.get(id)!;
        Object.assign(s, p);
        app.sessions.store.save(s);
      });
    for (const [reason, eligible] of Object.entries(retryable)) {
      await patch({ stickyPause: reason as PausedReason });
      if (eligible) expect((await ok(retry(id), 202)).session.pausedReason, reason).toBe("laptop_away");
      else expect((await fails(retry(id), 409, "invalid_state")).details, reason).toEqual({ state: "paused" });
    }
    await patch({ stickyPause: null, errorReason: "internal" });
    expect((await ok(retry(id), 202)).session.state).toBe("paused");
    expect((await session(id)).pausedReason).toBe("laptop_away");
    peer.close();
  });

  it("7: insufficient_storage for machineSpaceMaxPercent pauses with space_too_large; a retry or a pick of the laptop clears it", async () => {
    const id = sid(7);
    const { peer } = await device(dep.laptop.token, "laptop");
    await register(peer, id);
    await toMachine(id);
    await ok(prompt(id, "build"), 202);
    let n = 0;
    const tooLarge = async () => {
      const granted = await grantOf(runner!, id);
      runner!.send({ type: "ack", replyTo: granted.id });
      const epoch = granted.lease.epoch;
      await runner!.request({ type: "session.state", sessionId: id, epoch, state: "idle" });
      const error = { code: "insufficient_storage", message: "the space is too large for this machine", retryable: false, details: { limitName: "machineSpaceMaxPercent", spaceId: dep.space.spaceId } };
      expect((await runner!.request({ type: "session.events", sessionId: id, epoch, events: [await event(`error:${++n}`, "session.error", { error })] })).type).toBe("ack");
      const continuation = { needed: true, reason: "none", turnState: "idle" };
      expect((await runner!.request({ type: "lease.release", sessionId: id, epoch, continuation, resumeFrom: RESUME_FROM })).type).toBe("ack");
      const s = await session(id);
      expect([s.state, s.pausedReason, s.errorReason ?? null]).toEqual(["paused", "space_too_large", null]);
    };
    await tooLarge();
    expect((await ok(retry(id), 202)).session.state).toBe("handoff");
    await tooLarge();
    expect((await session(id)).continueOn).toBe(dep.laptop.device.deviceId);
    await ok(runOn(web, id, dep.laptop.device.deviceId), 202);
    expect((await session(id)).pausedReason).toBeNull();
    expect(await grantOf(peer, id)).toMatchObject({ reason: "bring_back", continuation: { needed: true } });
    peer.close();
  });
});

describe("snapshot marker with several pages (S19)", () => {
  it("marks 2.5 pages done false, false, true; live changes carry no snapshot", async () => {
    const max = DEFAULTS.sessionsChangedPageMax;
    await withApp((app) => {
      const have = app.sessions.sessions().filter((s) => !s.archived).length;
      for (let i = 0; i < max * 2 + max / 2 - have; i++) {
        app.sessions.store.save(newSessionRec(`d5d5d5d5-0000-4000-8000-${String(i).padStart(12, "0")}`, clock.t, { spaceId: dep.space.spaceId }));
      }
    });
    const { peer } = await viewer(web.cookie, ["sessions"]);
    const pages = [await peer.next("sessions.changed"), await peer.next("sessions.changed"), await peer.next("sessions.changed")];
    expect(pages.map((p) => [p.sessions.length, p.snapshot])).toEqual([
      [max, { done: false }],
      [max, { done: false }],
      [max / 2, { done: true }],
    ]);
    const laptop = await device(dep.laptop.token, "laptop");
    await register(laptop.peer, sid(8));
    const live = await peer.next("sessions.changed");
    expect(live.sessions.map((s: Json) => s.sessionId)).toContain(sid(8));
    expect(live).not.toHaveProperty("snapshot");
    laptop.peer.close();
    peer.close();
  });
});
