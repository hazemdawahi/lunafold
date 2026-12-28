// Lunafold without sessions of its own, as people get it (config.md §3; files-api.md §2.1, stream.md §5.1, machine.md
// §1.10): one story of two computers and a server from their first start, with the real hub, daemons and runner. Files and
// typed conversations go between the computers, the server gets the files alone, and nobody starts an agent. The terminals
// are played (chaos/lib/terminal.ts), and the server and its provider are stand-ins (provider-tools.ts).
import { existsSync, mkdirSync, readFileSync, realpathSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { describe, expect, it } from "vitest";
import { Terminal, transcriptAt } from "../chaos/lib/terminal.ts";
import { holding } from "../src/holding.ts";
import type { Laptop } from "../src/instances.ts";
import { ownServer } from "../src/own-server.ts";
import { harnessEnv } from "../src/paths.ts";
import { step } from "../src/scenario.ts";
import { brings } from "../src/server-holds.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const SYNC_MS = 90_000;
const FOLDER = "shop";
/** Said in the conversation alone. */
const SENTENCE = "The violet lighthouse opens at nine";
const FIRST = ["When does it open?", SENTENCE];
const SECOND = ["And when does it close?", "At five in the evening"];

if (gate.binaries === null) it.skip(`the background service waits for: ${gate.missing.join("; ")}`, () => {});

/** The words of a conversation in Claude's own file, in their order. */
const words = (transcript: string): string[] =>
  !existsSync(transcript)
    ? []
    : readFileSync(transcript, "utf8")
        .split("\n")
        .filter((l) => l !== "")
        .map((l) => JSON.parse(l) as { type: string; message?: { content: string | { text: string }[] } })
        .flatMap(({ type, message }) => (type !== "user" && type !== "assistant") || message === undefined ? [] : typeof message.content === "string" ? [message.content] : message.content.map((c) => c.text));

const says = (what: string, transcript: string, want: string[]) =>
  waitFor(what, (seen) => {
    seen.value = words(transcript);
    return JSON.stringify(seen.value) === JSON.stringify(want) ? true : undefined;
  }, { timeoutMs: SYNC_MS });

const file = (what: string, root: string, name: string, want: string) =>
  waitFor(what, (seen) => {
    const at = join(root, FOLDER, name);
    seen.value = existsSync(at) ? readFileSync(at, "utf8") : null;
    return seen.value === want ? true : undefined;
  }, { timeoutMs: SYNC_MS });

describe.skipIf(gate.binaries === null)("the background service alone", () => {
  // Both computers take a conversation of the other one.
  const t = ownServer(useStack(() => startStack({ env, binaries: gate.binaries, sessions: "off", ownServer: { provider: "aws" }, laptopRoom: true })));
  const terminal = (on: Laptop, resumes?: string) => new Terminal(on, gate.binaries!.lunafold, FOLDER, resumes);
  let second: Laptop;
  /** The conversation, as each computer has it. */
  let one: Terminal;
  let two: Terminal;

  it("takes a file from each computer to the other", async () => {
    const { s, phone, laptop } = t.parts();
    expect((await phone.status()).agentSessions, "the hub's word to the page").toBeUndefined();
    second = await s.addLaptop("e2e-desktop");
    mkdirSync(join(laptop.spacePath, FOLDER));
    writeFileSync(join(laptop.spacePath, FOLDER, "one.txt"), "from the first\n");
    await file("the second computer has the file of the first", second.spacePath, "one.txt", "from the first\n");
    writeFileSync(join(second.spacePath, FOLDER, "two.txt"), "from the second\n");
    await file("the first computer has the file of the second", laptop.spacePath, "two.txt", "from the second\n");
  });

  it("a conversation typed on one computer goes on on the other, with every message", async () => {
    const { phone, laptop } = t.parts();
    await step("typed on the first computer, and closed", "the hooks of agents.md §4", async () => {
      one = terminal(laptop);
      try {
        await one.start();
        await one.turn(FIRST[0]!, FIRST[1]!, true);
        await one.exit();
      } finally {
        one.close();
      }
    });
    await step("the first computer gave it back", "agents.md §4.1 SessionEnd, once its process is gone", () =>
      waitFor("the conversation is free", async (seen) => {
        const { lease } = (await phone.bearer<{ lease: unknown }>(second.deviceToken(), "GET", `/v1/sessions/${one.sid}`)).body;
        seen.value = lease;
        return lease === null ? true : undefined;
      }, { timeoutMs: SYNC_MS }));
    const there = transcriptAt(second, realpathSync(join(second.spacePath, FOLDER)), one.sid);
    // With the line that Claude writes as it closes: a copy without it is an older one.
    const lines = (transcript: string): number => (existsSync(transcript) ? readFileSync(transcript, "utf8").split("\n").length : 0);
    await step("it is on the second computer", "agentstate upload and materialize", () =>
      waitFor("the whole conversation", (seen) => {
        seen.value = [lines(one.transcript), lines(there)];
        return lines(there) === lines(one.transcript) ? true : undefined;
      }, { timeoutMs: SYNC_MS }));
    expect(words(there)).toEqual(FIRST);
    // Opened now: a window that was open before the file came has not read it (D-1109).
    two = terminal(second, one.sid);
    try {
      expect(two.transcript).toBe(there);
      await step("it goes on there", "a lease for a typed prompt (stream.md §5.1)", async () => {
        // A terminal that began before the file was put in place hears that it may have read the older one (agents.md §4.1). The first
        // one only told where the file comes, so the owner's own begins now. No person is as fast as this test.
        two.close();
        await sleep(1_000);
        two = terminal(second, one.sid);
        await two.start();
        await two.turn(SECOND[0]!, SECOND[1]!, true);
        await two.exit();
        expect(words(two.transcript)).toEqual([...FIRST, ...SECOND]);
      });
    } finally {
      two.close();
    }
    await step("and the first computer has all of it", "agentstate upload and materialize", () => says("the messages of both", one.transcript, [...FIRST, ...SECOND]));
  });

  it("the server gets ready", async () => {
    expect((await t.ready()).left).toBeUndefined();
  });

  it("the server holds the files once a command ran there", async () => {
    const { root, laptop } = t.parts();
    await brings(laptop, FOLDER);
    // Written after the conversation: with it the server has had its look at all that came before.
    writeFileSync(join(laptop.spacePath, FOLDER, "later.txt"), "after the conversation\n");
    await file("the server has the first computer's file", root, "one.txt", "from the first\n");
    await file("the server has the second computer's file", root, "two.txt", "from the second\n");
    await file("the server has the newest file", root, "later.txt", "after the conversation\n");
  });

  it("the server's disk holds nothing of the conversation", () => {
    const { s } = t.parts();
    expect(holding(dirname(one.transcript), [SENTENCE]), "the search finds it on a computer").toContain(one.transcript);
    expect(holding(s.runner!.o.dir, [SENTENCE])).toEqual([]);
  });

  it("a page with a fresh passkey gets no session, no message and no mode", async () => {
    const { s, phone, machineId } = t.parts();
    await phone.stepUp();
    const asked: [string, () => Promise<unknown>][] = [
      ["a session", () => phone.createSession(s.space.spaceId, "fake:echo hello", FOLDER)],
      ["a session on the server", () => phone.createSession(s.space.spaceId, "fake:echo hello", FOLDER, undefined, machineId)],
      ["a message to the typed conversation", () => phone.prompt(one.sid, "fake:echo hello")],
      ["another permission mode for it", () => phone.setAgentMode(one.sid, "bypassPermissions")],
      ["where new sessions start", () => phone.setMode("cloud")],
    ];
    for (const [what, ask] of asked) {
      await expect.soft(ask(), what).rejects.toMatchObject({ status: 403, body: { code: "forbidden", details: { reason: "sessions_off" } } });
    }
  });

  it("a stop of the server saves its last file and leaves nothing behind", async () => {
    const { phone, server, machineId, root, laptop } = t.parts();
    writeFileSync(join(root, FOLDER, "last.txt"), "written right before the stop\n");
    await phone.stopServer(machineId);
    const off = await t.power("the server is off", (p) => p.state === "off" || p.state === "not_stopped");
    expect([off.state, off.left, off.result, off.programs]).toEqual(["off", undefined, undefined, undefined]);
    expect(server.on).toBe(false);
    await file("the first computer has the server's last file", laptop.spacePath, "last.txt", "written right before the stop\n");
  });

  it("no agent was started or installed on any of the three", () => {
    const { s } = t.parts();
    expect(existsSync(s.agentStarts) ? readFileSync(s.agentStarts, "utf8") : "").toBe("");
    const calls = s.stubs!.calls();
    expect(calls.filter((c) => c.tool === "claude" && c.args !== "--version"), "claude is asked for its version alone").toEqual([]);
    expect(calls.filter((c) => c.tool === "npm" && /^(install|i|ci|add|update)\b/.test(c.args)), "npm installs nothing").toEqual([]);
    expect(holding(s.runner!.o.dir, [SENTENCE]), "nor did the stop bring the conversation to the server").toEqual([]);
  });
});
