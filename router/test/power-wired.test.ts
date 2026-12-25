// The Stop and the Start of an own server in the whole router (power.md §10 to §14, modes.md §8.1, D-758 to D-761): real
// sockets, real routes and a fake clock; what each step does by itself is in power-orders.test.ts. The steps of one stop
// here: Stop, the reply that runs ends, the server saves, goes off, and its connection goes.
import { runInDurableObject } from "cloudflare:test";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { DEFAULTS, type PowerReport } from "../../contracts/ts/src/index.ts";
import { call, fails, instanceId, ok, storeConversation, type Json } from "./helpers/client.ts";
import { evict, stub, withApp, World, type Live, type Reply } from "./helpers/power.ts";
import { setVars } from "./helpers/release-hub.ts";

const MIN = 60_000;
let w: World;
beforeEach(async () => {
  w = await World.make();
});
afterEach(() => w.end());

const grants = (l: Live) => l.peer.messages.filter((m) => m.type === "lease.granted" || m.type === "session.create" || m.type === "session.prompt");
const alarm = () => runInDurableObject(stub(), (_i, state) => state.storage.getAlarm());

/** The server is off, a laptop is awake, and `sid` is one of its sessions, with nothing in it that runs. */
async function off(): Promise<{ l: Live; sid: string }> {
  const s = await w.server();
  const l = await w.laptop();
  const r = await w.reply(s);
  await w.ends(s, r);
  await ok(w.tap("stop"), 202);
  await w.releases(s, r);
  await w.goesOff(s);
  return { l, sid: r.sid };
}
/** The laptop does the start that it was asked for, and the server is there again. */
async function starts(l: Live, system = "b"): Promise<Live> {
  await w.answers(l, await w.order(l, "start"), "ok", "starting");
  return w.server(system);
}

