// The Go binaries under test: `lunafold` (daemon, runner, CLI) and the fake ACP agent, built from app/ into the
// state directory (or taken from LUNAFOLD_E2E_BIN_DIR), and the feature probe that says whether they have the
// test switches the scenarios need (docs/integration/harness.md, "Needs from components").
import { execFile } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, rmSync, symlinkSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { promisify } from "node:util";
import { homeEnv, program, REPO_ROOT, WINDOWS, type HarnessEnv } from "./paths.ts";
import { packedRelease } from "./release.ts";

const run = promisify(execFile);

export interface Binaries {
  lunafold: string;
  fakeAgent: string;
  /** Carries the control socket to a port on Windows, where Node.js opens no Unix socket (app/cmd/lf-unix-proxy); null elsewhere. */
  unixProxy: string | null;
  version: string;
  /** Whether `lunafold version --json` answered JSON (need N5). */
  versionJson: boolean;
  /** Test switches the binary reports with LUNAFOLD_TEST_HOOKS=1 (`lunafold version --json`). */
  testHooks: string[];
}

const VERSION_JSON_NEED = "N5 `lunafold version --json` with testHooks (app-runtime)";

/**
 * Switches the scenarios rely on, with the need (docs/integration/harness.md) that provides each. Without all of
 * them a scenario never starts the binaries: the laptop daemon would otherwise reach the login Keychain.
 */
export const REQUIRED_TEST_HOOKS: Record<string, string> = {
  secrets_dir: "N1 LUNAFOLD_TEST_SECRETS_DIR (app-runtime)",
  ca_file: "N2 LUNAFOLD_TEST_CA_FILE (app-runtime)",
  no_power_source: "N3 no IOKit power source under test hooks (app-runtime)",
  local_runner: "N4 runner: no Claude install or tool setup under LUNAFOLD_ACP_AGENT_COMMAND, temp root inside the run (app-runtime)",
  power: "test route POST /v1/test/power (app-runtime, exists)",
  network: "test route POST /v1/test/network (app-runtime, exists)",
};

export async function ensureBinaries(env: HarnessEnv): Promise<Binaries> {
  if (env.binDir !== null) return binariesIn(env.binDir);
  const release = packedRelease(env.stateDir);
  if (release !== null) {
    // Only the stand-ins of the test are built: no release has them.
    await run("go", ["build", "-o", join(release.bin, program("fake-acp-agent")), "./cmd/fake-acp-agent"], { cwd: join(REPO_ROOT, "app"), timeout: 600_000 });
    if (WINDOWS) await buildUnixProxy(release.bin);
    return binariesIn(release.bin);
  }
  return build(env, join(REPO_ROOT, "app"), join(env.stateDir, "bin"));
}

/**
 * The binaries of an earlier release, built from its tag in this clone: an older device beside today's hub, which has to
 * keep working (contracts/README.md §2). Null when the clone does not hold the tag (a shallow one).
 */
export async function releaseBinaries(env: HarnessEnv, tag: string): Promise<Binaries | null> {
  const dir = join(env.stateDir, `release-${tag}`);
  mkdirSync(dir, { recursive: true });
  const tar = join(dir, "app.tar");
  try {
    await run("git", ["archive", "--output", tar, tag, "app"], { cwd: REPO_ROOT });
  } catch {
    return null;
  }
  await run("tar", ["-xf", tar, "-C", dir]);
  const b = await build(env, join(dir, "app"), join(dir, "bin"));
  // As for today's binaries (scenarioGate): a daemon without every test switch would reach the login Keychain.
  const missing = missingNeeds(b);
  if (missing.length > 0) throw new Error(`the release ${tag} cannot run here, it misses: ${missing.join("; ")}`);
  return b;
}

/**
 * The hub and the setup of an earlier release, taken from its tag as their source; null without the tag. A computer joins
 * with that setup when it is NewComputer's `setupFrom`.
 */
