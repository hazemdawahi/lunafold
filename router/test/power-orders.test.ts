// The order of a stop, a start and a restart in the router (power.md §10 to §14), with a clock of its own and nothing
// real: every row of the two tables, each also with a router that starts anew after every step; messages that are lost,
// doubled and late; the start key's side; what a page sees; and 2,000 random runs with fixed seeds.
import { describe, expect, it } from "vitest";
import {
  DEFAULTS,
  type GpuReport,
  type MachinePower,
  type OffState,
  type PowerAction,
  type PowerClass,
  type PowerOrder,
  type PowerPlan,
  type PowerProvider,
  type PowerReport,
  type PowerResult,
  type PowerStopRequest,
  type ServerState,
  type StartKeyStatus,
} from "../../contracts/ts/src/index.ts";
import { FilesError } from "../../contracts/ts/src/files-service.ts";
import type { Req } from "../src/control/http.ts";
import { Orders, type PowerComputer, type PowerHost, type PowerMessage } from "../src/control/power/orders.ts";
import { powerRoutes } from "../src/control/power/routes.ts";
import type { Principal } from "../src/control/types.ts";

const S = "dev_01m3f0e8y8fyaaajtar921sh8d";
const MAC = "dev_01m3f0e8y8fyaaajtar921sh01";
const PC = "dev_01m3f0e8y8fyaaajtar921sh02";
const SESSION = "11111111-2222-4333-8444-555555555555";
const HASH = "a".repeat(64);
const DIGEST = "d".repeat(64);
const T0 = Date.UTC(2099, 0, 1);
const WAIT = DEFAULTS.powerOffWaitMs;
const EVERY = DEFAULTS.powerReadEveryMs;
const LOST = DEFAULTS.powerOrderTtlMs + DEFAULTS.powerCommandTimeoutMs + DEFAULTS.powerReadTimeoutMs;
const IDS: Record<PowerProvider["provider"], string | undefined> = {
  aws: "i-0123456789abcdef0",
  azure: "/subscriptions/11111111-2222-4333-8444-555555555555/resourceGroups/farm/providers/Microsoft.Compute/virtualMachines/box",
  gcp: "box",
  hetzner: "42",
  digitalocean: "43",
  home: undefined,
  other: undefined,
};

const plan = (provider: PowerPlan["provider"], localDisks: PowerPlan["localDisks"] = "no"): PowerPlan => ({ machineId: S, provider, id: IDS[provider], localDisks });
const report = (provider: PowerPlan["provider"], more: Partial<PowerReport> = {}, disks: PowerPlan["localDisks"] = "no"): PowerReport => ({ provider, plan: plan(provider, disks), planHash: HASH, ...more });
const laptop = (deviceId: string, awake = true, planHash = HASH): PowerComputer => ({ deviceId, awake, powers: [{ machineId: S, planHash }] });
const readyKey = (provider: "aws" | "azure", more: Partial<StartKeyStatus> = {}): StartKeyStatus => ({ state: "ready", provider, id: IDS[provider], ...more });

interface Sent {
  to: string;
  m: PowerMessage;
}
interface Run {
  action: PowerAction;
  eraseOK: boolean;
  done: (class_: PowerClass, state?: ServerState) => Promise<void>;
  fail: () => Promise<void>;
}

/** The router around the orders. `anew`: it starts anew after each event. */
class Hub {
  t = T0;
  records = new Map<string, string>();
  reports = new Map<string, PowerReport>([[S, report("gcp", { off: true })]]);
  gpu: GpuReport | null = null;
  up = true;
  /** Until then its closed connection still counts as one for the owner. */
  graceUntil = 0;
  boot: string | null = "boot-1";
  busy: string[] = [];
  laptops: PowerComputer[] = [laptop(MAC)];
  key: StartKeyStatus = { state: "none" };
  rights = true;
  sent: Sent[] = [];
  runs: Run[] = [];
  /** Devices whose socket is gone though the router does not know it yet. */
  deaf = new Set<string>();
  o: Orders;
  private life = 0;

  constructor(private readonly anew = false) {
    this.o = new Orders(this.host());
  }

  private host(): PowerHost {
    const life = this.life;
    return {
      now: () => this.t,
      load: (id) => this.records.get(id) ?? null,
      store: (id, r) => void (r === null ? this.records.delete(id) : this.records.set(id, r)),
      ids: () => [...this.records.keys()],
      report: (id) => this.reports.get(id) ?? null,
      gpu: () => this.gpu,
      connected: () => this.up,
      online: () => this.up || this.t < this.graceUntil,
      bootId: () => this.boot,
      busy: () => this.busy,
      computers: () => this.laptops,
      send: (to, m) => {
        // Stored before it leaves.
        expect(this.records.get(S) ?? "").toContain(m.order.orderId);
        if (this.deaf.has(to) || (to === S ? !this.up : !this.laptops.some((c) => c.deviceId === to && c.awake))) return false;
        this.sent.push({ to, m });
        this.onSent(to, m);
        return true;
      },
      key: () => this.key,
      keyRights: () => this.rights,
      runKey: (p, action, eraseOK) => {
        expect(p).toEqual(this.reports.get(S)!.plan);
        const { promise, resolve, reject } = Promise.withResolvers<PowerResult>();
        const flush = async () => {
          for (let i = 0; i < 8; i++) await Promise.resolve();
        };
        const run: Run = {
          action,
          eraseOK,
          // The answer to a router that is gone reaches nobody.
          done: (c, state = "unknown") => (life === this.life && resolve(result(action, c, state)), flush()),
          fail: () => (life === this.life && reject(new Error("no answer")), flush()),
        };
        this.runs.push(run);
        this.onRun(run);
        return promise;
      },
      waitUntil: () => {},
      changed: () => {},
    };
  }

  onSent(_to: string, _m: PowerMessage): void {}
  onRun(_r: Run): void {}

  /** The router ends and starts again: only what it stored is left. */
  restart(): void {
    this.life++;
    this.o = new Orders(this.host());
  }

  /** One event; the alarm that `nextDeadline` asks for is always in the future afterwards. */
  do<T>(f: (o: Orders) => T): T {
    const out = f(this.o);
    if (this.anew) this.restart();
    return out;
  }

  /** Time passes; the alarm goes off whenever the orders asked for it. */
  pass(ms: number): void {
    const end = this.t + ms;
    for (let n = 0; ; n++) {
      const next = this.o.nextDeadline();
      if (next === null || next > end) break;
      expect(n).toBeLessThan(500);
      this.t = Math.max(this.t, next);
      this.do((o) => o.tick());
    }
    this.t = end;
  }

  view(): MachinePower {
    const v = this.o.view(S)!;
    expect(v.step !== undefined).toBe(v.state === "stopping");
    if (v.state !== "not_started" && v.state !== "not_stopped") expect(v.result).toBeUndefined();
    return v;
  }
  get now(): string {
    const v = this.view();
    return v.step ?? v.state;
  }
  get orderId(): string {
    return JSON.parse(this.records.get(S)!).power.orderId;
  }

  stop(body: PowerStopRequest = {}, by: string | null = null) {
    return this.do((o) => o.stop(S, body, by));
  }
  start(by: string | null = null) {
    return this.do((o) => o.start(S, by));
  }
  /** What the server says of this stop. */
  say(state: OffState["state"], more: Partial<OffState> = {}): void {
    const step = state === "saving" || state === "saved" || state === "stalled" ? "save" : "off";
    this.do((o) => o.offState(S, { orderId: this.orderId, step, state, ...more }));
  }
  hello(boot: string | null = this.boot): void {
    this.up = true;
    this.boot = boot;
    this.do((o) => o.hello(S));
  }
  close(): void {
    this.up = false;
    this.do((o) => o.closed(S));
  }
  /** The steps that the server got; what went out again counts once. */
  steps(): string[] {
    const all = this.sent.filter((s) => s.m.type === "device.poweroff").map((s) => JSON.stringify(s.m));
    return [...new Set(all)].map((j) => (JSON.parse(j) as { order: { step: string } }).order.step);
  }
  /** The order id of every `back` that left. */
  backs(): string[] {
    return this.sent.filter((s) => s.m.type === "device.poweroff" && s.m.order.step === "back").map((s) => s.m.order.orderId);
  }
  /** The orders that laptops got; what went out again counts once. */
  orders(action?: PowerAction): (PowerOrder & { to: string })[] {
    const seen = new Map<string, PowerOrder & { to: string }>();
    for (const { to, m } of this.sent) if (m.type === "machine.power" && (action === undefined || m.order.action === action)) seen.set(m.order.orderId, { ...m.order, to });
    return [...seen.values()];
  }
  /** The laptop's answer to its last order. */
  answer(c: PowerClass, state: ServerState = "unknown", message = ""): void {
    const last = this.orders().at(-1)!;
    this.do((o) => o.result(last.to, { orderId: last.orderId, result: { ...result(last.action, c, state), message } }));
  }
}

const result = (action: PowerAction, c: PowerClass, state: ServerState): PowerResult => ({ machineId: S, action, class: c, state, message: "", at: 1 });

/** A hub at the step `going_off` through the helper, or a laptop where there is none. */
function goingOff(anew: boolean, r: PowerReport = report("gcp", { off: true }), body: PowerStopRequest = {}): Hub {
  const h = new Hub(anew);
  h.reports.set(S, r);
  h.hello();
  expect(h.stop(body)).toBeNull();
  h.say("saved");
  expect(h.now).toBe("going_off");
  return h;
}
function off(anew: boolean, r?: PowerReport): Hub {
  const h = goingOff(anew, r);
  if (h.steps().includes("off")) h.say("off");
  else h.answer("ok", "stopping");
  h.close();
  if (h.now === "going_off") {
    h.pass(EVERY);
    h.answer("ok", "stopped");
  }
  expect(h.now).toBe("off");
  return h;
}

