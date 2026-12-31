// Ctrl-C while the program asks for the yes: it is the program's own, which takes its request back, and setup waits for that.
import { spawn } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { afterEach, expect, it } from "vitest";

const here = dirname(fileURLToPath(import.meta.url));
const ends: (() => void)[] = [];
afterEach(() => {
  for (const end of ends.splice(0)) end();
});

it("Ctrl-C while the yes is asked for ends the program first, which takes its request back, and setup says the way on", async () => {
  const dir = mkdtempSync(join(tmpdir(), "lunafold-join-stop-"));
  ends.push(() => rmSync(dir, { recursive: true, force: true }));
  writeFileSync(join(dir, "package.json"), JSON.stringify({ version: "1.2.3" }));
  const [program, withdrawn, args] = ["lunafold", "withdrawn", "args"].map((name) => join(dir, name)) as [string, string, string];
  // It needs a moment for its last word to the hub.
  writeFileSync(program, `#!/bin/sh\nprintf '%s ' "$@" > "${args}"\ncat > /dev/null\ntrap 'sleep 0.3; echo yes > "${withdrawn}"; exit 130' INT\necho 'Waiting for your yes' >&2\nwhile :; do sleep 0.05; done\n`, { mode: 0o755 });
  const home = join(dir, "home");
  const proof = "lfj_1700000000000_a-proof-that-nobody-sees";
  const child = spawn(process.execPath, ["--experimental-transform-types", "--disable-warning=ExperimentalWarning", join(here, "program.ts")], {
    env: { PATH: "/usr/bin:/bin", HOME: home, ROOT: dir, PROGRAM: program, PROOF: proof, TMPDIR: dir },
    stdio: ["ignore", "pipe", "pipe"],
    // A group of its own, which a terminal gives Ctrl-C to.
    detached: true,
  });
  const signal = (name: NodeJS.Signals) => process.kill(-(child.pid ?? 0), name);
  ends.push(() => {
    try {
      signal("SIGKILL");
    } catch {
      // it is gone
    }
  });
  let text = "";
  let asked = false;
  const end = new Promise<number | null>((resolve) => child.on("close", resolve));
  for (const out of [child.stdout, child.stderr]) {
    out.setEncoding("utf8").on("data", (d: string) => {
      text += d;
      if (asked || !text.includes("Waiting for your yes")) return;
      asked = true;
      signal("SIGINT");
    });
  }
  expect(await end, text).toBe(1);
  expect(existsSync(withdrawn), text).toBe(true);
  expect(text.replace(/\s+/g, " ")).toContain("You stopped it. Fix: run the same command again.");
  expect(readFileSync(args, "utf8")).toBe("trust join ");
  expect(text).not.toContain(proof);
});
