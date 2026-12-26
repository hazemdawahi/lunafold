// A repository as the hub has it, laid out on a Mac or on Linux and looked at with that system's own git. The day of a PC
// writes what the hub holds into one file, since Windows cannot keep an executable bit; run by itself, this checks such a
// file: node windows/checkout.ts <file>
import { execFileSync } from "node:child_process";
import { chmodSync, lstatSync, mkdirSync, mkdtempSync, readFileSync, readlinkSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

/** One entry of the hub: a file with its bytes, or a link. */
export interface Stored {
  path: string;
  exec: boolean;
  target?: string;
  base64?: string;
}

/** What is wrong with the repository below `dir`; empty: it is clean, build.sh runs and docs/current is a link. */
export function looksWrong(dir: string): string[] {
  const git = (...args: string[]): string =>
    execFileSync("git", ["-C", dir, ...args], { encoding: "utf8", env: { PATH: process.env.PATH ?? "/usr/bin:/bin", HOME: dir, GIT_CONFIG_NOSYSTEM: "1" } });
  const wrong: string[] = [];
  const status = git("status", "--porcelain");
  if (status !== "") wrong.push(`git status says:\n${status}\n${git("diff").slice(0, 2000)}`);
  if (git("log", "--format=%s").trim() !== "The shop") wrong.push("the commit is not there");
  if ((lstatSync(join(dir, "build.sh")).mode & 0o111) === 0) wrong.push("build.sh does not run");
  const link = join(dir, "docs", "current");
  if (!lstatSync(link).isSymbolicLink() || readlinkSync(link) !== "../README.md") wrong.push("docs/current is no link to ../README.md");
  return wrong;
}

export function layOut(entries: Stored[], dir: string): void {
  mkdirSync(dir, { recursive: true });
  for (const e of entries) {
    const at = join(dir, e.path);
    mkdirSync(dirname(at), { recursive: true });
    if (e.target !== undefined) symlinkSync(e.target, at);
    else {
      writeFileSync(at, Buffer.from(e.base64 ?? "", "base64"));
      chmodSync(at, e.exec ? 0o755 : 0o644);
    }
  }
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const dir = mkdtempSync(join(tmpdir(), "hub-copy-"));
  try {
    layOut(JSON.parse(readFileSync(process.argv[2]!, "utf8")) as Stored[], dir);
    const wrong = looksWrong(dir);
    console.log(wrong.length === 0 ? "clean, with its executable bit and its link" : wrong.join("\n"));
    process.exitCode = wrong.length === 0 ? 0 : 1;
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}
