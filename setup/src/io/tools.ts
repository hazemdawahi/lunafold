// Thin wrappers over local commands. Secrets go to children only on stdin.
import { existsSync } from "node:fs";
import { basename, dirname, isAbsolute, join } from "node:path";
import { DEFAULTS, type Os } from "../contract.ts";
import { ApiError, KEEP_WHOLE, SetupError } from "../errors.ts";
import { atHome } from "../lib/at-home.ts";
import { closeDataWays, openDataWay } from "../lib/data-key.ts";
import { fromRegistry } from "../lib/adapter.ts";
import { backoffMs } from "../lib/retry.ts";
import { npmByNode, onWindows, started, WINDOWS_PROGRAMS } from "../lib/windows.ts";
import type { Platform } from "../platform/index.ts";
import { lastUsefulLine } from "../ui/look.ts";
import { asObject, type FetchFn } from "./http.ts";
import type {
  Browser,
  Clock,
  Downloader,
  Exec,
  ExecResult,
  FlyCtl,
  Fs,
  Gh,
  GoBuilder,
  ICloud,
  Launchd,
  Look,
  LunafoldCli,
  Npm,
  Ssh,
  TrustAnswer,
} from "./types.ts";

export const tail = (r: ExecResult) => `${r.stderr}\n${r.stdout}`.trim().split("\n").slice(-8).join("\n");
const linesOf = (text: string): string[] => text.split("\n").map((line) => line.trim()).filter((line) => line !== "");
/** The last thing that a program said, for a "Why:". */
const saidBy = (command: string, r: ExecResult): string => lastUsefulLine(`${r.stdout}\n${r.stderr}`) ?? `\`${command}\` ended with status ${r.code}.`;
/** Over SSH a Mac keeps its Keychain locked, and nobody logged in there means no place for a background program. */
export const AT_IT = "run the same command again in a terminal window on this computer itself.";

export function lunafoldCli(exec: Exec): LunafoldCli {
  return {
    async keychainSetDeviceToken(bin, token) {
      const r = await exec.run(bin, ["keychain", "set", "device-token"], { stdin: token });
      if (onWindows()) started(r);
      if (r.code !== 0) throw new SetupError("keychain_failed", "This computer's key could not be stored.", AT_IT, { why: saidBy("lunafold keychain set", r) });
    },
    async trust(bin, call, asks) {
      // No limit of time: a person reads, writes a code down and answers.
      const r = await exec.run(bin, ["trust", call], { stdin: JSON.stringify(asks), inherit: true, answers: true });
      const answer = trustAnswer(r);
      // Ctrl-C there: the program took back what it had asked for, and has no answer.
      if (answer === null && r.code === 130) throw new SetupError("stopped", "You stopped it.", "run the same command again.");
      if (answer === null) throw new SetupError("trust_failed", "Lunafold's program could not go on.", "run the same command again.");
      return answer;
    },
    async waiting(bin) {
      // Whatever comes of it, this run is over and well.
      await exec.run(bin, ["yes", "--waiting"], { inherit: true }).catch(() => undefined);
    },
    async keepHere(bin, path) {
      const r = await exec.run(bin, ["projects", "--keep-here", path], { timeoutMs: DEFAULTS.setupHttpTimeoutMs });
      const refused = r.code === 2 && r.timedOut !== true ? lastUsefulLine(r.stderr) : null;
      if (refused !== null) throw new SetupError("project_not_whole", refused, KEEP_WHOLE);
      if (r.code !== 0 || r.timedOut === true) throw new Error(lastUsefulLine(r.stderr) ?? `\`lunafold projects --keep-here\` ended with status ${r.code}.`);
    },
    async hooksInstall(bin) {
      const r = await exec.run(bin, ["hooks", "install"]);
      if (r.code !== 0) throw new SetupError("hooks_failed", `lunafold hooks install failed (exit ${r.code}).\n${tail(r)}`);
      return linesOf(r.stderr);
    },
    async hooksUninstall(bin) {
      const r = await exec.run(bin, ["hooks", "uninstall"]);
      if (r.code !== 0) throw new SetupError("hooks_failed", `lunafold hooks uninstall failed (exit ${r.code}).\n${tail(r)}`);
      return linesOf(r.stderr);
    },
    async running(bin) {
      try {
        const r = await exec.run(bin, ["__running"], { timeoutMs: DEFAULTS.setupHttpTimeoutMs, reads: true });
        const { jobs } = asObject(JSON.parse(r.code === 0 && r.timedOut !== true ? r.stdout : "{}"));
        const all = Array.isArray(jobs) ? (jobs.map(Object) as { id?: unknown; name?: unknown }[]) : [];
        return all.flatMap(({ id, name }) => (typeof id === "string" && typeof name === "string" ? [{ id, name }] : []));
      } catch {
        return []; // a program that is broken holds nothing up
      }
    },
    async mayNotRead(bin, folder) {
      try {
        const r = await exec.run(bin, ["status", "--json"], { timeoutMs: DEFAULTS.setupHttpTimeoutMs, reads: true });
        const { spaces } = asObject(JSON.parse(r.code === 0 && r.timedOut !== true ? r.stdout : "{}"));
        const all = Array.isArray(spaces) ? (spaces.map(Object) as { path?: unknown; state?: unknown; lastError?: { code?: unknown } | null }[]) : [];
        return all.some((s) => s.path === folder && s.state === "paused_root_missing" && s.lastError?.code === "forbidden");
      } catch {
        return false;
      }
    },
    async agentLogin(bin, host, ifNeeded) {
      return (await exec.run(bin, ["agent", "login", "claude", "--on", host, ...(ifNeeded ? ["--if-needed"] : [])], { inherit: true })).code === 0;
    },
    atHome: (bin, ip, gateway) => atHome(exec.run, bin, ip, gateway),
    openDataWay: (bin, script, server) => openDataWay(exec.run, bin, script, server),
    closeDataWays: (bin, script, servers) => closeDataWays(exec.run, bin, script, servers),
  };
}

