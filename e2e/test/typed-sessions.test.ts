// A session that a person types in Claude Code or Codex goes on at another computer (state.md §13.4 and §13.9, agents.md
// §4.1, §4.4 and §8.5, modes.md §5.5 to §6; D-1095 to D-1109). The real hub, no server, two real daemons whose linked
// folders have different paths, and Lunafold runs no sessions of its own. While a reply runs the session is that
// computer's, else it is whoever types next; two copies that both went on become two sessions. After each scenario the
// texts are read in both homes and in the hub: each one is there, once, and no agent of ours was started.
import { execFileSync } from "node:child_process";
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { afterAll, afterEach, beforeAll, describe, expect, it } from "vitest";
import { startProxy, type FaultProxy } from "../chaos/lib/proxy.ts";
import type { Laptop } from "../src/instances.ts";
import { harnessEnv, port } from "../src/paths.ts";
import { sha256, step } from "../src/scenario.ts";
import { LAPTOP_NAME, startStack } from "../src/stack.ts";
import { codexHome, conversations, heard, hubConversations, hubFiles, open, sessionFiles, TypedClaude, TypedCodex, type Conversation, type Kind, type Typed } from "../src/typed.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const [A, B] = [LAPTOP_NAME, "e2e-other-computer"];
/** Codex's own background server keeps a session for up to a minute after its terminal closed, and a new file is looked for in rounds. */
const SYNC_MS = 120_000;
const CODEX_SERVER_MS = 45_000;
/** A session that should not be there would have come by then. */
const SETTLE_MS = 4_000;
/** A lease that nobody renews is over after leaseTtlMs (60 s), and the hub looks at it in rounds. */
const LEASE_OVER_MS = 80_000;
const LID_MS = 90_000;
const HUB_AWAY_MS = 75_000;
/** hookPromptMs, and a busy machine. */
const PROMPT_MS = 12_000;
/** A window that was closed by force, or a line that is good again, holds nobody up for longer. */
const FREE_MS = 15_000;
/** One folder of the linked folder for each scenario, so that each has its own sessions. */
const FOLDERS = ["back", "old", "off", "away", "bare", "both", "look", "flush", "lid", "rest", "keys", "kill", "line", "tool", "mute", "moment", "cut"];
const KINDS: Kind[] = ["claude", "codex"];

const running = (name: string, sid: string): string => `Lunafold: ${name} is still answering in this session, or waits for your answer there. When it is done, close the session here and open it again: claude --resume ${sid}. To go on here now, send your message again.`;
const behind = (name: string, sid: string): string => `Lunafold: the newest messages of this session are still on ${name}. They come by themselves once it is on and online. Then close the session here and open it again: claude --resume ${sid}. To go on without them, send your message again.`;
const old = (name: string, sid: string): string => `Lunafold: this session has newer messages from ${name}. Close it here and open it again: claude --resume ${sid}. To go on without them, send your message again.`;

/** Those messages, each with its reply. */
const talk = (...texts: string[]): string[] => texts.flatMap((t) => [t, heard(t)]);

if (gate.binaries === null) {
  it.skip(`typed sessions wait for: ${gate.missing.join("; ")}`, () => {});
}

