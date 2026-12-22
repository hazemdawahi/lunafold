// How pushes are sent (push.md §6): retries on the one alarm, dead and refused addresses, a push service that is down,
// a crash in the middle, at most pushSendsPerRun requests in one run, beside the check of a start key, and no timer for
// a ring.
import { afterAll, afterEach, beforeAll, describe, expect, it } from "vitest";
import awsKey from "../../contracts/examples/power/StartKeyRequest.aws.json";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { setCloudFetch } from "../src/control/startkey/cloud.ts";
import { HOUR_MS } from "../src/lib/clock.ts";
import type { Json } from "./helpers/client.ts";
import { FakeCloud } from "./helpers/cloud.ts";
import { inApp, MIN, PushBed, type Browser, type Got } from "./helpers/push.ts";

const DELAY = DEFAULTS.notifyDelayMs;
const RETRIES = DEFAULTS.pushRetryDelaysMs;
const status = (code: number, headers: Record<string, string> = {}) => () => new Response(null, { status: code, headers });
const bed = new PushBed();
const works = bed.push.answer;
const to = (got: Got[]) => got.map((g) => g.endpoint);
const addresses = async (): Promise<Json[]> => (await bed.status()).addresses;

/** A question that nobody answers comes and rings. */
async function rings(): Promise<Got[]> {
  const s = await bed.session();
  await s.ask();
  return bed.later(DELAY);
}

beforeAll(() => bed.open());
afterEach(async () => {
  bed.push.answer = works;
  await bed.clean();
  await inApp((app) => app.run(() => void app.notify.sender.drop((a) => a.pushId !== bed.phoneId)));
  await bed.turnOn(bed.phone);
});
afterAll(() => bed.close());

describe("a push service that does not take it now", () => {
  it("gets it again after each delay, then it is given up", async () => {
    for (const answer of [status(503), () => Promise.reject(new TypeError("no network"))]) {
      bed.push.answer = answer;
      const [first] = await rings();
      expect(first!.headers["ttl"]).toBe(String(DEFAULTS.awaitingInputMaxS - DELAY / 1000));
      let waited = DELAY;
      for (const delay of RETRIES) {
        expect(await bed.later(delay - 1)).toEqual([]);
        waited += delay;
        const [again, ...more] = await bed.later(1);
        expect(more).toEqual([]);
        expect(again!.text).toBe(first!.text);
        expect(again!.headers["ttl"]).toBe(String(DEFAULTS.awaitingInputMaxS - waited / 1000));
      }
      expect(await bed.later(20 * MIN)).toEqual([]);
      expect((await addresses()).map((a) => a.refused)).toEqual([undefined]);
      await bed.clean();
    }
  });

  it("gets it once more when it works again, and then no more", async () => {
    bed.push.answer = status(503);
    expect((await rings()).length).toBe(1);
    bed.push.answer = works;
    expect((await bed.later(RETRIES[0])).length).toBe(1);
    expect(await bed.later(RETRIES[1])).toEqual([]);
    expect(await bed.later(RETRIES[2])).toEqual([]);
  });

  // 406 is how Microsoft says "too many": its browser must not go silent for it.
  it.each([429, 406])("is left alone as long as Retry-After asks, with a %i", async (tooMany) => {
    bed.push.answer = status(tooMany, { "Retry-After": "120" });
    expect((await rings()).length).toBe(1);
    expect(await bed.later(RETRIES[0])).toEqual([]);
    expect(await bed.later(120_000 - RETRIES[0] - 1)).toEqual([]);
    bed.push.answer = works;
    expect((await bed.later(1)).length).toBe(1);
    expect((await addresses()).map((a) => a.refused)).toEqual([undefined]);
  });

  it("gets nothing more once the question is answered, or too old", async () => {
    bed.push.answer = status(503);
    const s = await bed.session();
    await s.ask();
    expect((await bed.later(DELAY)).length).toBe(1);
    await s.state("running");
    await s.event("perm:x", "permission.resolved", { requestId: Object.keys(await bed.rings())[0], outcome: { outcome: "cancelled" }, by: "terminal", principal: null });
    expect(await bed.later(RETRIES[0])).toEqual([]);
    // Its time is over before the service wants to hear of it again.
    bed.push.answer = status(503, { "Retry-After": String(DEFAULTS.awaitingInputMaxS) });
    expect((await rings()).length).toBe(1);
    expect(await bed.later(DEFAULTS.awaitingInputMaxS * 1000)).toEqual([]);
    expect(Object.values(await bed.rings()).map((r) => r.due)).toEqual([null]);
  });
});

