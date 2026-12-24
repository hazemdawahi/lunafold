// Chaos, the last files (contracts/state.md §3, handoff.md §2.1 R3 and R4, D-608): the file that a program wrote
// last comes along when a session leaves, or the next agent is told its name, and files that change all the time never keep
// a quiet one from leaving.
//
// - F1 A program rewrites four files all the time, and the owner saves one file beside them.
// - F2 A command still writes when the lid closes, and needs a moment to end.
// - F3 The session of a terminal moves right after the last save in its folder.
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { harnessEnv } from "../src/paths.ts";
import { agentText, continueOnMachine, eventsOf, findTranscript } from "../src/scenario.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";
import { busyProgram } from "./lib/busy-program.ts";
import { entriesUnder, HANDOFF_MS, laptopPresent, lidCloses, lidOpens, machineUp, makeWorld, newSession, sameUnder, settled, summary, SYNC_MS, type World } from "./lib/power-world.ts";
import { recoverAfterFailure } from "./lib/recover.ts";
import { lastRead } from "./lib/sessions-checks.ts";
import { Terminal } from "./lib/terminal.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
/** A round begins ten times fileSyncDebounceMs after the first change at the latest (state.md §3), and has to end. */
const QUIET_FILE_MS = 40_000;

if (gate.binaries === null) {
  it.skip(`the last files wait for: ${gate.missing.join("; ")}`, () => {});
}

describe.skipIf(gate.binaries === null)("the last files of a session", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));
  recoverAfterFailure(stack);
  let world: World | null = null;
  const theWorld = async (): Promise<World> => (world ??= await makeWorld(stack()));

  it("F1 a program rewrites four files all the time: a file saved beside them reaches the hub, and all of them once it ends", async () => {
    const w = await theWorld();
    await machineUp(w);
    const program = busyProgram(join(w.laptop.spacePath, "flush/f1/cache"));
    try {
      await waitFor("the program writes", () => (existsSync(join(w.laptop.spacePath, "flush/f1/cache/f3.db")) ? true : undefined), { timeoutMs: 10_000 });
      writeFileSync(join(w.laptop.spacePath, "flush/f1/notes.md"), "saved once\n");
      await waitFor("the saved file is in the hub while the program writes", async (seen) => {
        seen.value = (await w.laptop.control.status()).spaces;
        return (await entriesUnder(w.phone, w.s.spaceNs, "flush/f1")).has("flush/f1/notes.md") ? true : undefined;
      }, { timeoutMs: QUIET_FILE_MS, intervalMs: 500 });
      await w.laptop.control.flush();
    } finally {
      program.kill("SIGKILL");
    }
    expect((await sameUnder(w, "flush/f1")).size, "files on every side").toBe(5);
  });

  it("F2 a command still writes its file when the lid closes: the machine has all of it, or its agent is told the name", async () => {
    const w = await theWorld();
    const rel = "flush/f2/out.csv";
    await laptopPresent(w);
    const sid = await newSession(w, "f2");
    await w.phone.prompt(sid, `fake:append ${rel} 20 700`);
    const lines = (root: string) => (existsSync(join(root, rel)) ? readFileSync(join(root, rel), "utf8").trimEnd().split("\n") : []);
    await waitFor("the command wrote 40 rows", () => (lines(w.laptop.spacePath).length >= 40 ? true : undefined), { timeoutMs: 60_000, intervalMs: 50 });
    await lidCloses(w);
    expect(lines(w.laptop.spacePath).at(-1), "the command ended after the lid closed").toBe("END");
    await continueOnMachine(w.phone, sid, w.machineId);
    const goesOn = await waitFor("the reply goes on on the machine", async (seen) => {
      seen.value = await summary(w, sid);
      return eventsOf(await w.phone.allEvents(sid), "turn.started").find((e) => e.deviceId === w.machineId && e.data.source === "continuation");
    }, { timeoutMs: HANDOFF_MS, intervalMs: 100 });
    const there = lines(w.machineRoot);
    const told = JSON.stringify(goesOn.data.prompt).includes(rel);
    expect(there.at(-1) === "END" || told, `the machine has ${there.length} lines of ${lines(w.laptop.spacePath).length}, and its agent was told: ${told}`).toBe(true);
    await settled(w, sid, "cloud");
    await lidOpens(w);
  });

  it("F3 a terminal's session moves right after the last save in its folder: the machine has the save, and the conversation", async () => {
    const w = await theWorld();
    await machineUp(w);
    await laptopPresent(w);
    mkdirSync(join(w.laptop.spacePath, "flush/f3"), { recursive: true });
    writeFileSync(join(w.laptop.spacePath, "flush/f3/plan.md"), "the first plan\n");
    await sameUnder(w, "flush/f3");
    const t = new Terminal(w.laptop, gate.binaries!.lunafold, "flush/f3");
    try {
      await t.start();
      await t.turn("write the plan", "wrote the plan", true);
      writeFileSync(join(t.cwd, "plan.md"), "the last plan\n");
      expect((await w.phone.runOn(t.sid, w.machineId, "now")).status, "the pick of the machine").toBe(202);
      await waitFor("the laptop gave the session back", async () => ((await summary(w, t.sid)).lease?.holderDeviceId === w.laptopId ? undefined : true), { timeoutMs: SYNC_MS, intervalMs: 50 });
      const { prompt } = await w.phone.prompt(t.sid, "fake:read plan.md");
      await waitFor("the message ran on the machine", async (seen) => {
        const events = await w.phone.allEvents(t.sid);
        const start = eventsOf(events, "turn.started").find((e) => e.data.promptId === prompt.promptId);
        seen.value = await summary(w, t.sid);
        return start?.deviceId === w.machineId && eventsOf(events, "turn.ended").some((e) => e.data.turnId === start.data.turnId) ? true : undefined;
      }, { timeoutMs: SYNC_MS, intervalMs: 250 });
      expect(lastRead(findTranscript(w.runner.claudeConfigDir, t.sid) as string, "plan.md")?.result, "what the machine's agent read").toContain("the last plan");
      expect(agentText(await w.phone.allEvents(t.sid)), "the conversation came along").toContain("wrote the plan");
    } finally {
      t.close();
    }
  });
});
