// A fake world for end-to-end runs of setup: every interface of src/io/types.ts backed by in-memory fakes.
import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { gzipSync } from "node:zlib";
import { parseOptions } from "../../src/args.ts";
import { type Ctx, exitWork, pathsFor, sessionsOn } from "../../src/context.ts";
import { DEFAULTS, type FirstLook, type FolderProjects, type FolderSize, type RoomCheck } from "../../src/contract.ts";
import type { ApiError } from "../../src/errors.ts";
import { dryRunIo } from "../../src/io/dry-run.ts";
import type { Choice, ExecResult, Io, Key, Prompter, RunningJob, SystemInfo, TextOptions, TrustAnswer, TrustCall } from "../../src/io/types.ts";
import type { LineLeft } from "../../src/lib/data-key.ts";
import { archiveName, archiveUrl, imageReference, type ReleaseDigests } from "../../src/lib/release.ts";
import { loadState } from "../../src/state.ts";
import { background } from "../../src/run/background.ts";
import { loadTool } from "../../src/steps/cloudflare-tool.ts";
import { runInit } from "../../src/steps/init.ts";
import { runUninstall } from "../../src/steps/uninstall.ts";
import { FakeCloudflare, FakeRouter } from "./fake-cloud.ts";
import { fakeExec, type Ran } from "./fake-exec.ts";
import { FakeFly } from "./fake-fly.ts";
import { FakeFs } from "./fake-fs.ts";
import { FakeScreen } from "./fake-screen.ts";

export const HOME = "/Users/owner";
export const TMP = "/tmp/fake";
export const PKG = "/pkg";
export const FOLDER = `${HOME}/notes`;
export const FLY_TOKEN = "FlyV1 fm2_orgtoken_for_tests";
/** The repository's deploy/install.sh: the packaged copy in the fake package. */
export const INSTALL_SH = readFileSync(new URL("../../../deploy/install.sh", import.meta.url), "utf8");
export const DATA_KEY_SH = readFileSync(new URL("../../../deploy/data-key.sh", import.meta.url), "utf8");
/** The repository's machine/acp/ (the ACP adapter's package.json and lockfile): packaged as assets/acp/. */
export const ACP_MANIFEST = readFileSync(new URL("../../../machine/acp/package.json", import.meta.url), "utf8");
export const ACP_LOCK = readFileSync(new URL("../../../machine/acp/package-lock.json", import.meta.url), "utf8");
/** Where setup installs the adapter (agents.md §2.1). */
export const ACP_DIR = `${HOME}/.lunafold/agents/claude-agent-acp/${DEFAULTS.claudeAgentAcpVersion}`;
/** The files of setup/wrangler/ that setup installs Cloudflare's tool from: packaged as assets/wrangler/. */
export const TOOL_FILES = Object.fromEntries(
  ["package.json", "package-lock.json", "workerd/package.json", "workerd/index.js", "sharp/package.json"].map((name) => [
    name,
    readFileSync(new URL(`../../wrangler/${name}`, import.meta.url), "utf8"),
  ]),
);
/** Where setup installs it (config.md §7). */
export const TOOL_ROOT = `${HOME}/.lunafold/tools/wrangler`;
export const TOOL_DIR = `${TOOL_ROOT}/${DEFAULTS.wranglerVersion}`;
export const API_KEY = "sk-ant-api03-test-key-not-real-000000";
/** A `claude setup-token` token: setup takes none any more (D-355). */
export const CLAUDE_TOKEN = "sk-ant-oat01-test-token-not-real-0123456789";

/** A tar.gz with the given files (ustar), like the release job's archives. */
export function tarGz(files: Record<string, string | Uint8Array>): Uint8Array {
  const blocks: Buffer[] = [];
  for (const [name, content] of Object.entries(files)) {
    const data = Buffer.from(content);
    const h = Buffer.alloc(512);
    h.write(name, 0, "utf8");
    h.write("0000755\0", 100);
    h.write("0000000\0", 108);
    h.write("0000000\0", 116);
    h.write(`${data.length.toString(8).padStart(11, "0")}\0`, 124);
    h.write("00000000000\0", 136);
    h.write("        ", 148);
    h.write("0", 156);
    h.write("ustar\0", 257);
    h.write("00", 263);
    let sum = 0;
    for (const b of h) sum += b;
    h.write(`${sum.toString(8).padStart(6, "0")}\0 `, 148);
    blocks.push(h, data, Buffer.alloc((512 - (data.length % 512)) % 512));
  }
  blocks.push(Buffer.alloc(1024));
  return new Uint8Array(gzipSync(Buffer.concat(blocks)));
}

const sha256 = (b: Uint8Array) => createHash("sha256").update(b).digest("hex");

