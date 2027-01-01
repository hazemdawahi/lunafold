// "Nothing is skipped in silence", with two computers and the real hub (contracts/config.md §3, state.md §18.7): what a computer cannot
// take or will not send has its name, the reason and a way out in `lunafold status` on that computer, and is not named any more
// once the person did what it says. The reasons for which one computer is enough are in app/internal/runtime/cli/status_reasons_test.go.
//
// What is played: the two computers are two folders of this one, each with a home and a program of its own, and the hub is the real
// Worker under wrangler dev. The full disk is a real disk of 60 MB: an image on a Mac, memory on Linux. Windows is not here.
import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { beforeAll, describe, expect, it } from "vitest";
import { onSmallDisk, smallDisk } from "../lanes/lib/small-disk.ts";
import { DISK_IMAGES } from "../src/disk-image.ts";
import type { Laptop } from "../src/instances.ts";
import { harnessEnv } from "../src/paths.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const MB = 1_000_000;
const WAIT = { timeoutMs: 120_000, intervalMs: 500 };
/** massDeleteMinFiles is 50: one more has to wait for the person. */
const PICTURES = Array.from({ length: 51 }, (_, i) => `pictures/${i}.txt`);

if (gate.binaries === null) it.skip(`the reasons wait for: ${gate.missing.join("; ")}`, () => {});

/** A Linux computer mounts the small disk with `sudo`, as GitHub's machines let it. One that asks for a password leaves that test out, by name. */
const SMALL_DISK = DISK_IMAGES || ((): boolean => {
  try {
    execFileSync("sudo", ["-n", "true"], { stdio: "ignore" });
    return true;
  } catch {
    return false;
  }
})();

const write = (on: Laptop, path: string, data: string | Buffer): void => {
  mkdirSync(dirname(join(on.spacePath, path)), { recursive: true });
  writeFileSync(join(on.spacePath, path), data);
};
const has = (on: Laptop, path: string): boolean => existsSync(join(on.spacePath, path));

/** Waits until the status of a computer says all of it, and gives the whole text. */
const says = (on: Laptop, what: string, ...all: RegExp[]): Promise<string> =>
  waitFor(what, async (seen) => {
    const text = await on.cliOk("status");
    seen.value = text;
    return all.every((r) => r.test(text)) ? text : undefined;
  }, WAIT);
/** The folder is in sync, and nothing of it is said any more. */
const quiet = (on: Laptop, about: RegExp): Promise<string> =>
  waitFor(`${on.o.deviceName} is in sync and says nothing of it`, async (seen) => {
    const text = await on.cliOk("status");
    seen.value = text;
    return /^Connected\. .* is in sync\.$/m.test(text) && !about.test(text) ? text : undefined;
  }, WAIT);

describe.skipIf(gate.binaries === null)("why a file is not on every computer", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));
  let mac: Laptop;
  let pc: Laptop;

  beforeAll(async () => {
    const s = stack();
    mac = s.laptop!;
    pc = await s.addLaptop("My-PC");
    if (!SMALL_DISK) return;
    await pc.stop();
    s.disks.push(smallDisk(pc.spacePath, 60));
    onSmallDisk(pc.spacePath);
    await pc.start();
  }, 300_000);

  it.skipIf(!SMALL_DISK)("no room on the disk of the other computer: that one names the file, and what comes is whole", async () => {
    write(mac, ".gitignore", "build/\n");
    await waitFor("the rule is on the other computer", () => (has(pc, ".gitignore") ? true : undefined), WAIT);
    write(pc, "build/old.bin", Buffer.alloc(35 * MB, 1));
    const film = Buffer.alloc(40 * MB, 2);
    write(mac, "film/raw.bin", film);
    await says(pc, "the file has its name, the reason and the way out", /disk is full/i, /film\/raw\.bin/, /make room/i);
    write(mac, "film/notes.md", "a small one\n");
    await waitFor("a file that fits still comes", () => (has(pc, "film/notes.md") ? true : undefined), WAIT);
    expect(has(pc, "film/raw.bin"), "no half file").toBe(false);

    rmSync(join(pc.spacePath, "build"), { recursive: true });
    await waitFor("the file comes by itself", () => (has(pc, "film/raw.bin") ? true : undefined), WAIT);
    expect(readFileSync(join(pc.spacePath, "film/raw.bin")).equals(film)).toBe(true);
    await quiet(pc, /full|raw\.bin/);
  }, 600_000);

  it("many deleted files: they wait on the computer that deleted them, the other one keeps them, and a no brings them back", async () => {
    for (const p of PICTURES) write(mac, p, `${p}\n`);
    await waitFor("all are on the other computer", () => (PICTURES.every((p) => has(pc, p)) ? true : undefined), WAIT);
    await quiet(mac, /pictures/);
    rmSync(join(mac.spacePath, "pictures"), { recursive: true });
    await says(mac, "the deletes have the folder, the reason and the way out", /pictures/, /\bdelet/i, /lunafold (?:yes|sync)/);
    expect(readdirSync(join(pc.spacePath, "pictures"))).toHaveLength(PICTURES.length);

    await mac.cliOk("sync", "reject");
    await waitFor("all are back", () => (PICTURES.every((p) => has(mac, p)) ? true : undefined), WAIT);
    await quiet(mac, /pictures/);
    expect(PICTURES.filter((p) => readFileSync(join(mac.spacePath, p), "utf8") !== `${p}\n`)).toEqual([]);
  }, 600_000);
});
