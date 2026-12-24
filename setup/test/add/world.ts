// A world for `npx lunafold add` in memory: a clock that jumps, a server with an install.sh of its own, the hub behind the
// installed lunafold, and a screen that keeps what it was told, to be drawn at any width.
import type { AddOptions } from "../../src/add/args.ts";
import type { AddFailure, AddHubAnswer, AddIo, LineKind, ServerRecord, SshCall, SshEnd } from "../../src/add/io.ts";
import { run } from "../../src/add/run.ts";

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
const KEYS = "check os arch system family hostname cpus memory_mb disk_free_mb root docker hub registry clock_off_s image container files volumes version hub_there who device busy notes outcome end".split(" ");

interface JobLine {
  at: number;
  text: string;
  effect?: () => void;
}

export class Server {
  facts: Facts = { ...HEALTHY };
  /** How ssh gets in: with a key, with a password that somebody types, not at all, or with another key than last time. */
  door: "key" | "password" | "shut" | "changed" = "key";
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
  job: JobLine[] | null = null;
  /** The settings that an install brought. */
  settings: Record<string, string> = {};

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
    const seen: Facts = { ...this.facts, ...(this.facts.docker === "refused" && blind) };
    const all: Facts = { check: "1", busy, ...seen, outcome: this.outcome(seen), end: "1" };
    return KEYS.map((key) => `${key}=${all[key] ?? ""}\n`).join("");
  }

  /** The lines of an install: the one that is at work here, or a new one. */
  install(settings: Record<string, string>, docker: boolean, password: boolean): JobLine[] {
    this.settle();
    if (this.job !== null) return this.job;
    const outcome = this.outcome();
    const all = { ...this.settings, ...settings };
    const same = JSON.stringify(all) === JSON.stringify(this.settings);
    const device = password && this.facts.device ? `device=${this.facts.device}\n` : "";
    if (outcome === "connected" && same) return [{ at: 0, text: `step=look\n${device}outcome=connected\n` }];
    if (outcome.startsWith("docker_") && outcome !== "docker_password" && !docker) return [{ at: 0, text: `outcome=${outcome}\n` }];
    const f = this.facts;
    if (f.container === "running" && same) {
      // It runs with these settings already, so it is left alone.
      return [device, "step=image\n", "step=files\n", "step=start\n", "outcome=done\n"].map((text) => ({ at: 0, text }));
    }
    this.started++;
    this.settings = all;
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
        Object.assign(f, { container: "running", volumes: "yes", who: "connecting" });
        this.#world.hub.started(this.settings.LUNAFOLD_ENROLL_CODE);
      });
    if (done) tell("outcome=done\n");
    return lines;
  }
}

/** The hub, as the installed lunafold tells about it. */
export class Hub {
  server: AddHubAnswer["server"];
  /** Answers in place of the next calls. */
  failures: (AddFailure | null)[] = [];
  connects: string[] | null = null;
  codes: { name: string; address: string }[] = [];
  /** How long a server needs until the hub shows it. */
  takes = 4_000;
  asked = 0;
  /** The name that it gives the next new server, instead of the one that was asked for. */
  names: string | null = null;
  /** How many of the next codes somebody else ends before their server is there. */
  ends = 0;
  #used = new Set<string>();
  #ready: { at: number; code: string | undefined } | null = null;

  readonly #world: World;
  constructor(world: World) {
    this.#world = world;
  }

