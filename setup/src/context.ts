import { join } from "node:path";
import type { Options } from "./args.ts";
import { LAUNCHD_LABEL } from "./constants.ts";
import { type Awake, awakeIn, DEFAULTS } from "./contract.ts";
import type { CloudflareAccount, Io, SystemInfo, Wait } from "./io/types.ts";
import type { ReleaseDigests } from "./lib/release.ts";
import type { StoragePick } from "./lib/storage-choice.ts";
import { saveState, type SetupState } from "./state.ts";

/** Secrets of this run. Memory only: never written to disk, never logged, dropped at exit. */
export interface Session {
  /** One line for each agent whose own settings could not get Lunafold's tools, until the last lines say them. */
  toolNotes?: string[];
  /** What the line says that waits for Cloudflare's tool, and that line once somebody waits (`toolLoaded`). */
  toolWords?: string;
  toolLine?: Wait;
  cloudflareToken?: string;
  /**
   * The folder of this run's own Cloudflare sign-in (`WranglerMode.home`, config.md §4), from before the sign-in starts
   * until it is ended and the folder is gone.
   */
  cloudflareHome?: string;
  /** While the person has Cloudflare's page open: stops the sign-in. */
  cloudflareAsking?: AbortController;
  /** What the sign-in may do: the person can leave a permission out on Cloudflare's page. */
  cloudflarePermissions?: string[];
  /** Set from CLOUDFLARE_API_TOKEN: no page opens, and there is no sign-in to end. */
  cloudflareApiToken?: string;
  /**
   * Nobody said which of several accounts: the ones that setup did not take, where a hub can lie too, and whether the one
   * it took is named after the person's email.
   */
  cloudflareGuess?: { others: CloudflareAccount[]; own: boolean };
  /** The Workers that this run has looked at, when none of them was a hub. */
  workersKnown?: ReadonlySet<string>;
  /** When this run gave the account its name at workers.dev. */
  addressMadeAt?: number;
  /** The org token of this run (pasted or minted with flyctl); never stored (machine.md §3.1). */
  flyToken?: string;
  /**
   * setup ran `fly auth login` itself in this run where flyctl had no login, so it offers `fly auth logout` at the end
   * (D-130).
   */
  flyLoggedInBySetup?: boolean;
  /** setup used a flyctl login from before this run: it asks at the end whether to keep it (D-130, S-4). */
  flyLoggedInBefore?: boolean;
  /** The app-scoped deploy token on its way into the Worker secret FLY_API_TOKEN. */
  flyDeployToken?: { token: string; expiresAt: number };
  /** The machine's new Anthropic API key, until it is written into the machine's secrets. */
  apiKey?: string;
  /** The owner chose his Claude plan for the server: Claude's own sign-in there, at the end of this run (D-355). */
  claudePlan?: true;
  /** Where the hub keeps its files, picked by this run and with the name of its bucket (steps/storage.ts). */
  storage?: StoragePick;
  /** The line about the hub's new storage was said. */
  moveSaid?: true;
  s3?: { accessKeyId: string; secretAccessKey: string };
  bootstrapToken?: { token: string; sha256: string };
  adminToken?: string;
  laptopToken?: string;
  machineToken?: string;
  enrollment?: { code: string; expiresAt: number };
  /** This run took the hub back, which ended the key of every server (auth.md §6). */
  recovered?: true;
  /** No secret: how the person goes on after Ctrl-C, where it is not init's way. A sentence without its full stop. */
  goOn?: string;
}

export interface Paths {
  dir: string;
  config: string;
  state: string;
  lock: string;
  binDir: string;
  bin: string;
  /** Agent software setup installs: `claude-agent-acp/<claudeAgentAcpVersion>/` (agents.md §2.1). */
  agentsDir: string;
  /** What setup alone starts: `wrangler/<wranglerVersion>/` (config.md §7). */
  toolsDir: string;
  logsDir: string;
  plist: string;
}

export interface Pkg {
  /** Package root (holds assets/ and release-digests.json). */
  root: string;
  version: string;
  /** null in dev mode or when the file is missing (then only dev mode works). */
  digests: ReleaseDigests | null;
}

/** What has to happen on every way out of a run: the end, a stop, a signal (open-run.ts). */
export interface ExitWork {
  /** `work` ends by itself in a bounded time. It runs once, the newest first; the function add answers takes it out. */
  add(work: () => void | Promise<void>): () => void;
  /** Runs what is there; one that fails holds up no other. While it runs, a second call waits for the same end. */
  run(): Promise<void>;
}