describe.skipIf(gate.binaries === null)("a session that somebody types goes on at another computer", () => {
  mkdirSync(env.stateDir, { recursive: true });
  const own = mkdtempSync(join(env.stateDir, "typed-"));
  const codexCalls = join(own, "codex-calls");
  writeFileSync(codexCalls, "");
  afterAll(() => rmSync(own, { recursive: true, force: true }));

  /** The first computer's line to the hub. */
  let line!: FaultProxy;
  const stack = useStack(async () => {
    line = await startProxy({ port: port(env.portBase, "line"), targetPort: env.portBase });
    return startStack({
      env,
      binaries: gate.binaries,
      sessions: "off",
      laptopFolder: "dev",
      laptopRoom: true,
      laptopRouterUrl: line.httpsUrl(),
      routerVars: { LUNAFOLD_MACHINE_PROVIDER: "none" },
    });
  });
  afterAll(() => line.close());
  let a!: Laptop;
  let b!: Laptop;

  beforeAll(async () => {
    const s = stack();
    if (s.laptop === null || s.stubs === null) throw new Error("the stack has no computer");
    a = s.laptop;
    // Codex comes on this computer while the daemon is not there. The stand-in only knows its version, and notes each call.
    await a.stop();
    const codex = join(s.stubs.binDir, "codex");
    writeFileSync(codex, `#!/bin/sh\necho "$*" >> '${codexCalls}'\n[ "$*" = --version ] && echo "codex-cli 0.180.0" && exit 0\nexit 3\n`);
    chmodSync(codex, 0o755);
    mkdirSync(codexHome(a), { recursive: true, mode: 0o700 });
    for (const f of FOLDERS) {
      mkdirSync(join(a.spacePath, f), { recursive: true });
      writeFileSync(join(a.spacePath, f, "README.md"), `# ${f}\n`);
    }
    // The other computer's folder is somewhere else, and Codex was used there before.
    b = await s.addLaptop(B, { folder: "work/code" });
    await b.stop();
    mkdirSync(codexHome(b), { recursive: true, mode: 0o700 });
    await b.start(); // else it finds Codex at its next look (agentScanMs)
    await a.start(); // and at its welcome it learns the name of the new one
    await waitFor("the folders on the other computer", () => (FOLDERS.every((f) => existsSync(join(b.spacePath, f, "README.md"))) ? true : undefined), { timeoutMs: SYNC_MS });
    expect([a, b].map((l) => l.env().LUNAFOLD_SESSIONS), "our own sessions are off").toEqual([undefined, undefined]);
    expect(await s.phone.status(), "at the hub too").not.toHaveProperty("agentSessions");
    expect(a.spacePath.slice(a.home.length)).not.toBe(b.spacePath.slice(b.home.length));
  }, 240_000);

  const opened: Typed[] = [];
  const opens = async (kind: Kind, l: Laptop, folder: string, sid?: string): Promise<TypedClaude | TypedCodex> => {
    const t = await open(kind, l, folder, sid);
    opened.push(t);
    return t;
  };
  const opensClaude = async (l: Laptop, folder: string, sid?: string, o?: { hooks?: boolean }): Promise<TypedClaude> => {
    const t = await TypedClaude.open(l, folder, sid, o);
    opened.push(t);
    return t;
  };
  afterEach(async () => {
    line.heal();
    for (const t of opened.splice(0)) t.kill();
    if (a.daemon?.running !== true) await a.start(); // a scenario that failed while it was off
    const { agentStarts } = stack();
    expect(existsSync(agentStarts) ? readFileSync(agentStarts, "utf8") : "", "no agent of ours ran").toBe("");
  });

  /** The session `sid` on that computer has those texts, all of them and no other. Says how long that took. */
  const knows = async (kind: Kind, l: Laptop, sid: string, said: string[]): Promise<number> => {
    const from = Date.now();
    await waitFor(`${l.o.deviceName} knows ${JSON.stringify(said)}`, (seen) => {
      const got = conversations(kind, l).find((c) => c.sid === sid)?.said;
      seen.value = got;
      return JSON.stringify(got) === JSON.stringify(said) ? true : undefined;
    }, { timeoutMs: SYNC_MS });
    return Date.now() - from;
  };
  const hubKnows = (kind: Kind, sid: string, said: string[]): Promise<true> =>
    waitFor(`the hub knows ${JSON.stringify(said)}`, async (seen) => {
      const got = (await hubConversations(stack().phone, a, kind)).find((c) => c.sid === sid)?.said;
      seen.value = got;
      return JSON.stringify(got) === JSON.stringify(said) ? true : undefined;
    }, { timeoutMs: SYNC_MS });

  /** The reply there rests, and its lease is back (terminalRestMs). A person needs that long to walk to the other computer. */
  const rests = (l: Laptop, sid: string): Promise<true> =>
    waitFor(`${l.o.deviceName} gave the session back`, async () => ((await l.control.status()).leases.some((x) => x.sessionId === sid) ? undefined : true), { timeoutMs: SYNC_MS });

  /** All sessions that begin with `first` are these, on both computers and in the hub, and nothing comes after them. */
  const everywhere = async (kind: Kind, first: string, want: string[][]): Promise<Conversation[]> => {
    const of = (cs: Conversation[]): string => JSON.stringify(cs.filter((c) => c.said[0] === first).map((c) => JSON.stringify(c.said)).sort());
    const wanted = JSON.stringify(want.map((w) => JSON.stringify(w)).sort());
    const look = async (): Promise<Record<string, string>> => ({
      [A]: of(conversations(kind, a)),
      [B]: of(conversations(kind, b)),
      hub: of(await hubConversations(stack().phone, a, kind)),
    });
    await waitFor(`everywhere ${wanted}`, async (seen) => {
      const got = await look();
      seen.value = got;
      return Object.values(got).every((g) => g === wanted) ? true : undefined;
    }, { timeoutMs: SYNC_MS, intervalMs: 500 });
    await sleep(SETTLE_MS);
    expect(await look(), "nothing comes after that").toEqual({ [A]: wanted, [B]: wanted, hub: wanted });
    for (const [l, other] of [[a, b], [b, a]] as const) {
      for (const c of conversations(kind, l).filter((x) => x.said[0] === first)) {
        expect(c.raw, `a session on ${l.o.deviceName} names its own folder`).toContain(l.spacePath);
        expect(c.raw, "and not the other computer's").not.toContain(other.spacePath);
      }
    }
    return conversations(kind, b).filter((c) => c.said[0] === first);
  };

  /** A message that has to go through, and soon. */
  const goes = async (t: Typed, text: string): Promise<void> => {
    const from = Date.now();
    expect(await t.says(text), `"${text}" goes through`).toBeNull();
    expect(Date.now() - from, `"${text}" goes through soon`).toBeLessThan(PROMPT_MS);
  };

  /** The same message once more after it was held back. A program can repeat one within a second, a person cannot. */
  const goesAgain = async (t: Typed, text: string): Promise<void> => {
    await sleep(1_500);
    await goes(t, text);
  };

  /** Until it goes through, for one that met a reply: once that is done the reason is another one, and is said too. */
  const goesInTheEnd = async (t: Typed, text: string): Promise<void> => {
    await sleep(1_500);
    if ((await t.says(text)) !== null) await goesAgain(t, text);
  };

  describe.each(KINDS)("%s", (kind) => {
    /** A session with one message on the first computer, which stays open, and the other computer has it. */
    const begun = async (folder: string): Promise<{ t: TypedClaude | TypedCodex; first: string; sid: string }> => {
      const t = await opens(kind, a, folder);
      const first = `${folder} a1`;
      await goes(t, first);
      console.info(`[e2e] ${kind}: "${first}" is known on the other computer after ${await knows(kind, b, t.sid, talk(first))} ms`);
      await rests(a, t.sid);
      return { t, first, sid: t.sid };
    };

    it("is known there, goes on there while it stays open here, and comes back", async () => {
      const { t: onA, first, sid } = await begun("back");
      const onB = await opens(kind, b, "back", sid);
      expect(onB.known).toEqual(talk(first));
      await goes(onB, "back b1");
      await hubKnows(kind, sid, talk(first, "back b1"));
      await sleep(SETTLE_MS);
      await knows(kind, a, sid, talk(first)); // an open file is never replaced
      await onA.exit(CODEX_SERVER_MS);
      console.info(`[e2e] ${kind}: here again ${await knows(kind, a, sid, talk(first, "back b1"))} ms after it was closed`);
      await onB.exit();
      await rests(b, sid);
      const again = await opens(kind, a, "back", sid);
      expect(again.known).toEqual(talk(first, "back b1"));
      await goes(again, "back a2");
      await again.exit();
      await everywhere(kind, first, [talk(first, "back b1", "back a2")]);
    }, 400_000);

    it("becomes two sessions when the old window goes on as well", async () => {
      const { t: onA, first, sid } = await begun("old");
      const onB = await opens(kind, b, "old", sid);
      await goes(onB, "old b1");
      await hubKnows(kind, sid, talk(first, "old b1"));
      await rests(b, sid);
      if (kind === "claude") expect(await onA.says("old a2"), "the old window says so").toBe(old(B, sid));
      await goesAgain(onA, "old a2");
      await goes(onA, "old a3"); // and it is not held back any more
      await onA.exit();
      await onB.exit();
      const two = await everywhere(kind, first, [talk(first, "old b1"), talk(first, "old a2", "old a3")]);
      if (kind === "claude") {
        const titles = two.map((c) => c.raw.split("\n").filter((l) => l.includes('"custom-title"')).map((l) => (JSON.parse(l) as { customTitle: string }).customTitle));
        expect(titles.flat(), "one of them has the name of the computer").toEqual([expect.stringMatching(new RegExp(`\\(${A}\\)$`))]);
      }
      for (const l of [a, b]) {
        for (const c of two) {
          const t = await opens(kind, l, "old", c.sid);
          expect(t.known, "it opens").toEqual(c.said);
          await t.exit();
        }
      }
      await everywhere(kind, first, two.map((c) => c.said));
    }, 400_000);

    it("loses no word of a computer that went off before it could send them", async () => {
      const { t: onA, first, sid } = await begun("off");
      if (onA instanceof TypedClaude) {
        expect(await onA.begins("off a2")).toBeNull();
        a.daemon!.killGroup("SIGKILL");
        await onA.ends(heard("off a2"));
      } else {
        a.daemon!.killGroup("SIGKILL");
        await onA.says("off a2");
      }
      onA.kill();
      const onB = await opens(kind, b, "off", sid);
      // The hub still takes the reply for a running one, or says that a part of it is missing.
      if (kind === "claude") expect([running(A, sid), behind(A, sid)]).toContain(await onB.says("off b1"));
      await goesAgain(onB, "off b1");
      await onB.exit();
      await a.start();
      await everywhere(kind, first, [talk(first, "off a2"), talk(first, "off b1")]);
    }, 400_000);

    it("goes on at both while the hub is away", async () => {
      const { t: onA, first, sid } = await begun("away");
      const onB = await opens(kind, b, "away", sid);
      await stack().router.kill();
      const from = Date.now();
      try {
        await Promise.all([goes(onA, "away a2"), goes(onB, "away b2")]);
        await sleep(HUB_AWAY_MS - 15_000);
        await Promise.all([goes(onA, "away a3"), goes(onB, "away b3")]);
        await sleep(Math.max(0, HUB_AWAY_MS - (Date.now() - from)));
      } finally {
        await stack().router.start();
      }
      await Promise.all([a.waitConnected(), b.waitConnected()]);
      await onA.exit();
      await onB.exit();
      await everywhere(kind, first, [talk(first, "away a2", "away a3"), talk(first, "away b2", "away b3")]);
    }, 500_000);

    it("becomes two sessions when both type in the same second", async () => {
      const { t: onA, first, sid } = await begun("both");
      const onB = await opens(kind, b, "both", sid);
      const held = await Promise.all([onA.says("both a2"), onB.says("both b2")]);
      expect(held.filter((h) => h !== null).length, `one of them goes through: ${JSON.stringify(held)}`).toBeLessThan(2);
      if (held[0] !== null) await goesInTheEnd(onA, "both a2");
      if (held[1] !== null) await goesInTheEnd(onB, "both b2");
      await onA.exit();
      await onB.exit();
      await everywhere(kind, first, [talk(first, "both a2"), talk(first, "both b2")]);
    }, 400_000);

    it("stays one session when somebody only looks at it on the other computer", async () => {
      const { t: onA, first, sid } = await begun("look");
      for (let i = 0; i < 10; i++) {
        const onB = await opens(kind, b, "look", sid);
        if (onB instanceof TypedClaude) onB.note();
        await onB.exit();
      }
      await sleep(SETTLE_MS); // what only an agent wrote goes up too
      await goes(onA, "look a2");
      await onA.exit();
      await everywhere(kind, first, [talk(first, "look a2")]);
      await rests(a, sid);
      const onB = await opens(kind, b, "look", sid);
      await goes(onB, "look b1");
      await onB.exit();
      await everywhere(kind, first, [talk(first, "look a2", "look b1")]);
    }, 400_000);

    it("takes no value of an environment file along, also not one of a project that was cloned a moment ago", async () => {
      const value = `lf-test-${kind}-${"4f9a1c7be2d8".repeat(3)}`;
      const project = join(a.spacePath, `new-${kind}`);
      execFileSync("git", ["init", "--quiet", project], { env: { PATH: "/usr/bin:/bin", HOME: own } });
      writeFileSync(join(project, ".env"), `SERVICE_TOKEN=${value}\n`);
      const t = await opens(kind, a, "keys");
      await goes(t, `keys a1 ${value}`);
      await t.exit();
      await waitFor("the session is on the other computer", () => (sessionFiles(kind, b).has(t.sid) ? true : undefined), { timeoutMs: SYNC_MS });
      expect(readFileSync(sessionFiles(kind, b).get(t.sid)!, "utf8")).toContain("keys a1 ");
      const there = await hubFiles(stack().phone, a, kind, "");
      for (const f of there) expect(f.text.includes(value), f.path).toBe(false);
      const mark = `keys a1 @@LF_SECRET:${sha256(Buffer.from(value)).slice(0, 8)}@@`;
      expect(there.some((f) => f.text.includes(mark)), "the hub has a mark in its place").toBe(true);
      // The other computer puts it back only once it has the value itself, from the environment file that came sealed (state.md §15.1).
      if (conversations(kind, b).some((c) => c.raw.includes(value))) {
        const env = join(b.spacePath, `new-${kind}`, ".env");
        await waitFor("the other computer has the value itself", () => (existsSync(env) && readFileSync(env, "utf8").includes(value) ? true : undefined), { timeoutMs: SYNC_MS });
      }
    }, 300_000);
  });

  it("goes on without hooks", async () => {
    const onA = await opensClaude(a, "bare", undefined, { hooks: false });
    await goes(onA, "bare a1");
    await knows("claude", b, onA.sid, talk("bare a1"));
    const onB = await opensClaude(b, "bare", onA.sid, { hooks: false });
    await goes(onB, "bare b1");
    await hubKnows("claude", onA.sid, talk("bare a1", "bare b1"));
    await goes(onA, "bare a2");
    await onA.exit();
    await onB.exit();
    await everywhere("claude", "bare a1", [talk("bare a1", "bare b1"), talk("bare a1", "bare a2")]);
  }, 400_000);

  /**
   * A person goes on there and does what the texts say first: he closes the session and opens it again, until his message
   * goes through. Says what that window knew before.
   */
  const goesOn = async (l: Laptop, folder: string, sid: string, text: string, from: number): Promise<string[]> => {
    for (;;) {
      const t = await opensClaude(l, folder, sid);
      const knew = [...t.known];
      const held = await t.says(text);
      await t.exit();
      if (held === null) {
        expect(Date.now() - from, `"${text}" went through soon`).toBeLessThan(FREE_MS);
        return knew;
      }
      expect([running(A, sid), old(A, sid)]).toContain(held);
      expect(Date.now() - from, `"${text}" is still held back: ${held}`).toBeLessThan(FREE_MS);
      await sleep(1_000);
    }
  };

  it("goes on there at once when its window was closed by force, at rest or in a reply", async () => {
    const [rest, cut] = [await opensClaude(a, "kill"), await opensClaude(a, "kill")];
    for (const [t, first] of [[rest, "kill1 a1"], [cut, "kill2 a1"]] as const) {
      await goes(t, first);
      await knows("claude", b, t.sid, talk(first));
    }
    await rests(a, rest.sid);
    expect(await cut.begins("kill2 a2")).toBeNull();
    await cut.calls("make test");
    rest.kill();
    cut.kill();
    const from = Date.now();
    const onB = await opensClaude(b, "kill", rest.sid);
    await goes(onB, "kill1 b1");
    await onB.exit();
    expect(await goesOn(b, "kill", cut.sid, "kill2 b1", from), "the message without an answer is there").toEqual([...talk("kill2 a1"), "kill2 a2"]);
    await everywhere("claude", "kill1 a1", [talk("kill1 a1", "kill1 b1")]);
    await everywhere("claude", "kill2 a1", [[...talk("kill2 a1"), "kill2 a2", ...talk("kill2 b1")]]);
  }, 200_000);

  it("comes to the other computer by itself when the line hung as it began", async () => {
    const open: [string, TypedClaude][] = [];
    const faults: [string, () => void][] = [
      ["line1 a1", () => line.stall("down")], // the hub hears it, and its answer comes too late
      ["line2 a1", () => line.stall()],
      ["line3 a1", () => line.slow(300)],
    ];
    for (const [first, fault] of faults) {
      fault();
      const from = Date.now();
      const onA = await opensClaude(a, "line");
      await goes(onA, first);
      await sleep(3_000 - (Date.now() - from));
      line.heal();
      open.push([first, onA]);
    }
    const good = Date.now();
    for (const [first, onA] of open) await knows("claude", b, onA.sid, talk(first)); // nobody touches it here
    await sleep(FREE_MS - (Date.now() - good));
    for (const [first, onA] of open) {
      const onB = await opensClaude(b, "line", onA.sid);
      await goes(onB, `${first} b1`);
      await onB.exit();
      await onA.exit();
    }
    for (const [first] of open) await everywhere("claude", first, [talk(first, `${first} b1`)]);
  }, 200_000);

  it("lets the tool of a computer that slept go on, though somebody went on at the other one", async () => {
    const onA = await opensClaude(a, "tool");
    const { sid } = onA;
    await goes(onA, "tool a1");
    await knows("claude", b, sid, talk("tool a1"));
    const onB = await opensClaude(b, "tool", sid);
    await rests(a, sid); // so that the hub knows of the next reply before the lid closes
    expect(await onA.begins("tool a2")).toBeNull();
    await onA.calls("make test");
    lid("SIGSTOP", onA);
    try {
      expect([running(A, sid), behind(A, sid)]).toContain(await onB.says("tool b1"));
      await goesAgain(onB, "tool b1");
    } finally {
      lid("SIGCONT", onA);
    }
    await onA.calls("make lint"); // nothing stops it
    await onA.ends(heard("tool a2"));
    await onA.exit();
    await onB.exit();
    const two = await everywhere("claude", "tool a1", [talk("tool a1", "tool a2"), talk("tool a1", "tool b1")]);
    const tools = two.find((c) => c.said.includes("tool a2"))!.raw;
    expect(["make test", "make lint"].filter((x) => tools.includes(x)), "its tools are in the session, not only beside it").toEqual(["make test", "make lint"]);
  }, 200_000);

  it("keeps no tool waiting while the hub says nothing", async () => {
    const onA = await opensClaude(a, "mute");
    line.stall();
    expect(await onA.begins("mute a1")).toBeNull();
    const from = Date.now();
    for (let i = 0; i < 8; i++) await onA.calls(`echo ${i}`);
    const took = Date.now() - from;
    line.heal();
    await onA.ends(heard("mute a1"));
    expect(took, "eight tools").toBeLessThan(3_000);
    await onA.exit();
    await everywhere("claude", "mute a1", [talk("mute a1")]);
  }, 200_000);

  it("keeps every word when the other computer types in the moment after the window here closed", async () => {
    for (const ms of [0, 150, 600]) {
      const [first, last, next] = [`moment${ms} a1`, `moment${ms} a2`, `moment${ms} b1`];
      const onA = await opensClaude(a, "moment");
      await goes(onA, first);
      await knows("claude", b, onA.sid, talk(first));
      await goes(onA, last);
      await onA.exit();
      const from = Date.now();
      await sleep(ms);
      const knew = await goesOn(b, "moment", onA.sid, next, from);
      const want = knew.includes(last) ? [talk(first, last, next)] : [talk(first, last), talk(first, next)];
      console.info(`[e2e] ${ms} ms after the window closed: through after ${Date.now() - from} ms, ${want.length} session(s)`);
      await everywhere("claude", first, want);
    }
  }, 300_000);

  it("stays one session when the agent takes a line back", async () => {
    const onA = await opensClaude(a, "cut");
    await goes(onA, "cut a1");
    expect(await onA.begins("cut a2")).toBeNull();
    const takesBack = onA.streams("half of the ans");
    await knows("claude", b, onA.sid, [...talk("cut a1"), "cut a2", "half of the ans"]);
    takesBack();
    await onA.ends(heard("cut a2"));
    await onA.exit();
    await everywhere("claude", "cut a1", [talk("cut a1", "cut a2")]);
  }, 200_000);

  /** The lid of the first computer: its daemon and these programs stand still, and go on. */
  const lid = (s: "SIGSTOP" | "SIGCONT", ...open: (TypedClaude | TypedCodex)[]): void => {
    a.daemon!.killGroup(s);
    for (const t of open) t.signal(s);
  };

  it("is free for the other computer when the lid closes right after a reply", async () => {
    const onA = await opensClaude(a, "flush");
    await goes(onA, "flush a1");
    const { sid } = onA;
    await knows("claude", b, sid, talk("flush a1"));
    // The daemon has said that the reply rests, which takes it a moment, and its lease has not gone back yet: that is
    // terminalRestMs later.
    const rounds = ["flush a2", "flush a3", "flush a4", "flush a5"];
    const said = ["flush a1"];
    let caught = false;
    for (const text of rounds) {
      await goes(onA, text);
      const ended = Date.now();
      said.push(text);
      await hubKnows("claude", sid, talk(...said));
      await sleep(4_000 - (Date.now() - ended));
      caught = (await a.control.status()).leases.some((l) => l.sessionId === sid);
      if (caught) break;
    }
    expect(caught, "the lid closed before the release").toBe(true);
    lid("SIGSTOP", onA);
    try {
      await knows("claude", b, sid, talk(...said));
      const onB = await opensClaude(b, "flush", sid);
      await goes(onB, "flush b1");
      await onB.exit();
    } finally {
      lid("SIGCONT", onA);
    }
    await onA.exit();
    await everywhere("claude", "flush a1", [talk(...said, "flush b1")]);
  }, 400_000);

  it("waits for a reply that a closed lid cut, and nothing of ours goes on with it", async () => {
    const [ends, wakes, killed, left] = [await opensClaude(a, "lid"), await opensClaude(a, "lid"), await opensClaude(a, "lid"), await opensClaude(a, "lid")] as const;
    const codex = await TypedCodex.open(a, "rest");
    opened.push(codex);
    const of = new Map([[ends, "lid1"], [wakes, "lid2"], [killed, "lid3"], [left, "lid4"]] as const);
    await goes(codex, "rest a1");
    await knows("codex", b, codex.sid, talk("rest a1"));
    for (const [t, name] of of) await goes(t, `${name} a1`);
    for (const [t, name] of of) await knows("claude", b, t.sid, talk(`${name} a1`));
    for (const [t, name] of of) {
      expect(await t.begins(`${name} a2`)).toBeNull();
      await t.calls("make test");
    }
    const epochOf = async (sid: string): Promise<number> => (await a.control.status()).leases.find((l) => l.sessionId === sid)?.epoch ?? 0;
    const cut = await epochOf(wakes.sid);
    expect(cut, "the reply has a lease").toBeGreaterThan(0);
    lid("SIGSTOP", codex, ...of.keys());
    const closed = Date.now();
    let onB1!: TypedClaude;
    try {
      await step("a session at rest goes on at once", "seen", async () => {
        const onB = await TypedCodex.open(b, "rest", codex.sid);
        opened.push(onB);
        await goes(onB, "rest b1");
        await onB.exit();
      });
      await sleep(LEASE_OVER_MS - (Date.now() - closed));
      await step("a prompt meanwhile is told that messages are missing", "behind", async () => {
        onB1 = await opensClaude(b, "lid", ends.sid);
        expect(await onB1.says("lid1 b1")).toBe(behind(A, ends.sid));
      });
      await step("a look there changes nothing, and sent again the message goes through without them", "anyway", async () => {
        const look = await opensClaude(b, "lid", left.sid);
        look.note();
        await look.exit();
        await sleep(SETTLE_MS); // what only an agent wrote goes up too
        const onB = await opensClaude(b, "lid", left.sid);
        expect(await onB.says("lid4 b1")).toBe(behind(A, left.sid));
        await goesAgain(onB, "lid4 b1");
        expect((await b.control.status()).leases.map((l) => l.sessionId), "it has the lease, as any reply").toContain(left.sid);
        await onB.exit();
      });
      killed.kill();
      await sleep(LID_MS - (Date.now() - closed));
    } finally {
      lid("SIGCONT", codex, ends, wakes, left);
    }
    await codex.exit();
    await step("a reply that goes on after the wake is told as one that runs", "the lease asked for again", async () => {
      await wakes.calls("make lint");
      // Right after the wake the daemon still names the lease that ran out meanwhile.
      await waitFor("the reply has a lease again", async () => ((await epochOf(wakes.sid)) > cut ? true : undefined), { timeoutMs: SYNC_MS });
      const onB = await opensClaude(b, "lid", wakes.sid);
      expect(await onB.says("lid2 b1")).toBe(running(A, wakes.sid));
      await wakes.ends(heard("lid2 a2"));
      await rests(a, wakes.sid);
      // It waited, as the text says. Now its own window is the old one, and it is told so before anything becomes two.
      expect(await onB.says("lid2 b1")).toBe(old(A, wakes.sid));
      await onB.exit();
      await knows("claude", b, wakes.sid, talk("lid2 a1", "lid2 a2"));
      const later = await opensClaude(b, "lid", wakes.sid);
      await goes(later, "lid2 b1");
      await later.exit();
      await wakes.exit();
      await everywhere("claude", "lid2 a1", [talk("lid2 a1", "lid2 a2", "lid2 b1")]);
    });
    await step("the prompt that waited goes through once the messages are there", "behind ends", async () => {
      await ends.ends(heard("lid1 a2"));
      await onB1.exit();
      await knows("claude", b, ends.sid, talk("lid1 a1", "lid1 a2"));
      await rests(a, ends.sid);
      const later = await opensClaude(b, "lid", ends.sid);
      await goes(later, "lid1 b1");
      await later.exit();
      await ends.exit();
      await everywhere("claude", "lid1 a1", [talk("lid1 a1", "lid1 a2", "lid1 b1")]);
    });
    await step("two sessions when somebody went on without them", "D-1101", async () => {
      await left.ends(heard("lid4 a2"));
      await left.exit();
      await everywhere("claude", "lid4 a1", [talk("lid4 a1", "lid4 a2"), talk("lid4 a1", "lid4 b1")]);
    });
    await step("nobody goes on with the reply of a terminal that is gone", "D-1099", async () => {
      await knows("claude", b, killed.sid, [...talk("lid3 a1"), "lid3 a2"]);
      await rests(a, killed.sid);
      const onB = await opensClaude(b, "lid", killed.sid);
      await goes(onB, "lid3 b1");
      await onB.exit();
      await everywhere("claude", "lid3 a1", [[...talk("lid3 a1"), "lid3 a2", ...talk("lid3 b1")]]);
    });
    await everywhere("codex", "rest a1", [talk("rest a1", "rest b1")]);
  }, 900_000);

  it("started no program of Codex but the look at its version", () => {
    const calls = readFileSync(codexCalls, "utf8").split("\n").filter((l) => l !== "");
    expect(calls.length).toBeGreaterThan(0);
    expect([...new Set(calls)]).toEqual(["--version"]);
  });
});
