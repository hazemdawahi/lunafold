// The order of a stop, a start and a restart of an own machine (power.md §10 to §14): one record for each server, moved
// only by the events below, and stored before the message that follows from it leaves. host.ts connects it to the router.
import {
  DEFAULTS,
  POWER_ORDER_PREFIX,
  type DeviceId,
  type GpuReport,
  type KeyOrder,
  type KeyOrderResult,
  type MachinePower,
  type MachinePowerState,
  type OffOrder,
  type OffState,
  type PowerAction,
  type PowerAdopted,
  type PowerError,
  type PowerLeft,
  type PowerOrder,
  type PowerOrderResult,
  type PowerPlan,
  type PowerProgram,
  type PowerReport,
  type PowerResult,
  type PowerStopRequest,
  type PowerWay,
  type ServerState,
  type SessionId,
  type StartKeyStatus,
} from "../../../../contracts/ts/src/index.ts";
import { newId } from "../../lib/ids.ts";
import { machinePower, olderFields, type OlderFields } from "./view.ts";

/** What `send` puts into an envelope. */
export type PowerMessage =
  | { type: "machine.power"; order: PowerOrder }
  | { type: "machine.key"; order: KeyOrder }
  | { type: "device.poweroff"; order: OffOrder };

export interface PowerComputer {
  deviceId: DeviceId;
  awake: boolean;
  powers: PowerAdopted[];
}

/** All that the orders know of the rest of the router. */
export interface PowerHost {
  now(): number;
  /** The record as JSON; it survives a restart. */
  load(id: DeviceId): string | null;
  /** Has written when it returns. */
  store(id: DeviceId, record: string | null): void;
  /** Every server with a record. */
  ids(): DeviceId[];
  /** The last one, also while the server is off. */
  report(id: DeviceId): PowerReport | null;
  /** The same of its graphics card. */
  gpu(id: DeviceId): GpuReport | null;
  connected(id: DeviceId): boolean;
  /** The same, and for wsCloseGraceMs after its connection closed, as presence.changed has it. */
  online(id: DeviceId): boolean;
  bootId(id: DeviceId): string | null;
  /** The sessions whose reply runs there or waits for the owner's answer. */
  busy(id: DeviceId): SessionId[];
  computers(): PowerComputer[];
  /** False: no open connection, and nothing was sent. */
  send(deviceId: DeviceId, m: PowerMessage): boolean;
  /** `StartKeys.view`. */
  key(id: DeviceId): StartKeyStatus;
  /** The Worker can seal a start key. */
  keyRights(): boolean;
  /** `StartKeys.run`. */
  runKey(plan: PowerPlan, action: PowerAction, eraseOK: boolean): Promise<PowerResult>;
  waitUntil(p: Promise<unknown>): void;
  /** Tells the pages, and sets the alarm to `nextDeadline()`. */
  changed(id: DeviceId): void;
}

export interface Refusal {
  code: "would_erase" | "machine_busy" | "invalid_state" | "machine_always_on" | "start_key_unavailable";
  details?: Record<string, unknown>;
}

interface Way {
  /** `helper`, `key`, or a laptop's device id. */
  name: string;
  kind: PowerWay;
  deviceId?: DeviceId;
}

/** A way that was asked. */
interface Try extends Way {
  orderId: string;
  action: "start" | "stop";
  /** Without an answer until then the order counts as `timeout`; the helper has the whole step. */
  lostAt?: number;
  /** `lost`: an answer may still come. */
  done?: "answered" | "lost";
}

export interface PowerRecord {
  state: MachinePowerState;
  since: number;
  /** Of this stop, start or restart; all steps of one stop carry it. */
  orderId: string;
  planHash?: string;
  restarting?: true;
  /** Nobody tapped this restart: the driver of a new server's graphics card needs it (power.md §12.3). */
  driver?: true;
  /** Asked with this laptop's own token: only it and the helper may do it. */
  by?: DeviceId;
  /** What the owner agreed to. */
  yes: PowerStopRequest;
  next?: "start" | "stop";
  nextBy?: DeviceId;
  /** The server's boot id before the stop, or before the start that followed it. Without one every `hello` is a new boot. */
  boot?: string;
  /** Nothing ran there since it was saved or started: it may go off without saving. */
  idle?: true;
  /** `going_off` without saving, and the server said `hello` meanwhile: from now on it saves first. */
  unsaved?: true;

  step?: "reply" | "saving" | "going_off";
  stepAt: number;
  /** `reply`, `saving`: the server's last word, or when its connection went. `starting`: a `hello` of the boot before. */
  heard?: number;
  /** That its connection went is in `heard` already. */
  gone?: true;
  /** After it a runner that did not save is not asked to save again. */
  offBy?: number;

  /** Names of the ways that were asked. */
  tried: string[];
  /** Those among them that answered `busy`; they are asked again at `again`. */
  busy: string[];
  again?: number;
  way?: Try;
  /** A stop may have arrived. */
  arrived?: true;
  /** Somebody said that the server goes off. */
  said?: true;
  /** Why the state is read during a start: the provider sent nothing off (`refused`), or nobody knows (`unknown`). */
  why?: "refused" | "unknown";
  /** The next read. */
  look?: number;
  read?: { orderId: string; name: string; deviceId?: DeviceId; lostAt: number };
  /** Could not read last time: another reader goes first. */
  blind?: string;
  /** What the last read said. */
  seen?: ServerState;
  /** Nobody knows that it is off: a start may have worked, or it only lost its connection. It may run and cost money. */
  mayRun?: true;
  /** Why the last way failed. */
  failed?: PowerError;

  left?: PowerLeft;
  /** What held a stop up, until the server's next report. */
  programs?: PowerProgram[];
  result?: PowerError;
  /** `not_stopped`: it was off, and said `hello` once more. */
  wasOff?: true;
}

/** The start key's side of a server (power.md §8.6). */
export interface KeyRecord {
  /** The owner's yes: this laptop may put this key. `used`: it did, and still deletes the old ones at the provider. */
  permit?: { deviceId: DeviceId; orderId: string; planHash: string; until: number; renewal?: true; used?: true };
  /** The plan's hash of a key that the router forgot, or that a new one replaced, and that is still at the provider. */
  mark?: string;
  removing?: { deviceId: DeviceId; orderId: string; planHash: string; notAfter: number };
  renewedAt?: number;
  error?: PowerError;
}

interface Stored {
  power?: PowerRecord;
  key?: KeyRecord;
  /** `gpu.at` of the report that a restart was begun for. */
  gpuAt?: number;
}

const TIMEOUT: PowerError = { class: "timeout", message: "" };
const NO_WAY: PowerError = { class: "no_way", message: "" };
const ALWAYS_ON: Refusal = { code: "machine_always_on" };
const INCOMPLETE = "next_kernel_incomplete";
const state = (s: string): Refusal => ({ code: "invalid_state", details: { state: s } });
/** Without an answer for this long after its `notAfter`, an order is lost (power.md §10.2). */
const LOST_MS = DEFAULTS.powerCommandTimeoutMs + DEFAULTS.powerReadTimeoutMs;
const RUNS: (ServerState | undefined)[] = ["running", "starting", "stopping_billed", "stopped_billed"];
const errorOf = (r: PowerError): PowerError => ({ class: r.class, message: r.message });
/** Who asked, when a second tap joins the first: the owner's own tap opens every way. */
const joined = (before: DeviceId | undefined, by: DeviceId | null): DeviceId | undefined => (by === null ? undefined : before);