describe.each([
  ["one router", false],
  ["a router that starts anew after every step", true],
])("%s", (_name, anew) => {
  describe("a stop (power.md §11.1)", () => {
    it("reply, saving, going off, off, and on again with another boot id", () => {
      const h = new Hub(anew);
      h.hello();
      h.busy = [SESSION];
      expect(h.stop()).toBeNull();
      expect(h.view()).toMatchObject({ state: "stopping", step: "reply", waitsFor: [SESSION] });
      expect(h.sent).toEqual([]);
      expect(h.o.mayGrant(S)).toBe(false);
      h.pass(24 * 3_600_000);
      expect(h.now).toBe("reply");
      h.busy = [];
      h.do((o) => o.idle(S));
      expect(h.now).toBe("saving");
      expect(h.sent[0]!.m).toEqual({ type: "device.poweroff", order: { orderId: h.orderId, step: "save", leftOK: "any" } });
      h.say("saving", { left: { files: 3, bytes: 9 } });
      expect(h.view().left).toEqual({ files: 3, bytes: 9 });
      const began = h.t;
      h.say("saved");
      expect(h.now).toBe("going_off");
      expect(h.view().left).toBeUndefined();
      expect(h.sent.at(-1)!.m).toEqual({ type: "device.poweroff", order: { orderId: h.orderId, step: "off", notAfter: began + WAIT } });
      h.say("off");
      expect(h.now).toBe("going_off");
      h.close();
      expect(h.now).toBe("off");
      expect(h.o.mayGrant(S)).toBe(false);
      h.pass(WAIT);
      expect(h.orders()).toMatchObject([{ action: "read", to: MAC }]);
      h.answer("ok", "stopped");
      expect(h.now).toBe("off");
      expect(h.o.nextDeadline()).toBeNull();
      h.hello("boot-2");
      expect(h.now).toBe("on");
      expect(h.o.mayGrant(S)).toBe(true);
      expect(h.steps()).toEqual(["save", "off", "back"]);
      expect(h.orders()).toHaveLength(1);
    });

    it("a host that hangs in its shutdown is not off, and the next Stop goes to the provider", () => {
      const h = goingOff(anew);
      h.say("off");
      h.close();
      h.pass(WAIT);
      h.answer("ok", "running");
      expect(h.view()).toMatchObject({ state: "not_stopped", result: { class: "timeout" }, can: { stop: true } });
      expect(h.stop()).toBeNull();
      expect(h.orders("stop")).toMatchObject([{ to: MAC }]);
      expect(h.steps()).toEqual(["save", "off"]);
      // Nobody could read it then: the next laptop that wakes does.
      const f = goingOff(anew);
      f.say("off");
      f.close();
      f.laptops = [laptop(MAC, false)];
      f.pass(24 * 3_600_000);
      expect(f.now).toBe("off");
      f.laptops = [laptop(MAC)];
      f.do((o) => o.computerAwake(MAC));
      f.answer("ok", "running");
      expect(f.now).toBe("not_stopped");
      f.hello("boot-2");
      expect(f.now).toBe("on");
    });

    it("now cuts the replies, also with a second tap", () => {
      const h = new Hub(anew);
      h.busy = [SESSION];
      h.stop();
      const id = h.orderId;
      h.stop({ now: true });
      expect(h.now).toBe("saving");
      expect(h.orderId).toBe(id);
      h.stop();
      expect(h.steps()).toEqual(["save"]);
    });

    it("programs that nobody agreed to end stop the stop, before it and after the saving", () => {
      const programs = [{ name: "python3", since: 5 }];
      const h = new Hub(anew);
      h.reports.set(S, report("gcp", { off: true, programs }));
      expect(h.stop()).toEqual({ code: "machine_busy", details: { programs } });
      h.reports.set(S, report("gcp", { off: true }));
      h.stop();
      h.say("saved", { programs });
      expect(h.view()).toMatchObject({ state: "not_stopped", result: { class: "busy" }, programs });
      expect(h.steps()).toEqual(["save", "back"]);
      h.stop({ endPrograms: true });
      expect(h.sent.at(-1)!.m).toMatchObject({ order: { step: "save", leftOK: "any", endPrograms: true } });
      h.say("saved", { programs });
      expect(h.now).toBe("going_off");
      // The server found them before it ended anything.
      const f = new Hub(anew);
      f.stop();
      f.say("busy", { step: "save", programs });
      expect(f.view()).toMatchObject({ state: "not_stopped", result: { class: "busy" }, programs });
      expect(f.steps()).toEqual(["save", "back"]);
      // And the owner agreed while its answer was on its way.
      const g = new Hub(anew);
      g.stop();
      g.stop({ endPrograms: true });
      g.say("busy", { step: "save", programs });
      expect(g.now).toBe("saving");
      expect(g.sent.at(-1)!.m).toMatchObject({ order: { orderId: g.orderId, step: "save", endPrograms: true } });
    });

    it("files that stall end it where the disks go, and exactly these files may be lost", () => {
      const left = { files: 2, bytes: 7, names: ["demo/a", "demo/b"], digest: DIGEST };
      const h = new Hub(anew);
      h.reports.set(S, report("aws", {}, "yes"));
      expect(h.stop()).toEqual({ code: "would_erase", details: { erases: "yes" } });
      h.stop({ eraseOK: true });
      expect(h.sent[0]!.m).toEqual({ type: "device.poweroff", order: { orderId: h.orderId, step: "save" } });
      h.say("stalled", { left });
      expect(h.view()).toMatchObject({ state: "not_stopped", left, result: { class: "would_erase" }, erases: "yes" });
      h.stop({ eraseOK: true, loseLeft: "e".repeat(64) });
      h.say("saved", { left });
      expect(h.now).toBe("not_stopped");
      expect(h.orders()).toEqual([]);
      h.stop({ eraseOK: true, loseLeft: DIGEST });
      h.say("saved", { left });
      expect(h.now).toBe("going_off");
      expect(h.orders()).toMatchObject([{ action: "stop", eraseOK: true, planHash: HASH, notAfter: h.t + DEFAULTS.powerOrderTtlMs }]);
    });

    it("files that wait on a disk that stays are named with off", () => {
      const h = new Hub(anew);
      h.stop();
      const left = { files: 1, bytes: 7, names: ["demo/a"], digest: DIGEST };
      h.say("saved", { left });
      h.say("off");
      h.close();
      expect(h.view()).toMatchObject({ state: "off", left });
      h.hello("boot-2");
      expect(h.view().left).toBeUndefined();
    });

    it.each(["reply", "saving"])("Start takes it back at %s", (step) => {
      const h = new Hub(anew);
      if (step === "reply") h.busy = [SESSION];
      h.stop();
      expect(h.now).toBe(step);
      expect(h.o.startNeedsUnlock(S)).toBe(false);
      expect(h.start()).toBeNull();
      expect(h.now).toBe("on");
      expect(h.steps().at(-1)).toBe("back");
      expect(h.orders()).toEqual([]);
      expect(h.o.startNeedsUnlock(S)).toBe(true);
      expect(h.o.nextDeadline()).toBeNull();
    });

    it.each(["reply", "saving"])("without a connection at %s it ends as unreachable", (step) => {
      const h = new Hub(anew);
      if (step === "reply") h.busy = [SESSION];
      h.stop();
      h.pass(60_000);
      if (step === "saving") h.say("saving", { left: { files: 1, bytes: 1 } });
      h.close();
      h.pass(WAIT - 1);
      expect(h.now).toBe(step);
      h.pass(1);
      expect(h.view()).toMatchObject({ state: "not_stopped", result: { class: "unreachable" } });
      // It learns that it may work again when it is back.
      expect(h.steps()).not.toContain("back");
      h.hello();
      expect(h.steps().at(-1)).toBe("back");
    });

    it("without a word while it saves it ends as unreachable", () => {
      const h = new Hub(anew);
      h.stop();
      h.pass(WAIT);
      expect(h.view().result).toEqual({ class: "unreachable", message: "" });
      expect(h.steps()).toEqual(["save", "back"]);
    });

    it("a hello with the same boot id sends the same step again", () => {
      const h = new Hub(anew);
      h.stop();
      h.close();
      h.pass(60_000);
      h.sent = [];
      h.hello();
      expect(h.steps()).toEqual(["save"]);
      expect(h.sent.at(-1)!.m).toMatchObject({ order: { orderId: h.orderId, step: "save" } });
      h.pass(WAIT - 1);
      expect(h.now).toBe("saving");
    });

    it("a runner that did not save saves again, and not for ever", () => {
      const h = goingOff(anew);
      h.say("not_saved");
      expect(h.now).toBe("saving");
      h.pass(WAIT - 1);
      h.say("saved");
      expect(h.now).toBe("going_off");
      h.pass(1);
      h.say("not_saved");
      expect(h.view()).toMatchObject({ state: "not_stopped", result: { class: "timeout" } });
    });

    it("a way that surely failed gives way to the next one, and the last one's class stays", () => {
      const h = goingOff(anew);
      h.laptops = [laptop(MAC), laptop(PC)];
      h.say("busy", { reasons: ["wake_off"] });
      expect(h.orders("stop").map((x) => x.to)).toEqual([MAC]);
      h.answer("not_signed_in");
      expect(h.orders("stop").map((x) => x.to)).toEqual([MAC, PC]);
      h.answer("not_allowed", "running", "No.");
      expect(h.view()).toMatchObject({ state: "not_stopped", result: { class: "not_allowed", message: "No." } });
      expect(h.steps()).toEqual(["save", "off", "back"]);
    });

    it.each([
      ["no_helper", "no_way"],
      ["refused", "not_allowed"],
      ["late", "timeout"],
    ] as const)("a helper that says %s ends its way", (word, cls) => {
      const h = goingOff(anew);
      h.laptops = [laptop(MAC, false)];
      h.say(word);
      // The laptop may wake in time.
      expect(h.now).toBe("going_off");
      h.pass(WAIT);
      expect(h.view()).toMatchObject({ state: "not_stopped", result: { class: cls } });
    });

    it("a laptop that wakes in time does it", () => {
      const h = goingOff(anew);
      h.laptops = [laptop(MAC, false)];
      h.say("no_helper");
      h.laptops = [laptop(MAC)];
      h.do((o) => o.computerAwake(MAC));
      expect(h.orders()).toMatchObject([{ action: "stop", to: MAC }]);
    });

    it("not off after the wait: not stopped with an open connection, off with a closed one", () => {
      const open = goingOff(anew);
      open.pass(WAIT);
      expect(open.view()).toMatchObject({ state: "not_stopped", result: { class: "timeout" } });
      const closed = goingOff(anew);
      closed.close();
      expect(closed.now).toBe("going_off");
      closed.pass(WAIT);
      expect(closed.now).toBe("off");
    });

    it("a late word that it goes off still counts, and one for another order does not", () => {
      const h = goingOff(anew);
      const id = h.orderId;
      h.pass(WAIT);
      expect(h.now).toBe("not_stopped");
      h.do((o) => o.offState(S, { orderId: "pwr_other", step: "off", state: "off" }));
      expect(h.now).toBe("not_stopped");
      h.do((o) => o.offState(S, { orderId: id, step: "off", state: "off" }));
      expect(h.now).toBe("going_off");
      h.close();
      expect(h.now).toBe("off");
    });

    it("Start while it goes off waits for off; a Stop takes it back; not_stopped drops it", () => {
      const h = goingOff(anew);
      expect(h.o.startNeedsUnlock(S)).toBe(true);
      h.start();
      expect(h.view().next).toBe("start");
      h.stop();
      expect(h.view().next).toBeUndefined();
      h.start();
      h.say("off");
      expect(h.orders()).toEqual([]);
      h.close();
      expect(h.now).toBe("starting");
      expect(h.orders()).toMatchObject([{ action: "start", to: MAC }]);
      const f = goingOff(anew);
      f.start();
      f.pass(WAIT);
      expect(f.view().next).toBeUndefined();
      expect(f.now).toBe("not_stopped");
      f.close();
      expect(f.orders()).toEqual([]);
    });

    it("another boot id while it goes off is on; the same one after off is not stopped", () => {
      const h = goingOff(anew);
      h.close();
      h.hello("boot-2");
      expect(h.now).toBe("on");
      const f = off(anew);
      f.hello("boot-1");
      expect(f.view()).toMatchObject({ state: "not_stopped", result: { class: "failed" } });
      expect(f.steps().at(-1)).toBe("back");
      const old = off(anew);
      old.hello(null);
      expect(old.now).toBe("on");
    });

    it("the step off goes out again to a runner that lost it", () => {
      const h = goingOff(anew);
      h.close();
      h.sent = [];
      h.hello();
      expect(h.steps()).toEqual(["off"]);
      expect(h.now).toBe("going_off");
    });

    it("a server that is removed ends its order", () => {
      const h = goingOff(anew);
      const id = h.orderId;
      h.do((o) => o.remove(S));
      expect(h.records.size).toBe(0);
      expect(h.o.nextDeadline()).toBeNull();
      h.do((o) => o.offState(S, { orderId: id, step: "off", state: "off" }));
      h.close();
      h.pass(3_600_000);
      expect(h.records.size).toBe(0);
    });

    it("a server at the provider: a laptop reads until it says stopped", () => {
      const h = goingOff(anew, report("aws"));
      h.answer("ok", "stopping");
      h.close();
      expect(h.now).toBe("going_off");
      h.pass(EVERY);
      expect(h.orders("read")).toHaveLength(1);
      h.answer("ok", "stopping");
      expect(h.now).toBe("going_off");
      h.pass(EVERY);
      expect(h.orders("read")).toHaveLength(2);
      h.answer("ok", "stopped");
      expect(h.now).toBe("off");
      expect(h.orders("stop")).toHaveLength(1);
      expect(h.o.nextDeadline()).toBeNull();
    });

    it("a read that says stopped counts once the connection is closed, and one that says running is not off", () => {
      const h = goingOff(anew, report("aws"));
      h.answer("ok", "stopping");
      h.pass(EVERY);
      h.answer("ok", "stopped");
      expect(h.now).toBe("going_off");
      h.close();
      expect(h.now).toBe("off");
      // A server that talks all the time is on, whatever a laptop says of it.
      const g = goingOff(anew, report("aws"));
      g.answer("already", "stopped");
      for (let i = 0; i < WAIT / EVERY && g.now === "going_off"; i++) {
        g.pass(EVERY);
        if (g.now === "going_off") g.answer("ok", "stopped");
      }
      expect(g.view()).toMatchObject({ state: "not_stopped", result: { class: "timeout" }, can: { stop: true } });
      const f = goingOff(anew, report("aws"));
      f.answer("timeout");
      f.close();
      for (let i = 0; i < WAIT / EVERY && f.now === "going_off"; i++) {
        f.pass(EVERY);
        if (f.now === "going_off") f.answer("ok", "running");
      }
      expect(f.view()).toMatchObject({ state: "not_stopped", result: { class: "timeout" } });
    });

    it("a stop that may have arrived is read, also after the next way surely failed", () => {
      const h = goingOff(anew, report("aws"));
      h.laptops = [laptop(MAC), laptop(PC)];
      h.answer("timeout");
      h.answer("not_allowed");
      h.close();
      expect(h.now).toBe("going_off");
      h.pass(EVERY);
      h.answer("ok", "stopped");
      expect(h.now).toBe("off");
      expect(h.orders("stop").map((x) => x.to)).toEqual([MAC, PC]);
    });

    it("a laptop that wakes reads what nobody could", () => {
      const h = goingOff(anew, report("aws"));
      h.answer("timeout");
      h.close();
      h.laptops = [laptop(MAC, false)];
      h.pass(2 * EVERY);
      expect(h.orders("read")).toEqual([]);
      h.laptops = [laptop(MAC)];
      h.do((o) => o.computerAwake(MAC));
      h.answer("ok", "stopped");
      expect(h.now).toBe("off");
    });

    it("off that only a closed connection showed is read later, and a Start that fails after it says that the server may run", () => {
      const h = goingOff(anew, report("aws"));
      h.close();
      h.pass(WAIT); // the order got no answer
      expect(h.now).toBe("off");
      h.pass(WAIT);
      h.answer("ok", "running");
      expect(h.view()).toMatchObject({ state: "not_stopped", result: { class: "timeout" }, can: { stop: true } });
      const f = goingOff(anew, report("aws"));
      f.close();
      f.pass(WAIT);
      f.start();
      f.answer("not_signed_in");
      expect(f.view()).toMatchObject({ state: "not_started", mayRun: true, can: { stop: true } });
    });

    it("off by the server's own word is read again while nobody can, but not for ever", () => {
      const h = goingOff(anew);
      h.say("off");
      h.close();
      for (let i = 1; i <= 3; i++) {
        h.pass(WAIT);
        expect(h.orders("read")).toHaveLength(i);
        h.answer("not_signed_in");
      }
      h.pass(24 * 3_600_000);
      expect(h.orders("read")).toHaveLength(3);
      expect(h.now).toBe("off");
      expect(h.o.nextDeadline()).toBeNull();
    });

    it("one last hello of a system that goes down is off again, and read", () => {
      const h = off(anew);
      h.hello();
      expect(h.now).toBe("not_stopped");
      h.close();
      expect(h.now).toBe("off");
      h.pass(WAIT);
      h.answer("ok", "stopped");
      expect(h.now).toBe("off");
      const stays = off(anew);
      stays.hello();
      stays.pass(WAIT);
      stays.close();
      expect(stays.now).toBe("not_stopped");
    });

    it.each([
      ["would_erase", ""],
      ["no_way", "its group at the provider would replace it"],
    ] as const)("a laptop that answers %s ends the stop, since the start key cannot see that", (cls, message) => {
      const h = goingOff(anew, report("aws"));
      h.key = readyKey("aws");
      h.answer(cls, "running", message);
      expect(h.view()).toMatchObject({ state: "not_stopped", result: { class: cls, message } });
      expect(h.runs).toEqual([]);
      expect(h.steps()).toEqual(["save", "back"]);
    });

    it("a line that drops for a moment takes no Stop away", () => {
      const drops = () => {
        const h = new Hub(anew);
        h.hello();
        h.close();
        h.graceUntil = h.t + DEFAULTS.wsCloseGraceMs;
        expect(h.view().can).toEqual({ start: false, stop: true, restart: false });
        expect(h.stop()).toBeNull();
        expect(h.now).toBe("reply");
        return h;
      };
      const h = drops();
      h.hello();
      expect(h.now).toBe("saving");
      const gone = drops();
      gone.pass(WAIT);
      expect(gone.view()).toMatchObject({ state: "not_stopped", result: { class: "unreachable" }, can: { start: true, stop: false } });
    });

    it("`back` goes out again at each hello, since the one before can have gone into a dead line", () => {
      const h = new Hub(anew);
      h.hello();
      h.hello();
      expect(h.backs()).toEqual([]); // it was never asked for anything
      h.stop();
      const { orderId } = h;
      h.start();
      h.hello();
      expect(h.backs()).toEqual([orderId, orderId]);
      const f = goingOff(anew);
      f.say("refused");
      f.answer("not_allowed");
      expect(f.now).toBe("not_stopped");
      f.hello();
      expect(f.backs()).toEqual([f.orderId, f.orderId]);
    });

    it("the programs that held a stop up give way to the server's next report", () => {
      const h = new Hub(anew);
      h.hello();
      h.stop();
      h.do((o) => o.offState(S, { orderId: h.orderId, step: "save", state: "busy", programs: [{ name: "train.py", since: 1 }] }));
      expect(h.view()).toMatchObject({ state: "not_stopped", result: { class: "busy" }, programs: [{ name: "train.py" }] });
      h.do((o) => o.reported(S));
      expect(h.view()).toMatchObject({ state: "not_stopped", result: { class: "busy" } });
      expect(h.view().programs).toBeUndefined();
      h.reports.set(S, report("gcp", { off: true, programs: [{ name: "postgres", since: 2 }] }));
      expect(h.view().programs).toEqual([{ name: "postgres", since: 2 }]);
    });

    it("somebody else than who was asked reads first", () => {
      const h = goingOff(anew, report("aws"));
      h.laptops = [laptop(MAC), laptop(PC)];
      h.answer("ok", "stopping");
      h.close();
      h.pass(EVERY);
      h.answer("not_signed_in");
      h.pass(EVERY);
      expect(h.orders("read").map((x) => x.to)).toEqual([PC, MAC]);
    });

    it("no session comes back while a stop is still on its way", () => {
      const h = goingOff(anew, report("aws"));
      h.laptops = [laptop(MAC), laptop(PC)];
      h.pass(202_000);
      h.answer("timeout");
      expect(h.orders("stop").map((x) => x.to)).toEqual([MAC, PC]);
      const { notAfter } = h.orders("stop")[1]!;
      h.pass(notAfter + LOST - DEFAULTS.powerOrderTtlMs - h.t - 1);
      expect(h.t - T0).toBeGreaterThan(WAIT);
      expect(h.now).toBe("going_off");
      expect(h.steps()).toEqual(["save"]);
      h.pass(1);
      expect(h.view()).toMatchObject({ state: "not_stopped", result: { class: "timeout" } });
      expect(h.steps()).toEqual(["save", "back"]);
    });

    it("without a laptop that is awake the closed connection counts", () => {
      const h = goingOff(anew, report("aws"));
      h.answer("ok", "stopping");
      h.laptops = [laptop(MAC, false)];
      h.close();
      expect(h.now).toBe("off");
    });

    it("Azure: stopped and billed is not off, and the stop goes out again", () => {
      const h = goingOff(anew, report("azure"));
      h.answer("ok", "stopping_billed");
      h.close();
      h.pass(EVERY);
      h.answer("ok", "stopped_billed");
      expect(h.now).toBe("going_off");
      expect(h.orders("stop")).toHaveLength(2);
      h.answer("ok", "stopping");
      h.pass(EVERY);
      h.answer("ok", "stopped");
      expect(h.now).toBe("off");
    });

    it("a provider that is still at work gets the same order again later", () => {
      const h = goingOff(anew, report("aws"));
      h.answer("busy");
      expect(h.orders("stop")).toHaveLength(1);
      h.pass(EVERY);
      expect(h.orders("stop")).toHaveLength(2);
      h.pass(WAIT);
      expect(h.now).toBe("not_stopped");
    });

    it("a server that is another one now is not stopped with the old yes", () => {
      const h = new Hub(anew);
      h.reports.set(S, report("aws"));
      h.stop();
      h.reports.set(S, { ...report("aws"), planHash: "b".repeat(64) });
      h.laptops = [laptop(MAC, true, "b".repeat(64))];
      h.say("saved");
      expect(h.view()).toMatchObject({ state: "not_stopped", result: { class: "not_adopted" } });
      expect(h.orders()).toEqual([]);
    });

    it("disks that a stop erases since the owner's tap end it", () => {
      const h = new Hub(anew);
      h.reports.set(S, report("aws"));
      h.stop();
      h.reports.set(S, report("aws", {}, "unknown"));
      h.say("saved");
      expect(h.view()).toMatchObject({ state: "not_stopped", result: { class: "would_erase" } });
    });

    it("refuses what cannot work", () => {
      const h = new Hub(anew);
      h.close();
      expect(h.stop()).toEqual({ code: "invalid_state", details: { state: "not_connected" } });
      h.hello();
      h.laptops = [];
      expect(h.stop()).toEqual({ code: "machine_always_on" });
      h.laptops = [laptop(MAC)];
      h.reports.set(S, { provider: "other", noPlan: "provider" });
      expect(h.stop()).toEqual({ code: "machine_always_on" });
      expect(h.start()).toEqual({ code: "machine_always_on" });
      h.reports.set(S, report("home"));
      expect(h.stop()).toEqual({ code: "machine_always_on" });
      h.reports.set(S, report("aws"));
      h.laptops = [laptop(MAC, false)];
      expect(h.stop()).toEqual({ code: "invalid_state", details: { state: "no_way" } });
      h.reports.clear();
      expect(h.stop()).toEqual({ code: "machine_always_on" });
      expect(h.o.view(S)).toBeNull();
      expect(h.sent).toEqual([]);
    });
  });

  describe("a start (power.md §12.2)", () => {
    it("two taps are one start, ok waits for the hello, and the boot id decides", () => {
      const h = off(anew);
      expect(h.start()).toBeNull();
      expect(h.start()).toBeNull();
      expect(h.now).toBe("starting");
      expect(h.o.mayGrant(S)).toBe(false);
      h.answer("ok", "starting");
      h.answer("ok", "starting");
      h.pass(60_000);
      expect(h.orders()).toHaveLength(1);
      h.hello("boot-2");
      expect(h.now).toBe("on");
      expect(h.o.nextDeadline()).toBeNull();
    });

    it("a way that surely failed gives way to the next, and the last one's words stay", () => {
      const h = off(anew);
      h.laptops = [laptop(MAC), laptop(PC)];
      h.start();
      h.answer("not_signed_in");
      expect(h.orders("start").map((x) => x.to)).toEqual([MAC, PC]);
      h.answer("no_capacity", "stopped", "No room.");
      expect(h.view()).toMatchObject({ state: "not_started", result: { class: "no_capacity", message: "No room." } });
      expect(h.start()).toBeNull();
      expect(h.now).toBe("starting");
    });

    it.each(["timeout", "unreachable", "no answer"] as const)("after %s nothing else is tried before a read says stopped", (how) => {
      const h = off(anew);
      h.laptops = [laptop(MAC), laptop(PC)];
      h.start();
      if (how === "no answer") h.pass(LOST);
      else h.answer(how);
      expect(h.orders("start")).toHaveLength(1);
      h.pass(EVERY);
      expect(h.orders("read")).toHaveLength(1);
      h.answer("ok", "stopping");
      h.pass(EVERY);
      expect(h.orders("start")).toHaveLength(1);
      h.answer("ok", "stopped");
      expect(h.orders("start").map((x) => x.to)).toEqual([MAC, PC]);
    });

    it("after a lost answer a read that says running ends the search", () => {
      const h = off(anew);
      h.start();
      h.answer("timeout");
      h.pass(EVERY);
      h.answer("ok", "running");
      h.pass(5 * EVERY);
      expect(h.orders()).toHaveLength(2);
      h.hello("boot-2");
      expect(h.now).toBe("on");
    });

    it("after ok the state is read now and then, and a server that is stopped again leads to the next way", () => {
      const h = off(anew);
      h.start();
      h.answer("ok", "starting");
      h.laptops = [laptop(MAC), laptop(PC)];
      h.pass(WAIT);
      expect(h.orders("read")).toMatchObject([{ to: PC }]);
      h.answer("ok", "running");
      h.pass(WAIT - 1);
      expect(h.orders("read")).toHaveLength(1);
      h.pass(1);
      h.answer("ok", "stopped");
      expect(h.orders("start").map((x) => x.to)).toEqual([MAC, PC]);
      h.answer("no_capacity");
      expect(h.view()).toMatchObject({ state: "not_started", result: { class: "no_capacity" }, can: { start: true, stop: false } });
      // Without another way it did not work: `timeout` is only for one that may run.
      const one = off(anew);
      one.start();
      one.answer("ok", "starting");
      one.pass(WAIT);
      one.answer("ok", "stopped");
      expect(one.view()).toMatchObject({ state: "not_started", result: { class: "failed" }, can: { start: true, stop: false } });
      // Nobody was awake at that time.
      const f = off(anew);
      f.start();
      f.answer("ok", "starting");
      f.laptops = [laptop(MAC, false)];
      f.pass(WAIT + 1);
      expect(f.orders("read")).toEqual([]);
      f.laptops = [laptop(MAC)];
      f.do((o) => o.computerAwake(MAC));
      expect(f.orders("read")).toHaveLength(1);
    });

    it("an answer that comes after its time still counts", () => {
      const h = off(anew);
      h.start();
      const order = h.orders("start")[0]!;
      h.pass(LOST);
      h.do((o) => o.result(MAC, { orderId: order.orderId, result: result("start", "no_capacity", "stopped") }));
      expect(h.view()).toMatchObject({ state: "not_started", result: { class: "no_capacity" } });
    });

    it("a server on its way down answers already, and starts once it is stopped", () => {
      const h = off(anew);
      h.start();
      h.answer("already", "running");
      h.pass(EVERY);
      h.answer("ok", "running");
      h.pass(EVERY);
      expect(h.orders("start")).toHaveLength(1);
      h.answer("ok", "stopped");
      expect(h.orders("start")).toHaveLength(2);
    });

    it("no hello: not started with the provider's word or timeout, and a late hello is on", () => {
      const h = off(anew);
      h.start();
      h.answer("ok", "starting");
      h.pass(DEFAULTS.powerStartMaxMs - 1);
      expect(h.now).toBe("starting");
      h.pass(1);
      expect(h.view()).toMatchObject({ state: "not_started", result: { class: "timeout" } });
      expect(h.o.nextDeadline()).toBeNull();
      h.hello("boot-2");
      expect(h.now).toBe("on");
    });

    it("a server that may run without its hello can be stopped, and one that did not start is off", () => {
      const h = off(anew, report("aws"));
      const before = h.orders("stop").length;
      h.start();
      h.answer("ok", "starting");
      h.laptops = [laptop(MAC, false)];
      h.pass(DEFAULTS.powerStartMaxMs);
      expect(h.view()).toMatchObject({ state: "not_started", asleep: true, can: { start: false, stop: false } });
      h.key = readyKey("aws");
      expect(h.view().can).toMatchObject({ start: true, stop: true });
      h.laptops = [laptop(MAC)];
      expect(h.stop()).toBeNull();
      expect(h.now).toBe("going_off");
      expect(h.orders("stop")).toHaveLength(before + 1);
      const f = off(anew);
      f.start();
      f.answer("no_capacity");
      expect(f.view()).toMatchObject({ state: "not_started", can: { start: true, stop: false } });
      expect(f.stop()).toBeNull();
      expect(f.now).toBe("off");
      expect(f.orders("stop")).toEqual([]);
    });

    it("a Start that may have worked is not forgotten by the next one that fails", () => {
      const twice = (state: ServerState) => {
        const h = off(anew, report("aws"));
        h.start();
        h.answer("timeout");
        h.pass(DEFAULTS.powerStartMaxMs);
        expect(h.view()).toMatchObject({ state: "not_started", mayRun: true, can: { stop: true } });
        h.start();
        h.answer("no_capacity", state);
        expect(h.view()).toMatchObject({ state: "not_started", result: { class: "no_capacity" } });
        const before = h.orders("stop").length;
        expect(h.stop()).toBeNull();
        return { h, stops: h.orders("stop").length - before };
      };
      const unknown = twice("unknown");
      expect(unknown).toMatchObject({ stops: 1, h: { now: "going_off" } });
      // The laptop looked at the server before it was refused.
      const stopped = twice("stopped");
      expect(stopped).toMatchObject({ stops: 0, h: { now: "off" } });
    });

    it("`already`, and a server that did not stop, may run too", () => {
      const h = off(anew, report("aws"));
      h.start();
      h.answer("already", "running");
      h.pass(DEFAULTS.powerStartMaxMs);
      expect(h.view()).toMatchObject({ state: "not_started", mayRun: true, can: { stop: true } });
      h.stop();
      h.answer("not_allowed", "running");
      expect(h.now).toBe("not_stopped");
      h.start();
      h.answer("not_signed_in");
      expect(h.view()).toMatchObject({ state: "not_started", mayRun: true, can: { stop: true } });
      // One that was only not connected can hold work, so there is no Stop without its hello.
      const lost = new Hub(anew);
      lost.hello();
      lost.close();
      lost.start();
      lost.answer("not_signed_in");
      expect(lost.view()).toMatchObject({ state: "not_started", mayRun: true, can: { stop: false } });
    });

    it("nobody says that it may run once the provider was seen to have it off", () => {
      const refused = (c: PowerClass, state: ServerState) => {
        const h = new Hub(anew); // it only lost its connection, as the hub sees it
        h.hello();
        h.close();
        h.start();
        h.answer(c, state);
        return h;
      };
      for (const h of [refused("not_allowed", "stopped"), refused("not_found", "gone")]) {
        expect(h.now).toBe("not_started");
        expect(h.view().mayRun).toBeUndefined();
      }
      const read = refused("timeout", "unknown");
      expect(read.now).toBe("starting");
      read.pass(DEFAULTS.powerReadEveryMs);
      read.answer("ok", "stopped");
      read.pass(DEFAULTS.powerStartMaxMs);
      expect(read.now).toBe("not_started");
      expect(read.view().mayRun).toBeUndefined();
      // One that says `hello` after its Off, still in the boot of before, was never off.
      const back = off(anew, report("aws"));
      back.start();
      back.hello("boot-1");
      back.close();
      back.answer("not_signed_in");
      expect(back.view()).toMatchObject({ state: "not_started", mayRun: true, can: { stop: false } });
    });

    it("a server that was never off saves before a Stop, also when it was taken for off", () => {
      const h = goingOff(anew, report("aws"));
      h.close();
      h.pass(WAIT);
      expect(h.now).toBe("off");
      h.start();
      h.hello(); // with the boot of before
      expect(h.now).toBe("starting");
      h.answer("already", "running");
      const before = h.orders("stop").length;
      h.stop();
      h.pass(WAIT);
      expect(h.now).toBe("saving");
      expect(h.orders("stop")).toHaveLength(before);
    });

    it("a Stop meanwhile outlives the laptops that sleep", () => {
      const begin = (): [Hub, number] => {
        const h = off(anew, report("aws"));
        const before = h.orders("stop").length;
        h.start();
        h.answer("ok", "starting");
        h.laptops = [laptop(MAC, false)];
        expect(h.stop()).toBeNull();
        expect(h.view()).toMatchObject({ state: "starting", next: "stop" });
        return [h, before];
      };
      const [h, before] = begin();
      h.pass(60_000);
      h.laptops = [laptop(MAC)];
      h.do((o) => o.computerAwake(MAC));
      expect(h.now).toBe("going_off");
      expect(h.orders("stop")).toHaveLength(before + 1);
      // Nobody wakes until the end of the start, and then one does.
      const [f] = begin();
      f.pass(DEFAULTS.powerStartMaxMs);
      expect(f.now).toBe("going_off");
      f.laptops = [laptop(MAC)];
      f.do((o) => o.computerAwake(MAC));
      expect(f.orders("stop")).toHaveLength(before + 1);
      // Or nobody at all: he sees that it is not stopped.
      const [g] = begin();
      g.pass(DEFAULTS.powerStartMaxMs + WAIT);
      expect(g.view()).toMatchObject({ state: "not_stopped", result: { class: "no_way" } });
      // A server that may have been at work all the time is not cut off.
      const w = new Hub(anew);
      w.reports.set(S, report("aws"));
      w.close();
      w.start();
      w.stop();
      w.answer("already", "running");
      for (let i = 0; i < DEFAULTS.powerStartMaxMs / EVERY && w.now === "starting"; i++) {
        w.pass(EVERY);
        if (w.now === "starting") w.answer("ok", "running");
      }
      expect(w.view()).toMatchObject({ state: "not_stopped", result: { class: "unreachable" } });
      expect(w.orders("stop")).toEqual([]);
    });

    it("the boot of before keeps it starting, and it is on when the server stays", () => {
      const h = off(anew);
      h.start();
      h.answer("already", "running");
      h.hello("boot-1");
      expect(h.now).toBe("starting");
      h.close();
      h.hello("boot-1");
      while (h.now === "starting" && h.t < T0 + 3_600_000) {
        h.pass(EVERY);
        if (h.now === "starting") h.answer("ok", "running");
      }
      expect(h.now).toBe("on");
      expect(h.orders("start")).toHaveLength(1);
    });

    it("a Stop meanwhile waits for the answer, then stops without saving; a Start takes it back", () => {
      const h = off(anew, report("aws"));
      const before = h.orders("stop").length;
      h.start();
      expect(h.stop({ now: true, endPrograms: true })).toBeNull();
      expect(h.view().next).toBe("stop");
      expect(h.o.startNeedsUnlock(S)).toBe(false);
      h.start();
      expect(h.view().next).toBeUndefined();
      h.stop();
      expect(JSON.parse(h.records.get(S)!).power.yes).toEqual({});
      expect(h.orders("stop")).toHaveLength(before);
      h.answer("ok", "starting");
      expect(h.now).toBe("going_off");
      expect(h.orders("stop")).toHaveLength(before + 1);
      expect(h.steps().filter((s) => s === "save")).toHaveLength(1);
      h.answer("ok", "stopping");
      h.pass(EVERY);
      h.answer("ok", "stopped");
      expect(h.now).toBe("off");
      expect(h.orders("start")).toHaveLength(1);
    });

    it("a server that came up before the stop reached it saves first, and one that did not can be asked again", () => {
      const h = off(anew, report("aws"));
      h.start();
      h.answer("ok", "starting");
      h.stop();
      h.hello("boot-2");
      expect(h.now).toBe("going_off");
      h.answer("not_signed_in");
      expect(h.now).toBe("saving");
      h.say("saved");
      expect(h.orders("stop")).toHaveLength(3);
      const f = off(anew, report("aws"));
      f.start();
      f.stop();
      f.answer("ok", "starting");
      f.answer("not_signed_in");
      expect(f.view()).toMatchObject({ state: "not_stopped", can: { stop: true } });
      f.stop();
      expect(f.now).toBe("going_off");
      f.answer("not_signed_in");
      f.hello("boot-2");
      f.close();
      expect(f.view().can.stop).toBe(false);
      expect(f.stop()).toEqual({ code: "invalid_state", details: { state: "not_connected" } });
    });

    it("a Stop at home waits for the hello and saves like any other", () => {
      const h = off(anew, report("home", { off: true }));
      h.start();
      h.stop();
      h.answer("ok");
      expect(h.now).toBe("starting");
      h.hello("boot-2");
      expect(h.now).toBe("saving");
      expect(h.view().next).toBeUndefined();
    });

    it("a Stop never cuts a server off that may have been at work all the time", () => {
      const h = new Hub(anew);
      h.reports.set(S, report("aws"));
      h.hello();
      h.close();
      expect(h.start()).toBeNull();
      expect(h.stop()).toBeNull();
      h.answer("already", "running");
      expect(h.now).toBe("starting");
      expect(h.orders("stop")).toEqual([]);
      h.hello();
      expect(h.now).toBe("saving");
    });

    it("no other way is tried after a Stop", () => {
      const h = off(anew);
      h.laptops = [laptop(MAC), laptop(PC)];
      h.start();
      h.stop();
      h.answer("not_allowed");
      expect(h.now).toBe("going_off");
      expect(h.orders("start")).toHaveLength(1);
    });

    it("a server that is on needs no start, and one without a way that works now says so", () => {
      const h = new Hub(anew);
      expect(h.start()).toBeNull();
      expect(h.sent).toEqual([]);
      h.close();
      h.laptops = [laptop(MAC, false)];
      expect(h.start()).toEqual({ code: "invalid_state", details: { state: "no_way" } });
      expect(h.view()).toMatchObject({ asleep: true, can: { start: false } });
    });

    it("at home a laptop on another network leads to the next one", () => {
      const h = off(anew, report("home", { off: true }));
      h.laptops = [laptop(MAC), laptop(PC)];
      h.start();
      h.answer("unreachable");
      expect(h.orders("start").map((x) => x.to)).toEqual([MAC, PC]);
    });
  });

  describe("a restart (power.md §12.3)", () => {
    const begin = () => {
      const h = new Hub(anew);
      h.reports.set(S, { provider: "other", noPlan: "provider", restart: true });
      h.hello();
      expect(h.do((o) => o.restart(S, {}))).toBeNull();
      expect(h.sent[0]!.m).toMatchObject({ order: { step: "save", leftOK: "any" } });
      h.say("saved");
      expect(h.steps()).toEqual(["save", "restart"]);
      return h;
    };
    it("saves, restarts without a plan, and is on with another boot id", () => {
      const h = begin();
      expect(h.view()).toMatchObject({ state: "stopping", restarting: true });
      h.say("restarting");
      h.close();
      expect(h.view()).toMatchObject({ state: "starting", restarting: true });
      h.hello("boot-1");
      expect(h.now).toBe("starting");
      h.close();
      h.hello("boot-2");
      expect(h.now).toBe("on");
      expect(h.view().restarting).toBeUndefined();
      expect(h.orders()).toEqual([]);
    });
    it("has no other way and an end", () => {
      const h = begin();
      h.say("refused");
      expect(h.view()).toMatchObject({ state: "not_stopped", result: { class: "not_allowed" } });
      const f = begin();
      f.say("restarting");
      f.close();
      f.pass(DEFAULTS.powerStartMaxMs);
      expect(f.now).toBe("not_started");
      const g = begin();
      g.say("restarting");
      g.close();
      g.hello("boot-1");
      g.pass(WAIT);
      expect(g.view()).toMatchObject({ state: "not_stopped", result: { class: "timeout" } });
    });
    it("a Stop after it stops the server that comes back", () => {
      const h = begin();
      h.reports.set(S, report("gcp", { off: true, restart: true }));
      expect(h.do((o) => o.restart(S, {}))).toBeNull();
      expect(h.stop()).toBeNull();
      h.say("restarting");
      h.close();
      expect(h.view()).toMatchObject({ state: "starting", next: "stop" });
      h.hello("boot-2");
      expect(h.now).toBe("saving");
      expect(h.do((o) => o.restart(S, {}))).toEqual({ code: "invalid_state", details: { state: "stopping" } });
    });
    it("needs a helper that may", () => {
      const h = new Hub(anew);
      expect(h.do((o) => o.restart(S, {}))).toEqual({ code: "machine_always_on" });
    });

    describe("for the driver of a new server's graphics card", () => {
      const card = (more: Partial<GpuReport> = {}): GpuReport => ({ state: "restart", restart: "now", maker: "nvidia", card: "NVIDIA L4", count: 1, line: "Lunafold can restart it now.", at: T0, ...more });
      /** The server's report, as the router has stored it. */
      const says = (h: Hub, gpu: GpuReport | null, more: Partial<PowerReport> = {}) => {
        h.gpu = gpu;
        h.reports.set(S, { provider: "other", noPlan: "provider", restart: true, ...more });
        h.do((o) => o.reported(S));
      };
      const server = () => {
        const h = new Hub(anew);
        h.hello();
        return h;
      };
      const last = (h: Hub) => (h.sent.at(-1)!.m as { order: object }).order;

      it("comes by itself, and once", () => {
        const h = server();
        says(h, card({ state: "setting_up", restart: undefined }));
        expect(h.now).toBe("on");
        says(h, card());
        expect(h.view()).toMatchObject({ state: "stopping", step: "saving", restarting: true });
        says(h, card());
        h.say("saved");
        expect(h.steps()).toEqual(["save", "restart"]);
        expect(last(h)).toMatchObject({ step: "restart", idle: true, notAfter: h.t + WAIT });
        h.say("restarting");
        h.close();
        h.hello("boot-2");
        says(h, card()); // it came late
        expect(h.now).toBe("on");
        says(h, card({ at: T0 + 1 }));
        expect(h.now).toBe("saving");
      });
      it("not for the owner's restart, without a helper that may, or while it is not on", () => {
        const h = server();
        says(h, card({ restart: "owner" }));
        says(h, card(), { restart: undefined });
        expect(h.now).toBe("on");
        h.reports.set(S, report("gcp", { off: true, restart: true }));
        h.stop();
        says(h, card(), report("gcp", { off: true, restart: true }));
        h.say("saved");
        expect(h.steps()).toEqual(["save", "off"]);
      });
      it("waits for a reply, and ends no program", () => {
        const h = server();
        const programs = [{ name: "python3 train.py", since: T0 }];
        says(h, card(), { programs });
        expect(h.now).toBe("on");
        h.busy = [SESSION];
        says(h, card());
        expect(h.now).toBe("reply");
        h.busy = [];
        h.do((o) => o.idle(S));
        expect(h.now).toBe("saving");
        h.say("busy", { step: "save", programs }); // it began since the report
        expect(h.view()).toMatchObject({ state: "on" });
        says(h, card(), { programs });
        expect(h.now).toBe("on");
        says(h, card());
        expect(h.now).toBe("saving");
      });
      it.each([
        ["the card's unit says no", (h: Hub) => h.say("busy", { reasons: ["check_failed"] })],
        ["the helper does not answer", (h: Hub) => h.say("no_helper")],
        ["the server falls silent", (h: Hub) => (h.close(), h.hello("boot-1"), h.say("late"))],
      ])("nobody hears that it did not come: %s", (_why, no) => {
        const h = server();
        says(h, card());
        h.say("saved");
        no(h);
        expect(h.view()).toMatchObject({ state: "on" });
        expect(h.view().result).toBeUndefined();
        expect(h.backs().length).toBeGreaterThan(0);
        says(h, card());
        expect(h.now).toBe("on");
      });
      it("a server that does not come back is one that did not start", () => {
        const h = server();
        says(h, card());
        h.say("saved");
        h.say("restarting");
        h.close();
        h.pass(DEFAULTS.powerStartMaxMs);
        expect(h.view()).toMatchObject({ state: "not_started", result: { class: "timeout" } });
      });
      it("a tap meanwhile makes it the owner's", () => {
        const h = server();
        says(h, card());
        expect(h.do((o) => o.restart(S, {}))).toBeNull();
        h.say("saved");
        expect(last(h)).not.toHaveProperty("idle");
        h.say("busy", { reasons: ["check_failed"] });
        expect(h.view()).toMatchObject({ state: "not_stopped", result: { class: "busy" } });
      });
      it("nobody restarts into a kernel that is not whole", () => {
        const h = server();
        says(h, card({ restart: "owner" }));
        expect(h.view().can.restart).toBe(true);
        expect(h.do((o) => o.restart(S, {}))).toBeNull();
        h.say("saved");
        h.say("busy", { reasons: ["next_kernel"] }); // since its last report
        expect(h.view()).toMatchObject({ state: "on" });
        says(h, card({ state: "unavailable", reason: "next_kernel_incomplete", restart: undefined }));
        expect(h.view().can.restart).toBe(false);
        expect(h.do((o) => o.restart(S, {}))).toEqual({ code: "invalid_state", details: { state: "next_kernel_incomplete" } });
        says(h, card({ state: "unavailable", reason: "driver_broken", restart: undefined }));
        expect(h.view().can.restart).toBe(true);
      });
    });
  });

  describe("a laptop's own token (power.md §11.2, §12.1)", () => {
    it("reaches the helper and that laptop, never another one or the key", () => {
      const h = new Hub(anew);
      h.reports.set(S, report("azure"));
      h.laptops = [laptop(MAC), laptop(PC)];
      h.key = readyKey("azure");
      h.stop({}, PC);
      h.say("saved");
      expect(h.orders().map((x) => x.to)).toEqual([PC]);
      h.answer("not_allowed");
      expect(h.now).toBe("not_stopped");
      h.close();
      h.start(PC);
      h.answer("not_allowed");
      expect(h.now).toBe("not_started");
      expect(h.orders().map((x) => x.to)).toEqual([PC, PC]);
      expect(h.runs).toEqual([]);
      const stranger = "dev_01m3f0e8y8fyaaajtar921sh03";
      expect(h.start(stranger)).toEqual({ code: "invalid_state", details: { state: "no_way" } });
      expect(h.stop({}, stranger)).toEqual({ code: "invalid_state", details: { state: "no_way" } });
    });
    it("the owner's own tap opens every way", () => {
      const h = new Hub(anew);
      h.reports.set(S, report("aws"));
      h.laptops = [laptop(MAC), laptop(PC)];
      h.stop({}, PC);
      h.stop();
      h.say("saved");
      expect(h.orders().map((x) => x.to)).toEqual([MAC]);
      // That laptop said `ok` to its own start and did nothing.
      const f = off(anew, report("aws"));
      f.laptops = [laptop(MAC), laptop(PC)];
      f.start(PC);
      f.answer("ok", "starting");
      const before = f.orders().length;
      f.start(PC);
      expect(f.orders()).toHaveLength(before);
      f.start();
      expect(f.orders().at(-1)).toMatchObject({ action: "read", to: MAC });
      f.answer("ok", "stopped");
      expect(f.orders().at(-1)).toMatchObject({ action: "start", to: MAC });
    });
  });

  it("each answer doubled, and one from a laptop that was not asked, changes nothing more", () => {
    const h = goingOff(anew, report("aws"));
    const order = h.orders("stop")[0]!;
    const before = h.records.get(S);
    h.do((o) => o.result(PC, { orderId: order.orderId, result: result("stop", "ok", "stopped") }));
    h.do((o) => o.result(MAC, { orderId: "pwr_other", result: result("stop", "ok", "stopped") }));
    expect(h.records.get(S)).toBe(before);
    h.say("saved");
    h.say("saving", { left: { files: 9, bytes: 9 } });
    expect(h.records.get(S)).toBe(before);
    h.answer("ok", "stopping");
    h.close();
    h.pass(EVERY);
    h.answer("ok", "stopped");
    const done = h.records.get(S);
    h.answer("ok", "running");
    h.do((o) => o.result(MAC, { orderId: order.orderId, result: result("stop", "failed", "running") }));
    expect(h.records.get(S)).toBe(done);
  });
});