/** What the fake npm prints when an install fails (`World.npmError`): npm 10's lines for each cause. */
export const NPM_ERRORS = {
  // npm 10.9.4 (the owner's) without the registry: a closed port, a DNS failure, a proxy that refuses or resets, a
  // certificate it does not trust. No error code: the cause is only in its debug log (NPM_OFFLINE_LOG).
  offline:
    "npm error Exit handler never called!\nnpm error This is an error with npm itself. Please report this error at:\nnpm error   <https://github.com/npm/cli/issues>",
  // The code line other npm versions print for a DNS failure.
  ENOTFOUND: "npm error code ENOTFOUND\nnpm error network request to https://registry.npmjs.org/ failed",
  EACCES:
    "npm error code EACCES\nnpm error syscall mkdir\nnpm error path /Users/owner/.lunafold/agents/claude-agent-acp/.0.118.1.partial/node_modules\nnpm error errno -13",
  ENOSPC:
    "npm error code ENOSPC\nnpm error syscall write\nnpm error errno -28\nnpm error nospc There appears to be insufficient space on your system to finish.",
  E401: "npm error code E401\nnpm error Incorrect or missing password.",
  EUSAGE: "npm error code EUSAGE\nnpm error `npm ci` can only install packages when your package.json and package-lock.json or npm-shrinkwrap.json are in sync.",
  EINTEGRITY: "npm error code EINTEGRITY\nnpm error sha512-AAAA integrity checksum failed when using sha512: wanted sha512-AAAA but got sha512-BBBB.",
  // It warns of a package in every install of Cloudflare's tool, and that has nothing to do with how it ends.
  E429:
    "npm warn deprecated node-domexception@1.0.0: Use your platform's native DOMException instead\nnpm error code E429\nnpm error 429 Too Many Requests - GET https://registry.npmjs.org/ws/-/ws-8.23.1.tgz",
  EIO: "npm warn deprecated node-domexception@1.0.0: Use your platform's native DOMException instead\nnpm error code EIO\nnpm error syscall write\nnpm error errno -5\nnpm error EIO: i/o error, write",
} as const;
/** Lines of npm 10.9.4's debug log (`<cache>/_logs/<time>-debug-0.log`) for `offline`: HTTPS_PROXY at a closed port. */
export const NPM_OFFLINE_LOG = [
  "0 verbose cli /opt/homebrew/bin/node /opt/homebrew/bin/npm",
  "1 info using npm@10.9.4",
  "7 verbose title npm ci",
  "75 http cache http-errors@https://registry.npmjs.org/http-errors/-/http-errors-2.0.1.tgz 0ms (cache hit)",
  "233 silly tarball no local data for @agentclientprotocol/claude-agent-acp@https://registry.npmjs.org/@agentclientprotocol/claude-agent-acp/-/claude-agent-acp-0.118.1.tgz. Extracting by manifest.",
  "237 http fetch GET https://registry.npmjs.org/zod-to-json-schema/-/zod-to-json-schema-3.25.2.tgz attempt 1 failed with ECONNREFUSED",
  "238 http fetch GET https://registry.npmjs.org/zod/-/zod-4.6.7.tgz attempt 1 failed with ECONNREFUSED",
  "253 http fetch GET https://registry.npmjs.org/content-type/-/content-type-2.1.0.tgz attempt 1 failed with ECONNREFUSED",
  "257 verbose npm  v10.9.4",
  "258 error Exit handler never called!",
  "259 error This is an error with npm itself. Please report this error at:",
  "260 error   <https://github.com/npm/cli/issues>",
  "261 verbose exit 1",
].join("\n");
/** npm's update check (without --no-update-notifier): it ends npm's output. */
export const NPM_UPDATE_NOTICE =
  "npm notice\nnpm notice New major version of npm available! 10.9.4 -> 11.7.0\nnpm notice Changelog: https://github.com/npm/cli/releases/tag/v11.7.0\nnpm notice To update run: npm install -g npm@11.7.0\nnpm notice";

type Answer = string | boolean | ((question: string) => string | boolean);
interface Rule {
  match: RegExp;
  answer: Answer;
  times: number;
}

/** Answers prompts by rules; unmatched questions take their default (secrets and default-less text fail). */
export class FakePrompter implements Prompter {
  rules: Rule[] = [];
  asked: string[] = [];
  /** Each select's question, its choices' labels and its default. */
  selects: { question: string; labels: string[]; default: string | undefined }[] = [];
  /** false: a run without a terminal. */
  interactive = true;

  on(match: RegExp, answer: Answer, times = Number.POSITIVE_INFINITY): this {
    this.rules.unshift({ match, answer, times });
    return this;
  }
  private find(q: string): Answer | undefined {
    this.asked.push(q);
    const r = this.rules.find((x) => x.times > 0 && x.match.test(q));
    if (r === undefined) return undefined;
    r.times--;
    return typeof r.answer === "function" ? r.answer(q) : r.answer;
  }
  async text(q: string, opts: TextOptions = {}) {
    const a = this.find(q);
    const v = a === undefined ? opts.default : String(a);
    if (v === undefined) throw new Error(`unanswered prompt: ${q}`);
    const err = opts.validate?.(v);
    if (err) throw new Error(`invalid answer to "${q}": ${err}`);
    return v;
  }
  async secret(q: string, opts: { validate?: (s: string) => string | null } = {}) {
    const a = this.find(q);
    if (a === undefined) throw new Error(`unanswered secret prompt: ${q}`);
    const err = opts.validate?.(String(a));
    if (err) throw new Error(`invalid answer to "${q}": ${err}`);
    return String(a);
  }
  async confirm(q: string, def: boolean) {
    const a = this.find(q);
    return a === undefined ? def : a === true || a === "yes";
  }
  async select<T extends string>(q: string, choices: readonly Choice<T>[], def?: T): Promise<T> {
    this.selects.push({ question: q, labels: choices.map((c) => c.label), default: def });
    const a = this.find(q);
    const v = a === undefined ? (def ?? choices[0]?.value) : String(a);
    const c = choices.find((x) => x.value === v);
    if (c === undefined) throw new Error(`no choice ${String(v)} for "${q}" (${choices.map((x) => x.value).join(", ")})`);
    return c.value;
  }
  onPause: (m: string) => void = () => undefined;
  async pause(m: string) {
    this.find(m);
    this.onPause(m);
  }
}

/** `it` with every call of its functions told by name before it runs, also those of what `wrangler(...)` and its like answer. */
function told<T extends object>(name: string, it: T, tell: (call: string) => void): T {
  return new Proxy(it, {
    get(of, key) {
      const value = Reflect.get(of, key) as unknown;
      if (typeof value !== "function" || typeof key !== "string") return value;
      return (...args: unknown[]) => {
        tell(`${name}.${key}`);
        return Reflect.apply(value, of, args) as unknown;
      };
    },
  });
}

