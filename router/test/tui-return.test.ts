// A session that left a terminal comes back to it (handoff.md §5, §6, §7, §10 and A5; modes.md §4, §4.1, §5.2 item 6,
// §7; agents.md §4.4–§4.5). The owner put it on the machine, and it stays there when the laptop wakes (D-129, D-450):
// the wake sends no revoke and the summary offers "Switch to laptop" (`canSwitchToLaptop`); only the owner's pick
// (bring-back or run-on) moves it. When the session comes to a laptop where a `lunafold claude` wrapper has it open, the
// grant is `tui` and the wrapper restarts `claude -r <id>` in that terminal. A plain `claude` (hooks only) keeps it
// paused until it exits; no terminal, or a wrapper that is gone, gets `acp`; so does a session with prompts waiting,
// because only `acp` leases (or a wrapper with prompt_injection) take prompts. A grant to another device clears the
// attachment, and the laptop does not register an unchanged session again: the router remembers the wrapper until the
// laptop registers the session again or connects as another daemon process. One deployment for the file,
// FakeMachineProvider under a fake clock; tests run in order.
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { FakeMachineProvider } from "../../contracts/ts/src/machine-provider.ts";
import { setProviderFactory } from "../src/control/provider.ts";
import { setClock } from "../src/lib/clock.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { bootstrap, call, copyOf, device, fails, key, ok, registers, runOn, sleep, webLogin, type Deployment, type Json, type Peer, type Web } from "./helpers/client.ts";

const clock = { t: Date.now() + 3_600_000 };
const fake = new FakeMachineProvider("fly", "paid");
let dep: Deployment;
let web: Web;
const peers: Peer[] = [];
let k = 7000;
const sid = (n: number) => `7e3a1b00-0000-4000-8000-${String(n).padStart(12, "0")}`;
const RESUME_FROM = { agentSeq: 0, spaceSeqs: {}, transcript: null };
/** stream.md §7.5 `attached` as the laptop reports it: a wrapper's child, or a plain `claude` the hooks found. */
const WRAPPED = { kind: "tui", wrapped: true, pid: 4242 };
/** The child the wrapper started again with `claude -r <id>`. */
const RESTARTED = { kind: "tui", wrapped: true, pid: 4244 };
const PLAIN = { kind: "tui", wrapped: false, pid: 4343 };
const idle = (reason: string) => ({ needed: false, reason, turnState: "idle" });

const session = (id: string): Promise<Json> => ok(call("GET", `/v1/sessions/${id}`, { cookie: web.cookie }));
const grantOf = (p: Peer, id: string) => p.wait((m) => m.type === "lease.granted" && m.lease.sessionId === id, `lease.granted for ${id}`);
const revokeOf = (p: Peer, id: string, when: string) =>
  p.wait((m) => m.type === "lease.revoke" && m.sessionId === id && m.when === when, `lease.revoke ${when} for ${id}`);
/** The owner's "Switch to laptop" (bring-back, handoff.md §6) with the 0.1.0 body: `now`. */
const switchRoute = (id: string) => ok(call("POST", `/v1/sessions/${id}/bring-back`, { cookie: web.cookie }, {}), 202);

async function connected(token: string, role: "laptop" | "machine", extra: Json = {}): Promise<Peer> {
  const { peer } = await device(token, role, extra);
  peers.push(peer);
  return peer;
}

async function register(p: Peer, id: string, attached: Json): Promise<void> {
  const session = {
    sessionId: id,
    agent: "claude",
    spaceId: dep.space.spaceId,
    cwd: "",
    title: null,
    kind: attached === null ? "acp" : "tui",
    stateSync: "full",
    stateBytes: null,
    updatedAt: clock.t,
    createdAt: clock.t,
    attached,
  };
  expect((await registers(p, session)).type).toBe("ack");
}

async function event(eventKey: string, type: string, data: Json): Promise<Json> {
  return { eventKey, type, ts: clock.t, contentHash: await sha256Hex(JSON.stringify(data)), data };
}

