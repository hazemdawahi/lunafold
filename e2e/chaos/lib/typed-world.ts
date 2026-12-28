// The world of the typed conversations under faults (typed.test.ts): two computers whose linked folders have different
// paths, the owner's own server, which stays on, and the hub, with a fault proxy on each line. The played Claude Code and
// Codex (src/typed.ts) are no children of the daemon, so a fault that hits a whole computer names them (`powerCut`,
// `lid`). After each case `calm` looks at everything: no word is lost, none is there twice, and nobody is stuck.
import { chmodSync, existsSync, mkdirSync, readdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { afterAll, afterEach, beforeAll, expect } from "vitest";
import type { Binaries } from "../../src/binaries.ts";
import { holding, steady } from "../../src/holding.ts";
import type { Laptop } from "../../src/instances.ts";
import { ownServer } from "../../src/own-server.ts";
import type { HarnessEnv } from "../../src/paths.ts";
import type { Phone } from "../../src/phone.ts";
import { liveProcesses } from "../../src/proc.ts";
import { LAPTOP_NAME, startStack, type Stack } from "../../src/stack.ts";
import { knownAt, withReplies } from "../../src/talk.ts";
import { codexHome, conversations, hubConversations, open, TypedClaude, type Conversation, type Kind, type Typed, type TypedCodex } from "../../src/typed.ts";
import { useStack } from "../../src/use-stack.ts";
import { sleep, waitFor } from "../../src/wait.ts";
import { PROXY_SLOTS } from "./network-stack.ts";
import { processTable, processTree } from "./power-faults.ts";
import { startProxy, type FaultProxy } from "./proxy.ts";

export const [A, B] = [LAPTOP_NAME, "e2e-other-computer"];
export const SYNC_MS = 120_000;
/** A lease that nobody renews is over after leaseTtlMs (60 s), and the hub looks at it in rounds. */
export const LEASE_OVER_MS = 80_000;
/** What should not come would have come by then. */
const SETTLE_MS = 4_000;
/** A person reads the text before he sends his message again. */
const READ_MS = 1_500;

/** How many texts two sessions begin with together. */
const together = (x: string[], y: string[]): number => {
  const n = x.findIndex((t, i) => t !== y[i]);
  return n < 0 ? x.length : n;
};

/**
 * What is wrong with these sessions, for the texts that were said in them: each is there, once. Two sessions have one of them
 * both only as their common beginning, and only when each of the two went on with words of its own.
 */
export function wrongIn(sessions: Pick<Conversation, "sid" | "said">[], words: string[]): string[] {
  const wrong: string[] = [];
  const wanted = new Set(words);
  const of = sessions.filter((s) => s.said.some((t) => wanted.has(t)));
  for (const w of wanted) if (!of.some((s) => s.said.includes(w))) wrong.push(`lost: ${w.slice(0, 80)}`);
  for (const { sid, said } of of) for (const w of new Set(said)) if (wanted.has(w) && said.indexOf(w) !== said.lastIndexOf(w)) wrong.push(`twice in ${sid}: ${w.slice(0, 80)}`);
  for (const [i, x] of of.entries()) {
    for (const y of of.slice(i + 1)) {
      const n = together(x.said, y.said);
      const apart = x.said.slice(n).filter((w) => wanted.has(w) && y.said.includes(w));
      if (apart.length > 0) wrong.push(`in ${x.sid} and in ${y.sid}, not as their common beginning: ${apart.join(", ").slice(0, 200)}`);
      else if (n > 0 && (n === x.said.length || n === y.said.length)) wrong.push(`${n === x.said.length ? x.sid : y.sid} is only the beginning of ${n === x.said.length ? y.sid : x.sid}`);
    }
  }
  return wrong;
}

/** New lines go behind the old ones in place (state.md §15.4), so a look can meet a part of one: then `read` is undefined. */
function whole<T>(seen: { value: unknown }, read: () => T): T | undefined {
  try {
    return read();
  } catch (err) {
    if (!(err instanceof SyntaxError)) throw err;
    seen.value = `a part of a line: ${err.message}`;
    return undefined;
  }
}

/** The sessions that have one of the texts, to compare a computer with another one or with the hub. */
const withWords = (all: Conversation[], words: string[]): string =>
  JSON.stringify(all.filter((c) => c.said.some((t) => words.includes(t))).map((c) => [c.sid, c.said]).sort());

/**
 * Every text of `words`, what a person typed and the replies, stands once in the hub and once on each of these computers, or
 * in exactly one of two sessions (`wrongIn`), and all of them have the same sessions, whose files are whole.
 */
export async function wordsOnce(where: Laptop[], phone: Phone, kind: Kind, words: string[]): Promise<void> {
  const look = async (seen: { value: unknown }): Promise<true | undefined> => {
    const here = whole(seen, () => where.map((l) => ({ name: l.o.deviceName, all: conversations(kind, l) })));
    if (here === undefined) return undefined;
    const check = (name: string, all: Conversation[]): boolean => {
      const wrong = [...wrongIn(all, words), ...all.filter((c) => !c.raw.endsWith("\n")).map((c) => `half a line in ${c.sid}`)];
      if (wrong.length === 0 && withWords(all, words) === withWords(here[0]!.all, words)) return true;
      seen.value = { [name]: wrong.length > 0 ? wrong : `other sessions than ${here[0]!.name}` };
      return false;
    };
    if (!here.every(({ name, all }) => check(name, all))) return undefined;
    return check("the hub", await hubConversations(phone, where[0]!, kind)) ? true : undefined;
  };
  await waitFor(`every word once: ${JSON.stringify(words).slice(0, 400)}`, look, { timeoutMs: SYNC_MS, intervalMs: 500 });
  await sleep(SETTLE_MS);
  const seen: { value: unknown } = { value: undefined };
  if ((await look(seen)) !== true) throw new Error(`every word was there once, and then no more: ${JSON.stringify(seen.value)}`);
}

export interface TypedWorld {
  s: Stack;
  a: Laptop;
  b: Laptop;
  /** Every computer that has the conversations: these two, and one that joins later. */
  computers: Laptop[];
  lineA: FaultProxy;
  lineB: FaultProxy;
  /** One of them opens an agent in that folder of the linked folder. What a case leaves open is closed after it. */
  opens(kind: Kind, l: Laptop, folder: string, sid?: string): Promise<TypedClaude | TypedCodex>;
  opensClaude(l: Laptop, folder: string, sid?: string): Promise<TypedClaude>;
}

/** What a fault of a whole computer hits: the daemon and these windows, each with all that it started. */
function pidsOf(l: Laptop, windows: Typed[], first: "daemon" | "windows" = "windows"): number[] {
  const table = processTable();
  const of = (pid: number): number[] => processTree(pid, table).map((p) => p.pid);
  const daemon = l.daemon?.running === true ? of(l.daemon.pid!) : [];
  const open = windows.flatMap((w) => of(w.pid));
  return first === "daemon" ? [...daemon, ...open] : [...open, ...daemon];
}

const signalAll = (pids: number[], signal: NodeJS.Signals): void => {
  for (const pid of pids) {
    try {
      process.kill(pid, signal);
    } catch (err) {
      if ((err as NodeJS.ErrnoException).code !== "ESRCH") throw err; // it has just ended by itself
    }
  }
};

/** The power is gone: daemon, windows and hooks end in one moment, and nobody writes or tidies up any more. */
export async function powerCut(l: Laptop, ...windows: Typed[]): Promise<void> {
  signalAll(pidsOf(l, windows), "SIGKILL");
  await l.daemon!.wait();
  await l.daemon!.closeLog();
}

/** The lid closes: daemon, windows and hooks stand still. The answer opens it again, whoever is `first` awake. */
export function lid(l: Laptop, first: "daemon" | "windows", ...windows: Typed[]): (first: "daemon" | "windows") => void {
  signalAll(pidsOf(l, windows, first), "SIGSTOP");
  return (awake) => signalAll(pidsOf(l, windows, awake), "SIGCONT");
}

/** Only the daemon dies, in the middle of whatever it does. */
export async function daemonDies(l: Laptop): Promise<void> {
  l.daemon!.killGroup("SIGKILL");
  await l.daemon!.wait();
  await l.daemon!.closeLog();
}

/** The computer has a new connection to the hub: a broken one takes it offlineAfterMs to notice. */
export async function reconnects(line: FaultProxy, l: Laptop, act: () => void): Promise<void> {
  const newest = Math.max(0, ...line.links().map((x) => x.id));
  act();
  await waitFor(`a new connection of ${l.o.deviceName}`, () => (line.openLinks().some((x) => x.id > newest && !x.hung) ? true : undefined), { timeoutMs: 90_000 });
  await l.waitConnected();
}

/** One stack for a describe block. `folders` are there on both computers. */
export function useTypedWorld(env: HarnessEnv, binaries: Binaries | null, folders: string[]): () => TypedWorld {
  let w: TypedWorld | null = null;
  const lines: FaultProxy[] = [];
  const opened: Typed[] = [];
  // Before the hooks of useStack: after-hooks run in reverse, so the lines close after the stack.
  afterAll(async () => {
    for (const line of lines) await line.close();
  });
  const line = async (n: number): Promise<FaultProxy> => {
    const p = await startProxy({ port: env.portBase + n, targetPort: env.portBase });
    lines.push(p);
    return p;
  };
  const stack = useStack(async () => {
    const [lineA, server] = [await line(PROXY_SLOTS.laptop), await line(PROXY_SLOTS.runner)];
    return startStack({
      env,
      binaries,
      sessions: "off",
      laptopFolder: "dev",
      laptopRoom: true,
      laptopRouterUrl: lineA.httpsUrl(),
      runnerRouterUrl: server.httpsUrl(),
      ownServer: { provider: "aws" },
      routerVars: { LUNAFOLD_ORIGIN: "https://localhost" }, // so that another computer can join
    });
  });
  beforeAll(async () => {
    const s = stack();
    const a = s.laptop!;
    // Codex comes on the computer while the daemon is not there. The stand-in only knows its version.
    await a.stop();
    const codex = join(s.stubs!.binDir, "codex");
    writeFileSync(codex, `#!/bin/sh\n[ "$*" = --version ] && echo "codex-cli 0.180.0" && exit 0\nexit 3\n`);
    chmodSync(codex, 0o755);
    mkdirSync(codexHome(a), { recursive: true, mode: 0o700 });
    for (const f of folders) {
      mkdirSync(join(a.spacePath, f), { recursive: true });
      writeFileSync(join(a.spacePath, f, "README.md"), `# ${f}\n`);
    }
    const lineB = await line(PROXY_SLOTS.phone + 1);
    const b = await s.addLaptop(B, { folder: "work/code", routerUrl: lineB.httpsUrl() });
    await b.stop();
    mkdirSync(codexHome(b), { recursive: true, mode: 0o700 });
    await b.start();
    await a.start();
    await waitFor("the folders on the other computer", () => (folders.every((f) => existsSync(join(b.spacePath, f, "README.md"))) ? true : undefined), { timeoutMs: SYNC_MS });
    await ownServer(stack).ready();
    const opens = async <T extends Typed>(t: Promise<T>): Promise<T> => {
      opened.push(await t);
      return t;
    };
    w = {
      s,
      a,
      b,
      computers: [a, b],
      lineA: lines[0]!,
      lineB,
      opens: (kind, l, folder, sid) => opens(open(kind, l, folder, sid)),
      opensClaude: (l, folder, sid) => opens(TypedClaude.open(l, folder, sid)),
    };
  }, 240_000);
  // What a case that failed leaves behind is not the fault of the next one.
  afterEach(async (ctx) => {
    if (w === null) return;
    if (ctx.task.result?.state === "fail") for (const p of liveProcesses()) p.killGroup("SIGCONT");
    for (const l of lines) l.heal();
    for (const t of opened.splice(0)) t.kill();
    for (const l of w.computers) if (l.daemon?.running !== true) await l.start();
  });
  return () => {
    if (w === null) throw new Error("the world did not start");
    return w;
  };
}

/** A message that has to go through at the first or the second try. Says with which text it was held back, or null. */
export async function goesThrough(t: Typed, text: string): Promise<string | null> {
  const held = await t.says(text);
  if (held === null) return null;
  await sleep(READ_MS);
  expect(await t.says(text), `"${text}" goes through when it is sent again; first: ${held}`).toBeNull();
  return held;
}

/** The session on that computer has exactly these texts. */
export const knows = (kind: Kind, l: Laptop, sid: string, said: string[]): Promise<true> =>
  waitFor(`${l.o.deviceName} knows ${JSON.stringify(said).slice(0, 400)}`, (seen) => {
    const got = whole(seen, () => knownAt(kind, l, sid));
    if (got === undefined) return undefined;
    seen.value = got;
    return JSON.stringify(got) === JSON.stringify(said) ? true : undefined;
  }, { timeoutMs: SYNC_MS });

/** The reply there rests, and its lease is back. */
export const rests = (l: Laptop, sid: string): Promise<true> =>
  waitFor(`${l.o.deviceName} gave the session back`, async () => ((await l.control.status()).leases.some((x) => x.sessionId === sid) ? undefined : true), { timeoutMs: SYNC_MS });

/** A new session on the first computer with one message, which the other one has too. Its window stays open. */
export async function begun(w: TypedWorld, kind: Kind, folder: string, first: string): Promise<TypedClaude | TypedCodex> {
  const t = await w.opens(kind, w.a, folder);
  expect(await t.says(first), `"${first}" goes through`).toBeNull();
  await knows(kind, w.b, t.sid, withReplies(first));
  await rests(w.a, t.sid);
  return t;
}
export const begunClaude = async (w: TypedWorld, folder: string, first: string): Promise<TypedClaude> => (await begun(w, "claude", folder, first)) as TypedClaude;

/** `f` for each of `items`, five at a time: every open window is a process. */
export async function inFives<T, R>(items: T[], f: (item: T, i: number) => Promise<R>): Promise<R[]> {
  const out: R[] = [];
  for (let i = 0; i < items.length; i += 5) out.push(...(await Promise.all(items.slice(i, i + 5).map((x, k) => f(x, i + k)))));
  return out;
}

/** The temporary files of Lunafold on that computer: one that a kill left, or one that is being written. */
const halves = (l: Laptop): string[] => steady(() => readdirSync(l.home, { recursive: true }).map(String)).filter((p) => p.includes(".lunafold-tmp-"));

const running = (pid: number): boolean => {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
};

/**
 * After a case, for its sessions in `folder` that begin with one of `firsts`:
 * - the windows of `open` still run. Then the person closes them;
 * - every text of `words` is there once, everywhere (`wordsOnce`);
 * - nobody holds the right to write, and one more message on each computer goes through, with no new session from it;
 * - no temporary file is left, and the server has nothing of all this.
 * `sessions` is what each of them has said, when only that is right.
 */
export async function calm(w: TypedWorld, kind: Kind, o: { folder: string; firsts: string[]; words: string[]; sessions?: string[][]; open?: Typed[] }): Promise<void> {
  const { folder, firsts } = o;
  const ours = (): Conversation[] => conversations(kind, w.a).filter((c) => firsts.includes(c.said[0] ?? ""));
  for (const t of o.open ?? []) {
    expect(running(t.pid), `the window of ${t.sid} still runs`).toBe(true);
    await t.exit();
  }
  const words = [...o.words];
  await wordsOnce(w.computers, w.s.phone, kind, words);
  const before = ours();
  if (o.sessions !== undefined) expect(before.map((c) => JSON.stringify(c.said)).sort(), "the sessions").toEqual(o.sessions.map((said) => JSON.stringify(said)).sort());
  /** Who has the lease of a session. The hub has no entry of one that was made for a copy until somebody opens it. */
  const holder = async (sid: string): Promise<unknown> => {
    const res = await w.s.phone.bearer<{ lease?: unknown }>(w.b.deviceToken(), "GET", `/v1/sessions/${sid}`, undefined, [200, 404]);
    return res.status === 200 ? res.body.lease : null;
  };
  const free = (sids: string[]): Promise<true> =>
    waitFor("nobody holds the right to write", async (seen) => {
      const held = await Promise.all(sids.map(async (sid) => [sid, await holder(sid)] as const));
      const own = (await Promise.all(w.computers.map(async (l) => (await l.control.status()).leases))).flat();
      seen.value = { held, own };
      return held.every(([, lease]) => lease === null) && !own.some((l) => sids.includes(l.sessionId)) ? true : undefined;
    }, { timeoutMs: SYNC_MS, intervalMs: 500 });
  const sids = before.map((c) => c.sid);
  await free(sids);
  for (const [i, l] of w.computers.entries()) {
    const more = await inFives(before, async ({ sid, said }, n) => {
      const text = `${said[0]} more ${i}.${n}`;
      const t = await w.opens(kind, l, folder, sid);
      await goesThrough(t, text);
      await t.exit();
      return withReplies(text);
    });
    words.push(...more.flat());
    await wordsOnce(w.computers, w.s.phone, kind, words);
    await free(sids);
  }
  expect(ours().map((c) => c.sid).sort(), "no session came from the last messages").toEqual([...sids].sort());
  await waitFor("no temporary file is left", (seen) => {
    const left = w.computers.flatMap(halves);
    seen.value = left;
    return left.length === 0 ? true : undefined;
  }, { timeoutMs: 30_000 });
  const server = ["m", "own"].map((d) => join(w.s.runDir, d)).filter((d) => existsSync(d));
  expect(server.length, "the server has a disk").toBeGreaterThan(0);
  expect(server.flatMap((d) => holding(d, words.map((t) => t.slice(0, 60)))), "a file of the server that has a word of them").toEqual([]);
}