describe("a stop and its sessions", () => {
  it("waits for the reply that runs, gives the server nothing new, and all goes on after the start", async () => {
    const s = await w.server();
    const l = await w.laptop();
    const r = await w.reply(s);
    expect(await w.status()).toMatchObject({ state: "ready", alwaysOn: false, power: { state: "on", can: { stop: true, start: false } } });

    expect(await ok(w.tap("stop"), 202)).toMatchObject({ state: "stopping", power: { state: "stopping", step: "reply", waitsFor: [r.sid] } });
    await w.prompt(r.sid);
    await w.pass(10 * MIN);
    // Nobody cuts it, however long it takes.
    expect(await w.session(r.sid)).toMatchObject({ state: "running", lease: { epoch: r.epoch } });
    expect(s.peer.messages.filter((m) => m.type === "lease.revoke")).toEqual([]);
    expect(w.orders(s.peer)).toEqual([]);

    await w.ends(s, r);
    const { orderId, ...save } = await w.off(s, "save");
    expect(save).toEqual({ step: "save", leftOK: "any" });
    expect(await w.session(r.sid)).toMatchObject({ state: "paused", pausedReason: "machine_offline" });
    await w.releases(s, r);
    expect(await w.power()).toMatchObject({ step: "saving" });
    await w.offState(s, orderId, "save", "saved");
    expect(await w.off(s, "off")).toMatchObject({ orderId, notAfter: expect.any(Number) });
    await w.offState(s, orderId, "off", "off");
    expect(grants(s)).toEqual([]);
    await w.cut(s);
    expect(await w.status()).toMatchObject({ state: "stopped", alwaysOn: false, power: { state: "off", can: { start: true, stop: false } } });
    expect(await w.session(r.sid)).toMatchObject({ state: "paused", pausedReason: "machine_offline", lease: null, queue: [{ state: "queued" }] });

    await w.unlock();
    expect(await ok(w.tap("start"), 202)).toMatchObject({ state: "starting", power: { state: "starting" } });
    const again = await starts(l);
    expect(await w.status()).toMatchObject({ state: "ready", power: { state: "on" } });
    await w.granted(again, r.sid);
    // Once, and it is the owner's prompt: the reply that had ended does not run again.
    expect(await again.peer.next("session.prompt")).toMatchObject({ sessionId: r.sid });
    await w.pass(MIN);
    expect(grants(again).filter((m) => m.type === "lease.granted")).toEqual([]);
  });

  it("with `now` the server cuts its reply, and that goes on once after the start", async () => {
    const s = await w.server();
    const l = await w.laptop();
    const r = await w.reply(s);
    const other = await w.reply(s);
    await w.ends(s, other);
    const push = await withApp((app) => app.notify.nextDeadline());
    await ok(w.tap("stop", { now: true }), 202);
    expect(s.peer.messages.filter((m) => m.type === "lease.revoke" || m.type === "device.drain")).toEqual([]);
    await w.releases(s, r, true);
    await w.releases(s, other);
    await w.goesOff(s);
    expect(await w.session(r.sid)).toMatchObject({ state: "paused", pausedReason: "machine_offline", lease: null });
    expect((await w.session(other.sid)).state).toBe("idle");
    // His own Stop tells him nothing: no message that a reply was cut.
    expect(await withApp((app) => app.notify.nextDeadline())).toBe(push);

    await w.unlock();
    await ok(w.tap("start"), 202);
    const again = await starts(l);
    expect(await w.granted(again, r.sid)).toMatchObject({ continuation: { needed: true, reason: "shutdown", turnState: "mid_turn" } });
    await w.pass(MIN);
    // The session where nothing waits stays where it was.
    expect(grants(again)).toEqual([]);
  });

  it("waits for a session that is being created there, with its prompt", async () => {
    const s = await w.server();
    await w.laptop();
    const requestId = await w.create();
    const stopping = await ok(w.tap("stop"), 202);
    expect(stopping.power).toMatchObject({ state: "stopping", step: "reply" });
    // It has no id yet that a page knows.
    expect(stopping.power.waitsFor).toBeUndefined();
    const r = await w.takes(s, requestId);
    expect((await w.power()).waitsFor).toEqual([r.sid]);
    expect(w.orders(s.peer)).toEqual([]);
    await w.ends(s, r);
    await w.off(s, "save");
  });

  it("does not wait for one that is created without a prompt", async () => {
    const s = await w.server();
    await w.laptop();
    await w.create(w.id, null);
    await ok(w.tap("stop"), 202);
    await w.off(s, "save");
  });

  it("waits for a cut reply that the server has and did not deal with yet, until that ended too", async () => {
    const s = await w.server();
    await w.laptop();
    const r = await w.reply(s);
    await w.releases(s, r, true);
    // It has the session again and says `idle`, which ends no cut reply (modes.md §5.2 item 5).
    const again = { sid: r.sid, epoch: (await w.granted(s, r.sid)).lease.epoch };
    expect((await ok(w.tap("stop"), 202)).power).toMatchObject({ state: "stopping", step: "reply", waitsFor: [r.sid] });
    await w.pass(MIN);
    expect(w.orders(s.peer)).toEqual([]);
    await w.begins(s, again);
    expect((await w.power()).waitsFor).toEqual([r.sid]);
    await w.ends(s, again);
    await w.off(s, "save");
  });

  for (const [late, how] of [[false, "waits there for its project"], [true, "begins to wait there for its project after the Stop"]] as const) {
    it(`does not wait for a message that ${how}: it goes on after the start`, async () => {
      const s = await w.server();
      const l = await w.laptop();
      const runs = await w.reply(s);
      const r = await w.reply(s);
      await w.ends(s, r);
      const { promptId } = (await w.prompt(r.sid)).prompt;
      const m = await s.peer.next("session.prompt");
      s.peer.send({ type: "ack", replyTo: m.id });
      if (!late) await w.waits(s, r, promptId);
      const { waitsFor } = (await ok(w.tap("stop"), 202)).power;
      expect(waitsFor.toSorted()).toEqual((late ? [runs.sid, r.sid] : [runs.sid]).toSorted());
      if (late) await w.waits(s, r, promptId);
      expect(await s.peer.next("lease.revoke")).toMatchObject({ sessionId: r.sid, reason: "stop", when: "now" });
      expect(await w.session(r.sid)).toMatchObject({ state: "paused", pausedReason: "machine_offline" });
      await w.releases(s, r);
      expect(await w.session(r.sid)).toMatchObject({ state: "paused", lease: null, currentTurn: null, queue: [{ promptId, state: "queued" }] });
      // The reply that runs there is still waited for, and nobody cuts it.
      expect((await w.power()).waitsFor).toEqual([runs.sid]);
      expect([w.orders(s.peer), s.peer.messages.filter((x) => x.type === "lease.revoke")]).toEqual([[], []]);
      await w.ends(s, runs);
      await w.releases(s, runs);
      await w.goesOff(s);

      await w.unlock();
      await ok(w.tap("start"), 202);
      const again = await starts(l);
      expect((await w.granted(again, r.sid)).continuation).toBeNull();
      expect((await again.peer.next("session.prompt")).prompt).toMatchObject({ promptId, deliveredEpoch: r.epoch });
    });
  }

  it("saves at once when messages only wait there for their projects, and the server ends the waits itself", async () => {
    const s = await w.server();
    await w.laptop();
    const r = await w.takes(s, await w.create(), true);
    const { promptId } = (await w.session(r.sid)).currentTurn;
    expect((await ok(w.tap("stop"), 202)).power).toMatchObject({ state: "stopping", step: "saving" });
    await w.off(s, "save");
    await w.releases(s, r);
    expect(await w.session(r.sid)).toMatchObject({ state: "paused", pausedReason: "machine_offline", queue: [{ promptId, state: "queued" }] });
  });

  for (const when of ["now", "turn_end"] as const) {
    it(`a session that is on its way there (${when}) does not arrive`, async () => {
      const s = await w.server();
      const l = await w.laptop();
      const r = await w.reply(l);
      await ok(w.moves(r.sid, w.id, when), 202);
      await ok(w.tap("stop"), 202);
      const { orderId } = await w.off(s, "save");
      if (when === "turn_end") await w.ends(l, r);
      // The laptop's lease ends just now.
      await w.releases(l, r, when === "now", "bring_back");
      expect(await w.session(r.sid)).toMatchObject({ lease: null });
      await w.offState(s, orderId, "save", "saved");
      await w.offState(s, (await w.off(s, "off")).orderId, "off", "off");
      expect(grants(s)).toEqual([]);
      await w.cut(s);
      await w.pass(2 * MIN);
      expect((await w.power()).state).toBe("off");
      if (when === "now") expect(await w.session(r.sid)).toMatchObject({ state: "paused", pausedReason: "machine_offline" });
      await w.unlock();
      await ok(w.tap("start"), 202);
      const again = await starts(l);
      if (when === "now") await w.granted(again, r.sid);
    });
  }

  it("a laptop's lease that runs out during the stop gives the server nothing", async () => {
    const s = await w.server();
    const l = await w.laptop();
    const r = await w.reply(l);
    await ok(w.moves(r.sid, w.id, "now"), 202);
    await ok(w.tap("stop"), 202);
    const { orderId } = await w.off(s, "save");
    await w.offState(s, orderId, "save", "saving", { left: { files: 2, bytes: 10 } });
    await w.pass(3 * MIN, [l]);
    expect((await w.session(r.sid)).lease).toBeNull();
    expect(grants(s)).toEqual([]);
  });

  it("a Start while the reply still runs takes the Stop back, without an unlock", async () => {
    const s = await w.server();
    await w.laptop();
    const r = await w.reply(s);
    await ok(w.tap("stop"), 202);
    await w.prompt(r.sid);
    expect(await ok(w.tap("start"), 202)).toMatchObject({ state: "ready", power: { state: "on" } });
    await w.off(s, "back");
    await w.ends(s, r);
    // The prompt that waited comes under the same lease.
    expect(await s.peer.next("session.prompt")).toMatchObject({ sessionId: r.sid, epoch: r.epoch });
    expect(w.orders(s.peer)).toEqual([]);
  });

  it("a server that falls silent in a stop is one that went, and its reply waits no longer than its lease", async () => {
    const s = await w.server();
    await w.laptop();
    const r = await w.reply(s);
    await ok(w.tap("stop"), 202);
    await w.pass(DEFAULTS.powerOffWaitMs + 2 * MIN, [s]);
    expect(await w.power()).toMatchObject({ state: "not_stopped", result: { class: "unreachable" } });
    expect(await w.session(r.sid)).toMatchObject({ state: "paused", pausedReason: "machine_offline", lease: null });
    expect(w.orders(s.peer).filter((o) => o.step === "save")).toEqual([]);
  });

  for (const [when, card] of [["while nobody knows that its line is dead", "on"], ["after its line was dead for minutes", "not_stopped"]] as const) {
    it(`a server that rests works again when the Stop is taken back ${when}`, async () => {
      await w.laptop();
      const process = { instanceId: instanceId() };
      const s = await w.server("a", w.hetzner(), process);
      await ok(w.tap("stop"), 202);
      const { orderId } = await w.off(s, "save");
      await w.offState(s, orderId, "save", "saving", { left: { files: 3, bytes: 3e6 } });
      await w.pass(card === "on" ? 10_000 : DEFAULTS.powerOffWaitMs + MIN, [s]);
      if (card === "on") await ok(w.tap("start"), 202);
      expect((await w.power()).state).toBe(card);
      // The same process with a new line: what the hub said into the old one never came.
      const again = await w.server("a", w.hetzner(), process);
      expect((await w.off(again, "back")).orderId).toBe(orderId);
    });
  }

  it("a server whose line begins anew within seconds is on all the time", async () => {
    await w.laptop();
    await w.cut(await w.server());
    w.clock.t += 1000;
    expect(await w.power()).toMatchObject({ state: "on", can: { stop: true, start: false } });
    w.clock.t += DEFAULTS.wsCloseGraceMs;
    expect(await w.power()).toMatchObject({ state: "on", can: { start: true } });
  });

  it("a server that came to a hub without one has its Stop and its Start too (D-631)", async () => {
    await withApp((app) => setVars(app, { LUNAFOLD_MACHINE_PROVIDER: "none" }));
    const s = await w.server();
    const l = await w.laptop();
    expect(await w.status()).toMatchObject({ provider: "own", alwaysOn: false, power: { state: "on", can: { stop: true } } });
    await w.stops(s);
    await w.unlock();
    await ok(w.tap("start"), 202);
    await starts(l);
    expect(await w.power()).toMatchObject({ state: "on" });
  });

  it("a laptop that begins anew with an order in its hand gets it again, with the same id", async () => {
    const report = w.aws({ off: undefined });
    const l = await w.laptop([w.adopts(report)]);
    const s = await w.server("a", report);
    await ok(w.tap("stop"), 202);
    await w.offState(s, (await w.off(s, "save")).orderId, "save", "saved");
    const order = await w.order(l, "stop");
    await w.cut(l);
    const next = await w.laptop([w.adopts(report)]);
    expect(await w.order(next, "stop")).toMatchObject({ orderId: order.orderId });
    await w.answers(next, order, "ok", "stopping");
    await w.cut(s);
    await w.pass(DEFAULTS.powerReadEveryMs);
    await w.answers(next, await w.order(next, "read"), "ok", "stopped");
    expect((await w.power()).state).toBe("off");
  });
});