export class Orders {
  private awake = false;
  /** The server's last word while it saves, since the record keeps one only now and then (power.md §11.1). */
  private readonly words = new Map<DeviceId, { orderId: string; heard: number; left?: PowerLeft }>();

  constructor(private readonly host: PowerHost) {}

  // -- the record -----------------------------------------------------------------------------------

  private load(id: DeviceId): Stored {
    const json = this.host.load(id);
    const s = json === null ? {} : (JSON.parse(json) as Stored);
    const said = this.words.get(id);
    if (said !== undefined && s.power?.step === "saving" && s.power.orderId === said.orderId) Object.assign(s.power, { heard: Math.max(said.heard, s.power.heard ?? 0), left: said.left });
    return s;
  }

  /** What changes nothing stores nothing (power.md §11.1). */
  private save(id: DeviceId, s: Stored): void {
    const record = s.power === undefined && s.key === undefined ? null : JSON.stringify(s);
    if (record === this.host.load(id)) return;
    this.host.store(id, record);
    this.host.changed(id);
  }

  private power(id: DeviceId): PowerRecord | undefined {
    return this.load(id).power;
  }

  private put(id: DeviceId, power: PowerRecord): void {
    this.save(id, { ...this.load(id), power });
  }

  private putKey(id: DeviceId, key: KeyRecord): void {
    const kept = Object.values(key).some((v) => v !== undefined);
    this.save(id, { ...this.load(id), key: kept ? key : undefined });
  }

  /** The first event after a restart of the router: what was sent goes out again with the same order id (power.md §11.1). */
  private wake(except?: DeviceId): void {
    if (this.awake) return;
    this.awake = true;
    for (const id of this.host.ids()) this.resume(id, id === except);
  }

  /** `quiet`: this server's own event says next what to send it. */
  private resume(id: DeviceId, quiet: boolean): void {
    this.sendAgain(id);
    const r = this.power(id);
    if (r === undefined) return;
    if (r.step === "reply" || r.step === "saving") {
      if (quiet) return;
      // Nobody saw its connection go while the router was away.
      if (!this.host.connected(id)) this.silent(id, r);
      else if (r.step === "reply") this.reply(id, r);
      else this.sendSave(id, r);
      return;
    }
    const way = r.way?.done === undefined ? r.way : undefined;
    for (const order of [way, r.read]) {
      if (order?.lostAt === undefined || order.deviceId !== undefined) continue;
      // The call ended with the router, and nobody knows what the provider did.
      order.lostAt = this.host.now();
      this.put(id, r);
    }
    if (way?.kind === "helper" && !quiet) this.sendOff(id, r);
  }

  /** The orders that laptops (`to`: only this one) have not answered. The same order id runs nothing twice (power.md §10.2). */
  private sendAgain(id: DeviceId, to?: DeviceId): void {
    const { power: r, key } = this.load(id);
    const send = (deviceId: DeviceId | undefined, m: PowerMessage) => deviceId !== undefined && (to === undefined || deviceId === to) && this.host.send(deviceId, m);
    if (key?.permit !== undefined) send(key.permit.deviceId, { type: "machine.key", order: this.makeOrder(id, key.permit) });
    if (key?.removing !== undefined) send(key.removing.deviceId, { type: "machine.key", order: this.removeOrder(id, key.removing) });
    if (r?.way?.lostAt !== undefined && r.way.done === undefined) send(r.way.deviceId, { type: "machine.power", order: this.orderOf(id, r, r.way.orderId, r.way.action, r.way.lostAt - LOST_MS) });
    if (r?.read !== undefined) send(r.read.deviceId, { type: "machine.power", order: this.orderOf(id, r, r.read.orderId, "read", r.read.lostAt - LOST_MS) });
  }

  private silent(id: DeviceId, r: PowerRecord): void {
    if (r.gone) return;
    r.gone = true;
    r.heard = this.host.now();
    this.put(id, r);
  }

  // -- who can do it --------------------------------------------------------------------------------

  /** The laptops that have adopted the server as it is now. */
  private adopted(id: DeviceId, by?: DeviceId): PowerComputer[] {
    const hash = this.host.report(id)?.planHash;
    if (hash === undefined) return [];
    return this.host.computers().filter((c) => (by === undefined || c.deviceId === by) && c.powers.some((p) => p.machineId === id && p.planHash === hash));
  }

  private computers(id: DeviceId, by?: DeviceId): Way[] {
    return this.adopted(id, by)
      .filter((c) => c.awake)
      .map((c) => ({ name: c.deviceId, kind: "computer", deviceId: c.deviceId }));
  }

  private keyWay(id: DeviceId): Way[] {
    const plan = this.host.report(id)?.plan;
    if ((plan?.provider !== "aws" && plan?.provider !== "azure") || !this.host.keyRights()) return [];
    const key = this.host.key(id);
    return key.state === "ready" && key.id === plan.id ? [{ name: "key", kind: "key" }] : [];
  }

  /** The ways that can stop it now, in their order (power.md §11.2). */
  private stopWays(id: DeviceId, r: Pick<PowerRecord, "by" | "idle" | "restarting">, connected = this.host.connected(id)): Way[] {
    const report = this.host.report(id);
    const helper: Way[] = connected && !r.idle ? [{ name: "helper", kind: "helper" }] : [];
    if (r.restarting) return report?.restart ? helper : [];
    if (report?.plan === undefined) return [];
    return [...(report.off ? helper : []), ...(report.plan.provider === "home" ? [] : this.computers(id, r.by)), ...(r.by === undefined ? this.keyWay(id) : [])];
  }

  /** The ways that can start it now, in their order (power.md §12.1). */
  private startWays(id: DeviceId, by?: DeviceId): Way[] {
    return [...this.computers(id, by), ...(by === undefined ? this.keyWay(id) : [])];
  }

  /** A way to start it exists; a laptop that sleeps counts. */
  private startable(id: DeviceId): boolean {
    return this.adopted(id).length > 0 || this.keyWay(id).length > 0;
  }

  /** It can be stopped, and started again (power.md §11.2). */
  private switchable(id: DeviceId): boolean {
    const report = this.host.report(id);
    if (report?.plan === undefined || !this.startable(id)) return false;
    return report.off === true || report.plan.provider !== "home";
  }

  /** Who can read its state: first somebody else than who was asked, so that nobody confirms his own word. One that just could not comes last. */
  private readers(id: DeviceId, r: PowerRecord): Way[] {
    const provider = this.host.report(id)?.plan?.provider;
    if (provider === undefined || provider === "home") return [];
    const ways = [...this.computers(id, r.by), ...(provider === "azure" && r.by === undefined ? this.keyWay(id) : [])];
    const place = (w: Way) => (w.name === r.blind ? 2 : w.name === r.way?.name ? 1 : 0);
    return ways.sort((a, b) => place(a) - place(b));
  }

  // -- what the owner asks for ----------------------------------------------------------------------