async function prompt(id: string, text: string): Promise<string> {
  const r = await ok(call("POST", `/v1/sessions/${id}/prompt`, { cookie: web.cookie }, { idempotencyKey: key(++k), content: [{ type: "text", text }] }), 202);
  return r.prompt.promptId as string;
}

/** The holder takes the delivered prompt and starts its turn; the turn.started drops the prompt from the queue. */
async function startTurn(p: Peer, id: string, epoch: number, turnId: string): Promise<string> {
  const delivery = await p.wait((m) => m.type === "session.prompt" && m.sessionId === id, `session.prompt for ${id}`);
  p.send({ type: "ack", replyTo: delivery.id });
  const started = await event(`turn:${turnId}`, "turn.started", { turnId, promptId: delivery.prompt.promptId, source: "viewer", prompt: delivery.prompt.content });
  expect((await p.request({ type: "session.events", sessionId: id, epoch, events: [started] })).type).toBe("ack");
  expect((await p.request({ type: "session.state", sessionId: id, epoch, state: "running" })).type).toBe("ack");
  const promptId = delivery.prompt.promptId as string;
  const copy = await event(`msg:${promptId}:0`, "acp.update", copyOf(promptId)); // the conversation is stored as it grows
  expect((await p.request({ type: "session.events", sessionId: id, epoch, events: [copy] })).type).toBe("ack");
  return promptId;
}

async function endTurn(p: Peer, id: string, epoch: number, turnId: string): Promise<void> {
  const ended = await event(`turn:${turnId}:end`, "turn.ended", { turnId, stopReason: "end_turn", error: null });
  expect((await p.request({ type: "session.events", sessionId: id, epoch, events: [ended] })).type).toBe("ack");
  expect((await p.request({ type: "session.state", sessionId: id, epoch, state: "idle" })).type).toBe("ack");
}

/** The terminal on the laptop takes the lease (SessionStart hook, `tui_started`) and reports idle. */
async function terminalLease(laptop: Peer, id: string): Promise<Json> {
  const lease = (await laptop.request({ type: "lease.request", sessionId: id, kind: "tui", reason: "tui_started" })).result.lease;
  expect((await laptop.request({ type: "session.state", sessionId: id, epoch: lease.epoch, state: "idle" })).type).toBe("ack");
  return lease;
}

/** The machine connects, gets the session for the waiting prompt and runs that turn (to its end unless `busy`). */
async function cloudTurn(id: string, busy = false): Promise<{ machine: Peer; epoch: number; turnId: string }> {
  const machine = await connected(dep.machine.token, "machine");
  const granted = await grantOf(machine, id);
  expect(granted.lease.kind).toBe("acp");
  machine.send({ type: "ack", replyTo: granted.id });
  const epoch = granted.lease.epoch as number;
  expect((await machine.request({ type: "session.state", sessionId: id, epoch, state: "idle" })).type).toBe("ack");
  const turnId = `cloud${id.slice(-3)}`;
  await startTurn(machine, id, epoch, turnId);
  if (!busy) await endTurn(machine, id, epoch, turnId);
  const s = await session(id);
  expect([s.where, s.lease?.holderDeviceId, s.attached]).toEqual(["cloud", dep.machine.device.deviceId, null]);
  return { machine, epoch, turnId };
}

/**
 * The laptop has `id` open (`attached`; a terminal holds a tui lease, released when the lid closes); the phone prompts
 * while it sleeps, the owner continues the session on the machine, and the machine runs that turn (to its end unless
 * `busy`). The machine's grant clears `attached`.
 */
async function toCloud(laptop: Peer, id: string, attached: Json, busy = false): Promise<{ machine: Peer; epoch: number; turnId: string }> {
  await register(laptop, id, attached);
  const lease = attached === null ? null : await terminalLease(laptop, id);
  expect((await laptop.request({ type: "presence.sleeping", reason: "system_sleep" })).type).toBe("ack");
  if (lease !== null) {
    expect((await laptop.request({ type: "lease.release", sessionId: id, epoch: lease.epoch, continuation: idle("sleep"), resumeFrom: RESUME_FROM })).type).toBe("ack");
  }
  await prompt(id, "fake:echo hello from the cloud");
  await ok(runOn(web, id, dep.machine.device.deviceId), 202);
  return cloudTurn(id, busy);
}

