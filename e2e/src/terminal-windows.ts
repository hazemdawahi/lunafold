// terminal.py for Windows: runs a program in a console of its own (lf-unix-proxy), as one that a person sits at:
// terminal-windows.ts <base> <lf-unix-proxy> <program> <args...>. The console has everything that the program says, also what
// it writes to stdout, so all of it comes into <base>.screen and to this program's stdout. No handle goes into a console, and
// so node's channel does not: what the program asks the test (proc.ts) comes over a line on this machine.
import { spawn } from "node:child_process";
import { appendFileSync, openSync, readSync } from "node:fs";
import { type AddressInfo, createServer } from "node:net";
import { createInterface } from "node:readline";

const [base, proxy, ...argv] = process.argv.slice(2) as [string, string, ...string[]];
const line = createServer((asks) => {
  asks.on("error", () => {}); // the program has ended, and readline says it once more
  createInterface({ input: asks }).on("line", (m) => process.send?.(JSON.parse(m))).on("error", () => {});
  process.on("message", (m) => asks.write(`${JSON.stringify(m)}\n`));
});
line.listen(0, "127.0.0.1", () => {
  const env = { ...process.env, LUNAFOLD_E2E_LINE: String((line.address() as AddressInfo).port) };
  const child = spawn(proxy, ["terminal", ...argv], { env, stdio: ["pipe", "pipe", "inherit"], windowsHide: true });
  child.stdout.on("data", (said: Buffer) => {
    appendFileSync(`${base}.screen`, said);
    process.stdout.write(said);
  });
  const typed = openSync(`${base}.typed`, "r");
  const keys = Buffer.alloc(4096);
  setInterval(() => {
    const n = readSync(typed, keys);
    if (n > 0) child.stdin.write(keys.toString("utf8", 0, n).replaceAll("\n", "\r")); // the key Enter
  }, 30);
  child.on("error", (err) => {
    process.stderr.write(`${String(err)}\n`);
    process.exit(1);
  });
  child.on("close", (code) => process.stdout.write("", () => process.exit(code ?? 1)));
});
