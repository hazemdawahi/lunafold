// A world for `npx lunafold add` in memory: a clock that jumps, a server with an install.sh of its own, the hub behind the
// installed lunafold, and a screen that keeps what it was told, to be drawn at any width.
import type { GpuReport } from "../../../contracts/ts/src/index.ts";
import type { AddOptions } from "../../src/add/args.ts";
import type { AddFailure, AddHubAnswer, AddHubServer, AddIo, LineKind, ServerAsks, ServerRecord, ServerTrusted, SshCall, SshEnd } from "../../src/add/io.ts";
import { GPU_LOOK } from "../../src/add/facts.ts";
import { DEFAULTS } from "../../src/add/io.ts";
import { screenOf } from "../../src/add/main.ts";
import { run } from "../../src/add/run.ts";
import { consoleOutput } from "../../src/io/output.ts";
import type { Prompter, TrustNo } from "../../src/io/types.ts";
import { lay, lookOf } from "../../src/ui/look.ts";
import { vi } from "vitest";

export const HUB = "https://lunafold-k3x9q2.sam.workers.dev";
export const IMAGE = `ghcr.io/hazemdawahi/lunafold-machine:0.2.0@sha256:${"9c1f0a7d".repeat(8)}`;
export const CODE = "lfe_EXAMPLEenrollCODEexampleENROLLcodeEXAMPLE00";
export const KEY = "sk-ant-api03-EXAMPLEkeyEXAMPLEkeyEXAMPLEkey-x7Qa";
export const SCRIPT = "# install.sh of this test\nlunafold_install() { :; }\n";
const NIGHT = 9 * 3_600_000;

export class Clock {
  time = 1_797_431_405_000;
  now = (): number => this.time;
  /** Lets everything that waits go on once. */
  readonly turn = (): Promise<void> => new Promise((resolve) => setImmediate(resolve));
  sleep = async (ms: number): Promise<void> => {
    this.time += ms;
    await this.turn();
  };
}

/** What install.sh finds out, before its outcome. */
export type Facts = Record<string, string>;
const HEALTHY: Facts = {
  os: "linux",
  arch: "amd64",
  system: "Ubuntu 24.04",
  family: "apt",
  hostname: "web-1",
  cpus: "4",
  memory_mb: "7941",
  disk_free_mb: "71680",
  root: "sudo",
  docker: "missing",
  hub: "yes",
  registry: "yes",
  clock_off_s: "0",
  image: "unknown",
  container: "unknown",
  files: "no",
  volumes: "unknown",
};
const KEYS = "check os arch system family hostname cpus memory_mb disk_free_mb root docker hub registry clock_off_s image container files volumes version hub_there who device busy home_ip home_gateway at_home notes outcome end".split(" ");

/** What ssh says where it does not get in. */
const NO_WAY = {
  nameless: "ssh: Could not resolve hostname build-box: nodename nor servname provided, or not known\r\n",
  off: "ssh: connect to host 203.0.113.7 port 22: Operation timed out\r\n",
  shut: "ssh: connect to host 203.0.113.7 port 22: Connection refused\r\n",
  foreign: "sam@203.0.113.7: Permission denied (publickey).\r\n",
  odd: "kex_exchange_identification: Connection closed by remote host\r\n",
  changed: "@ WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED! @\r\nHost key verification failed.\r\n",
};

interface JobLine {
  at: number;
  /** A function: what is so once the time has come. */
  text: string | (() => string);
  effect?: () => void;
}