/** The laptop wakes. Its registration of the session did not change, so it does not send it again (deduped). */
async function wake(laptop: Peer): Promise<void> {
  expect((await laptop.request({ type: "presence.awake" })).type).toBe("ack");
}

/** The session stays on the machine (modes.md §4.1): no revoke reached it, and the summary offers the switch. */
async function staysOnMachine(machine: Peer, id: string): Promise<void> {
  await sleep(50);
  expect(machine.messages.filter((m) => m.type === "lease.revoke" && m.sessionId === id)).toEqual([]);
  const s = await session(id);
  expect([s.where, s.canSwitchToLaptop]).toEqual(["cloud", true]);
}

/** The owner switches the idle session the machine holds: it gets the revoke (now, bring_back) and gives it back with no turn cut. */
async function switchToLaptop(machine: Peer, id: string, epoch: number): Promise<void> {
  await switchRoute(id);
  const revoke = await revokeOf(machine, id, "now");
  expect(revoke).toMatchObject({ epoch, reason: "bring_back" });
  machine.send({ type: "ack", replyTo: revoke.id });
  const release = { type: "lease.release", sessionId: id, epoch, continuation: idle("bring_back"), resumeFrom: RESUME_FROM };
  expect((await machine.request(release)).type).toBe("ack");
}

/** The machine gives back the idle session on its own, leaseIdleReleaseMs after its turn ended (modes.md §5.7). */
async function idleRelease(machine: Peer, id: string, epoch: number): Promise<void> {
  const release = { type: "lease.release", sessionId: id, epoch, continuation: idle("none"), resumeFrom: RESUME_FROM };
  expect((await machine.request(release)).type).toBe("ack");
  const s = await session(id);
  expect([s.where, s.lease]).toEqual(["cloud", null]);
}

const noGrant = async (p: Peer, id: string) => {
  await sleep(50);
  expect(p.messages.filter((m) => m.type === "lease.granted" && m.lease.sessionId === id)).toEqual([]);
};

beforeAll(async () => {
  setClock(() => clock.t);
  fake.now = () => clock.t;
  setProviderFactory(() => fake);
  dep = await bootstrap("fly");
  web = await webLogin(dep.admin.token);
});

afterAll(() => {
  for (const p of peers) p.close();
  setClock(null);
  setProviderFactory(null);
});

