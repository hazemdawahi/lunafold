// The owner's Stop, Pause and Remove, and the big files that only one machine has (power.md §11.3, data-moves.md §3.4, §7, §8,
// §10): a stop looks at once and brings the last checkpoint home first, or names it; a pause stops big files too; and what
// was only on a removed server keeps its name on the list. The server is the owner's own, a stand-in with its provider.
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import type { DataOnly, DataView } from "../../contracts/ts/src/data-moves.ts";
import { bigFiles, DataWay, GIB, lookNow, MIB, SaidDisk, waitForLine, writeBig, writeOld, wrongWith, type BigFile } from "../src/big-files.ts";
import { ownServer } from "../src/own-server.ts";
import { starts, takesJobs } from "../src/job.ts";
import { harnessEnv } from "../src/paths.ts";
import { step } from "../src/scenario.ts";
import { MACHINE_NAME, startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const on = gate.binaries !== null;
const MOVE_MS = 5 * 60_000;
const PROJECT = "train";

if (!on) it.skip(`stop, pause and remove with big files wait for: ${gate.missing.join("; ")}`, () => {});

describe.skipIf(!on)("stop, pause and remove with big files", () => {
  const disk = new SaidDisk(join(env.stateDir, `disk-s-${process.pid}`));
  // Only the computer looks soon after a change. The server waits as long as it does for its owner, so what it finds at a stop
  // it finds because it looked at once.
  const stack = useStack(() => {
    disk.has(2_000 * GIB);
    return startStack({ env, binaries: gate.binaries, ownServer: { provider: "aws" }, laptopEnv: { LUNAFOLD_TEST_DATA_QUIET_MS: "3000", ...disk.env }, runnerEnv: disk.env });
  });
  const t = ownServer(stack);
  const checkpoint = (n: number): BigFile => ({ size: 100 * MIB, seed: `checkpoint-${n}` });
  const file = (n: number) => `${PROJECT}/checkpoints/final-${n}.pt`;
  const there = (path: string) => join(t.parts().root, path);
  const here = (path: string) => join(t.parts().laptop.spacePath, path);
  const spaceId = () => stack().space.spaceId;
  let way: DataWay;

  /** A command there writes checkpoint n in one step, right before it ends. `meanwhile` runs once it began and before it writes. */
  async function trains(n: number, meanwhile?: () => Promise<unknown>): Promise<void> {
    const { s, laptop } = t.parts();
    const [made, go] = [join(s.runDir, `checkpoint-${n}`), join(s.runDir, `go-${n}`)];
    writeBig(made, checkpoint(n));
    await starts(laptop, PROJECT, `while [ ! -e '${go}' ]; do sleep 0.2; done; mkdir -p checkpoints && touch '${made}' && mv '${made}' checkpoints/final-${n}.pt`);
    await meanwhile?.();
    writeFileSync(go, "");
    await waitFor(`checkpoint ${n} is written`, () => (wrongWith(there(file(n)), checkpoint(n)) === null ? true : undefined), { timeoutMs: 60_000, intervalMs: 50 });
  }
  const only = async (): Promise<string[]> =>
    (await t.parts().phone.web<DataOnly>("GET", `/v1/data/only?deviceId=${t.parts().machineId}`)).body.files.map((f) => f.path);

  it("a stop right after the last checkpoint brings it home first, and then the server goes off", async () => {
    const { s, phone, laptop, machineId } = t.parts();
    await t.ready();
    way = new DataWay(laptop, machineId, s.runner!);
    writeOld(here(`${PROJECT}/.gitignore`), "checkpoints/\n");
    writeOld(here(`${PROJECT}/train.py`), "print('training')\n");
    await takesJobs(s, PROJECT); // the first command brings the project
    await phone.offerKey(machineId);
    await t.power("the key works", (x) => x.key === "ready");
    await waitFor("the hub knows the way to the server", async (seen) => {
      const { ways } = (await phone.web<DataView>("GET", `/v1/data?spaceId=${spaceId()}`)).body;
      seen.value = ways;
      return ways?.includes(machineId) ? true : undefined;
    }, { timeoutMs: MOVE_MS });
    await trains(1);
    await phone.stopServer(machineId, { endPrograms: true }); // the command has a moment to go
    const off = await t.power("the server is off", (p) => p.state === "off", MOVE_MS);
    expect(off.left, "nothing is left on it").toBeUndefined();
    expect(wrongWith(here(file(1)), checkpoint(1)), "the checkpoint came home before that").toBeNull();
    expect(readFileSync(join(s.logsDir, "runner.log"), "utf8"), "and its end waits for no big file").not.toContain("ignored SIGTERM");
  }, 4 * MOVE_MS);

  it("with every computer off it goes off too, names the file, and the file comes when it is on again", async () => {
    const { phone, laptop, machineId } = t.parts();
    await phone.stepUp();
    await phone.startServer(machineId);
    await t.ready();
    await takesJobs(t.parts().s, PROJECT);
    await trains(2, () => laptop.stop());
    await phone.stopServer(machineId, { endPrograms: true });
    const off = await t.power("the server is off", (p) => p.state === "off", MOVE_MS);
    expect(off.left?.names, "the card names it").toEqual([expect.stringContaining("checkpoints/final-2.pt")]);
    await waitForLine(phone, spaceId(), file(2), "the page says where it is", (l) => l?.on.join() === machineId, MOVE_MS);
    await laptop.start();
    await sleep(3_000);
    expect(existsSync(here(file(2)))).toBe(false);
    await phone.stepUp();
    await phone.startServer(machineId);
    await waitFor("the checkpoint is at home", () => (wrongWith(here(file(2)), checkpoint(2)) === null ? true : undefined), { timeoutMs: MOVE_MS, intervalMs: 500 });
  }, 4 * MOVE_MS);

  it("a pause on the computer stops big files too, and says so; resume brings them", async () => {
    const { phone, laptop } = t.parts();
    await t.ready();
    await takesJobs(t.parts().s, PROJECT);
    await trains(3, async () => expect(await laptop.cliOk("sync", "pause")).toContain("Sync is paused until"));
    await step("nothing comes, and everybody says why", "data-moves.md §5.4", async () => {
      await waitForLine(phone, spaceId(), file(3), "it waits for the owner", (l) => l?.coming.some((c) => c.state === "waits" && c.why === "paused") === true, MOVE_MS);
      expect(await laptop.cliOk("status")).toContain("paused");
      expect(existsSync(here(file(3)))).toBe(false);
    });
    await laptop.cliOk("sync", "resume");
    await waitFor("the checkpoint is at home", () => (wrongWith(here(file(3)), checkpoint(3)) === null ? true : undefined), { timeoutMs: MOVE_MS, intervalMs: 500 });
  }, 4 * MOVE_MS);

  it("a removed server: the question names what only it has, the list keeps the name, and the computer's key for it goes", async () => {
    const { phone, laptop, machineId } = t.parts();
    way.cut(); // it cannot come home any more
    await trains(4);
    await waitFor("the hub knows that only the server has it", async (seen) => {
      const files = await only();
      seen.value = files;
      return files.includes(file(4)) ? true : undefined;
    }, { timeoutMs: MOVE_MS });
    expect(await only(), "and names nothing that the computer has too").toEqual([file(4)]);
    const key = join(laptop.home, ".lunafold", "secrets", "data", machineId);
    expect(existsSync(key)).toBe(true);
    await laptop.yesTo(/It gets nothing new, and nothing that it sends counts any more\./, "remove", MACHINE_NAME);
    await phone.stepUp();
    await waitForLine(phone, spaceId(), file(4), "the list says where it was", (l) => l?.wasOn === MACHINE_NAME && l.on.length === 0, MOVE_MS);
    await waitFor("the computer's half of the key is gone", () => (existsSync(key) ? undefined : true), { timeoutMs: MOVE_MS });
    expect((await phone.web("POST", "/v1/data/forget", { spaceId: spaceId(), path: file(1) }, [409])).status, "a file that is there stays on the list").toBe(409);
    await phone.web("POST", "/v1/data/forget", { spaceId: spaceId(), path: file(4) });
    expect((await bigFiles(phone, spaceId())).map((l) => l.path).filter((p) => p === file(4))).toEqual([]);
    await lookNow(laptop);
    for (const n of [1, 2, 3]) expect(wrongWith(here(file(n)), checkpoint(n)), "what came home stays").toBeNull();
  }, 4 * MOVE_MS);
});
