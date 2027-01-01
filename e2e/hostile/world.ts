// What the tests of the hostile hub share: two computers of the owner and, where a test needs one, a server with the whole
// folder, all of them on his signed list (contracts/trust.md) and behind a hub that can lie (src/hostile-hub.ts), and the three
// things that every attack is held against: it does not happen, every file is as it was, and the machine says so in one line.
import { existsSync, lstatSync, mkdirSync, readdirSync, readFileSync, readlinkSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { afterEach, beforeAll, expect, it } from "vitest";
import type { HostileHub } from "../src/hostile-hub.ts";
import type { Laptop, Runner } from "../src/instances.ts";
import { runs } from "../src/job.ts";
import { harnessEnv, port } from "../src/paths.ts";
import { sha256 } from "../src/scenario.ts";
import { MACHINE_NAME, ROUTER_HOST, startStack, type Stack, type StackOptions } from "../src/stack.ts";
import { joinsWithAYes } from "../src/trust.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { beforeAttacks } from "./red.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { listOf } from "./stranger.ts";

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
  /** The server of the test, with its folder. */
  server: { id: string; runner: Runner; root: string };
}

const idOf = (l: Laptop): string => l.o.boot.laptop.device.deviceId;

/** `server`: a server is there too. `listed: false`: nobody signs anything, as before there was a list (only for what sleeps). */
export function hostileWorld(o: Partial<StackOptions> & { server?: true; listed?: false } = {}): () => World {
  let w: World | null = null;
  const { server: wanted, listed = true, ...more } = o;
  // The hub knows itself by the address that the machines have, and a machine signs for a token under that one.
  const routerVars = { LUNAFOLD_ORIGIN: `https://${ROUTER_HOST}:${port(env.portBase, "wire")}`, ...more.routerVars };
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, hostile: true, ...more, ...(listed ? { list: true as const, routerVars } : {}) }));
  beforeAll(async () => {
    const s = stack();
    const one = s.laptop!;
    const at = (runner: Runner, id: string): World["server"] => ({ id, runner, root: runner.spaceRoot(s.space.davName) });
    if (!listed) {
      const two = await s.addLaptop(SECOND);
      w = { s, hub: s.hostile!, one, two, oneId: idOf(one), twoId: idOf(two), ns: s.spaceNs, server: at(s.runner!, s.machine.device.deviceId) };
      return;
    }
    const two = s.newComputer(`${SECOND}.local`);
    await joinsWithAYes(two, one);
    const server = wanted ? (await s.addServer(MACHINE_NAME)).runner : s.runner!;
    const id = wanted ? listOf(one).list.machines.find((m) => m.name === MACHINE_NAME)!.id : "";
    w = { s, hub: s.hostile!, one, two, oneId: idOf(one), twoId: two.deviceId!, ns: s.spaceNs, server: at(server, id) };
  }, 600_000);
  afterEach(() => w?.hub.honest());
  beforeAttacks(async () => {
    for (const on of w === null ? [] : [w.one, w.two, ...(w.server.id === "" ? [] : [w.server.runner])]) saidBefore.set(on, (await statusOf(on)).split("\n"));
  });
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

/** The server has this file, which a computer put into the folder. A project comes to a server with the first command there. */
export const serverHas = async (w: World, path: string): Promise<true> => (await runs(w.one, dirname(path), "true", MACHINE_NAME), waitFor(`the server has ${path}`, () => (existsSync(join(w.server.root, path)) ? true : undefined), { timeoutMs: SYNC_MS }));

/** What a machine says of itself: `lunafold status`, and on a server `lunafold runner health` (contracts/machine.md). */
const statusOf = async (m: Laptop | Runner): Promise<string> => {
  const { stdout, stderr } = "data" in m ? await m.exec(["runner", "health"], "") : await m.cli("status");
  return stdout + stderr;
};
const nameOf = (m: Laptop | Runner): string => ("data" in m ? "the server" : m.o.deviceName);

/** How a line says that something came and was not taken (state.md §18.14, jobs.md §15.8, values.md §12). */
const NOT_TAKEN = /\bhub\b|\bnone of your computers signed\b|\bbut the list of your machines could not be read\b|\b(was|were) not used\b|^\W*Update Lunafold: /i;
/** The lines of a status that say of `about` that something of the hub was not taken. */
export const linesAbout = (status: string, about: string): string[] =>
  status.split("\n").filter((l) => NOT_TAKEN.test(l) && l.toLowerCase().includes(about.toLowerCase()));

/** Nothing is left to say of `about`: the hub is honest again, and what was not taken is put right. */
export const quiet = (m: Laptop | Runner, about: string): Promise<true> =>
  waitFor(`no line about ${about}`, async (seen) => {
    const lines = linesAbout(await statusOf(m), about);
    seen.value = lines;
    return lines.length === 0 ? true : undefined;
  }, { timeoutMs: SYNC_MS });

/** All that the owner has is as it was for as long as an attack could still work. For one of which no machine says a word. */
export async function nothing(harm: Refusal["harm"], ms = 8_000): Promise<void> {
  for (const end = Date.now() + ms; Date.now() < end; await sleep(300)) {
    const what = await harm();
    if (what !== null) throw new Error(`it happened: ${what}`);
  }
}

export interface Refusal {
  /** The machine whose owner looks. */
  on: Laptop | Runner;
  /** What its line has to name: a file, a machine, a command. */
  about: string;
  /** What must not be, in words, or null while all is as it was. */
  harm: () => string | null | Promise<string | null>;
  /** For a line that comes only after a while of its own. */
  withinMs?: number;
}

/** What each status said when the attack began: such a line stands for a day, so it tells nothing of the attack that comes now. */
const saidBefore = new Map<Refusal["on"], string[]>();
const newIn = (on: Refusal["on"], status: string): string => status.split("\n").filter((l) => !saidBefore.get(on)?.includes(l)).join("\n");

/**
 * It does not happen, and the status says so in one line. A failure says which of the two it was: "it happened" or "nothing says
 * so".
 */
export async function refused({ on, about, harm, withinMs = SAYS_MS }: Refusal): Promise<void> {
  const look = async (): Promise<void> => {
    const what = await harm();
    if (what !== null) throw new Error(`it happened: ${what}`);
  };
  let status = "";
  for (const end = Date.now() + withinMs; ; await sleep(300)) {
    await look();
    status = newIn(on, await statusOf(on));
    if (linesAbout(status, about).length > 0) break;
    if (Date.now() > end) throw new Error(`nothing says so: no line of lunafold status on ${nameOf(on)} names the hub and "${about}":\n${status}`);
  }
  for (const end = Date.now() + STILL_MS; Date.now() < end; await sleep(300)) await look();
  expect(linesAbout(await statusOf(on), about), "one line, however often the hub tries").toHaveLength(1);
}
