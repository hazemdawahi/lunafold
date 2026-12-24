// Two computers in one workspace (modes.md §1 to §4, auth.md §4.7): the second one joins as a real one does. A session
// has one place, so a new computer takes none by itself; the owner moves one there and back; the first computer is removed
// while its session waits; and a session that names no device starts on the computer that made the workspace. Real
// sockets under a fake clock; every test has a deployment of its own.
import { reset, runDurableObjectAlarm } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, afterEach, beforeEach, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { setClock } from "../src/lib/clock.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { bootstrap, call, device, fails, key, ok, registers, runOn, stepUp, webLogin, type Deployment, type Json, type Peer, type Web } from "./helpers/client.ts";
import { joinComputer } from "./helpers/join.ts";

const clock = { t: 0 };
let dep: Deployment;
let web: Web;
let n = 0;
/** The computer that made the workspace, and the one that joined: their ids and connections. */
let [first, second] = ["", ""];
let [mac, pc]: [Peer, Peer] = [null!, null!];
let token = "";

beforeEach(async () => {
  await reset();
  clock.t = Date.now() + 365 * 86_400_000;
  setClock(() => clock.t);
  dep = await bootstrap("none");
  web = await webLogin(dep.admin.token);
  first = dep.laptop.device.deviceId;
  mac = (await device(dep.laptop.token, "laptop")).peer;
  const joined = await joinComputer(web, "PC");
  second = joined.device.deviceId;
  token = joined.token;
});
afterEach(() => {
  mac.close();
  pc?.close();
});
afterAll(() => setClock(null));

const connectPc = async (): Promise<Json> => {
  const { peer, welcome } = await device(token, "laptop");
  pc = peer;
  return welcome;
};
const sid = () => `2c000000-0000-4000-8000-${String(++n).padStart(12, "0")}`;
const session = (id: string): Promise<Json> => ok(call("GET", `/v1/sessions/${id}`, { cookie: web.cookie }));
const acked = async (p: Peer, msg: Json): Promise<Json> => {
  const answer = await p.request(msg);
  expect(answer).toMatchObject({ type: "ack" });
  return answer.result;
};
/** Everything that the hub sent this computer before is here once it answers. */
const heard = async (p: Peer): Promise<Json[]> => (await acked(p, { type: "lease.renew", leases: [] }), p.messages);
const about = (messages: Json[], id: string): string[] => messages.filter((m) => JSON.stringify(m).includes(id)).map((m) => m.type);
const register = async (p: Peer, id: string, more: Json = {}): Promise<Json> => {
  const answer = await registers(p, { sessionId: id, agent: "claude", spaceId: dep.space.spaceId, cwd: "shop", title: null, kind: "acp", stateSync: "full", stateBytes: null, updatedAt: clock.t, createdAt: clock.t, attached: null, ...more });
  expect(answer).toMatchObject({ type: "ack" });
  return answer.result;
};
/** The computer starts a session in its own terminal; returns the epoch. */
async function starts(p: Peer, id: string, more: Json = {}): Promise<number> {
  await register(p, id, more);
  const { lease } = await acked(p, { type: "lease.request", sessionId: id, kind: "acp", reason: "local_new" });
  await says(p, id, lease.epoch, "idle");
  return lease.epoch;
}
const says = (p: Peer, id: string, epoch: number, state: string) => acked(p, { type: "session.state", sessionId: id, epoch, state, turnId: null, snapshot: null });
const event = async (p: Peer, id: string, epoch: number, eventKey: string, type: string, data: Json) =>
  acked(p, { type: "session.events", sessionId: id, epoch, events: [{ eventKey, type, ts: clock.t, contentHash: await sha256Hex(JSON.stringify(data)), data }] });
const release = (p: Peer, id: string, epoch: number) =>
  acked(p, {
    type: "lease.release", sessionId: id, epoch,
    continuation: { needed: false, reason: "none", turnState: "idle", turnId: null, cutAt: null, fromDeviceId: null }, resumeFrom: { agentSeq: 0, spaceSeqs: {}, transcript: null },
  });