  /** `by`: the laptop whose own token asks, else null. */
  stop(id: DeviceId, body: PowerStopRequest, by: DeviceId | null): Refusal | null {
    this.wake();
    const plan = this.host.report(id)?.plan;
    if (plan === undefined || !this.switchable(id)) return ALWAYS_ON;
    if (by !== null && this.adopted(id, by).length === 0) return state("no_way");
    const r = this.power(id);
    if (r?.state === "off") return null;
    if (r?.state === "stopping" && !r.restarting) {
      r.by = joined(r.by, by);
      r.next = undefined;
      r.nextBy = undefined;
      r.yes = { ...r.yes, ...body };
      this.put(id, r);
      if (r.step === "reply") this.reply(id, r);
      return null;
    }
    const connected = this.there(id, r);
    const later = r !== undefined && (r.state === "starting" || r.step === "going_off");
    const dead = !connected && (r?.state === "not_started" || r?.state === "not_stopped") && r.idle === true;
    if (dead && r?.state === "not_started" && !r.mayRun) {
      this.toOff(id, r); // nothing started it
      return null;
    }
    if (!connected && !later && !dead) return state("not_connected");
    if (plan.localDisks !== "no" && !body.eraseOK) return { code: "would_erase", details: { erases: plan.localDisks } };
    const programs = connected && !later ? this.host.report(id)?.programs : undefined;
    if (programs !== undefined && programs.length > 0 && !body.endPrograms) return { code: "machine_busy", details: { programs } };
    if (later) {
      r.nextBy = r.next === "stop" ? joined(r.nextBy, by) : (by ?? undefined);
      r.next = "stop";
      r.yes = { ...r.yes, ...body };
      this.put(id, r);
      this.insteadOfStart(id, r);
      return null;
    }
    if (this.stopWays(id, { by: by ?? undefined, idle: dead || undefined }, connected).length === 0) return state("no_way");
    if (dead) this.stopIdle(id, r, body, by ?? undefined);
    else this.beginStop(id, body, by ?? undefined);
    return null;
  }

  restart(id: DeviceId, body: PowerStopRequest): Refusal | null {
    this.wake();
    const report = this.host.report(id);
    if (!report?.restart) return ALWAYS_ON;
    const r = this.power(id);
    if (r?.restarting) {
      r.yes = { ...r.yes, ...body };
      r.driver = undefined; // the owner's from now on
      this.put(id, r);
      if (r.step === "reply") this.reply(id, r);
      return null;
    }
    if (r !== undefined && r.state !== "on" && r.state !== "not_stopped") return state(r.state);
    if (this.badKernel(id)) return state(INCOMPLETE);
    if (!this.there(id, r)) return state("not_connected");
    if (report.programs !== undefined && report.programs.length > 0 && !body.endPrograms) return { code: "machine_busy", details: { programs: report.programs } };
    this.beginStop(id, body, undefined, true);
    return null;
  }

  /** The kernel that starts next is not whole: the server could stay away (power.md §12.3). */
  private badKernel(id: DeviceId): boolean {
    const gpu = this.host.gpu(id);
    return gpu?.state === "unavailable" && gpu.reason === INCOMPLETE;
  }

  /** The one restart that nobody taps, once for each time that a new server asks for it (power.md §12.3). */
  private restartForDriver(id: DeviceId): void {
    const gpu = this.host.gpu(id);
    if (gpu?.state !== "restart" || gpu.restart !== "now" || this.load(id).gpuAt === gpu.at) return;
    this.wake();
    const report = this.host.report(id);
    const r = this.power(id);
    const on = r === undefined || r.state === "on" || r.state === "not_stopped";
    if (!on || !this.host.connected(id) || !report?.restart || (report.programs?.length ?? 0) > 0) return;
    this.save(id, { ...this.load(id), gpuAt: gpu.at });
    this.beginStop(id, {}, undefined, true, true);
  }

  start(id: DeviceId, by: DeviceId | null): Refusal | null {
    this.wake();
    if (by !== null && this.adopted(id, by).length === 0) return state("no_way");
    const r = this.power(id);
    if (r?.step === "reply" || r?.step === "saving") {
      this.toOn(id, r);
      return null;
    }
    if (r?.state === "starting" || (r?.step === "going_off" && r.restarting)) {
      const opened = r.by !== undefined && by === null;
      if (r.state === "starting") r.yes = {}; // of the Stop that this takes back
      r.by = joined(r.by, by);
      r.next = undefined;
      r.nextBy = undefined;
      this.put(id, r);
      // The laptop that asked may have done nothing. The state says whether the other ways are needed.
      if (opened && r.state === "starting" && r.way?.done !== undefined && r.read === undefined) this.look(id, r);
      return null;
    }
    if (this.host.report(id)?.plan === undefined || !this.startable(id)) return ALWAYS_ON;
    const on = r === undefined || r.state === "on" || r.state === "not_stopped";
    if (on && this.host.connected(id)) return null;
    if (this.startWays(id, by ?? undefined).length === 0) return state("no_way");
    if (r?.step === "going_off") {
      r.nextBy = r.next === "start" ? joined(r.nextBy, by) : (by ?? undefined);
      r.next = "start";
      this.put(id, r);
      return null;
    }
    // A server that only lost its connection may be at work: every `hello` of it ends this start.
    // One that ran nothing and did not stop may run too.
    this.beginStart(id, by ?? undefined, on ? { ...(r?.idle && r), mayRun: true } : r!);
    return null;
  }

  /** False for a start that takes back a stop, which costs nothing, and for one that is refused anyway. */
  startNeedsUnlock(id: DeviceId): boolean {
    const r = this.power(id);
    if ((r === undefined || !(r.step !== undefined || r.state === "starting")) && this.startWays(id).length === 0) return false;
    return !(r?.step === "reply" || r?.step === "saving" || (r?.state === "starting" && r.next === "stop"));
  }

  /** The machine was removed; the mark of a key at the provider stays. */
  remove(id: DeviceId): void {
    const { mark, removing } = this.load(id).key ?? {};
    this.save(id, mark === undefined ? {} : { key: { mark, removing } });
    this.wake();
  }

  // -- a stop ---------------------------------------------------------------------------------------

  private beginStop(id: DeviceId, yes: PowerStopRequest, by?: DeviceId, restarting?: true, driver?: true): void {
    const now = this.host.now();
    const r: PowerRecord = {
      state: "stopping",
      step: "reply",
      since: now,
      stepAt: now,
      heard: now,
      gone: this.host.connected(id) ? undefined : true,
      orderId: newId(POWER_ORDER_PREFIX, now),
      planHash: this.host.report(id)?.planHash,
      restarting,
      driver,
      by,
      yes,
      boot: this.host.bootId(id) ?? undefined,
      tried: [],
      busy: [],
    };
    this.put(id, r);
    this.reply(id, r);
  }

  private reply(id: DeviceId, r: PowerRecord): void {
    if (!this.host.connected(id) || (this.host.busy(id).length > 0 && !r.yes.now)) return;
    this.toSaving(id, r);
  }

  private toSaving(id: DeviceId, r: PowerRecord): void {
    this.words.delete(id);
    r.step = "saving";
    r.stepAt = r.heard = this.host.now();
    r.gone = undefined;
    r.left = undefined;
    this.put(id, r);
    this.sendSave(id, r);
  }

  /** The files that may stay behind (power.md §11.3). */
  private leftOK(id: DeviceId, r: PowerRecord): string | undefined {
    return r.restarting || this.host.report(id)?.plan?.localDisks === "no" ? "any" : r.yes.loseLeft;
  }

  private sendSave(id: DeviceId, r: PowerRecord): void {
    const leftOK = this.leftOK(id, r);
    const order: OffOrder = { orderId: r.orderId, step: "save", ...(leftOK !== undefined && { leftOK }), ...(r.yes.endPrograms && { endPrograms: true }) };
    this.host.send(id, { type: "device.poweroff", order });
  }