describe("an address", () => {
  it("that is gone is deleted, and the others still ring", async () => {
    for (const [code, host] of [[410, "fcm.googleapis.com"], [404, "wns2-by3p.notify.windows.com"]] as const) {
      const other = await bed.push.browser(host);
      await bed.turnOn(other);
      bed.push.answer = (endpoint) => new Response(null, { status: endpoint === other.endpoint ? code : 201 });
      expect(to(await rings()).sort()).toEqual([bed.phone.endpoint, other.endpoint].sort());
      expect((await addresses()).map((a) => a.pushId)).toEqual([bed.phoneId]);
      expect(await bed.later(20 * MIN)).toEqual([]);
      expect(to(await rings())).toEqual([bed.phone.endpoint]);
      await bed.clean();
    }
  });

  it("that is refused gets nothing until its browser sends it again", async () => {
    for (const code of [400, 302]) {
      bed.push.answer = status(code);
      expect((await rings()).length).toBe(1);
      expect((await addresses())[0].refused).toBe(true);
      bed.push.answer = works;
      expect(await bed.later(20 * MIN)).toEqual([]);
      expect(await rings()).toEqual([]);
      expect(await bed.turnOn(bed.phone)).toBe(bed.phoneId);
      expect((await addresses())[0].refused).toBeUndefined();
      expect((await rings()).length).toBe(1);
      await bed.clean();
    }
  });

  it("on a host that is allowed no more gets no request", async () => {
    await inApp((app) => app.run(() => app.db.run("UPDATE push_addr SET data = json_set(data, '$.endpoint', 'https://push.example/x')")));
    expect(await rings()).toEqual([]);
    expect(await addresses()).toMatchObject([{ pushId: bed.phoneId, refused: true }]);
    await inApp((app) => app.run(() => void app.notify.sender.drop(() => true)));
    bed.phoneId = await bed.turnOn(bed.phone);
  });

  it("that was removed while a push waited for its next try gets nothing more", async () => {
    bed.push.answer = status(503);
    expect((await rings()).length).toBe(1);
    await inApp((app) => app.run(() => void app.notify.sender.drop(() => true)));
    expect(await bed.later(RETRIES[0])).toEqual([]);
    expect(Object.values(await bed.rings()).map((r) => r.due)).toEqual([null]);
    bed.phoneId = await bed.turnOn(bed.phone);
  });
});

describe("a push service that hangs", () => {
  it("holds up no other browser, no lease and no session, and gets nothing twice meanwhile", async () => {
    const others: Browser[] = [];
    while (others.length < DEFAULTS.workerConcurrentFetches - 1) others.push(await bed.push.browser("fcm.googleapis.com"));
    for (const b of others) await bed.turnOn(b);
    let fail: (() => void) | undefined;
    const hangs = new Promise<Response>((_resolve, reject) => (fail = () => reject(new DOMException("timed out", "TimeoutError"))));
    bed.push.answer = (endpoint) => (endpoint === bed.phone.endpoint ? works(endpoint) : hangs);
    const s = await bed.session();
    await s.ask();
    bed.clock.t += DELAY;
    const before = bed.push.got.length;
    await bed.fire();
    await expect.poll(() => to(bed.push.got.slice(before)).sort()).toEqual([bed.phone, ...others].map((b) => b.endpoint).sort());
    // It still hangs: the computer talks to the hub as ever, and the next alarm sends none of them again.
    const t = await bed.session();
    await t.start();
    expect((await t.view()).state).toBe("running");
    bed.clock.t += RETRIES[0];
    expect((await bed.laptop.request({ type: "lease.renew", leases: [{ sessionId: s.id, epoch: s.epoch }, { sessionId: t.id, epoch: t.epoch }] })).result.leases.map((l: Json) => l.ok)).toEqual([true, true]);
    await bed.fire();
    expect(bed.push.got.length).toBe(before + 1 + others.length);
    fail!();
    await bed.settled();
    // The delay counts from the answer, and only those without one are tried again.
    bed.push.answer = works;
    expect(await bed.later(RETRIES[0] - 1)).toEqual([]);
    expect(to(await bed.later(1)).sort()).toEqual(others.map((b) => b.endpoint).sort());
    expect(await bed.later(20 * MIN)).toEqual([]);
  });
});

