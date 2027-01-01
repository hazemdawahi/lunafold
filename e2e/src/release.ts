// A packed release under test: LUNAFOLD_E2E_RELEASE names the folder that release.yml and proof.yml make, with
// lunafold-<version>.tgz and the archives of the programs. Every device of a run then has the program out of its archive,
// a computer that joins runs the setup out of the package, with the package's own list of digests, and the hub is the
// package's too, with its page (router.ts).
import { execFileSync } from "node:child_process";
import { existsSync, globSync, mkdirSync, rmSync } from "node:fs";
import { basename, join, resolve } from "node:path";
import { WINDOWS } from "./paths.ts";

export interface Release {
  version: string;
  /** The unpacked npm package. */
  root: string;
  /** The archive for this computer, as setup downloads it. */
  archive: string;
  /** The programs out of that archive. */
  bin: string;
}

let unpacked: Release | null = null;

/** null: no release is named, and a run takes this checkout. It is unpacked anew once for each process: the runs of a state folder come one after another. */
export function packedRelease(stateDir: string, env: NodeJS.ProcessEnv = process.env): Release | null {
  if (!env.LUNAFOLD_E2E_RELEASE) return null;
  if (unpacked !== null) return unpacked;
  const from = resolve(env.LUNAFOLD_E2E_RELEASE);
  const packages = globSync(join(from, "lunafold-*.tgz"));
  if (packages.length !== 1) throw new Error(`LUNAFOLD_E2E_RELEASE: ${from} has ${packages.length} packages, not one`);
  const version = basename(packages[0]!, ".tgz").replace("lunafold-", "");
  const archive = join(from, `lunafold-${version}-${WINDOWS ? "windows" : process.platform}-${process.arch === "arm64" ? "arm64" : "amd64"}.tar.gz`);
  if (!existsSync(archive)) throw new Error(`LUNAFOLD_E2E_RELEASE: there is no ${archive}`);
  const dir = join(stateDir, "packed");
  rmSync(dir, { recursive: true, force: true });
  const bin = join(dir, "bin");
  mkdirSync(bin, { recursive: true });
  const tar = WINDOWS ? join(process.env.SystemRoot ?? "C:\\Windows", "System32", "tar.exe") : "tar";
  execFileSync(tar, ["-xzf", packages[0]!, "-C", dir]);
  execFileSync(tar, ["-xzf", archive, "-C", bin]);
  unpacked = { version, root: join(dir, "package"), archive, bin };
  return unpacked;
}