describe("a session of which only the server has a part (D-765)", () => {
  /** It rests on the server, which said that the router lacks something of it. */
  async function rests(): Promise<{ s: Live; l: Live; sid: string }> {
    const s = await w.server();
    const l = await w.laptop();
    const r = await w.reply(s);
    await w.ends(s, r);
    await w.registers(s, r.sid, true);
    await w.releases(s, r, false, "none");
    return { s, l, sid: r.sid };
  }

  it("goes nowhere from the moment the server is off, and the refusal names it", async () => {
    const { s, l, sid } = await rests();
    await w.stops(s);
    expect((await fails(w.moves(sid, l.deviceId), 409, "state_unavailable")).details).toMatchObject({ deviceId: w.id });
    expect(await w.session(sid)).toMatchObject({ state: "idle", where: "cloud" });
  });

  it("is asked for when only the server's line dropped", async () => {
    const { s, l, sid } = await rests();
    await w.cut(s);
    expect((await ok(w.moves(sid, l.deviceId), 202)).session).toMatchObject({ state: "handoff", where: "laptop" });
  });
});

describe("what starts a server that is off", () => {
  it("not a prompt, a retry or a cancel, and the server hears of none", async () => {
    const { l, sid } = await off();
    const before = await w.record();
    await w.prompt(sid);
    await w.post(`/v1/sessions/${sid}/retry`);
    await w.post(`/v1/sessions/${sid}/resume`);
    await w.post(`/v1/sessions/${sid}/cancel`);
    await w.unlock();
    await w.post(`/v1/sessions/${sid}/retry`);
    await w.pass(20 * MIN);
    expect(w.orders(l.peer).filter((o) => o.action !== "read")).toEqual([]);
    expect((await w.power()).state).toBe("off");
    expect(JSON.parse((await w.record())!).power.orderId).toBe(JSON.parse(before!).power.orderId);
  });

  it("a pick and a new session, but only with the unlock, and without it nothing changes", async () => {
    const { l, sid } = await off();
    const here = await w.reply(l);
    await w.ends(l, here);
    await w.releases(l, here, false, "none");
    const all = () => withApp((app) => JSON.stringify([app.db.all("SELECT * FROM power"), app.db.all("SELECT * FROM sess ORDER BY id"), app.db.all("SELECT * FROM ev ORDER BY 1, 2"), app.db.all("SELECT * FROM sreq")]));
    const before = await all();
    await fails(w.moves(here.sid, w.id), 403, "step_up_required");
    await fails(w.moves(sid, w.id), 403, "step_up_required");
    await fails(w.post("/v1/sessions", { idempotencyKey: "a-new-session-there", agent: "claude", spaceId: w.dep.space.spaceId, cwd: "", deviceId: w.id, prompt: null }), 403, "step_up_required");
    await fails(w.tap("start"), 403, "step_up_required");
    await fails(w.post("/v1/machine/start"), 403, "step_up_required");
    expect(await all()).toBe(before);
    expect(w.orders(l.peer)).toEqual([]);

    await w.unlock();
    await w.prompt(here.sid);
    const mine = await w.granted(l, here.sid);
    await ok(w.moves(here.sid, w.id, "now"), 202);
    expect((await w.power()).state).toBe("starting");
    // The second pick, the new session and the Start itself join the start that runs.
    expect((await w.moves(sid, w.id)).ok).toBe(true);
    const requestId = await w.create();
    await ok(w.tap("start"), 202);
    await w.releases(l, { sid: here.sid, epoch: mine.lease.epoch }, true, "bring_back");
    const again = await starts(l);
    expect(w.orders(l.peer)).toEqual([]);
    await w.takes(again, requestId);
    await w.granted(again, here.sid);
  });

  it("is refused when nobody can start it now, and the session stays where it is", async () => {
    const { l, sid } = await off();
    await w.unlock();
    await l.peer.request({ type: "presence.sleeping", reason: "system_sleep", flushBudgetMs: 1000 });
    expect(await w.power()).toMatchObject({ asleep: true, can: { start: false } });
    for (const answer of [w.moves(sid, w.id), w.post("/v1/sessions", { idempotencyKey: "a-new-session-there", agent: "claude", spaceId: w.dep.space.spaceId, cwd: "", deviceId: w.id, prompt: null })]) {
      expect((await fails(answer, 409, "machine_unavailable")).details).toEqual({ deviceId: w.id, reason: "machine_offline" });
    }
    expect((await fails(w.tap("start"), 409, "invalid_state")).details).toEqual({ state: "no_way" });
    await l.peer.request({ type: "presence.awake" });
    await ok(w.tap("start"), 202);
    await w.order(l, "start");
  });

  it("a pick is refused while the server stops", async () => {
    const s = await w.server();
    const l = await w.laptop();
    const r = await w.reply(l);
    await w.ends(l, r);
    await w.unlock();
    await ok(w.tap("stop"), 202);
    const { orderId } = await w.off(s, "save");
    const refused = async () => expect((await fails(w.moves(r.sid, w.id), 409, "machine_unavailable")).details).toEqual({ deviceId: w.id, reason: "machine_offline" });
    await refused();
    await w.offState(s, orderId, "save", "saved");
    await refused();
    // He wants it back: it starts once it is off, and until then a pick waits for that.
    await ok(w.tap("start"), 202);
    expect(await w.power()).toMatchObject({ state: "stopping", next: "start" });
    expect((await w.moves(r.sid, w.id)).ok).toBe(true);
    await w.offState(s, orderId, "off", "off");
    await w.cut(s);
    expect((await w.power()).state).toBe("starting");
    await starts(l);
    expect(w.orders(l.peer)).toEqual([]);
  });

  it("two taps are one stop, and two are one start", async () => {
    const s = await w.server();
    const l = await w.laptop();
    await Promise.all([ok(w.tap("stop"), 202), ok(w.tap("stop"), 202)]);
    await ok(w.post("/v1/machine/stop"), 202);
    await w.goesOff(s);
    expect(w.orders(s.peer)).toEqual([]);
    await w.unlock();
    await Promise.all([ok(w.tap("start"), 202), ok(w.tap("start"), 202)]);
    await ok(w.post("/v1/machine/start"), 202);
    await starts(l);
    expect(w.orders(l.peer)).toEqual([]);
    expect((await w.power()).state).toBe("on");
  });

  it("a server that comes by itself is on, and nobody is warned", async () => {
    const { l, sid } = await off();
    await w.prompt(sid);
    await w.pass(5 * MIN);
    const page = await w.page();
    const again = await w.server("b");
    expect((await page.wait((m) => m.type === "status.changed" && m.status.machine.power.state === "on", "on")).status.machine.state).toBe("ready");
    expect(await w.granted(again, sid)).toMatchObject({ lease: { sessionId: sid } });
    for (const code of ["machine_start_failed", "machine_offline", "machine_setup_failed"]) expect(await w.warnings(code), code).toEqual([]);
    expect(w.orders(l.peer).filter((o) => o.action !== "read")).toEqual([]);
  });
});

