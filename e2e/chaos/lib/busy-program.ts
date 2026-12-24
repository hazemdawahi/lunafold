// A program of the owner that rewrites a few files all the time, as a database or a dev server's cache does. It runs in a
// process of its own, so a test can freeze it with the laptop it stands for.
import { spawn, type ChildProcess } from "node:child_process";
import { mkdirSync } from "node:fs";

const PROGRAM = `
const { writeFileSync } = require("node:fs");
let n = 0;
process.stdin.on("end", () => process.exit()).resume();
setInterval(() => { for (let i = 0; i < 4; i++) writeFileSync(process.argv[1] + "/f" + i + ".db", String(n++).padEnd(4096, "x")); }, 20);`;

/** Four files of 4 KB in `dir`, each rewritten every 20 ms until the process is killed. */
export function busyProgram(dir: string): ChildProcess {
  mkdirSync(dir, { recursive: true });
  return spawn(process.execPath, ["-e", PROGRAM, dir], { stdio: ["pipe", "ignore", "inherit"], env: {} });
}
