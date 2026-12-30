// What `npx lunafold add` needs from outside: the program ssh, the installed lunafold, setup's record and lock, the clock
// and the screen. `nodeAddIo` is all of it but the screen, which its caller has (main.ts). This file is the only one of the
// folder that imports the contract package.
import { spawn } from "node:child_process";
import { join } from "node:path";
import { setTimeout as sleep } from "node:timers/promises";
import { type AddFailure, type AddHubAnswer, type AddHubServer, DEFAULTS, type EnrollmentCodeResponse } from "../../../contracts/ts/src/index.ts";
import { MACHINE_IMAGE_REF } from "../../../contracts/ts/src/machine-provider.ts";
import { childEnv, endOnWindows, nodeExec, programOnWindows } from "../io/exec.ts";
import { nodeFs } from "../io/fs.ts";
import { atHome } from "../lib/at-home.ts";
import { openDataWay } from "../lib/data-key.ts";
import type { KnownServer } from "../lib/which-server.ts";
import { onWindows, WINDOWS_PROGRAMS } from "../lib/windows.ts";
import type { AddOptions } from "./args.ts";

export { type AddFailure, type AddHubAnswer, type AddHubServer, DEFAULTS, type EnrollmentCodeResponse, MACHINE_IMAGE_REF };
export { type AgentProfile, agentsOn } from "../../../contracts/ts/src/agent-profiles.ts";
export { agreement, type AgreementPart, SERVER_ADDRESS } from "../../../contracts/ts/src/server-add.ts";

/**
 * What a line of the screen is; the screen gives each its mark. `command` is one command or link to copy, never broken.
 * `step` stands over another program's screen. `full` and `almost` are the last line, with the row of moons before it.
 * `program` is a line of another program, for --verbose alone.
 */
export type LineKind = "done" | "note" | "stop" | "info" | "command" | "step" | "full" | "almost" | "program";

/** One call of the program ssh. */
export interface SshCall {
  args: string[];
  /** Goes into its stdin: the only way that a secret travels. */
  stdin?: string;
  /** It has the owner's terminal, where ssh or sudo may ask. Else it has none, so it can ask nobody. */
  terminal?: boolean;
  limitMs?: number;
  /** Its output as it comes. true: that was all, and what still comes is dropped. */
  onOutput?: (text: string) => boolean;
}
export interface SshEnd {
  /** null: it was ended, by the limit or by Ctrl-C, or it never started. */
  status: number | null;
  /** The end of its stderr. */
  errors: string;
}

/** The fields of setup's state (`~/.lunafold/setup-state.json`) that an add reads and writes, as `init` does. */
export interface ServerRecord {
  machine?: { provider: string; name: string };
  own?: { mode: string; host?: string; deviceId?: string; image?: string; onlineAt?: number; signIn?: "wanted" | "confirmed" };
  /** Each address that this computer added, and the id of its server; `own` is the last of them. */
  servers?: KnownServer[];
  credential?: { kind: string; setAt: number };
  done: { machineSecrets?: number };
}

export interface Release {
  /** install.sh, as this version of setup carries it. */
  script: string;
  /** gpu.sh, which looks for a GPU there; empty where this copy has none. */
  gpu: string;
  /** The server image, pinned by its digest. */
  image: string;
}

/** The answer of the installed program; `old_program` is ours, for one that does not know the question. */
export type Answer<T> = T | AddFailure;

export interface AddIo {
  /** Somebody answers at this terminal. */
  terminal: boolean;
  /** Ctrl-C, or a terminal that was closed. */
  interrupted: AbortSignal;
  env: Readonly<Record<string, string | undefined>>;
  platform: string;
  clock: { now(): number; sleep(ms: number): Promise<void> };
  release(): Promise<Release>;
  /** `lunafold add --hub`. */
  hub(): Promise<Answer<AddHubAnswer>>;
  /** `lunafold add --code`, for a server whose whole folder the owner said yes to. */
  code(name: string, address: string): Promise<Answer<EnrollmentCodeResponse>>;
  /** `lunafold add --whole-folder`: the owner's yes for a server that the hub has already. */
  wholeFolder(deviceId: string): Promise<Answer<unknown>>;
  /** `lunafold add --stopped`: nobody works on that add any more. What comes of it changes nothing here. */
  stopped(addId: string): Promise<unknown>;
  /**
   * `lunafold agent login <agent> --on <address> --if-needed`, on this terminal, through the connection of `socket`. Whether
   * the agent can work there.
   */
  login(agent: string, address: string, socket: string | null): Promise<boolean>;
  /**
   * `lunafold values trust --ssh <address>`, through the connection of `socket`: this computer reads the server's key over
   * SSH, to seal environment values for it. Whether it did; without it the owner's own yes vouches for the key.
   */
  trust(address: string, socket: string | null): Promise<boolean>;
  /**
   * `lunafold data-link connect`, through the connection of `socket` (lib/data-key.ts): Lunafold's own key on the server, for
   * big files. "" once they go straight there, else one word on why not.
   */
  bigFiles(address: string, deviceId: string, socket: string | null): Promise<string>;
  /** `lunafold at-home`: this computer is on the server's own network for sure (lib/at-home.ts). */
  atHome(ip: string, gateway: string): Promise<boolean>;
  record: { read(): Promise<ServerRecord>; write(record: ServerRecord): Promise<void> };
  /** Setup's lock; null while another setup has it. */
  lock(): Promise<(() => Promise<void>) | null>;
  /** `~/.lunafold/ssh`, empty and for this user alone. Asked for once, under the lock. */
  sockets(): Promise<string>;
  ssh(call: SshCall): Promise<SshEnd>;
  line(kind: LineKind, text: string): void;
  /**
   * One line at the end of the screen that says what goes on, until the function that comes back is called. Where lines can
   * change it counts the seconds.
   */
  wait(words: string): () => void;
  /** What was typed, without its line end; null when the input is over. `hidden`: it does not show. */
  ask(question: string, hidden?: boolean): Promise<string | null>;
  /** Text without a line of its own: what sudo asks on the server. With `screen` all that a sign-in there shows, as it is. */
  raw(text: string, screen?: boolean): void;
}