/** The program's words when somebody else sent the first list (contracts/trust.md §14; app/internal/runtime/joining/first.go). */
const OTHER = "Another computer began here: MacBook Air.";
const NOT_YOURS = "is it yours? Then run npx lunafold again. If not, somebody is in your Cloudflare account: change its password";

export class World {
  /** The calls that leave setup, in their order, with the lines of the screen between them (`> ok Your folder: ~/dev.`). */
  calls: string[] = [];
  t = 1_800_000_000_000;
  fs = new FakeFs();
  cf = new FakeCloudflare(this.fs, () => this.t);
  router = new FakeRouter(this.cf, () => this.t);
  fly = new FakeFly();
  prompt = new FakePrompter();
  out: string[] = [];
  screen = new FakeScreen(this.out);
  /** Where setup says what went wrong and waits for Enter: what the person does about it, and the key they press. */
  onTrouble: (what: string) => Key = () => "end";
  /** `io.exec`: what each program answers, what ran, and what `which` finds. The programs with a fake of their own are not here. */
  onExec: (r: Ran) => Partial<ExecResult> | Promise<Partial<ExecResult>> = ({ cmd }) => (cmd === "/usr/bin/sw_vers" ? { stdout: "26.1\n" } : {});
  onPath: Record<string, string> = {};
  exec = fakeExec((r) => this.onExec(r), this.onPath);
  /** What `lunafold first-look` answers; null: an older program, or no answer in time. */
  firstLook: FirstLook | null = null;
  /** The same for `--size`, by folder; a small one where the test names none. */
  folderSizes = new Map<string, FolderSize | null>();
  /** And for `--projects`, by folder: nothing where the test names none. */
  projects = new Map<string, FolderProjects | null>();
  /** And for `--room`, by folder. Where the test names none, everything that is in the folder has room. */
  rooms = new Map<string, RoomCheck | null | ((kept: string[]) => RoomCheck | null)>();
  /** What `lunafold projects --keep-here` wrote into the program's list, and why it does not. */
  keptHere: string[] = [];
  keepFails: string | Error | null = null;
  /** What `lunafold trust` was asked, and answers that come before those of its own. */
  trustAsks: { call: TrustCall; asks: Record<string, unknown> }[] = [];
  trustSays: TrustAnswer[] = [];
  /** How often the person saw a recovery code. false: nobody is at a screen of this computer. */
  codesShown = 0;
  codeCanShow = true;
  /** While the person reads it. */
  onCode: () => void = () => undefined;
  /** How often `lunafold yes --waiting` ran. */
  waited = 0;
  /** What was asked of `first-look`. */
  looks: string[] = [];
  /** false: a run over SSH, or Linux without a display. */
  browserHere = true;
  /** false: the browser does not take a link. */
  browserWorks = true;
  keychain = new Map<string, string>();
  keychainFailures = 0;
  /**
   * What `lunafold first-look --hub` finds wrong before it asks the hub. `locked`: the Keychain, as over SSH. `key`: this
   * computer's own key or its list is gone, so a token that is lost does not come back. `copied`: another one with the same disk
   * goes on beside it. `gone`: for a long while nothing at the hub's address was the hub.
   */
  wrong: "locked" | "key" | "copied" | "gone" | null = null;
  hooksInstalled = 0;
  hooksFailures = 0;
  hooksUninstalled = 0;
  /** What other computers run here. */
  runningJobs: RunningJob[] = [];
  /** The program that runs may not read the linked folder. */
  mayNotRead = false;
  /** What `lunafold hooks install` and `uninstall` do with the agents' own settings: nothing, as the list ships. */
  withTools = (): string[] => [];
  withoutTools = (): string[] => [];
  loaded = new Set<string>();
  /** After `lunafold daemon stop`: launchd has it still, and does not start it again. */
  daemonStopped = false;
  /** The program runs in the background, and the hub sees this computer online. */
  online: () => boolean = () => this.loaded.size > 0;
  launchdBootstraps = 0;
  sshScripts: { host: string; script: string }[] = [];
  sshExit = 0;
  sshLooks: { host: string; script: string }[] = [];
  /** The same for one address. */
  sshExits = new Map<string, number>();
  /** What the server's look prints; "": ssh would have to ask something. null: its id in the hub, once something was installed there. */
  lookThere: string | null = null;
  /** The id that the server at an address tells, whatever was installed there. */
  idsAt = new Map<string, string>();
  /** The networks that `lunafold at-home` knows for sure, as `ip gateway`. */
  atHome = new Set<string>();
  /** Called when setup connects to the server, before the script runs. */
  onSsh: () => void = () => undefined;
  /** What followed `--on` in each `lunafold agent login claude` (`<host> --if-needed`), and whether it exits 0. */
  agentLogins: string[] = [];
  agentLogin: () => boolean = () => true;
  /** Whom the program was told to open a way for big files to, what comes of it, and the same for its end. */
  dataWays: string[] = [];
  dataWay = "";
  dataWaysClosed: string[] = [];
  dataWaysLeft: LineLeft[] | null = [];
  ghAvailable = true;
  ghAuthenticated = true;
  ghVerifyOk = true;
  ghVerified: string[] = [];
  /** Folders macOS keeps in iCloud Drive, with all under them; "fail" makes the check throw. */
  icloud: string[] | "fail" = [];
  icloudChecks: string[] = [];
  flyctlAvailable = false;
  flyctlTokens: { org: string; expiryHours: number }[] = [];
  downloads = new Map<string, Uint8Array>();
  downloaded: string[] = [];
  downloadLimits: number[] = [];
  browserOpened: string[] = [];
  /** The links that let in whoever has them: the dashboard's. */
  dashboards: string[] = [];
  /**
   * The fake flyctl (installed when `flyctlAvailable`) and Homebrew: whether flyctl is signed in, answers of
   * `fly auth whoami` that come before that ("unknown": it failed for another reason than a missing login), what
   * `fly auth login` does ("abandoned": the owner never finishes, so setup's limit stops it; "fails-after-saving": it
   * saved the login, then failed), and the commands setup ran, in order.
   */
  flyctlSignedIn = true;
  flyWhoami: ("signed-in" | "signed-out" | "unknown")[] = [];
  brewAvailable = false;
  brewInstallWorks = true;
  flyLogin: "works" | "fails" | "abandoned" | "fails-after-saving" = "works";
  flyTokenWorks = true;
  flyctlRuns: string[] = [];
  flyLoginLimits: number[] = [];
  alivePids = new Set<number>();
  /** What sleeps in this version is awake, as in every test from before the switch (launch.md §2); launch.test.ts takes it out. */
  env: Record<string, string | undefined> = { PATH: "/opt/homebrew/bin:/usr/bin:/bin", LUNAFOLD_SESSIONS: "on", LUNAFOLD_TEST_HOOKS: "1", LUNAFOLD_AWAKE: "all" };
  /** os.release(): Darwin 25 is macOS 26. */
  osRelease = "25.2.0";
  /** What is another computer about this one. */
  sys: Partial<SystemInfo> = {};
  /** Where the person stands. */
  cwd = FOLDER;
  /**
   * The fake npm: present on PATH; `npmFails` runs exit 1 with `npmError`'s output and debug log (offline: npm 10.9.4
   * without the registry), or when "timeout", after setup's timeout with none.
   */
  npmOnPath = true;
  npmFails = 0;
  npmError: keyof typeof NPM_ERRORS | "timeout" = "offline";
  npmRuns: { args: string[]; env: Record<string, string>; cwd: string; timeoutMs: number }[] = [];
  /**
   * The same for Cloudflare's tool, which has runs of its own; "silent" is a registry that sends nothing any more.
   * `toolStarts`: false is a tree that does not start. `toolWhole`: false is one without esbuild's program, which npm could
   * not load and may leave out.
   */
  toolRuns: { args: string[]; env: Record<string, string>; cwd: string; timeoutMs: number; silent?: ((is: boolean) => void) | undefined; npmrc: string; npmrcMode: number }[] = [];
  toolFails = 0;
  toolError: keyof typeof NPM_ERRORS | "timeout" | "silent" = "offline";
  toolStarts = true;
  toolWhole = true;
  /** What happens while npm loads it. */
  onTool: () => void | Promise<void> = () => undefined;
  goBuilds = 0;
  version = "1.2.3";
  digests!: ReleaseDigests;