describe("the start key's calls", () => {
  const withKey = (provider: "aws" | "azure"): Hub => {
    const h = new Hub();
    h.reports.set(S, report(provider));
    h.laptops = [];
    h.key = readyKey(provider);
    h.hello();
    h.stop();
    h.say("saved");
    return h;
  };
  it("AWS: nobody can read, so the closed connection counts", async () => {
    const h = withKey("aws");
    expect(h.runs.map((r) => [r.action, r.eraseOK])).toEqual([["stop", false]]);
    await h.runs[0]!.done("ok", "stopping");
    expect(h.now).toBe("going_off");
    h.close();
    expect(h.now).toBe("off");
    h.start();
    await h.runs[1]!.done("busy");
    h.pass(EVERY);
    expect(h.runs.map((r) => r.action)).toEqual(["stop", "start", "start"]);
    await h.runs[2]!.done("unreachable");
    h.pass(DEFAULTS.powerStartMaxMs);
    expect(h.runs).toHaveLength(3);
    expect(h.view()).toMatchObject({ state: "not_started", result: { class: "unreachable" } });
  });
  it("Azure: the key reads until stopped", async () => {
    const h = withKey("azure");
    await h.runs[0]!.done("ok", "stopping");
    h.close();
    expect(h.now).toBe("going_off");
    h.pass(EVERY);
    await h.runs[1]!.done("ok", "stopped_billed");
    expect(h.runs.map((r) => r.action)).toEqual(["stop", "read", "stop"]);
    await h.runs[2]!.done("already", "stopping");
    h.pass(EVERY);
    await h.runs[3]!.done("ok", "stopped");
    expect(h.now).toBe("off");
  });
  it("a call that ended with the router: a read first at Azure, the hello at AWS", async () => {
    const azure = withKey("azure");
    await azure.runs[0]!.done("ok", "stopping");
    azure.close();
    azure.pass(EVERY);
    await azure.runs[1]!.done("ok", "stopped");
    azure.start();
    azure.restart();
    await azure.runs[2]!.done("ok");
    azure.do((o) => o.tick());
    azure.pass(EVERY);
    expect(azure.runs.map((r) => r.action)).toEqual(["stop", "read", "start", "read"]);
    const aws = withKey("aws");
    await aws.runs[0]!.done("ok");
    aws.close();
    aws.start();
    aws.restart();
    aws.do((o) => o.tick());
    aws.pass(5 * EVERY);
    expect(aws.runs.map((r) => r.action)).toEqual(["stop", "start"]);
    aws.hello("boot-2");
    expect(aws.now).toBe("on");
  });
  it("a call that throws is no answer, and a key for another server is no way", async () => {
    const h = withKey("aws");
    await h.runs[0]!.fail();
    h.pass(WAIT);
    expect(h.view()).toMatchObject({ state: "not_stopped", result: { class: "timeout" } });
    h.key = { ...h.key, id: "i-0123456789abcdef1" };
    expect(h.stop()).toEqual({ code: "machine_always_on" });
  });
});