  /** The server takes work again. This can go into a dead line, so each `hello` in `on` and `not_stopped` sends it once more. */
  private back(id: DeviceId, r: PowerRecord): void {
    this.put(id, r);
    this.host.send(id, { type: "device.poweroff", order: { orderId: r.orderId, step: "back" } });
  }

  private toOn(id: DeviceId, r: PowerRecord): void {
    const now = this.host.now();
    this.back(id, { state: "on", since: now, stepAt: now, orderId: r.orderId, yes: {}, tried: [], busy: [] });
  }

  private notStopped(id: DeviceId, r: PowerRecord, result: PowerError, more: Pick<PowerRecord, "left" | "programs" | "idle" | "wasOff"> = {}): void {
    if (r.driver && !r.said) return this.toOn(id, r); // nobody waits for it, and the card's line says what is next
    const now = this.host.now();
    const { orderId, planHash, by, yes, boot, way } = r;
    // The order stays: its late `ok` still counts. A server that ran nothing may be asked to go off again.
    this.back(id, { state: "not_stopped", since: now, stepAt: now, orderId, planHash, by, yes, boot, way, tried: r.tried, busy: [], result: errorOf(result), idle: r.step === "going_off" ? r.idle : undefined, ...more });
  }

  private toOff(id: DeviceId, r: PowerRecord): void {
    const now = this.host.now();
    const { orderId, planHash, by, boot, left, next, nextBy } = r;
    const read = r.seen === "stopped" || r.seen === "gone";
    // Its own helper's word is from before the end of its shutdown, which can hang.
    const look = read || (r.said && r.way?.kind !== "helper") ? undefined : now + DEFAULTS.powerOffWaitMs;
    // Without any word there is only a closed connection.
    const mayRun = r.step === "going_off" && !read && !r.said ? true : undefined;
    const off: PowerRecord = { state: "off", since: now, stepAt: now, orderId, planHash, by, boot, left, idle: true, mayRun, yes: {}, tried: [], busy: [], look };
    this.put(id, off);
    if (next === "start") this.beginStart(id, nextBy, off);
  }

  private goOff(id: DeviceId, r: PowerRecord): void {
    const now = this.host.now();
    r.step = "going_off";
    r.stepAt = now;
    r.offBy ??= now + DEFAULTS.powerOffWaitMs;
    r.tried = [];
    r.busy = [];
    r.arrived = r.failed = r.unsaved = undefined;
    this.nextStop(id, r);
  }

  /** The first way that was not asked; without one the stop ends. */
  private nextStop(id: DeviceId, r: PowerRecord): void {
    if (!r.restarting) {
      const report = this.host.report(id);
      if (report?.planHash !== r.planHash) return this.notStopped(id, r, { class: "not_adopted", message: "" });
      if (!this.startable(id)) return this.notStopped(id, r, NO_WAY);
      if (report?.plan?.localDisks !== "no" && !r.yes.eraseOK) return this.notStopped(id, r, { class: "would_erase", message: "" });
    }
    if (r.unsaved && this.host.connected(id)) return this.toSaving(id, r);
    const way = r.unsaved ? undefined : this.stopWays(id, r).find((w) => !r.tried.includes(w.name));
    if (way !== undefined) return this.ask(id, r, way, "stop");
    if (r.busy.length > 0) r.again = this.host.now() + DEFAULTS.powerReadEveryMs;
    // An order without an answer may have arrived, and a laptop that sleeps may wake before this step ends.
    else if (r.arrived) r.look ??= this.host.now() + DEFAULTS.powerReadEveryMs;
    else if (!this.sleeper(id, r)) return this.notStopped(id, r, r.failed ?? NO_WAY);
    this.put(id, r);
  }

  /** Whether the owner sees it connected: a line that drops for a moment takes no Stop away. */
  there(id: DeviceId, r = this.power(id)): boolean {
    const works = r === undefined || ((r.state === "on" || r.state === "not_stopped") && !r.idle);
    return works ? this.host.online(id) : this.host.connected(id);
  }

  /** A laptop that could stop it, was not asked and sleeps. */
  private sleeper(id: DeviceId, r: PowerRecord): boolean {
    if (r.restarting || this.host.report(id)?.plan?.provider === "home") return false;
    return this.adopted(id, r.by).some((c) => !c.awake && !r.tried.includes(c.deviceId));
  }

  /** Whether the server is off by now (power.md §11.4). */
  private settle(id: DeviceId, r: PowerRecord): void {
    if (this.host.connected(id)) return; // whatever anybody says of it
    if (r.seen === "stopped" || r.seen === "gone") return this.toOff(id, r);
    if (!r.said) return;
    if (r.restarting) return this.toRestart(id, r);
    // Who can read its state knows better than a closed connection whether it still costs money.
    if (r.way?.kind === "helper" || this.readers(id, r).length === 0) this.toOff(id, r);
  }

  /** The server ran nothing yet, so there is nothing to save (power.md §12.2). */
  private stopIdle(id: DeviceId, r: PowerRecord, yes: PowerStopRequest, by?: DeviceId): void {
    const now = this.host.now();
    const orderId = newId(POWER_ORDER_PREFIX, now);
    this.goOff(id, { state: "stopping", since: now, stepAt: now, orderId, planHash: this.host.report(id)?.planHash, by, yes, boot: r.boot, idle: true, tried: [], busy: [] });
  }

  /** `device.poweroff_state` of a server. */
  offState(id: DeviceId, s: OffState): void {
    this.wake();
    const r = this.power(id);
    if (r === undefined || s.orderId !== r.orderId) return;
    if (s.step === "save") {
      if (r.step !== "saving") return;
      r.heard = this.host.now();
      if (s.state === "saved") return this.saved(id, r, s);
      if (s.state === "stalled") return this.stalled(id, r, s.left);
      // The owner may have agreed since the server was asked.
      if (s.state === "busy") return r.yes.endPrograms ? this.sendSave(id, r) : this.programs(id, r, s.programs);
      return this.saving(id, r, s.left);
    }
    if (s.state === "off" || s.state === "restarting") {
      if (r.way?.kind !== "helper" || r.said || !this.reopen(r)) return;
      r.way.done = "answered";
      r.said = r.arrived = true;
      this.put(id, r);
      return this.settle(id, r);
    }
    if (r.step !== "going_off" || r.way?.kind !== "helper" || r.way.done !== undefined) return;
    if (s.state === "not_saved") return this.host.now() < r.offBy! ? this.toSaving(id, r) : this.notStopped(id, r, TIMEOUT);
    if (s.state === "busy" && s.reasons?.includes("next_kernel")) return this.toOn(id, r); // the card's line says that too
    if (s.state !== "busy" && s.state !== "no_helper" && s.state !== "refused" && s.state !== "late") return;
    r.way.done = "answered";
    r.arrived = undefined;
    if (s.state === "busy") r.failed = { class: "busy", message: (s.reasons ?? []).join(", ") };
    else r.failed = { class: ({ no_helper: "no_way", refused: "not_allowed", late: "timeout" } as const)[s.state], message: "" };
    this.nextStop(id, r);
  }

  private saving(id: DeviceId, r: PowerRecord, left: PowerLeft | undefined): void {
    const now = this.host.now();
    const stored = (JSON.parse(this.host.load(id)!) as Stored).power!;
    this.words.set(id, { orderId: r.orderId, heard: now, left });
    if (stored.left === undefined || now >= stored.heard! + DEFAULTS.powerSaveStallMs) this.put(id, { ...r, left });
    else this.host.changed(id);
  }

