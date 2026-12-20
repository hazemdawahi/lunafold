// D-185 with the review's R1 (notes/computers-design.md §10.2): a laptop that announced its sleep keeps its leases only
// until the announced time, its agent's longest stop and a grace; a renew does not lift that deadline until
// presence.awake. Under a fake clock; one deployment for the file, tests run in order.
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { setClock } from "../src/lib/clock.ts";
import { bootstrap, call, device, ok, webLogin, type Deployment, type Json, type Peer, type Web } from "./helpers/client.ts";

const clock = { t: Date.now() + 3_600_000 };
let dep: Deployment;
let web: Web;
const peers: Peer[] = [];
const sid = (n: number) => `d1850000-0000-4000-8000-${String(n).padStart(12, "0")}`;
// The agent's longest stop: the cancel, the exit, then SIGKILL 2 s after SIGTERM (handoff.md §2.1 R2, R3).
const AGENT_STOP = DEFAULTS.acpCancelWaitMs + DEFAULTS.agentExitWaitMs + 2000;

const leaseOf = async (id: string): Promise<Json> => ((await ok(call("GET", `/v1/sessions/${id}`, { cookie: web.cookie }))) as Json).lease;

async function leased(p: Peer, id: string): Promise<number> {
  const session = { sessionId: id, agent: "claude", spaceId: dep.space.spaceId, cwd: "", title: null, kind: "acp", stateSync: "full", stateBytes: null, updatedAt: clock.t, createdAt: clock.t, attached: null };
  expect((await p.request({ type: "session.register", session })).type).toBe("ack");
  const reply = await p.request({ type: "lease.request", sessionId: id, kind: "acp", reason: "local_resume" });
  expect(reply.type).toBe("ack");
  return reply.result.lease.epoch as number;
}

async function renew(p: Peer, id: string, epoch: number): Promise<Json> {
  const reply = await p.request({ type: "lease.renew", leases: [{ sessionId: id, epoch }] });
  expect(reply.type).toBe("ack");
  return reply.result.leases[0];
}

beforeAll(async () => {
  setClock(() => clock.t);
  dep = await bootstrap("none");
  web = await webLogin(dep.admin.token);
  await ok(call("PUT", "/v1/mode", { cookie: web.cookie }, { mode: "auto" }));
});

afterAll(() => {
  for (const p of peers) p.close();
  setClock(null);
});

describe("a laptop's leases end when the sleep it announced has passed (D-185, modes.md §5.5)", () => {
  it("lowers them at presence.sleeping, keeps them there across renews until presence.awake, then renews in full", async () => {
    const { peer: laptop } = await device(dep.laptop.token, "laptop");
    peers.push(laptop);
    const id = sid(1);
    const epoch = await leased(laptop, id);
    const at = clock.t;
    expect((await laptop.request({ type: "presence.sleeping", reason: "system_sleep", flushBudgetMs: 4500 })).type).toBe("ack");
    // Linux: logind's 4.5 s is shorter than the agent's stop, so the stop counts: 15 s.
    const deadline = at + Math.max(4500, AGENT_STOP) + DEFAULTS.sleepReleaseGraceMs;
    expect(deadline - at).toBe(15_000);
    expect((await leaseOf(id)).expiresAt).toBe(deadline);
    clock.t += 5000;
    const late = await renew(laptop, id, epoch);
    expect(late.ok).toBe(true);
    expect(late.expiresAt).toBe(deadline);
    expect((await laptop.request({ type: "presence.awake" })).type).toBe("ack");
    clock.t += 1000;
    const awake = await renew(laptop, id, epoch);
    expect(awake.ok).toBe(true);
    expect(awake.expiresAt).toBe(clock.t + DEFAULTS.leaseTtlMs);
  });

  it("gives a Mac its whole announced budget: 20 s plus the grace", async () => {
    const { peer: laptop } = await device(dep.laptop.token, "laptop");
    peers.push(laptop);
    const id = sid(2);
    await leased(laptop, id);
    const at = clock.t;
    expect((await laptop.request({ type: "presence.sleeping", reason: "system_sleep", flushBudgetMs: DEFAULTS.sleepFlushBudgetMs })).type).toBe("ack");
    expect((await leaseOf(id)).expiresAt).toBe(at + DEFAULTS.sleepFlushBudgetMs + DEFAULTS.sleepReleaseGraceMs);
  });
});
