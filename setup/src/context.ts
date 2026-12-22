import { join } from "node:path";
import type { Options } from "./args.ts";
import { LAUNCHD_LABEL } from "./constants.ts";
import type { Io } from "./io/types.ts";
import type { ReleaseDigests } from "./lib/release.ts";
import { saveState, type SetupState } from "./state.ts";

/** Secrets of this run. Memory only: never written to disk, never logged, dropped at exit. */
export interface Session {
  cloudflareToken?: string;
  /** setup ran `wrangler login` itself, so it offers `wrangler logout` at the end. */
  loggedInBySetup?: boolean;
  /** wrangler was logged in before setup ran: setup asks at the end whether to keep that login (S-4). */
  loggedInBefore?: boolean;
  /** Set from CLOUDFLARE_API_TOKEN: wrangler then never touches the keyring. */
  cloudflareApiToken?: string;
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
  /** The command for a sign-in to Claude on the server that this run did not see happen: the summary names it. */
  signInLater?: string;
  s3?: { accessKeyId: string; secretAccessKey: string };
  bootstrapToken?: { token: string; sha256: string };
  adminToken?: string;
  /** Passkeys the owner did not re-confirm in recovery but the router refused to delete. */
  untrustedPasskeys?: string[];
  laptopToken?: string;
  machineToken?: string;
  enrollment?: { code: string; expiresAt: number };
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

export interface Ctx {
  io: Io;
  opts: Options;
  pkg: Pkg;
  paths: Paths;
  session: Session;
  state: SetupState;
  dryRun: boolean;
}

export function pathsFor(home: string): Paths {
  const dir = join(home, ".lunafold");
  return {
    dir,
    config: join(dir, "config.json"),
    state: join(dir, "setup-state.json"),
    lock: join(dir, "setup.lock"),
    binDir: join(dir, "bin"),
    bin: join(dir, "bin", "lunafold"),
    agentsDir: join(dir, "agents"),
    logsDir: join(dir, "logs"),
    plist: join(home, "Library", "LaunchAgents", `${LAUNCHD_LABEL}.plist`),
  };
}

export const persist = (ctx: Ctx): Promise<void> => {
  ctx.state.setupVersion = ctx.pkg.version;
  return saveState(ctx.io.fs, ctx.paths.state, ctx.state);
};

/** The router origin once the host is known. */
export function routerUrl(ctx: Ctx): string {
  const host = ctx.state.router?.host;
  if (host === undefined) throw new Error("router host not chosen yet");
  return `https://${host}`;
}