describe("a pick of a server that is off, for a session of which only the laptop has a part (D-763)", () => {
  /** The server is off, and the laptop ran `here` last. Its project is not whole in the router. */
  async function rest(): Promise<{ l: Live; here: Reply }> {
    const s = await w.server();
    const l = await w.laptop();
    const here = await w.reply(l);
    await w.ends(l, here);
    await w.registers(l, here.sid, true);
    await w.releases(l, here, false, "none");
    await w.stops(s);
    await fails(w.moves(here.sid, w.id), 403, "step_up_required");
    await w.unlock();
    return { l, here };
  }
  const asked = (l: Live, { sid }: Reply) => l.peer.wait((m) => m.type === "session.upload_request" && m.sessionId === sid, "the upload request");
  const stays = async (l: Live) => {
    await w.pass(20 * MIN);
    expect((await w.power()).state).toBe("off");
    expect(w.orders(l.peer).filter((o) => o.action !== "read")).toEqual([]);
  };

  it("starts it once all of the session is there, and says that it moves until then", async () => {
    const { l, here } = await rest();
    expect((await ok(w.moves(here.sid, w.id), 202)).session).toMatchObject({ state: "handoff", where: "cloud" });
    await asked(l, here);
    // The same pick once more: it is there already, and nothing starts.
    expect(await ok(w.moves(here.sid, w.id))).toEqual({ changed: false });
    await w.registers(l, here.sid, true); // its conversation is there, and its files are on their way
    await stays(l);
    await evict(); // an update of the router: the pick is stored
    await w.prompt(here.sid);
    expect(await w.session(here.sid)).toMatchObject({ state: "handoff" });
    await w.registers(l, here.sid, false);
    expect((await w.power()).state).toBe("starting");
    const again = await starts(l);
    await w.granted(again, here.sid);
  });

  it("starts nothing when the router has no room for it: the session is where it was", async () => {
    const { l, here } = await rest();
    await ok(w.moves(here.sid, w.id), 202);
    await asked(l, here);
    await w.noRoom(l, here);
    expect(await w.session(here.sid)).toMatchObject({ state: "idle", where: "laptop", errorReason: null });
    // Later there is room. That is no pick.
    await w.registers(l, here.sid, false);
    await stays(l);
  });

  it("waits while the laptop is away, and asks it again", async () => {
    const { l, here } = await rest();
    await ok(w.moves(here.sid, w.id), 202);
    await asked(l, here);
    await w.prompt(here.sid);
    await w.cut(l);
    await w.pass(2 * MIN);
    expect(await w.session(here.sid)).toMatchObject({ state: "paused", pausedReason: "machine_offline" }); // nobody could start it now
    const back = await w.laptop();
    await asked(back, here);
    expect(await w.session(here.sid)).toMatchObject({ state: "handoff" });
    await stays(back);
    await w.registers(back, here.sid, false);
    await w.granted(await starts(back), here.sid);
  });

  it("does not say for ever that it moves when the laptop never answers", async () => {
    const s = await w.server();
    const l = await w.laptop();
    await w.stops(s);
    const here = { sid: crypto.randomUUID(), epoch: 0 };
    await w.registers(l, here.sid, false, "metadata"); // a terminal's session, of which the router has only the name
    await w.unlock();
    expect((await ok(w.moves(here.sid, w.id), 202)).session).toMatchObject({ state: "handoff" });
    await asked(l, here);
    expect((await alarm())! - w.clock.t).toBeLessThanOrEqual(DEFAULTS.presenceCheckIntervalMs);
    await w.pass(DEFAULTS.handoffSyncStallMs);
    expect(await w.session(here.sid)).toMatchObject({ state: "idle", where: "cloud" });
    await stays(l);
    // Its answer after all.
    await storeConversation(l.peer, here.sid);
    await w.registers(l, here.sid, false);
    expect((await w.power()).state).toBe("starting");
  });

  it("another pick ends the wait, and so do the archive and his own Start", async () => {
    const { l, here } = await rest();
    for (const ends of [() => ok(w.moves(here.sid, l.deviceId), 202), () => ok(call("PATCH", `/v1/sessions/${here.sid}`, w.owner(), { archived: true }))]) {
      await w.registers(l, here.sid, true);
      await w.unlock();
      await ok(w.moves(here.sid, w.id), 202);
      await ends();
      await w.registers(l, here.sid, false);
      await stays(l);
    }

    await w.registers(l, here.sid, true);
    await w.unlock();
    await ok(w.moves(here.sid, w.id), 202);
    await ok(w.tap("start"), 202);
    const again = await starts(l);
    await w.stops(again); // his last word
    await w.registers(l, here.sid, false);
    await stays(l);
  });
});