describe("the alarm", () => {
  it("wakes a ring by itself: no timer is set, none is left by a push, and the object may forget everything in between", async () => {
    const real = { setTimeout: globalThis.setTimeout, setInterval: globalThis.setInterval, clearTimeout: globalThis.clearTimeout };
    /** The timers that the hub's code set and that still run, with where each was set. */
    const timers = new Map<unknown, string>();
    const watch = (name: "setTimeout" | "setInterval") =>
      ((...args: Parameters<typeof setTimeout>) => {
        const id = real[name](...args);
        const stack = new Error().stack ?? "";
        if (stack.includes("/src/")) timers.set(id, stack);
        return id;
      }) as unknown as typeof setTimeout & typeof setInterval;
    globalThis.setTimeout = watch("setTimeout");
    globalThis.setInterval = watch("setInterval");
    globalThis.clearTimeout = ((id: Parameters<typeof clearTimeout>[0]) => {
      timers.delete(id);
      real.clearTimeout(id);
    }) as typeof clearTimeout;
    try {
      const s = await bed.session();
      await s.release();
      // Nothing holds a lease, so nothing but the ring needs an alarm soon.
      await inApp((app) => app.run(() => app.notify.jobEnded({ jobId: "j", sessionId: s.id, spaceId: bed.dep.space.spaceId, cwd: "", deviceId: bed.dep.laptop.device.deviceId, ranMs: MIN, failed: false }, bed.clock.t)));
      await s.view();
      expect(await inApp((_app, state) => state.storage.getAlarm())).toBe(bed.clock.t + DELAY);
      expect([...timers.values()]).toEqual([]);
      await bed.restart();
      let during = 0;
      bed.push.answer = (endpoint) => {
        during = timers.size;
        return works(endpoint);
      };
      expect((await bed.later(DELAY)).length).toBe(1);
      expect(during).toBe(1); // the request's own time limit
      expect([...timers.values()]).toEqual([]);
    } finally {
      Object.assign(globalThis, real);
    }
  });

  it("sends again what a crash cut short: a push can come twice, and none is lost", async () => {
    const s = await bed.session();
    await s.ask();
    await inApp((app) => (app.notify.send = () => Promise.resolve())); // the object ends once the ring is stored
    expect(await bed.later(DELAY)).toEqual([]);
    await inApp((app) => delete (app.notify as unknown as Json).send);
    await bed.restart();
    expect(await bed.later(RETRIES[0])).toEqual([]);
    expect((await bed.later(MIN)).length).toBe(1);
    expect(await bed.later(20 * MIN)).toEqual([]);
  });

  it("sends at most pushSendsPerRun requests in one run, and the next one the rest", async () => {
    while ((await addresses()).length < DEFAULTS.pushAddressesMax) await bed.turnOn(await bed.push.browser("updates.push.services.mozilla.com"));
    for (let i = 0; i < 3; i++) await (await bed.session()).ask();
    const first = await bed.later(DELAY);
    expect(first.length).toBe(DEFAULTS.pushSendsPerRun);
    const rest = await bed.later(100);
    expect(rest.length).toBe(3 * DEFAULTS.pushAddressesMax - DEFAULTS.pushSendsPerRun);
    // Every browser got each of the three once.
    expect(new Set([...first, ...rest].map((g) => `${g.endpoint} ${g.navigate}`)).size).toBe(3 * DEFAULTS.pushAddressesMax);
    expect(await bed.later(20 * MIN)).toEqual([]);
  });

  it("carries the daily check of a start key too (power.md §8.4), and neither waits for the other", async () => {
    const machineId = bed.dep.machine.device.deviceId;
    const cloud = Object.assign(new FakeCloud(() => bed.clock.t), { machineId, tags: { lunafold: machineId } });
    setCloudFetch(cloud.fetch);
    const checkedAt = () => inApp((app) => app.startKeys.view(machineId).checkedAt);
    const soon = { timeout: 20_000 }; // 40 pushes are encrypted, sent and read, also on a busy machine
    /** The check and two questions to every browser are due in the same moment, and the alarm comes. */
    const bothDue = async (): Promise<number> => {
      await bed.later((await checkedAt())! + DEFAULTS.startKeyCheckMs - DELAY - bed.clock.t);
      cloud.calls = [];
      for (let i = 0; i < 2; i++) await (await bed.session()).ask();
      bed.clock.t += DELAY;
      const before = bed.push.got.length;
      await bed.fire();
      return before;
    };
    try {
      await inApp((app) => app.startKeys.put(machineId, awsKey, bed.clock.t, () => true));
      while ((await addresses()).length < DEFAULTS.pushAddressesMax) await bed.turnOn(await bed.push.browser("updates.push.services.mozilla.com"));
      // AWS does not answer: the pushes go out.
      let answer = () => undefined as void;
      cloud.gate = new Promise<void>((r) => (answer = r));
      const before = await bothDue();
      await expect.poll(() => [bed.push.got.length - before, cloud.calls.length], soon).toEqual([DEFAULTS.pushSendsPerRun, 6]);
      // Both are requests of one run, and Workers Free allows 50 of them (config.md §9, pushSendsPerRun).
      expect(DEFAULTS.pushSendsPerRun + cloud.calls.length).toBeLessThanOrEqual(50);
      expect(await checkedAt()).toBeLessThan(bed.clock.t);
      cloud.gate = null;
      answer();
      await bed.settled();
      expect(await checkedAt()).toBe(bed.clock.t);
      // No push service answers: the check is done.
      await bed.clean();
      let fail = () => undefined as void;
      const hangs = new Promise<Response>((_resolve, reject) => (fail = () => reject(new DOMException("timed out", "TimeoutError"))));
      bed.push.answer = () => hangs;
      await bothDue();
      await expect.poll(checkedAt, soon).toBe(bed.clock.t);
      expect(await inApp((app) => app.startKeys.view(machineId).state)).toBe("ready");
      fail();
      await bed.settled();
    } finally {
      await inApp((app) => app.startKeys.remove(machineId, bed.clock.t));
      setCloudFetch(null);
    }
  });

  it("goes on for the sessions when notifications fail, and does not come back at once", async () => {
    const s = await bed.session();
    await s.start();
    await s.ask();
    let calls = 0;
    await inApp((app) => {
      app.notify.due = () => {
        calls += 1;
        throw new Error("a fault");
      };
    });
    await bed.later(DELAY);
    await bed.alarm();
    expect(calls).toBe(2);
    expect(await inApp((_app, state) => state.storage.getAlarm())).toBeGreaterThanOrEqual(bed.clock.t + DEFAULTS.presenceCheckIntervalMs - 500);
    await bed.later(DEFAULTS.leaseTtlMs, [bed.laptop]);
    expect((await s.view()).lease).toBeNull(); // the lease of the silent computer expired all the same
    await inApp((app) => delete (app.notify as unknown as Json).due);
  });
});

describe("the token", () => {
  it("is signed once for each service and used until its last hour", async () => {
    const google = [await bed.push.browser("fcm.googleapis.com"), await bed.push.browser("fcm.googleapis.com")];
    for (const b of google) await bed.turnOn(b);
    await inApp((app) => app.run(() => app.db.deleteMeta("push_tokens"))); // those of the tests above are hours old
    const tokens = async () => {
      const got = await rings();
      const of = (host: string) => [...new Set(got.filter((g) => g.endpoint.includes(host)).map((g) => g.headers["authorization"]))];
      const seen = [of("apple.com"), of("googleapis.com")];
      expect(seen.map((x) => x.length)).toEqual([1, 1]);
      await bed.clean();
      return seen.flat();
    };
    const first = await tokens();
    expect(first[0]).not.toBe(first[1]);
    await bed.restart();
    bed.clock.t += 10 * HOUR_MS;
    expect(await tokens()).toEqual(first);
    bed.clock.t += HOUR_MS;
    const later = await tokens();
    expect(later[0]).not.toBe(first[0]);
    expect(later[1]).not.toBe(first[1]);
  });
});
