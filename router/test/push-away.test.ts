// One ring for one question and none after its answer, also when the computer that asks loses its connection, or the hub
// itself is replaced and has lost them all, and beside a second computer (push.md §1, §2): through the real sockets,
// routes and alarm under a fake clock.
import { afterAll, afterEach, beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { call, device, key, ok, sleep, type Json } from "./helpers/client.ts";
import { inApp, MIN, PushBed, type Got, type Held } from "./helpers/push.ts";

const DELAY = DEFAULTS.notifyDelayMs;
const LEASE = DEFAULTS.leaseTtlMs;
const TERMINAL = { attached: { kind: "tui", wrapped: true, pid: 7 } };
const SIGNED_OUT = { agents: [{ agent: "claude", kind: "none", ok: false }] };
const bed = new PushBed();
const says = (got: Got[]) => got.map((g) => g.says);
const web = () => ({ cookie: bed.web.cookie });
const last = async () => (await bed.status()).last;

/** One daemon: it keeps its instance, and with it its leases, over every connection. */
let instanceId = "";
let daemons = 0;
const newDaemon = async (extra: Json = {}) => {
  instanceId = `AWAY${++daemons}`.padEnd(26, "0");
  await bed.connect("laptop", { instanceId, ...extra });
};

/** The computer's connection goes, and nobody announced it. */
async function drops(): Promise<void> {
  bed.laptop.close();
  await sleep(50); // the hub has seen it
}

/** The same daemon says hello again and renews its leases. */
async function comesBack(held: Held[], extra: Json = {}): Promise<void> {
  await bed.connect("laptop", { instanceId, ...extra });
  for (const s of held) (s as Json).peer = bed.laptop;
  await bed.laptop.request({ type: "lease.renew", leases: held.map((s) => ({ sessionId: s.id, epoch: s.epoch })) });
}

/** The first alarm of a hub that was killed and is back 8 s later: no device is connected any more, and no socket said that it closed. */
async function killed(meanwhile?: () => Promise<void>): Promise<Got[]> {
  bed.clock.t += 8000;
  await bed.restart();
  await inApp((app) => ((app.hub as Json).deviceSockets = () => []));
  const got = await bed.alarm();
  await meanwhile?.();
  await inApp((app) => delete (app.hub as Json).deviceSockets);
  return got;
}

/** `ms` in steps in which the hub looks after its devices; what rang. */
async function over(ms: number): Promise<Got[]> {
  const got: Got[] = [];
  for (let left = ms; left > 0; left -= 5000) got.push(...(await bed.later(Math.min(5000, left))));
  return got;
}

/** Both ways to lose the computer for a while; what rings meanwhile. */
const WAYS: [string, (meanwhile?: () => Promise<void>) => Promise<Got[]>][] = [
  [
    "its computer loses the network for 28 s",
    async (meanwhile) => {
      await drops();
      const got = await over(28_000);
      await meanwhile?.();
      return got;
    },
  ],
  ["the hub is killed", killed],
];

beforeAll(() => bed.open());
afterEach(() => bed.clean());
afterAll(() => bed.close());

describe("two computers", () => {
  it("a terminal's question names its own computer, and the owner at the other one holds nothing back", async () => {
    const added = await ok(call("POST", "/v1/devices", { token: bed.dep.admin.token }, { kind: "laptop", name: "Studio PC" }), 201);
    const { peer } = await device(added.token, "laptop");
    /** `ms` later the second computer renews its lease too, as it does all the time. */
    const later = async (ms: number) => {
      bed.clock.t += ms;
      await peer.request({ type: "lease.renew", leases: [{ sessionId: s.id, epoch: s.epoch }] });
      return bed.alarm();
    };
    const s = await bed.session({ peer, ...TERMINAL });
    await s.start();
    await s.state("awaiting_permission", { terminalAsk: "question" });
    await bed.owner(true);
    expect(await later(DELAY)).toMatchObject([{ title: "shop on Studio PC", says: "Claude asks you a question." }]);
    await s.state("running");
    // The first one falls asleep with nothing to do, and says nothing of the reply on the second.
    await bed.laptop.request({ type: "presence.sleeping", reason: "system_sleep", flushBudgetMs: 25_000 });
    expect([...(await later(30_000)), ...(await later(30_000)), ...(await later(30_000))]).toEqual([]);
    expect(await bed.rings()).toEqual({});
    await peer.request({ type: "presence.sleeping", reason: "system_sleep", flushBudgetMs: 25_000 });
    bed.clock.t += DEFAULTS.notifySleepAfterMs;
    expect((await bed.alarm()).map((g) => g.title)).toEqual(["shop on Studio PC"]);
    peer.close();
    await ok(call("DELETE", `/v1/devices/${added.device.deviceId}`, { token: bed.dep.admin.token }), 204);
  });
});

describe("what rang does not ring again when the connection comes back", () => {
  for (const [way, away] of WAYS) {
    // Where new sessions start says nothing about this one (modes.md §1): it waits for its computer.
    for (const mode of ["laptop", "cloud"] as const) {
      it(`mode ${mode}: a plan that waits in a terminal, ${way}`, async () => {
        await bed.mode(mode);
        await newDaemon();
        const s = await bed.session(TERMINAL);
        await s.start();
        await s.state("awaiting_permission", { terminalAsk: "plan" });
        expect(says(await bed.later(DELAY))).toEqual(["Claude asks about its plan."]);
        expect(await away(async () => expect((await s.view()).state).toBe("paused"))).toEqual([]);
        await comesBack([s]);
        expect((await s.view()).state).toBe("awaiting_permission");
        expect(await over(MIN)).toEqual([]);
        // It is the same ring: the app still shows it, until the terminal has its answer.
        expect((await last()).path).toBe(`/#/s/${s.id}`);
        await s.state("running");
        expect((await last()).path).toBeNull();
        // The next plan is a new question.
        await s.state("awaiting_permission", { terminalAsk: "plan" });
        expect(says(await bed.later(DELAY))).toEqual(["Claude asks about its plan."]);
      });

      it(`mode ${mode}: a permission that the phone can answer, ${way}`, async () => {
        await bed.mode(mode);
        await newDaemon();
        const s = await bed.session();
        await s.start();
        await s.ask();
        expect((await bed.later(DELAY)).length).toBe(1);
        expect(await away()).toEqual([]);
        await comesBack([s]);
        expect(await over(MIN)).toEqual([]);
      });
    }

    it(`a sign-in that is missing, ${way}`, async () => {
      const s = await bed.session();
      await s.release();
      await newDaemon(SIGNED_OUT);
      await ok(call("POST", `/v1/sessions/${s.id}/prompt`, web(), { idempotencyKey: key(71_000 + daemons), content: [{ type: "text", text: "go on" }] }), 202);
      expect((await s.view()).pausedReason).toBe("agent_auth_missing");
      expect(says(await bed.later(DELAY))).toEqual(["Claude needs you to sign in."]);
      expect(await away(async () => expect((await s.view()).pausedReason).toBe("laptop_away"))).toEqual([]);
      await comesBack([], SIGNED_OUT);
      expect((await s.view()).pausedReason).toBe("agent_auth_missing");
      expect(await over(MIN)).toEqual([]);
      expect((await last()).path).toBe(`/#/s/${s.id}`);
      // Signed in, the prompt runs: whatever is missing after that is news again.
      await comesBack([]);
      expect((await last()).path).toBeNull();
    });
  }
});

describe("a question whose computer has no connection", () => {
  const asks: [string, (s: Held) => Promise<unknown>, (s: Held, id: unknown) => Promise<void>][] = [
    ["a plan in a terminal", (s) => s.state("awaiting_permission", { terminalAsk: "plan" }), (s) => s.state("running")],
    [
      "a permission",
      (s) => s.ask(),
      async (s, id) => {
        await s.event(`perm:${String(id)}:resolved`, "permission.resolved", { requestId: id, outcome: { outcome: "cancelled" }, by: "runner" });
        await s.state("running");
      },
    ],
  ];
  for (const [what, ask, answered] of asks) {
    for (const [way, away] of WAYS) {
      it(`${what}: silent when it was answered there meanwhile, ${way}`, async () => {
        await newDaemon();
        const s = await bed.session(TERMINAL);
        await s.start();
        const id = await ask(s);
        bed.clock.t += 1000;
        expect(await away()).toEqual([]);
        await comesBack([s]);
        await answered(s, id);
        expect(await over(2 * MIN)).toEqual([]);
        expect(await bed.rings()).toEqual({});
      });

      it(`${what}: rings notifyDelayMs after the computer is back when it still waits, ${way}`, async () => {
        await newDaemon();
        const s = await bed.session(TERMINAL);
        await s.start();
        await ask(s);
        bed.clock.t += 1000;
        expect(await away()).toEqual([]);
        await comesBack([s]);
        expect(await bed.later(DELAY - 1)).toEqual([]);
        expect((await bed.later(1)).length).toBe(1);
        expect(await over(2 * MIN)).toEqual([]);
      });
    }
  }

  it("a connection that came back just before the ring was due may still bring the answer", async () => {
    await newDaemon();
    const s = await bed.session(TERMINAL);
    await s.start();
    await s.state("awaiting_permission", { terminalAsk: "question" });
    bed.clock.t += DELAY - 100;
    await drops();
    await comesBack([s]);
    expect(await bed.later(100)).toEqual([]);
    await s.state("running");
    expect(await over(MIN)).toEqual([]);
  });

  it("is held again when the connection is lost a second time, minutes later, while its owner still sits there", async () => {
    await newDaemon();
    const s = await bed.session(TERMINAL);
    await s.start();
    await s.state("awaiting_permission", { terminalAsk: "question" });
    for (let i = 0; i < 3; i++) {
      expect(await killed()).toEqual([]); // the ring is due just then
      await comesBack([s]);
      await bed.owner(true);
      expect(await over(125_000)).toEqual([]);
    }
    await bed.owner(false);
    expect(says(await over(MIN))).toEqual(["Claude asks you a question."]);
  });

  it("goes with its lease when the computer stays away: what rings then is that it cannot be reached", async () => {
    await newDaemon();
    const s = await bed.session(TERMINAL);
    await s.start();
    await s.state("awaiting_permission", { terminalAsk: "question" });
    await drops();
    expect(await over(LEASE)).toEqual([]);
    expect(says(await bed.later(DELAY))).toEqual(["The computer cannot be reached. A reply waits there."]);
    expect(await over(MIN)).toEqual([]);
  });

  it("rings all the same when the connection comes and goes without end, a lease's time later at the latest", async () => {
    await newDaemon();
    const s = await bed.session(TERMINAL);
    await s.start();
    await s.state("awaiting_permission", { terminalAsk: "question" });
    const from = bed.clock.t;
    let rang: number | null = null;
    let rings = 0;
    while (bed.clock.t < from + 3 * MIN) {
      await drops();
      bed.clock.t += 1000;
      await comesBack([s]);
      const got = await bed.later(3000);
      rings += got.length;
      if (got.length > 0) rang ??= bed.clock.t;
    }
    expect(rings).toBe(1);
    expect(rang! - from).toBeLessThanOrEqual(DELAY + LEASE + 8000); // it was looked at every 4 seconds
  });

  it("a sleep that the computer announced takes the place of what waits in its terminal, whether that rang or not", async () => {
    for (const rang of [true, false]) {
      await newDaemon();
      const s = await bed.session(TERMINAL);
      await s.start();
      await s.state("awaiting_permission", { terminalAsk: "plan" });
      expect((await bed.later(rang ? DELAY : 2000)).length).toBe(rang ? 1 : 0);
      await bed.laptop.request({ type: "presence.sleeping", reason: "system_sleep", flushBudgetMs: 25_000 });
      expect(await bed.later(DELAY, [bed.laptop])).toEqual([]);
      await s.release({ needed: true, reason: "sleep", turnState: "awaiting_permission", turnId: s.turnId, cutAt: bed.clock.t, fromDeviceId: bed.dep.laptop.device.deviceId });
      expect(says(await bed.later(DEFAULTS.notifySleepAfterMs, [bed.laptop]))).toEqual(["The computer fell asleep in the middle of a reply."]);
      await bed.clean();
    }
  });
});