/** One JSON object, whose `ok` says the same as the status. null: the program itself failed, and that is no answer. */
export function trustAnswer(r: Pick<ExecResult, "code" | "stdout">): TrustAnswer | null {
  let o: Record<string, unknown>;
  try {
    o = asObject(JSON.parse(r.stdout));
  } catch {
    return null;
  }
  if (o.ok === true && r.code === 0) return { ...o, ok: true };
  if (o.ok !== false || typeof o.code !== "string" || typeof o.what !== "string") return null;
  return { ok: false, code: o.code, what: o.what, ...(typeof o.fix === "string" ? { fix: o.fix } : {}) };
}

export function launchd(exec: Exec, uid: number, clock: Clock): Launchd {
  const domain = `gui/${uid}`;
  const print = (label: string) => exec.run("/bin/launchctl", ["print", `${domain}/${label}`]);
  const isLoaded = async (label: string) => (await print(label)).code === 0;
  return {
    isLoaded,
    // One that ended by itself stays loaded and has no number of a process.
    async runs(label) {
      const { code, stdout } = await print(label);
      return code === 0 && /^\s*pid = \d+$/m.test(stdout);
    },
    async bootout(label) {
      if (!(await isLoaded(label))) return;
      const r = await exec.run("/bin/launchctl", ["bootout", `${domain}/${label}`]);
      if (r.code !== 0 && (await isLoaded(label))) {
        throw new SetupError("launchd_failed", "Lunafold could not be stopped in the background.", AT_IT, { why: saidBy("launchctl bootout", r) });
      }
    },
    async bootstrap(plistPath) {
      // Right after a bootout launchd can still be tearing the old job down ("5: Input/output error").
      for (let n = 1; ; n++) {
        const r = await exec.run("/bin/launchctl", ["bootstrap", domain, plistPath]);
        if (r.code === 0) return;
        // Over SSH, with nobody logged in at the Mac, there is no place for it.
        if (n >= 3) throw new SetupError("launchd_failed", "Lunafold could not be started in the background.", AT_IT, { why: saidBy("launchctl bootstrap", r) });
        await clock.sleep(backoffMs(n));
      }
    },
  };
}