export function exitWork(): ExitWork {
  const left: (() => void | Promise<void>)[] = [];
  let running: Promise<void> | null = null;
  const all = async () => {
    for (let work = left.pop(); work !== undefined; work = left.pop()) {
      try {
        await work();
      } catch {
        // The others still run.
      }
    }
  };
  return {
    add(work) {
      left.push(work);
      return () => {
        const at = left.lastIndexOf(work);
        if (at >= 0) left.splice(at, 1);
      };
    },
    run: () =>
      (running ??= all().finally(() => {
        running = null;
      })),
  };
}

/**
 * What setup makes, on this computer and in the account. A step puts it into `Ctx.made` right before the call that makes
 * it and takes it out when the answer says that nothing was made: so a cut in the middle hides nothing (run/exists.ts).
 */
export type Made =
  | "folder"
  | "program"
  /** An agent's part (`acpAdapter`), once it is whole. */
  | "part"
  /** Cloudflare's tool (`cloudflareTool`). */
  | "tool"
  /** The account's workers.dev name. */
  | "address"
  | "storage"
  | "hub"
  /** This computer's token, in the Keychain or in its file. */
  | "token"
  | "config"
  | "hooks"
  | "background"
  /** A line in the shell's profile. */
  | "profile_line";

export interface Ctx {
  io: Io;
  opts: Options;
  pkg: Pkg;
  paths: Paths;
  session: Session;
  state: SetupState;
  dryRun: boolean;
  /** Both from openRun; absent where a test runs single steps. */
  exit?: ExitWork;
  /** Writes in place of `persist` what this computer keeps of a record that is not its own (steps/hub-care.ts). */
  save?: () => Promise<void>;
  made?: Set<Made>;
}

export function pathsFor(home: string, platform: string = process.platform): Paths {
  const dir = join(home, ".lunafold");
  return {
    dir,
    config: join(dir, "config.json"),
    state: join(dir, "setup-state.json"),
    lock: join(dir, "setup.lock"),
    binDir: join(dir, "bin"),
    bin: join(dir, "bin", platform === "win32" ? "lunafold.exe" : "lunafold"),
    agentsDir: join(dir, "agents"),
    toolsDir: join(dir, "tools"),
    logsDir: join(dir, "logs"),
    plist: join(home, "Library", "LaunchAgents", `${LAUNCHD_LABEL}.plist`),
  };
}

/** For tests: sessions of our own (config.md §3). Exactly `on`, and only with the test hooks; anything else is off. */
export const sessionsOn = ({ io }: { io: { sys: Pick<SystemInfo, "env"> } }): boolean => io.sys.env.LUNAFOLD_TEST_HOOKS === "1" && io.sys.env.LUNAFOLD_SESSIONS === "on";

/** What is awake of what sleeps in this version (launch.md §2). For tests: the variable counts only with their hooks. */
export const awakeOn = ({ io }: { io: { sys: Pick<SystemInfo, "env"> } }): Awake =>
  awakeIn({ LUNAFOLD_AWAKE: io.sys.env.LUNAFOLD_TEST_HOOKS === "1" ? io.sys.env.LUNAFOLD_AWAKE : undefined });

/** What node starts, in the one place of this version's tool, or in the tree `at`: never the one of a project or of the PATH. */
export const wranglerJs = ({ toolsDir }: Pick<Paths, "toolsDir">, at = join(toolsDir, "wrangler", DEFAULTS.wranglerVersion)): string =>
  join(at, "node_modules", "wrangler", "bin", "wrangler.js");

/** By the record itself: work behind the screen has a `Ctx` of its own with the same record. */
const saving = new WeakMap<SetupState, Promise<void>>();
/** One save after another: of two at once the older text could land last. */
export const persist = (ctx: Ctx): Promise<void> => {
  if (ctx.save !== undefined) return ctx.save();
  ctx.state.setupVersion = ctx.pkg.version;
  const save = () => saveState(ctx.io.fs, ctx.paths.state, ctx.state);
  const saved = (saving.get(ctx.state) ?? Promise.resolve()).then(save, save);
  saving.set(ctx.state, saved);
  return saved;
};

/** The router origin once the host is known. */
export function routerUrl(ctx: Ctx): string {
  const host = ctx.state.router?.host;
  if (host === undefined) throw new Error("router host not chosen yet");
  return `https://${host}`;
}
