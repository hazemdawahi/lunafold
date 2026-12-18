// A fake world for end-to-end runs of setup: every interface of src/io/types.ts backed by in-memory fakes.
import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { gzipSync } from "node:zlib";
import { parseOptions } from "../../src/args.ts";
import { type Ctx, pathsFor } from "../../src/context.ts";
import { DEFAULTS } from "../../src/contract.ts";
import { dryRunIo } from "../../src/io/dry-run.ts";
import type { Choice, Io, Prompter, TextOptions } from "../../src/io/types.ts";
import { archiveName, archiveUrl, imageReference, type ReleaseDigests } from "../../src/lib/release.ts";
import { loadState } from "../../src/state.ts";
import { runInit } from "../../src/steps/init.ts";
import { runUninstall } from "../../src/steps/uninstall.ts";
import { FakeCloudflare, FakeRouter } from "./fake-cloud.ts";
import { FakeFly } from "./fake-fly.ts";
import { FakeFs } from "./fake-fs.ts";

export const HOME = "/Users/owner";
export const TMP = "/tmp/fake";
export const PKG = "/pkg";
export const FOLDER = `${HOME}/notes`;
export const FLY_TOKEN = "FlyV1 fm2_orgtoken_for_tests";
/** The repository's deploy/install.sh: the packaged copy in the fake package. */
export const INSTALL_SH = readFileSync(new URL("../../../deploy/install.sh", import.meta.url), "utf8");
/** The repository's machine/acp/ (the ACP adapter's package.json and lockfile): packaged as assets/acp/. */
export const ACP_MANIFEST = readFileSync(new URL("../../../machine/acp/package.json", import.meta.url), "utf8");
export const ACP_LOCK = readFileSync(new URL("../../../machine/acp/package-lock.json", import.meta.url), "utf8");
/** Where setup installs the adapter (agents.md §2.1). */
export const ACP_DIR = `${HOME}/.lunafold/agents/claude-agent-acp/${DEFAULTS.claudeAgentAcpVersion}`;
export const CLAUDE_TOKEN ="sk-ant-oat01-test-token-not-real-0123456789";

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
    const a = this.find(q);
    const v = a === undefined ? (def ?? choices[0]?.value) : String(a);
    const c = choices.find((x) => x.value === v);
    if (c === undefined) throw new Error(`no choice ${String(v)} for "${q}" (${choices.map((x) => x.value).join(", ")})`);
    return c.value;
  }
  async pause(m: string) {
    this.find(m);
  }
}

export class World {
  t = 1_800_000_000_000;
  fs = new FakeFs();
  cf = new FakeCloudflare(this.fs);
  router = new FakeRouter(this.cf, () => this.t);
  fly = new FakeFly();
  prompt = new FakePrompter();
  out: string[] = [];
  keychain = new Map<string, string>();
  keychainFailures = 0;
  hooksInstalled = 0;
  hooksFailures = 0;
  hooksUninstalled = 0;
  doctorRuns = 0;
  loaded = new Set<string>();
  launchdBootstraps = 0;
  sshScripts: { host: string; script: string }[] = [];
  sshExit = 0;
  ghAvailable = true;
  ghAuthenticated = true;
  ghVerifyOk = true;
  ghVerified: string[] = [];
  claudeAvailable = false;
  setupTokenRuns = 0;
  flyctlAvailable = false;
  flyctlTokens: { org: string; expiryHours: number }[] = [];
  downloads = new Map<string, Uint8Array>();
  downloaded: string[] = [];
  downloadLimits: number[] = [];
  browserOpened: string[] = [];
  alivePids = new Set<number>();
  env: Record<string, string | undefined> = { PATH: "/opt/homebrew/bin:/usr/bin:/bin" };
  /** The fake npm: present on PATH; `npmFails` runs exit 1 as without the registry. */
  npmOnPath = true;
  npmFails = 0;
  npmRuns: { args: string[]; env: Record<string, string>; cwd: string; timeoutMs: number }[] = [];
  goBuilds = 0;
  version = "1.2.3";
  digests!: ReleaseDigests;

  constructor() {
    this.fs.mkdirSync(HOME, 0o750);
    this.fs.mkdirSync(TMP, 0o777);
    this.fs.mkdirSync(FOLDER);
    this.publish("1.2.3");
    this.prompt.on(/^Paste the token$/, CLAUDE_TOKEN).on(/^Fly organization token$/, FLY_TOKEN);
    this.router.onMachineStop = () => {
      for (const app of this.fly.apps.values()) for (const m of app.machines) m.state = "stopped";
    };
  }

  private randomSeed = 0;