/** An SSH destination: `[user@]host` or an ~/.ssh/config alias; never an option. */
export function validateSshHost(host: string): string | null {
  if (!/^[A-Za-z0-9._@:%[\]-]+$/.test(host) || host.startsWith("-")) return "use [user@]host or an SSH config alias";
  return null;
}

export function ssh(exec: Exec): Ssh {
  const args = (host: string, ...more: string[]): string[] => {
    const err = validateSshHost(host);
    if (err) throw new SetupError("usage", `Invalid SSH host "${host}": ${err}.`);
    return ["-T", "-a", "-k", "-x", "-o", "ClearAllForwardings=yes", ...more, "--", host, "sh -s"];
  };
  return {
    runScript: async (host, script) => exec.run("ssh", args(host), { stdin: script, inherit: true }),
    look: async (host, script) => (await exec.run("ssh", args(host, "-o", "BatchMode=yes"), { stdin: script, timeoutMs: DEFAULTS.addLookTimeoutMs })).stdout,
  };
}

export function gh(exec: Exec): Gh {
  return {
    available: async () => (await exec.which("gh")) !== null,
    authenticated: async () => (await exec.run("gh", ["auth", "status"])).code === 0,
    async attestationVerify(file, repo) {
      const r = await exec.run("gh", ["attestation", "verify", file, "--repo", repo]);
      return { ok: r.code === 0, output: tail(r) };
    },
  };
}

/** JavaScript for Automation: prints "yes" when macOS keeps the item at argv[0] in iCloud Drive, else "no". */
export const UBIQUITOUS_JXA = [
  'ObjC.import("Foundation");',
  "function run(argv) {",
  "  const url = $.NSURL.fileURLWithPath(argv[0]).URLByResolvingSymlinksInPath;",
  "  const values = ObjC.deepUnwrap(url.resourceValuesForKeysError($([$.NSURLIsUbiquitousItemKey]), null));",
  '  return values && values.NSURLIsUbiquitousItemKey === true ? "yes" : "no";',
  "}",
].join("\n");

/** One short osascript (about 60 ms); a failure or a timeout counts as not in iCloud Drive. */
export function icloud(exec: Exec): ICloud {
  return {
    async holds(path) {
      const r = await exec.run("/usr/bin/osascript", ["-l", "JavaScript", "-e", UBIQUITOUS_JXA, path], { timeoutMs: 5_000 });
      return r.code === 0 && r.stdout.trim() === "yes";
    },
  };
}