describe("a restart of the router between any two steps", () => {
  type Step = (c: { s: Live; l: Live; r: Reply; order: Json }) => Promise<unknown>;
  const STEPS: [string, Step][] = [
    ["Stop", async () => ok(w.tap("stop"), 202)],
    ["the reply ends", async (c) => w.ends(c.s, c.r)],
    ["save", async (c) => (c.order = await w.off(c.s, "save"))],
    ["the session ends", async (c) => w.releases(c.s, c.r)],
    ["saving", async (c) => w.offState(c.s, c.order.orderId, "save", "saving", { left: { files: 1, bytes: 5 } })],
    ["saved", async (c) => w.offState(c.s, c.order.orderId, "save", "saved")],
    ["off", async (c) => (c.order = await w.off(c.s, "off"))],
    ["it goes off", async (c) => w.offState(c.s, c.order.orderId, "off", "off")],
    ["its connection goes", async (c) => w.cut(c.s)],
    ["the look", async () => w.pass(DEFAULTS.powerOffWaitMs)],
    ["it is off", async (c) => w.answers(c.l, (c.order = await w.order(c.l, "read")), "ok", "stopped")],
    ["a prompt", async (c) => w.prompt(c.r.sid)],
    ["Start", async () => (await w.unlock(), ok(w.tap("start"), 202))],
    ["the laptop starts it", async (c) => (c.order = await w.order(c.l, "start"))],
    ["ok", async (c) => w.answers(c.l, c.order, "ok", "starting")],
    ["hello", async (c) => (c.s = await w.server("b"))],
    ["the session", async (c) => w.granted(c.s, c.r.sid)],
  ];

  /** Runs the steps; the router restarts after the step `at`. What each side was asked, and what came of it. */
  async function run(at: number): Promise<Json> {
    const s = await w.server();
    const l = await w.laptop();
    const c = { s, l, r: await w.reply(s), order: null as Json };
    // An order that comes twice has its id twice, and a device does it once.
    const asked = new Set<string>();
    const names = new Map<string, number>();
    const hears = (peer: Live["peer"], who: string) =>
      peer.ws.addEventListener("message", (e) => {
        const m = JSON.parse(e.data as string);
        if (m.order === undefined) return;
        if (!names.has(m.order.orderId)) names.set(m.order.orderId, names.size);
        asked.add(`${who} ${m.order.step ?? m.order.action} ${names.get(m.order.orderId)}`);
      });
    hears(s.peer, "server");
    hears(l.peer, "laptop");
    for (const [i, [, step]] of STEPS.entries()) {
      await step(c);
      if (i === at) await evict();
    }
    const { since: _, ...power } = await w.power();
    const { state, queue } = await w.session(c.r.sid);
    return { asked: [...asked], power, state, queue: queue.length };
  }

  it("ends as without one", { timeout: 240_000 }, async () => {
    const plain = await run(-1);
    expect(plain).toMatchObject({ asked: ["server save 0", "server off 0", "laptop read 1", "laptop start 2"], power: { state: "on" } });
    for (const [i, [name]] of STEPS.entries()) {
      await w.end();
      w = await World.make();
      expect(await run(i), name).toEqual(plain);
    }
  });
});

