// Two things the phone does with a session that runs (docs/LAUNCH.md items 10 and 11), through the real router, the
// real daemon and the fake ACP agent:
// - live text (stream.md §8.1, §8.6): the agent streams a reply slowly and the viewer socket receives its chunks as
//   `session.ephemeral` frames while the turn runs, long before `turn.ended`;
// - the mode picker (files-api.md §10.9, D-143): the phone changes the agent's permission mode during a reply, the
//   daemon applies it with the agent's own session/set_mode, and the session's mode event and `agentModeId` follow.
// - a terminal's reply (stream.md §8.6, D-145): the lines Claude Code's MessageDisplay hook hands to `lunafold hook`
//   reach the viewer as `terminal_message_chunk`, and `terminal_message_end` comes ahead of the canonical message.
//   The stand-in claude plays the TUI (stubs.ts FAKE_TUI_ENV); the test runs the hook as Claude Code would.
import { execFileSync } from "node:child_process";
import { randomUUID } from "node:crypto";
import { appendFileSync, existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { idempotencyKey } from "../src/http.ts";
import { harnessEnv } from "../src/paths.ts";
import { ManagedProcess } from "../src/proc.ts";
import { eventsOf, findTranscript, step } from "../src/scenario.ts";
import { startStack } from "../src/stack.ts";
import { FAKE_TUI_ENV, FAKE_TUI_PIDS } from "../src/stubs.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import type { Frame } from "../src/viewer.ts";
import { waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
/** fake:stream <n> <ms>: n chunks, ms apart (agents.md §6). */
const CHUNKS = 24;
const CHUNK_GAP_MS = 250;

if (gate.binaries === null) {
  it.skip(`live session waits for: ${gate.missing.join("; ")}`, () => {});
}

type Update = { sessionUpdate?: string; currentModeId?: string; messageId?: string; content?: { type?: string; text?: string } };
const framesOf = (frames: Frame[], type: string, sessionId: string) => frames.filter((f) => f.type === type && f.sessionId === sessionId);
const eventsIn = (f: Frame) => (f.events ?? []) as { seq?: number; type?: string; eventKey?: string; deviceId?: string; n?: number; ts?: number; data?: { update?: Update; turnId?: string }; update?: Update }[];

describe.skipIf(gate.binaries === null)("a running session on the phone: live text and the mode picker", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));
  let sessionId = "";

  it("shows the reply as the agent writes it: session.ephemeral frames reach the viewer before the turn ends", async () => {
    const s = stack();
    if (s.laptop === null) throw new Error("the stack has no laptop");
    const phone = s.phone;
    const laptopId = s.boot.laptop.device.deviceId;

    sessionId = await step("the phone starts a session that runs on the laptop", "router session.create (files-api.md §10.3); daemon ACP with the fake agent", async () => {
      await waitFor("laptop presence online", async () => ((await phone.devices()).find((d) => d.deviceId === laptopId)?.presence === "online" ? true : undefined), { timeoutMs: 30_000 });
      const req = await phone.createSession(s.space.spaceId, "fake:echo ready");
      const id = await waitFor("the session request is created", async (seen) => {
        const r = await phone.sessionRequest(req.requestId);
        seen.value = r;
        if (r.state === "failed" || r.state === "cancelled") throw new Error(`session request ${r.state}: ${JSON.stringify(r.error)}`);
        return r.state === "created" && r.sessionId !== null ? r.sessionId : undefined;
      }, { timeoutMs: 60_000 });
      await waitFor("the first turn ran on the laptop", async (seen) => {
        const ss = await phone.session(id);
        seen.value = ss;
        return eventsOf(await phone.allEvents(id), "turn.ended").length > 0 && ss.state === "idle" && ss.where === "laptop" ? true : undefined;
      }, { timeoutMs: 60_000 });
      return id;
    });

    const v = await s.viewer(["sessions"]);
    await v.subscribeSession(sessionId, 0);
    const mark = v.frames.length;

    await step("the agent streams a reply slowly; the viewer gets its text while the turn runs", "A3 ephemeral relay (session.go onUpdate, events/ephemeral.go); router relay (sessions/device.ts onEphemeral, hub)", async () => {
      const { prompt } = await phone.prompt(sessionId, `fake:stream ${CHUNKS} ${CHUNK_GAP_MS}`);
      const started = await waitFor("the turn of the prompt", async () => (await phone.allEvents(sessionId)).find((e) => e.type === "turn.started" && e.data.promptId === prompt.promptId), { timeoutMs: 60_000 });
      const turnId = String(started.data.turnId);
      const isEnd = (f: Frame) => f.type === "session.events" && f.sessionId === sessionId && eventsIn(f).some((e) => e.type === "turn.ended" && e.data?.turnId === turnId);
      const end = await v.waitForFrame("turn.ended of the streamed reply at the viewer", isEnd, 60_000);
      const endAt = v.frames.indexOf(end);
      // A subscription also replays the live text the hub still holds (stream.md §8.1). On a busy computer the short
      // reply before this one is in it, so only what the laptop sent from this turn on counts.
      const live = framesOf(v.frames.slice(mark, endAt), "session.ephemeral", sessionId).filter((f) => eventsIn(f).every((e) => Number(e.ts) >= Number(started.ts)));
      const chunks = live.flatMap((f) => eventsIn(f)).filter((e) => e.update?.sessionUpdate === "agent_message_chunk");
      const text = chunks.map((e) => e.update?.content?.text ?? "").join("");
      const whole = Array.from({ length: CHUNKS }, (_, i) => `chunk ${i + 1} `).join("");
      expect(live.length, "live frames before turn.ended (one per ephemeralFlushIntervalMs at most)").toBeGreaterThanOrEqual(8);
      expect(text.length, "live text before turn.ended").toBeGreaterThan(0);
      expect(whole.startsWith(text), `the live text is the reply's beginning, in order: ${JSON.stringify(text)}`).toBe(true);
      expect(text, "most of the reply arrived live").toContain("chunk 12 ");
      expect(new Set(chunks.map((e) => e.update?.messageId)).size, "one live message").toBe(1);
      expect(chunks.map((e) => e.n), "n counts up per connection and session (stream.md §8.6)").toEqual(chunks.map((_, i) => (chunks[0]?.n ?? 0) + i));
      expect(typeof live[0]?.afterSeq, "afterSeq of the router's frame").toBe("number");
      // Live means spread over the reply's time: the first text is seconds ahead of the turn's end.
      const firstAt = Number(live[0]?.ts);
      expect(Number(end.ts) - firstAt, "ms between the first live frame and turn.ended").toBeGreaterThan((CHUNKS * CHUNK_GAP_MS) / 2);
      // The canonical message from the transcript supersedes the live buffer: same messageId, the whole text.
      const canonical = await waitFor("the canonical message of the reply", async () => {
        const found = (await phone.allEvents(sessionId)).filter((e) => e.type === "acp.update" && (e.data.update as Update).sessionUpdate === "agent_message_chunk" && (e.data.update as Update).content?.text === whole);
        return found.length > 0 ? found : undefined;
      }, { timeoutMs: 30_000 });
      expect(canonical.map((e) => (e.data.update as Update).messageId)).toEqual([chunks[0]?.update?.messageId]);
    });
  }, 300_000);

  it("changes the agent's mode during a reply: the daemon applies it and the mode event follows", async () => {
    const s = stack();
    if (s.laptop === null) throw new Error("the stack has no laptop");
    const phone = s.phone;
    const laptopId = s.boot.laptop.device.deviceId;
    expect(sessionId, "the session of the first test").not.toBe("");
    const v = await s.viewer(["sessions"]);
    await v.subscribeSession(sessionId, 0);

    const turnId = await step("a reply runs on the laptop", "router prompt (modes.md §7); daemon ACP", async () => {
      const { prompt } = await phone.prompt(sessionId, "fake:sleep 20000\nfake:echo the reply ended");
      const started = await waitFor("the turn of the prompt", async () => (await phone.allEvents(sessionId)).find((e) => e.type === "turn.started" && e.data.promptId === prompt.promptId), { timeoutMs: 60_000 });
      const ss = await waitFor("the session is running and offers the mode picker", async (seen) => {
        const x = await phone.session(sessionId);
        seen.value = x;
        return x.state === "running" && x.canSetAgentMode === true ? x : undefined;
      }, { timeoutMs: 30_000 });
      expect([ss.where, ss.runnerDeviceId, ss.agentModeId], "the laptop runs it in the mode the hub filled in").toEqual(["laptop", laptopId, "default"]);
      const modes = ss.agentModes as { availableModes?: { id: string }[] } | null;
      expect(modes?.availableModes?.map((m) => m.id), "the agent's modes reached the router").toEqual(["default", "acceptEdits", "plan"]);
      return String(started.data.turnId);
    });

    await step("a mode the agent does not offer is refused at once", "files-api.md §10.9: 422 invalid_request", async () => {
      const res = await phone.setAgentMode(sessionId, "someNewMode", [422]);
      expect([res.status, res.body.error?.code, res.body.error?.details?.reason]).toEqual([422, "invalid_request", "not_offered"]);
    });

    await step("a mode in which a model or nothing answers is refused, for this session and for a new one", "files-api.md §10.3, §10.9: 422 not_allowed (D-342)", async () => {
      type Refusal = { error?: { code: string; details?: Record<string, unknown> } };
      const changed = await phone.setAgentMode(sessionId, "bypassPermissions", [422]);
      const created = await phone.web<Refusal>("POST", "/v1/sessions", { idempotencyKey: idempotencyKey(), agent: "claude", spaceId: s.space.spaceId, cwd: "", prompt: null, agentModeId: "bypassPermissions" }, [422]);
      for (const res of [changed, created]) expect([res.status, res.body.error?.code, res.body.error?.details?.reason]).toEqual([422, "invalid_request", "not_allowed"]);
    });

    await step("the phone picks Accept edits; the mode event and agentModeId follow", "router POST agent-mode, session.set_mode (stream.md §5); daemon onSetMode, ACP session/set_mode", async () => {
      // A mode that approves by itself on a laptop needs the step-up of an allow answer (auth.md §4.4).
      await phone.stepUp();
      const mark = v.frames.length;
      const res = await phone.setAgentMode(sessionId, "acceptEdits");
      expect(res.status).toBe(202);
      expect([res.body.session?.wantedAgentModeId, res.body.session?.agentModeId], "the answer names the picked mode; the agent is not in it yet").toEqual(["acceptEdits", "default"]);
      const isMode = (e: { type?: string; eventKey?: string; data?: { update?: Update } }) =>
        e.type === "acp.update" && e.data?.update?.sessionUpdate === "current_mode_update" && e.data.update.currentModeId === "acceptEdits" && (e.eventKey ?? "").startsWith("mode:");
      const frame = await v.waitForFrame("the session's mode event at the viewer", (f) => v.frames.indexOf(f) >= mark && f.type === "session.events" && f.sessionId === sessionId && f.replay === null && eventsIn(f).some(isMode), 30_000);
      const ev = eventsIn(frame).find(isMode);
      expect(ev?.deviceId, "the laptop that runs the session reports the mode").toBe(laptopId);
      const changed = await v.waitForFrame("session.changed with the new mode", (f) => f.type === "session.changed" && (f.session as { sessionId?: string; agentModeId?: string }).sessionId === sessionId && (f.session as { agentModeId?: string }).agentModeId === "acceptEdits", 30_000);
      expect((changed.session as { wantedAgentModeId?: string }).wantedAgentModeId, "no wish is left").toBeUndefined();
      const after = await phone.session(sessionId);
      expect([after.agentModeId, after.wantedAgentModeId, after.state], "the reply still runs, in the new mode").toEqual(["acceptEdits", undefined, "running"]);
      expect(eventsOf(await phone.allEvents(sessionId), "turn.ended").some((e) => e.data.turnId === turnId), "the reply was not cut").toBe(false);
      const notices = (await phone.allEvents(sessionId)).filter((e) => e.type === "acp.update" && (e.data.update as Update).sessionUpdate === "notice");
      expect(notices, "no refusal notice").toEqual([]);
    });

    await step("the owner stops the reply", "router cancel (files-api.md §10.7)", async () => {
      await phone.web("POST", `/v1/sessions/${sessionId}/cancel`, {});
      await waitFor("the reply ended", async () => (eventsOf(await phone.allEvents(sessionId), "turn.ended").some((e) => e.data.turnId === turnId) ? true : undefined), { timeoutMs: 30_000 });
    });
  }, 300_000);

  it("relays a reply typed out in a terminal line by line, and ends the live text ahead of its canonical message", async () => {
    const s = stack();
    const { laptop, stubs } = s;
    const bin = gate.binaries;
    if (laptop === null || stubs === null || bin === null) throw new Error("the stack has no laptop");
    const phone = s.phone;
    const laptopId = s.boot.laptop.device.deviceId;
    expect(sessionId, "the session of the first test").not.toBe("");
    const wrapperLog = join(s.logsDir, "wrapper.log");
    const displayId = randomUUID();
    const canonicalId = "msg_e2eterminalreply00000001";
    const lines = ["Line one of the terminal reply\n", "Line two of the terminal reply\n"];

    const wrapper = await step("the session is opened in `lunafold claude --resume` on the laptop", "agents.md §4.5 (local_resume, idle kind switch)", async () => {
      const p = new ManagedProcess("wrapper", {
        command: bin.lunafold,
        args: ["claude", "--resume", sessionId],
        env: { ...laptop.env(), [FAKE_TUI_ENV]: bin.lunafold },
        cwd: laptop.spacePath,
        logFile: wrapperLog,
      });
      await waitFor("the laptop holds the session as tui in a wrapped terminal", async (seen) => {
        if (!p.running) throw new Error(`the wrapper exited (${JSON.stringify(p.exit)}); see ${wrapperLog}`);
        const ss = await phone.session(sessionId);
        seen.value = ss;
        return ss.state === "idle" && ss.kind === "tui" && ss.runnerDeviceId === laptopId ? true : undefined;
      }, { timeoutMs: 60_000 });
      return p;
    });

    try {
      expect((await phone.session(sessionId)).canSetAgentMode, "a terminal keeps its own mode").toBeUndefined();
      const v = await s.viewer(["sessions"]);
      await v.subscribeSession(sessionId, 0);
      const mark = v.frames.length;
      const live = () => framesOf(v.frames.slice(mark), "session.ephemeral", sessionId).flatMap((f) => eventsIn(f).map((e) => e.update as Update & { canonicalMessageId?: string }));
      const transcript = findTranscript(laptop.claudeConfigDir, sessionId);
      if (transcript === null) throw new Error("the session has no transcript on the laptop");

      // One hook call as Claude Code makes it: the input on stdin, the reply on stdout.
      const hook = (event: string, extra: Record<string, unknown>): string => {
        const input = { session_id: sessionId, transcript_path: transcript, cwd: laptop.spacePath, hook_event_name: event, permission_mode: "default", ...extra };
        return execFileSync(bin.lunafold, ["hook", event], { env: laptop.env(), cwd: laptop.spacePath, input: JSON.stringify(input), timeout: 15_000 }).toString();
      };

      await step("Claude Code's MessageDisplay hook runs for each batch of lines; the viewer gets them", "lunafold hook (agents.md §4.3), daemon hook handler (§4.1), sink, router relay", async () => {
        expect(hook("UserPromptSubmit", { prompt: "say two lines", source: "user" }), "the prompt is allowed: this laptop holds the session").toBe("");
        const turnId = randomUUID();
        lines.forEach((delta, index) => {
          const out = hook("MessageDisplay", { turn_id: turnId, message_id: displayId, index, final: false, delta });
          expect(out, "the hook prints nothing: the terminal shows the original text").toBe("");
        });
        const chunks = await waitFor("the terminal's lines at the viewer", () => {
          const got = live().filter((u) => u.sessionUpdate === "terminal_message_chunk");
          return got.map((u) => u.content?.text ?? "").join("") === lines.join("") ? got : undefined;
        }, { timeoutMs: 30_000 });
        expect(new Set(chunks.map((u) => u.messageId)), "the hook's message id").toEqual(new Set([displayId]));
      });

      await step("the message's transcript record arrives; the live text ends ahead of its canonical message", "A2 tailer (agents.md §3.3); sink terminal_message_end (stream.md §8.6)", async () => {
        const records = readFileSync(transcript, "utf8").split("\n").filter((l) => l.trim() !== "").map((l) => JSON.parse(l) as Record<string, unknown>);
        const last = records.findLast((r) => typeof r.uuid === "string");
        const model = records.findLast((r) => r.type === "assistant");
        if (last === undefined || model === undefined) throw new Error("the transcript has no assistant record to copy");
        const record = {
          ...model,
          uuid: randomUUID(),
          parentUuid: last.uuid,
          timestamp: new Date().toISOString(),
          message: { ...(model.message as Record<string, unknown>), id: canonicalId, content: [{ type: "text", text: lines.join("").trimEnd() }], stop_reason: "end_turn" },
        };
        appendFileSync(transcript, `${JSON.stringify(record)}\n`);
        // The turn ends as in Claude Code, with the Stop hook. The terminal stays open: the laptop took this lease
        // with lease.request right after its own (its agent ran the session before), so its copy is the stored
        // transcript's basis and the background pass sends the new record without waiting for a preparation
        // (handoff.md §2.2, D-146). Before D-146 the message reached the phone only when the terminal closed.
        hook("Stop", { stop_hook_active: false, last_assistant_message: lines.join("").trimEnd() });
        expect(wrapper.running, "the terminal is still open").toBe(true);
        const isCanonical = (f: Frame) => f.type === "session.events" && f.sessionId === sessionId && eventsIn(f).some((e) => e.data?.update?.sessionUpdate === "agent_message_chunk" && e.data.update.messageId === canonicalId);
        const canonical = await waitFor("the canonical message at the viewer", async (seen) => {
          seen.value = (await phone.allEvents(sessionId)).slice(-6).map((e) => `${e.seq} ${e.type} ${e.eventKey}`);
          return v.frames.find(isCanonical);
        }, { timeoutMs: 45_000, intervalMs: 500 });
        const end = v.frames.find((f) => f.type === "session.ephemeral" && f.sessionId === sessionId && eventsIn(f).some((e) => e.update?.sessionUpdate === "terminal_message_end"));
        expect(end, "terminal_message_end").toBeDefined();
        const update = eventsIn(end as Frame).map((e) => e.update as Update & { canonicalMessageId?: string }).find((u) => u.sessionUpdate === "terminal_message_end");
        expect([update?.messageId, update?.canonicalMessageId]).toEqual([displayId, canonicalId]);
        expect(v.frames.indexOf(end as Frame), "the end comes ahead of the canonical message").toBeLessThan(v.frames.indexOf(canonical));
        expect(wrapper.running, "the message arrived while the terminal was open").toBe(true);
        const open = await phone.session(sessionId);
        expect([open.kind, open.runnerDeviceId], "the laptop still holds the session for its terminal").toEqual(["tui", laptopId]);
      });
    } finally {
      await wrapper.stop({ graceMs: 2_000, group: true });
      const pids = join(laptop.tmpDir, FAKE_TUI_PIDS);
      for (const pid of existsSync(pids) ? readFileSync(pids, "utf8").split("\n").filter((l) => l !== "") : []) {
        try {
          process.kill(Number(pid), "SIGKILL");
        } catch {
          // already gone
        }
      }
    }
  }, 300_000);
});
