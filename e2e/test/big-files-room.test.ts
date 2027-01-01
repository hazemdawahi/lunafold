// Big files that the hub has room for go through it to every machine, as any other file does; only what it cannot carry goes
// straight from a computer to a server (contracts/data-moves.md §4.4, §5.2, files-api.md §5). With the real hub, daemons and
// a runner: two computers without a server, a computer that joins while the first one is off, a server, a hub that is full
// and gets room again, and one file that changed on two computers that were both offline. With the separate way asleep, as
// people get it, nothing goes straight: the cases of a full hub are about that way, and run only while it is awake.
import { existsSync, mkdirSync, readdirSync, readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { bigFiles, DataWay, lookNow, MIB, noise, waitForLine, writeOld } from "../src/big-files.ts";
import type { Laptop } from "../src/instances.ts";
import { runs, takesJobs } from "../src/job.ts";
import { harnessEnv } from "../src/paths.ts";
import type { Phone } from "../src/phone.ts";
import { bigFilesOn } from "../src/position.ts";
import { CONFLICT_COPY, sha256, step } from "../src/scenario.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const on = gate.binaries !== null;
const MOVE_MS = 5 * 60_000;
const PROJECT = "train";
/** Half of it is for big files (bigFilesPercent): the clip and the weights fit, and the next ones do not. */
const BUDGET = 200_000_000;

if (!on) it.skip(`big files and the hub's room wait for: ${gate.missing.join("; ")}`, () => {});

describe.skipIf(!on)("big files and the hub's room", () => {
  const quick = { LUNAFOLD_TEST_DATA_QUIET_MS: "3000" };
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, laptopEnv: quick, runnerEnv: quick, routerNumbers: { storageBudgetBytes: BUDGET } }));
  const clip = noise("clip", 70 * MIB);
  const weights = noise("weights", 2 * MIB);
  const next = noise("next", 40 * MIB);
  let second: Laptop;
  let third: Laptop;

  function parts() {
    const s = stack();
    if (s.laptop === null || s.runner === null) throw new Error("the stack has no devices");
    return { s, first: s.laptop, runner: s.runner, phone: s.phone, spaceId: s.space.spaceId, machineId: s.machine.device.deviceId, server: s.runner.spaceRoot(s.space.davName) };
  }
  const path = (name: string) => `${PROJECT}/${name}`;
  const put = (l: Laptop, name: string, bytes: string | Buffer) => {
    mkdirSync(dirname(join(l.spacePath, path(name))), { recursive: true });
    writeOld(join(l.spacePath, path(name)), bytes);
  };
  const arrives = (what: string, root: string, name: string, bytes: Buffer, timeoutMs = MOVE_MS) =>
    waitFor(`${name} is on ${what}`, () => {
      const p = join(root, path(name));
      return existsSync(p) && sha256(readFileSync(p)) === sha256(bytes) ? true : undefined;
    }, { timeoutMs, intervalMs: 500 });
  /** The hub was told of no big file, and with the way asleep it says so to the page. */
  const noBigFile = async (phone: Phone, spaceId: string) => {
    if (bigFilesOn) expect(await bigFiles(phone, spaceId), "the hub was told of no big file").toEqual([]);
    else await expect(bigFiles(phone, spaceId)).rejects.toThrow("not_supported");
  };
  /** The hub hears of no big file, and no line of ssh carries one. */
  const nothingStraight = async () => {
    const { s, phone, spaceId } = parts();
    await noBigFile(phone, spaceId);
    expect(s.stubs!.calls().filter((c) => c.tool === "ssh"), "nothing went straight").toEqual([]);
  };

  it("two computers and no server: a large video and a small model arrive byte for byte", async () => {
    const { s, first } = parts();
    second = await s.addLaptop("e2e-second", { env: quick });
    put(first, "clip.mov", clip);
    put(first, "model.safetensors", weights);
    await arrives("the second computer", second.spacePath, "clip.mov", clip);
    await arrives("the second computer", second.spacePath, "model.safetensors", weights);
    await nothingStraight();
  }, 3 * MOVE_MS);

  it("a computer that joins while the first one is off gets both", async () => {
    const { s, first } = parts();
    await first.stop();
    await second.stop();
    third = await s.addLaptop("e2e-third", { env: quick });
    await arrives("the third computer", third.spacePath, "clip.mov", clip);
    await arrives("the third computer", third.spacePath, "model.safetensors", weights);
    await first.start();
    await second.start();
    await nothingStraight();
  }, 3 * MOVE_MS);

  it("changed on two computers that are both offline: both versions stay, on both", async () => {
    const { first } = parts();
    const mine = noise("weights of the first", 2 * MIB);
    const yours = noise("weights of the second", 2 * MIB);
    await first.stop();
    await second.stop();
    put(first, "model.safetensors", mine);
    put(second, "model.safetensors", yours);
    await first.start();
    await arrives("the third computer", third.spacePath, "model.safetensors", mine);
    await second.start();
    for (const [name, l] of [["first", first], ["second", second], ["third", third]] as const) {
      await waitFor(`the ${name} computer has both versions`, (seen) => {
        const dir = join(l.spacePath, PROJECT);
        const names = readdirSync(dir).filter((n) => n.startsWith("model"));
        seen.value = names;
        const copy = names.find((n) => CONFLICT_COPY.test(n));
        if (names.length !== 2 || copy === undefined) return undefined;
        const got = [join(dir, "model.safetensors"), join(dir, copy)].map((p) => sha256(readFileSync(p))).sort();
        return JSON.stringify(got) === JSON.stringify([sha256(mine), sha256(yours)].sort()) ? true : undefined;
      }, { timeoutMs: MOVE_MS });
    }
    await nothingStraight();
  }, 3 * MOVE_MS);

  it("with a server beside them each file comes once, through the hub", async () => {
    const { s, first, runner, phone, spaceId, machineId, server } = parts();
    new DataWay(first, machineId, runner); // there is a straight way, and nothing needs it
    await takesJobs(s, PROJECT);
    await runs(first, PROJECT, "echo ready"); // the owner picks the server for this project (data-moves.md §3.2)
    await arrives("the server", server, "clip.mov", clip);
    const more = noise("more", 3 * MIB);
    put(first, "more.safetensors", more);
    await arrives("the server", server, "more.safetensors", more);
    await arrives("the second computer", second.spacePath, "more.safetensors", more);
    await noBigFile(phone, spaceId);
    expect(s.stubs!.calls().filter((c) => c.tool === "ssh" && c.args.endsWith("/config data")), "and not a second time straight").toEqual([]);
  }, 3 * MOVE_MS);

  it.runIf(bigFilesOn)("a hub without room: the code goes on, the server gets the file straight, and the page says where it is", async () => {
    const { first, phone, spaceId, machineId, server } = parts();
    const secondId = second.o.boot.laptop.device.deviceId;
    const firstId = first.o.boot.laptop.device.deviceId;
    put(first, "next.safetensors", next);
    put(first, "after.py", "print('after')\n");
    await arrives("the second computer", second.spacePath, "after.py", Buffer.from("print('after')\n"));
    await arrives("the server", server, "next.safetensors", next);
    await step("the page has one line for it", "data-moves.md §7", () =>
      waitForLine(phone, spaceId, path("next.safetensors"), "on two machines, and the second computer waits", (l) =>
        l !== undefined && [firstId, machineId].every((id) => l.on.includes(id)) && l.coming.some((c) => c.to === secondId && c.state === "waits" && c.why === "no_path"), MOVE_MS));
    expect(existsSync(join(second.spacePath, path("next.safetensors")))).toBe(false);
    expect((await phone.tree(spaceId)).has(path("next.safetensors")), "the hub has no byte of it").toBe(false);
  }, 3 * MOVE_MS);

  it.runIf(bigFilesOn)("and what the server makes while the hub is full comes home straight, too", async () => {
    const { first, phone, spaceId, server } = parts();
    const made = noise("made there", 40 * MIB);
    writeOld(join(server, path("made.safetensors")), made);
    await arrives("the first computer", first.spacePath, "made.safetensors", made);
    expect((await phone.tree(spaceId)).has(path("made.safetensors")), "the hub has no byte of it").toBe(false);
  }, 3 * MOVE_MS);

  it.runIf(bigFilesOn)("the hub gets room: the file reaches the other computers by itself", async () => {
    const { first, phone, spaceId, server } = parts();
    await phone.stepUp();
    await phone.web("PATCH", "/v1/settings", { storageBudgetBytes: 2 * 1024 * MIB });
    await lookNow(first);
    // A device asks for room again after uploadHoldRetryMs at the latest.
    const asks = DEFAULTS.uploadHoldRetryMs + MOVE_MS;
    await arrives("the second computer", second.spacePath, "next.safetensors", next, asks);
    await arrives("the third computer", third.spacePath, "next.safetensors", next);
    await waitForLine(phone, spaceId, path("next.safetensors"), "it is an ordinary file again", (l) => l === undefined, MOVE_MS);
    expect(sha256(readFileSync(join(server, path("next.safetensors"))))).toBe(sha256(next));
    expect(sha256(readFileSync(join(first.spacePath, path("next.safetensors"))))).toBe(sha256(next));
  }, DEFAULTS.uploadHoldRetryMs + 3 * MOVE_MS);
});
