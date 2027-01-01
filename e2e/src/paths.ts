// Repository paths, harness options from the environment, and run directories.
import { randomBytes } from "node:crypto";
import { mkdirSync, readdirSync, rmSync, statSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

export const E2E_ROOT = resolve(dirname(fileURLToPath(import.meta.url)), "..");
export const REPO_ROOT = resolve(E2E_ROOT, "..");

/** The harness runs on a Windows PC: only windows/day.test.ts does. */
export const WINDOWS = process.platform === "win32";
/** The file of a program: `.exe` behind its name on Windows. */
export const program = (name: string): string => (WINDOWS ? `${name}.exe` : name);

/** What a program finds a home folder and its temporary files by. On Windows it needs a few more variables to start at all. */
export function homeEnv(home: string, tmp: string): Record<string, string> {
  if (!WINDOWS) return { HOME: home, TMPDIR: tmp };
  const kept = ["SystemRoot", "SystemDrive", "windir", "ComSpec", "PATHEXT", "ProgramFiles", "ProgramData"].flatMap((name) => {
    const value = process.env[name];
    return value === undefined ? [] : [[name, value] as const];
  });
  const data = join(home, "AppData");
  return { ...Object.fromEntries(kept), HOME: home, USERPROFILE: home, APPDATA: join(data, "Roaming"), LOCALAPPDATA: join(data, "Local"), TEMP: tmp, TMP: tmp };
}

/**
 * Options other agents set to run the harness on their own port range and directories:
 * - LUNAFOLD_E2E_PORT_BASE (default 18900): a run uses base+0 … base+29 (PORTS below).
 * - LUNAFOLD_E2E_STATE_DIR (default e2e/.state): run directories and built binaries.
 * - LUNAFOLD_E2E_BIN_DIR: prebuilt `lunafold` and `fake-acp-agent` (else built from app/ into <state>/bin).
 * - LUNAFOLD_E2E_GO_TAGS (default `lunafold_wire`): build tags for `lunafold` (harmless once the tag is removed).
 * - LUNAFOLD_E2E_KEEP=1: keep run directories after a passing run (failed runs are always kept).
 * - LUNAFOLD_E2E_REQUIRE_SCENARIOS=1: scenarios fail instead of skipping when the binaries miss a need.
 * - CI=true (GitHub Actions): no run directory is pruned (newRunDir), so the CI job uploads every failed run's logs.
 */
export interface HarnessEnv {
  portBase: number;
  stateDir: string;
  binDir: string | null;
  goTags: string;
  keep: boolean;
  requireScenarios: boolean;
}

export function harnessEnv(env: NodeJS.ProcessEnv = process.env): HarnessEnv {
  const base = Number(env.LUNAFOLD_E2E_PORT_BASE ?? "18900");
  if (!Number.isInteger(base) || base < 1024 || base > 65535 - PORT_SPAN) {
    throw new Error(`LUNAFOLD_E2E_PORT_BASE must be an integer port between 1024 and ${65535 - PORT_SPAN}`);
  }
  return {
    portBase: base,
    stateDir: resolve(env.LUNAFOLD_E2E_STATE_DIR ?? join(E2E_ROOT, ".state")),
    binDir: env.LUNAFOLD_E2E_BIN_DIR ? resolve(env.LUNAFOLD_E2E_BIN_DIR) : null,
    goTags: env.LUNAFOLD_E2E_GO_TAGS ?? "lunafold_wire",
    keep: env.LUNAFOLD_E2E_KEEP === "1",
    requireScenarios: env.LUNAFOLD_E2E_REQUIRE_SCENARIOS === "1",
  };
}

/** Ports a run uses, as offsets from the base. Unit tests use the `test*` slots for their own servers. */
export const PORTS = {
  router: 0,
  routerInspector: 1,
  provider: 2,
  push: 3,
  cloud: 4,
  npm: 5,
  line: 6,
  wire: 7,
  secondLine: 8,
  // Web apps of the server. A forward to one listens on the next port, since everything runs on this computer.
  app: 10,
  secondApp: 12,
  testProvider: 20,
  testRouter: 21,
  testRouterInspector: 22,
} as const;
export const PORT_SPAN = 30;

export function port(base: number, slot: keyof typeof PORTS): number {
  return base + PORTS[slot];
}

/**
 * A fresh run directory `<state>/<id>`. Ids are short because the daemon's control socket lives at
 * `<run>/l/h/.lunafold/run/daemon.sock` and macOS caps socket paths at 103 bytes.
 */
export function newRunDir(stateDir: string, env: NodeJS.ProcessEnv = process.env): { id: string; dir: string } {
  mkdirSync(stateDir, { recursive: true, mode: 0o700 });
  // Under CI (GitHub Actions sets CI=true) the job uploads the failed runs' logs once every test is done: none may go
  // before. Each job starts with an empty state directory, and passing runs remove their own.
  if (env.CI !== "true") pruneRuns(stateDir, 5);
  const id = `${Date.now().toString(36)}${randomBytes(2).toString("hex")}`;
  const dir = join(stateDir, id);
  mkdirSync(dir, { mode: 0o700 });
  return { id, dir };
}

/** Keeps the newest `keep` run directories (failed runs stay for their logs until newer runs push them out). */
function pruneRuns(stateDir: string, keep: number): void {
  const runs = readdirSync(stateDir)
    .filter((n) => /^[0-9a-z]{8,}[0-9a-f]{4}$/.test(n))
    .map((n) => ({ n, t: statSync(join(stateDir, n)).mtimeMs }))
    .sort((a, b) => b.t - a.t);
  for (const r of runs.slice(keep)) rmSync(join(stateDir, r.n), { recursive: true, force: true });
}

export const MAX_SOCKET_PATH = 103;