  constructor() {
    const push = this.out.push.bind(this.out);
    Object.defineProperty(this.out, "push", {
      value: (...lines: string[]) => {
        this.calls.push(...lines.map((line) => `> ${line}`));
        return push(...lines);
      },
    });
    this.fs.mkdirSync(HOME, 0o750);
    this.fs.mkdirSync(TMP, 0o777);
    this.fs.mkdirSync(FOLDER);
    this.publish("1.2.3");
    // Of `--recover`: he has no other computer and no recovery code.
    this.prompt.on(/^I have neither\. Go on\?$/, true);
    // How Claude signs in on the machine: Enter, the owner's Claude plan, on an own server; Fly takes a key.
    this.prompt.on(/^Sign in to Claude on /, "").on(/^Paste an Anthropic API key/, API_KEY).on(/^Fly organization token$/, FLY_TOKEN);
    // The person confirms in this computer's browser, or with the phone where it has none.
    this.router.onSetupCode = (d) => this.router.register(d, this.browserHere && this.browserWorks ? "MacBook Pro" : "iPhone", "Safari");
    this.router.laptopOnline = () => this.online();
    // The line that setup printed last ran on the server.
    this.prompt.onPause = (m) => {
      if (/finished on the machine/.test(m)) this.router.ran("", this.version, this.out.join("\n").match(/lfe_\d+/g)?.at(-1));
    };
    this.router.onMachineStop = () => {
      for (const app of this.fly.apps.values()) for (const m of app.machines) m.state = "stopped";
    };
  }

  /** The program's part of a first computer (contracts/trust.md §14, §16.4): the hub keeps the list, and the code is shown once. */
  trust(call: TrustCall, asks: Record<string, unknown>): TrustAnswer {
    if (call === "join") return this.trustJoin(asks);
    if (call === "server") throw new Error("this world has no server that is added (test/add/world.ts)");
    const config = JSON.parse(this.fs.text(`${HOME}/.lunafold/config.json`) ?? "{}") as { deviceId?: string; spaces?: unknown[] };
    if (config.deviceId === undefined || config.spaces?.length !== 1) throw new Error("fake program: the settings are not whole yet");
    const d = [...this.router.deployments.values()].find((one) => one.devices.some((x) => x.deviceId === config.deviceId && x.token === this.keychain.get("device-token") && !x.revoked));
    if (d === undefined) return { ok: false, code: "hub", what: "Your cloud account does not know this computer.", fix: "run npx lunafold again" };
    if (call === "new" && !d.admins.has(String(asks.adminToken))) return { ok: false, code: "hub", what: "Your cloud account did not take this.", fix: "run npx lunafold again" };
    if (call === "first" && d.list?.has(config.deviceId)) return { ok: true };
    if (call === "first" && d.list !== undefined) return { ok: false, code: "taken", what: OTHER, fix: NOT_YOURS };
    if (!this.codeCanShow) return { ok: false, code: "no_screen", what: "This needs you at this computer.", fix: "run npx lunafold in a terminal of your own" };
    this.codesShown++;
    this.onCode();
    if (call === "first" && d.list !== undefined) return { ok: false, code: "taken", what: `${OTHER} The code that you just saved counts for nothing: throw it away.`, fix: NOT_YOURS };
    d.list = new Set([config.deviceId]);
    return { ok: true };
  }

