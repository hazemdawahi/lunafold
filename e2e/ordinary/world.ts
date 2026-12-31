// What the tests of ordinary files share: the maker of real files (app/internal/testfiles), a PATH without Git and without an
// agent, and whether two folders are the same.
import { execFileSync } from "node:child_process";
import { existsSync, lstatSync, mkdirSync, readdirSync, readFileSync, symlinkSync } from "node:fs";
import { dirname, join } from "node:path";
import { it } from "vitest";
import { harnessEnv, REPO_ROOT } from "../src/paths.ts";
import { sha256 } from "../src/scenario.ts";
import { scenarioGate } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";

export const env = harnessEnv();
export const gate = await scenarioGate(env);
if (gate.binaries === null) it.skip(`ordinary files wait for: ${gate.missing.join("; ")}`, () => {});

export const SYNC_MS = 90_000;

let maker = "";
function make(...args: string[]): void {
  if (maker === "") {
    const out = join(env.stateDir, "bin", "makefiles");
    mkdirSync(dirname(out), { recursive: true });
    execFileSync("go", ["build", "-o", out, "./internal/testfiles/makefiles"], { cwd: join(REPO_ROOT, "app"), stdio: ["ignore", "ignore", "pipe"], timeout: 600_000 });
    maker = out;
  }
  execFileSync(maker, args, { stdio: ["ignore", "ignore", "pipe"] });
}

/** The whole folder of testfiles.Folder: every kind and size of file, every sort of name, no project. */
export const makeFolder = (dir: string, seed = 1): void => make("folder", dir, String(seed));
/** One real file of about `bytes` bytes, of the kind that its name says. */
export function makeFile(path: string, seed: number, bytes: number): void {
  mkdirSync(dirname(path), { recursive: true });
  make("file", path, String(seed), String(bytes));
}
/** Throws when that file is not whole. */
export const whole = (path: string): void => make("check", path);

/** A folder with the system's programs but Git, for the PATH of a computer that has none, nor an agent. */
export function bareSystem(dir: string): string {
  mkdirSync(dir, { recursive: true });
  for (const from of ["/usr/bin", "/bin", "/usr/sbin", "/sbin"]) {
    for (const name of readdirSync(from)) {
      if (!/^(git|scalar)([-.]|$)/.test(name) && !existsSync(join(dir, name))) symlinkSync(join(from, name), join(dir, name));
    }
  }
  return dir;
}

/** The files and folders below `root` by path, a file with the sum of its bytes. A name counts as the workspace spells it. */
export function tree(root: string): Map<string, string> {
  const out = new Map<string, string>();
  const walk = (dir: string, below: string): void => {
    for (const name of readdirSync(dir)) {
      if (name.startsWith(".lunafold-tmp-") || name === ".DS_Store") continue;
      const [full, path] = [join(dir, name), `${below}${name.normalize("NFC")}`];
      try {
        if (lstatSync(full).isDirectory()) {
          out.set(path, "folder");
          walk(full, `${path}/`);
        } else out.set(path, sha256(readFileSync(full)));
      } catch (err) {
        if ((err as NodeJS.ErrnoException).code !== "ENOENT") throw err; // a daemon at work renames and deletes
      }
    }
  };
  if (existsSync(root)) walk(root, "");
  return out;
}

/** Waits until the two folders hold the same. */
export const same = (what: string, a: string, b: string, timeoutMs = SYNC_MS): Promise<true> =>
  waitFor(what, (seen) => {
    const [x, y] = [tree(a), tree(b)];
    const differ = [...new Set([...x.keys(), ...y.keys()])].filter((path) => x.get(path) !== y.get(path)).sort();
    seen.value = `${differ.length} of ${x.size} differ: ${differ.slice(0, 8).join(", ")}`;
    return differ.length === 0 ? true : undefined;
  }, { timeoutMs, intervalMs: 500 });