describe("the laptop sleeps, the machine runs a turn, the laptop wakes, the owner switches (handoff.md §5, §6)", () => {
  it("the wake sends no revoke; Switch to laptop grants the session as tui to the wrapper that has it open, with no registration after the wake", async () => {
    const id = sid(1);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch } = await toCloud(laptop, id, WRAPPED);
    await wake(laptop);
    await staysOnMachine(machine, id);
    // The machine's release reaches the router before anything from the laptop (the order is not guaranteed).
    await switchToLaptop(machine, id, epoch);
    const back = await grantOf(laptop, id);
    expect(back).toMatchObject({ reason: "bring_back", lease: { holderDeviceId: dep.laptop.device.deviceId, epoch: epoch + 1, kind: "tui" } });
    expect(back.continuation).toBeNull();
    // The wrapper is the attached terminal again from the grant on: a web prompt is refused, not queued behind a tui
    // lease that takes no prompts (modes.md §7).
    expect((await session(id)).attached).toMatchObject({ deviceId: dep.laptop.device.deviceId, wrapped: true });
    await fails(call("POST", `/v1/sessions/${id}/prompt`, { cookie: web.cookie }, { idempotencyKey: key(++k), content: [{ type: "text", text: "hi" }] }), 409, "open_in_terminal");
    laptop.send({ type: "ack", replyTo: back.id });
    expect((await laptop.request({ type: "session.state", sessionId: id, epoch: epoch + 1, state: "idle" })).type).toBe("ack");
    // The wrapper's new child registers the session (a new pid): the terminal has it, so web prompts are refused.
    await register(laptop, id, RESTARTED);
    const s = await session(id);
    expect([s.state, s.where, s.kind, s.lease?.kind, s.attached?.wrapped, s.canSwitchToLaptop]).toEqual(["idle", "laptop", "tui", "tui", true, undefined]);
    await fails(call("POST", `/v1/sessions/${id}/prompt`, { cookie: web.cookie }, { idempotencyKey: key(++k), content: [{ type: "text", text: "hi" }] }), 409, "open_in_terminal");
  });

  it("the wake sends no revoke; Switch grants acp when no terminal has the session open", async () => {
    const id = sid(2);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch } = await toCloud(laptop, id, null);
    await wake(laptop);
    await staysOnMachine(machine, id);
    await switchToLaptop(machine, id, epoch);
    const back = await grantOf(laptop, id);
    expect(back).toMatchObject({ reason: "bring_back", lease: { epoch: epoch + 1, kind: "acp" } });
  });

  it("the wake sends no revoke; Switch grants acp when the wrapper exited before the session came back", async () => {
    const id = sid(3);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch } = await toCloud(laptop, id, WRAPPED);
    await wake(laptop);
    await register(laptop, id, null); // the terminal closed: the daemon registers the session without an attachment
    await staysOnMachine(machine, id);
    await switchToLaptop(machine, id, epoch);
    const back = await grantOf(laptop, id);
    expect(back).toMatchObject({ reason: "bring_back", lease: { epoch: epoch + 1, kind: "acp" } });
  });

  it("the wake sends no revoke; after Switch the session is paused while a plain claude has it open, and granted acp once it exits", async () => {
    const id = sid(4);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch } = await toCloud(laptop, id, PLAIN);
    await wake(laptop);
    await register(laptop, id, PLAIN); // CR-5: the laptop reports the live unwrapped terminal again
    await staysOnMachine(machine, id);
    await switchToLaptop(machine, id, epoch);
    await noGrant(laptop, id);
    const paused = await session(id);
    expect([paused.state, paused.pausedReason]).toEqual(["paused", "open_in_stale_terminal"]);
    await register(laptop, id, null);
    const back = await grantOf(laptop, id);
    expect(back).toMatchObject({ reason: "bring_back", lease: { epoch: epoch + 1, kind: "acp" } });
  });

  it("a prompt queued during the cloud turn runs on the machine after the wake", async () => {
    const id = sid(5);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch, turnId } = await toCloud(laptop, id, WRAPPED, true);
    const waiting = await prompt(id, "fake:echo queued while the cloud worked");
    await wake(laptop);
    await staysOnMachine(machine, id);
    await endTurn(machine, id, epoch, turnId);
    expect(await startTurn(machine, id, epoch, `next${id.slice(-3)}`)).toBe(waiting);
    await noGrant(laptop, id);
  });

  it("Switch mid-turn with a waiting prompt grants tui (prompt_injection) with the continuation", async () => {
    const id = sid(6);
    const laptop = await connected(dep.laptop.token, "laptop", { capabilities: ["wrapper", "prompt_injection"] });
    const { machine, epoch, turnId } = await toCloud(laptop, id, WRAPPED, true);
    const waiting = await prompt(id, "fake:echo queued while the cloud worked");
    await wake(laptop);
    await staysOnMachine(machine, id);
    await switchRoute(id);
    const revoke = await revokeOf(machine, id, "now");
    expect(revoke).toMatchObject({ epoch, reason: "bring_back" });
    machine.send({ type: "ack", replyTo: revoke.id });
    const cut = { needed: true, reason: "bring_back", turnState: "mid_turn", turnId, cutAt: clock.t, fromDeviceId: dep.machine.device.deviceId };
    expect((await machine.request({ type: "lease.release", sessionId: id, epoch, continuation: cut, resumeFrom: RESUME_FROM })).type).toBe("ack");
    const back = await grantOf(laptop, id);
    expect(back).toMatchObject({ reason: "bring_back", lease: { epoch: epoch + 1, kind: "tui" }, continuation: { needed: true, reason: "bring_back" } });
    laptop.send({ type: "ack", replyTo: back.id });
    expect((await laptop.request({ type: "session.state", sessionId: id, epoch: epoch + 1, state: "idle" })).type).toBe("ack");
    await register(laptop, id, RESTARTED); // the prompt goes through the wrapper whose child runs the session
    // The cut reply goes on first (D-603): the wrapper's child starts with it.
    await sleep(50);
    expect(laptop.messages.filter((m) => m.type === "session.prompt" && m.sessionId === id)).toEqual([]);
    const goesOn = await event(`turn:on${id.slice(-3)}`, "turn.started", { turnId: `on${id.slice(-3)}`, promptId: null, source: "terminal", prompt: null });
    expect((await laptop.request({ type: "session.events", sessionId: id, epoch: epoch + 1, events: [goesOn] })).type).toBe("ack");
    expect((await laptop.request({ type: "session.state", sessionId: id, epoch: epoch + 1, state: "running" })).type).toBe("ack");
    await endTurn(laptop, id, epoch + 1, `on${id.slice(-3)}`);
    expect(await startTurn(laptop, id, epoch + 1, `lap${id.slice(-3)}`)).toBe(waiting);
  });
});

