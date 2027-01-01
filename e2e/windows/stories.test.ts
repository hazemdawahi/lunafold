// Random stories of three machines that have the whole folder, with the real programs: the first computer, a Windows PC and a Linux
// server (launch.test.ts says where each one runs). People save, rename and delete at the same time; a program on the PC has a file
// open; the PC sleeps, its program ends or the server goes in the middle, and they come back later. In every story:
//
//	same      all three have the same files in the end
//	LOST      every text that nobody took away is on every disk. One that somebody saved over within RACE_MS, which can be the
//	          very moment in which it came, may be an older version at the hub instead: the end says how many were
//	TEMP      no file of Lunafold's own is left
//
// LUNAFOLD_STORY_MINUTES is how long it begins new stories (3), LUNAFOLD_STORY_SEED the first seed. A failure prints its seed and
// what happened. The same seed gives the same people the same ideas, but the moments are real ones: it does not always fail again.
import { afterAll, describe, expect, it } from "vitest";
import type { Laptop } from "../src/instances.ts";
import { harnessEnv, WINDOWS } from "../src/paths.ts";
import { startStack, type Stack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { brief, type Act } from "./hand.ts";
import { LinuxServer, NO_SERVER } from "./linux-server.ts";
import { Pc } from "./pc.ts";
import { computer, holds, kept, same, server, type Side } from "./sides.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const MINUTES = Number(process.env.LUNAFOLD_STORY_MINUTES ?? 3);
const SEED = Number(process.env.LUNAFOLD_STORY_SEED ?? Math.floor(Math.random() * 1e9));
const STEPS = 40;
/** Everything comes together within this, with a server that starts anew, on a busy machine. */
const HEAL_MS = 4 * 60_000;
/** Between his look and his save (hand.ts) another text can come. Two saves further apart than this are a conflict: both stay. */
const RACE_MS = 2_000;

const waits = [...gate.missing, ...(NO_SERVER === null ? [] : [NO_SERVER])];
if (waits.length > 0) {
  if (env.requireScenarios) throw new Error(`the stories cannot run: ${waits.join("; ")}`);
  it.skip(`the stories wait for: ${waits.join("; ")}`, () => {});
}

const LONG = Array.from({ length: 5 }, (_, i) => `a folder with a really long name for one project number ${i}`).join("/");
const FOLDERS = ["", "", "src", "src/deep", "docs", "lib", "old/Ordner für Übriges", LONG];
/** Two pairs that some disks take for one name, or that look the same. */
const FILES = ["a.txt", "b.txt", "c d.txt", "Read.md", "READ.md", "caf\u00e9.txt", "cafe\u0301.txt"];
/** Only Linux makes these: Windows refuses them. */
const ODD = ["aux.c", "a:b.txt", "end.", "what?.txt"];
const MOVED = ["src", "docs", "lib", "old"];

/** A text that a person left, and every path that it had. */
interface Left { whole: string; by: string; at: number; paths: Set<string> }

class Story {
  readonly folder: string;
  readonly trace: string[] = [];
  private readonly left = new Map<string, Left>();
  private readonly over: { path: string; by: string; at: number }[] = [];
  /** Texts that are only an older version at the hub, and nothing is wrong with that. */
  raced = 0;
  private readonly began = Date.now();
  private texts = 0;
  private state: number;
  readonly seed: number;

  constructor(seed: number) {
    this.seed = seed;
    this.state = seed >>> 0;
    this.folder = `story-${seed}`;
  }

  /** A whole number below n (mulberry32). */
  below(n: number): number {
    let t = (this.state = (this.state + 0x6d2b79f5) >>> 0);
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return Math.floor((((t ^ (t >>> 14)) >>> 0) / 2 ** 32) * n);
  }

  one<T>(of: T[]): T {
    return of[this.below(of.length)]!;
  }

  say(what: string): void {
    this.trace.push(`${((Date.now() - this.began) / 1000).toFixed(1).padStart(6)} s  ${what}`);
  }

  path(s: Side): string {
    const name = !s.refuses("aux.c") && s.name === "gpu-box" && this.below(6) === 0 ? this.one(ODD) : this.one(FILES);
    return [this.folder, this.one(FOLDERS), name].filter((p) => p !== "").join("/");
  }

  /** Each has another length, so that no clock of a disk is too coarse to tell two apart. A few are larger than one read. */
  text(s: Side): string {
    const n = ++this.texts;
    const end = this.one(["\n", "\r\n"]);
    return `text ${n} of ${this.seed} by ${s.name}${end}${`line${end}`.repeat(n + (this.below(12) === 0 ? 60_000 : 0))}`;
  }

  async does(s: Side, a: Act): Promise<void> {
    const at = Date.now();
    const [done] = await s.act([a]);
    for (const text of Object.values(done!.took)) this.left.delete(text);
    this.say(`${s.name}: ${a.do} ${a.path}${a.to === undefined ? "" : ` to ${a.to}`}${a.text === undefined ? "" : ` (${a.text.split(/\r?\n/)[0]})`}${done!.not === undefined ? "" : `: not done, ${done!.not}`}`);
    if (done!.not !== undefined) return;
    if (a.do === "put") this.over.push({ path: a.path, by: s.name, at });
    if (a.text !== undefined) this.left.set(brief(a.text), { whole: a.text, by: s.name, at, paths: new Set([a.path]) });
    if (a.do === "move") {
      for (const l of this.left.values()) for (const p of [...l.paths]) if (p === a.path || p.startsWith(`${a.path}/`)) l.paths.add(a.to! + p.slice(a.path.length));
    }
  }

  /** What is wrong once all have `files`. */
  async wrong(files: Record<string, string>, stack: Stack): Promise<string[]> {
    const there = new Set(Object.values(files));
    const out = Object.keys(files).filter((p) => p.includes(".lunafold-tmp")).map((p) => `TEMP ${p}`);
    for (const [text, l] of this.left) {
      if (there.has(text)) continue;
      const fold = (p: string): string => p.normalize("NFC").toLowerCase();
      const saved = this.over.some((o) => o.by !== l.by && Math.abs(o.at - l.at) <= RACE_MS && [...l.paths].some((p) => fold(p) === fold(o.path)));
      let older = false;
      for (const p of l.paths) older ||= await kept(stack, p.normalize("NFC"), l.whole);
      if (saved && older) {
        this.raced++;
        console.info(`[stories] seed ${this.seed}: an older version at the hub, saved over within ${RACE_MS} ms: ${JSON.stringify(text.slice(0, 40))} of ${[...l.paths].join(", ")}`);
      } else out.push(`LOST ${JSON.stringify(text.slice(0, 40))} of ${[...l.paths].join(", ")}${older ? ": only an older version at the hub" : ""}`);
    }
    return out;
  }
}

describe.skipIf(waits.length > 0)("random stories with a Windows PC, a Linux server and the whole folder", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, laptopFolder: "dev", routerVars: { LUNAFOLD_MACHINE_PROVIDER: "own" } }));
  let pc: Pc;
  let box: LinuxServer;
  afterAll(async () => box?.close());

  /** Steps at random, then everything comes back and has to be the same. Gives back what is wrong. */
  async function tell(story: Story): Promise<string[]> {
    const first: Laptop = stack().laptop!;
    const [mac, desk, linux] = [computer(first, "MacBook Air"), computer(pc, "Work-PC"), server(box)];
    const sides = [mac, desk, linux];
    /** What brings a side back, and the step at which it does. */
    const away = new Map<string, { back: () => Promise<void>; at: number; edits: boolean }>();
    const comes = async (name: string): Promise<void> => {
      const a = away.get(name)!;
      away.delete(name);
      await a.back();
      story.say(`${name} is back`);
    };
    const goes = (name: string, step: number, what: string, back: () => Promise<void>, edits: boolean): void => {
      away.set(name, { back, at: step + 2 + story.below(6), edits });
      story.say(`${name}: ${what}`);
    };
    try {
      for (let step = 0; step < STEPS; step++) {
        for (const [name, a] of [...away]) if (a.at <= step) await comes(name);
        const s = story.one(sides);
        const can = away.get(s.name)?.edits ?? true;
        const x = story.below(100);
        const path = story.path(s);
        if (x < 40) { if (can) await story.does(s, { do: "put", path, text: story.text(s) }); }
        else if (x < 52) { if (can) await story.does(s, { do: "anew", path, text: story.text(s) }); }
        else if (x < 64) { if (can) await story.does(s, { do: "delete", path }); }
        else if (x < 70) { if (can) await story.does(s, { do: "move", path, to: story.path(s) }); }
        else if (x < 76) { if (can) await story.does(s, { do: "move", path: `${story.folder}/${story.one(MOVED)}`, to: `${story.folder}/${story.one(MOVED)}` }); }
        else if (x < 78) { if (can) await story.does(s, { do: "delete", path: `${story.folder}/${story.one(MOVED)}` }); }
        else if (x < 83 && !away.has("a program")) {
          // Many programs of Windows, and the one that `holds` starts, take no path of more than 260 letters.
          const open = Object.keys(await desk.tree(story.folder)).filter((p) => pc.spacePath.length + p.length < 240);
          if (open.length > 0) {
            const file = story.one(open);
            // The sync can take the file away before the program is there: then nobody opens it, and the story goes on.
            const close = await holds(pc.spacePath, file).catch((err: unknown) => story.say(`${desk.name}: ${file} could not be opened: ${String(err).slice(0, 200)}`));
            if (close !== undefined) goes("a program", step, `has ${file} open on ${desk.name}`, close, true);
          }
        } else if (x < 87 && !away.has(desk.name)) {
          const [pids, sleeps] = [pc.running(), story.below(2) === 0];
          if (sleeps) await pc.control.power("will_sleep");
          await pc.cut(pids);
          goes(desk.name, step, sleeps ? "sleeps" : "its program ends", () => pc.start(), !sleeps);
        } else if (x < 90 && !away.has(mac.name)) {
          first.daemon!.signal("SIGKILL");
          await first.daemon!.wait();
          goes(mac.name, step, "its program ends", () => first.start(), true);
        } else if (x < 92 && !away.has(linux.name)) {
          await box.cut();
          goes(linux.name, step, "all its programs end", () => box.start(), false);
        } else await sleep(story.below(2_500));
        await sleep(story.below(400));
      }
    } finally {
      for (const name of [...away.keys()]) await comes(name);
    }
    story.say("all are there again");
    let files: Record<string, string>;
    try {
      files = await same(sides, story.folder, HEAL_MS);
      await waitFor("nothing waits on a computer", async (seen) => {
        const all = await Promise.all([first, pc].map(async (l) => (await l.control.status()).spaces[0]));
        seen.value = all;
        return all.every((sp) => sp?.pendingUploads === 0 && sp.pendingDownloads === 0) ? true : undefined;
      }, { timeoutMs: 60_000, intervalMs: 500 });
      files = await same(sides, story.folder, HEAL_MS);
    } catch (err) {
      return [String(err)];
    }
    story.say(`the same ${Object.keys(files).length} files`);
    return story.wrong(files, stack());
  }

  it(`tells stories for ${MINUTES} minutes from seed ${SEED} on`, async () => {
    expect([process.env.LUNAFOLD_E2E_AWAKE, process.env.LUNAFOLD_E2E_SESSIONS].filter(Boolean), "as people get it").toEqual([]);
    pc = await Pc.add(stack(), "Work-PC");
    await pc.joins(stack(), "dev");
    // An idle server takes the saves of others once a minute, and here once a second: each story would wait for it.
    box = await LinuxServer.add(stack(), "gpu-box", { LUNAFOLD_TEST_IDLE_PULL_MS: "1000" });
    const end = Date.now() + MINUTES * 60_000;
    const red: string[] = [];
    let [told, raced] = [0, 0];
    for (let seed = SEED; told === 0 || Date.now() < end; seed++) {
      const story = new Story(seed);
      const wrong = await tell(story);
      told++;
      raced += story.raced;
      console.info(`[stories] seed ${seed}: ${wrong.length === 0 ? "all is well" : "RED"} after ${((Date.now() - end) / 60_000 + MINUTES).toFixed(1)} min`);
      if (wrong.length === 0) continue;
      red.push(`seed ${seed}`);
      console.info(`[stories] seed ${seed}:\n  ${wrong.join("\n  ")}\nwhat happened:\n${story.trace.join("\n")}`);
      if (red.length === 5) break;
    }
    console.info(`[stories] ${told} stories, ${red.length} red${WINDOWS ? "" : ", and no Windows"}. Only an older version at the hub, after two saves in one moment: ${raced}`);
    expect(red).toEqual([]);
  }, (MINUTES + 15) * 60_000);
});