export function flyctl(exec: Exec): FlyCtl {
  /** The flyctl setup installed with Homebrew, when Homebrew's bin folder is not on PATH. */
  let inBrewBin: string | null = null;
  const bin = async () => (await exec.which("fly")) ?? (await exec.which("flyctl")) ?? inBrewBin;
  const brew = async () => {
    for (const b of ["brew", ...BREW_PATHS]) {
      const found = await exec.which(b);
      if (found !== null) return found;
    }
    return null;
  };
  const limit = { timeoutMs: DEFAULTS.setupHttpTimeoutMs };
  return {
    available: async () => (await bin()) !== null,
    async loginState() {
      const b = await bin();
      if (b === null) return "signed-out";
      for (let n = 1; ; n++) {
        const r = await exec.run(b, ["auth", "whoami"], limit);
        if (r.code === 0) return "signed-in";
        // fly-go's ErrNoAuthToken: "No access token available. Please login with 'flyctl auth login'".
        if (/no access token/i.test(`${r.stderr}\n${r.stdout}`)) return "signed-out";
        if (n === 2 || r.timedOut === true) return "unknown";
      }
    },
    async login(timeoutMs, onUrl) {
      const b = installed(await bin());
      const shown = new Set<string>();
      const scan = (line: string) => {
        for (const url of addresses(line)) {
          if (!shown.has(url)) {
            shown.add(url);
            onUrl(url);
          }
        }
      };
      const partial = { stdout: "", stderr: "" };
      const r = await exec.run(b, ["auth", "login"], {
        timeoutMs,
        onOutput: (text, stream) => {
          const lines = (partial[stream] + text).split(/\r\n|\r|\n/);
          partial[stream] = lines.pop() ?? "";
          lines.forEach(scan);
        },
      });
      scan(partial.stdout);
      scan(partial.stderr);
      if (r.code !== 0) throw new SetupError("flyctl_failed", `The Fly sign-in failed (\`fly auth login\` exited with ${r.code}).${errorLine(r)}`);
    },
    async logout() {
      const r = await exec.run(installed(await bin()), ["auth", "logout"], limit);
      if (r.code !== 0) throw new SetupError("flyctl_failed", `Signing out of Fly failed (\`fly auth logout\` exited with ${r.code}).${errorLine(r)}`);
    },
    async createOrgToken(org, name, expiryHours) {
      const b = installed(await bin());
      const r = await exec.run(b, ["tokens", "create", "org", "--org", org, "--name", name, "--expiry", `${expiryHours}h`, "--json"], limit);
      if (r.timedOut === true) {
        throw new SetupError("flyctl_timeout", `\`fly tokens create org\` did not answer within ${DEFAULTS.setupHttpTimeoutMs / 1000} seconds.`);
      }
      let token: unknown = null;
      try {
        token = (JSON.parse(r.stdout) as { token?: unknown }).token;
      } catch {
        token = null;
      }
      if (r.code !== 0 || typeof token !== "string") {
        throw new SetupError("flyctl_failed", `fly tokens create org failed (exit ${r.code}).\n${r.stderr.trim().split("\n").slice(-6).join("\n")}`);
      }
      return token;
    },
    brewAvailable: async () => (await brew()) !== null,
    async install() {
      const b = await brew();
      if (b === null) throw new SetupError("brew_missing", "Homebrew is not installed.");
      const r = await exec.run(b, ["install", "flyctl"], { inherit: true });
      if (r.code !== 0) {
        throw new SetupError("flyctl_install_failed", `Homebrew could not install flyctl (\`brew install flyctl\` exited with ${r.code}; its output is above).`);
      }
      if ((await bin()) !== null) return;
      // Homebrew's bin folder is not on PATH: flyctl runs from there.
      const prefix = (await exec.run(b, ["--prefix"])).stdout.trim();
      const binDir = isAbsolute(prefix) ? join(prefix, "bin") : dirname(b);
      inBrewBin = await exec.which(join(binDir, "flyctl"));
      if (inBrewBin === null) {
        throw new SetupError("flyctl_missing", `Homebrew installed flyctl, but setup cannot find it: it is neither on your PATH nor in ${binDir}.`);
      }
    },
  };
}

function installed(bin: string | null): string {
  if (bin === null) throw new SetupError("flyctl_missing", "flyctl is not installed.");
  return bin;
}

/** Homebrew's `brew` on Apple silicon and on Intel Macs, for a PATH without it. */
const BREW_PATHS = ["/opt/homebrew/bin/brew", "/usr/local/bin/brew"];

