// Temporary directories (SEC-25): secrets files live in a fresh 0700 `mkdtemp` directory outside the repo and are
// deleted in `finally`; directories left behind by a killed run are removed at the next start.
import { join } from "node:path";
import type { Fs } from "../io/types.ts";

export const TEMP_PREFIXES = {
  secrets: "lunafold-secrets-",
  deploy: "lunafold-deploy-",
  wrangler: "lunafold-wrangler-",
  download: "lunafold-download-",
  npm: "lunafold-npm-",
} as const;

const live = new Set<string>();
/** Directories to delete synchronously if the process is interrupted (cli.ts wires SIGINT/SIGTERM). */
export const liveTempDirs = (): string[] => [...live];

export async function withTempDir<T>(fs: Fs, tmpdir: string, prefix: string, fn: (dir: string) => Promise<T>): Promise<T> {
  const dir = await fs.mkdtemp(join(tmpdir, prefix));
  live.add(dir);
  try {
    return await fn(dir);
  } finally {
    await fs.remove(dir);
    live.delete(dir);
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

/** Removes `lunafold-*` temp directories of earlier runs; returns their names. */
export async function removeStaleTempDirs(fs: Fs, tmpdir: string): Promise<string[]> {
  const prefixes = Object.values(TEMP_PREFIXES);
  const stale = (await fs.readdir(tmpdir)).filter((n) => prefixes.some((p) => n.startsWith(p)));
  for (const name of stale) {
    const path = join(tmpdir, name);
    if (!live.has(path)) await fs.remove(path);
  }
  return stale;
}