export async function releaseSource(env: HarnessEnv, tag: string): Promise<string | null> {
  const dir = join(env.stateDir, `release-${tag}`, "hub");
  mkdirSync(dir, { recursive: true });
  const tar = join(dir, "hub.tar");
  try {
    await run("git", ["archive", "--output", tar, tag, "router/src", "router/tsconfig.json", "contracts", "providers", "setup", "machine", "e2e/src"], { cwd: REPO_ROOT });
  } catch {
    return null;
  }
  await run("tar", ["-xf", tar, "-C", dir]);
  const installed = join(dir, "setup", "node_modules");
  if (!existsSync(installed)) symlinkSync(join(REPO_ROOT, "setup", "node_modules"), installed, "dir");
  return dir;
}

async function build(env: HarnessEnv, app: string, dir: string): Promise<Binaries> {
  mkdirSync(dir, { recursive: true });
  const tags = env.goTags.trim() === "" ? [] : ["-tags", env.goTags];
  await run("go", ["build", ...tags, "-o", join(dir, program("lunafold")), "./cmd/lunafold"], { cwd: app, timeout: 600_000 });
  await run("go", ["build", "-o", join(dir, program("fake-acp-agent")), "./cmd/fake-acp-agent"], { cwd: app, timeout: 600_000 });
  if (WINDOWS) await buildUnixProxy(dir);
  return binariesIn(dir);
}

/** `lf-unix-proxy` in `dir`; it also gives a program a terminal, on every system. */
export async function buildUnixProxy(dir: string): Promise<string> {
  const path = join(dir, program("lf-unix-proxy"));
  await run("go", ["build", "-o", path, "./cmd/lf-unix-proxy"], { cwd: join(REPO_ROOT, "app"), timeout: 600_000 });
  return path;
}

async function binariesIn(dir: string): Promise<Binaries> {
  const lunafold = join(dir, program("lunafold"));
  const fakeAgent = join(dir, program("fake-acp-agent"));
  const unixProxy = WINDOWS ? join(dir, program("lf-unix-proxy")) : null;
  for (const p of [lunafold, fakeAgent, ...(unixProxy === null ? [] : [unixProxy])]) if (!existsSync(p)) throw new Error(`missing binary ${p}`);
  const probe = await probeTestHooks(lunafold);
  return { lunafold, fakeAgent, unixProxy, ...probe };
}

/**
 * `LUNAFOLD_TEST_HOOKS=1 lunafold version --json` → `{"version", "testHooks": [...]}` (need N5). Side-effect free by
 * contract: it reads no config, no Keychain and no network. A binary that does not answer JSON has no test switches.
 */
export async function probeTestHooks(lunafold: string): Promise<{ version: string; versionJson: boolean; testHooks: string[] }> {
  const home = mkdtempSync(join(tmpdir(), "lunafold-e2e-probe-"));
  try {
    const { stdout } = await run(lunafold, ["version", "--json"], {
      env: { PATH: "/usr/bin:/bin", ...homeEnv(home, home), LUNAFOLD_TEST_HOOKS: "1" },
      timeout: 15_000,
    });
    try {
      const v = JSON.parse(stdout) as { version?: unknown; testHooks?: unknown };
      const hooks = Array.isArray(v.testHooks) ? v.testHooks.filter((h): h is string => typeof h === "string") : [];
      return { version: typeof v.version === "string" ? v.version : "unknown", versionJson: true, testHooks: hooks };
    } catch {
      return { version: stdout.trim().replace(/^lunafold\s+/, ""), versionJson: false, testHooks: [] };
    }
  } catch {
    return { version: "unknown", versionJson: false, testHooks: [] };
  } finally {
    rmSync(home, { recursive: true, force: true });
  }
}

/** The needs a binary still misses (empty = the scenarios can run). */
export function missingNeeds(b: Pick<Binaries, "testHooks" | "versionJson">): string[] {
  const missing = Object.entries(REQUIRED_TEST_HOOKS)
    .filter(([hook]) => !b.testHooks.includes(hook))
    .map(([, need]) => need);
  return b.versionJson ? missing : [VERSION_JSON_NEED, ...missing];
}