describe("the terminal has its session again (handoff.md §5, §6, §9)", () => {
  it("bring back cuts the machine's turn and grants tui with the continuation to the wrapped terminal", async () => {
    const id = sid(7);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch, turnId } = await toCloud(laptop, id, WRAPPED, true);
    await wake(laptop);
    await staysOnMachine(machine, id);
    await ok(call("POST", `/v1/sessions/${id}/bring-back`, { cookie: web.cookie }, { when: "now" }), 202);
    const revoke = await revokeOf(machine, id, "now");
    expect(revoke).toMatchObject({ epoch, reason: "bring_back" });
    machine.send({ type: "ack", replyTo: revoke.id });
    const cut = { needed: true, reason: "bring_back", turnState: "mid_turn", turnId, cutAt: clock.t, fromDeviceId: dep.machine.device.deviceId };
    expect((await machine.request({ type: "lease.release", sessionId: id, epoch, continuation: cut, resumeFrom: RESUME_FROM })).type).toBe("ack");
    const back = await grantOf(laptop, id);
    expect(back).toMatchObject({ reason: "bring_back", lease: { epoch: epoch + 1, kind: "tui" }, continuation: { needed: true, reason: "bring_back" } });
  });

  it("a terminal turn cut by sleep waits for the laptop and comes back to its wrapper as tui", async () => {
    const id = sid(8);
    const laptop = await connected(dep.laptop.token, "laptop");
    await register(laptop, id, WRAPPED);
    const lease = (await laptop.request({ type: "lease.request", sessionId: id, kind: "tui", reason: "tui_prompt" })).result.lease;
    expect((await laptop.request({ type: "session.state", sessionId: id, epoch: lease.epoch, state: "running" })).type).toBe("ack");
    expect((await laptop.request({ type: "presence.sleeping", reason: "system_sleep" })).type).toBe("ack");
    const cut = { needed: true, reason: "sleep", turnState: "mid_turn", turnId: null, cutAt: clock.t, fromDeviceId: dep.laptop.device.deviceId };
    expect((await laptop.request({ type: "lease.release", sessionId: id, epoch: lease.epoch, continuation: cut, resumeFrom: RESUME_FROM })).type).toBe("ack");
    const away = await session(id);
    expect([away.state, away.pausedReason]).toEqual(["paused", "laptop_away"]);
    await wake(laptop);
    const back = await grantOf(laptop, id);
    expect(back).toMatchObject({ reason: "handoff", lease: { epoch: lease.epoch + 1, kind: "tui" }, continuation: { needed: true, reason: "sleep" } });
  });
});

