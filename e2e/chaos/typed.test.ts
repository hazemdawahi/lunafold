// Chaos, conversations that a person types in Claude Code or Codex (contracts/agents.md §4.1, §8.5; state.md §13.4, §13.9;
// D-1095 to D-1109): what test/typed-sessions.test.ts proves on a good day has to hold when a line, the hub, a daemon or a
// whole computer fails in the middle of it. A reply goes on whatever happens to Lunafold, a message is held back once at
// most, and two sessions come only from two people who went on. After each case `calm` (lib/typed-world.ts) reads every word
// on each computer and in the hub.
//
// Three stacks, so that each part can run on a machine of its own (`-t`): "lines and the hub", "power, a daemon and the lid",
// "kills while it writes". Not covered: the real programs, and a power cut that leaves a file half written on the disk (a
// killed process leaves none, since the system still writes what it was given).
import { randomBytes } from "node:crypto";
import { readdirSync, readFileSync, statSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { harnessEnv } from "../src/paths.ts";
import { step } from "../src/scenario.ts";
import { sessionAt, withReplies as talk } from "../src/talk.ts";
import { conversations, heard, hubConversations, saidIn, sessionFiles, type Typed, type TypedClaude, type TypedCodex } from "../src/typed.ts";
import { scenarioGate } from "../src/use-stack.ts";
import { joinPlain } from "../src/values-world.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { A, begun, begunClaude, calm, daemonDies, goesThrough, inFives, knows, LEASE_OVER_MS, lid, powerCut, reconnects, rests, SYNC_MS, useTypedWorld, wrongIn, type TypedWorld } from "./lib/typed-world.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
/** Longer than hookPromptMs (8 s) and terminalRestMs (5 s): whoever waited for the hub has given up. */
const HUB_AWAY_MS = 10_000;
const SEED = Number(process.env.LUNAFOLD_CHAOS_SEED ?? Date.now() % 1_000_000);
const KILLS = 20;
const AIMED = 10;

const behind = (name: string, sid: string): string => `Lunafold: the newest messages of this session are still on ${name}. They come by themselves once it is on and online. Then close the session here and open it again: claude --resume ${sid}. To go on without them, send your message again.`;

if (gate.binaries === null) it.skip(`typed conversations under faults wait for: ${gate.missing.join("; ")}`, () => {});

/** Numbers from 0 to 1, the same ones for the same seed (mulberry32). */
let state = SEED;
function random(): number {
  state = (state + 0x6d2b79f5) | 0;
  let t = Math.imul(state ^ (state >>> 15), 1 | state);
  t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
  return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
}

/** Calls `then` in the moment in which the file changes: it looks without a pause, but for the lines that run in this process. */
async function grows(file: string, then: () => void): Promise<boolean> {
  const size = statSync(file).size;
  for (const until = Date.now() + SYNC_MS; Date.now() < until; await new Promise((resolve) => setImmediate(resolve))) {
    for (const turn = performance.now() + 5; performance.now() < turn; ) {
      if (statSync(file).size === size) continue;
      then();
      return true;
    }
  }
  return false;
}

const goes = async (t: Typed, text: string): Promise<void> => expect(await t.says(text), `"${text}" goes through`).toBeNull();
const begins = async (t: TypedClaude, text: string): Promise<void> => expect(await t.begins(text), `"${text}" goes through`).toBeNull();

/** Somebody holds the right to write in that session, as the hub knows it. */
const held = (w: TypedWorld, sid: string): Promise<true> =>
  waitFor("the hub gave the reply its lease", async () => ((await sessionAt(w.s.phone, w.b, sid)).lease === null ? undefined : true), { timeoutMs: SYNC_MS, intervalMs: 100 });

describe("the look at every word", () => {
  const s = (sid: string, ...said: string[]) => ({ sid, said });

  it("finds a word that is lost, there twice, or in a session too many", () => {
    expect(wrongIn([s("x", "1", "2")], ["1", "2"])).toEqual([]);
    expect(wrongIn([s("x", "1", "2"), s("y", "1", "3")], ["1", "2", "3"]), "two went on").toEqual([]);
    expect(wrongIn([s("x", "1"), s("y", "2")], ["1", "2"]), "two sessions").toEqual([]);
    expect(wrongIn([s("x", "1")], ["1", "2"])).toEqual(["lost: 2"]);
    expect(wrongIn([s("x", "1", "2", "2")], ["1", "2"])).toEqual(["twice in x: 2"]);
    expect(wrongIn([s("x", "1", "2"), s("y", "1", "3", "2")], ["1", "2", "3"])).toEqual(["in x and in y, not as their common beginning: 2"]);
    expect(wrongIn([s("x", "1", "2"), s("y", "1")], ["1", "2"]), "nobody went on in the second one").toEqual(["y is only the beginning of x"]);
    expect(wrongIn([s("x", "1", "2"), s("y", "1", "2")], ["1", "2"]), "the same one twice").toHaveLength(1);
  });
});

describe.skipIf(gate.binaries === null)("typed conversations: lines and the hub", () => {
  const world = useTypedWorld(env, gate.binaries, ["link", "cut", "nine", "hub", "third"]);

  it("a reply goes on while the line is reset, half open, and silent", async () => {
    const w = world();
    const { a, lineA } = w;
    const [claude, codex] = await Promise.all([begunClaude(w, "link", "link a1"), begun(w, "codex", "link", "codex link a1") as Promise<TypedCodex>]);
    await codex.leaves(); // its reply runs through all three
    const faults: [string, () => Promise<unknown>][] = [
      ["reset", () => reconnects(lineA, a, () => lineA.reset())],
      ["half open", () => reconnects(lineA, a, () => lineA.halfOpen())],
      ["silent for five seconds", async () => {
        lineA.stall();
        await sleep(5_000);
        lineA.heal();
      }],
    ];
    const said = ["link a1"];
    for (const [name, fault] of faults) {
      await step(`the line is ${name}`, "stream.md §3, agents.md §4.1", async () => {
        const text = `link while ${name}`;
        await begins(claude, text);
        await claude.calls("make test");
        const over = fault();
        await claude.calls("make lint"); // nothing stops it
        await goes(codex, `codex ${text}`);
        await over;
        await claude.calls("make build");
        await claude.ends(heard(text));
        said.push(text);
      });
    }
    const codexSaid = [...talk("codex link a1"), "leave open", ...talk(...said.slice(1).map((t) => `codex ${t}`))];
    await Promise.all([
      calm(w, "claude", { folder: "link", firsts: ["link a1"], words: talk(...said), sessions: [talk(...said)], open: [claude] }),
      calm(w, "codex", { folder: "link", firsts: ["codex link a1"], words: codexSaid, sessions: [codexSaid], open: [codex] }),
    ]);
  }, 400_000);

  it("both lines are cut for longer than a lease, and people go on at both computers", async () => {
    const w = world();
    const { a, b, lineA, lineB } = w;
    const [cut, claude, codex] = await Promise.all([begunClaude(w, "cut", "cut a1"), begun(w, "claude", "nine", "nine a1"), begun(w, "codex", "nine", "codex nine a1")]);
    const [claudeB, codexB] = await Promise.all([w.opens("claude", b, "nine", claude.sid), w.opens("codex", b, "nine", codex.sid)]);
    await begins(cut, "cut a2");
    await cut.calls("make test");
    await held(w, cut.sid);
    lineA.partition();
    lineB.partition();
    const from = Date.now();
    await step("three messages on each side while both are away", "D-1100: a hub that is away holds nobody back", async () => {
      for (const n of [2, 3, 4]) await Promise.all([goes(claude, `nine a${n}`), goes(claudeB, `nine b${n}`), goes(codex, `codex nine a${n}`), goes(codexB, `codex nine b${n}`)]);
    });
    await reconnects(lineB, b, () => lineB.heal());
    await cut.calls("make lint");
    await sleep(LEASE_OVER_MS - (Date.now() - from));
    await step("a message on the other computer is held back once", "agents.md §4.4", async () => {
      const onB = await w.opensClaude(b, "cut", cut.sid);
      expect(await goesThrough(onB, "cut b1")).toBe(behind(A, cut.sid));
      await onB.exit();
    });
    await reconnects(lineA, a, () => lineA.heal());
    await cut.calls("make build");
    await cut.ends(heard("cut a2"));
    const nine = (who: string) => [talk(`${who}nine a1`, ...[2, 3, 4].map((n) => `${who}nine a${n}`)), talk(`${who}nine a1`, ...[2, 3, 4].map((n) => `${who}nine b${n}`))];
    const two = [talk("cut a1", "cut a2"), talk("cut a1", "cut b1")];
    await Promise.all([
      calm(w, "claude", { folder: "cut", firsts: ["cut a1"], words: two.flat(), sessions: two, open: [cut] }),
      calm(w, "claude", { folder: "nine", firsts: ["nine a1"], words: nine("").flat(), sessions: nine(""), open: [claude, claudeB] }),
      calm(w, "codex", { folder: "nine", firsts: ["codex nine a1"], words: nine("codex ").flat(), sessions: nine("codex "), open: [codex, codexB] }),
    ]);
  }, 500_000);

  it("the hub dies before its answer to a prompt, in a reply, in an upload, and before the release", async () => {
    const w = world();
    const { a, b, lineA } = w;
    const { router, phone } = w.s;
    const [asks, runs, uploads, released] = await Promise.all([begunClaude(w, "hub", "asks a1"), begunClaude(w, "hub", "runs a1"), begunClaude(w, "hub", "uploads a1"), begunClaude(w, "hub", "released a1")]);
    const back = async (): Promise<void> => {
      await router.start();
      await Promise.all([a.waitConnected(), b.waitConnected()]);
    };
    await step("after a prompt, before the answer about the lease, for longer than a lease", "D-1098, D-1099", async () => {
      await begins(runs, "runs a2");
      await runs.calls("make test");
      lineA.drop("down"); // the hub hears the question, and its answer is lost
      const asked = asks.begins("asks a2");
      await held(w, asks.sid);
      await router.kill();
      const from = Date.now();
      try {
        lineA.heal();
        expect(await asked, "a hub that is away holds nobody back").toBeNull();
        await asks.calls("make test");
        await asks.ends(heard("asks a2"));
        await runs.calls("make lint");
        await sleep(LEASE_OVER_MS - (Date.now() - from));
      } finally {
        await back();
      }
      await runs.calls("make build");
      await runs.ends(heard("runs a2"));
    });
    const long = `the long answer ${randomBytes(300_000).toString("base64")}`;
    await step("while a conversation goes up", "state.md §7", async () => {
      const upBytes = (): number => lineA.links().reduce((n, l) => n + l.bytes.up, 0);
      await begins(uploads, "uploads a2");
      await rests(a, runs.sid);
      const before = upBytes();
      lineA.slow(60_000, "up");
      await uploads.ends(long);
      await waitFor("a part of it is on its way", (seen) => {
        seen.value = upBytes() - before;
        return upBytes() - before > 100_000 ? true : undefined;
      }, { timeoutMs: SYNC_MS, intervalMs: 50 });
      await router.kill();
      try {
        lineA.heal();
        await sleep(HUB_AWAY_MS);
      } finally {
        await back();
      }
    });
    await step("after an upload, before the release", "terminalRestMs", async () => {
      await goes(released, "released a2");
      await waitFor("the hub has the reply", async () => ((await hubConversations(phone, a, "claude")).some((c) => c.sid === released.sid && c.said.includes(heard("released a2"))) ? true : undefined), { timeoutMs: SYNC_MS, intervalMs: 100 });
      expect((await a.control.status()).leases.map((l) => l.sessionId), "the lease is not back yet").toContain(released.sid);
      await router.kill();
      try {
        await sleep(HUB_AWAY_MS);
      } finally {
        await back();
      }
    });
    const one = (t: TypedClaude, first: string, ...said: string[]) => calm(w, "claude", { folder: "hub", firsts: [first], words: said, sessions: [said], open: [t] });
    await Promise.all([
      one(asks, "asks a1", ...talk("asks a1", "asks a2")),
      one(runs, "runs a1", ...talk("runs a1", "runs a2")),
      one(uploads, "uploads a1", ...talk("uploads a1"), "uploads a2", long),
      one(released, "released a1", ...talk("released a1", "released a2")),
    ]);
  }, 600_000);

  it("a third computer joins while a reply runs, and has all of it once it rests", async () => {
    const w = world();
    const t = await begunClaude(w, "third", "third a1");
    await begins(t, "third a2");
    await t.calls("make test");
    const third = w.s.newComputer("e2e-third-computer", { routerUrl: w.s.router.url });
    const { run } = await joinPlain(w.s, third);
    await run.ok();
    await third.waitConnected();
    await waitFor("the third computer has what was said before", () => (conversations("claude", third).some((c) => c.sid === t.sid) ? true : undefined), { timeoutMs: SYNC_MS });
    await t.calls("make lint");
    await t.ends(heard("third a2"));
    w.computers.push(third);
    await calm(w, "claude", { folder: "third", firsts: ["third a1"], words: talk("third a1", "third a2"), sessions: [talk("third a1", "third a2")], open: [t] });
  }, 400_000);
});

describe.skipIf(gate.binaries === null)("typed conversations: power, a daemon and the lid", () => {
  const world = useTypedWorld(env, gate.binaries, ["power", "daemon", "lid", "slash"]);

  it("a computer loses its power in a reply and right after one, and comes back while the other one answers", async () => {
    const w = world();
    const { a, b } = w;
    const [reply, after, codexReply, codexAfter] = await Promise.all([
      begunClaude(w, "power", "reply a1"),
      begunClaude(w, "power", "after a1"),
      begun(w, "codex", "power", "codex reply a1") as Promise<TypedCodex>,
      begun(w, "codex", "power", "codex after a1"),
    ]);
    await begins(reply, "reply a2");
    await reply.calls("make test");
    await codexReply.leaves();
    await goes(codexAfter, "codex after a2");
    await goes(after, "after a2");
    await powerCut(a, reply, after, codexReply, codexAfter);
    const onB = await Promise.all([w.opensClaude(b, "power", reply.sid), w.opensClaude(b, "power", after.sid)]);
    const codexOnB = await Promise.all([w.opens("codex", b, "power", codexReply.sid), w.opens("codex", b, "power", codexAfter.sid)]);
    await Promise.all([goesThrough(onB[0], "reply b1"), goesThrough(onB[1], "after b1"), goes(codexOnB[0], "codex reply b1"), goes(codexOnB[1], "codex after b1")]);
    await Promise.all([begins(onB[0], "reply b2"), begins(onB[1], "after b2")]);
    await a.start();
    await Promise.all(onB.map((t) => t.calls("make test")));
    await Promise.all([goes(codexOnB[0], "codex reply b2"), goes(codexOnB[1], "codex after b2")]);
    await rests(a, reply.sid);
    await Promise.all([onB[0].ends(heard("reply b2")), onB[1].ends(heard("after b2"))]);
    // One session or two: that hangs on how much of the last reply was up when the power went.
    await Promise.all([
      calm(w, "claude", { folder: "power", firsts: ["reply a1"], words: [...talk("reply a1"), "reply a2", ...talk("reply b1", "reply b2")], open: [onB[0]] }),
      calm(w, "claude", { folder: "power", firsts: ["after a1"], words: talk("after a1", "after a2", "after b1", "after b2"), open: [onB[1]] }),
      calm(w, "codex", { folder: "power", firsts: ["codex reply a1"], words: [...talk("codex reply a1"), "leave open", ...talk("codex reply b1", "codex reply b2")], open: [codexOnB[0]] }),
      calm(w, "codex", { folder: "power", firsts: ["codex after a1"], words: talk("codex after a1", "codex after a2", "codex after b1", "codex after b2"), open: [codexOnB[1]] }),
    ]);
  }, 500_000);

  it("only the daemon dies, in a reply and at rest, while the person goes on in the same window", async () => {
    const w = world();
    const { a } = w;
    const t = await begunClaude(w, "daemon", "daemon a1");
    await begins(t, "daemon a2");
    await daemonDies(a);
    await t.calls("make test");
    await t.ends(heard("daemon a2"));
    await goes(t, "daemon a3"); // nobody is there to ask
    await a.start();
    await goes(t, "daemon a4");
    await daemonDies(a);
    a.launch();
    await goes(t, "daemon a5"); // it is just starting
    await a.waitConnected();
    await goes(t, "daemon a6");
    const said = talk("daemon a1", "daemon a2", "daemon a3", "daemon a4", "daemon a5", "daemon a6");
    await calm(w, "claude", { folder: "daemon", firsts: ["daemon a1"], words: said, sessions: [said], open: [t] });
  }, 400_000);

  it("the lid closes for longer than a lease in a reply that edits files, whoever wakes up first", async () => {
    const w = world();
    const { a, b } = w;
    const t = await begunClaude(w, "lid", "lid a1");
    const edits = (name: string, text: string): void => writeFileSync(join(a.spacePath, "lid", name), text);
    const said = ["lid a1"];
    for (const [first, awake] of [["daemon", "windows"], ["windows", "daemon"]] as const) {
      const text = `lid a${said.length + 1}, the ${first} sleep first`;
      await begins(t, text);
      await t.calls("edit both.txt");
      edits("both.txt", `before the lid, ${first}\n`);
      await t.calls(`edit ${first}.txt`);
      edits(`${first}.txt`, "before the lid\n");
      await held(w, t.sid);
      const opens = lid(a, first, t);
      await sleep(LEASE_OVER_MS);
      opens(awake);
      await t.calls("edit both.txt again");
      edits("both.txt", `after the lid, ${first}\n`);
      await t.calls(`edit woke-${awake}.txt`);
      edits(`woke-${awake}.txt`, "after the lid\n");
      await t.ends(heard(text));
      said.push(text);
      await rests(a, t.sid);
    }
    await calm(w, "claude", { folder: "lid", firsts: ["lid a1"], words: talk(...said), sessions: [talk(...said)], open: [t] });
    const files = (root: string): Record<string, string> => Object.fromEntries(readdirSync(join(root, "lid")).sort().map((f) => [f, readFileSync(join(root, "lid", f), "utf8")]));
    const want = { "README.md": "# lid\n", "both.txt": "after the lid, windows\n", "daemon.txt": "before the lid\n", "windows.txt": "before the lid\n", "woke-daemon.txt": "after the lid\n", "woke-windows.txt": "after the lid\n" };
    await waitFor("the edits on the other computer", (seen) => {
      seen.value = files(b.spacePath);
      return JSON.stringify(seen.value) === JSON.stringify(want) ? true : undefined;
    }, { timeoutMs: SYNC_MS });
    expect(files(a.spacePath), "no conflict copy").toEqual(want);
  }, 600_000);

  it("`/clear` and `/compact` right before somebody goes on at the other computer", async () => {
    const w = world();
    const [compacts, clears] = await Promise.all([begunClaude(w, "slash", "compact a1"), begunClaude(w, "slash", "clear a1")]);
    const cleared = clears.sid;
    const onB = await Promise.all([w.opensClaude(w.b, "slash", compacts.sid), w.opensClaude(w.b, "slash", cleared)]);
    await compacts.compacts("What was said in the first part.");
    await clears.clears();
    await Promise.all([goesThrough(onB[0], "compact b1"), goesThrough(onB[1], "clear b1"), goes(clears, "new a1")]);
    expect(clears.sid).not.toBe(cleared);
    await Promise.all([
      calm(w, "claude", { folder: "slash", firsts: ["compact a1"], words: talk("compact a1", "compact b1"), open: [compacts, onB[0]] }),
      calm(w, "claude", { folder: "slash", firsts: ["clear a1"], words: talk("clear a1", "clear b1"), sessions: [talk("clear a1", "clear b1")], open: [onB[1]] }),
      calm(w, "claude", { folder: "slash", firsts: ["new a1"], words: talk("new a1"), sessions: [talk("new a1")], open: [clears] }),
    ]);
    const left = conversations("claude", w.a).filter((c) => c.said[0] === "compact a1");
    expect(left.length, "no second session").toBe(1);
  }, 300_000);
});

describe.skipIf(gate.binaries === null)("typed conversations: kills while it writes", () => {
  const world = useTypedWorld(env, gate.binaries, ["comes", "splits"]);

  it("a daemon is killed twenty times while it makes second sessions, and each is made once", async () => {
    console.info(`[e2e] LUNAFOLD_CHAOS_SEED=${SEED}`);
    const w = world();
    const { a, b } = w;
    const firsts = Array.from({ length: KILLS }, (_, i) => `splits${i} a1`);
    const sids = await inFives(firsts, async (first) => {
      const t = await begunClaude(w, "splits", first);
      await t.exit();
      await rests(a, t.sid);
      return t.sid;
    });
    await daemonDies(a);
    // Both go on while the daemon of the first computer is not there.
    await inFives(sids, async (sid, i) => {
      const [onA, onB] = await Promise.all([w.opensClaude(a, "splits", sid), w.opensClaude(b, "splits", sid)]);
      await Promise.all([goesThrough(onA, `splits${i} a2`), goesThrough(onB, `splits${i} b1`)]);
      await Promise.all([onA.exit(), onB.exit()]);
    });
    const two = firsts.map((first, i) => [talk(first, `splits${i} a2`), talk(first, `splits${i} b1`)]);
    await waitFor("the hub has the words of the second computer", async () => {
      const all = (await hubConversations(w.s.phone, b, "claude")).map((c) => JSON.stringify(c.said));
      return two.every(([, there]) => all.includes(JSON.stringify(there))) ? true : undefined;
    }, { timeoutMs: SYNC_MS });

    /** first text → the ids of the sessions that ever had the words of this computer beside the old one. */
    const made = new Map(sids.map((old, i) => [firsts[i]!, { old, ids: new Set<string>() }]));
    const look = (): number => {
      let n = 0;
      for (const c of conversations("claude", a)) {
        const m = made.get(c.said[0] ?? "");
        if (m === undefined || c.sid === m.old) continue;
        n++;
        m.ids.add(c.sid);
      }
      return n;
    };
    const files = (): string => JSON.stringify(conversations("claude", a).map((c) => [c.sid, c.raw.length]).sort());
    let early = 0;
    for (let n = 1; n <= KILLS; n++) {
      const before = files();
      a.launch();
      if (look() < firsts.length) await waitFor("it has begun", () => (files() !== before ? true : undefined), { timeoutMs: SYNC_MS, intervalMs: 1 });
      await sleep(random() * 30);
      await daemonDies(a);
      if (look() < firsts.length) early++;
    }
    console.info(`[e2e] ${early} of ${KILLS} kills came before every second session was made`);
    await a.start();
    await calm(w, "claude", { folder: "splits", firsts, words: two.flat(2), sessions: two.flat() });
    look();
    expect([...made.values()].map((m) => m.ids.size), "each second session has one id").toEqual(firsts.map(() => 1));
    expect(early, "kills that came before every second session was made").toBeGreaterThanOrEqual(KILLS / 4);
  }, 600_000);

  // The last one: each look at the hub reads its long conversation again.
  it("the other computer's daemon is killed twenty times while a conversation comes, and ten times in the write itself", async () => {
    console.info(`[e2e] LUNAFOLD_CHAOS_SEED=${SEED}`);
    const w = world();
    const { b, lineB } = w;
    const t = await begunClaude(w, "comes", "comes a1");
    const file = sessionFiles("claude", b).get(t.sid)!;
    const said = talk("comes a1");
    const more = async (n: number): Promise<void> => {
      const [text, reply] = [`comes ${n}`, `${n} ${randomBytes(75_000).toString("base64")}`];
      await begins(t, text);
      await t.ends(reply);
      said.push(text, reply);
    };
    const down = (): number => lineB.links().reduce((sum, l) => sum + l.bytes.down, 0);
    let early = 0;
    let had = said.length; // the texts that the file held after the kill before
    lineB.slow(1_000_000, "down");
    for (let n = 1; n <= KILLS; n++) {
      const before = down();
      await more(n);
      await waitFor("the new words are on their way", () => (down() - before > 20_000 ? true : undefined), { timeoutMs: SYNC_MS, intervalMs: 5 });
      await sleep(random() * 600);
      await daemonDies(b);
      // Read as `claude --resume` reads it: this throws at half a line.
      const has = conversations("claude", b).find((c) => c.sid === t.sid)?.said ?? [];
      expect(has, `kill ${n}: a whole conversation, as it was at some moment`).toEqual(said.slice(0, has.length));
      expect(has.length, `kill ${n}: nothing that was there is gone`).toBeGreaterThanOrEqual(had);
      had = has.length;
      if (has.length < said.length) early++;
      b.launch();
    }
    console.info(`[e2e] ${early} of ${KILLS} kills came before the words were there`);
    expect(early, "kills that came before the words were there").toBeGreaterThanOrEqual(KILLS / 4);

    // New lines go behind the old ones in place (state.md §15.4), so a kill in just that moment can leave a part of them. The
    // next start of the daemon, which the system does at once, makes the file whole again. Until then every line before is whole.
    lineB.heal();
    /** The whole lines there, and whether a part of one stands behind them. */
    const there = (): { whole: string[]; part: boolean } => {
      const raw = readFileSync(file, "utf8");
      return { whole: saidIn(raw.slice(0, raw.lastIndexOf("\n") + 1)), part: !raw.endsWith("\n") };
    };
    const healed = async (): Promise<void> => {
      await b.waitConnected();
      await waitFor("the next start has made the file whole", () => {
        const { whole, part } = there();
        return !part && JSON.stringify(whole) === JSON.stringify(said) ? true : undefined;
      }, { timeoutMs: SYNC_MS });
    };
    let torn = 0;
    for (let n = KILLS + 1; n <= KILLS + AIMED; n++) {
      await healed();
      const grown = grows(file, () => b.daemon!.killGroup("SIGKILL"));
      await more(n);
      expect(await grown, `kill ${n}: the file grew`).toBe(true);
      await daemonDies(b);
      const { whole, part } = there();
      expect(whole, `kill ${n}: every line but the last one is whole`).toEqual(said.slice(0, whole.length));
      expect(whole.length, `kill ${n}: all that was there before this message still is`).toBeGreaterThanOrEqual(said.length - 2);
      if (part) torn++;
      b.launch();
    }
    await healed();
    console.info(`[e2e] ${torn} of ${AIMED} kills in the write left a part of a line until the next start`);
    await calm(w, "claude", { folder: "comes", firsts: ["comes a1"], words: said, sessions: [said], open: [t] });
  }, 600_000);
});
