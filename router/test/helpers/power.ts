// An own server that the owner stops and starts (power.md §10 to §14), from outside: the real router, real sockets and
// a fake clock. A server and a laptop here say and do only what a test tells them. No alarm of this clock is due in
// real time, so everything that happens by time happens in `pass`.
import { evictDurableObject, reset, runDurableObjectAlarm, runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { expect, vi } from "vitest";
import awsPlan from "../../../contracts/examples/power/PowerReport.aws.json";
import hetznerPlan from "../../../contracts/examples/power/PowerReport.json";
import { DEFAULTS, type PowerReport } from "../../../contracts/ts/src/index.ts";
import type { App } from "../../src/control/app.ts";
import type { Control } from "../../src/control/control.ts";
import { setCloudFetch } from "../../src/control/startkey/cloud.ts";
import { setClock } from "../../src/lib/clock.ts";
import { newId } from "../../src/lib/ids.ts";
import { sha256Hex } from "../../src/lib/crypto.ts";
import { bootstrap, call, connect, instanceId, key, ok, runOn, stepUp, storeConversation, viewer, webLogin, type Deployment, type Json, type Peer, type Web, type Who } from "./client.ts";
import { FakeCloud } from "./cloud.ts";

const T0 = Date.UTC(2099, 10, 1, 12);
const TICK = DEFAULTS.presenceCheckIntervalMs;
export const boot = (c: string): string => c.repeat(32);
export const stub = () => env.CONTROL.getByName("control");
export const withApp = <T>(fn: (app: App) => T | Promise<T>): Promise<T> => runInDurableObject(stub(), (i: Control) => fn((i as unknown as { app: App }).app)) as Promise<T>;
/** The router is restarted: all that it only had in memory is gone. */
export const evict = () => evictDurableObject(stub());
export const soon = <T>(check: () => T | Promise<T>): Promise<T> => vi.waitFor(check, { interval: 5, timeout: 20_000 });

export interface Live {
  peer: Peer;
  welcome: Json;
  deviceId: string;
}
export interface Reply {
  sid: string;
  epoch: number;
}

let n = 0;

export class World {
  readonly clock: { t: number };
  dep!: Deployment;
  web!: Web;
  /** The server. */
  id = "";
  token = "";
  cloud: FakeCloud;
  private peers: Peer[] = [];
  /** The leases that each device renews. */
  private readonly held = new Map<Peer, Reply[]>();
  private leases = (p: Peer): Reply[] => this.held.get(p) ?? [];
  /** What each device last said of its agents: every report names them. */
  private readonly has = new Map<Peer, Json[]>();

  private constructor(at: number) {
    this.clock = { t: at };
    this.cloud = new FakeCloud(() => this.clock.t);
  }

  /** A router whose machine is an own server that has enrolled. The page is signed in, and not unlocked. */
  static async make(): Promise<World> {
    await reset();
    n += 1;
    const w = new World(T0 + n * 86_400_000);
    setClock(() => w.clock.t);
    setCloudFetch(w.cloud.fetch);
    w.dep = await bootstrap("own");
    await w.enroll(w.dep.machine.enrollmentCode);
    w.web = await webLogin(w.dep.admin.token);
    w.clock.t += DEFAULTS.stepUpMaxAgeMs + 1;
    return w;
  }

  async enroll(code: string): Promise<void> {
    const r = await ok(call("POST", "/v1/enroll", {}, { code, name: "box", appVersion: "0.1.0", os: "linux", arch: "amd64" }), 201);
    this.id = r.device.deviceId;
    this.token = r.token;
    this.cloud.machineId = this.id;
    this.cloud.tags = { lunafold: this.id };
  }

  async end(): Promise<void> {
    for (const p of this.peers) p.close();
    await new Promise((r) => setTimeout(r, 10));
    setClock(null);
    setCloudFetch(null);
  }

  // -- the devices ----------------------------------------------------------------------------------

  private async live(token: string, role: "laptop" | "machine", bootId: string, extra: Json = {}): Promise<Live> {
    const peer = await connect("/v1/ws/device", { token });
    this.peers.push(peer);
    const hello = { type: "hello", role, instanceId: instanceId(), appVersion: "0.1.0", os: "linux", arch: "amd64", bootId, capabilities: ["power"], agents: [{ agent: "claude", auth: "subscription", version: "2.1.0" }], ...extra };
    this.has.set(peer, hello.agents);
    const welcome = await peer.request(hello);
    expect(welcome.type).toBe("welcome");
    return { peer, welcome, deviceId: role === "machine" ? this.id : this.dep.laptop.device.deviceId };
  }

  /** The server connects and reports. `bootId`: which of its systems it is, a letter for each. */
  async server(system = "a", report: PowerReport | null = this.hetzner(), extra: Json = {}): Promise<Live> {
    const s = await this.live(this.token, "machine", boot(system), extra);
    if (report !== null) await this.says(s, { power: report });
    return s;
  }

  /** The owner's laptop, which has adopted the server unless `powers` says otherwise. */
  async laptop(powers: Json[] = [this.adopts()], token = this.dep.laptop.token, extra: Json = {}): Promise<Live> {
    const l = await this.live(token, "laptop", boot("9"), extra);
    await this.says(l, { powers });
    return l;
  }

  /** `device.status`; the router takes one in five seconds. */
  async says(d: Live, status: Json): Promise<void> {
    this.clock.t += DEFAULTS.deviceStatusMinIntervalMs;
    const agents = status["agents"] ?? this.has.get(d.peer) ?? [];
    this.has.set(d.peer, agents);
    d.peer.send({ type: "device.status", status: { sync: { state: "idle", namespaces: [], guards: [] }, agents, diskFreeBytes: 1e11, uptimeS: 1, warnings: [], ...status } });
    await this.alive(d.peer);
  }

  hetzner = (more: Partial<PowerReport> = {}): PowerReport => {
    const { programs: _, ...r } = hetznerPlan as unknown as PowerReport;
    return { ...r, plan: { ...r.plan!, machineId: this.id } as PowerReport["plan"], ...more };
  };
  aws = (more: Partial<PowerReport> = {}): PowerReport => ({ ...(awsPlan as unknown as PowerReport), plan: { ...awsPlan.plan, machineId: this.id, localDisks: "no" } as PowerReport["plan"], off: true, restart: true, ...more });
  adopts = (report: PowerReport = this.hetzner()): Json => ({ machineId: this.id, planHash: report.planHash });

  /** A sign of life. After its answer everything that the router sent before is there. */
  alive = (p: Peer): Promise<Json> => p.request({ type: "lease.renew", leases: this.leases(p).map(({ sid, epoch }) => ({ sessionId: sid, epoch })) });

  /** Closes the connection, and waits until the router has seen it. */
  async cut(d: Live): Promise<void> {
    d.peer.close();
    this.peers = this.peers.filter((p) => p !== d.peer);
    await soon(async () => expect(await withApp((app) => app.devices.get(d.deviceId)?.closedAt ?? null)).not.toBeNull());
  }

  // -- time -----------------------------------------------------------------------------------------

  /** Time passes for all: every open connection says that it lives but those in `silent`, and the alarm rings. */
  async pass(ms: number, silent: Live[] = []): Promise<void> {
    for (let left = ms; left > 0; left -= TICK) {
      this.clock.t += Math.min(left, TICK);
      for (const p of this.peers) if (p.closed === null && !silent.some((s) => s.peer === p)) await this.alive(p);
      await runDurableObjectAlarm(stub());
    }
  }

  // -- the owner ------------------------------------------------------------------------------------

  owner = (): Who => ({ cookie: this.web.cookie });
  /** Face ID: from now on for some minutes the page may do what costs money. */
  unlock = () => stepUp(this.web);
  post = (path: string, body: Json = {}, who: Who = this.owner()): Promise<Response> => call("POST", path, who, body);
  /** `stop`, `start`, `restart` or `start-key`. */
  tap = (what: string, body: Json = {}, who?: Who): Promise<Response> => this.post(`/v1/machines/${this.id}/${what}`, body, who);
  status = (): Promise<Json> => ok(call("GET", "/v1/machine", this.owner()));
  power = async (): Promise<Json> => (await this.status()).power;
  warnings = async (code: string): Promise<Json[]> => (await ok(call("GET", "/v1/status", this.owner()))).warnings.filter((x: Json) => x.code === code);
  record = (id = this.id): Promise<string | null> => withApp((app) => app.db.one<{ data: string }>("SELECT data FROM power WHERE id = ?", id)?.data ?? null);
  async page(): Promise<Peer> {
    const { peer } = await viewer(this.web.cookie, ["status"]);
    this.peers.push(peer);
    return peer;
  }

  // -- sessions -------------------------------------------------------------------------------------

  /** The owner starts a session with a prompt on the server; the request id. */
  async create(deviceId = this.id, prompt: string | null = "go", agent = "claude"): Promise<string> {
    const body = { idempotencyKey: key(++n), agent, spaceId: this.dep.space.spaceId, cwd: "", deviceId, prompt: prompt === null ? null : [{ type: "text", text: prompt }] };
    return (await ok(this.post("/v1/sessions", body), 202)).requestId;
  }
  /** The device takes the `session.create`, and its reply runs, or `waits` for its project. */
  async takes(d: Live, requestId: string, waits = false): Promise<Reply> {
    const create = await d.peer.wait((m) => m.type === "session.create" && m.requestId === requestId, "session.create");
    d.peer.send({ type: "ack", replyTo: create.id });
    const sid = `0f500000-0000-4000-8000-${String(++n).padStart(12, "0")}`;
    const at = this.clock.t;
    this.agents.set(sid, create.agent);
    const session = { sessionId: sid, agent: create.agent, spaceId: this.dep.space.spaceId, cwd: "", title: null, kind: "acp", stateSync: "full", stateBytes: null, updatedAt: at, createdAt: at, attached: null, requestId };
    expect(await d.peer.request({ type: "session.register", session })).toMatchObject({ type: "ack" });
    const r = { sid, epoch: create.lease.epoch };
    this.holds(d, r);
    if (create.prompt !== null) await this[waits ? "waits" : "begins"](d, r, create.prompt.promptId);
    return r;
  }
  /** From now on `d` renews this lease with each sign of life. */
  holds = (d: Live, r: Reply): void => void this.held.set(d.peer, [...this.leases(d.peer), r]);
  reply = async (d: Live): Promise<Reply> => this.takes(d, await this.create(d.deviceId));
  private readonly turns = new Map<string, number>();
  private readonly agents = new Map<string, string>();
  private turnOf = (sid: string): string => `${sid}:${this.turns.get(sid) ?? 0}`;
  async begins(d: Live, { sid, epoch }: Reply, promptId: string | null = null): Promise<void> {
    this.turns.set(sid, (this.turns.get(sid) ?? 0) + 1);
    const turnId = this.turnOf(sid);
    await this.event(d, sid, epoch, `turn:${turnId}`, "turn.started", { turnId, promptId, source: promptId === null ? "terminal" : "web", prompt: null });
    await this.stores(d, sid);
    expect(await d.peer.request({ type: "session.state", sessionId: sid, epoch, state: "running" })).toMatchObject({ type: "ack" });
  }
  /** The device has the message, and its project is not ready there yet (environment.md §10.1). */
  async waits(d: Live, { sid, epoch }: Reply, promptId: string): Promise<void> {
    this.turns.set(sid, (this.turns.get(sid) ?? 0) + 1);
    const turnId = this.turnOf(sid);
    await this.event(d, sid, epoch, `turn:${turnId}`, "turn.started", { turnId, promptId: null, source: "viewer", prompt: null, waits: promptId });
    expect(await d.peer.request({ type: "session.state", sessionId: sid, epoch, state: "running" })).toMatchObject({ type: "ack" });
  }
  async ends(d: Live, { sid, epoch }: Reply): Promise<void> {
    const turnId = this.turnOf(sid);
    await this.event(d, sid, epoch, `turn:${turnId}:end`, "turn.ended", { turnId, stopReason: "end_turn", error: null });
    await this.stores(d, sid);
    expect(await d.peer.request({ type: "session.state", sessionId: sid, epoch, state: "idle" })).toMatchObject({ type: "ack" });
  }
  /** The device stores the conversation as it is now: with it goes the message of a reply that ended (modes.md §4, D-605). */
  private async stores(d: Live, sid: string): Promise<void> {
    const version = await withApp((app) => app.sessions.transcript(app.sessions.get(sid)!)?.version);
    await storeConversation(d.peer, sid, `${++n}\n`, version, this.agents.get(sid));
  }
  private async event(d: Live, sid: string, epoch: number, eventKey: string, type: string, data: Json): Promise<void> {
    const events = [{ eventKey, type, ts: this.clock.t, contentHash: await sha256Hex(JSON.stringify(data)), data }];
    expect(await d.peer.request({ type: "session.events", sessionId: sid, epoch, events })).toMatchObject({ type: "ack" });
  }
  /** The device says again what it has of a session; `behind`: also a part that the router lacks (stream.md §7.5). */
  async registers(d: Live, sid: string, behind: boolean, stateSync = "full", more: Json = {}): Promise<void> {
    const at = this.clock.t;
    const session = { sessionId: sid, agent: "claude", spaceId: this.dep.space.spaceId, cwd: "", title: null, kind: "acp", stateSync, stateBytes: null, updatedAt: at, createdAt: at, attached: null, ...(behind && { behind }), ...more };
    expect(await d.peer.request({ type: "session.register", session })).toMatchObject({ type: "ack" });
  }
  /** The router had no room for that part, so the session goes nowhere (modes.md §4.1, D-811). */
  async noRoom(d: Live, { sid, epoch }: Reply): Promise<void> {
    await this.event(d, sid, epoch, `room:${++n}`, "session.error", { error: { code: "insufficient_storage", message: "the router is full", retryable: false, details: { limitName: "storageBudgetBytes" } } });
    await this.registers(d, sid, true);
  }
  /**
   * The server ends a session itself, as it does in the step `save`. `midTurn`: its reply was cut. `stored`: it names the
   * conversation as its flush left it.
   */
  async releases(d: Live, r: Reply, midTurn = false, reason = "shutdown", stored = false): Promise<void> {
    this.held.set(d.peer, this.leases(d.peer).filter((x) => x.sid !== r.sid));
    const continuation = { needed: midTurn, reason, turnState: midTurn ? "mid_turn" : "idle", turnId: midTurn ? this.turnOf(r.sid) : null, cutAt: this.clock.t, fromDeviceId: null };
    const transcript = stored ? await withApp((app) => app.sessions.transcript(app.sessions.get(r.sid)!)) : null;
    const answer = await d.peer.request({ type: "lease.release", sessionId: r.sid, epoch: r.epoch, continuation, resumeFrom: { agentSeq: 0, spaceSeqs: {}, transcript } });
    expect(answer).toMatchObject({ type: "ack" });
  }
  /** The device takes the lease that the router gives it, and its agent is there again. */
  async granted(d: Live, sid: string): Promise<Json> {
    const m = await d.peer.wait((x) => x.type === "lease.granted" && x.lease.sessionId === sid, "lease.granted");
    d.peer.send({ type: "ack", replyTo: m.id });
    this.holds(d, { sid, epoch: m.lease.epoch });
    expect(await d.peer.request({ type: "session.state", sessionId: sid, epoch: m.lease.epoch, state: "idle" })).toMatchObject({ type: "ack" });
    return m;
  }
  prompt = async (sid: string): Promise<Json> => ok(this.post(`/v1/sessions/${sid}/prompt`, { idempotencyKey: key(++n), content: [{ type: "text", text: "next" }] }), 202);
  session = (sid: string): Promise<Json> => ok(call("GET", `/v1/sessions/${sid}`, this.owner()));
  moves = (sid: string, to: string, when?: "now" | "turn_end"): Promise<Response> => runOn(this.web, sid, to, when);

  // -- an order -------------------------------------------------------------------------------------

  /** The next `device.poweroff` of a server. */
  async off(s: Live, step: string): Promise<Json> {
    const { order } = await s.peer.wait((m) => m.type === "device.poweroff" && m.order.step === step, `poweroff ${step}`);
    return order;
  }
  offState = (s: Live, orderId: string, step: string, state: string, more: Json = {}): Promise<Json> => s.peer.request({ type: "device.poweroff_state", state: { orderId, step, state, ...more } });
  /** The next `machine.power` of a laptop. */
  async order(l: Live, action: string): Promise<Json> {
    const { order } = await l.peer.wait((m) => m.type === "machine.power" && m.order.action === action, `power ${action}`);
    return order;
  }
  answers = (l: Live, order: Json, cls: string, state: string): Promise<Json> =>
    l.peer.request({ type: "machine.power_result", result: { orderId: order.orderId, result: { machineId: order.machineId, action: order.action, class: cls, state, message: "", at: this.clock.t } } });
  /** Every order that `p` has and no test took. */
  orders = (p: Peer): Json[] => p.messages.filter((m) => ["device.poweroff", "machine.power", "machine.key"].includes(m.type)).map((m) => m.order);

  /** From the tap on Stop to off, for a server where nothing runs. */
  async stops(s: Live, body: Json = {}): Promise<void> {
    await ok(this.tap("stop", body), 202);
    await this.goesOff(s);
  }
  async goesOff(s: Live): Promise<void> {
    const { orderId } = await this.off(s, "save");
    await this.offState(s, orderId, "save", "saved");
    await this.off(s, "off");
    await this.offState(s, orderId, "off", "off");
    await this.cut(s);
    expect((await this.power()).state).toBe("off");
  }
}

export const strange = () => newId("pwr_");