describe("the owner's yes to a start key (power.md §8.6)", () => {
  const hub = (provider: "aws" | "azure" = "aws"): Hub => {
    const h = new Hub();
    h.reports.set(S, report(provider));
    h.laptops = [laptop(MAC), laptop(PC)];
    h.hello();
    return h;
  };
  const keyOrders = (h: Hub) => h.sent.flatMap((s) => (s.m.type === "machine.key" ? [{ to: s.to, ...s.m.order }] : []));
  const body = (h: Hub, more = {}) => ({ orderId: keyOrders(h).at(-1)!.orderId, provider: "aws", id: IDS.aws!, ...more });

  it("one permit fits one laptop, plan and order, once, for its time", () => {
    const h = hub();
    expect(h.view().keyOffer).toBe(true);
    expect(h.o.offerKey(S, PC)).toBeNull();
    expect(h.o.offerKey(S, null)).toBeNull();
    expect(keyOrders(h)).toEqual([{ to: PC, orderId: expect.stringMatching(/^pwr_/), machineId: S, planHash: HASH, action: "make", notAfter: T0 + DEFAULTS.startKeyTapMs }]);
    expect(h.view().keyOffer).toBeUndefined();
    const b = body(h);
    h.restart();
    expect(h.o.permit(S, PC, b)).toBe(true);
    expect(h.o.permit(S, MAC, b)).toBe(false);
    expect(h.o.permit(MAC, PC, b)).toBe(false);
    expect(h.o.permit(S, PC, { ...b, orderId: undefined })).toBe(false);
    expect(h.o.permit(S, PC, { ...b, orderId: "pwr_other" })).toBe(false);
    expect(h.o.permit(S, PC, { ...b, id: "i-0123456789abcdef1" })).toBe(false);
    expect(h.o.permit(S, PC, { ...b, provider: "azure" })).toBe(false);
    h.t += DEFAULTS.startKeyTapMs - 1;
    expect(h.o.permit(S, PC, b)).toBe(true);
    h.t += 1;
    expect(h.o.permit(S, PC, b)).toBe(false);
    h.pass(0);
    expect(h.view()).toMatchObject({ keyOffer: true, keyError: { class: "timeout" } });
    h.o.offerKey(S, null);
    const c = body(h);
    h.o.keyStored(S);
    expect(h.o.permit(S, MAC, c)).toBe(false);
    expect(h.view().keyError).toBeUndefined();
  });

  it("an old key that stayed at the provider is not forgotten", () => {
    const h = hub();
    h.o.offerKey(S, MAC);
    h.key = readyKey("aws");
    h.o.keyStored(S);
    const made = keyOrders(h)[0]!;
    h.o.keyResult(MAC, { orderId: made.orderId, machineId: S, action: "make", class: "timeout", message: "" });
    expect(h.view().keyError).toBeUndefined();
    // Making a key deletes the old ones, so the first yes covers another try, once a day.
    h.o.computerAwake(MAC);
    h.o.keyStored(S);
    h.pass(DEFAULTS.startKeyTapMs);
    h.o.computerAwake(MAC);
    expect(keyOrders(h).map((k) => k.action)).toEqual(["make", "make"]);
    h.t += DEFAULTS.startKeyCheckMs;
    h.o.computerAwake(MAC);
    h.o.keyStored(S);
    h.o.keyResult(MAC, { orderId: keyOrders(h)[2]!.orderId, machineId: S, action: "make", class: "ok", message: "" });
    h.t += DEFAULTS.startKeyCheckMs;
    h.o.computerAwake(MAC);
    expect(keyOrders(h)).toHaveLength(3);
  });

  it("a laptop that still deletes a key makes the new one too", () => {
    const h = hub();
    h.laptops = [laptop(MAC, false), laptop(PC)];
    h.o.keyForgotten(S, HASH);
    h.laptops = [laptop(MAC), laptop(PC)];
    h.o.offerKey(S, MAC);
    expect(keyOrders(h).map((k) => [k.to, k.action])).toEqual([[PC, "remove"], [PC, "make"]]);
  });

  it("a removed server is named to each laptop that adopted it, once its key is gone", () => {
    const h = hub();
    expect(h.o.removed(MAC)).toEqual([]);
    h.o.keyForgotten(S, HASH);
    h.o.remove(S);
    h.reports.clear();
    expect(h.o.removed(MAC)).toEqual([]);
    h.o.keyResult(MAC, { orderId: keyOrders(h)[0]!.orderId, machineId: S, action: "remove", class: "ok", message: "" });
    expect(h.o.removed(MAC)).toEqual([S]);
    expect(h.o.removed(PC)).toEqual([S]);
    expect(h.o.removed(S)).toEqual([]);
  });

  it("another plan since the yes takes it back", () => {
    const h = hub();
    h.o.offerKey(S, MAC);
    h.reports.set(S, { ...report("aws"), planHash: "b".repeat(64) });
    expect(h.o.permit(S, MAC, body(h))).toBe(false);
  });

  it("a key that could not be made is offered again with the reason", () => {
    const h = hub();
    h.o.offerKey(S, MAC);
    const { orderId } = keyOrders(h)[0]!;
    h.o.keyResult(PC, { orderId, machineId: S, action: "make", class: "ok", message: "" });
    expect(h.view().keyOffer).toBeUndefined();
    h.o.keyResult(MAC, { orderId, machineId: S, action: "make", class: "not_allowed", message: "No." });
    expect(h.view()).toMatchObject({ keyOffer: true, keyError: { class: "not_allowed", message: "No." } });
  });

  it("refuses without a provider, a secret or a laptop", () => {
    const h = hub();
    h.laptops = [laptop(MAC, false)];
    expect(h.o.offerKey(S, null)).toEqual({ code: "invalid_state", details: { state: "no_laptop" } });
    h.laptops = [laptop(MAC)];
    h.deaf.add(MAC);
    expect(h.o.offerKey(S, null)).toEqual({ code: "invalid_state", details: { state: "no_laptop" } });
    h.rights = false;
    expect(h.o.offerKey(S, null)).toEqual({ code: "start_key_unavailable" });
    h.rights = true;
    h.reports.set(S, report("hetzner"));
    expect(h.o.offerKey(S, null)).toEqual({ code: "start_key_unavailable" });
    expect(h.view().keyOffer).toBeUndefined();
  });

  it("renews a key by itself before it ends, at most once a day", () => {
    const h = hub("azure");
    h.key = readyKey("azure", { endsAt: T0 + DEFAULTS.startKeyRenewMs + 1 });
    h.o.computerAwake(MAC);
    expect(keyOrders(h)).toEqual([]);
    h.t += 1;
    h.o.computerAwake(MAC);
    h.o.computerAwake(PC);
    expect(keyOrders(h)).toHaveLength(1);
    const { orderId, to } = keyOrders(h)[0]!;
    h.o.keyResult(to, { orderId, machineId: S, action: "make", class: "failed", message: "" });
    expect(h.view().keyError).toBeUndefined();
    h.o.tick();
    expect(keyOrders(h)).toHaveLength(1);
    h.t += DEFAULTS.startKeyCheckMs;
    h.o.tick();
    expect(keyOrders(h)).toHaveLength(2);
  });

  it("a key that is forgotten takes the open yes to one with it", () => {
    const h = hub();
    h.o.offerKey(S, null);
    const { orderId } = keyOrders(h)[0]!;
    expect(h.o.permit(S, MAC, { orderId, provider: "aws", id: IDS.aws })).toBe(true);
    h.o.keyForgotten(S);
    expect(h.o.permit(S, MAC, { orderId, provider: "aws", id: IDS.aws })).toBe(false);
    expect(keyOrders(h)).toHaveLength(1);
    expect(h.o.nextDeadline()).toBeNull();
  });

  it("a forgotten key is deleted by the next awake laptop, also of a removed machine, and never beside a new one", () => {
    const h = hub();
    h.laptops = [laptop(MAC, false)];
    h.o.keyForgotten(S, HASH);
    h.o.remove(S);
    h.reports.clear();
    h.restart();
    h.laptops = [laptop(MAC)];
    h.o.computerAwake(MAC);
    h.o.computerAwake(MAC);
    expect(keyOrders(h)).toMatchObject([{ to: MAC, action: "remove", planHash: HASH, notAfter: T0 + DEFAULTS.powerOrderTtlMs }]);
    const first = keyOrders(h)[0]!.orderId;
    h.o.keyResult(MAC, { orderId: first, machineId: S, action: "remove", class: "not_signed_in", message: "" });
    h.o.computerAwake(MAC);
    expect(keyOrders(h)).toHaveLength(2);
    h.o.keyResult(MAC, { orderId: keyOrders(h)[1]!.orderId, machineId: S, action: "remove", class: "not_found", message: "" });
    expect(h.records.size).toBe(0);

    const g = hub();
    g.laptops = [laptop(MAC, false)];
    g.o.keyForgotten(S, HASH);
    g.laptops = [laptop(MAC)];
    g.o.offerKey(S, null);
    g.o.computerAwake(MAC);
    expect(keyOrders(g).map((k) => k.action)).toEqual(["make"]);
    g.key = readyKey("aws");
    g.o.keyStored(S);
    g.o.keyResult(MAC, { orderId: keyOrders(g)[0]!.orderId, machineId: S, action: "make", class: "ok", message: "" });
    g.key = { state: "none" };
    g.o.computerAwake(MAC);
    expect(keyOrders(g)).toHaveLength(1);
  });
});