export class Server {
  facts: Facts = { ...HEALTHY };
  /** How ssh gets in: with a key, with a password that somebody types, or not at all, for one of these reasons. */
  door: "key" | "password" | keyof typeof NO_WAY = "key";
  /** Answers instead of install.sh. */
  says: ((what: "look" | "install") => string | null) | null = null;
  /** What it takes and never answers. */
  silent: "look" | "install" | null = null;
  /** The connection breaks after so many more pieces of output of an install; each number is used once. */
  cuts: number[] = [];
  /** How often it cannot be reached after a break. */
  away = 0;
  /** What an install ends with, instead of `done`, and why. */
  ends: { at: "docker" | "image" | "files" | "start"; outcome: string; reason?: string } | null = null;
  sudoSays = "[sudo] password for sam: ";
  started = 0;
  dockerInstalls = 0;
  /** `~/.lunafold/install.env`, while it is there. */
  envFile: string | null = null;
  /** `~/.lunafold/trust.json`, while it is there. */
  trustFile: string | null = null;
  job: JobLine[] | null = null;
  /** The settings that an install brought. */
  settings: Record<string, string> = {};
  /** The id that its volume has; null: the hub does not take it any more. Not set: it is the first server that the hub has. */
  id: string | null | undefined;
  /** What `gpu.sh look` says there; null: nothing, as where it cannot run. */
  gpu: { state: string; needs?: string } | null = { state: "none" };
  /** Lunafold runs there and never says who it is. */
  mute = false;
  /** The public half of its day key, which its volume has. */
  day = "";
  /** Its volume has a list, also one that does not count any more. */
  had = false;
  /** How often its runner says nothing yet when it is asked for its keys, and what it says instead of them. */
  slow = 0;
  keys: string | null = null;
  /** What it says to a list, instead of taking it. */
  noList: string | null = null;
  /** The sign-ins that its volume has, and since when. */
  signedIn: { agent: string; at: number }[] = [];

  readonly #world: World;
  constructor(world: World) {
    this.#world = world;
  }

