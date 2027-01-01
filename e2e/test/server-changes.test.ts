// What a command on a server changed in many files reaches the other machines only after the person's yes (contracts/state.md §9), and the
// person hears of it on a computer: at the end of the command, in `lunafold status` and in `lunafold machines` (files-api.md §12). The
// real daemon, hub and runner. Each way out is typed as the lines say it.
import { mkdirSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { harnessEnv } from "../src/paths.ts";
import { step } from "../src/scenario.ts";
import { serverHolds } from "../src/server-holds.ts";
import { MACHINE_NAME, startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const SYNC_MS = 90_000;
const FILES = Array.from({ length: 80 }, (_, i) => `f${String(i).padStart(2, "0")}.txt`);
const HELD = new RegExp(`${MACHINE_NAME} changed 60 files at once\\. Your hub holds that until your yes: "lunafold sync confirm (cnf_\\w+)"\\. Keep the older text: "lunafold sync reject \\1"`);

if (gate.binaries === null) {
  it.skip(`many changes of a server wait for: ${gate.missing.join("; ")}`, () => {});
}

describe.skipIf(gate.binaries === null)("many changes of a server", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, idleExitS: 3600 }));

  it("wait for the person, who drops them once and takes them once", async () => {
    const s = stack();
    const { laptop, runner, provider } = s;
    if (laptop === null || runner === null || provider === null) throw new Error("the stack has no laptop or no runner");
    // As in the server's image, where the program is on the PATH of a command and its folder is /data.
    writeFileSync(join(laptop.o.stubs.binDir, "lunafold"), `#!/bin/sh\nLUNAFOLD_DATA='${runner.data}' exec '${laptop.o.binaries.lunafold}' "$@"\n`, { mode: 0o755 });
    const here = join(laptop.spacePath, "shop");
    const there = join(runner.spaceRoot(s.space.davName), "shop");
    mkdirSync(here, { recursive: true });
    for (const f of FILES) writeFileSync(join(here, f), `old ${f}\n`);
    await laptop.cliOk("sync", "flush");
    await serverHolds(s, `shop/${FILES[79]}`);
    const count = (dir: string, word: string): number => readdirSync(dir).filter((f) => f.startsWith("f") && readFileSync(join(dir, f), "utf8").startsWith(word)).length;
    const onServer = (command: string) => laptop.cliIn(here, "run", MACHINE_NAME, "--", ...command.split(" "));
    const rewrites = async (word: string): Promise<string> => {
      writeFileSync(join(here, `${word}.sh`), `for i in $(seq -w 0 59); do echo "${word} f$i" > f$i.txt; done\n`);
      const { code, stdout, stderr } = await onServer(`sh ${word}.sh`);
      expect(code, stderr).toBe(0);
      return stdout;
    };
    const named = (): Promise<string> =>
      waitFor("the computer names what waits", async (seen) => HELD.exec((seen.value = await laptop.cliOk("status")) as string)?.[1], { timeoutMs: SYNC_MS });

    await step("the first 60 changes wait, and the person drops them", "state.md §9; files-api.md §12", async () => {
      const end = await rewrites("first");
      const id = await named();
      expect(end, "the end of the command").toMatch(HELD);
      expect(await laptop.cliOk("machines")).toMatch(HELD);
      await waitFor("the first line says that this is not all", async (seen) => ((seen.value = await laptop.cliOk("status")) as string).startsWith("Connected. Everything else in ") || undefined, { timeoutMs: SYNC_MS });
      expect(count(here, "old")).toBe(80);
      expect(count(there, "first")).toBe(60);
      // The server writes how its files are every runnerHealthIntervalMs.
      const said60 = "60 changed files wait for a yes on one of your computers.";
      await waitFor("the server says it too", async (seen) => ((seen.value = (await onServer("lunafold status")).stdout) as string).includes(said60) || undefined, { timeoutMs: SYNC_MS });

      const said = await laptop.cliOk("sync", "reject", id);
      expect(said).toContain(`Nothing was changed on your other machines, and ${MACHINE_NAME} gets the older text again.`);
      await waitFor("the server has the older text", () => (count(there, "old") === 80 ? true : undefined), { timeoutMs: SYNC_MS });
      expect(count(here, "old")).toBe(80);
      // Its own text is kept, and a command there says where.
      const status = await waitFor("the server says where its text is", async (seen) => {
        const { stdout } = await onServer("lunafold status");
        return /60 files here have newer versions now\. The older ones stay in .+ for 30 days\./.test((seen.value = stdout) as string) ? stdout : undefined;
      }, { timeoutMs: SYNC_MS });
      expect(status).not.toContain("wait for a yes");
      expect(await laptop.cliOk("status")).not.toMatch(HELD);
    });

    await step("the next 60 wait too, a shell without a person cannot take them, and the person can", "trust.md §5.1", async () => {
      await rewrites("second");
      const id = await named();
      const agent = await laptop.cli("sync", "confirm", id);
      expect(agent.code).not.toBe(0);
      expect(agent.stderr).toContain(`this needs your yes. Run it in a terminal of your own: lunafold sync confirm ${id}`);
      expect(count(here, "old")).toBe(80);
      const screen = await laptop.yesTo(new RegExp(`Take the changes of 60 files from ${MACHINE_NAME}\\?`), "sync", "confirm", id);
      expect(screen).toContain("The older text stays as a version for 30 days.");
      await waitFor("the 60 files are here", () => (count(here, "second") === 60 ? true : undefined), { timeoutMs: SYNC_MS });
      expect(count(here, "old")).toBe(20);
      expect(count(there, "second")).toBe(60);
      expect(await laptop.cliOk("status")).not.toMatch(HELD);
    });
  });
});
