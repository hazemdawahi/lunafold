// A command on a server writes a file for which the hub has no room (contracts/jobs.md §13.9, §14.3, §14.5). What the computer is told
// is held against its own disk: that the results are here is said only once they are. And a start that such a file stops says why.
import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync, readFileSync, statSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { ended, run, runs, starts, takesJobs } from "../src/job.ts";
import { harnessEnv } from "../src/paths.ts";
import { MACHINE_NAME, startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const HERE = /in your folder/;
const SIZE = 120_000_000;

describe.skipIf(gate.binaries === null)("a result without room in the hub", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, laptopRoom: true, routerNumbers: { storageBudgetBytes: 100_000_000 } }));
  const project = () => join(stack().laptop!.spacePath, "train");

  it("is said to wait, by its name, and never to be here; it comes when there is room", async () => {
    const s = stack();
    const laptop = s.laptop!;
    mkdirSync(project(), { recursive: true });
    writeFileSync(join(project(), "train.py"), "print()\n");
    execFileSync("git", ["init", "-q"], { cwd: project() });
    await takesJobs(s, "train");
    const { id } = await starts(laptop, "train", `head -c ${SIZE} /dev/urandom > model.bin; echo small > note.txt`);
    const waits = `model.bin (114 MB) waits on ${MACHINE_NAME}: your hub has no room for it. It comes when there is room and ${MACHINE_NAME} is on.`;
    let said = await ended(laptop, id);
    expect(said, "the first answer").not.toMatch(HERE);
    await waitFor("the answer names what waits", async (seen) => ((seen.value = said = await laptop.cliOk("jobs", "read", id)) as string).includes(waits) || undefined, { timeoutMs: 180_000, intervalMs: 1000 });
    expect(said, "the command's own end").toMatch(/ended .*done/);
    // The proof is tried again after dataSettleMs: it is no proof then either.
    for (const until = Date.now() + DEFAULTS.dataSettleMs + 30_000; Date.now() < until; await sleep(5000)) {
      said = await laptop.cliOk("jobs", "read", id);
      expect(said).toContain(waits);
      expect(said).not.toMatch(HERE);
    }
    expect(existsSync(join(project(), "model.bin"))).toBe(false);
    expect(readFileSync(join(project(), "note.txt"), "utf8"), "the small one is here").toBe("small\n");

    await s.phone.stepUp();
    await s.phone.web("PATCH", "/v1/settings", { storageBudgetBytes: 1_000_000_000 });
    // A device asks for room again after uploadHoldRetryMs at the latest.
    await waitFor("the answer says that the results are here", async (seen) => {
      const text = await laptop.cliOk("jobs", "read", id);
      seen.value = text;
      if (!HERE.test(text)) return undefined;
      expect(statSync(join(project(), "model.bin"), { throwIfNoEntry: false })?.size, "and that is true").toBe(SIZE);
      return true;
    }, { timeoutMs: DEFAULTS.uploadHoldRetryMs + 300_000, intervalMs: 2000 });
    expect(await laptop.cliOk("jobs", "read", id)).not.toContain("waits on");
    const there = join(s.runner!.spaceRoot(s.space.davName), "train", "model.bin");
    expect(readFileSync(join(project(), "model.bin")).equals(readFileSync(there)), "it is the whole file").toBe(true);
  }, 1_800_000);

  it("a start that needs a file without room says why and what to do, and runs without it", async () => {
    const laptop = stack().laptop!;
    await stack().phone.stepUp();
    await stack().phone.web("PATCH", "/v1/settings", { storageBudgetBytes: 200_000_000 });
    writeFileSync(join(project(), "data.bin"), Buffer.alloc(110_000_000, "data that has no room 0123456789 "));
    await waitFor("the status names it", async (seen) => ((seen.value = await laptop.cliOk("status")) as string).includes("data.bin") || undefined, { timeoutMs: 120_000, intervalMs: 1000 });
    const got = await run(laptop, "train", "echo it ran");
    expect(got.code).not.toBe(0);
    expect(got.said).toContain("data.bin (105 MB) is only here: your hub has no room for it. Make room, or add a card at Cloudflare for more. To run without it, add a line to .lunafoldignore.");
    expect(got.said).not.toContain("it ran");
    writeFileSync(join(project(), ".lunafoldignore"), "data.bin\n");
    expect(await runs(laptop, "train", "ls data.bin 2>/dev/null; echo it ran")).toContain("it ran");
    expect(statSync(join(project(), "data.bin")).size, "it stays where it is").toBe(110_000_000);
  }, 900_000);
});