  /** The container has started, with a code that it may not have used yet. */
  started(code: string | undefined): void {
    this.#ready = { at: this.#world.clock.time + this.takes, code };
  }
  settle(): void {
    const { facts } = this.#world.server;
    if (this.#ready === null || this.#world.clock.time < this.#ready.at) return;
    const { code } = this.#ready;
    this.#ready = null;
    if (code !== undefined && !this.#used.has(code)) {
      this.#used.add(code);
      if (this.ends-- > 0 || (this.server !== undefined && this.connects === null)) return void (facts.who = "refused");
      this.server = { deviceId: `dev_${this.#used.size}`, name: this.names ?? this.codes.at(-1)?.name ?? "", state: "ready" };
      this.connects = null;
    } else if (this.server !== undefined) this.server.state = "ready";
    if (this.server !== undefined) Object.assign(facts, { who: "connected", device: this.server.deviceId });
  }
  status(): AddHubAnswer | AddFailure {
    this.#world.server.settle();
    this.settle();
    this.asked++;
    const failure = this.failures.shift();
    if (failure) return failure;
    return { hub: HUB, connects: this.connects ?? (this.server === undefined ? ["server", "line"] : []), ...(this.server && { server: { ...this.server } }) };
  }
  code(name: string, address: string) {
    this.#world.server.settle();
    this.settle();
    const failure = this.failures.shift();
    if (failure) return failure;
    if (this.server !== undefined && this.connects === null) {
      return { error: { code: "server_there", message: `This hub has a server already: ${this.server.name}.`, server: this.server.name } };
    }
    this.codes.push({ name, address });
    return { code: `${CODE.slice(0, -2)}${String(this.codes.length).padStart(2, "0")}`, expiresAt: this.#world.clock.time + 3_600_000, addId: "add_01mc4y8n7q2r5s8t1v4w7x0y3z" };
  }
}

type Event = { kind: LineKind | "wait" | "ask" | "raw"; text: string; answer?: string };

export class World {
  readonly clock = new Clock();
  readonly server: Server = new Server(this);
  readonly hub: Hub = new Hub(this);
  readonly events: Event[] = [];
  /** What the owner types, one after the other: "" is Enter, null the end of the input. */
  answers: (string | null)[] = [];
  terminal = true;
  /** On a Mac the limit of a call goes on while the computer sleeps. Elsewhere it waits. */
  limitsRun = false;
  env: Record<string, string> = {};
  platform = "darwin";
  sockets = "/Users/sam/.lunafold/ssh";
  record: ServerRecord = { done: {} };
  /** How each sign-in ends. */
  signIns: boolean[] = [];
  logins: string[] = [];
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
      env: this.env,
      platform: this.platform,
      clock: {
        now: clock.now,
        sleep: async (ms) => {
          await this.#next("sleep");
          await clock.sleep(ms);
        },
      },
      release: async () => ({ script: SCRIPT, image: IMAGE }),
      hub: async () => {
        await this.#next("hub");
        clock.time += 300;
        return hub.status();
      },
      code: async (name, address) => {
        await this.#next("code");
        return hub.code(name, address);
      },
      login: async (agent, address) => {
        this.logins.push(`${agent} ${address}`);
        this.events.push({ kind: "raw", text: "    (the agent's own sign-in)\n" });
        if (await this.#next("login")) return false;
        clock.time += 30_000;
        return this.signIns.shift() ?? true;
      },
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
    const { server, clock } = this;
    if (args[0] === "-G") {
      onOutput?.("host build-box\nuser sam\nhostname 203.0.113.7\nport 22\n");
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
    if (await next(command.startsWith("sh") ? (stdin.includes("--check") ? "look" : "install") : command.slice(0, 4))) return ended;
    const quiet = args.includes("BatchMode=yes");
    if (!this.shared) {
      clock.time += 800;
      if (server.away > 0 || server.door === "shut") {
        server.away--;
        return { status: 255, errors: "ssh: connect to host 203.0.113.7 port 22: Connection refused\r\n" };
      }
      if (server.door === "changed") return { status: 255, errors: "@ WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED! @\r\nHost key verification failed.\r\n" };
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
    if (stdin.startsWith("umask 077")) {
      server.envFile = /printf '%s\\n' (.*) > /.exec(stdin)?.[1] ?? null;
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
    for (const line of server.install(Object.fromEntries(pairs), docker, terminal === true)) {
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
      if (onOutput?.(terminal ? line.text.replace("\n", "\r\n") : line.text) === true) break;
    }
    return { status: 0, errors: "" };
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
  /** The screen as setup draws it: a margin, a mark, at most 64 columns, and no command broken. Waits go again on a terminal. */
  drawn(columns: number): string {
    return draw(this.events, columns);
  }
}

const MARKS: Partial<Record<Event["kind"], string>> = { done: "✓", note: "!", stop: "×", wait: "⠋", full: "○ ●", almost: "○ ◕" };

function wrap(text: string, width: number): string[] {
  const lines: string[] = [];
  for (const word of text.split(" ")) {
    const line = lines.at(-1);
    if (line === undefined || line.length + 1 + word.length > width) lines.push(word);
    else lines[lines.length - 1] = `${line} ${word}`;
  }
  return lines;
}

/** In a small window a wait loses its last sentence, then its last letters. */
function short(words: string, width: number): string {
  const sentences = words.split(/(?<=\.) /);
  while (sentences.length > 1 && sentences.join(" ").length > width) sentences.pop();
  return sentences.join(" ").slice(0, width);
}

function draw(events: readonly Event[], columns: number): string {
  let out = "";
  let last = false;
  const print = (line: string) => (out += `${line.trimEnd()}\n`);
  for (const { kind, text, answer } of events) {
    const mark = MARKS[kind];
    const pad = mark === undefined ? (last || kind === "step" ? 2 : 4) : mark.length + 3;
    const width = Math.min(columns - 4, 64) - (pad - 2);
    if (kind === "raw") out += text.replaceAll("\r", "");
    else if (kind === "command") print(`${" ".repeat(pad)}${text}`);
    else if (kind === "wait") print(`  ${mark} ${short(text, columns - 5)}`);
    else if (kind === "program") print(`    server: ${text}`);
    else {
      last ||= kind === "full" || kind === "almost";
      if (kind === "step" || kind === "full" || kind === "almost") print("");
      const words = kind === "full" ? `Full moon: ${text}` : kind === "almost" ? `Almost full: ${text}` : answer === undefined ? text : `${text} ${answer}`;
      wrap(words, width).forEach((line, i) => print(i === 0 && mark !== undefined ? `  ${mark} ${line}` : `${" ".repeat(pad)}${line}`));
    }
  }
  return out;
}