  /** Its part of one more computer (§15), with a yes. test/join/world.ts has the whole of it. */
  private trustJoin({ host, accountProof, name }: Record<string, unknown>): TrustAnswer {
    const [worker, w] = [...this.cf.workers].find(([, { config }]) => (config.vars as Record<string, string>).LUNAFOLD_ORIGIN === `https://${host}`) ?? [];
    const d = this.router.deployments.get(worker ?? "");
    if (d?.list === undefined) return { ok: false, code: "no_list", what: "Setup of your other computer is not finished yet.", fix: "finish it there, then run npx lunafold here again. Is nothing open there? Run npx lunafold there first" };
    if (w?.secrets.LUNAFOLD_JOIN_SHA256 !== sha256(Buffer.from(String(accountProof)))) return { ok: false, code: "proof", what: "Your hub does not know this computer's proof yet." };
    const n = d.devices.length + 1;
    const device = { deviceId: `dev_01j${String(900 + n).padStart(23, "0")}`, kind: "laptop" as const, name: String(name), primary: false, joined: true as const, token: `lfd_joined${n}`, revoked: false };
    d.devices.push(device);
    d.list.add(device.deviceId);
    this.wrong = null;
    this.keychain.set("device-token", device.token);
    return { ok: true, deploymentId: d.deploymentId, device: { deviceId: device.deviceId, name: device.name }, space: { spaceId: d.spaceId, name: d.spaceName, totalBytes: 0 }, plan: "free", place: "dev", madeOn: d.devices[0]?.name, madeAt: 0 };
  }

  private randomSeed = 0;

  /** Puts the package assets and a GitHub release of `version` in place. */
  publish(version: string): void {
    this.version = version;
    this.fs.writeSync(`${PKG}/assets/router/worker.js`, `export default {}; // router ${version}`);
    this.fs.writeSync(`${PKG}/assets/router/web/index.html`, "<!doctype html>");
    this.fs.writeSync(`${PKG}/assets/router/web/_headers`, "/*\n  X-Frame-Options: DENY\n");
    this.fs.writeSync(`${PKG}/assets/deploy/install.sh`, INSTALL_SH);
    this.fs.writeSync(`${PKG}/assets/deploy/data-key.sh`, DATA_KEY_SH);
    this.fs.writeSync(`${PKG}/assets/acp/package.json`, ACP_MANIFEST);
    this.fs.writeSync(`${PKG}/assets/acp/package-lock.json`, ACP_LOCK);
    this.packTool(`${PKG}/assets/wrangler`);
    // A run with --dev takes the checkout's.
    this.packTool("/src/lunafold/setup/wrangler");
    const archives: Record<string, string> = {};
    for (const [os, arch] of [["darwin", "arm64"], ["darwin", "amd64"], ["linux", "amd64"], ["linux", "arm64"]] as const) {
      const name = archiveName(version, os, arch);
      const bytes = tarGz({ lunafold: `binary ${version} ${os}/${arch}` });
      archives[name] = sha256(bytes);
      this.downloads.set(archiveUrl(version, name), bytes);
    }
    const digest = `sha256:${sha256(new TextEncoder().encode(`image ${version}`))}`;
    this.digests = {
      schemaVersion: 1,
      version,
      repository: "hazemdawahi/lunafold",
      archives,
      image: { repository: "ghcr.io/hazemdawahi/lunafold-machine", tag: version, digest, reference: imageReference(version, digest) },
    };
  }

  /** What setup installs Cloudflare's tool from, in the folder `dir` of a package or a checkout. */
  packTool(dir: string): void {
    for (const [name, text] of Object.entries(TOOL_FILES)) this.fs.writeSync(`${dir}/${name}`, text);
  }

  /** A computer that has Cloudflare's tool from a run before, for a test that is about something else of npm. */
  async haveTool(): Promise<this> {
    await loadTool(background(await this.ctx())).result();
    return this;
  }

  private keys(): Io["keys"] {
    const keys = this.screen.keys();
    return {
      ...keys,
      listen: (listener) => {
        // Without a terminal none comes, not even the end of the input.
        if (!this.prompt.interactive) return () => undefined;
        const quiet = keys.listen(listener);
        if (/^Fix: .*press Enter/.test(this.out.at(-1) ?? "")) {
          const what = this.out.findLast((l) => l.startsWith("x "))?.slice(2) ?? "";
          queueMicrotask(() => listener(this.onTrouble(what)));
        }
        return quiet;
      },
    };
  }

  /** Every interface of the fakes; `calls` hears of what goes to an account, a program, the hub and the screen. */
  io(): Io {
    const io = this.fakes();
    const tell = (call: string) => void this.calls.push(call);
    const making = <A extends unknown[], T extends object>(name: string, make: (...args: A) => T) => (...args: A): T => told(name, make(...args), tell);
    return {
      ...io,
      look: told("look", io.look, tell),
      wrangler: making("wrangler", io.wrangler),
      cloudflare: making("cloudflare", io.cloudflare),
      router: making("hub", io.router),
      lunafold: told("lunafold", io.lunafold, tell),
      launchd: told("launchd", io.launchd, tell),
      npm: told("npm", io.npm, tell),
      downloader: told("downloader", io.downloader, tell),
      browser: told("browser", io.browser, tell),
      ssh: told("ssh", io.ssh, tell),
    };
  }

  /** What the program says where something of it is wrong. */
  protected answers(): "no_key" | "refused" | "copied" | "gone" | null {
    return this.wrong === null ? null : ({ locked: "no_key", key: "refused", copied: "copied", gone: "gone" } as const)[this.wrong];
  }
  /** A computer of the list signs for a token when its own is gone (contracts/trust.md §10.2). undefined: it is in no list. */
  private newToken(): string | undefined {
    const me = (this.state().bootstrap as { laptopDeviceId?: string } | undefined)?.laptopDeviceId ?? "";
    for (const [name, d] of this.router.deployments) {
      const its = d.devices.find((x) => x.deviceId === me && !x.revoked);
      if (this.cf.workers.get(name) === undefined || its === undefined || d.list?.has(me) !== true) continue;
      its.token = `lfd_signed${this.t}`;
      this.keychain.set("device-token", its.token);
      return its.token;
    }
    return undefined;
  }

