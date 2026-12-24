// SHOULD (D-450; modes.md §1, §4.1, handoff.md §5-§6, agents.md §4.5): a session the owner put on the cloud machine stays
// there when the laptop wakes. A session open in `lunafold claude` on the laptop moves to the cloud machine with one
// Continue while the laptop sleeps, and runs a long reply there. At the wake the terminal says the session stays on the
// cloud machine (stop in_cloud with busy) and the reply goes on there, with no revoke. "Switch to laptop" at the reply's
// end (`when: turn_end`) lets the reply finish on the cloud machine, uncut and with no continuation, then the session
// comes back into the same terminal. Then once more to the cloud machine: after the wake a phone prompt runs there, and
// the cloud machine stops by itself (idle exit, short here): the session stays there and the terminal hears nothing,
// until Switch to laptop brings it back into that terminal with the machine still stopped. The stand-in claude plays the
// TUI as in tui-return.test.ts (stubs.ts FAKE_TUI_ENV).
import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { HttpError } from "../src/http.ts";
import { harnessEnv } from "../src/paths.ts";
import { ManagedProcess } from "../src/proc.ts";
import { agentText, continueOnMachine, eventsOf, localTree, step } from "../src/scenario.ts";
import { startStack } from "../src/stack.ts";
import { FAKE_TUI_ENV, FAKE_TUI_PIDS } from "../src/stubs.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const SYNC_MS = 60_000;
const HANDOFF_MS = 90_000;
const TUI_READY = "lunafold e2e: fake claude TUI on session";
/** The cloud machine stops by itself after this many idle seconds (machine.md §1.6); Fly's 600 would take too long. */
const IDLE_EXIT_S = 10;
/** agents.md §4.4: the in_cloud stop's texts (busy: the cloud machine works on a reply) and the kept-there text. */
const IN_CLOUD_BUSY = "Lunafold: this session is on the cloud machine, which is working on a reply. It stays there until you switch it to this laptop.";
const IN_CLOUD_IDLE = "Lunafold: this session is on the cloud machine. It stays there until you switch it to this laptop.";
const STAYS = 'Lunafold: the session stays on the cloud machine. "Switch to laptop" on the web page brings it back into this terminal.';

if (gate.binaries === null) {
  it.skip(`stay in the cloud waits for: ${gate.missing.join("; ")}`, () => {});
}