describe("picks with the laptop awake (handoff.md §7, modes.md §4.1)", () => {
  /** The awake laptop has `id` open in a wrapper; the owner moves it to the machine, which runs a phone prompt. */
  async function moved(laptop: Peer, id: string, busy = false): Promise<{ machine: Peer; epoch: number; turnId: string }> {
    await register(laptop, id, WRAPPED);
    const lease = await terminalLease(laptop, id);
    await ok(runOn(web, id, dep.machine.device.deviceId), 202);
    const revoke = await revokeOf(laptop, id, "now");
    expect(revoke).toMatchObject({ epoch: lease.epoch, reason: "owner" });
    laptop.send({ type: "ack", replyTo: revoke.id });
    expect((await laptop.request({ type: "lease.release", sessionId: id, epoch: lease.epoch, continuation: idle("owner"), resumeFrom: RESUME_FROM })).type).toBe("ack");
    await prompt(id, "fake:echo hello from the cloud");
    return cloudTurn(id, busy);
  }

  it("to the machine: the session stays there; Switch brings it back to the wrapper as tui", async () => {
    const id = sid(9);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch } = await moved(laptop, id);
    await staysOnMachine(machine, id);
    await switchToLaptop(machine, id, epoch);
    const back = await grantOf(laptop, id);
    expect(back).toMatchObject({ reason: "bring_back", lease: { epoch: epoch + 1, kind: "tui" } });
  });

  it("and back with `run-on`, now: the turn running on the machine is cut and continues in the wrapper (tui)", async () => {
    const id = sid(10);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch, turnId } = await moved(laptop, id, true);
    await ok(runOn(web, id, dep.laptop.device.deviceId, "now"), 202);
    const revoke = await revokeOf(machine, id, "now");
    expect(revoke).toMatchObject({ epoch, reason: "bring_back" });
    machine.send({ type: "ack", replyTo: revoke.id });
    const cut = { needed: true, reason: "bring_back", turnState: "mid_turn", turnId, cutAt: clock.t, fromDeviceId: dep.machine.device.deviceId };
    expect((await machine.request({ type: "lease.release", sessionId: id, epoch, continuation: cut, resumeFrom: RESUME_FROM })).type).toBe("ack");
    const back = await grantOf(laptop, id);
    expect(back).toMatchObject({ reason: "bring_back", lease: { epoch: epoch + 1, kind: "tui" }, continuation: { needed: true, reason: "bring_back" } });
  });

  it("the machine released the idle session: no grant; Switch brings it back to the wrapper as tui (202, no lease)", async () => {
    const id = sid(12);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch } = await moved(laptop, id);
    await idleRelease(machine, id, epoch);
    await noGrant(laptop, id);
    expect((await session(id)).canSwitchToLaptop).toBe(true);
    const switched = await switchRoute(id);
    expect(switched.session.sessionId).toBe(id);
    const back = await grantOf(laptop, id);
    expect(back).toMatchObject({ reason: "bring_back", lease: { epoch: epoch + 1, kind: "tui" } });
    expect(machine.messages.filter((m) => m.type === "lease.revoke" && m.sessionId === id)).toEqual([]);
  });

  it("the machine released the idle session: `run-on` for the laptop brings it back to the wrapper as tui", async () => {
    const id = sid(13);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch } = await moved(laptop, id);
    await idleRelease(machine, id, epoch);
    await noGrant(laptop, id);
    await ok(runOn(web, id, dep.laptop.device.deviceId), 202);
    const back = await grantOf(laptop, id);
    expect(back).toMatchObject({ reason: "bring_back", lease: { epoch: epoch + 1, kind: "tui" } });
  });
});