it("a laptop that connects again gets what it did not answer once more, with the same ids", () => {
  const h = goingOff(false, report("aws"));
  h.laptops = [laptop(MAC), laptop(PC)];
  const got = (to: string) => h.sent.filter((s) => s.to === to).map((s) => s.m.order.orderId);
  const [stop] = got(MAC);
  h.o.computerAwake(PC, true);
  h.o.computerAwake(MAC); // only its list changed
  expect(got(MAC)).toEqual([stop]);
  h.o.computerAwake(MAC, true);
  expect(got(MAC)).toEqual([stop, stop]);
  h.answer("timeout"); // its daemon ended in between
  h.pass(EVERY);
  const [read] = got(PC); // somebody else reads first
  h.o.computerAwake(PC, true);
  expect(got(PC)).toEqual([read, read]);
  h.o.offerKey(S, MAC);
  h.o.computerAwake(MAC, true);
  const keys = h.sent.filter((s) => s.m.type === "machine.key");
  expect(keys.map((s) => [s.to, s.m.order.orderId])).toEqual([[MAC, keys[0]!.m.order.orderId], [MAC, keys[0]!.m.order.orderId]]);
});

describe("what a page sees (power.md §14)", () => {
  it("the older fields for every state", () => {
    const h = new Hub();
    const seen: Record<string, unknown> = {};
    const note = () => (seen[h.view().state] = h.o.older(S));
    h.hello();
    note();
    h.stop();
    note();
    h.pass(WAIT);
    note();
    h.stop();
    h.say("saved");
    h.say("off");
    h.close();
    note();
    h.start();
    note();
    h.answer("not_allowed");
    note();
    expect(seen).toEqual({
      on: { alwaysOn: false },
      stopping: { state: "stopping", alwaysOn: false },
      not_stopped: { alwaysOn: false },
      off: { state: "stopped", alwaysOn: false },
      starting: { state: "starting", alwaysOn: false },
      not_started: { state: "failed", alwaysOn: false },
    });
  });
  it("always on without a way to stop it or to start it again; a laptop that sleeps counts", () => {
    const h = new Hub();
    const on = (r: PowerReport, laptops: PowerComputer[], key: StartKeyStatus = { state: "none" }) => {
      h.reports.set(S, r);
      h.laptops = laptops;
      h.key = key;
      return h.o.older(S).alwaysOn;
    };
    expect(on(report("gcp", { off: true }), [])).toBe(true);
    expect(on(report("gcp", { off: true }), [laptop(MAC, false)])).toBe(false);
    expect(on(report("home"), [laptop(MAC)])).toBe(true);
    expect(on(report("home", { off: true }), [laptop(MAC)])).toBe(false);
    expect(on(report("aws"), [], readyKey("aws"))).toBe(false);
    expect(on(report("aws"), [], { ...readyKey("aws"), state: "failed" })).toBe(true);
    expect(on(report("aws"), [laptop(MAC, true, "b".repeat(64))])).toBe(true);
    expect(on({ provider: "other", noPlan: "provider" }, [laptop(MAC)])).toBe(true);
    h.reports.clear();
    expect(h.o.older(S).alwaysOn).toBe(true);
  });
  it("can and by say what works now", () => {
    const h = new Hub();
    h.reports.set(S, report("hetzner", { off: true, restart: true }));
    h.hello();
    expect(h.view()).toEqual({ state: "on", since: T0, can: { start: false, stop: true, restart: true }, by: ["helper", "computer"], provider: "hetzner", key: "none" });
    h.stop();
    expect(h.view()).toMatchObject({ can: { start: true, stop: true, restart: false }, by: ["helper", "computer"] });
    h.say("saved");
    expect(h.view().can).toEqual({ start: true, stop: false, restart: false });
    h.start();
    expect(h.view().can).toEqual({ start: false, stop: true, restart: false });
    h.stop();
    h.say("off");
    h.close();
    expect(h.view()).toMatchObject({ can: { start: true, stop: false, restart: false }, by: ["computer"] });
    h.start();
    expect(h.view().can).toEqual({ start: false, stop: true, restart: false });
    h.stop();
    expect(h.view().can).toEqual({ start: true, stop: false, restart: false });
  });
  it("who switches it off, or that nobody who can is awake", () => {
    const h = new Hub();
    h.reports.set(S, report("aws"));
    h.hello();
    h.stop();
    h.laptops = [laptop(MAC, false)];
    h.say("saved");
    expect(h.view()).toMatchObject({ step: "going_off", asleep: true, by: [] });
    h.laptops = [laptop(MAC)];
    h.o.computerAwake(MAC);
    expect(h.orders("stop")).toHaveLength(1);
    h.laptops = [laptop(MAC, false)];
    expect(h.view()).toMatchObject({ step: "going_off", asleep: true, by: ["computer"] });
  });
});