const prompt = (id: string, text = "go on") => call("POST", `/v1/sessions/${id}/prompt`, { cookie: web.cookie }, { idempotencyKey: key(++n), content: [{ type: "text", text }] });
/** The computer is told to take the session, and takes it. */
async function takes(p: Peer, id: string): Promise<number> {
  const grant = await p.wait((m) => m.type === "lease.granted" && m.lease.sessionId === id, `a grant of ${id}`);
  p.send({ type: "ack", replyTo: grant.id });
  await says(p, id, grant.lease.epoch, "idle");
  return grant.lease.epoch;
}
/** The one that has it hears that it goes, and lets go. */
async function letsGo(p: Peer, id: string, epoch: number): Promise<void> {
  const revoke = await p.wait((m) => m.type === "lease.revoke" && m.sessionId === id, `the revoke of ${id}`);
  p.send({ type: "ack", replyTo: revoke.id });
  await release(p, id, epoch);
}
const later = async (ms: number): Promise<void> => {
  clock.t += ms;
  await runDurableObjectAlarm(env.CONTROL.getByName("control"));
};
/** Its connection ends, and the time in which it could come back. */
async function goesAway(p: Peer): Promise<void> {
  p.close();
  await p.waitClosed();
  await later(DEFAULTS.leaseTtlMs + DEFAULTS.wsCloseGraceMs);
}
/** Time passes in which this computer gives its signs of life. */
async function waits(p: Peer, ms: number): Promise<void> {
  for (let t = 0; t < ms; t += 5000) {
    await later(5000);
    await heard(p);
  }
}
const removeFirst = async (): Promise<void> => {
  await stepUp(web);
  await ok(call("DELETE", `/v1/devices/${first}`, { cookie: web.cookie }), 204);
};

