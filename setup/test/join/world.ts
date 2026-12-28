// A new computer that joins: the fake world of setup with a hub that keeps the rules of auth.md §4.7, a person who reads
// the number and answers on a phone, and a way to kill the run at any call that leaves it.
import { createECDH, createHash } from "node:crypto";
import { existsSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path/posix";
import { afterAll, expect, vi } from "vitest";
import type { CreateJoinRequest, JoinDeviceRequest, JoinWaitResponse, JoinYes } from "../../../contracts/ts/src/index.ts";
import { joinText } from "../../../contracts/ts/src/index.ts";
import { DEFAULTS, joinNumberText, parseJoin } from "../../src/contract.ts";
import { ApiError } from "../../src/errors.ts";
import { consoleOutput } from "../../src/io/output.ts";
import type { Io, JoinCheck, Output, RouterClient } from "../../src/io/types.ts";
import { runJoin } from "../../src/join/main.ts";
import { dropTempDir, liveTempDirs } from "../../src/lib/temp.ts";
import { ACP_LOCK, ACP_MANIFEST, HOME, World } from "../helpers/world.ts";
import { contractValidator } from "../helpers/schema.ts";

export const HOST = "lunafold-k3x9a2.sam.workers.dev";
export const LINE = `${HOST}/K7QM-4XWP`;
/** 2026-12-23, late in the evening, UTC. */
export const TODAY = Date.UTC(2026, 11, 23, 20);
export const MADE_AT = Date.UTC(2026, 11, 12, 12);
const TTL = DEFAULTS.joinRequestTtlMs;

/** The public half of a seal key, as the program works it out. */
export const publicOf = (sealPrivate: string): string => {
  const pair = createECDH("prime256v1");
  pair.setPrivateKey(Buffer.from(sealPrivate, "base64url"));
  return pair.getPublicKey("base64url");
};
const sha = (text: string): string => createHash("sha256").update(text).digest("hex");
const id = (kind: string, n: number): string => `${kind}_01m9zn3d1c${String(n).padStart(16, "0")}`;
const no = (status: number, code: string, state?: string): ApiError =>
  new ApiError("router", status, code, `Router: ${code}`, status >= 500 || status === 429 || status === 0, undefined, state === undefined ? {} : { state });

interface Asked extends CreateJoinRequest {
  id: string;
  key: string;
  numbers: number;
  wrong: number;
  until: number;
  before?: string;
  yes?: JoinYes;
  no?: true;
  over?: true;
  device?: string;
}
interface Computer {
  id: string;
  asked: string;
  name: string;
  token: string;
  tokenAt: number;
  hello: boolean;
  /** When its program says hello after it was started; without it that has happened. */
  helloAt?: number;
  revoked: boolean;
}

/** What the person does with a number. `nobody`: nothing until its time is over. */
export type Answer = "yes" | "wrong" | "no" | "nobody" | ((hub: Hub, asked: Asked) => void);

const valid = {
  ask: contractValidator("files-api", "CreateJoinRequest"),
  again: contractValidator("files-api", "JoinAgainRequest"),
  device: contractValidator("files-api", "JoinDeviceRequest"),
  answer: contractValidator("files-api", "JoinDeviceResponse"),
};

export class Hub {
  doors = new Map([["K7QM-4XWP", 0]]);
  used = new Set<string>();
  requests: Asked[] = [];
  computers: Computer[] = [{ id: id("dev", 1), asked: "MacBook-Pro", name: "MacBook-Pro", token: "lfd_first", tokenAt: 0, hello: true, revoked: false }];
  passkeys = true;
  /** `old`: from before joining. `silent`: it does not answer. `page`: some other page on the web. */
  is: "new" | "old" | "silent" | "page" = "new";
  /** It is from before seal keys of computers: it signs statements of version 1. */
  noSealKeys = false;
  /** Its clock, before or behind this computer's. */
  ahead = 0;
  /** How long a computer's program needs until the hub shows it online. Infinity: it never connects. */
  helloTakes = 0;
  space = { name: "my-workspace", totalBytes: 1.3e9 };
  place: string | null = "dev";
  /** What the person does with each number, in order; after them `yes`. */
  answers: Answer[] = [];
  /** Every call, and the body it had. */
  calls: { call: string; body: unknown }[] = [];
  /** Changes an answer on its way: a hub that lies. */
  lies: (call: string, answer: unknown) => unknown = (_, answer) => answer;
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
  waiting(): Asked[] {
    return this.requests.filter((r) => r.no === undefined && r.over === undefined && r.device === undefined && this.now < r.until);
  }
  claims(): string[] {
    return this.calls.flatMap(({ body }) => (body as { claim?: string } | undefined)?.claim ?? []);
  }

  /** The owner's passkey signs for the number that was typed. The fake signature is the hash of what it is for. */
  sign(asked: Asked, number: string, over: Record<string, unknown> = {}): void {
    const statement = joinText({
      deploymentId: id("dep", 1), host: HOST, requestId: asked.id, claimSha256: asked.claimSha256, name: asked.name, number,
      ...(asked.sealKey === undefined || this.noSealKeys ? {} : { numberSha256: asked.numberSha256, sealKey: asked.sealKey }),
      passkeyId: id("psk", 1), at: this.now, nonce: "n".repeat(43), ...over,
    });
    asked.yes = { statement, clientDataJSON: "Y2xpZW50", authenticatorData: "ZGF0YQ", signature: sha(statement) };
    asked.until = this.now + TTL;
  }

  private answer(asked: Asked): void {
    if (asked.yes !== undefined || asked.no || asked.over || asked.device !== undefined) return;
    const next = this.answers[0] ?? "yes";
    if (next === "nobody") return;
    this.answers.shift();
    const right = this.w.number();
    if (typeof next === "function") next(this, asked);
    else if (next === "no") asked.no = true;
    else this.sign(asked, next === "yes" ? right : String((Number(right) + 1) % 1000).padStart(3, "0"));
  }

  private find(rid: string): Asked {
    const found = this.requests.find((r) => r.id === rid);
    if (found === undefined) throw no(404, "not_found");
    return found;
  }
  private open(r: Asked) {
    return { requestId: r.id, host: HOST, expiresAt: r.until };
  }

  answerTo(method: string, path: string, body: unknown): unknown {
    const [, rid = "", verb = ""] = /^\/v1\/join-requests(?:\/([^/]+))?(?:\/(\w+))?$/.exec(path) ?? [];
    if (rid === "") {
      const b = body as CreateJoinRequest;
      expect(valid.ask(b), JSON.stringify(valid.ask.errors)).toBe(true);
      const key = b.door ?? sha(b.accountProof ?? "");
      const same = this.requests.find((r) => r.key === key && r.claimSha256 === b.claimSha256 && r.numberSha256 === b.numberSha256);
      if (same !== undefined) return this.open(same);
      const at = Number(/^lfj_(\d{13})_/.exec(b.accountProof ?? "")?.[1]);
      const good = b.door !== undefined ? this.doors.has(b.door) : this.w.secret() === key && !this.used.has(key) && Math.abs(this.now - at) < TTL;
      if (!good) throw no(401, "code_invalid");
      if (this.waiting().length >= DEFAULTS.joinRequestsOpenMax) throw no(429, "rate_limited");
      if (!this.passkeys) throw no(409, "invalid_state", "no_passkey");
      if (b.roomBytes !== undefined && this.space.totalBytes > b.roomBytes) throw no(409, "invalid_state", "disk_too_small");
      this.doors.delete(key);
      this.used.add(key);
      const r: Asked = { ...b, id: id("jrq", ++this.n), key, numbers: 1, wrong: 0, until: this.now + TTL };
      this.requests.push(r);
      return this.open(r);
    }
    const r = this.find(rid);
    if (verb === "") {
      this.answer(r);
      const state = r.no ? "denied" : this.now >= r.until || r.over || this.computers.some((c) => c.id === r.device && c.hello) ? "ended" : r.yes ? "approved" : "asks";
      const wait: JoinWaitResponse = { state, expiresAt: r.until };
      if (state === "approved") Object.assign(wait, { yes: r.yes, passkeys: [{ passkeyId: id("psk", 1), publicKey: "a2V5" }] });
      return wait;
    }
    const { claim } = body as { claim: string };
    const opens = () => sha(joinNumberText(claim, parseJoin(r.yes?.statement ?? "")?.number ?? "")) === r.numberSha256;
    if (verb === "again") {
      expect(valid.again(body)).toBe(true);
      const b = body as { claimSha256: string; numberSha256: string };
      if (sha(claim) === r.before && b.claimSha256 === r.claimSha256) return this.open(r);
      if (sha(claim) !== r.claimSha256) throw no(401, "code_invalid");
      if (r.no) throw no(409, "invalid_state", "denied");
      if (r.yes === undefined && this.now < r.until) throw no(409, "invalid_state", "asks");
      if (r.yes !== undefined) {
        if (opens()) throw no(409, "invalid_state", "approved");
        r.wrong++;
        if (r.numbers >= DEFAULTS.joinNumbersMax) r.over = true;
      }
      if (r.numbers >= DEFAULTS.joinNumbersMax) throw no(410, "expired");
      Object.assign(r, { before: r.claimSha256, claimSha256: b.claimSha256, numberSha256: b.numberSha256, until: this.now + TTL });
      r.numbers++;
      delete r.yes;
      return this.open(r);
    }
    if (sha(claim) !== r.claimSha256) throw no(401, "code_invalid");
    if (verb === "withdraw") {
      if (r.device !== undefined) throw no(409, "invalid_state", "joined");
      this.requests = this.requests.filter((other) => other !== r);
      return null;
    }
    expect(verb).toBe("device");
    expect(valid.device(body)).toBe(true);
    if (r.no) throw no(409, "invalid_state", "denied");
    if (this.now >= r.until) throw no(410, "expired");
    if (r.yes === undefined) throw no(409, "invalid_state", "asks");
    if (!opens()) {
      r.over = true;
      throw no(409, "invalid_state", "wrong_number");
    }
    const { oldTokenSha256 } = body as JoinDeviceRequest;
    for (const old of this.computers) if (sha(old.token) === oldTokenSha256 && old.id !== r.device) old.revoked = true;
    let c = this.computers.find((one) => one.id === r.device);
    if (c === undefined) {
      for (const dead of this.computers) if (dead.asked === r.name && !dead.hello && this.now >= dead.tokenAt + TTL) dead.revoked = true;
      const taken = (name: string) => this.computers.some((one) => !one.revoked && one.name === name);
      let name = r.name;
      for (let i = 2; taken(name); i++) name = `${r.name} ${i}`;
      c = { id: r.id.replace("jrq_", "dev_"), asked: r.name, name, token: "", tokenAt: 0, hello: false, revoked: false };
      this.computers.push(c);
      r.device = c.id;
    }
    c.token = `lfd_${createHash("sha256").update(`token ${++this.n}`).digest("base64url")}`;
    c.tokenAt = this.now;
    const answer = {
      deploymentId: id("dep", 1),
      device: {
        deviceId: c.id, kind: "laptop", name: c.name, primary: false, createdAt: this.now, lastSeenAt: null, presence: "offline", appVersion: r.appVersion,
        os: r.os, arch: r.arch, agents: [], claudeCodeVersion: null, revokedAt: null,
      },
      token: c.token,
      space: { spaceId: id("spc", 1), davName: "my-workspace", caseInsensitive: true, createdAt: MADE_AT, headSeq: 43, trackedFiles: 1200, ...this.space },
      place: this.place,
      plan: "free",
      madeOn: "MacBook-Pro",
      madeAt: MADE_AT,
    };
    expect(valid.answer(answer), JSON.stringify(valid.answer.errors)).toBe(true);
    return answer;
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
        return { deploymentId: id("dep", 1), devices, spaces: [{ spaceId: id("spc", 1), name: this.space.name }] };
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
      call: async (method: string, path: string, token: string | null, body?: unknown) => {
        const call = `${method} ${path.replace(/jrq_\w+/, "{id}")}`;
        expect(token).toBeNull();
        reach(call);
        this.calls.push({ call, body: structuredClone(body) });
        if (this.is === "old") throw no(404, "not_found");
        return this.lies(call, structuredClone(this.answerTo(method, path, body)));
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
  /** What `join-check` and `keychain set` got, and in which order. */
  checks: JoinCheck[] = [];
  hostname = "MacBook-Air.local";
  override cwd = HOME;
  /** Sessions of our own, as in every test from before the switch (config.md §3). */
  set sessions(on: boolean) {
    const { LUNAFOLD_SESSIONS: _, ...env } = this.env;
    this.env = on ? { ...env, LUNAFOLD_SESSIONS: "on" } : env;
  }
  /** How often the system says no to the background program. */
  launchdFails = 0;
  private trusts = false;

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
  /** The number that stands on the screen now. */
  number(): string {
    return [...this.text.matchAll(/^ {6}(\d) (\d) (\d)$/gm)].at(-1)?.slice(1).join("") ?? "";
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
        hub: async () => {
          const token = w.keychain.get("device-token");
          if (token === undefined) return "no_key";
          // On Linux another program starts it.
          if (w.online()) w.greets();
          return hub.client(`https://${w.record().router?.host}`).status(token).catch((e: ApiError) => (e.status === 401 ? "refused" : null));
        },
      },
      lunafold: {
        ...io.lunafold,
        joinCheck: async (bin, j) => {
          if (w.fs.files.get(bin) === undefined) throw new Error("binary missing");
          w.checks.push(j);
          const s = parseJoin(j.yes.statement);
          const good =
            s !== null && s.host === j.host && s.requestId === j.requestId && s.claimSha256 === sha(j.claim) && s.name === j.name &&
            (s.sealKey === undefined || (s.sealKey === publicOf(j.sealPrivate) && s.numberSha256 === sha(joinNumberText(j.claim, j.number)))) &&
            Math.abs(s.at - j.now) <= TTL && j.passkeys.some((p) => p.passkeyId === s.passkeyId) && j.yes.signature === sha(j.yes.statement);
          if (!good) return { result: "false" };
          if (s.number !== j.number) return { result: "wrong_number" };
          w.trusts = true;
          const had = w.keychain.get("device-token");
          return { result: "ok", ...(had === undefined ? {} : { oldTokenSha256: sha(had) }) };
        },
        keychainSetDeviceToken: async (bin, token) => {
          await io.lunafold.keychainSetDeviceToken(bin, token);
          w.trusts = false;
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
  trusted(): boolean {
    return this.trusts;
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
    const proofs = this.hub1.calls.flatMap(({ body }) => (body as { accountProof?: string } | undefined)?.accountProof ?? []);
    const tokens = this.hub1.computers.map((c) => c.token);
    const secrets = [...this.hub1.claims(), ...this.checks.map((c) => c.claim), ...proofs, ...tokens];
    const said = [this.text, ...this.out, ...this.screen.programs.map((p) => p.text), JSON.stringify(this.exec.ran), this.fs.allText()].join("\n");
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