describe("the routes", () => {
  const call = (h: Hub, method: string, path: string, principal: Principal, body: unknown = {}): { status: number; body?: unknown } => {
    const req = { call: { body }, at: h.t, principal, params: { id: S }, query: {}, cookies: [] } as unknown as Req;
    const r = powerRoutes(h.o, () => h.o.view(S)).find((x) => x.method === method && x.pattern.at(-1) === path)!;
    try {
      return r.handler(req) as { status: number; body?: unknown };
    } catch (e) {
      return { status: (e as FilesError).status, body: (e as FilesError).toBody() };
    }
  };
  const page: Principal = { kind: "web_session", id: "w", name: "w", passkeyId: "p", sessionHash: "h" };
  const mac: Principal = { kind: "device", id: MAC, name: "m", deviceKind: "laptop" };

  it("a Stop needs no unlock, a Start does unless it takes a stop back", () => {
    const h = new Hub();
    h.hello();
    expect(call(h, "POST", "stop", page)).toMatchObject({ status: 202, body: { state: "stopping" } });
    expect(call(h, "POST", "start", page)).toMatchObject({ status: 202, body: { state: "on" } });
    expect(call(h, "POST", "start", page)).toMatchObject({ status: 403, body: { code: "step_up_required" } });
    expect(call(h, "POST", "start", { ...page, stepUpAt: h.t } as Principal)).toMatchObject({ status: 202 });
    h.close();
    expect(call(h, "POST", "start", mac)).toMatchObject({ status: 202, body: { state: "starting" } });
  });
  it("refusals carry the code and the details", () => {
    const h = new Hub();
    h.reports.set(S, report("aws", {}, "yes"));
    expect(call(h, "POST", "stop", mac)).toEqual({ status: 409, body: { error: { code: "would_erase", message: expect.any(String), retryable: false, details: { erases: "yes" } } } });
    expect(call(h, "POST", "restart", page)).toMatchObject({ status: 409, body: { error: { code: "machine_always_on" } } });
    expect(call(h, "POST", "stop", mac, { eraseOK: false })).toMatchObject({ body: { code: "invalid_request" } });
    expect(call(h, "POST", "stop", mac, { loseLeft: "x" })).toMatchObject({ body: { code: "invalid_request" } });
    expect(call(h, "POST", "start-key", page)).toMatchObject({ status: 403 });
    expect(call(h, "POST", "start-key", { ...page, stepUpAt: h.t } as Principal)).toMatchObject({ status: 202 });
    expect(powerRoutes(h.o, () => ({})).some((r) => r.allow.includes("machine"))).toBe(false);
  });
});