describe("what a page sees", () => {
  it("each step on both pages, and nothing when nothing changes for a page", async () => {
    const s = await w.server();
    await w.laptop();
    const pages = [await w.page(), await w.page()];
    const seen = async (want: Json) => {
      for (const p of pages) expect((await p.wait((m) => m.type === "status.changed" && m.status.machine.power.state === want.state && m.status.machine.power.step === want.step, JSON.stringify(want))).status.machine.power).toMatchObject(want);
    };
    const quiet = async () => {
      for (const p of pages) await p.request({ type: "ping" }).catch(() => null);
      return pages.map((p) => p.messages.splice(0).filter((m) => m.type === "status.changed").length);
    };
    await ok(w.tap("stop"), 202);
    const { orderId } = await w.off(s, "save");
    await seen({ state: "stopping", step: "saving" });
    await w.offState(s, orderId, "save", "saving", { left: { files: 3, bytes: 30 } });
    await seen({ state: "stopping", step: "saving", left: { files: 3, bytes: 30 } });
    await quiet();
    // The same word again: the server is alive, and no page needs to know.
    for (let i = 0; i < 5; i++) {
      w.clock.t += 5000;
      await w.offState(s, orderId, "save", "saving", { left: { files: 3, bytes: 30 } });
    }
    await w.offState(s, "pwr_01m3f0e8y8fyaaajtar921sh9e", "save", "saved");
    expect(await quiet()).toEqual([0, 0]);
    await w.offState(s, orderId, "save", "saved");
    await seen({ state: "stopping", step: "going_off" });
    await w.offState(s, orderId, "off", "off");
    await w.cut(s);
    await seen({ state: "off", can: { start: true, stop: false, restart: false } });
  });
});

