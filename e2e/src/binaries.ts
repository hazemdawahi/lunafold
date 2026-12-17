// The Go binaries under test: `lunafold` (daemon, runner, CLI) and the fake ACP agent, built from app/ into the
// state directory (or taken from LUNAFOLD_E2E_BIN_DIR), and the feature probe that says whether they have the
// test switches the scenarios need (docs/integration/harness.md, "Needs from components").
import { execFile } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { promisify } from "node:util";
import { REPO_ROOT, type HarnessEnv } from "./paths.ts";

const run = promisify(execFile);

export interface Binaries {
  lunafold: string;
  fakeAgent: string;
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
  let dir = env.binDir;
  if (dir === null) {
    dir = join(env.stateDir, "bin");
    mkdirSync(dir, { recursive: true });
    const app = join(REPO_ROOT, "app");
    const tags = env.goTags.trim() === "" ? [] : ["-tags", env.goTags];
    await run("go", ["build", ...tags, "-o", join(dir, "lunafold"), "./cmd/lunafold"], { cwd: app, timeout: 600_000 });
    await run("go", ["build", "-o", join(dir, "fake-acp-agent"), "./cmd/fake-acp-agent"], { cwd: app, timeout: 600_000 });
  }
  const lunafold = join(dir, "lunafold");
  const fakeAgent = join(dir, "fake-acp-agent");
  for (const p of [lunafold, fakeAgent]) if (!existsSync(p)) throw new Error(`missing binary ${p}`);
  const probe = await probeTestHooks(lunafold);
  return { lunafold, fakeAgent, ...probe };
}

/**
 * `LUNAFOLD_TEST_HOOKS=1 lunafold version --json` → `{"version", "testHooks": [...]}` (need N5). Side-effect free by
 * contract: it reads no config, no Keychain and no network. A binary that does not answer JSON has no test switches.
 */
export async function probeTestHooks(lunafold: string): Promise<{ version: string; versionJson: boolean; testHooks: string[] }> {
  const home = mkdtempSync(join(tmpdir(), "lunafold-e2e-probe-"));
  try {
    const { stdout } = await run(lunafold, ["version", "--json"], {
      env: { PATH: "/usr/bin:/bin", HOME: home, LUNAFOLD_TEST_HOOKS: "1" },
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