  private saved(id: DeviceId, r: PowerRecord, s: OffState): void {
    const left = s.left !== undefined && s.left.files > 0 ? s.left : undefined;
    const ok = this.leftOK(id, r);
    // The disks may have become ones that a stop erases since the server was asked to save.
    if (left !== undefined && ok !== "any" && (ok === undefined || left.digest !== ok)) return this.stalled(id, r, left);
    if (s.programs !== undefined && s.programs.length > 0 && !r.yes.endPrograms) return this.programs(id, r, s.programs);
    r.left = left;
    this.goOff(id, r);
  }

  /** Programs run that nobody agreed to end (power.md §11.5). */
  private programs(id: DeviceId, r: PowerRecord, programs: PowerProgram[] | undefined): void {
    if (r.driver) this.save(id, { ...this.load(id), gpuAt: undefined }); // it comes after them
    this.notStopped(id, r, { class: "busy", message: "" }, { programs });
  }

  private stalled(id: DeviceId, r: PowerRecord, left: PowerLeft | undefined): void {
    this.notStopped(id, r, { class: this.host.report(id)?.plan?.localDisks === "no" ? "failed" : "would_erase", message: "" }, { left });
  }

  /** Whether this stop still waits for the server to go off, or gave up waiting and now hears that it does. */
  private reopen(r: PowerRecord): boolean {
    if (r.state === "not_stopped" && r.result?.class === "timeout") {
      r.state = "stopping";
      r.step = "going_off";
      r.since = r.stepAt = this.host.now();
      r.result = undefined;
    }
    return r.step === "going_off";
  }

  // -- a start --------------------------------------------------------------------------------------

  private beginStart(id: DeviceId, by: DeviceId | undefined, before: Pick<PowerRecord, "boot" | "idle" | "left" | "mayRun">): void {
    const now = this.host.now();
    const { boot, idle, left, mayRun } = before;
    this.nextStart(id, { state: "starting", since: now, stepAt: now, orderId: newId(POWER_ORDER_PREFIX, now), planHash: this.host.report(id)?.planHash, by, yes: {}, boot, idle, left, mayRun, tried: [], busy: [] });
  }

  private toRestart(id: DeviceId, r: PowerRecord): void {
    const now = this.host.now();
    const { orderId, planHash, yes, boot, left, next, nextBy } = r;
    this.put(id, { state: "starting", restarting: true, since: now, stepAt: now, orderId, planHash, yes, boot, left, next, nextBy, idle: true, mayRun: true, tried: [], busy: [] });
  }

  /** The first way that was not asked. Only after a sure answer: two starts may be one too many. */
  private nextStart(id: DeviceId, r: PowerRecord): void {
    if (r.next === "stop") {
      if (this.insteadOfStart(id, r)) return;
      if (this.host.connected(id)) return this.put(id, r); // it saves first, once this start has its end
      if (r.idle && r.mayRun) return this.stopIdle(id, r, r.yes, r.nextBy);
      return r.idle ? this.toOff(id, r) : this.notStarted(id, r);
    }
    const way = this.startWays(id, r.by).find((w) => !r.tried.includes(w.name));
    if (way === undefined) this.notStarted(id, r);
    else this.ask(id, r, way, "start");
  }

  /** A Stop during a start: without a `hello` it goes on here once the start's answer is there. False: it still waits. */
  private insteadOfStart(id: DeviceId, r: PowerRecord): boolean {
    const answered = r.way !== undefined && r.way.done !== undefined;
    if (r.state !== "starting" || r.restarting || r.next !== "stop" || !r.idle || !answered) return false;
    if (this.stopWays(id, { by: r.nextBy, idle: true }).length === 0) return false;
    this.stopIdle(id, r, r.yes, r.nextBy);
    return true;
  }

  private notStarted(id: DeviceId, r: PowerRecord): void {
    // His last word was Stop, and a server that may be at work is not stopped without its connection.
    if (r.next === "stop") return this.notStopped(id, r, { class: "unreachable", message: "" });
    const now = this.host.now();
    const { orderId, planHash, boot, idle, left, mayRun } = r;
    const result = r.failed ?? (r.way === undefined && !r.restarting ? NO_WAY : TIMEOUT);
    this.put(id, { state: "not_started", since: now, stepAt: now, orderId, planHash, boot, idle, left, mayRun, yes: {}, tried: [], busy: [], result: errorOf(result) });
  }

  // -- a way and its answer -------------------------------------------------------------------------

  private orderOf(id: DeviceId, r: PowerRecord, orderId: string, action: PowerAction, notAfter: number): PowerOrder {
    return { orderId, machineId: id, action, planHash: r.planHash!, ...(action === "stop" && r.yes.eraseOK && { eraseOK: true }), notAfter };
  }

  private sendOff(id: DeviceId, r: PowerRecord): boolean {
    const order: OffOrder = { orderId: r.orderId, step: r.restarting ? "restart" : "off", notAfter: r.stepAt + DEFAULTS.powerOffWaitMs, ...(r.driver && { idle: true }) };
    return this.host.send(id, { type: "device.poweroff", order });
  }

  private ask(id: DeviceId, r: PowerRecord, way: Way, action: "start" | "stop"): void {
    const now = this.host.now();
    r.tried.push(way.name);
    r.why = r.look = r.again = r.read = r.seen = undefined;
    if (way.kind === "helper") {
      r.way = { ...way, action, orderId: r.orderId };
      r.arrived = true;
      this.put(id, r);
      this.sendOff(id, r);
      return;
    }
    // A stop that begins after this step ended would surprise the owner.
    const notAfter = Math.min(now + DEFAULTS.powerOrderTtlMs, action === "stop" ? r.stepAt + DEFAULTS.powerOffWaitMs : Infinity);
    r.way = { ...way, action, orderId: newId(POWER_ORDER_PREFIX, now), lostAt: notAfter + LOST_MS };
    this.put(id, r);
    if (way.kind === "key") return this.runKey(id, r.way.orderId, action, r.yes.eraseOK === true);
    if (this.host.send(way.deviceId!, { type: "machine.power", order: this.orderOf(id, r, r.way.orderId, action, notAfter) })) return;
    r.way.done = "answered";
    r.failed = { class: "unreachable", message: "" };
    if (action === "stop") this.nextStop(id, r);
    else this.nextStart(id, r);
  }

  private runKey(id: DeviceId, orderId: string, action: PowerAction, eraseOK: boolean): void {
    const run = this.host.runKey(this.host.report(id)!.plan!, action, eraseOK).catch(() => null);
    this.host.waitUntil(run.then((res) => this.answer(id, undefined, orderId, res)));
  }

  /** `machine.power_result` of the laptop `from`; of one that was not asked it changes nothing. */
  result(from: DeviceId, r: PowerOrderResult): void {
    this.wake();
    this.answer(r.result.machineId, from, r.orderId, r.result);
  }

  /** `res` null: the call ended without an answer. */
  private answer(id: DeviceId, from: DeviceId | undefined, orderId: string, res: PowerResult | null): void {
    const r = this.power(id);
    if (r === undefined) return;
    if (r.read?.orderId === orderId && r.read.deviceId === from) return this.looked(id, r, res);
    if (r.way?.orderId !== orderId || r.way.deviceId !== from || r.way.done === "answered") return;
    if (res === null) return this.lost(id, r);
    if (r.way.action === "stop") this.stopAnswered(id, r, res);
    else if (r.state === "starting") this.startAnswered(id, r, res);
  }

