// A computer whose key is gone, and one that is a copy of another (contracts/trust.md §1 and §10.1), with the real programs,
// setup's own join and a real hub. The token is deleted: the program signs for another one, asked by setup and by itself, and
// nobody is asked anything. Then a disk is copied, with the state, the keys and the folder: both start, the second one stops
// and says whose copy it is, comes in as a computer of its own, and everything written on either is on all of them, once: a
// file that was changed on the copy keeps both texts.
import { cpSync, existsSync, lstatSync, mkdirSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { describe, expect, it } from "vitest";
import type { Laptop } from "../src/instances.ts";
import type { NewComputer } from "../src/new-computer.ts";
import { git } from "../src/old-laptop.ts";
import { harnessEnv } from "../src/paths.ts";
import { CONFLICT_COPY } from "../src/scenario.ts";
import { startStack } from "../src/stack.ts";
import { joinsWithAYes } from "../src/trust.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
if (gate.binaries === null) it.skip(`the lost key waits for: ${gate.missing.join("; ")}`, () => {});

const [SECOND, COPY] = ["Desk", "New-Desk"];
const SYNC_MS = 120_000;
const CHANGED = "shop, changed on the copy\n";

const put = (root: string, path: string, text: string): void => {
  mkdirSync(dirname(join(root, path)), { recursive: true });
  writeFileSync(join(root, path), text);
};

/** Each file of the owner below `root` with its text, without git's own and what a daemon has not finished. */
function files(root: string): Record<string, string> {
  const out: Record<string, string> = {};
  const walk = (below: string): void => {
    for (const name of readdirSync(join(root, below)).sort()) {
      if (name === ".git" || name.startsWith(".lunafold-tmp-")) continue;
      const path = join(below, name);
      if (lstatSync(join(root, path)).isDirectory()) walk(path);
      else out[path] = readFileSync(join(root, path), "utf8");
    }
  };
  walk("");
  return out;
}

describe.skipIf(gate.binaries === null)("a lost key and a copied computer", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, sessions: "off", list: true, laptopFolder: "dev", laptopRoom: true }));
  let second: NewComputer;
  let copy: NewComputer;
  const first = (): Laptop => stack().laptop!;
  const tokenOf = (c: Laptop): string => join(c.secretsDir, "device-token");
  const wanted: Record<string, string> = {};
  const writes = (c: Laptop, path: string, text: string): void => {
    put(c.spacePath, path, text);
    wanted[path] = text;
  };
  /** Every one of these computers has all that was written, and nothing else. */
  const same = (...all: Laptop[]): Promise<true> =>
    waitFor("the same files on every computer", (seen) => {
      const here = all.map((c) => files(c.spacePath));
      seen.value = here.map((f) => Object.keys(f).filter((p) => f[p] !== wanted[p]).concat(Object.keys(wanted).filter((p) => !(p in f)).map((p) => `no ${p}`)));
      return here.every((f) => JSON.stringify(Object.entries(f).sort()) === JSON.stringify(Object.entries(wanted).sort())) ? true : undefined;
    }, { timeoutMs: SYNC_MS });
  const devices = async (): Promise<string[]> => (await stack().phone.devices()).filter((d) => d.kind === "laptop").map((d) => d.deviceId).sort();

  /** As a new Mac gets everything of the old one. A socket is no file, and each home of this run has a path of its own. */
  const copyOfSecond = (name: string): NewComputer => {
    const c = stack().newComputer(`${name}.local`, { env: { ...second.o.env, LUNAFOLD_TEST_BOOT_ID: `boot-of-${name}` } });
    for (const [from, to] of [[second.home, c.home], [second.secretsDir, c.secretsDir]] as const) {
      cpSync(from, to, { recursive: true, force: true, preserveTimestamps: true, verbatimSymlinks: true, filter: (p) => p !== dirname(second.socketPath) });
    }
    for (const file of ["config.json", "setup-state.json"].map((n) => join(c.home, ".lunafold", n))) {
      writeFileSync(file, readFileSync(file, "utf8").replaceAll(second.home, c.home), { mode: 0o600 });
    }
    return c;
  };
  const stops = (c: Laptop) =>
    waitFor("the copy stops", async (seen) => {
      const { router } = await c.control.status().catch(() => ({ router: null }));
      seen.value = router;
      return router?.lastError?.code === "duplicate_instance" ? true : undefined;
    }, { timeoutMs: SYNC_MS });

  it("a computer whose token is gone signs for another, asked by setup or by itself", async () => {
    writes(first(), "shop/README.md", "shop\n");
    writes(first(), "shop/.gitignore", ".env\n");
    writes(first(), "shop/.env", "TOKEN=of-the-owner\n");
    git(first().home, join(first().spacePath, "shop"), "init", "--quiet", "--template=");
    second = stack().newComputer(`${SECOND}.local`);
    await joinsWithAYes(second, first());
    await same(first(), second);
    const before = await devices();

    for (const c of [second, first()]) {
      await c.stop();
      const old = c.deviceToken();
      rmSync(tokenOf(c));
      const looked = await c.cli("first-look", "--hub");
      expect(looked.code, looked.stderr).toBe(0);
      expect(JSON.parse(looked.stdout)).toHaveProperty("spaces");
      expect(c.deviceToken() === old, "it has another token").toBe(false);
      expect(looked.stdout + looked.stderr, "a token stands on no screen").not.toContain(c.deviceToken());

      rmSync(tokenOf(c));
      writes(c, `shop/after-${c === second ? "second" : "first"}.md`, "written while nothing ran\n");
      c.launch();
      await c.waitConnected();
      expect(existsSync(tokenOf(c))).toBe(true);
    }
    await same(first(), second);
    expect(await devices(), "each is the machine that it was").toEqual(before);
  }, 600_000);

  it("another program of this computer signs for a token while the background program runs, and that one goes on", async () => {
    rmSync(tokenOf(second));
    const looked = await second.cli("first-look", "--hub");
    expect(looked.code, looked.stderr).toBe(0);
    writes(second, "shop/after-the-look.md", "written after the look\n");
    await same(first(), second);
    writes(first(), "shop/to-the-second.md", "and back\n");
    await same(first(), second);
  }, 600_000);

  it("a copy without the token signs for one, and the one that it was copied from goes on", async () => {
    await second.stop();
    const thief = copyOfSecond("Old-Desk");
    rmSync(tokenOf(thief));
    second.launch();
    await second.waitConnected();
    thief.launch();
    await stops(thief);
    writes(second, "shop/after-the-copy.md", "written on the old one\n");
    await same(first(), second);
    await thief.stop();
  }, 600_000);

  it("a copy of a computer stops, says whose it is, and the other one goes on", async () => {
    await second.stop();
    copy = copyOfSecond(COPY);
    second.launch();
    await second.waitConnected();
    copy.launch();
    await stops(copy);

    expect((await copy.cli("status")).stdout).toContain(`another one with its key was connected as ${SECOND}.`);
    expect((await copy.cli("doctor")).stdout).toContain(`another one with its key was connected as ${SECOND}.`);
    expect((await second.cli("status")).stdout).toContain("Another computer had the same key as this one, and it was stopped.");
    const looked = await copy.cli("first-look", "--hub");
    expect(looked.code, looked.stderr).toBe(5);
    expect(JSON.parse(looked.stdout)).toEqual({ copyOf: SECOND });
    expect((await second.control.status()).router.connected).toBe(true);
    writes(second, "shop/goes-on.md", "from the one that was copied\n");
    writes(copy, "shop/on-the-copy.md", "written on the copy while nothing synced\n");
    put(copy.spacePath, "shop/README.md", CHANGED);
  }, 600_000);

  it("it comes in again as a computer of its own, and all of them have every file once", async () => {
    const [was, before] = [second.deviceId, await devices()];
    await joinsWithAYes(copy, first(), second);
    await copy.waitConnected();
    expect(copy.asked).toContain(`Another computer with this one's key is on as ${SECOND}, and goes on as it is.`);
    expect(second.deviceId).toBe(was);
    expect(await devices(), "one more machine, and nobody lost his place").toEqual([...before, copy.deviceId!].sort());
    // On a new disk nobody knows which text is newer (state.md, "An older state of the same folder"): so both stay, on every computer.
    const beside = await waitFor("the text that was changed on the copy", () => Object.keys(files(first().spacePath)).find((p) => CONFLICT_COPY.test(p)), { timeoutMs: SYNC_MS });
    expect(beside).toMatch(/^shop\/README \(conflict from New-Desk /);
    wanted[beside] = CHANGED;
    await same(first(), second, copy);

    for (const [c, name] of [[first(), "first"], [second, "second"], [copy, "copy"]] as const) writes(c, `shop/at-last-${name}.md`, `${name}\n`);
    await same(first(), second, copy);
    expect(Object.keys(files(copy.spacePath)).filter((p) => CONFLICT_COPY.test(p)), "only the text that differed is there beside the other").toEqual([beside]);
    const said = (await first().cli("machines")).stdout;
    for (const name of [SECOND, COPY]) expect(said).toContain(name);
    expect((await second.control.status()).router.connected).toBe(true);
  }, 600_000);
});