describe("the machine released the session before the laptop came back (modes.md §4.1, §5.7, handoff.md §5)", () => {
  it("the wake leaves the released session on the machine; Switch brings it back to the wrapper as tui", async () => {
    const id = sid(14);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch } = await toCloud(laptop, id, WRAPPED);
    await idleRelease(machine, id, epoch);
    await noGrant(laptop, id); // still asleep
    await wake(laptop);
    await noGrant(laptop, id);
    const stays = await session(id);
    expect([stays.state, stays.where, stays.lease, stays.canSwitchToLaptop]).toEqual(["idle", "cloud", null, true]);
    await switchRoute(id);
    const back = await grantOf(laptop, id);
    expect(back).toMatchObject({ reason: "bring_back", lease: { holderDeviceId: dep.laptop.device.deviceId, epoch: epoch + 1, kind: "tui" } });
    expect(back.continuation).toBeNull();
    laptop.send({ type: "ack", replyTo: back.id });
    expect((await laptop.request({ type: "session.state", sessionId: id, epoch: epoch + 1, state: "idle" })).type).toBe("ack");
    const s = await session(id);
    expect([s.state, s.where, s.lease?.kind, s.attached?.wrapped, s.canSwitchToLaptop]).toEqual(["idle", "laptop", "tui", true, undefined]);
  });

  it("no terminal: a phone prompt runs on the machine", async () => {
    const id = sid(15);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch } = await toCloud(laptop, id, null);
    await idleRelease(machine, id, epoch);
    await wake(laptop);
    await noGrant(laptop, id);
    const s = await session(id);
    expect([s.state, s.where, s.lease, s.canSwitchToLaptop]).toEqual(["idle", "cloud", null, true]);
    await prompt(id, "fake:echo still in the cloud");
    const again = await grantOf(machine, id);
    expect(again).toMatchObject({ reason: "prompt", lease: { holderDeviceId: dep.machine.device.deviceId, epoch: epoch + 1, kind: "acp" } });
    await noGrant(laptop, id);
  });

  it("a restarted laptop daemon: after the switch, tui only once its wrapper registered the session there again", async () => {
    const id = sid(16);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch } = await toCloud(laptop, id, WRAPPED);
    await idleRelease(machine, id, epoch);
    // Another daemon process (a new hello.instanceId) does not have the old process's wrappers.
    const restarted = await connected(dep.laptop.token, "laptop");
    await noGrant(restarted, id);
    await register(restarted, id, WRAPPED); // the wrapper registered with the new daemon
    await noGrant(restarted, id); // the session stays on the machine until the owner switches it
    await switchRoute(id);
    const back = await grantOf(restarted, id);
    expect(back).toMatchObject({ reason: "bring_back", lease: { epoch: epoch + 1, kind: "tui" } });
  });

  it("a restarted laptop daemon whose terminal is gone gets nothing", async () => {
    const id = sid(17);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch } = await toCloud(laptop, id, WRAPPED);
    await idleRelease(machine, id, epoch);
    const restarted = await connected(dep.laptop.token, "laptop");
    await register(restarted, id, null);
    await noGrant(restarted, id);
    expect((await session(id)).where).toBe("cloud");
  });
});

describe("the terminal closes after the session came back (modes.md §5.7, §7)", () => {
  it("the laptop gives the tui lease back, and a phone prompt runs in its daemon", async () => {
    const id = sid(11);
    const laptop = await connected(dep.laptop.token, "laptop");
    const { machine, epoch } = await toCloud(laptop, id, WRAPPED);
    await wake(laptop);
    await switchToLaptop(machine, id, epoch);
    const back = await grantOf(laptop, id);
    expect(back.lease.kind).toBe("tui");
    laptop.send({ type: "ack", replyTo: back.id });
    expect((await laptop.request({ type: "session.state", sessionId: id, epoch: epoch + 1, state: "idle" })).type).toBe("ack");
    await register(laptop, id, RESTARTED);
    // The user closes the terminal: the session is registered without it, and the idle terminal lease is released.
    await register(laptop, id, null);
    expect((await laptop.request({ type: "lease.release", sessionId: id, epoch: epoch + 1, continuation: idle("none"), resumeFrom: RESUME_FROM })).type).toBe("ack");
    const waiting = await prompt(id, "fake:echo after the terminal closed");
    const next = await laptop.wait((m) => m.type === "lease.granted" && m.lease.sessionId === id && m.lease.epoch === epoch + 2, `second grant for ${id}`);
    expect(next).toMatchObject({ reason: "prompt", lease: { kind: "acp" } });
    laptop.send({ type: "ack", replyTo: next.id });
    expect((await laptop.request({ type: "session.state", sessionId: id, epoch: epoch + 2, state: "idle" })).type).toBe("ack");
    expect(await startTurn(laptop, id, epoch + 2, `lap${id.slice(-3)}`)).toBe(waiting);
  });
});