  /** What the time that has passed did to a running install. */
  settle(): void {
    while (this.job !== null && this.job.length > 0) {
      const next = this.job.find((l) => l.effect !== undefined);
      if (next === undefined || next.at > this.#world.clock.time) break;
      const { effect } = next;
      delete next.effect;
      effect?.();
    }
    if (this.job !== null && (this.job.at(-1)?.at ?? 0) <= this.#world.clock.time) this.job = null;
  }

  outcome(f = this.facts): string {
    if (f.outcome) return f.outcome;
    if (this.job !== null) return "busy";
    const up = f.container === "running";
    if (up && f.who === "connected") return "connected";
    if (f.docker === "missing") return f.family === "apt" ? "docker_missing" : "docker_by_hand";
    if (f.docker === "stopped") return "docker_stopped";
    if (f.docker === "refused") return "docker_password";
    if (f.container === "older" || f.container === "stopped") return f.container;
    return up || f.files === "yes" ? "not_connected" : "ready";
  }

  look(): string {
    this.settle();
    const busy = this.job !== null ? "yes" : "no";
    // Where sudo asks for a password, Docker tells a look nothing.
    const blind = { image: "unknown", container: "unknown", volumes: "unknown", version: "", who: "", device: "" };
    const seen: Facts = { ...this.facts, ...(this.facts.docker === "refused" && blind), ...(this.mute && { who: "", device: "" }) };
    const all: Facts = { check: "1", busy, ...seen, outcome: this.outcome(seen), end: "1" };
    return KEYS.map((key) => `${key}=${all[key] ?? ""}\n`).join("");
  }

  /** The lines of an install: the one that is at work here, or a new one. `gpu`: it says something of the graphics card. */
  install(settings: Record<string, string>, docker: boolean, password: boolean, gpu = false): JobLine[] {
    this.settle();
    if (this.job !== null) return this.job;
    const outcome = this.outcome();
    const all = { ...this.settings, ...settings };
    const same = JSON.stringify(all) === JSON.stringify(this.settings);
    const device = password && this.facts.device ? `device=${this.facts.device}\n` : "";
    if (outcome === "connected" && same && !gpu) return [{ at: 0, text: `step=look\n${device}outcome=connected\n` }];
    if (outcome.startsWith("docker_") && outcome !== "docker_password" && !docker) return [{ at: 0, text: `outcome=${outcome}\n` }];
    const f = this.facts;
    // The end of an install that started Lunafold, or found it started.
    const told = () => (this.mute ? "who=\ndevice=\n" : `who=${f.who ?? ""}\ndevice=${f.device ?? ""}\n`);
    if (f.container === "running" && same) {
      // It runs with these settings already, so it is left alone.
      return [device, "step=image\n", "step=files\n", "step=start\n", told, "outcome=done\n"].map((text) => ({ at: 0, text }));
    }
    this.started++;
    this.settings = all;
    if (f.device && this.id !== null) this.id = f.device;
    const lines: JobLine[] = [];
    let at = this.#world.clock.time;
    const tell = (text: string, took = 0, effect?: () => void) => lines.push({ at: (at += took), text, effect });
    const step = (name: "docker" | "image" | "files" | "start", took: number, said: string, effect: () => void): boolean => {
      tell(`step=${name}\n`);
      if (this.ends?.at === name) {
        if (this.ends.reason !== undefined) tell(`reason=${this.ends.reason}\n`, took);
        tell(`outcome=${this.ends.outcome}\n`);
        return false;
      }
      tell(`> ${said}\n`, took, effect);
      return true;
    };
    this.job = lines;
    const dockerThere = f.docker === "ok" || f.docker === "sudo" || f.docker === "refused";
    if (docker && !dockerThere) {
      const works = step("docker", f.docker === "missing" ? 41_000 : 3_000, "Setting up docker.io (29.1.3-0ubuntu1) ...", () => {
        if (f.docker === "missing") this.dockerInstalls++;
        Object.assign(f, { docker: password ? "refused" : "sudo", image: "no", container: "none", volumes: f.volumes === "unknown" ? "no" : f.volumes });
      });
      if (!works) return lines;
    }
    if (device !== "") tell(device);
    const done =
      step("image", 38_000, "0.2.0: Pull complete", () => void (f.image = "yes")) &&
      step("files", 0, "", () => void Object.assign(f, { files: "yes", hub_there: HUB.slice(8) })) &&
      step("start", 2_000, "Container lunafold-machine  Started", () => {
        // A new volume has new keys, and no list.
        if (f.volumes !== "yes") Object.assign(this, { id: null, day: "", had: false });
        else this.had ||= f.who !== "" && f.who !== "waits";
        Object.assign(f, { container: "running", volumes: "yes", who: "connecting", device: "" });
        this.#world.hub.started(this);
      });
    if (done) {
      const { hub } = this.#world;
      tell("", Math.min(hub.takesFor(this), DEFAULTS.serverJoinWaitS * 1000), () => hub.settle());
      lines.push({ at, text: told });
      tell("outcome=done\n");
    }
    return lines;
  }

  /** `lunafold runner keys`. One that was let go of has made new ones; `--new` makes them anyway. */
  runnerKeys(renew = false): string {
    this.settle();
    if (this.facts.container !== "running" || this.slow-- > 0) return "";
    if (this.keys !== null) return this.keys;
    if (this.day === "" || this.facts.who === "refused" || renew) {
      this.day = `day-${++this.#world.hub.days}`;
      this.had = false;
    }
    const { who, device } = this.facts;
    return `${JSON.stringify({ v: 1, day: this.day, seal: "seal", hostname: this.facts.hostname, ...(who === "connected" && { workspace: "dep_1", device }) })}\n`;
  }
  /** `lunafold runner trust`: it takes a list that names its own key. */
  runnerTrust(input: string): string {
    if (this.noList !== null) return this.noList;
    const { device, list } = JSON.parse(input) as { device: string; list: { text: string } };
    if ((JSON.parse(list.text) as Record<string, string>)[device] !== this.day) return '{"ok":false,"reason":"not_me"}\n';
    this.id = device;
    Object.assign(this.facts, { who: "connecting", device: "" });
    this.#world.hub.started(this);
    return '{"ok":true}\n';
  }
}

/** The hub, as the installed lunafold tells about it. */
export class Hub {
  /** Its servers, in the order in which they came. */
  servers: AddHubServer[] = [];
  /** Answers in place of the next calls. */
  failures: (AddFailure | null)[] = [];
  /** The newest list: the key of each server by its id. */
  readonly list = new Map<string, string>();
  days = 0;
  /** What a server gets; not set by a program from before the yes to it. */
  folder: AddHubAnswer["folder"] = { projects: 31, bytes: 2_100_000_000 };
  /** The keys of servers that this computer removed. */
  readonly dropped = new Set<string>();
  /** Every server that is asked for its keys has a list of another workspace. */
  otherWorkspace = false;
  /** What the program was asked about a server, in the order of the asks, and how often the owner had to answer. */
  asks: ServerAsks[] = [];
  yeses = 0;
  /** How long a server needs until the hub shows it. */
  takes = 4_000;
  asked = 0;
  /** The name that it gives the next new server, instead of the one that was asked for. */
  names: string | null = null;
  /** How long it takes until it hears of a sign-in. */
  hears = 2_000;
  /** How the first server's GPU is, from so long after an install on, one after the other; `away` while it restarts. */
  gpu: { after: number; is?: GpuReport; away?: true }[] = [];
  #installedAt = Infinity;
  /** The servers whose key a recovery ended. */
  readonly lost = new Set<string>();
  readonly #ready = new Map<Server, number>();
  /** The computers that have this hub. */
  readonly worlds: World[];

  constructor(world: World) {
    this.worlds = [world];
  }
  get #now(): number {
    return (this.worlds[0] as World).clock.time;
  }
  /** The only server, in the tests that have one. */
  get server(): AddHubServer | undefined {
    return this.servers[0];
  }
  set server(server: AddHubServer | undefined) {
    this.servers = server === undefined ? [] : [server];
  }
  #idOf(there: Server): string | null {
    return there.id === undefined ? (this.server?.deviceId ?? null) : there.id;
  }

