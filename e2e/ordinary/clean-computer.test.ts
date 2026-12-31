// A computer without Git and without any agent, from its first command to its first Excel file: `npx lunafold join` as people
// type it, with the program that setup installs, and the real hub. Nothing on it is a project.
import { existsSync, rmSync } from "node:fs";
import { delimiter, join } from "node:path";
import { describe, expect, it } from "vitest";
import type { NewComputer } from "../src/new-computer.ts";
import { startStack } from "../src/stack.ts";
import { useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";
import { holds } from "./red.ts";
import { bareSystem, env, gate, makeFile, makeFolder, same, SYNC_MS, tree, whole } from "./world.ts";

describe.skipIf(gate.binaries === null)("a computer without Git and without an agent", () => {
  // As at Cloudflare, the hub's address has no port.
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, laptopFolder: "Documents", routerVars: { LUNAFOLD_ORIGIN: "https://localhost" } }));
  let pc: NewComputer;
  /** All that setup said there. */
  let screen = "";

  const first = () => {
    const { laptop } = stack();
    if (laptop === null) throw new Error("the stack has no computer");
    return laptop;
  };

  it("joins, gets every ordinary file, and its first Excel file is on the other computer", async () => {
    const s = stack();
    makeFolder(first().spacePath);
    const system = bareSystem(join(s.runDir, "system"));
    pc = s.newComputer("Office.local", { env: { PATH: system } });
    rmSync(pc.claudeConfigDir, { recursive: true }); // the harness signs a stand-in in there
    for (const name of ["git", "claude", "codex", "opencode"]) {
      expect(pc.env().PATH!.split(delimiter).filter((dir) => existsSync(join(dir, name))), `no ${name} on its PATH`).toEqual([]);
    }

    const { code } = await s.phone.addComputer();
    const run = pc.join(`localhost/${code}`);
    const number = await run.number();
    const asks = await waitFor("the card of the computer that asks", async () => (await s.phone.joins()).find((j) => j.state === "asks"), { timeoutMs: 30_000 });
    await s.phone.letIn(asks.requestId, number);
    screen = await run.ok();
    await pc.waitConnected();
    await same("the new computer has all that the first one has", first().spacePath, pc.spacePath);
    expect(tree(pc.spacePath).size).toBeGreaterThan(44);

    const sheet = "Office/Mein erstes Budget.xlsx";
    makeFile(join(pc.spacePath, sheet), 42, 12_000);
    await waitFor("the first Excel file is on the first computer", () => (existsSync(join(first().spacePath, sheet)) ? true : undefined), { timeoutMs: SYNC_MS });
    await same("and both are the same", pc.spacePath, first().spacePath);
    whole(join(first().spacePath, sheet));
  }, 420_000);

  it("setup without an agent and without Git calls itself complete", () => {
    expect(screen).toMatch(/Full moon: /);
    expect(screen, "it asks for nothing that this computer does not need").not.toMatch(/almost full|\bmissing\b|install (Claude|Git)|\bGit\b/i);
  });

  it("the status there names neither of them", async () => {
    expect(await pc.cliOk("status")).not.toMatch(/\bgit\b|claude|codex|agent/i);
  });

  holds("the doctor there does not call a missing agent an error", async () => {
    const { stdout, stderr } = await pc.cli("doctor");
    const faults = `${stdout}${stderr}`.split("\n").filter((line) => /^(ERROR|warn)/i.test(line) && /\bgit\b|claude|codex|agent/i.test(line));
    if (faults.length > 0) throw new Error(`lunafold doctor says: ${faults.join("; ")}`);
  });
});