describe("a server that cannot be stopped", () => {
  it("one of an older image reports no power and stays always on", async () => {
    const s = await w.server("a", w.hetzner(), { capabilities: [] });
    const l = await w.laptop();
    const status = await w.status();
    expect(status).toMatchObject({ state: "ready", alwaysOn: true });
    expect(status.power).toBeUndefined();
    await w.unlock();
    for (const what of ["stop", "start", "restart"]) await fails(w.tap(what), 409, "machine_always_on");
    await fails(w.post("/v1/machine/stop", { force: true }), 409, "machine_always_on");
    await fails(w.post("/v1/machine/start"), 409, "machine_always_on");
    expect(l.peer.messages.filter((m) => m.type === "machine.plans").every((m) => m.servers.length === 0)).toBe(true);
    // Without the unlock too: the page need not ask for Face ID only to hear No.
    await w.pass(DEFAULTS.stepUpMaxAgeMs + 1);
    await fails(w.tap("start"), 409, "machine_always_on");
    const r = await w.reply(s);
    expect((await w.session(r.sid)).state).toBe("running");
    expect(w.orders(s.peer)).toEqual([]);
  });

  it("one that says no plan, and one that no laptop has adopted", async () => {
    const s = await w.server("a", { provider: "other", noPlan: "provider", restart: true });
    const l = await w.laptop();
    expect(await w.status()).toMatchObject({ alwaysOn: true, power: { state: "on", noPlan: "provider", can: { stop: false, start: false, restart: true } } });
    await fails(w.tap("stop"), 409, "machine_always_on");
    await w.says(s, { power: w.hetzner() });
    expect((await w.status()).alwaysOn).toBe(false);
    await w.says(l, { powers: [] });
    expect(await w.status()).toMatchObject({ alwaysOn: true });
    await fails(w.tap("stop"), 409, "machine_always_on");
    // A wrong report is none, and not the one before.
    await w.says(l, { powers: [w.adopts()] });
    await w.says(s, { power: { ...w.hetzner(), planHash: "x" } });
    expect((await w.status()).power).toBeUndefined();
  });

  it("asks before it erases a disk or ends a program", async () => {
    const s = await w.server("a", w.hetzner({ plan: { machineId: w.id, provider: "hetzner", id: "42000001", localDisks: "yes" }, programs: [{ name: "python3", since: 1 }] }));
    await w.laptop();
    expect((await fails(w.tap("stop"), 409, "would_erase")).details).toEqual({ erases: "yes" });
    expect((await fails(w.tap("stop", { eraseOK: true }), 409, "machine_busy")).details).toEqual({ programs: [{ name: "python3", since: 1 }] });
    expect((await w.power()).state).toBe("on");
    await fails(w.tap("stop", { eraseOK: "yes" }), 422, "invalid_request");
    await ok(w.tap("stop", { eraseOK: true, endPrograms: true }), 202);
    expect(await w.off(s, "save")).toMatchObject({ endPrograms: true });
  });

  it("names the programs that run now, and not those that held up the last Stop", async () => {
    const s = await w.server();
    await w.laptop();
    const programs = (...names: string[]) => names.map((name) => ({ name, since: w.clock.t }));
    await ok(w.tap("stop"), 202);
    await w.offState(s, (await w.off(s, "save")).orderId, "save", "busy", { programs: programs("train.py") });
    expect(await w.power()).toMatchObject({ state: "not_stopped", programs: [{ name: "train.py" }] });
    await w.says(s, { power: w.hetzner({ programs: programs("postgres") }) });
    expect((await w.power()).programs.map((p: Json) => p.name)).toEqual(["postgres"]);
    await w.says(s, { power: w.hetzner() });
    expect((await w.power()).programs).toBeUndefined();
  });

  it("a new server restarts by itself for its graphics driver, and is asked whether anybody uses it", async () => {
    const power: PowerReport = { provider: "other", noPlan: "provider", restart: true };
    const s = await w.server("a", power);
    const card = { maker: "nvidia", card: "NVIDIA L4", count: 1, driver: "580.95.05", at: 1797431500000 };
    await w.says(s, { power, gpu: { ...card, state: "setting_up", line: "Found on gpu-box: NVIDIA L4." } });
    expect(await w.power()).toMatchObject({ state: "on", can: { restart: true } });
    await w.says(s, { power, gpu: { ...card, state: "restart", restart: "now", line: "gpu-box is new, so Lunafold can restart it now." } });
    const { orderId } = await w.off(s, "save");
    expect(await w.power()).toMatchObject({ state: "stopping", restarting: true });
    await w.offState(s, orderId, "save", "saved");
    expect(await w.off(s, "restart")).toMatchObject({ orderId, idle: true });
    await w.offState(s, orderId, "restart", "restarting");
    await w.cut(s);
    const again = await w.server("b", power);
    await w.says(again, { power, gpu: { ...card, state: "ready", line: "The GPU on gpu-box is ready: NVIDIA L4.", at: card.at + 1 } });
    expect(await w.power()).toMatchObject({ state: "on", can: { restart: true } });

    await w.says(again, { power, gpu: { ...card, state: "unavailable", reason: "next_kernel_incomplete", line: "Do not restart gpu-box yet.", at: card.at + 2 } });
    expect(await w.power()).toMatchObject({ state: "on", can: { restart: false } });
    expect((await fails(w.tap("restart"), 409, "invalid_state")).details).toEqual({ state: "next_kernel_incomplete" });
    expect(w.orders(again.peer).map((o) => o.step)).toEqual(["back"]);
  });

  it("the older route's `force` is `now` with the programs", async () => {
    const s = await w.server("a", w.hetzner({ programs: [{ name: "python3", since: 1 }] }));
    await w.laptop();
    await w.reply(s);
    await fails(w.post("/v1/machine/stop"), 409, "machine_busy");
    expect(await ok(w.post("/v1/machine/stop", { force: true }), 202)).toMatchObject({ state: "stopping" });
    expect(await w.off(s, "save")).toMatchObject({ endPrograms: true });
  });
});

