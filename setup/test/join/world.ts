// A new computer that joins: the fake world of setup with a hub, the program's part of a join (contracts/trust.md §15) with a
// person who answers it, and a way to kill the run at any call that leaves it.
import { createHash } from "node:crypto";
import { existsSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path/posix";
import { afterAll, expect, vi } from "vitest";
import { DEFAULTS } from "../../src/contract.ts";
import { ApiError } from "../../src/errors.ts";
import { consoleOutput } from "../../src/io/output.ts";
import type { Io, Output, RouterClient, TrustAnswer, TrustNo } from "../../src/io/types.ts";
import { runJoin } from "../../src/join/main.ts";
import { dropTempDir, liveTempDirs } from "../../src/lib/temp.ts";
import { ACP_LOCK, ACP_MANIFEST, HOME, World } from "../helpers/world.ts";

export const HOST = "lunafold-k3x9a2.sam.workers.dev";
/** What the page gave before: no such line adds a computer any more. */
export const LINE = `${HOST}/K7QM-4XWP`;
/** 2026-12-23, late in the evening, UTC. */
export const TODAY = Date.UTC(2026, 11, 23, 20);
export const MADE_AT = Date.UTC(2026, 11, 12, 12);
const TTL = DEFAULTS.joinRequestTtlMs;

const sha = (text: string): string => createHash("sha256").update(text).digest("hex");
const id = (kind: string, n: number): string => `${kind}_01m9zn3d1c${String(n).padStart(16, "0")}`;
const no = (status: number, code: string): ApiError =>
  new ApiError("router", status, code, `Router: ${code}`, status >= 500 || status === 429 || status === 0);

interface Computer {
  id: string;
  name: string;
  /** Its own key, by which the hub and the others know it (contracts/trust.md §10.2). */
  day: string;
  token: string;
  hello: boolean;
  /** When its program says hello after it was started; without it that has happened. */
  helloAt?: number;
  revoked: boolean;
}
/** What the program gets on its stdin. */
interface Asks {
  host: string;
  accountProof: string;
  name: string;
  os: string;
  arch: string;
  appVersion: string;
  roomBytes?: number;
}

/** What the person does, on the other computer or with the recovery code. */
export type Answer = "yes" | "no" | "nobody" | TrustNo;

/** The program's own sentences. */
const NO: TrustNo = { ok: false, code: "no", what: "MacBook-Pro said no. Nothing was changed." };
const NOBODY: TrustNo = { ok: false, code: "nobody", what: "Nobody said yes in time, or your cloud account did not pass it on. Nothing was changed.", fix: "run npx lunafold again" };
const PROOF: TrustNo = { ok: false, code: "proof", what: "Your hub does not know this computer's proof yet.", fix: "run npx lunafold again" };
const SILENT: TrustNo = { ok: false, code: "hub", what: "Your cloud account does not answer. Nothing was changed.", fix: "try again in a moment: run npx lunafold again" };

export class Hub {
  used = new Set<string>();
  computers: Computer[] = [{ id: id("dev", 1), name: "MacBook-Pro", day: "day_first", token: "lfd_first", hello: true, revoked: false }];
  /** `silent`: it does not answer. `page`: some other page on the web. */
  is: "new" | "silent" | "page" = "new";
  /** Its clock, before or behind this computer's. */
  ahead = 0;
  /** How long a computer's program needs until the hub shows it online. Infinity: it never connects. */
  helloTakes = 0;
  space = { name: "my-workspace", totalBytes: 1.3e9 };
  files = 900;
  place: string | null = "dev";
  /** What the person does each time that the program asks, in order; after them `yes`. */
  answers: Answer[] = [];
  /** What the program was asked each time, and how often the person said yes. */
  asked: Asks[] = [];
  yeses = 0;
  /** Changes what the program answers: the names in it came through the hub. */
  lies: (answer: TrustAnswer) => unknown = (answer) => answer;
  /** Before a call is answered. */
  before: (call: string) => void = () => undefined;
  private n = 1;

  constructor(readonly w: JoinWorld) {}

  get now(): number {
    return this.w.t + this.ahead;
  }
  /** All that joined and were not removed. */
  joined(): Computer[] {
    return this.computers.slice(1).filter((c) => !c.revoked);
  }

  /** `lunafold trust join`. Its keys stay on this computer, so a run that was cut after the yes asks nobody again. */
  trustJoin(asks: Asks): TrustAnswer {
    this.asked.push(structuredClone(asks));
    if (asks.host !== HOST || this.is !== "new") return SILENT;
    // A copy, and one whose key is gone, make new keys.
    const key = this.w.dayKey(this.w.wrong === "copied" || this.w.wrong === "key");
    this.w.wrong = null;
    let c = this.computers.find((one) => one.day === key && !one.revoked);
    if (c === undefined) {
      const proof = sha(asks.accountProof);
      const at = Number(/^lfj_(\d{13})_/.exec(asks.accountProof)?.[1]);
      if (this.w.secret() !== proof || this.used.has(proof) || Math.abs(this.now - at) >= TTL) return PROOF;
      this.used.add(proof);
      if (asks.roomBytes !== undefined && this.space.totalBytes > asks.roomBytes) {
        return { ok: false, code: "disk_too_small", what: "Your files do not fit on this computer's disk. Nothing was changed.", fix: "make room, then run npx lunafold again" };
      }
      const said = this.answers.shift() ?? "yes";
      if (typeof said === "object") return said;
      if (said === "no") return NO;
      if (said === "nobody") {
        this.w.t += TTL;
        return NOBODY;
      }
      this.yeses++;
      const taken = (name: string) => this.computers.some((one) => !one.revoked && one.name === name);
      let name = asks.name;
      for (let i = 2; taken(name); i++) name = `${asks.name} ${i}`;
      // One that was removed counts for nothing with its old key.
      c = { id: id("dev", ++this.n), name, day: this.w.dayKey(true), token: "", hello: false, revoked: false };
      this.computers.push(c);
    }
    c.token = `lfd_${createHash("sha256").update(`token ${++this.n}`).digest("base64url")}`;
    this.w.keychain.set("device-token", c.token);
    return this.lies({
      ok: true,
      deploymentId: id("dep", 1),
      device: { deviceId: c.id, name: c.name },
      space: { spaceId: id("spc", 1), ...this.space },
      place: this.place,
      plan: "free",
      madeOn: "MacBook-Pro",
      madeAt: MADE_AT,
    }) as TrustAnswer;
  }

  /** A computer whose token is gone signs for another with its own key. */
  signed(day: string): string | undefined {
    const c = this.computers.find((one) => one.day === day && !one.revoked);
    if (c === undefined) return undefined;
    c.token = `lfd_${createHash("sha256").update(`token ${++this.n}`).digest("base64url")}`;
    this.w.keychain.set("device-token", c.token);
    return c.token;
  }

  client(url: string): RouterClient {
    const reach = (call: string) => {
      this.before(call);
      if (url !== `https://${HOST}` || this.is === "silent") throw no(0, "network");
      if (this.is === "page") throw no(404, "not_found");
    };
    const known = (token: string) => {
      const c = this.computers.find((one) => one.token === token && !one.revoked);
      if (c === undefined) throw no(401, "unauthorized");
      return c;
    };
    return {
      clock: async () => (reach("GET /v1/health"), this.now),
      status: async (token: string) => {
        reach("GET /v1/status");
        known(token);
        const online = (c: Computer) => c.hello && this.w.t >= (c.helloAt ?? 0);
        const devices = this.computers.filter((c) => !c.revoked).map((c) => ({ deviceId: c.id, name: c.name, presence: online(c) ? "online" : "offline" }));
        return { deploymentId: id("dep", 1), devices, spaces: [{ spaceId: id("spc", 1), name: this.space.name, trackedFiles: this.files }] };
      },
      health: async () => {
        try {
          reach("GET /v1/health");
        } catch (e) {
          if ((e as ApiError).code === "platform_quota_exceeded") throw e;
          return false;
        }
        return true;
      },
      call: async (method: string, path: string) => {
        throw new Error(`setup itself asks the hub nothing of a join: ${method} ${path}`);
      },
    } as unknown as RouterClient;
  }
}

/** Where a run is killed: at its `at`th call out, before the call or after it did its work. */
export interface Cut {
  at: number;
  after: boolean;
}

/** What the package has on a real disk. Every world of a test file has the same, and none writes there. */
const real = mkdtempSync(join(tmpdir(), "lunafold-join-test-"));
afterAll(() => rmSync(real, { recursive: true, force: true }));

export class JoinWorld extends World {
  hub1 = new Hub(this);
  /** The person sees a page that this run printed so far. */
  text = "";
  /** What every call out of the last run was, in order. */
  outs: string[] = [];
  hostname = "MacBook-Air.local";
  override cwd = HOME;
  /** Sessions of our own, as in every test from before the switch (config.md §3). */
  set sessions(on: boolean) {
    const { LUNAFOLD_SESSIONS: _, ...env } = this.env;
    this.env = on ? { ...env, LUNAFOLD_SESSIONS: "on" } : env;
  }
  /** How often the system says no to the background program. */
  launchdFails = 0;

  constructor() {
    super();
    this.t = TODAY;
    this.env = { ...this.env, SHELL: "/bin/zsh" };
    if (!existsSync(join(real, "package.json"))) {
      writeFileSync(join(real, "release-digests.json"), JSON.stringify(this.digests));
      writeFileSync(join(real, "package.json"), JSON.stringify({ version: this.version }));
    }
    this.fs.writeSync(`${real}/assets/acp/package.json`, ACP_MANIFEST);
    this.fs.writeSync(`${real}/assets/acp/package-lock.json`, ACP_LOCK);
    this.packTool(`${real}/assets/wrangler`);
    this.fs.dirs.delete(`${HOME}/notes`);
    this.put();
    this.firstLook = { complete: true, agents: [{ kind: "claude", name: "Claude Code", command: "claude", version: "2.3.0", state: "signed_in" }], folders: [] };
    this.ghAvailable = false;
  }

  /** The hub in the account, as `init` set it up on the other computer. */
  put(name = "my-workspace", host = HOST, worker = "lunafold-k3x9a2", madeOn = "MacBook-Pro", createdAt = MADE_AT): this {
    this.cf.put(worker, { LUNAFOLD_ORIGIN: `https://${host}`, LUNAFOLD_WORKSPACE: name, LUNAFOLD_MADE_ON: madeOn }, { createdAt });
    return this;
  }
  secret(): string | undefined {
    return this.cf.workers.get("lunafold-k3x9a2")?.secrets.LUNAFOLD_JOIN_SHA256;
  }
  /** What stands there, without the breaks of its lines. */
  get said(): string {
    return this.text.replace(/\s+/g, " ");
  }
  /** This computer's own key, in a file of the program's. */
  dayKey(anew = false): string {
    const file = `${HOME}/.lunafold/state/keys/day`;
    if (anew || this.fs.text(file) === null) this.fs.writeSync(file, `day_${this.fs.files.size}_${this.t}`, 0o600);
    return this.fs.text(file) ?? "";
  }
  config() {
    return JSON.parse(this.fs.text(`${HOME}/.lunafold/config.json`) ?? "null") as Record<string, unknown> & { spaces: { path: string }[] };
  }
  folders(): string[] {
    return [...this.fs.dirs.keys()].filter((d) => d.startsWith(`${HOME}/`) && !d.includes("/.") && !d.startsWith(`${HOME}/Library`));
  }

  override io(): Io {
    const io = super.io();
    const w = this;
    const { hub1: hub } = this;
    return {
      ...io,
      router: (url) => hub.client(url),
      look: {
        first: async (_bin, { folder }) => {
          w.looks.push(`--folder ${folder}`);
          const look = w.firstLook;
          if (look === null || folder === undefined) return look;
          if (look.refused !== undefined) return look.refused.path === folder ? look : { ...look, refused: undefined as never, folders: [{ path: folder, why: "named", projects: 0, lastProject: null }] };
          return { ...look, folders: [{ path: folder, why: "named", projects: 0, lastProject: null }] };
        },
        size: async () => null,
        projects: async (_bin, folder) => {
          w.looks.push(`--projects ${folder}`);
          return w.projects.get(folder) ?? null;
        },
        room: async (_bin, folder) => w.roomOf(folder),
        hub: async () => {
          if (w.wrong !== null) return w.answers();
          const token = w.keychain.get("device-token") ?? hub.signed(w.dayKey());
          if (token === undefined) return "refused";
          // On Linux another program starts it.
          if (w.online()) w.greets();
          return hub.client(`https://${w.record().router?.host}`).status(token).catch((e: ApiError) => (e.status === 401 ? "refused" : null));
        },
      },
      lunafold: {
        ...io.lunafold,
        trust: async (bin, call, asks) => {
          if (w.fs.files.get(bin) === undefined) throw new Error("binary missing");
          expect(call).toBe("join");
          return hub.trustJoin(asks as unknown as Asks);
        },
      },
      launchd: {
        ...io.launchd,
        // The background program starts and says hello.
        bootstrap: async (plist) => {
          if (w.launchdFails-- > 0) throw new Error("Bootstrap failed: 5: Input/output error");
          await io.launchd.bootstrap(plist);
          w.greets();
        },
      },
      sys: { ...io.sys, hostname: this.hostname, cwd: this.cwd },
    };
  }
  /** The background program runs, and says hello to the hub once. */
  private greets(): void {
    const c = this.hub1.computers.find((one) => one.token === this.keychain.get("device-token") && !one.revoked);
    if (c !== undefined && !c.hello) Object.assign(c, { hello: true, helloAt: this.t + this.hub1.helloTakes });
  }
  record(): { router?: { host: string }; joined?: unknown; done?: Record<string, number>; folder?: { path: string; made?: true } } {
    return this.state();
  }

  /** `npx lunafold join ...argv` in a window that is `columns` wide. A run that is killed answers null. */
  async join(argv: string[], { columns = 80, cut }: { columns?: number; cut?: Cut } = {}): Promise<number | null> {
    this.text = "";
    this.outs = [];
    vi.stubEnv("NO_COLOR", "1").stubEnv("TERM", "xterm").stubEnv("LC_ALL", "en_US.UTF-8").stubEnv("COLORFGBG", "");
    const stream = { isTTY: true, columns, rows: 24, on: () => stream, write: (s: string) => ((this.text += s.replaceAll("\r\n", "\n")), true) };
    const screen = consoleOutput(stream as unknown as NodeJS.WriteStream, stream as unknown as NodeJS.WriteStream);
    const { isTTY, columns: was } = process.stderr;
    Object.assign(process.stderr, { isTTY: true, columns });
    try {
      let killed!: (status: null) => void;
      const end = new Promise<null>((resolve) => (killed = resolve));
      const run = runJoin(argv, {
        root: real,
        makeIo: () => this.wired({ ...this.io(), out: both(this.screen.output(), screen) }, cut, () => killed(null)),
        write: (s) => void (this.text += s),
        installSignalHandlers: false,
      });
      const status = await Promise.race([run, end]);
      // A program that was killed keeps no folder for its own: the next one finds them.
      if (status === null) for (const dir of liveTempDirs()) await dropTempDir({ remove: async () => undefined } as unknown as Io["fs"], dir);
      return status;
    } finally {
      Object.assign(process.stderr, { isTTY, columns: was });
      vi.unstubAllEnvs();
    }
  }

  /** Every call out of the run goes over here: counted, and after the cut none does anything or comes back. */
  private wired(io: Io, cut: Cut | undefined, killed: () => void): Io {
    let dead = false;
    const never = () => new Promise<never>(() => undefined);
    const wire = <P extends object>(name: string, part: P): P =>
      new Proxy(part, {
        get: (target, key) => {
          const member: unknown = Reflect.get(target, key);
          if (typeof member !== "function") return member;
          return async (...args: unknown[]) => {
            if (dead) return never();
            const n = this.outs.push(`${name}.${String(key)} ${typeof args[0] === "string" ? args[0] : ""}`.trim());
            const now = cut?.at === n;
            if (now && !cut.after) {
              dead = true;
              killed();
              return never();
            }
            const answer: unknown = await member.apply(target, args);
            if (now) {
              dead = true;
              killed();
            }
            return dead ? never() : answer;
          };
        },
      });
    return {
      ...io,
      fs: wire("fs", io.fs),
      look: wire("look", io.look),
      lunafold: wire("lunafold", io.lunafold),
      launchd: wire("launchd", io.launchd),
      npm: wire("npm", io.npm),
      downloader: wire("downloader", io.downloader),
      wrangler: (mode) => wire("wrangler", io.wrangler(mode)),
      cloudflare: (token) => wire("cloudflare", io.cloudflare(token)),
      router: (url) => wire("hub", io.router(url)),
    };
  }

  /** No secret of the run stands anywhere that it should not. */
  noSecrets(): void {
    const day = this.fs.text(`${HOME}/.lunafold/state/keys/day`) ?? "no key";
    const secrets = [...this.hub1.asked.map((a) => a.accountProof), ...this.hub1.computers.map((c) => c.token), day];
    const said = [this.text, ...this.out, ...this.screen.programs.map((p) => p.text), JSON.stringify(this.exec.ran), this.fs.allText().replace(day, "")].join("\n");
    // The program's own file has its key, once.
    for (const secret of secrets) expect(said).not.toContain(secret);
    expect(JSON.stringify(this.cf.putSecretsCalls)).not.toMatch(/lfj_/);
  }
}

/** The same calls on two screens: the one that is searched, and the one that a person sees. */
function both(a: Output, b: Output): Output {
  const two = (one: object, other: object): object =>
    new Proxy(one, {
      get: (_, key) => (...args: unknown[]) => {
        const first: unknown = Reflect.get(one, key)(...args);
        const second: unknown = Reflect.get(other, key)(...args);
        return typeof first === "object" && first !== null ? two(first, second as object) : first;
      },
    });
  return two(a, b) as Output;
}
