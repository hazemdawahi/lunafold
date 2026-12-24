// Chaos, a session whose conversation never reached the hub (contracts/modes.md §4, D-605): the owner starts a session from
// the phone, his laptop loses its network within the first second, and he picks the machine. No machine gets a session that
// it cannot have: it waits, says so, and goes on by itself once the laptop is back, with everything the agent knew.
//
// Before D-605 the machine got it after a minute, found nothing to resume, and the phone showed `session_not_found`.
import { describe, expect, it } from "vitest";
import { harnessEnv } from "../src/paths.ts";
import { findTranscript } from "../src/scenario.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { EXPIRY_MS, HANDOFF_MS, laptopPresent, machineUp, makeWorld, storedConversation, summary } from "./lib/power-world.ts";
import { lastContext } from "./lib/sessions-checks.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);

if (gate.binaries === null) {
  it.skip(`the early session waits for: ${gate.missing.join("; ")}`, () => {});
}

describe.skipIf(gate.binaries === null)("a laptop that goes away before a new session's conversation reached the hub", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));

  it("Y1 no machine gets the session; it waits, and goes on whole once the laptop is back", async () => {
    const w = await makeWorld(stack());
    const { phone, laptop } = w;
    await machineUp(w);
    await laptopPresent(w);

    const task = "the first thing it did";
    const req = await phone.createSession(w.s.space.spaceId, `fake:write early/first.md ${task}\nfake:sleep 120000`);
    const sid = await waitFor("the session runs", async (seen) => {
      const r = await phone.sessionRequest(req.requestId);
      seen.value = r;
      return r.sessionId !== null && (await phone.session(r.sessionId)).state === "running" ? r.sessionId : undefined;
    }, { timeoutMs: 60_000, intervalMs: 20 });
    await laptop.control.network(false);
    expect(await storedConversation(w, sid), "the conversation reached the hub: the case did not come about").toBeNull();

    const pick = await phone.runOn(sid, w.machineId, "now", [409]);
    expect([202, 409], "the pick of the machine").toContain(pick.status);
    const ended = await waitFor("the laptop's lease has run out", async (seen) => {
      const ss = await summary(w, sid);
      seen.value = ss;
      return ss.lease?.holderDeviceId === w.laptopId ? undefined : ss.epoch;
    }, { timeoutMs: EXPIRY_MS, intervalMs: 500 });
    for (const until = Date.now() + 15_000; Date.now() < until; await sleep(500)) {
      const ss = await summary(w, sid);
      expect([ss.state, ss.pausedReason, ss.errorReason, ss.epoch], "the session waits for its conversation").toEqual(["paused", expect.stringMatching(/^(state_unavailable|laptop_away)$/), null, ended]);
    }

    await laptop.control.network(true);
    await laptop.waitConnected();
    const { prompt } = await phone.prompt(sid, "fake:context");
    const ran = await waitFor("the next message ran", async (seen) => {
      const ss = await summary(w, sid);
      seen.value = ss;
      if (ss.state === "error") throw new Error(`the session is in error: ${JSON.stringify(ss)}`);
      const events = await phone.allEvents(sid);
      const start = events.find((e) => e.type === "turn.started" && e.data.promptId === prompt.promptId);
      return start !== undefined && events.some((e) => e.type === "turn.ended" && e.data.turnId === start.data.turnId) ? start : undefined;
    }, { timeoutMs: EXPIRY_MS + HANDOFF_MS, intervalMs: 500 });
    const dir = ran.deviceId === w.machineId ? w.runner.claudeConfigDir : laptop.claudeConfigDir;
    expect((lastContext(findTranscript(dir, sid) as string) ?? []).map((r) => r.text).join("\n"), "the agent knows its first task").toContain(task);
  });
});