describe.skipIf(gate.binaries === null)("stay in the cloud: the wake moves nothing; Switch to laptop at the reply's end; the machine's idle exit", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, idleExitS: IDLE_EXIT_S }));

  it("keeps the session on the cloud machine, over the wake and the machine's idle exit, until the switch brings it back into the terminal", async () => {
    const s = stack();
    const { laptop, stubs, runner, provider } = s;
    const bin = gate.binaries;
    if (laptop === null || stubs === null || runner === null || provider === null || bin === null) throw new Error("the stack has no devices");
    const phone = s.phone;
    const laptopId = s.boot.laptop.device.deviceId;
    const machineId = s.machine.device.deviceId;
    const machineRoot = runner.spaceRoot(s.space.davName);
    const wrapperLog = join(s.logsDir, "wrapper.log");
    const logText = () => (existsSync(wrapperLog) ? readFileSync(wrapperLog, "utf8") : "");
    const count = (text: string) => logText().split(text).length - 1;
    /** The terminal's `claude`, started again by its wrapper: nobody types it, so it names the mode (agents.md §2.4). */
    const again = (id: string) => `--permission-mode default -r ${id}`;
    const tuiStarts = (id: string) => stubs.calls().filter((c) => c.tool === "claude" && (c.args === `--resume ${id}` || c.args === again(id)));
    const returningLines = () => (logText().match(/Lunafold: this session continued on [^\r\n]+; continuing here with its work\./g) ?? []).length;
    const staleShown = () => logText().includes("so this copy is out of date");
    const lease = (ss: Record<string, unknown>) => ss.lease as { holderDeviceId?: string; status?: string } | null;
    const heldInTerminal = async (id: string, seen: { value?: unknown }) => {
      const ss = await phone.session(id);
      seen.value = ss;
      const a = ss.attached as { deviceId?: string; wrapped?: boolean } | null;
      return ss.state === "idle" && ss.kind === "tui" && ss.runnerDeviceId === laptopId && ss.where === "laptop" && a?.deviceId === laptopId && a.wrapped === true;
    };
    const promptWhenAccepted = (id: string, text: string) =>
      waitFor("the router takes the prompt (no open_in_terminal)", async (seen) => {
        try {
          return await phone.prompt(id, text);
        } catch (err) {
          if (!(err instanceof HttpError) || err.status !== 409) throw err;
          seen.value = err.message;
          return undefined;
        }
      }, { timeoutMs: 30_000 });
    const turnOf = (id: string, promptId: string) =>
      waitFor(`the turn of prompt ${promptId}`, async () => (await phone.allEvents(id)).find((e) => e.type === "turn.started" && e.data.promptId === promptId), { timeoutMs: HANDOFF_MS });

    await step("the laptop is online and present", "router presence (modes.md §2)", async () => {
      await waitFor("laptop presence online", async () => ((await phone.devices()).find((d) => d.deviceId === laptopId)?.presence === "online" ? true : undefined), {
        timeoutMs: 30_000,
      });
    });

    const sessionId = await step("the phone starts a session on the laptop", "router session.create (files-api.md §10.3); daemon ACP with the fake agent", async () => {
      const req = await phone.createSession(s.space.spaceId, "fake:echo hello from the laptop");
      const id = await waitFor(
        "the session request is created",
        async (seen) => {
          const r = await phone.sessionRequest(req.requestId);
          seen.value = r;
          if (r.state === "failed" || r.state === "cancelled") throw new Error(`session request ${r.state}: ${JSON.stringify(r.error)}`);
          return r.state === "created" && r.sessionId !== null ? r.sessionId : undefined;
        },
        { timeoutMs: 60_000 },
      );
      // A new session reads idle before its first turn starts, and while that turn runs the laptop holds it, so the
      // wrapper's local_resume would be refused (lease_held by this laptop): wait for the turn's end.
      await waitFor("the first turn ran on the laptop", async (seen) => {
        const ended = eventsOf(await phone.allEvents(id), "turn.ended").length > 0;
        const ss = await phone.session(id);
        seen.value = ss;
        return ended && ss.state === "idle" && ss.lastHolderDeviceId === laptopId && ss.where === "laptop" ? true : undefined;
      }, { timeoutMs: 60_000 });
      return id;
    });

    const wrapper = await step("the session is opened in `lunafold claude --resume` on the laptop", "agents.md §4.5 (local_resume, idle kind switch), §4.1 SessionStart hook", async () => {
      const p = new ManagedProcess("wrapper", {
        command: bin.lunafold,
        args: ["claude", "--resume", sessionId],
        env: { ...laptop.env(), [FAKE_TUI_ENV]: bin.lunafold },
        cwd: laptop.spacePath,
        logFile: wrapperLog,
      });
      await waitFor("the laptop holds the session as tui in a wrapped terminal", async (seen) => {
        if (!p.running) throw new Error(`the wrapper exited (${JSON.stringify(p.exit)}); see ${wrapperLog}`);
        return count(TUI_READY) === 1 && (await heldInTerminal(sessionId, seen)) ? true : undefined;
      }, { timeoutMs: 60_000 });
      return p;
    });

    try {
      const reply = await step("the laptop sleeps; after Continue a long reply of a phone prompt runs on the cloud machine", "test hooks will_sleep and network (A3); router prompt (modes.md §7), run-on (D-452), machine start", async () => {
        // The terminal's registration reached the router before the laptop sleeps (stream.md §7.5).
        await sleep(3_000);
        await laptop.control.power("will_sleep");
        await laptop.control.network(false);
        const { prompt } = await promptWhenAccepted(
          sessionId,
          "fake:write notes/stay-before.md written on the cloud machine\nfake:sleep 40000\nfake:write notes/stay-after.md the reply ended on the cloud machine\nfake:echo the cloud reply ended",
        );
        await continueOnMachine(phone, sessionId, machineId);
        const started = await turnOf(sessionId, prompt.promptId);
        expect(started.deviceId, "the reply runs on the cloud machine").toBe(machineId);
        await waitFor("the reply wrote its first file on the cloud machine", () => (localTree(machineRoot).has("notes/stay-before.md") ? true : undefined), { timeoutMs: 30_000 });
        return { turnId: String(started.data.turnId), epoch: Number(started.epoch) };
      });

      await step("the laptop wakes during the reply; the session stays on the cloud machine and the terminal says so", "D-450 (modes.md §1): no revoke at the wake; daemon stop {in_cloud, busy} (agents.md §4.5)", async () => {
        await laptop.control.power("did_wake");
        await laptop.control.network(true);
        await laptop.waitConnected();
        await waitFor("the terminal says the session stays on the cloud machine, which works on a reply", () => (count(IN_CLOUD_BUSY) === 1 && count(STAYS) === 1 ? true : undefined), {
          timeoutMs: 30_000,
        });
        const ss = await waitFor("the session offers Switch to laptop", async (seen) => {
          const x = await phone.session(sessionId);
          seen.value = x;
          return x.canSwitchToLaptop === true ? x : undefined;
        }, { timeoutMs: 30_000 });
        expect([ss.state, ss.where, ss.runnerDeviceId], "the reply still runs on the cloud machine").toEqual(["running", "cloud", machineId]);
        expect(lease(ss)?.status, "no revoke at the wake").toBe("active");
        expect(eventsOf(await phone.allEvents(sessionId), "turn.ended").some((e) => e.data.turnId === reply.turnId), "the reply has not ended").toBe(false);
        expect(tuiStarts(sessionId).length, "claude did not start again in the terminal").toBe(1);
        expect(wrapper.running, "the terminal stays open").toBe(true);
      });

      await step("Switch to laptop when the reply ends: the reply finishes on the cloud machine, then the session comes back into the same terminal", "bring-back {when: turn_end} (handoff.md §6, D-129); handoff.md §2.2 A5 (tui grant, wrapper restart)", async () => {
        const res = await phone.switchToLaptop(sessionId, "turn_end");
        expect(res.status, "Switch to laptop is accepted").toBe(202);
        expect(res.body.session?.switchAtTurnEnd, "the switch waits for the reply to end").toBe(true);
        expect(res.body.session?.canSwitchToLaptop, "the laptop is its place now").toBeUndefined();
        const ended = await waitFor("the reply ended on the cloud machine", async () => eventsOf(await phone.allEvents(sessionId), "turn.ended").find((e) => e.data.turnId === reply.turnId), {
          timeoutMs: HANDOFF_MS,
        });
        expect([ended.deviceId, ended.data.stopReason, Number(ended.epoch)], "the reply was not cut").toEqual([machineId, "end_turn", reply.epoch]);
        await waitFor("the wrapper restarted claude -r <id>", () => (tuiStarts(sessionId).length > 1 ? true : undefined), { timeoutMs: HANDOFF_MS });
        expect(tuiStarts(sessionId).map((c) => c.args)).toEqual([`--resume ${sessionId}`, again(sessionId)]);
        expect(wrapper.running, "the same wrapper (terminal) is still running").toBe(true);
        await waitFor("the laptop holds the session as tui again", async (seen) => (count(TUI_READY) === 2 && (await heldInTerminal(sessionId, seen)) ? true : undefined), {
          timeoutMs: 30_000,
        });
        expect(staleShown(), "the terminal showed the stale text, which says to exit").toBe(false);
        expect(returningLines(), "the terminal says once that the session continues there").toBe(1);
        const events = await phone.allEvents(sessionId);
        const after = events.filter((e) => e.seq > ended.seq);
        expect(eventsOf(after, "handoff").map((h) => h.data), "one move to the laptop, after the reply's end").toMatchObject([
          { from: { deviceId: machineId, where: "cloud" }, to: { deviceId: laptopId, where: "laptop" }, reason: "bring_back", continued: false },
        ]);
        expect(eventsOf(after, "turn.started").filter((e) => e.data.source === "continuation"), "no continuation: nothing was cut").toEqual([]);
        expect(agentText(events)).toContain("the cloud reply ended");
        await waitFor("the reply's last file reached the laptop", () => (localTree(laptop.spacePath).has("notes/stay-after.md") ? true : undefined), { timeoutMs: SYNC_MS });
      });

      await step("the laptop sleeps again; after Continue a phone prompt runs on the cloud machine", "handoff.md §3; router prompt; run-on (D-452); machine start after its idle exit", async () => {
        await sleep(3_000);
        await laptop.control.power("will_sleep");
        await laptop.control.network(false);
        await promptWhenAccepted(sessionId, "fake:echo hello from the cloud again");
        await continueOnMachine(phone, sessionId, machineId);
        await waitFor("the turn ran on the machine", async (seen) => {
          const ss = await phone.session(sessionId);
          seen.value = ss;
          if (ss.state !== "idle" || ss.where !== "cloud" || ss.lastHolderDeviceId !== machineId) return undefined;
          return agentText(await phone.allEvents(sessionId)).includes("hello from the cloud again") ? true : undefined;
        }, { timeoutMs: HANDOFF_MS });
      });

      await step("the laptop wakes; the session stays and a phone prompt runs on the cloud machine", "D-450 (modes.md §1): stop {in_cloud}; a prompt runs where the session is", async () => {
        await laptop.control.power("did_wake");
        await laptop.control.network(true);
        await laptop.waitConnected();
        await waitFor("the terminal says the session stays on the cloud machine", () => (count(IN_CLOUD_IDLE) === 1 && count(STAYS) === 2 ? true : undefined), { timeoutMs: 30_000 });
        await waitFor("the session offers Switch to laptop", async (seen) => {
          const x = await phone.session(sessionId);
          seen.value = x;
          return x.canSwitchToLaptop === true && x.where === "cloud" ? true : undefined;
        }, { timeoutMs: 30_000 });
        const { prompt } = await promptWhenAccepted(sessionId, "fake:echo a phone prompt after the wake");
        expect((await turnOf(sessionId, prompt.promptId)).deviceId, "the prompt runs on the cloud machine").toBe(machineId);
        expect(tuiStarts(sessionId).length, "claude did not start again in the terminal").toBe(2);
      });

      const starts = () => provider.requests.filter((r) => r.path === "/start").length;
      const startsBefore = starts();
      await step("the cloud machine stops by itself; the session stays there and the terminal hears nothing", "D-450 (modes.md §1, §8): an idle exit moves nothing", async () => {
        const said = logText();
        // The machine releases the idle session after leaseIdleReleaseMs (30 s), then exits IDLE_EXIT_S later.
        await waitFor("the cloud machine is stopped", async (seen) => {
          const m = await phone.machine();
          seen.value = m;
          return m.state === "stopped" ? true : undefined;
        }, { timeoutMs: HANDOFF_MS + 60_000 });
        await sleep(5_000);
        const ss = await phone.session(sessionId);
        expect([ss.state, ss.where, ss.lastHolderDeviceId, ss.lease, ss.canSwitchToLaptop], "at rest on the stopped machine, and the page still offers the switch").toEqual(["idle", "cloud", machineId, null, true]);
        expect(logText(), "the terminal was told nothing").toBe(said);
        expect(tuiStarts(sessionId).length, "claude did not start again in the terminal").toBe(2);
      });

      await step("Switch to laptop brings it back into the same terminal; the machine stays stopped", "bring-back with no lease to revoke (handoff.md §6); §2.2 A5", async () => {
        expect((await phone.switchToLaptop(sessionId, "turn_end")).status, "Switch to laptop is accepted").toBe(202);
        await waitFor("the wrapper restarted claude -r <id>", () => (tuiStarts(sessionId).length > 2 ? true : undefined), { timeoutMs: HANDOFF_MS });
        expect(tuiStarts(sessionId).map((c) => c.args)).toEqual([`--resume ${sessionId}`, again(sessionId), again(sessionId)]);
        expect(wrapper.running, "the same wrapper (terminal) is still running").toBe(true);
        await waitFor("the laptop holds the session as tui again", async (seen) => (count(TUI_READY) === 3 && (await heldInTerminal(sessionId, seen)) ? true : undefined), {
          timeoutMs: 30_000,
        });
        expect(staleShown(), "the terminal showed the stale text, which says to exit").toBe(false);
        expect(returningLines(), "the terminal says once per return that the session continues there").toBe(2);
        const handoffs = eventsOf(await phone.allEvents(sessionId), "handoff");
        expect(handoffs.at(-1)?.data, "the return after the idle exit").toMatchObject({ from: { deviceId: machineId, where: "cloud" }, to: { deviceId: laptopId, where: "laptop" }, reason: "bring_back" });
        expect((await phone.session(sessionId)).canSwitchToLaptop, "nothing left to switch").toBeUndefined();
        expect([(await phone.machine()).state, starts()], "the switch started no machine").toEqual(["stopped", startsBefore]);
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
  }, 600_000);
});
