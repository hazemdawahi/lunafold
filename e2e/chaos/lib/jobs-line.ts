// A command on another machine while a line is slow, cut or dead, or a computer stands still (jobs-*.test.ts of this folder):
// what an agent on the laptop is told, held against what the disks of the machines have. train.sh writes a line into starts.log
// of the machine where it runs for each start, so a second start shows. What is said is held against that log each time.
import { cpSync, existsSync, mkdirSync, readdirSync, readFileSync, renameSync, statSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { expect } from "vitest";
import { ended } from "../../src/job.ts";
import type { Laptop } from "../../src/instances.ts";
import { McpClient } from "../../src/mcp-client.ts";
import { sha256 } from "../../src/scenario.ts";
import { MACHINE_NAME, type Stack } from "../../src/stack.ts";
import { sleep, waitFor } from "../../src/wait.ts";
import { bytesOf, writeAt } from "./files-world.ts";
import type { FaultProxy, LinkInfo } from "./proxy.ts";

export const PC_NAME = "My PC";
export const NOTHING = "Nothing was started";
export const NOT_KNOWN = "I do not know yet";
/** For a server the hub says it, so its name stands in front (jobs.md §15.6). */
export const HOME_NOW = "he results that git does not ignore are in your folder.";
const JOB_ID = /job_[0-9a-hjkmnp-tv-z]{26}/;
const OVER = /ended (?:on .+ )?after .+[,:] /;
const DONE = /ended (?:on .+ )?after .+[,:] done\./;
const TRAIN = fileURLToPath(new URL("../../test/fixtures/train.sh", import.meta.url));
export const MIB = 1024 * 1024;

/** A machine that runs commands, as its disk shows it. */
export interface Place {
  name: string;
  home: string;
  root: string;
}

export const computer = (l: Laptop): Place => ({ name: l.o.deviceName, home: l.home, root: l.spacePath });
export const server = (s: Stack): Place => ({ name: MACHINE_NAME, home: s.runner!.home, root: s.runner!.spaceRoot(s.space.davName) });

/** The owner's second computer, with a line of its own, once it takes commands. */
export async function secondComputer(s: Stack, routerUrl = s.router.url): Promise<Laptop> {
  const pc = await s.addLaptop(PC_NAME, { routerUrl });
  await waitFor(`${PC_NAME} takes commands`, async (seen) => {
    const it = ((await s.phone.devices()) as { deviceId: string; capabilities?: string[] }[]).find((d) => d.deviceId === pc.o.boot.laptop.device.deviceId);
    seen.value = it;
    return it?.capabilities?.includes("job_start") ? true : undefined;
  }, { timeoutMs: 60_000 });
  return pc;
}

const lines = (file: string): string[][] => (existsSync(file) ? readFileSync(file, "utf8").split("\n").filter((l) => l !== "").map((l) => l.split(" ")) : []);
/** When the command with this tag began there, once for each start, in ms. */
export const begins = (p: Place, tag: string): number[] => lines(join(p.home, "starts.log")).filter(([t]) => t === tag).map((l) => Number(l[1]) * 1000);
export const ends = (p: Place, tag: string): { at: number; code: number }[] => lines(join(p.home, "ends.log")).filter(([t]) => t === tag).map((l) => ({ at: Number(l[1]) * 1000, code: Number(l[2]) }));

/** A project of the laptop with train.sh, once these machines have it. */
export async function project(from: Laptop, name: string, ...on: Place[]): Promise<void> {
  const fresh = join(from.home, `fresh-${name}`);
  mkdirSync(fresh);
  cpSync(TRAIN, join(fresh, "train.sh"));
  writeFileSync(join(fresh, "note.txt"), "as it was\n");
  renameSync(fresh, join(from.spacePath, name));
  for (const p of on) await waitFor(`${name} is on ${p.name}`, () => (existsSync(join(p.root, name, "train.sh")) && existsSync(join(p.root, name, "note.txt"))) || undefined, { timeoutMs: 60_000 });
}

/** Writes `count` new files of `size` bytes below data/ of a project. Returns their hashes by name. */
export function newData(from: Laptop, name: string, count: number, size: number): Map<string, string> {
  return new Map(Array.from({ length: count }, (_, i) => {
    const rel = `data/part-${i}.bin`;
    return [rel, writeAt(from.spacePath, `${name}/${rel}`, bytesOf(`${name} ${rel}`, size))];
  }));
}

/** A command that the agent of the laptop starts on another machine, and everything that is said of it. */
export class Job {
  id = "";
  readonly said: string[] = [];
  /** Settled once `run` answered: with its words. */
  readonly answered: Promise<string>;
  readonly askedAt = Date.now();
  answeredAt = 0;

  constructor(
    public agent: McpClient,
    readonly from: Laptop,
    readonly on: Place,
    readonly project: string,
    readonly tag: string,
    readonly steps: number,
  ) {
    this.answered = agent.call("run", { machine: on.name, command: this.command, folder: join(from.spacePath, project) }).then((a) => {
      this.answeredAt = Date.now();
      this.id = JOB_ID.exec(a.text)?.[0] ?? "";
      return this.hear(a.text);
    });
    this.answered.catch(() => {}); // the agent can go with its computer
  }

  get command(): string {
    return `sh train.sh ${this.tag} ${this.steps}`;
  }

  /** What was said has to be so on the disks at this moment. */
  private hear(text: string): string {
    this.said.push(text);
    const n = begins(this.on, this.tag).length;
    expect(n, `starts of ${this.tag}, after "${text}"`).toBeLessThanOrEqual(1);
    if (text.includes(NOTHING)) expect(n, `"${NOTHING}" was said: ${text}`).toBe(0);
    if (text.includes(` runs on ${this.on.name}`) || OVER.test(text)) expect(n, `it was said to run or to be over: ${text}`).toBe(1);
    if (text.includes(HOME_NOW)) this.isHome(text);
    return text;
  }

  private isHome(text: string): void {
    for (const r of ["checkpoints/last.bin", "results/same.txt"]) {
      const [here, there] = [this.from.spacePath, this.on.root].map((root) => join(root, this.project, r)).map((p) => (existsSync(p) ? sha256(readFileSync(p)) : "missing"));
      expect(there, `${r} on ${this.on.name}`).not.toBe("missing");
      expect(here, `${r} on the laptop, after "${text}"`).toBe(there);
    }
  }

  /** What `jobs` says of it now. */
  async read(): Promise<string> {
    if (this.id === "") throw new Error(`${this.tag} has no id: ${this.said.join("\n")}`);
    return this.hear((await this.agent.call("jobs", { id: this.id })).text);
  }

  async until(what: string, is: (text: string) => boolean, timeoutMs = 120_000): Promise<string> {
    await this.answered;
    const last = this.said.at(-1)!;
    if (is(last)) return last;
    return waitFor(`${this.tag}: ${what}`, async (seen) => {
      const text = await this.read();
      seen.value = text;
      return is(text) ? text : undefined;
    }, { timeoutMs, intervalMs: 1_000 });
  }

  async began(timeoutMs = 120_000): Promise<number> {
    return waitFor(`${this.tag} begins on ${this.on.name}`, (seen) => {
      seen.value = this.said.at(-1);
      return begins(this.on, this.tag)[0];
    }, { timeoutMs, intervalMs: 50 });
  }

  /** Its end, as the laptop has it: it ran once and ended well, each line of its output is there once, and its results came once. */
  async endsWell(timeoutMs = 120_000): Promise<void> {
    const asked = Date.now();
    await this.until("its results are here", (t) => t.includes(HOME_NOW), timeoutMs);
    console.info(`[e2e] ${new Date().toISOString().slice(11, 19)} ${this.tag}: its results are said to be here after ${Math.round((Date.now() - asked) / 1000)} s`);
    // A command that ended while `run` still looked has its whole output in that answer, and no id. Else a program of its own reads
    // it, which does not depend on what this agent has read before.
    const all = this.id === "" ? this.said[0]! : await ended(this.from, this.id);
    expect(all).toMatch(DONE);
    expect([...all.matchAll(/^(\d+) of (\d+)$/gm)].map((m) => [Number(m[1]), Number(m[2])]), "each line of the output, once and in order").toEqual(Array.from({ length: this.steps }, (_, i) => [i + 1, this.steps]));
    expect(all.match(/^the note says: /gm)).toHaveLength(1);
    expect(all.match(/^the training is over$/gm)).toHaveLength(1);
    await sleep(2_000); // whoever would start it once more, or bring its results once more
    expect(begins(this.on, this.tag), `starts of ${this.tag}`).toHaveLength(1);
    expect(ends(this.on, this.tag).map((e) => e.code)).toEqual([0]);
    this.isHome("at the end");
    expect(copies(this.from, this.project), "copies beside the results").toEqual([]);
  }
}

/** Files that stand twice in a project of the laptop, since two versions met. */
const copies = (l: Laptop, name: string): string[] => readdirSync(join(l.spacePath, name), { recursive: true, encoding: "utf8" }).filter((p) => p.includes("(conflict"));

/** Each version of a file that comes to its place, by the number of the file on the disk. A file that comes home goes there once. */
export function versions(path: string): { seen: Set<string>; stop: () => void } {
  const seen = new Set<string>();
  const timer = setInterval(() => {
    const at = statSync(path, { throwIfNoEntry: false });
    if (at === undefined || seen.has(`${at.ino} ${at.size}`)) return;
    seen.add(`${at.ino} ${at.size}`);
    console.info(`[e2e] ${new Date().toISOString().slice(11, 19)} a version of ${path.split("/").slice(-3).join("/")} came`);
  }, 50);
  return { seen, stop: () => clearInterval(timer) };
}

/** An agent on the laptop, and the links to the hub that its tools opened for themselves and keep. */
export async function agentWithLinks(laptop: Laptop, name: string, proxy: FaultProxy): Promise<{ agent: McpClient; mine: (l: LinkInfo) => boolean }> {
  const before = new Set(proxy.links().map((l) => l.id));
  const agent = await McpClient.start(laptop, join(laptop.spacePath, name));
  await agent.call("jobs"); // the list comes from the hub, and its link stays open
  const ids = new Set(proxy.openLinks().filter((l) => !before.has(l.id)).map((l) => l.id));
  expect(ids.size, "links of the agent's tools").toBeGreaterThan(0);
  return { agent, mine: (l) => ids.has(l.id) };
}

/** What of a start gets lost: its request (`up`) or its answer (`down`). */
export interface Loss {
  tag: string;
  dir: "up" | "down";
}

/**
 * Starts of which only the request or only the answer gets lost, all at the same time. The agent's tools ask the hub which machines
 * there are, wait for the background program while the files go up, and then send the start: over the link that they keep, which
 * dies while the files are on their way. Returns once the hub has the files.
 */
export async function losesTheStart(s: Stack, on: Place, proxy: FaultProxy, losses: Loss[]): Promise<{ job: Job; lost: () => number }[]> {
  const laptop = s.laptop!;
  const all: (Loss & Awaited<ReturnType<typeof agentWithLinks>>)[] = [];
  for (const l of losses) {
    await project(laptop, l.tag, on);
    all.push({ ...l, ...(await agentWithLinks(laptop, l.tag, proxy)) });
  }
  proxy.slow(500_000, "up");
  for (const { tag } of all) newData(laptop, tag, 1, 4 * MIB);
  const started = await Promise.all(all.map(async ({ tag, dir, agent, mine }) => {
    const sum = (of: (l: LinkInfo) => number) => proxy.links().filter(mine).reduce((n, l) => n + of(l), 0);
    const before = sum((l) => l.bytes.down);
    let last = { bytes: before, at: Date.now() };
    const job = new Job(agent, laptop, on, tag, tag, 40); // it still runs when the start comes a second time
    await waitFor("the tools know the machines and wait for the files", () => {
      const now = sum((l) => l.bytes.down);
      if (now !== last.bytes) last = { bytes: now, at: Date.now() };
      return now > before && Date.now() - last.at > 1_000 ? true : undefined;
    }, { timeoutMs: 6_000, intervalMs: 20 });
    expect(begins(on, tag), "the start did not go out yet").toEqual([]);
    expect(proxy.setFlow(dir, { mode: "drop" }, { future: false, filter: mine }).length).toBeGreaterThan(0);
    return { job, lost: () => sum((l) => l.dropped[dir]) };
  }));
  await waitFor("the hub has the files", async () => {
    const tree = await s.phone.tree(s.spaceNs);
    return all.every(({ tag }) => tree.has(`${tag}/data/part-0.bin`)) ? true : undefined;
  }, { timeoutMs: 60_000, intervalMs: 100 });
  return started;
}