export type AddScreen = Pick<AddIo, "terminal" | "line" | "wait" | "ask" | "raw">;

export interface AddSetup extends Pick<AddIo, "interrupted" | "env" | "platform"> {
  home: string;
  pid: number;
  /** The folder of setup's package. */
  root: string;
  options: Pick<AddOptions, "dev" | "image">;
}

/** Everything but the screen, for real. */
export function nodeAddIo(setup: AddSetup, screen: AddScreen): AddIo {
  const { interrupted, env, platform, home, pid, root, options } = setup;
  const dir = join(home, ".lunafold");
  const program = join(dir, "bin", onWindows() ? WINDOWS_PROGRAMS[0] : "lunafold");
  const state = join(dir, "setup-state.json");
  const lock = join(dir, "setup.lock");
  const deploy = join(options.dev ?? join(root, "assets"), "deploy");
  const fs = nodeFs();
  const exec = nodeExec(env);

  /** The one JSON object of `lunafold add`; what has not that form is a failure in the program's own words. */
  async function ask<T>(args: string[], valid: (answer: T) => boolean): Promise<Answer<T>> {
    const call = () => exec.run(program, args, { timeoutMs: 2 * DEFAULTS.setupHttpTimeoutMs });
    let result = await call();
    // The program itself ends after half of that, so this was a night in between.
    if (result.timedOut && !interrupted.aborted) result = await call();
    const { code, stdout, stderr, timedOut } = result;
    if (timedOut) return failure("no_hub");
    if (code === 2) return failure("old_program");
    try {
      const answer = JSON.parse(stdout) as Answer<T>;
      if (code !== 0 ? typeof (answer as AddFailure).error.code === "string" : valid(answer as T)) return answer;
    } catch {
      // no JSON
    }
    return failure("no_answer", stderr.trim().split("\n").at(-1) || "the program lunafold gave no answer");
  }

  /** All of setup's state, with the fields that are no business of an add. */
  async function readState(): Promise<Partial<ServerRecord>> {
    const text = await fs.readText(state);
    try {
      return Object(JSON.parse(text ?? '{ "version": 1 }'));
    } catch {
      throw new Error(`${state} is no JSON`);
    }
  }

  /** For a program that opens SSH itself: it uses the add's connection, so a password is asked for once. */
  const sharing = (socket: string | null) => ({ ...childEnv(env), ...(socket !== null && { LUNAFOLD_SSH_SOCKET: socket }) });
  return {
    ...screen,
    interrupted,
    env,
    platform,
    clock: {
      now: Date.now,
      sleep: (ms) => sleep(ms, undefined, { signal: interrupted }).catch(() => undefined),
    },
    async release() {
      const script = await fs.readText(join(deploy, "install.sh"));
      if (script === null) throw new Error("this copy of setup has no install.sh");
      const digests = options.dev === undefined ? await fs.readText(join(root, "release-digests.json")) : null;
      const image = options.image ?? (JSON.parse(digests ?? "{}") as { image?: { reference?: string } }).image?.reference;
      if (image === undefined || !MACHINE_IMAGE_REF.test(image)) {
        throw new Error("this copy of setup names no server image. From a checkout, add --dev <repo> and --image <reference>");
      }
      return { script, gpu: (await fs.readText(join(deploy, "gpu.sh"))) ?? "", image };
    },
    async hub() {
      if ((await fs.stat(join(dir, "config.json"))) === null || (await fs.stat(program)) === null) return failure("not_set_up");
      return ask<AddHubAnswer>(["add", "--hub"], (a) => typeof a.hub === "string" && Array.isArray(a.connects));
    },
    code: (name, address) => ask<EnrollmentCodeResponse>(["add", "--code", "--name", name, "--address", address, "--agreed"], (a) => typeof a.code === "string"),
    wholeFolder: (deviceId) => ask(["add", "--whole-folder", deviceId], () => true),
    stopped: (addId) => ask(["add", "--stopped", addId], () => true),
    async login(agent, address, socket) {
      return (await exec.run(program, ["agent", "login", agent, "--on", address, "--if-needed"], { inherit: true, env: sharing(socket) })).code === 0;
    },
    trust: (address, socket) => exec.run(program, ["values", "trust", "--ssh", address], { timeoutMs: 2 * DEFAULTS.setupHttpTimeoutMs, env: sharing(socket) }).then(
      ({ code }) => code === 0,
      () => false,
    ),
    async bigFiles(address, deviceId, socket) {
      const script = await fs.readText(join(deploy, "data-key.sh"));
      return script === null ? "failed" : openDataWay(exec.run, program, script, { host: address, deviceId }, { env: sharing(socket) });
    },
    atHome: (ip, gateway) => atHome(exec.run, program, ip, gateway),
    record: {
      async read() {
        const { machine, own, servers, credential, done } = await readState();
        return { machine, own, servers, credential, done: { machineSecrets: done?.machineSecrets } };
      },
      async write({ machine, own, servers, credential, done }) {
        const now = await readState();
        await fs.writeFileAtomic(state, `${JSON.stringify({ ...now, machine, own, servers, credential, done: { ...now.done, ...done } }, null, 2)}\n`, 0o600);
      },
    },
    async lock() {
      for (let attempt = 0; attempt < 2; attempt++) {
        if (await fs.createExclusive(lock, JSON.stringify({ pid, startedAt: Date.now() }), 0o600)) return () => fs.remove(lock);
        const other = /"pid":\s*(\d+)/.exec((await fs.readText(lock)) ?? "")?.[1];
        if (other !== undefined && Number(other) !== pid && lives(Number(other))) return null;
        // Its setup has ended without it.
        await fs.remove(lock);
      }
      return null;
    },
    async sockets() {
      const sockets = join(dir, "ssh");
      await fs.remove(sockets);
      await fs.mkdir(sockets, 0o700);
      return sockets;
    },
    ssh: (call) => runSsh(call, childEnv(env), interrupted),
  };
}