  /** The program's answer to `first-look --room`: it leaves out what is in its list by then. */
  protected roomOf(folder: string): RoomCheck | null {
    this.looks.push(`--room ${folder}`);
    const said = this.rooms.get(folder);
    if (said !== undefined) return typeof said === "function" ? said(this.keptHere) : said;
    const there = [...this.fs.dirs.keys(), ...this.fs.files.keys()].some((path) => path.startsWith(`${folder}/`));
    const all = { roomBytes: 3e9, storage: "do" as const, fits: true, waiting: [], waitingMore: 0, tooLarge: [], tooLargeMore: 0, left: [], leftMore: 0 };
    return there ? { ...all, git: true as const, files: 41_200, bytes: 2.1e9, projects: [{ path: "app", files: 40_000, bytes: 1.9e9 }], more: 11 } : { ...all, files: 0, bytes: 0, projects: [], more: 0 };
  }

  private fakes(): Io {
    const w = this;
    return {
      exec: this.exec.exec,
      look: {
        first: async (_bin, { cwd, folder }) => {
          w.looks.push(folder === undefined ? `--cwd ${cwd}` : `--cwd ${cwd} --folder ${folder}`);
          return w.firstLook;
        },
        size: async (_bin, folder, maxBytes) => {
          w.looks.push(`--size ${folder} --max-bytes ${maxBytes}`);
          const size = w.folderSizes.get(folder);
          return size === undefined ? { files: 3, folders: 2, bytes: 4_096, over: false } : size;
        },
        projects: async (_bin, folder) => {
          w.looks.push(`--projects ${folder}`);
          return w.projects.get(folder) ?? null;
        },
        room: async (_bin, folder) => w.roomOf(folder),
        hub: async (bin) => {
          w.looks.push("--hub");
          const host = (w.state().router as { host?: string } | undefined)?.host;
          if (host === undefined || (await w.fs.stat(bin)) === null) return null;
          if (w.wrong !== null) return w.answers();
          const token = w.keychain.get("device-token") ?? w.newToken();
          if (token === undefined) return "refused";
          return w.router.client(`https://${host}`).status(token).catch((e: ApiError) => (e.status === 401 ? "refused" : null));
        },
      },
      keys: this.keys(),
      fs: this.fs,
      wrangler: (o) => this.cf.wrangler(o),
      cloudflare: (t) => this.cf.api(t),
      fly: (config) => this.fly.provider(config),
      flyctl: {
        available: async () => w.flyctlAvailable,
        loginState: async () => {
          w.flyctlRuns.push("fly auth whoami");
          return w.flyWhoami.shift() ?? (w.flyctlAvailable && w.flyctlSignedIn ? "signed-in" : "signed-out");
        },
        login: async (timeoutMs, onUrl) => {
          w.flyctlRuns.push("fly auth login");
          w.flyLoginLimits.push(timeoutMs);
          onUrl("https://fly.io/app/auth/cli/5f2b9c0e");
          if (w.flyLogin === "abandoned") {
            w.t += timeoutMs; // stopped by setup's limit
            throw new Error("The Fly sign-in failed (`fly auth login` exited with 1).");
          }
          if (w.flyLogin !== "fails") w.flyctlSignedIn = true;
          if (w.flyLogin !== "works") throw new Error("The Fly sign-in failed (`fly auth login` exited with 1).\nError: failed to log in, please try again");
        },
        logout: async () => {
          w.flyctlRuns.push("fly auth logout");
          w.flyctlSignedIn = false;
        },
        createOrgToken: async (org, _name, expiryHours) => {
          w.flyctlRuns.push("fly tokens create org");
          if (!w.flyctlSignedIn) throw new Error("fly tokens create org failed (exit 1).\nError: You must be authenticated to view this.");
          if (!w.flyTokenWorks) throw new Error("fly tokens create org failed (exit 1).\nError: Not authorized to manage this organization.");
          w.flyctlTokens.push({ org, expiryHours });
          return FLY_TOKEN;
        },
        brewAvailable: async () => w.brewAvailable,
        install: async () => {
          w.flyctlRuns.push("brew install flyctl");
          if (!w.brewInstallWorks) throw new Error("Homebrew could not install flyctl (`brew install flyctl` exited with 1; its output is above).");
          w.flyctlAvailable = true;
        },
      },
      router: (url) => this.router.client(url),
      lunafold: {
        keychainSetDeviceToken: async (bin, token) => {
          if (w.fs.files.get(bin) === undefined) throw new Error("binary missing");
          if (w.keychainFailures > 0) {
            w.keychainFailures--;
            throw new Error("keychain failure");
          }
          w.keychain.set("device-token", token);
        },
        trust: async (bin, call, asks) => {
          if (w.fs.files.get(bin) === undefined) throw new Error("binary missing");
          w.trustAsks.push({ call, asks });
          return w.trustSays.shift() ?? w.trust(call, asks);
        },
        waiting: async () => {
          w.waited++;
        },
        keepHere: async (bin, path) => {
          if (w.fs.files.get(bin) === undefined) throw new Error("binary missing");
          // The program looks for the project in the folder that its settings name.
          const spaces = JSON.parse(w.fs.text(`${HOME}/.lunafold/config.json`) ?? "{}").spaces as { path: string }[] | undefined;
          if (spaces?.some((s) => path.startsWith(`${s.path}/`)) !== true) throw new Error(`There is no project ${path} in your workspace.`);
          if (w.keepFails !== null) throw typeof w.keepFails === "string" ? new Error(w.keepFails) : w.keepFails;
          if (!w.keptHere.includes(path)) w.keptHere.push(path);
        },
        hooksInstall: async () => {
          if (w.hooksFailures > 0) {
            w.hooksFailures--;
            throw new Error("lunafold hooks install failed (exit 1).");
          }
          w.hooksInstalled++;
          return w.withTools();
        },
        hooksUninstall: async () => {
          w.hooksUninstalled++;
          return w.withoutTools();
        },
        running: async (bin) => (w.fs.files.get(bin) === undefined ? [] : w.runningJobs),
        mayNotRead: async (bin) => w.fs.files.get(bin) !== undefined && w.mayNotRead,
        atHome: async (_bin, ip, gateway) => w.atHome.has(`${ip} ${gateway}`),
        agentLogin: async (bin, host, ifNeeded) => {
          if (w.fs.files.get(bin) === undefined) throw new Error("binary missing");
          w.agentLogins.push(ifNeeded ? `${host} --if-needed` : host);
          return w.agentLogin();
        },
        openDataWay: async (bin, script, { host, deviceId }) => {
          if (w.fs.files.get(bin) === undefined) throw new Error("binary missing");
          if (script !== DATA_KEY_SH) throw new Error("not data-key.sh");
          w.dataWays.push(`${host} ${deviceId}`);
          if (w.dataWay === "") w.fs.writeSync(`${HOME}/.lunafold/secrets/data/${deviceId}/config`, "Host data\n");
          return w.dataWay;
        },
        closeDataWays: async (bin, script, servers) => {
          if (w.fs.files.get(bin) === undefined) throw new Error("binary missing");
          if (script !== DATA_KEY_SH) throw new Error("not data-key.sh");
          w.dataWaysClosed.push(...servers.map(({ host, deviceId }) => `${host} ${deviceId}`));
          return w.dataWaysLeft;
        },
      },
      launchd: {
        isLoaded: async (l) => w.loaded.has(l),
        runs: async (l) => w.loaded.has(l) && !w.daemonStopped,
        bootout: async (l) => {
          w.loaded.delete(l);
        },
        bootstrap: async (p) => {
          if (w.fs.text(p) === null) throw new Error("plist missing");
          w.loaded.add("com.github.hazemdawahi.lunafold");
          w.daemonStopped = false;
          w.launchdBootstraps++;
        },
      },
      ssh: {
        runScript: async (host, script) => {
          w.onSsh();
          w.sshScripts.push({ host, script });
          const code = w.sshExits.get(host) ?? w.sshExit;
          if (code === 0) w.router.ran(host, w.version, /LUNAFOLD_ENROLL_CODE=(lfe_\w+)/.exec(script)?.[1]);
          return { code, stdout: "", stderr: "" };
        },
        look: async (host, script) => {
          w.sshLooks.push({ host, script });
          const id = w.idsAt.get(host) ?? [...w.router.deployments.values()].flatMap((d) => d.devices).findLast((d) => d.at === host)?.deviceId ?? "";
          return (w.lookThere ?? "check=1\noutcome=docker_missing\nend=1\n").replace("check=1\n", `check=1\ndevice=${id}\n`);
        },
      },
      gh: {
        available: async () => w.ghAvailable,
        authenticated: async () => w.ghAuthenticated,
        attestationVerify: async (file) => {
          if (w.fs.files.get(file) === undefined) throw new Error("archive not on disk");
          w.ghVerified.push(file);
          return { ok: w.ghVerifyOk, output: w.ghVerifyOk ? "" : "no attestation" };
        },
      },
      icloud: {
        holds: async (path) => {
          w.icloudChecks.push(path);
          if (w.icloud === "fail") throw new Error("osascript failed");
          return w.icloud.some((d) => path === d || path.startsWith(`${d}/`));
        },
      },
      npm: {
        which: async () => (w.npmOnPath ? "/opt/homebrew/bin/npm" : null),
        // `npm ci --prefix <p>`: installs what <p>/package-lock.json pins, the adapter's package and entry.
        run: async (args, opts) => {
          const prefix = args[args.indexOf("--prefix") + 1] ?? "";
          const tool = prefix.startsWith(TOOL_ROOT);
          if (tool) {
            const npmrc = args[args.indexOf("--userconfig") + 1] ?? "";
            w.toolRuns.push({ args: [...args], ...opts, npmrc: w.fs.text(npmrc) ?? "", npmrcMode: w.fs.files.get(npmrc)?.mode ?? 0 });
            await w.onTool();
          } else w.npmRuns.push({ args: [...args], ...opts });
          const notice = args.includes("--no-update-notifier") ? "" : `${NPM_UPDATE_NOTICE}\n`;
          const error = tool ? w.toolError : w.npmError;
          if ((tool ? w.toolFails : w.npmFails) > 0) {
            if (tool) w.toolFails--;
            else w.npmFails--;
            if (error === "timeout") {
              w.t += opts.timeoutMs; // killed by setup's timeout
              return { code: 1, stdout: "", stderr: "" };
            }
            if (error === "silent") return { code: 1, stdout: "", stderr: "", stopped: true };
            // Its debug log, in its cache, named last.
            const log = `${opts.env.npm_config_cache}/_logs/2026-12-18T13_56_54_913Z-debug-0.log`;
            w.fs.writeSync(log, error === "offline" ? NPM_OFFLINE_LOG : "0 verbose cli /opt/homebrew/bin/node /opt/homebrew/bin/npm\n1 info using npm@10.9.4");
            return {
              code: 1,
              stdout: "",
              stderr: `${NPM_ERRORS[error]}\n${notice}npm error A complete log of this run can be found in: ${log}`,
            };
          }
          const lock = JSON.parse(w.fs.text(`${prefix}/package-lock.json`) ?? "{}") as { packages?: Record<string, { version: string }> };
          const wrangler = lock.packages?.["node_modules/wrangler"]?.version;
          if (tool && wrangler !== undefined) {
            w.fs.writeSync(`${prefix}/node_modules/wrangler/bin/wrangler.js`, w.toolStarts ? wrangler : "damaged");
            if (w.toolWhole) w.fs.writeSync(`${prefix}/node_modules/@esbuild/darwin-arm64/bin/esbuild`, "esbuild", 0o755);
            return { code: 0, stdout: "added 95 packages in 3s", stderr: notice.trimEnd() };
          }
          const pkg = "node_modules/@agentclientprotocol/claude-agent-acp";
          const version = lock.packages?.[pkg]?.version;
          if (args[0] !== "ci" || version === undefined) return { code: 1, stdout: "", stderr: "npm error `npm ci` needs a package-lock.json" };
          w.fs.writeSync(`${prefix}/${pkg}/package.json`, JSON.stringify({ name: "@agentclientprotocol/claude-agent-acp", version }));
          w.fs.writeSync(`${prefix}/${pkg}/dist/index.js`, "#!/usr/bin/env node\n");
          return { code: 0, stdout: "added 108 packages in 9s", stderr: notice.trimEnd() };
        },
      },
      go: {
        buildLaptopBinary: async (_repo, out) => {
          w.goBuilds++;
          w.fs.writeSync(out, "dev binary", 0o755);
        },
      },
      downloader: {
        download: async (url, maxBytes) => {
          w.downloaded.push(url);
          w.downloadLimits.push(maxBytes);
          const b = w.downloads.get(url);
          if (b === undefined) throw new Error(`404 ${url}`);
          return b;
        },
      },
      prompt: this.prompt,
      browser: {
        here: w.browserHere,
        open: async (u) => {
          w.browserOpened.push(u);
          return w.browserHere && w.browserWorks;
        },
        openSecret: async (u) => {
          (u.includes("/setup#code=") ? w.dashboards : w.browserOpened).push(u);
          return w.browserHere && w.browserWorks;
        },
      },
      out: this.screen.output(),
      clock: {
        now: () => w.t,
        sleep: async (ms) => {
          // The names of the projects come sooner than setup stops to wait for them, as on a computer.
          if (ms === DEFAULTS.setupNamesWaitMs) await new Promise((r) => setImmediate(r));
          w.t += ms;
        },
      },
      random: {
        bytes: (n) => {
          const b = new Uint8Array(n);
          const seed = ++w.randomSeed;
          for (let i = 0; i < n; i++) b[i] = (seed * 31 + i * 7) % 251;
          return b;
        },
      },
      sys: {
        home: HOME,
        tmpdir: TMP,
        uid: 501,
        platform: "darwin",
        osRelease: w.osRelease,
        arch: "arm64",
        hostname: "Owners-MacBook-Pro.local",
        cwd: w.cwd,
        env: this.env,
        pid: 4242,
        processAlive: (pid) => w.alivePids.has(pid),
        bootedAt: 0,
        ...w.sys,
      },
    };
  }