const ANSI = /\u001b\[[0-9;]*m/g;

/** The https addresses in a line of flyctl's output, never one with an email address in it. */
function addresses(line: string): string[] {
  return [...line.replace(ANSI, "").matchAll(/https:\/\/[^\s"'()<>]+/g)]
    .map((m) => m[0].replace(/[.,;:]+$/, ""))
    .filter((url) => !url.includes("@"));
}

/** flyctl's last "Error: …" line with any email address left out, on a line of its own; "" when it printed none. */
function errorLine(r: ExecResult): string {
  const line = `${r.stderr}\n${r.stdout}`
    .split(/\r\n|\r|\n/)
    .map((l) => l.replace(ANSI, "").trim())
    .filter((l) => l.startsWith("Error"))
    .at(-1);
  return line === undefined ? "" : `\n${line.replace(/[\w.+-]+@[\w-]+(\.[\w-]+)+/g, "(email)")}`;
}

const SECOND = 1000;

/** `started`: what `npm_execpath` says, the npm whose `npx` runs setup. It need not be on the PATH. */
export function npmCli(exec: Exec, fs: Fs, started = ""): Npm {
  const script = async () => (/[\\/]npm-cli\.js$/.test(started) && (await fs.stat(started)) !== null ? started : null);
  const which = async () => {
    // As its own script it needs no cmd.exe, which would read signs in a folder's name as commands (D-862).
    if (onWindows()) return npmByNode(process.execPath, existsSync) ?? (await script()) ?? exec.which("npm");
    return (await exec.which("npm")) ?? script();
  };
  return {
    which,
    async run(own, { silent, ...opts }) {
      const found = (await which()) ?? "npm";
      const [npm, args] = onWindows() && found.endsWith(".js") ? [process.execPath, [found, ...own]] : [found, own];
      if (silent === undefined) return exec.run(npm, args, opts);
      const dead = new AbortController();
      let had = 0;
      // Counted by looks and not by the clock: a computer that slept meanwhile gives its registry the same time.
      let quietMs = 0;
      const look = async () => {
        const has = await fromRegistry(fs, opts.env.npm_config_cache ?? "");
        quietMs = has === null || has > had ? 0 : quietMs + SECOND;
        had = has ?? 0;
        silent(quietMs >= DEFAULTS.setupHelpAfterMs);
        if (quietMs >= DEFAULTS.setupHttpTimeoutMs) dead.abort();
      };
      const looks = setInterval(() => void look(), SECOND);
      return exec.run(npm, args, { ...opts, signal: dead.signal }).finally(() => clearInterval(looks));
    },
  };
}

/** cgo as in a release: only macOS needs it. The icon of a PC needs none, so it is always there; the one of a Mac is not. */
export function goBuilder(exec: Exec, env: Record<string, string>, os: Os): GoBuilder {
  return {
    async buildLaptopBinary(repoRoot, out) {
      const tray = os === "windows" ? ["-tags", "lunafold_tray"] : [];
      // Without a console: what starts at sign-in shows no window (D-427).
      const quiet = basename(out) === WINDOWS_PROGRAMS[1] ? ["-ldflags", "-H=windowsgui"] : [];
      const r = await exec.run("go", ["build", ...tray, ...quiet, "-o", out, "./cmd/lunafold"], {
        cwd: join(repoRoot, "app"),
        env: { ...env, CGO_ENABLED: os === "darwin" ? "1" : "0" },
      });
      if (r.code !== 0) throw new SetupError("dev_build_failed", `go build failed (exit ${r.code}).\n${tail(r)}`);
    },
  };
}

/** The person sits at another computer. */
export const overSsh = (env: Readonly<Record<string, string | undefined>>): boolean =>
  [env.SSH_CONNECTION, env.SSH_TTY].some((v) => (v ?? "") !== "");

export function browser(io: { exec: Exec; fs: Fs; home: string }, env: Readonly<Record<string, string | undefined>>, platform: Platform): Browser {
  const display = platform.display(env);
  return {
    here: display && !overSsh(env),
    open: async (url) => display && (await platform.open(io.exec, url)),
    openSecret: async (url) => display && (await platform.openSecret(io, url)),
  };
}

/** `lunafold first-look` (architecture.md §4.2): a program without it, a late answer and another shape are all null. */
export function look(exec: Exec): Look {
  const run = (bin: string, args: string[], timeoutMs: number): Promise<ExecResult> => exec.run(bin, ["first-look", ...args], { timeoutMs });
  function read<T>(r: ExecResult, readable: (o: Record<string, unknown>) => boolean): T | null {
    if (r.code !== 0) return null;
    try {
      const o = asObject(JSON.parse(r.stdout));
      return readable(o) ? (o as T) : null;
    } catch {
      return null;
    }
  }
  const ask = async <T>(bin: string, args: string[], timeoutMs: number, readable: (o: Record<string, unknown>) => boolean): Promise<T | null> =>
    read(await run(bin, args, timeoutMs), readable);
  return {
    // It stops by itself after `setupLookMs`; twice that is for a program that hangs.
    first: (bin, { cwd, folder }) =>
      ask(
        bin,
        ["--cwd", cwd, ...(folder === undefined ? [] : ["--folder", folder])],
        2 * DEFAULTS.setupLookMs,
        (o) => typeof o.complete === "boolean" && Array.isArray(o.agents) && Array.isArray(o.folders),
      ),
    size: (bin, folder, maxBytes) =>
      ask(
        bin,
        ["--size", folder, "--max-bytes", String(maxBytes)],
        DEFAULTS.setupHttpTimeoutMs,
        (o) => [o.files, o.folders, o.bytes].every((n) => typeof n === "number") && typeof o.over === "boolean",
      ),
    projects: (bin, folder) =>
      ask(
        bin,
        ["--projects", folder],
        2 * DEFAULTS.setupLookMs,
        ({ projects, more }) =>
          typeof more === "number" && Array.isArray(projects) && projects.every((p: Record<string, unknown> | null) => typeof p?.path === "string" && typeof p.name === "string"),
      ),
    room: (bin, folder) =>
      ask(
        bin,
        ["--room", folder],
        DEFAULTS.setupRoomCheckMs,
        (o) => typeof o.fits === "boolean" && [o.files, o.bytes, o.more, o.waitingMore, o.tooLargeMore, o.leftMore].every((n) => typeof n === "number") && [o.projects, o.waiting, o.tooLarge, o.left].every(Array.isArray),
      ),
    async hub(bin) {
      const r = await run(bin, ["--hub"], DEFAULTS.setupHttpTimeoutMs);
      if (r.code === 3) return "refused";
      if (r.code === 4) return "no_key";
      if (r.code === 5) return "copied";
      if (r.code === 6) return "gone";
      return read(r, (o) => typeof o.deploymentId === "string" && Array.isArray(o.devices) && Array.isArray(o.spaces));
    },
  };
}

/** Streams a download, stopping at `maxBytes` and when no data arrives for `setupHttpTimeoutMs`. */
export function downloader(fetchFn: FetchFn): Downloader {
  return {
    async download(url, maxBytes) {
      const tooLarge = () => new SetupError("download_too_large", `${url} is larger than ${maxBytes} bytes.`);
      const network = (e: unknown) => new ApiError("download", 0, null, `GET ${url}: ${(e as Error).message}`, true);
      const ctrl = new AbortController();
      let timer = setTimeout(() => ctrl.abort(new Error("no data received")), DEFAULTS.setupHttpTimeoutMs);
      const kick = () => {
        clearTimeout(timer);
        timer = setTimeout(() => ctrl.abort(new Error("no data received")), DEFAULTS.setupHttpTimeoutMs);
      };
      try {
        let res: Response;
        try {
          res = await fetchFn(url, { redirect: "follow", signal: ctrl.signal });
        } catch (e) {
          throw network(e);
        }
        if (res.status !== 200) {
          await res.body?.cancel().catch(() => undefined);
          throw new ApiError("download", res.status, null, `GET ${url}: HTTP ${res.status}`, res.status >= 500 || res.status === 429);
        }
        if (Number(res.headers.get("content-length") ?? "0") > maxBytes) {
          await res.body?.cancel().catch(() => undefined);
          throw tooLarge();
        }
        const chunks: Uint8Array[] = [];
        let total = 0;
        const reader = res.body?.getReader();
        while (reader !== undefined) {
          const next = await reader.read().catch((e: unknown) => {
            throw network(e);
          });
          if (next.done) break;
          kick();
          total += next.value.byteLength;
          if (total > maxBytes) {
            await reader.cancel().catch(() => undefined);
            throw tooLarge();
          }
          chunks.push(next.value);
        }
        const body = new Uint8Array(total);
        let offset = 0;
        for (const c of chunks) {
          body.set(c, offset);
          offset += c.byteLength;
        }
        return body;
      } finally {
        clearTimeout(timer);
      }
    },
  };
}
