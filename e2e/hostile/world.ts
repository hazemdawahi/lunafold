// What the tests of the hostile hub share: two computers of the owner and, where a test needs one, a server, all of them
// behind a hub that can lie (src/hostile-hub.ts), and the three things that every attack is held against: it does not happen,
// every file is as it was, and `lunafold status` says so in one clear line.
import { lstatSync, mkdirSync, readdirSync, readFileSync, readlinkSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { afterEach, beforeAll, expect, it } from "vitest";
import type { HostileHub } from "../src/hostile-hub.ts";
import type { Laptop } from "../src/instances.ts";
import { harnessEnv } from "../src/paths.ts";
import { sha256 } from "../src/scenario.ts";
import { startStack, type Stack, type StackOptions } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const env = harnessEnv();
export const gate = await scenarioGate(env);
if (gate.binaries === null) it.skip(`the hostile hub waits for: ${gate.missing.join("; ")}`, () => {});

export const SECOND = "Desk";
export const SYNC_MS = 60_000;
/** How long a machine has to say in its status what it did not take. */
const SAYS_MS = 30_000;
/** How long nothing may happen after it said so. */
const STILL_MS = 3_000;

export interface World {
  s: Stack;
  hub: HostileHub;
  /** The first computer, which writes, and the second one, which is lied to. */
  one: Laptop;
  two: Laptop;
  oneId: string;
  twoId: string;
  ns: string;
}

const idOf = (l: Laptop): string => l.o.boot.laptop.device.deviceId;

export function hostileWorld(o: Partial<StackOptions> = {}): () => World {
  let w: World | null = null;
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, hostile: true, ...o }));
  beforeAll(async () => {
    const s = stack();
    const two = await s.addLaptop(SECOND);
    w = { s, hub: s.hostile!, one: s.laptop!, two, oneId: idOf(s.laptop!), twoId: idOf(two), ns: s.spaceNs };
  });
  afterEach(() => w?.hub.honest());
  return () => {
    if (w === null) throw new Error("the machines did not start");
    return w;
  };
}

export const put = (l: Laptop, path: string, text: string | Buffer, mode = 0o644): void => {
  mkdirSync(dirname(join(l.spacePath, path)), { recursive: true });
  writeFileSync(join(l.spacePath, path), text, { mode });
};

/** Everything below a folder: path → what it is, with its bytes, whether it runs, and where a link leads. */
export function treeOf(root: string): Map<string, string> {
  const out = new Map<string, string>();
  for (const path of readdirSync(root, { recursive: true, encoding: "utf8" }).sort()) {
    if (/(^|\/)\.lunafold-tmp-/.test(path)) continue; // half a file, for a moment
    try {
      const full = join(root, path);
      const it = lstatSync(full);
      if (it.isSymbolicLink()) out.set(path, `a link to ${readlinkSync(full)}`);
      else if (it.isDirectory()) out.set(path, "a folder");
      else out.set(path, `${(it.mode & 0o100) === 0 ? "a file" : "a program"} ${sha256(readFileSync(full)).slice(0, 12)}`);
    } catch (err) {
      if ((err as NodeJS.ErrnoException).code !== "ENOENT") throw err;
    }
  }
  return out;
}

/** What is not as it was, or null. `but` are the paths that an honest change brings meanwhile. */
export function changed(root: string, before: Map<string, string>, but: string[] = []): string | null {
  const now = treeOf(root);
  const not = [...new Set([...before.keys(), ...now.keys()])].filter((p) => before.get(p) !== now.get(p) && !but.includes(p));
  return not.length === 0 ? null : not.map((p) => `${p} was ${before.get(p) ?? "not there"} and is ${now.get(p) ?? "gone"}`).join("; ");
}

/** The computer has this below its folder: a text of a file. */
export const has = (l: Laptop, path: string, text: string | Buffer): Promise<true> =>
  waitFor(`${path} on ${l.o.deviceName}`, (seen) => {
    const now = treeOf(l.spacePath).get(path);
    seen.value = now;
    return now?.endsWith(sha256(text).slice(0, 12)) ? true : undefined;
  }, { timeoutMs: SYNC_MS });

const statusOf = async (l: Laptop): Promise<string> => {
  const { stdout, stderr } = await l.cli("status");
  return stdout + stderr;
};

/** The lines of `lunafold status` that say of `about` that something of the hub was not taken. Their words are free. */
export const linesAbout = (status: string, about: string): string[] =>
  status.split("\n").filter((l) => /\bhub\b/i.test(l) && l.toLowerCase().includes(about.toLowerCase()));

export interface Refusal {
  /** The computer whose owner looks. */
  on: Laptop;
  /** What its line has to name: a file, a machine, a command. */
  about: string;
  /** What must not be, in words, or null while all is as it was. */
  harm: () => string | null | Promise<string | null>;
}

/**
 * It does not happen, and the status says so in one line. A failure says which of the two it was: "it happened" or "nothing says
 * so".
 */
export async function refused({ on, about, harm }: Refusal): Promise<void> {
  const look = async (): Promise<void> => {
    const what = await harm();
    if (what !== null) throw new Error(`it happened: ${what}`);
  };
  let status = "";
  for (const end = Date.now() + SAYS_MS; ; await sleep(300)) {
    await look();
    status = await statusOf(on);
    if (linesAbout(status, about).length > 0) break;
    if (Date.now() > end) throw new Error(`nothing says so: no line of lunafold status on ${on.o.deviceName} names the hub and "${about}":\n${status}`);
  }
  for (const end = Date.now() + STILL_MS; Date.now() < end; await sleep(300)) await look();
  expect(linesAbout(await statusOf(on), about), "one line, however often the hub tries").toHaveLength(1);
}