  async ctx(args: string[] = []): Promise<Ctx> {
    const opts = parseOptions(["init", ...args], sessionsOn({ io: { sys: this } }));
    const io = opts.dryRun ? dryRunIo(this.io()) : this.io();
    const paths = pathsFor(io.sys.home, io.sys.platform);
    return {
      io,
      opts,
      pkg: { root: PKG, version: this.version, digests: opts.dev !== undefined ? null : this.digests },
      paths,
      session: {},
      state: await loadState(io.fs, paths.state),
      dryRun: opts.dryRun,
      exit: exitWork(),
      made: new Set(),
    };
  }

  /** What the last run answered. */
  status: number | undefined;

  /** The run and its exit work, as main.ts does them. */
  async init(args: string[] = []): Promise<Ctx> {
    const ctx = await this.ctx(args);
    this.status = undefined;
    try {
      this.status = await runInit(ctx);
    } finally {
      await ctx.exit?.run();
    }
    return ctx;
  }

  async uninstall(args: string[] = []): Promise<void> {
    const ctx = await this.ctx();
    ctx.opts = parseOptions(["uninstall", ...args]);
    try {
      await runUninstall(ctx);
    } finally {
      await ctx.exit?.run();
    }
  }

  state(): Record<string, unknown> {
    return JSON.parse(this.fs.text(`${HOME}/.lunafold/setup-state.json`) ?? "{}") as Record<string, unknown>;
  }