  /** The hub has a place for its key. Without one it asks nobody: it waits for a list, and says so at once. */
  #knows(there: Server): AddHubServer | undefined {
    const id = this.#idOf(there);
    return this.servers.find((s) => s.deviceId === id && !this.lost.has(s.deviceId));
  }
  takesFor(there: Server): number {
    return this.#idOf(there) === null ? 500 : this.takes;
  }
  started(there: Server): void {
    this.#ready.set(there, this.#now + this.takesFor(there));
    this.#installedAt = this.#now;
  }
  settle(): void {
    for (const [there, at] of this.#ready) {
      if (this.#now < at) continue;
      this.#ready.delete(there);
      const id = this.#idOf(there);
      const its = this.#knows(there);
      if (its !== undefined) its.state = "ready";
      Object.assign(there.facts, { who: its !== undefined ? "connected" : id === null && !there.had ? "waits" : "refused", device: id ?? "" });
    }
  }
  /** `lunafold trust server`: asks the owner once, and signs a list that names the server. */
  trust(asks: ServerAsks, yes: boolean, files: boolean): ServerTrusted | TrustNo {
    this.asks.push(asks);
    const { day, hostname } = asks.server as { day: string; hostname: string };
    if (this.otherWorkspace) return { ok: false, code: "other_hub", what: `${hostname} belongs to another workspace of Lunafold. It was not added`, fix: "take Lunafold off that server first" };
    if (this.dropped.has(day)) return { ok: false, code: "dropped", what: `${hostname} was removed here and has not heard of it yet. It was not added` };
    let server = this.servers.find((s) => this.list.get(s.deviceId) === day);
    if (server === undefined) {
      this.yeses++;
      if (!yes) return { ok: false, code: "no", what: `${asks.name ?? hostname} was not added. Lunafold stays there and waits` };
      const wished = this.names ?? asks.name ?? hostname;
      let name = wished;
      for (let k = 2; this.servers.some((s) => s.name.toLowerCase() === name.toLowerCase()); k++) name = `${wished} ${k}`;
      let n = 1;
      while (this.list.has(`dev_${n}`) || this.servers.some((s) => s.deviceId === `dev_${n}`)) n++;
      server = { deviceId: `dev_${n}`, name, state: "offline" };
      this.servers.push(server);
      this.list.set(server.deviceId, day);
    }
    const { deviceId, name } = server;
    return { ok: true, deviceId, name, files, send: { workspace: "dep_1", device: deviceId, list: { text: JSON.stringify(Object.fromEntries(this.list)), by: "dev_0", sig: "s" } } };
  }
  status(): AddHubAnswer | AddFailure {
    this.asked++;
    const all = this.#all();
    const failure = this.failures.shift();
    if (failure) return failure;
    const step = this.gpu.findLast(({ after }) => this.#installedAt + after <= this.#now);
    const servers = this.servers.map((s, n) => {
      const there = all.find((one) => this.#idOf(one) === s.deviceId);
      const agents = there?.signedIn.filter(({ at }) => at + this.hears <= this.#now).map(({ agent }) => agent) ?? [];
      return {
        ...s,
        signedIn: there?.settings.ANTHROPIC_API_KEY ? ["claude"] : agents,
        ...(n === 0 && step?.away && { state: "offline" as const }),
        ...(n === 0 && step && { gpu: step.is }),
      } as AddHubServer;
    });
    // `server` is the oldest one, which no add may take for its own.
    return { hub: HUB, connects: servers.length < DEFAULTS.machinesMax ? ["server", "line"] : [], ...(this.folder && { folder: this.folder }), ...(servers[0] && { server: servers[0], servers }) };
  }
  #all(): Server[] {
    const all = this.worlds.flatMap((w) => [...w.servers.values()]);
    for (const there of all) there.settle();
    this.settle();
    return all;
  }
}

type Event = { kind: LineKind | "wait" | "ask" | "raw"; text: string; answer?: string };

export class World {
  readonly clock: Clock;
  readonly hub: Hub;
  /** The servers by their addresses. */
  readonly servers = new Map<string, Server>();
  /** The one that most tests have. */
  readonly server: Server;
  readonly events: Event[] = [];
  /** What the owner types, one after the other: "" is Enter, null the end of the input. */
  answers: (string | null)[] = [];
  terminal = true;
  /** On a Mac the limit of a call goes on while the computer sleeps. Elsewhere it waits. */
  limitsRun = false;
  /** Sessions of our own, as in every test from before the switch (config.md §3). */
  sessions = true;
  /** What sleeps in this version is awake, as in every test from before the switch (launch.md §2); launch.test.ts takes it out. */
  env: Record<string, string> = { LUNAFOLD_TEST_HOOKS: "1", LUNAFOLD_AWAKE: "all" };
  platform = "darwin";
  sockets = "/Users/sam/.lunafold/ssh";
  record: ServerRecord = { done: {} };
  /** How each sign-in ends. */
  signIns: boolean[] = [];
  logins: string[] = [];
  /** The socket that each sign-in was given. */
  loginSockets: (string | null)[] = [];
  /** What the owner says when the program asks him about a server, and whether it gets his files. */
  yes = true;
  files = true;
  /** The networks that this computer is on for sure, as `ip gateway`. */
  networks = new Set<string>();
  /** Every call of ssh, as it was made. */
  readonly calls: SshCall[] = [];
  /** What was asked of the outside, in this order. */
  readonly trace: string[] = [];
  /** Called before each of those: a test stops the run there, or puts the computer to sleep. */
  before: ((what: string, n: number) => void) | null = null;
  locked = false;
  shared = false;
  stop = new AbortController();
  #step = 0;

  /** `beside`: another computer of the same hub. */
  constructor(beside?: World) {
    this.clock = beside?.clock ?? new Clock();
    this.hub = beside?.hub ?? new Hub(this);
    if (beside !== undefined) this.hub.worlds.push(this);
    this.server = new Server(this);
    if (beside === undefined) this.servers.set("sam@build-box", this.server);
  }
  /** The server at another address. The hub does not have it yet. */
  another(address: string, facts: Facts = {}): Server {
    const there = new Server(this);
    there.id = null;
    Object.assign(there.facts, { hostname: address.split("@").at(-1) }, facts);
    this.servers.set(address, there);
    return there;
  }

  /** One more thing that is asked of the outside. true: the run was stopped, and this is over. */
  async #next(what: string): Promise<boolean> {
    const { signal } = this.stop;
    this.trace.push(what);
    this.before?.(what, this.#step++);
    await this.clock.turn();
    return signal.aborted;
  }

  io(): AddIo {
    const { clock, hub } = this;
    const world = this;
    return {
      get terminal() {
        return world.terminal;
      },
      interrupted: this.stop.signal,
      env: { ...this.env, ...(this.sessions && { LUNAFOLD_SESSIONS: "on" }) },
      platform: this.platform,
      clock: {
        now: clock.now,
        sleep: async (ms) => {
          await this.#next("sleep");
          await clock.sleep(ms);
        },
      },
      release: async () => ({ script: SCRIPT, gpu: "# gpu.sh of this test\n", image: IMAGE }),
      hub: async () => {
        await this.#next("hub");
        clock.time += 300;
        return hub.status();
      },
      trust: async (asks) => {
        await this.#next("yes");
        this.events.push({ kind: "raw", text: "    (the program asks the owner)\n" });
        return hub.trust(asks, this.yes, this.files);
      },
      login: async (agent, address, socket) => {
        this.logins.push(`${agent} ${address}`);
        this.loginSockets.push(socket);
        this.events.push({ kind: "raw", text: "    (the agent's own sign-in)\n" });
        return this.#login(agent, this.servers.get(address) ?? this.server);
      },
      atHome: async (ip, gateway) => this.networks.has(`${ip} ${gateway}`),
      record: {
        read: async () => structuredClone(this.record),
        write: async (r) => {
          await this.#next("record");
          this.record = structuredClone(r);
        },
      },
      lock: async () => {
        if (this.locked) return null;
        this.locked = true;
        return async () => {
          this.locked = false;
        };
      },
      sockets: async () => this.sockets,
      ssh: (call) => this.#ssh(call),
      line: (kind, text) => void this.events.push({ kind, text }),
      wait: (words) => {
        this.events.push({ kind: "wait", text: words });
        return () => undefined;
      },
      ask: async (question, hidden) => {
        await this.#next("ask");
        clock.time += 5_000;
        const answer = this.answers.shift();
        if (answer === undefined) throw new Error(`nobody answers: ${question}`);
        this.events.push({ kind: "ask", text: question, answer: answer === null ? "(end)" : hidden ? "(hidden)" : answer || "(Enter)" });
        return answer;
      },
      raw: (text) => void this.events.push({ kind: "raw", text }),
    };
  }

  async #ssh(call: SshCall): Promise<SshEnd> {
    this.calls.push(call);
    const { args, stdin = "", onOutput, terminal } = call;
    const { clock } = this;
    const address = args.find((a) => this.servers.has(a)) ?? "sam@build-box";
    const server = this.servers.get(address) ?? this.server;
    if (args[0] === "-G") {
      const [user, host] = address.split("@");
      onOutput?.(`host ${host}\nuser ${user}\nhostname 203.0.113.7\nport 22\n`);
      return { status: 0, errors: "" };
    }
    if (args[0] === "-O") {
      this.shared = false;
      return { status: 0, errors: "Exit request sent.\r\n" };
    }
    const command = args.at(-1) ?? "";
    const ended = { status: null, errors: "" };
    const since = clock.time;
    /** Ctrl-C, or on a Mac that slept: the limit of the call. */
    const next = async (what: string) => (await this.#next(what)) || (this.limitsRun && clock.time - since > (call.limitMs ?? Infinity));
    const asked = /lunafold runner (keys|trust)/.exec(command)?.[1] ?? (command.includes("trust.json") ? "file" : undefined);
    if (await next(asked !== undefined ? asked : command === GPU_LOOK ? "gpu" : command.startsWith("sh") ? (stdin.includes("--check") ? "look" : "install") : command.slice(0, 4))) return ended;
    const quiet = args.includes("BatchMode=yes");
    if (!this.shared) {
      clock.time += 800;
      if (server.away > 0) {
        server.away--;
        return { status: 255, errors: NO_WAY.shut };
      }
      if (server.door !== "key" && server.door !== "password") return { status: 255, errors: NO_WAY[server.door] };
      if (server.door === "password") {
        if (quiet || !terminal) return { status: 255, errors: "sam@203.0.113.7: Permission denied (publickey,password).\r\n" };
        clock.time += 6_000;
        this.events.push({ kind: "raw", text: "sam@203.0.113.7's password: \n" });
      }
      this.shared = args.some((a) => a.startsWith("ControlPath="));
    }
    if (command === "true") return { status: 0, errors: "" };
    if (command.startsWith("rm ")) {
      server.envFile = null;
      return { status: 0, errors: "" };
    }
    if (asked === "file") {
      server.trustFile = stdin;
      return { status: 0, errors: "" };
    }
    if (asked !== undefined) {
      if (terminal) {
        onOutput?.(server.sudoSays);
        if (await next("sudo")) return ended;
        onOutput?.("\r\n");
      }
      const input = terminal ? (server.trustFile ?? "") : stdin;
      if (asked === "trust") server.trustFile = null;
      const said = asked === "keys" ? server.runnerKeys(command.includes("runner keys --new")) : server.runnerTrust(input);
      if (said !== "") onOutput?.(terminal ? said.replaceAll("\n", "\r\n") : `Welcome to Ubuntu!\n${said}`);
      return { status: said === "" ? 1 : 0, errors: "" };
    }
    if (stdin.startsWith("umask 077")) {
      server.envFile = /printf '%s\\n' (.*) > /.exec(stdin)?.[1] ?? null;
      return { status: 0, errors: "" };
    }
    if (command === GPU_LOOK) {
      if (server.gpu === null) return { status: 127, errors: "" };
      const { state, needs = "" } = server.gpu;
      onOutput?.(`Welcome to Ubuntu!\ngpu_state=${state}\ngpu_reason=\ngpu_card=NVIDIA L4\ngpu_needs=${needs}\ngpu_line=A line.\n`);
      return { status: 0, errors: "" };
    }
    const look = stdin.includes("--check");
    if (server.silent === (look ? "look" : "install")) {
      clock.time += call.limitMs ?? Infinity;
      return ended;
    }
    const said = server.says?.(look ? "look" : "install");
    if (said !== undefined && said !== null) {
      onOutput?.(said);
      return { status: 0, errors: "" };
    }
    if (look) {
      clock.time += 3_000;
      onOutput?.(`Welcome to Ubuntu!\n${server.look()}`);
      return { status: 0, errors: "" };
    }

    const settings = (command.startsWith("sh -c") ? server.envFile : /printf '%s\\n' (.*?) \| /.exec(stdin)?.[1]) ?? "";
    server.envFile = null;
    // At the owner's terminal the work ends with its connection.
    const cut = (): void => {
      if (terminal) server.job = null;
    };
    if (terminal) {
      onOutput?.("step=password\r\n");
      onOutput?.(server.sudoSays);
      if (await next("sudo")) return ended;
      onOutput?.("\r\n");
    }
    const pairs = [...settings.matchAll(/'([A-Z_]+)=([^']*)'/g)].map((m) => [m[1] ?? "", m[2] ?? ""]);
    const docker = `${stdin}${command}`.includes("--install-docker");
    const gpu = / --(no-)?gpu/.test(`${stdin}${command}`);
    for (const line of server.install(Object.fromEntries(pairs), docker, terminal === true, gpu)) {
      if (await next("line")) {
        cut();
        return ended;
      }
      clock.time = Math.max(clock.time, line.at);
      server.settle();
      if (server.cuts[0] !== undefined && server.cuts[0]-- <= 0) {
        server.cuts.shift();
        this.shared = false;
        cut();
        return { status: 255, errors: "" };
      }
      const text = typeof line.text === "string" ? line.text : line.text();
      if (onOutput?.(terminal ? text.replaceAll("\n", "\r\n") : text) === true) break;
    }
    // The sign-in that the call asked for opens in it, once the server is in the hub, and its end is the end of the call.
    const agent = /--sign-in ([a-z]+)/.exec(command)?.[1];
    if (agent === undefined || server.facts.who !== "connected" || onOutput?.(`sign_in=${agent}\r\n`) === true) return { status: 0, errors: "" };
    this.logins.push(`${agent} in the install`);
    onOutput?.("    (the agent's own sign-in)\r\n");
    const works = await this.#login(agent, server);
    return this.stop.signal.aborted ? ended : { status: works ? 0 : 1, errors: "" };
  }

  /** An agent's own sign-in, with a person at it. */
  async #login(agent: string, server: Server): Promise<boolean> {
    if (await this.#next("login")) return false;
    this.clock.time += 30_000;
    const works = this.signIns.shift() ?? true;
    if (works) server.signedIn.push({ agent, at: this.clock.time });
    return works;
  }

  /** One run of the command. A second one on the same world is a second run on the same server. */
  async add(options: Partial<AddOptions> = {}): Promise<number> {
    this.stop = new AbortController();
    this.#step = 0;
    this.events.length = 0;
    this.trace.length = 0;
    this.calls.length = 0;
    return run({ address: "sam@build-box", yes: false, key: false, verbose: false, ...options }, this.io());
  }
  /** The computer sleeps for a night. */
  sleep(): void {
    this.clock.time += NIGHT;
  }

  /** Every line that stays, without the waits. */
  lines(): string[] {
    return this.events.filter((e) => e.kind !== "wait" && e.kind !== "raw").map((e) => e.text);
  }
  text(): string {
    return this.events.map((e) => `${e.text}${e.answer ?? ""}`).join("\n");
  }
  /** The screen as setup draws it. Waits go again on a terminal. */
  drawn(columns: number): string {
    return draw(this.events, columns);
  }
}

/** The events on setup's own screen, in a window without color. There a wait is a line, and a command stands in backticks. */
function draw(events: readonly Event[], columns: number): string {
  vi.stubEnv("NO_COLOR", "1").stubEnv("TERM", "xterm").stubEnv("LC_ALL", "en_US.UTF-8");
  let drawn = "";
  const stream = { isTTY: true, columns, rows: 24, on: () => stream, write: (s: string) => ((drawn += s), true) } as unknown as NodeJS.WriteStream;
  /** A question as io/prompt.ts shows it, with what was typed. */
  const asked = (answer = "") => async (question: string) => {
    stream.write(`${lay(lookOf(stream), `${question}:`).join("\n")} ${answer}\n`);
    return "";
  };
  const out = consoleOutput(stream, stream, { verbose: true });
  for (const { kind, text, answer } of events) {
    const screen = screenOf({ out, prompt: { interactive: true, text: asked(answer), secret: asked(answer) } as unknown as Prompter }, new AbortController());
    if (kind === "ask") void screen.ask(text);
    else if (kind === "wait") screen.wait(text);
    else if (kind === "raw") screen.raw(text);
    else screen.line(kind, text);
  }
  vi.unstubAllEnvs();
  return drawn.replaceAll("\r", "");
}