// -- random runs --------------------------------------------------------------------------------------

/** A server, its provider, two laptops, a network that loses, doubles and delays, and an owner who taps at random. */
class World {
  readonly h = new Hub();
  private seed: number;
  private queue: { at: number; n: number; f: () => void | Promise<void> }[] = [];
  private n = 0;
  power: ServerState = "running";
  private boots = 1;
  /** The process of the runner: what it saved, and whether it said `hello` in this boot. */
  private savedFor: string | null = null;
  private greeted = true;
  /** It runs, and its runner says nothing in this boot any more. */
  private mute = false;
  /** The runner's last order, and whether it takes no session: from `save` until a `back` that it takes (power.md §10.3). */
  private order: { id: string; step: string } | null = null;
  private rests = false;
  /** Its line is dead, and the router does not know it yet. */
  private dead = false;
  /** Counts its connections. */
  private line = 0;
  private lastAt = 0;
  private done = new Map<string, PowerResult>();
  /** The owner's last tap that was taken. */
  private want: "stop" | "start" | null = null;
  private last = "";
  /** A start that may have arrived and that nothing has cleared since. */
  private open = false;
  private ids = new Set<string>();
  private calm = false;
  readonly provider: PowerPlan["provider"];
  log: string[] = [];

  constructor(seed: number) {
    this.seed = seed;
    this.provider = this.pick(["aws", "azure", "gcp", "hetzner", "home"] as const);
    const inside = this.provider !== "aws" && this.provider !== "azure" && this.r() < 0.8;
    this.h.reports.set(S, report(this.provider, { ...((inside || this.provider === "home") && { off: true }), ...(this.r() < 0.5 && { restart: true }) }));
    this.h.laptops = [laptop(MAC), laptop(PC, this.r() < 0.5)];
    if ((this.provider === "aws" || this.provider === "azure") && this.r() < 0.6) {
      this.h.key = readyKey(this.provider);
      if (this.r() < 0.5) this.h.laptops = [];
    }
    this.h.onSent = (to, m) => this.sent(to, m);
    this.h.onRun = (run) => this.ran(run);
    this.h.hello();
  }

  private r(): number {
    this.seed = (this.seed + 0x6d2b79f5) | 0;
    let t = Math.imul(this.seed ^ (this.seed >>> 15), 1 | this.seed);
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  }
  private pick<T>(xs: readonly T[]): T {
    return xs[Math.floor(this.r() * xs.length)]!;
  }
  private after(ms: number, f: () => void | Promise<void>): void {
    this.queue.push({ at: this.h.t + ms, n: this.n++, f });
  }
  /** A message on its way: lost, late, twice, or as it should be. */
  private net(f: () => void): void {
    const x = this.calm ? 1 : this.r();
    if (x < 0.08) return;
    this.after(x < 0.16 ? this.r() * 400_000 : this.r() * 2_000, f);
    if (x > 0.16 && x < 0.24) this.after(this.r() * 30_000, f);
  }

  /** A message on the server's own connection: once, in its order, and lost only with that connection. */
  private socket(f: () => void): void {
    const line = this.line;
    this.lastAt = Math.max(this.lastAt, this.h.t + this.r() * 2_000);
    this.after(this.lastAt - this.h.t, () => {
      if (line === this.line && this.h.up && !this.dead) f();
    });
  }