  /** This computer's hub: its Worker's name, which setup draws. */
  get hub(): string {
    const { workerName } = (this.state().router ?? {}) as { workerName?: string };
    if (workerName === undefined) throw new Error("no hub in the record");
    return workerName;
  }
  get hubHost(): string {
    return (this.state().router as { host: string }).host;
  }
  get hubUrl(): string {
    return `https://${this.hubHost}`;
  }
  deployment() {
    return this.router.deployments.get(this.hub);
  }
  liveToken(kind: "laptop" | "machine") {
    return this.router.liveToken(this.hub, kind);
  }

  worker(name = this.hub) {
    const w = this.cf.workers.get(name);
    if (w === undefined) throw new Error(`no worker ${name}`);
    return w;
  }

  flyApp() {
    const [name, app] = [...this.fly.apps.entries()][0] ?? [];
    if (name === undefined || app === undefined) throw new Error("no fly app");
    return { name, app };
  }

  output(): string {
    return this.out.join("\n");
  }
}

/**
 * A computer whose setup began before setup stopped making Fly servers (D-647), on a paid Fly plan: its record names one,
 * so the run goes on with it.
 */
export function freshFlyAnswers(w: World): World {
  const record = { version: 1, done: {}, machine: { provider: "fly", name: "Cloud machine" } };
  w.fs.mkdirSync(`${HOME}/.lunafold`, 0o700);
  w.fs.writeSync(`${HOME}/.lunafold/setup-state.json`, `${JSON.stringify(record)}\n`, 0o600);
  w.prompt.on(/Which Fly plan/, "paid");
  return w;
}