  /** Nobody knows whether the order arrived; its answer may still come. */
  private lost(id: DeviceId, r: PowerRecord): void {
    const way = r.way!;
    if (way.action === "stop") this.stopAnswered(id, r, TIMEOUT, "lost");
    else this.startAnswered(id, r, TIMEOUT, "lost");
  }

  /** At home a laptop on another network sent nothing (power.md §12.1). */
  private unsure(id: DeviceId, res: PowerError): boolean {
    return res.class === "timeout" || (res.class === "unreachable" && this.host.report(id)?.plan?.provider !== "home");
  }

  private stopAnswered(id: DeviceId, r: PowerRecord, res: PowerError, done: "answered" | "lost" = "answered"): void {
    const went = res.class === "ok" || res.class === "already";
    if (went ? !this.reopen(r) : r.step !== "going_off") return;
    r.way!.done = done;
    if (went) r.said = true;
    else r.failed = errorOf(res);
    if (went || this.unsure(id, res)) {
      r.arrived = true;
      r.look = this.host.now() + DEFAULTS.powerReadEveryMs;
    }
    if (went) {
      this.put(id, r);
      return this.settle(id, r);
    }
    if (res.class === "busy") r.busy.push(r.way!.name);
    // This computer looked at the server, and the start key cannot: a stop would erase its disks, or its group would replace it.
    if (r.way!.kind === "computer" && (res.class === "would_erase" || (res.class === "no_way" && res.message !== ""))) return this.notStopped(id, r, res);
    this.nextStop(id, r);
  }

  private startAnswered(id: DeviceId, r: PowerRecord, res: PowerError & { state?: ServerState }, done: "answered" | "lost" = "answered"): void {
    r.way!.done = done;
    const unsure = this.unsure(id, res);
    r.why = r.look = undefined;
    if (unsure || res.class === "ok" || res.class === "already") r.mayRun = true;
    else if (res.state === "stopped" || res.state === "gone") r.mayRun = undefined; // it looked before it was refused
    if (res.class === "ok") {
      r.idle = true;
      r.failed = undefined;
      r.look = this.host.now() + DEFAULTS.powerOffWaitMs;
    } else {
      r.failed = res.class === "already" ? undefined : errorOf(res);
      if (!unsure && res.class !== "already" && res.class !== "busy") return this.nextStart(id, r);
      // `already` can come from a server that is still on its way down.
      r.why = unsure ? "unknown" : "refused";
      r.look = this.host.now() + DEFAULTS.powerReadEveryMs;
    }
    this.put(id, r);
    this.insteadOfStart(id, r);
  }

  /** The same way once more. */
  private askAgain(id: DeviceId, r: PowerRecord): void {
    r.tried = r.tried.filter((name) => name !== r.way?.name);
    if (r.state === "starting") this.nextStart(id, r);
    else this.nextStop(id, r);
  }

  /** Has the state read (power.md §11.4, §12.2). */
  private look(id: DeviceId, r: PowerRecord): void {
    const now = this.host.now();
    const reader = this.readers(id, r)[0];
    r.look = undefined;
    if (reader === undefined) {
      // The provider said that it did nothing, so without a reader the order may go out again.
      if (r.failed?.class === "busy" && r.why === "refused") return this.askAgain(id, r);
      if (r.state === "off") r.why = "unknown"; // the next laptop that wakes reads
      this.put(id, r);
      return r.state === "stopping" ? this.settle(id, r) : undefined;
    }
    const notAfter = now + DEFAULTS.powerOrderTtlMs;
    r.read = { orderId: newId(POWER_ORDER_PREFIX, now), name: reader.name, deviceId: reader.deviceId, lostAt: notAfter + LOST_MS };
    this.put(id, r);
    if (reader.deviceId === undefined) return this.runKey(id, r.read.orderId, "read", false);
    if (!this.host.send(reader.deviceId, { type: "machine.power", order: this.orderOf(id, r, r.read.orderId, "read", notAfter) })) this.looked(id, r, null);
  }

  private looked(id: DeviceId, r: PowerRecord, res: PowerResult | null): void {
    const known = res !== null && (res.class === "ok" || res.class === "already");
    r.blind = known ? undefined : r.read!.name;
    r.read = undefined;
    r.look = this.host.now() + DEFAULTS.powerReadEveryMs;
    if (known) r.seen = res.state;
    if (r.state === "off") {
      const again = !known && this.host.now() < r.since + DEFAULTS.powerStartMaxMs;
      r.look = again ? this.host.now() + DEFAULTS.powerOffWaitMs : undefined;
      r.why = known ? undefined : "unknown";
      if (known) r.mayRun = undefined;
      // Its host did not get through its shutdown. The next Stop goes to the provider.
      if (known && RUNS.includes(res.state)) return this.notStopped(id, r, TIMEOUT, { left: r.left, idle: true });
      return this.put(id, r);
    }
    if (r.state === "stopping") {
      // Azure's stop from inside still costs the full price.
      if (known && res.state === "stopped_billed" && r.way !== undefined) {
        r.unsaved = undefined;
        return this.askAgain(id, r);
      }
      this.put(id, r);
      return this.settle(id, r);
    }
    if (known && (res.state === "stopped" || res.state === "gone")) {
      r.mayRun = undefined;
      if (r.next === "stop") return this.toOff(id, r);
      if (res.state === "stopped") {
        // It went off again after an `ok`: that start did not work, and nothing of it runs.
        r.failed ??= { class: "failed", message: "" };
        return r.why === "refused" ? this.askAgain(id, r) : this.nextStart(id, r);
      }
      r.failed = { class: "not_found", message: "" };
      return this.notStarted(id, r);
    }
    if (known && (res.state === "running" || res.state === "starting")) {
      r.mayRun = true;
      // The order did arrive, or somebody else started it.
      if (r.failed !== undefined) r.why = r.failed = undefined;
    }
    if (r.why === undefined) r.look = this.host.now() + DEFAULTS.powerOffWaitMs;
    this.put(id, r);
  }

  // -- the server's connection ----------------------------------------------------------------------

  /** A server's `hello`, after `welcome`. */
  hello(id: DeviceId): void {
    this.wake(id);
    const now = this.host.now();
    const boot = this.host.bootId(id) ?? undefined;
    const r = this.power(id);
    if (r === undefined) return this.put(id, { state: "on", since: now, stepAt: now, orderId: "", yes: {}, tried: [], busy: [] });
    const same = boot !== undefined && boot === r.boot;
    switch (r.state) {
      case "on":
      case "not_stopped":
        // It was off in between, so what did not work then is over.
        if (r.state === "not_stopped" && r.boot !== undefined && boot !== undefined && !same) return this.up(id, r);
        r.idle = undefined;
        return r.orderId === "" ? this.put(id, r) : this.back(id, r);
      case "stopping":
        if (r.step !== "going_off") {
          r.heard = now;
          r.gone = undefined;
          r.boot = boot;
          this.put(id, r);
          return r.step === "saving" ? this.sendSave(id, r) : this.reply(id, r);
        }
        if (r.idle) {
          // It came up just before the stop takes it down again.
          r.boot = boot;
          r.idle = undefined;
          r.unsaved = true;
          return this.put(id, r);
        }
        if (!same && boot !== undefined) return this.up(id, r);
        this.host.changed(id);
        if (r.way?.kind === "helper" && r.way.done === undefined) this.sendOff(id, r);
        return;
      case "off":
        return same ? this.notStopped(id, r, { class: "failed", message: "" }, { wasOff: true }) : this.up(id, r);
      case "starting":
        if (!same) return this.up(id, r);
        // Not off yet, or it never went, and then it can hold work.
        r.heard = now;
        r.idle = undefined;
        r.mayRun = true;
        return this.put(id, r);
      case "not_started":
        return this.up(id, r);
    }
  }