describe("a server that is removed or enrolled again", () => {
  /** Every step in which there is a record. */
  const AT: Record<string, () => Promise<unknown>> = {
    on: async () => w.server(),
    reply: async () => {
      await w.reply(await w.server());
      await ok(w.tap("stop"), 202);
    },
    saving: async () => {
      await w.server();
      await ok(w.tap("stop"), 202);
    },
    going_off: async () => {
      const s = await w.server();
      await ok(w.tap("stop"), 202);
      await w.offState(s, (await w.off(s, "save")).orderId, "save", "saved");
    },
    off: async () => w.stops(await w.server()),
    starting: async () => {
      await w.stops(await w.server());
      await w.unlock();
      await ok(w.tap("start"), 202);
    },
    not_stopped: async () => {
      const s = await w.server();
      await ok(w.tap("stop"), 202);
      await w.offState(s, (await w.off(s, "save")).orderId, "save", "stalled", { left: { files: 1, bytes: 1 } });
    },
  };
  for (const [step, go] of Object.entries(AT)) {
    it(`leaves no record and no alarm of its own (${step})`, async () => {
      const l = await w.laptop();
      await go();
      expect(await w.record()).not.toBeNull();
      const id = w.id;
      await w.unlock();
      l.peer.messages.splice(0);
      await ok(call("DELETE", `/v1/devices/${id}`, w.owner()), 204);
      expect(await w.record(id)).toBeNull();
      expect(await withApp((app) => app.orders.nextDeadline())).toBeNull();
      // The laptop hears that its tag can go.
      expect(await l.peer.wait((m) => m.type === "machine.plans" && m.removed !== undefined, "removed")).toMatchObject({ servers: [], removed: [id] });
      await fails(w.tap("start"), 404, "not_found");
      await w.pass(MIN);
      expect(w.orders(l.peer)).toEqual([]);
    });
  }

  it("enrolled again while it is off, it is a server that is on, and no laptop takes its tag off", async () => {
    const l = await w.laptop();
    await w.stops(await w.server());
    const id = w.id;
    const code = await ok(w.post("/v1/enrollment-codes", { kind: "machine", name: "box" }, { token: w.dep.admin.token }), 201);
    await w.enroll(code.code);
    expect(w.id).toBe(id);
    expect(await w.record()).toBeNull();
    await w.server("c");
    expect(await w.status()).toMatchObject({ state: "ready", power: { state: "on" } });
    expect(l.peer.messages.filter((m) => m.type === "machine.plans" && m.removed !== undefined)).toEqual([]);
  });
});

describe("what it costs", () => {
  /** The rows that the router writes while `fn` runs. */
  async function rows(fn: () => Promise<unknown>): Promise<number> {
    const count = { rows: 0 };
    await withApp((app) => {
      const run = app.db.run.bind(app.db);
      app.db.run = (...a) => {
        const written = run(...a);
        count.rows += written;
        return written;
      };
    });
    await fn();
    return count.rows;
  }

  it("a stop and a start with three sessions, and nothing while the server is off", async () => {
    const s = await w.server();
    const l = await w.laptop();
    const all: Reply[] = [];
    for (let i = 0; i < 3; i++) all.push(await w.reply(s));
    const [last] = all as [Reply, Reply, Reply];
    for (const r of all.slice(1)) await w.ends(s, r);
    await w.unlock();
    let again = s;
    const both = await rows(async () => {
      await ok(w.tap("stop", { now: true }), 202);
      for (const r of all) await w.releases(s, r, r === last);
      const { orderId } = await w.off(s, "save");
      // Its word every five seconds for two minutes.
      for (let i = 0; i < 24; i++) {
        await w.pass(5000);
        await w.offState(s, orderId, "save", "saving", { left: { files: 100 - i, bytes: 1000 - i } });
      }
      await w.offState(s, orderId, "save", "saved");
      await w.offState(s, (await w.off(s, "off")).orderId, "off", "off");
      await w.cut(s);
      await ok(w.tap("start"), 202);
      again = await starts(l);
      await w.granted(again, last.sid);
    });
    expect(both).toBeLessThan(60);

    const goesOn = { sid: last.sid, epoch: last.epoch + 1 };
    await w.begins(again, goesOn);
    await w.ends(again, goesOn);
    await w.releases(again, goesOn);
    await w.stops(again);
    await w.pass(DEFAULTS.powerOffWaitMs);
    await w.answers(l, await w.order(l, "read"), "ok", "stopped");
    await w.cut(l);
    await w.pass(2 * MIN);
    // Nothing of a server that is off wakes the router.
    expect(await withApp((app) => app.orders.nextDeadline())).toBeNull();
    expect(await rows(() => w.pass(30 * MIN))).toBe(0);
    expect(await alarm()).toBeGreaterThan(w.clock.t);
  });
});
