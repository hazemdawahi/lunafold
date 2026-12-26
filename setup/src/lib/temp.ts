// Temporary directories (SEC-25): secrets files live in a fresh 0700 `mkdtemp` directory outside the repo and are
// deleted in `finally`; directories left behind by a killed run are removed at the next start.
import { basename, join } from "node:path";
import { LAUNCHD_LABEL, SYSTEMD_UNIT } from "../constants.ts";
import { freeFs } from "../io/over.ts";
import type { Fs } from "../io/types.ts";
import { onWindows, WINDOWS_PROGRAMS } from "./windows.ts";

export const TEMP_PREFIXES = {
  secrets: "lunafold-secrets-",
  deploy: "lunafold-deploy-",
  wrangler: "lunafold-wrangler-",
  download: "lunafold-download-",
  npm: "lunafold-npm-",
  /** In the home folder: a page that opens a link (platform/linux.ts). */
  page: "lunafold-page-",
} as const;

/**
 * The folder of one Cloudflare sign-in (config.md §4). It stands apart from the others: an earlier run's is signed out
 * before it goes (steps/cloudflare.ts).
 */
export const SIGN_IN_PREFIX = "lunafold-cf-";

const live = new Set<string>();
/** Directories to delete synchronously if the process is interrupted (open-run.ts wires the signals). */
export const liveTempDirs = (): string[] => [...live];

/** A fresh folder, mode 0700, for whoever ends it with `dropTempDir`. */
export async function openTempDir(fs: Fs, tmpdir: string, prefix: string): Promise<string> {
  // Its name is heard also when a signal comes meanwhile: the end of the process deletes it.
  const dir = await freeFs(fs).mkdtemp(join(tmpdir, prefix));
  live.add(dir);
  return dir;
}

export async function dropTempDir(fs: Fs, dir: string): Promise<void> {
  await fs.remove(dir);
  live.delete(dir);
}

export async function withTempDir<T>(fs: Fs, tmpdir: string, prefix: string, fn: (dir: string) => Promise<T>): Promise<T> {
  const dir = await openTempDir(fs, tmpdir, prefix);
  try {
    return await fn(dir);
  } finally {
    await dropTempDir(fs, dir);
  }
}

/** Writes `secrets` as JSON (no dotenv `$VAR` expansion) into a fresh 0700 directory; deleted when `fn` settles. */
export function withSecretsFile<T>(
  fs: Fs,
  tmpdir: string,
  secrets: Record<string, string>,
  fn: (file: string) => Promise<T>,
): Promise<T> {
  return withTempDir(fs, tmpdir, TEMP_PREFIXES.secrets, async (dir) => {
    const file = join(dir, "secrets.json");
    await fs.writeFileAtomic(file, JSON.stringify(secrets), 0o600);
    return fn(file);
  });
}

/**
 * The folders in `tmpdir` that earlier runs left there. Everyone can write to /tmp, so only a real folder of this user
 * with mode 0700 is ours: anything else with such a name is left alone. On Windows it is in the user's own profile.
 */
export async function staleTempDirs(fs: Fs, tmpdir: string, uid: number, prefixes: readonly string[]): Promise<string[]> {
  const stale: string[] = [];
  for (const name of await fs.readdir(tmpdir).catch(() => [])) {
    const path = join(tmpdir, name);
    if (live.has(path) || !prefixes.some((p) => name.startsWith(p))) continue;
    const it = await fs.lstat(path).catch(() => null);
    if (it !== null && it.isDirectory && it.uid === uid && (it.mode === 0o700 || onWindows())) stale.push(path);
  }
  return stale;
}

const WRITES = ["setup.lock", "setup-state.json", "config.json", "lunafold", ...WINDOWS_PROGRAMS, SYSTEMD_UNIT, `${LAUNCHD_LABEL}.plist`];
/** Removes what a run that was killed had not finished writing (`beside` in io/fs.ts). */
export async function removeHalfFiles(fs: Fs, dirs: string[]): Promise<void> {
  const half = (name: string) => /\.[0-9a-f]{12}\.tmp$/.test(name) && WRITES.some((file) => name.startsWith(`.${file}.`));
  for (const dir of dirs) {
    for (const name of await fs.readdir(dir).catch(() => [])) if (half(name)) await fs.remove(join(dir, name)).catch(() => undefined);
  }
}

/** Removes those of `TEMP_PREFIXES`; returns their names. One that cannot be removed stays, and stops nothing. */
export async function removeStaleTempDirs(fs: Fs, tmpdir: string, uid: number): Promise<string[]> {
  const removed: string[] = [];
  for (const path of await staleTempDirs(fs, tmpdir, uid, Object.values(TEMP_PREFIXES))) {
    try {
      await fs.remove(path);
      removed.push(basename(path));
    } catch {
      // The next run tries again.
    }
  }
  return removed;
}
