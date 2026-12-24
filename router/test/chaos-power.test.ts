// Chaos power (docs/chaos/chaos-power.md): router behaviour the power scenarios found wrong.
// FakeMachineProvider under a fake clock; one deployment for the file, tests run in order.
import { runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { FakeMachineProvider } from "../../contracts/ts/src/machine-provider.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { setProviderFactory } from "../src/control/provider.ts";
import { setClock } from "../src/lib/clock.ts";
import { bootstrap, call, device, ok, runOn, sleep, webLogin, type Deployment, type Json, type Peer, type Web } from "./helpers/client.ts";

const clock = { t: Date.now() + 3_600_000 };
const fake = new FakeMachineProvider("fly", "paid");
let dep: Deployment;
let web: Web;
const peers: Peer[] = [];
const stub = () => env.CONTROL.getByName("control");
const sid = (n: number) => `c4a05e00-0000-4000-8000-${String(n).padStart(12, "0")}`;
const RESUME_FROM = { agentSeq: 0, spaceSeqs: {}, transcript: null };

const session = (id: string) => ok(call("GET", `/v1/sessions/${id}`, { cookie: web.cookie }));
const setMode = (mode: string) => ok(call("PUT", "/v1/mode", { cookie: web.cookie }, { mode }));
const grantOf = (p: Peer, id: string) => p.wait((m) => m.type === "lease.granted" && m.lease.sessionId === id, `lease.granted for ${id}`);
const revokeOf = (p: Peer, id: string) => p.wait((m) => m.type === "lease.revoke" && m.sessionId === id, `lease.revoke for ${id}`);

async function register(p: Peer, id: string): Promise<void> {
  const session = { sessionId: id, agent: "claude", spaceId: dep.space.spaceId, cwd: "", title: null, kind: "acp", stateSync: "full", stateBytes: null, updatedAt: clock.t, createdAt: clock.t, attached: null };
  expect((await p.request({ type: "session.register", session })).type).toBe("ack");
}

async function connected(token: string, role: "laptop" | "machine"): Promise<Peer> {
  const { peer } = await device(token, role);
  peers.push(peer);
  return peer;
}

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

describe("a session on the machine stays there until the owner switches it (handoff.md §5, §6; modes.md §4.1)", () => {
  it("keeps the machine's idle lease when the home laptop wakes; Switch to laptop revokes it now with bring_back", async () => {
    const id = sid(1);
    const laptop = await connected(dep.laptop.token, "laptop");
    await register(laptop, id);
    // The laptop runs a turn, sleeps and releases it with a cut turn, which waits until the owner continues it on the
    // machine; the machine runs it and goes idle.
    const lease = (await laptop.request({ type: "lease.request", sessionId: id, kind: "acp", reason: "local_resume" })).result.lease;
    await laptop.request({ type: "session.state", sessionId: id, epoch: lease.epoch, state: "running" });
    expect((await laptop.request({ type: "presence.sleeping", reason: "system_sleep" })).type).toBe("ack");
    const continuation = { needed: true, reason: "sleep", turnState: "mid_turn" };
    expect((await laptop.request({ type: "lease.release", sessionId: id, epoch: lease.epoch, continuation, resumeFrom: RESUME_FROM })).type).toBe("ack");
    const machine = await connected(dep.machine.token, "machine");
    await sleep(50);
    expect(machine.messages.filter((m) => m.type === "lease.granted")).toEqual([]);
    const waits: Json = await session(id);
    expect([waits.state, waits.pausedReason, waits.where, waits.continueOn]).toEqual(["paused", "laptop_away", "laptop", dep.machine.device.deviceId]);
    await ok(runOn(web, id, waits.continueOn), 202);
    const granted = await grantOf(machine, id);
    machine.send({ type: "ack", replyTo: granted.id });
    const epoch = granted.lease.epoch as number;
    await machine.request({ type: "session.state", sessionId: id, epoch, state: "running" });
    await machine.request({ type: "session.state", sessionId: id, epoch, state: "idle" });
    const held: Json = await session(id);
    expect([held.state, held.where, held.lease?.holderDeviceId]).toEqual(["idle", "cloud", dep.machine.device.deviceId]);

    // The laptop wakes: the idle session stays on the machine, which may still be working on the task (D-129).
    expect((await laptop.request({ type: "presence.awake" })).type).toBe("ack");
    await sleep(50);
    expect(machine.messages.filter((m) => m.type === "lease.revoke" && m.sessionId === id)).toEqual([]);
    const stays: Json = await session(id);
    expect([stays.state, stays.where, stays.lease?.holderDeviceId, stays.canSwitchToLaptop]).toEqual(["idle", "cloud", dep.machine.device.deviceId, true]);
    // The owner switches it: the idle session goes back at once (nothing runs on the machine).
    await ok(call("POST", `/v1/sessions/${id}/bring-back`, { cookie: web.cookie }, {}), 202);
    const revoke = await revokeOf(machine, id);
    expect(revoke).toMatchObject({ epoch, when: "now", reason: "bring_back" });
    machine.send({ type: "ack", replyTo: revoke.id });
    const back = { needed: false, reason: "bring_back", turnState: "idle" };
    expect((await machine.request({ type: "lease.release", sessionId: id, epoch, continuation: back, resumeFrom: RESUME_FROM })).type).toBe("ack");
    const regrant = await grantOf(laptop, id);
    expect(regrant).toMatchObject({ reason: "bring_back", lease: { holderDeviceId: dep.laptop.device.deviceId, epoch: epoch + 1 } });
    laptop.send({ type: "ack", replyTo: regrant.id });
    await laptop.request({ type: "session.state", sessionId: id, epoch: epoch + 1, state: "idle" });
    const after: Json = await session(id);
    expect([after.state, after.where, after.lastHolderDeviceId]).toEqual(["idle", "laptop", dep.laptop.device.deviceId]);
  });

  it("the machine gets a laptop's session only after the owner's pick, and keeps it idle through every stored mode; Switch to laptop revokes it", async () => {
    const id = sid(2);
    const laptop = await connected(dep.laptop.token, "laptop");
    await register(laptop, id);
    const machine = await connected(dep.machine.token, "machine");
    const ask = { type: "lease.request", sessionId: id, kind: "acp", reason: "local_resume" };
    expect(await machine.request(ask)).toMatchObject({ type: "error", code: "lease_held", details: { holderDeviceId: dep.laptop.device.deviceId, holderKind: "laptop" } });
    await ok(runOn(web, id, dep.machine.device.deviceId), 202);
    const lease = (await machine.request(ask)).result.lease;
    await machine.request({ type: "session.state", sessionId: id, epoch: lease.epoch, state: "idle" });
    expect((await laptop.request({ type: "presence.awake" })).type).toBe("ack");
    await sleep(50);
    expect(machine.messages.filter((m) => m.type === "lease.revoke" && m.sessionId === id)).toEqual([]);
    await runInDurableObject(stub(), async (instance: Control) => {
      const s = (instance as unknown as { app: App }).app.sessions.get(id);
      expect(s?.lease?.holderDeviceId).toBe(dep.machine.device.deviceId);
    });
    for (const mode of ["cloud", "laptop", "auto"]) await setMode(mode); // moves nothing (D-451)
    await sleep(50);
    expect(machine.messages.filter((m) => m.type === "lease.revoke" && m.sessionId === id)).toEqual([]);
    expect((await session(id)).canSwitchToLaptop).toBe(true);
    await ok(call("POST", `/v1/sessions/${id}/bring-back`, { cookie: web.cookie }, {}), 202);
    const revoke = await revokeOf(machine, id);
    expect(revoke).toMatchObject({ epoch: lease.epoch, when: "now", reason: "bring_back" });
  });
});