const failure = (code: string, message = ""): AddFailure => ({ error: { code, message } });

function lives(pid: number): boolean {
  try {
    return process.kill(pid, 0);
  } catch (e) {
    return (e as NodeJS.ErrnoException).code === "EPERM";
  }
}

function runSsh({ args, stdin, terminal = false, limitMs, onOutput }: SshCall, env: Record<string, string>, interrupted: AbortSignal): Promise<SshEnd> {
  return new Promise((resolve) => {
    const ssh = onWindows() ? programOnWindows("ssh", env) : "ssh";
    if (ssh === null) return resolve({ status: null, errors: "ssh was not found" });
    const child = spawn(ssh, args, {
      env,
      stdio: [terminal ? "inherit" : stdin === undefined ? "ignore" : "pipe", "pipe", "pipe"],
      // In a session of its own: no terminal to ask on, and Ctrl-C reaches it through `end` alone.
      detached: !terminal && !onWindows(),
      windowsHide: !terminal,
    });
    let errors = "";
    let ended = false;
    const timers: NodeJS.Timeout[] = [];
    const later = (ms: number, what: () => void) => void timers.push(setTimeout(what, ms));
    const signal = (s: NodeJS.Signals) => {
      try {
        // With what it started, such as the way through a jump host.
        if (child.pid !== undefined) process.kill(terminal ? child.pid : -child.pid, s);
      } catch {
        // it is gone
      }
    };
    const end = () => {
      if (ended) return;
      ended = true;
      if (onWindows()) return void (child.pid !== undefined && endOnWindows(child, child.pid));
      signal("SIGTERM");
      later(DEFAULTS.addCallEndMs, () => signal("SIGKILL"));
    };
    const done = (status: number | null) => {
      for (const t of timers) clearTimeout(t);
      interrupted.removeEventListener("abort", end);
      child.stdout?.destroy();
      child.stderr?.destroy();
      resolve({ status: ended ? null : status, errors });
    };

    let all = false;
    child.stdout?.setEncoding("utf8").on("data", (text: string) => {
      if (all || ended || onOutput?.(text) !== true) return;
      all = true;
      later(DEFAULTS.addCallEndMs, end);
    });
    child.stderr?.setEncoding("utf8").on("data", (text: string) => {
      errors = (errors + text).slice(-DEFAULTS.addErrorsMaxBytes);
    });
    child.on("error", (e) => {
      errors += e.message;
      done(null);
    });
    // An older ssh leaves its stderr to the shared connection that stays: nobody waits for that.
    child.on("exit", (status) => later(DEFAULTS.addCallEndMs / 4, () => done(status)));
    child.on("close", done);
    if (stdin !== undefined && !terminal) child.stdin?.on("error", () => undefined).end(stdin);
    if (limitMs !== undefined) later(limitMs, end);
    interrupted.addEventListener("abort", end, { once: true });
  });
}