  /** The server is there again; a Stop that waited for it begins. */
  private up(id: DeviceId, r: PowerRecord): void {
    this.toOn(id, r);
    if (r.next === "stop") this.beginStop(id, r.yes, r.nextBy);
  }

  closed(id: DeviceId): void {
    this.wake(id);
    const r = this.power(id);
    if (r === undefined) return this.host.changed(id);
    if (r.step === "reply" || r.step === "saving") return this.silent(id, r);
    // That `hello` was the last one of a system that went down.
    if (r.wasOff && this.host.now() < r.since + DEFAULTS.powerOffWaitMs) return this.toOff(id, r);
    if (r.state === "starting") r.heard = undefined;
    this.put(id, r);
    if (r.step === "going_off") this.settle(id, r);
  }

  /** `busy()` of this server may have changed, or it fell silent, or speaks again without a `hello`. */
  idle(id: DeviceId): void {
    this.wake();
    const r = this.power(id);
    const connected = this.host.connected(id);
    // It was never gone: only its old connection was silent when the owner tapped Start.
    if (r?.state === "starting" && r.heard === undefined && connected) return this.hello(id);
    if (r?.step !== "reply") return;
    if (!connected) return this.silent(id, r);
    if (r.gone) {
      r.gone = undefined;
      r.heard = this.host.now();
      this.put(id, r);
    }
    this.host.changed(id);
    this.reply(id, r);
  }

  /** A server's report, which its runner renews before it says that programs held a stop up. */
  reported(id: DeviceId): void {
    const r = this.power(id);
    if (r?.programs !== undefined) this.put(id, { ...r, programs: undefined });
    this.restartForDriver(id);
  }

  /** A laptop's `hello`, or its list of adopted servers changed. */
  computerAwake(deviceId: DeviceId, hello = false): void {
    this.wake();
    for (const id of this.host.ids()) {
      // Its daemon may have ended with the order, and the order or its answer may have gone into a dead line.
      if (hello) this.sendAgain(id, deviceId);
      this.removeKey(id);
      this.renew(id);
      const r = this.power(id);
      if (r === undefined || this.insteadOfStart(id, r)) continue;
      if (!this.adopted(id, r.by).some((c) => c.deviceId === deviceId)) continue;
      const waits = r.way === undefined || r.way.done !== undefined;
      if (!waits) continue;
      if (r.step === "going_off" && !r.said && r.again === undefined && !r.tried.includes(deviceId)) this.nextStop(id, r);
      else if (r.read === undefined && r.look === undefined && (r.step === "going_off" ? r.arrived : r.why !== undefined || r.state === "starting" && r.mayRun)) this.look(id, r);
    }
  }

  // -- time -----------------------------------------------------------------------------------------

  /** When the step of now ends by itself. */
  private end(id: DeviceId, r: PowerRecord): number {
    const wait = DEFAULTS.powerOffWaitMs;
    if (r.step === "reply") return r.gone ? r.heard! + wait : Infinity;
    if (r.step === "saving") return r.heard! + wait;
    // A stop that is still on its way must not hit a server that works again.
    if (r.step === "going_off") return Math.max(r.stepAt + wait, (r.way?.done === undefined && r.way?.lostAt) || 0);
    if (r.state !== "starting") return Infinity;
    return Math.min(r.since + DEFAULTS.powerStartMaxMs, r.heard === undefined ? Infinity : r.heard + wait);
  }

  private ended(id: DeviceId, r: PowerRecord): void {
    if (r.step === "reply" || r.step === "saving") return this.notStopped(id, r, { class: "unreachable", message: "" });
    if (r.step === "going_off") {
      // The connection of a server that never said `hello` was closed all the time, and shows nothing.
      const off = !this.host.connected(id) && r.arrived && (!r.idle || r.said) && !RUNS.includes(r.seen);
      if (off) return r.restarting ? this.toRestart(id, r) : this.toOff(id, r);
      return this.notStopped(id, r, r.arrived ? TIMEOUT : (r.failed ?? NO_WAY));
    }
    if (r.heard === undefined) return r.next === "stop" && r.idle ? this.stopIdle(id, r, r.yes, r.nextBy) : this.notStarted(id, r);
    // It said `hello` with the boot of before, and is still there.
    if (r.restarting) return this.notStopped(id, r, TIMEOUT);
    this.up(id, r);
  }

  private times(id: DeviceId, { power: r, key }: Stored): number[] {
    const times = [key?.permit?.until ?? Infinity];
    if (r === undefined) return times;
    const way = r.way?.done === undefined ? r.way?.lostAt : undefined;
    // What is left of an order that ended wakes nobody.
    const open = r.step === "going_off" || r.state === "starting" || r.state === "off";
    return [...times, this.end(id, r), ...(open ? [way ?? Infinity, r.read?.lostAt ?? Infinity, r.look ?? Infinity, r.again ?? Infinity] : [])];
  }

  /** Every deadline that has passed. */
  tick(): void {
    this.wake();
    const now = this.host.now();
    for (const id of this.host.ids()) {
      const { permit, ...key } = this.load(id).key ?? {};
      if (permit !== undefined && permit.until <= now) this.putKey(id, permit.used ? { ...key, mark: permit.planHash } : { ...key, error: permit.renewal ? key.error : TIMEOUT });
      this.renew(id);
      const r = this.power(id);
      if (r === undefined) continue;
      if (this.end(id, r) <= now) this.ended(id, r);
      else if (r.step !== "going_off" && r.state !== "starting" && r.state !== "off") continue;
      else if (r.way !== undefined && r.way.done === undefined && (r.way.lostAt ?? Infinity) <= now) this.lost(id, r);
      else if (r.read !== undefined && r.read.lostAt <= now) this.looked(id, r, null);
      else if (r.again !== undefined && r.again <= now) {
        r.tried = r.tried.filter((name) => !r.busy.includes(name));
        r.busy = [];
        r.again = undefined;
        this.nextStop(id, r);
      } else if (r.look !== undefined && r.look <= now) this.look(id, r);
    }
  }

  /** The next moment `tick` is needed; null while nothing happens. */
  nextDeadline(): number | null {
    const next = Math.min(...this.host.ids().flatMap((id) => this.times(id, this.load(id))));
    return Number.isFinite(next) ? next : null;
  }

  // -- the start key (power.md §8.6) ----------------------------------------------------------------

  private makeOrder(id: DeviceId, p: NonNullable<KeyRecord["permit"]>): KeyOrder {
    return { orderId: p.orderId, machineId: id, planHash: p.planHash, action: "make", notAfter: p.until };
  }

  private removeOrder(id: DeviceId, r: NonNullable<KeyRecord["removing"]>): KeyOrder {
    return { orderId: r.orderId, machineId: id, planHash: r.planHash, action: "remove", notAfter: r.notAfter };
  }

  /** A start key can exist for this server. */
  private keyFits(id: DeviceId): boolean {
    const provider = this.host.report(id)?.plan?.provider;
    return (provider === "aws" || provider === "azure") && this.host.keyRights();
  }