describe("two computers", () => {
  it("the second one takes nothing when it comes, also when a session waits for the first", async () => {
    const id = sid();
    await release(mac, id, await starts(mac, id));
    await goesAway(mac);
    await ok(prompt(id), 202);
    const welcome = await connectPc();
    expect(welcome.leases).toEqual([]);
    for (let i = 0; i < 5; i++) await later(60_000);
    expect(about(await heard(pc), id).filter((t) => t.startsWith("lease"))).toEqual([]);
    expect(await session(id)).toMatchObject({ state: "paused", pausedReason: "laptop_away", lease: null });
    // It goes on where it was.
    mac = (await device(dep.laptop.token, "laptop")).peer;
    await takes(mac, id);
    expect(await session(id)).toMatchObject({ lease: { holderDeviceId: first } });
  });

  it("a session on each: every computer has its own, and nobody else gets the prompt", async () => {
    await connectPc();
    const [a, b] = [sid(), sid()];
    await starts(mac, a);
    await starts(pc, b);
    expect((await session(a)).lease.holderDeviceId).toBe(first);
    expect((await session(b)).lease.holderDeviceId).toBe(second);
    await ok(prompt(a), 202);
    await ok(prompt(b), 202);
    const [onMac, onPc] = [await heard(mac), await heard(pc)];
    expect([about(onMac, a), about(onMac, b), about(onPc, a), about(onPc, b)]).toEqual([["session.prompt"], [], [], ["session.prompt"]]);
    // Neither may write for the other.
    expect((await pc.request({ type: "session.state", sessionId: a, epoch: 1, state: "running", turnId: null, snapshot: null })).type).toBe("error");
  });

  it("one moves to the second and back, and is never on both", async () => {
    await connectPc();
    const id = sid();
    let epoch = await starts(mac, id);
    for (const [from, to, target, holder] of [[mac, pc, second, first], [pc, mac, first, second]] as const) {
      await ok(runOn(web, id, target), 202);
      expect((await session(id)).lease?.holderDeviceId ?? holder).toBe(holder);
      expect(about(await heard(to), id).filter((t) => t === "lease.granted")).toEqual([]);
      await letsGo(from, id, epoch);
      const next = await takes(to, id);
      expect(next).toBeGreaterThan(epoch);
      expect(await session(id)).toMatchObject({ lease: { holderDeviceId: target, epoch: next } });
      expect((await from.request({ type: "session.state", sessionId: id, epoch, state: "running", turnId: null, snapshot: null })).type).toBe("error");
      epoch = next;
    }
  });

  it("a session does not move to a computer that is away, or that lacks its conversation", async () => {
    const id = sid();
    await starts(mac, id);
    expect((await call("POST", `/v1/sessions/${id}/run-on`, { cookie: web.cookie }, { deviceId: second })).status).toBe(409);
    await connectPc();
    const old = sid();
    await register(mac, old, { stateSync: "metadata" });
    await fails(runOn(web, old, second), 409, "state_unavailable");
    expect((await session(id)).lease.holderDeviceId).toBe(first);
  });

  it("the first is removed while its session waits: the second goes on with it", async () => {
    await connectPc();
    const id = sid();
    const epoch = await starts(mac, id);
    await event(mac, id, epoch, "turn:t1:start", "turn.started", { turnId: "t1", promptId: null, source: "terminal", prompt: null });
    await event(mac, id, epoch, "turn:t1:end", "turn.ended", { turnId: "t1", stopReason: "end_turn", error: null });
    await release(mac, id, epoch);
    await goesAway(mac);
    pc.close();
    await connectPc();
    await ok(prompt(id), 202);
    expect(await session(id)).toMatchObject({ state: "paused", pausedReason: "laptop_away" });
    await removeFirst();
    const next = await takes(pc, id);
    expect(next).toBeGreaterThan(epoch);
    expect(await session(id)).toMatchObject({ lease: { holderDeviceId: second } });
    expect(about(await heard(pc), id)).toContain("session.prompt");
  });

  it("the first is removed while it runs a session: its lease ends, and the second gets it with a new epoch", async () => {
    await connectPc();
    const id = sid();
    const epoch = await starts(mac, id);
    await removeFirst();
    expect((await mac.waitClosed()).code).toBe(4401);
    await ok(prompt(id), 202);
    // The removed computer may still run it: nobody gets it before that lease would have ended (modes.md §2).
    expect(about(await heard(pc), id).filter((t) => t === "lease.granted")).toEqual([]);
    await waits(pc, DEFAULTS.leaseTtlMs);
    expect(await takes(pc, id)).toBeGreaterThan(epoch);
  });

  it("a new session without a device starts on the computer that made the workspace, and on the one that is left later", async () => {
    await connectPc();
    const ask = async (more: Json = {}): Promise<void> => {
      await stepUp(web);
      await ok(call("POST", "/v1/sessions", { cookie: web.cookie }, { idempotencyKey: key(++n), agent: "claude", spaceId: dep.space.spaceId, cwd: "", ...more }), 202);
    };
    const created = async (p: Peer): Promise<number> => (await heard(p)).filter((m) => m.type === "session.create").length;
    await ask();
    expect([await created(mac), await created(pc)]).toEqual([1, 0]);
    await ask({ deviceId: second });
    expect([await created(mac), await created(pc)]).toEqual([1, 1]);
    await removeFirst();
    pc.messages.length = 0;
    await ask();
    expect(await heard(pc)).toEqual(expect.arrayContaining([expect.objectContaining({ type: "session.create" })]));
  });

  it("the second is removed while a session is there: it goes back to the first", async () => {
    await connectPc();
    const id = sid();
    await release(pc, id, await starts(pc, id));
    await stepUp(web);
    await ok(call("DELETE", `/v1/devices/${second}`, { cookie: web.cookie }), 204);
    await ok(prompt(id), 202);
    await takes(mac, id);
    expect((await session(id)).lease.holderDeviceId).toBe(first);
  });
});