  /** No order to go off reaches a server with work that is not saved; no start follows a Stop; no two starts. */
  private check(action: PowerAction | "off", id: string): void {
    if (action === "read" || this.ids.has(id)) return;
    this.ids.add(id);
    const owner = JSON.parse(this.h.records.get(S)!).power;
    if (action === "start") {
      if (this.want !== "start") this.fail("a start after his Stop");
      if (this.open) this.fail("two starts");
      this.open = true;
    } else if (this.greeted && (this.power === "running" || this.power === "stopping") && this.savedFor === null && !this.said.has(owner.orderId)) this.fail("off before saved");
  }
  private said = new Set<string>();
  fail(what: string): never {
    throw new Error(`${what}\n${this.log.slice(-30).join("\n")}`);
  }

  private sent(to: string, m: PowerMessage): void {
    this.log.push(`${this.h.t - T0} -> ${JSON.stringify(m)}`);
    if (m.type === "machine.power") {
      this.check(m.order.action, m.order.orderId);
      const eraseOK = m.order.eraseOK;
      this.net(() => this.laptop(to, { ...m.order, eraseOK }));
    } else if (m.type === "device.poweroff") {
      const { orderId, step, notAfter } = m.order;
      if (step === "off" || step === "restart") this.check("off", `${orderId}:${step}`);
      this.socket(() => this.server(orderId, step, notAfter));
    }
  }

  /** What the provider does with an order. */
  private cloud(action: PowerAction): { class: PowerClass; state: ServerState } {
    if (action === "read") return { class: "ok", state: this.power };
    if (!this.calm && this.r() < 0.15) return { class: this.pick(["not_signed_in", "no_capacity", "not_allowed"] as const), state: "unknown" };
    if (action === "start") {
      if (this.power === "stopping") return { class: "busy", state: "stopping" };
      if (this.power !== "stopped" && this.power !== "stopped_billed") return { class: "already", state: this.power };
      this.bootUp();
      return { class: "ok", state: "starting" };
    }
    if (this.power === "starting") return { class: "busy", state: "starting" };
    if (this.power === "running") this.goDown("stopped");
    else if (this.power === "stopped_billed") this.power = "stopped";
    else return { class: "already", state: this.power };
    return { class: "ok", state: "stopping" };
  }
  private bootUp(): void {
    this.power = "starting";
    this.greeted = false;
    this.mute = this.r() < 0.1;
    this.savedFor = null;
    this.after(5_000 + this.r() * 60_000, () => {
      this.power = "running";
      this.boots++;
      this.newProcess();
      this.after(this.r() * 60_000, () => this.connect());
    });
  }
  private goDown(to: ServerState, then?: () => void): void {
    this.power = "stopping";
    this.after(this.r() * 5_000, () => this.cut());
    this.after(5_000 + this.r() * 60_000, () => {
      this.power = to;
      this.savedFor = null;
      then?.();
    });
  }
  private newProcess(): void {
    this.savedFor = this.order = null;
    this.rests = false;
  }
  private cut(): void {
    this.line++;
    this.dead = false;
    if (this.h.up) this.h.close();
  }
  /** The line dies without a word: the router hears nothing of it, and then finds the server silent. */
  private dies(): void {
    const line = ++this.line;
    this.dead = true;
    this.log.push(`${this.h.t - T0} THE LINE DIES`);
    this.after(DEFAULTS.offlineAfterMs, () => {
      if (line !== this.line) return;
      this.h.up = false;
      this.h.o.idle(S);
    });
  }
  private connect(): void {
    if ((this.h.up && !this.dead) || this.mute || this.power !== "running") return;
    this.line++;
    this.dead = false;
    this.greeted = true;
    this.open = false;
    this.log.push(`${this.h.t - T0} hello ${this.boots}`);
    this.h.hello(`boot-${this.boots}`);
  }

  private laptop(to: string, order: PowerOrder): void {
    let res = this.done.get(order.orderId);
    if (res === undefined) {
      const late = this.h.t > order.notAfter;
      const home = this.provider === "home";
      const out: { class: PowerClass; state: ServerState } = late ? { class: "timeout", state: "unknown" } : home && order.action !== "start" ? { class: "no_way", state: "unknown" } : this.cloud(order.action);
      res = result(order.action, out.class, out.state);
      // The command arrived and its answer did not.
      if (!this.calm && order.action !== "read" && this.r() < 0.1) res = result(order.action, "timeout", "unknown");
      this.done.set(order.orderId, res);
    }
    const answer = res;
    this.net(() => {
      this.heard(answer);
      this.h.o.result(to, { orderId: order.orderId, result: answer });
    });
  }
  private heard(res: PowerResult): void {
    this.log.push(`${this.h.t - T0} <- ${res.action} ${res.class} ${res.state}`);
    if (res.action === "read" && (res.state === "stopped" || res.state === "gone")) this.open = false;
    if (res.action === "start" && !["ok", "already", "timeout", "unreachable"].includes(res.class)) this.open = false;
    if (res.action === "stop" && (res.class === "ok" || res.class === "already")) this.open = false;
  }
  private ran(run: Run): void {
    this.log.push(`${this.h.t - T0} key ${run.action}`);
    this.check(run.action, `key ${this.n++}`);
    this.after(this.r() * 20_000, () => {
      const out = this.cloud(run.action);
      if (!this.calm && this.r() < 0.1) return this.r() < 0.5 ? run.fail() : run.done("unreachable");
      this.heard(result(run.action, out.class, out.state));
      return run.done(out.class, out.state);
    });
  }

  private server(orderId: string, step: string, notAfter?: number): void {
    if (this.power !== "running") return;
    const tell = (state: OffState["state"], more: Partial<OffState> = {}) =>
      this.net(() => {
        if (!this.h.up || this.dead) return;
        this.log.push(`${this.h.t - T0} <- ${step} ${state}`);
        this.h.o.offState(S, { orderId, step: step as OffState["step"], state, ...more });
      });
    if (step === "back" && this.order !== null && this.order.step !== "back" && this.order.id > orderId) return;
    this.order = { id: orderId, step };
    if (step === "back") {
      this.savedFor = null;
      this.rests = false;
    } else if (step === "save") {
      this.rests = true;
      const boot = this.boots;
      if (this.r() < 0.05) return tell("stalled", { left: { files: 1, bytes: 1, names: ["a"], digest: DIGEST } });
      tell("saving", { left: { files: 1, bytes: 1 } });
      this.after(this.r() * 60_000, () => {
        if (boot !== this.boots || this.power !== "running") return;
        this.savedFor = orderId;
        this.said.add(orderId);
        tell("saved", this.r() < 0.05 ? { programs: [{ name: "x", since: 1 }] } : {});
      });
    } else {
      if (this.savedFor !== orderId) return tell("not_saved");
      if (this.h.t > notAfter!) return tell("late");
      if (this.r() < 0.1) return tell(this.pick(["no_helper", "refused"] as const));
      tell(step === "off" ? "off" : "restarting");
      if (step === "off" && this.provider !== "home" && this.r() < 0.1) {
        // Its host hangs in the shutdown.
        this.mute = true;
        return this.after(this.r() * 5_000, () => this.cut());
      }
      this.goDown("stopped", step === "off" ? undefined : () => this.bootUp());
    }
  }

  private tap(): void {
    const kind = this.pick(["stop", "stop", "start", "start", "restart"] as const);
    const by = this.r() < 0.2 && this.h.laptops.length > 0 ? MAC : null;
    const before = this.want;
    // The order leaves inside the tap.
    if (kind !== "restart") this.want = kind;
    const open = this.open;
    if (kind === "start" && this.h.view().state !== "starting") this.open = false;
    const yes: PowerStopRequest = this.r() < 0.5 ? { now: true, endPrograms: true } : {};
    const o = this.h.o;
    const refused = kind === "stop" ? o.stop(S, yes, by) : kind === "start" ? o.start(S, by) : o.restart(S, yes);
    this.log.push(`${this.h.t - T0} TAP ${kind} ${JSON.stringify(refused)}`);
    if (refused !== null) [this.want, this.open] = [before, open];
    else this.last = kind;
  }

  private trouble(): void {
    const x = this.r();
    if (x < 0.35) {
      this.log.push("ROUTER ANEW");
      this.h.restart();
      this.h.o.tick();
    } else if (x < 0.6) {
      if (this.power === "running" && this.h.up && !this.dead) {
        if (this.r() < 0.5) this.dies();
        else this.cut();
        if (this.r() < 0.5 && !this.mute) this.newProcess(); // a host that hangs in its shutdown starts none
        this.after(this.r() * 200_000, () => this.connect());
      }
    } else if (x < 0.8) {
      const c = this.h.laptops[0];
      if (c === undefined) return;
      c.awake = !c.awake;
      if (c.awake) this.h.o.computerAwake(c.deviceId, this.r() < 0.5);
    } else {
      this.h.busy = this.h.busy.length === 0 ? [SESSION] : [];
      this.h.o.idle(S);
    }
  }

  /** The next thing that happens, until `end`. */
  private async go(end: number): Promise<void> {
    for (let n = 0; ; n++) {
      if (n > 5_000) this.fail("it never rests");
      const alarm = this.h.o.nextDeadline();
      const v = this.h.view();
      if (v.state === "starting" || (v.state === "stopping" && !(v.step === "reply" && this.h.up))) {
        if (alarm === null || alarm > this.h.t + DEFAULTS.powerStartMaxMs) this.fail("no end in sight");
      }
      if (this.h.o.mayGrant(S) !== !["stopping", "off", "starting"].includes(v.state)) this.fail("a lease");
      this.queue.sort((a, b) => a.at - b.at || a.n - b.n);
      const next = this.queue[0];
      const at = Math.min(next?.at ?? Infinity, alarm ?? Infinity);
      if (at > end) break;
      this.h.t = Math.max(this.h.t, at);
      if (next !== undefined && next.at <= this.h.t) await this.queue.shift()!.f();
      else this.h.o.tick();
    }
    this.h.t = end;
  }

  async run(): Promise<string> {
    for (let i = 0; i < 12; i++) {
      await this.go(this.h.t + this.r() * (this.r() < 0.5 ? 5_000 : 200_000));
      if (this.r() < 0.5) this.tap();
      else this.trouble();
    }
    // Everything works from here on, and no reply runs.
    this.calm = true;
    this.h.busy = [];
    this.h.o.idle(S);
    for (const c of this.h.laptops) {
      c.awake = true;
      this.h.o.computerAwake(c.deviceId);
    }
    if (this.power === "running") this.connect();
    await this.go(this.h.t + 2 * 3_600_000);
    const { state } = this.h.view();
    if (state === "stopping" || state === "starting") this.fail(`still ${state}`);
    if (this.h.o.nextDeadline() !== null) this.fail("wakes for nothing");
    // What the page says is true.
    if ((state === "off" && this.power !== "stopped") || (state === "on" && !this.h.up)) this.fail(`${state}, and ${this.power}`);
    if (this.h.up && (state === "off" || state === "not_started")) this.fail(`${state}, and connected`);
    if (this.last === "stop" && state === "not_started") this.fail("his Stop is lost");
    if (state === "not_started" && this.power === "running" && this.provider !== "home" && !this.h.view().can.stop) this.fail("it runs, and nobody can stop it");
    if (this.h.up && this.rests) this.fail(`${state}, and it takes no session any more`);
    return state;
  }
}

it("2,000 random runs hold the promises", async () => {
  const ends: Record<string, number> = {};
  for (let seed = 1; seed <= 2_000; seed++) {
    const w = new World(seed);
    const state = await w.run().catch((e: unknown) => {
      throw new Error(`seed ${seed} (${w.provider}): ${(e as Error).message}`);
    });
    ends[state] = (ends[state] ?? 0) + 1;
  }
  // The runs reach every end, so the promises were not held by standing still.
  for (const state of ["on", "off", "not_started", "not_stopped"]) expect(ends[state], state).toBeGreaterThan(20);
});