  /** The owner's yes to a start key; `by`: the laptop that asked, which goes first. */
  offerKey(id: DeviceId, by: DeviceId | null): Refusal | null {
    this.wake();
    if (!this.keyFits(id)) return { code: "start_key_unavailable" };
    if (this.load(id).key?.permit !== undefined || this.keyWay(id).length > 0) return null;
    return this.givePermit(id, by ?? undefined) ? null : state("no_laptop");
  }

  private givePermit(id: DeviceId, by?: DeviceId, renewal?: true): boolean {
    const now = this.host.now();
    const { error, permit: _, ...key } = this.load(id).key ?? {};
    // A laptop that still deletes a key does one after the other; on another one the two would meet at the provider.
    const first = key.removing?.deviceId ?? by;
    const deviceId = (this.computers(id, first)[0] ?? this.computers(id)[0])?.deviceId;
    if (deviceId === undefined) return false;
    const permit = { deviceId, orderId: newId(POWER_ORDER_PREFIX, now), planHash: this.host.report(id)!.planHash!, until: now + DEFAULTS.startKeyTapMs, renewal };
    this.putKey(id, { ...key, permit, renewedAt: renewal ? now : key.renewedAt });
    if (this.host.send(deviceId, { type: "machine.key", order: this.makeOrder(id, permit) })) return true;
    this.putKey(id, { ...key, error });
    return false;
  }

  /** The first yes covers a key that ends soon, and one beside which an old one is left; at most one try a day. */
  private renew(id: DeviceId): void {
    const { state, endsAt } = this.host.key(id);
    const now = this.host.now();
    const key = this.load(id).key;
    if (state !== "ready" || !this.keyFits(id) || (key?.mark === undefined && (endsAt === undefined || now < endsAt - DEFAULTS.startKeyRenewMs))) return;
    if (key?.permit !== undefined || (key?.renewedAt !== undefined && now < key.renewedAt + DEFAULTS.startKeyCheckMs)) return;
    this.givePermit(id, undefined, true);
  }

  /** Whether this laptop's own token may put this key now. */
  permit(id: DeviceId, deviceId: DeviceId, body: { orderId?: unknown; provider?: unknown; id?: unknown }): boolean {
    const p = this.load(id).key?.permit;
    const report = this.host.report(id);
    if (p === undefined || p.used || p.until <= this.host.now() || p.deviceId !== deviceId || p.orderId !== body.orderId) return false;
    return report?.planHash === p.planHash && report.plan?.provider === body.provider && report.plan?.id === body.id;
  }

  /** A `PUT` stored a key: the permit is used up. The laptop deletes the old ones after it, and only its `ok` says that they are gone. */
  keyStored(id: DeviceId): void {
    this.wake();
    const { permit, mark, removing, renewedAt } = this.load(id).key ?? {};
    // Without a permit an admin's own command put it, and nobody will say more of it.
    this.putKey(id, permit === undefined ? { renewedAt } : { permit: { ...permit, used: true }, mark, removing, renewedAt });
  }

  /** The router forgot the key and the owner's yes to one. `planHash`: of a key that the next awake laptop deletes at the provider. */
  keyForgotten(id: DeviceId, planHash?: string): void {
    this.wake();
    const { mark, removing } = this.load(id).key ?? {};
    this.putKey(id, planHash === undefined ? { mark, removing } : { mark: planHash });
    this.removeKey(id);
  }

  private removeKey(id: DeviceId): void {
    const key = this.load(id).key;
    const now = this.host.now();
    // It would delete the new key.
    if (key?.mark === undefined || key.permit !== undefined || this.host.key(id).state !== "none") return;
    if (key.removing !== undefined && now < key.removing.notAfter + LOST_MS) return;
    const planHash = key.mark;
    const laptop = this.host.computers().find((c) => c.awake && c.powers.some((p) => p.machineId === id && p.planHash === planHash));
    if (laptop === undefined) return;
    const removing = { deviceId: laptop.deviceId, orderId: newId(POWER_ORDER_PREFIX, now), planHash, notAfter: now + DEFAULTS.powerOrderTtlMs };
    this.putKey(id, { ...key, removing });
    if (!this.host.send(laptop.deviceId, { type: "machine.key", order: this.removeOrder(id, removing) })) this.putKey(id, { ...key, removing: undefined });
  }

  /** `machine.key_result` of the laptop `from`. */
  keyResult(from: DeviceId, r: KeyOrderResult): void {
    this.wake();
    const { permit, removing, ...key } = this.load(r.machineId).key ?? {};
    if (r.action === "make" && permit?.orderId === r.orderId && permit.deviceId === from) {
      const ok = r.class === "ok";
      this.putKey(r.machineId, { ...key, removing, mark: ok ? undefined : permit.used ? permit.planHash : key.mark, error: ok || permit.renewal || permit.used ? key.error : errorOf(r) });
    } else if (r.action === "remove" && removing?.orderId === r.orderId && removing.deviceId === from) {
      this.putKey(r.machineId, { ...key, permit, mark: r.class === "ok" || r.class === "not_found" ? undefined : key.mark });
    }
  }

  /** Of the servers that this laptop has adopted, those that the owner removed: it takes their tag off and forgets them (power.md §13). */
  removed(deviceId: DeviceId): DeviceId[] {
    const powers = this.host.computers().find((c) => c.deviceId === deviceId)?.powers ?? [];
    return powers.map((p) => p.machineId).filter((id) => this.host.report(id) === null && this.load(id).key === undefined);
  }

  // -- what others see ------------------------------------------------------------------------------

  /** False while it stops, is off or starts: no session gets a lease there. */
  mayGrant(id: DeviceId): boolean {
    const s = this.power(id)?.state;
    return s !== "stopping" && s !== "off" && s !== "starting";
  }

  /**
   * What the owner's pick of this server for a session does (modes.md §8.1): the session runs there, starts the server,
   * waits for one that starts already, or is refused.
   */
  pick(id: DeviceId): "runs" | "starts" | "waits" | "no" {
    const r = this.power(id);
    switch (r?.state) {
      case "off":
      case "not_started":
        return this.startWays(id).length > 0 ? "starts" : "no";
      case "starting":
        return r.next === "stop" ? "no" : "waits";
      case "stopping":
        return r.next === "start" ? "waits" : "no";
      default:
        return "runs";
    }
  }

  /** `MachineStatus.power`; null before the first report. */
  view(id: DeviceId): MachinePower | null {
    const report = this.host.report(id);
    if (report === null) return null;
    const { power: r, key } = this.load(id);
    const kinds = (ways: Way[]) => [...new Set(ways.map((w) => w.kind))];
    const adopted = this.adopted(id);
    const awake = adopted.some((c) => c.awake);
    const keyState = this.host.key(id).state;
    const connected = this.there(id, r);
    // The way that switches it off now, also when the computer that was asked sleeps since.
    const does = r?.step === "going_off" && r.way !== undefined && r.way.done !== "lost" ? [r.way] : null;
    return machinePower(r, {
      report,
      connected,
      busy: this.host.busy(id),
      stop: kinds(does ?? this.stopWays(id, { idle: r?.idle }, connected)),
      start: kinds(this.startWays(id)),
      switchable: this.switchable(id),
      badKernel: this.badKernel(id),
      asleep: adopted.length > 0 && !awake,
      key: keyState,
      keyOffer: this.keyFits(id) && awake && key?.permit === undefined && (keyState === "none" || keyState === "failed"),
      keyError: key?.error,
    });
  }

  /** `state` and `alwaysOn` for a page that does not know `power`. */
  older(id: DeviceId): OlderFields {
    return olderFields(this.power(id)?.state ?? "on", this.switchable(id));
  }
}