  /** Puts the package assets and a GitHub release of `version` in place. */
  publish(version: string): void {
    this.version = version;
    this.fs.writeSync(`${PKG}/assets/router/worker.js`, `export default {}; // router ${version}`);
    this.fs.writeSync(`${PKG}/assets/router/web/index.html`, "<!doctype html>");
    this.fs.writeSync(`${PKG}/assets/router/web/_headers`, "/*\n  X-Frame-Options: DENY\n");
    this.fs.writeSync(`${PKG}/assets/deploy/install.sh`, INSTALL_SH);
    this.fs.writeSync(`${PKG}/assets/acp/package.json`, ACP_MANIFEST);
    this.fs.writeSync(`${PKG}/assets/acp/package-lock.json`, ACP_LOCK);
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

  io(): Io {
    const w = this;
    return {
      fs: this.fs,
      wrangler: (o) => this.cf.wrangler(o),
      cloudflare: (t) => this.cf.api(t),
      fly: (config) => this.fly.provider(config),
      flyctl: {
        available: async () => w.flyctlAvailable,
        createOrgToken: async (org, _name, expiryHours) => {
          w.flyctlTokens.push({ org, expiryHours });
          return FLY_TOKEN;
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
        hooksInstall: async () => {
          if (w.hooksFailures > 0) {
            w.hooksFailures--;
            throw new Error("lunafold hooks install failed (exit 1).");
          }
          w.hooksInstalled++;
        },
        hooksUninstall: async () => {
          w.hooksUninstalled++;
        },
        doctor: async () => {
          w.doctorRuns++;
          return true;
        },
      },
      launchd: {
        isLoaded: async (l) => w.loaded.has(l),
        bootout: async (l) => {
          w.loaded.delete(l);
        },
        bootstrap: async (p) => {
          if (w.fs.text(p) === null) throw new Error("plist missing");
          w.loaded.add("com.github.hazemdawahi.lunafold");
          w.launchdBootstraps++;
        },
      },
      ssh: {
        runScript: async (host, script) => {
          w.sshScripts.push({ host, script });
          return { code: w.sshExit, stdout: "", stderr: "" };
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
      claude: {
        available: async () => w.claudeAvailable,
        setupToken: async () => {
          w.setupTokenRuns++;
        },
      },
      npm: {
        which: async () => (w.npmOnPath ? "/opt/homebrew/bin/npm" : null),
        // `npm ci --prefix <p>`: installs what <p>/package-lock.json pins, the adapter's package and entry.
        run: async (args, opts) => {
          w.npmRuns.push({ args: [...args], ...opts });
          if (w.npmFails > 0) {
            w.npmFails--;
            return {
              code: 1,
              stdout: "",
              stderr:
                "npm error code ENOTFOUND\nnpm error network request to https://registry.npmjs.org/ failed\n" +
                `npm error A complete log of this run can be found in: ${opts.env.npm_config_cache}/_logs/debug-0.log`,
            };
          }
          const prefix = args[args.indexOf("--prefix") + 1] ?? "";
          const lock = JSON.parse(w.fs.text(`${prefix}/package-lock.json`) ?? "{}") as { packages?: Record<string, { version: string }> };
          const pkg = "node_modules/@agentclientprotocol/claude-agent-acp";
          const version = lock.packages?.[pkg]?.version;
          if (args[0] !== "ci" || version === undefined) return { code: 1, stdout: "", stderr: "npm error `npm ci` needs a package-lock.json" };
          w.fs.writeSync(`${prefix}/${pkg}/package.json`, JSON.stringify({ name: "@agentclientprotocol/claude-agent-acp", version }));
          w.fs.writeSync(`${prefix}/${pkg}/dist/index.js`, "#!/usr/bin/env node\n");
          return { code: 0, stdout: "added 108 packages in 9s", stderr: "" };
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
        open: async (u) => {
          w.browserOpened.push(u);
        },
      },
      out: {
        step: (m) => w.out.push(`== ${m}`),
        info: (m) => w.out.push(m),
        warn: (m) => w.out.push(`! ${m}`),
        success: (m) => w.out.push(`ok ${m}`),
        block: (m) => w.out.push(m),
      },
      clock: {
        now: () => w.t,
        sleep: async (ms) => {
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
        arch: "arm64",
        hostname: "Owners-MacBook-Pro.local",
        cwd: FOLDER,
        env: this.env,
        pid: 4242,
        processAlive: (pid) => w.alivePids.has(pid),
      },
    };
  }

  async ctx(args: string[] = []): Promise<Ctx> {
    const opts = parseOptions(["init", ...args]);
    const io = opts.dryRun ? dryRunIo(this.io()) : this.io();
    const paths = pathsFor(HOME);
    return {
      io,
      opts,
      pkg: { root: PKG, version: this.version, digests: opts.dev !== undefined ? null : this.digests },
      paths,
      session: {},
      state: await loadState(this.fs, paths.state),
      dryRun: opts.dryRun,
    };
  }

  async init(args: string[] = []): Promise<Ctx> {
    const ctx = await this.ctx(args);
    await runInit(ctx);
    return ctx;
  }

  async uninstall(args: string[] = []): Promise<void> {
    const ctx = await this.ctx();
    ctx.opts = parseOptions(["uninstall", ...args]);
    await runUninstall(ctx);
  }

  state(): Record<string, unknown> {
    return JSON.parse(this.fs.text(`${HOME}/.lunafold/setup-state.json`) ?? "{}") as Record<string, unknown>;
  }

  worker(name = "lunafold") {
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

/** Answers for a standard fresh install: Fly machine on a paid plan. */
export function freshFlyAnswers(w: World): World {
  w.prompt
    .on(/Workers plan/, "paid")
    .on(/Where should sessions continue/, "fly")
    .on(/How should the cloud machine sign in/, "oauth")
    .on(/Which Fly plan/, "paid")
    .on(/Create an app password/, true)
    .on(/Stay signed in to Cloudflare/, false);
  return w;
}
