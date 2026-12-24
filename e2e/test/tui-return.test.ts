// SHOULD (handoff.md §5-§6 and §10, agents.md §4.4-§4.5, modes.md §1, §4.1): a session open in `lunafold claude` on the
// laptop. A sleep and a wake with the session at rest change nothing for the terminal, which hears nothing (D-454). Then
// the laptop sleeps, the phone prompts and one Continue puts the session on the cloud machine, which runs the turn. When
// the laptop wakes the session stays there (D-450): the daemon stops the terminal's out-of-date claude with stop
// {in_cloud}, the terminal says so, and nothing comes back by itself. "Switch to laptop" (bring-back) then grants it back
// as `tui` and the wrapper restarts `claude -r <id>` in the same terminal. Twice: the second time the laptop's
// registration of the session is the one it sent before it slept, and the laptop wakes only after the machine gave the
// idle session back (leaseIdleReleaseMs), so the switch has no lease to revoke. Then once more while the laptop stays
// awake: the owner picks the cloud machine (run-on), the terminal says that the session moved, and after the laptop's
// next welcome that it stays there, until the switch. Each return prints the returning text, never the stale text that
// says to exit (agents.md §4.4). Then the terminal window closes (SIGHUP to the wrapper) and a phone prompt runs in the
// laptop's daemon (modes.md §5.7, §7). Round 4: Switch to laptop for the end of a running reply, then the laptop sleeps
// before that end: the pick stands and the session waits (D-452). A new terminal closes while the laptop is awake but
// offline; at the reconnect the router grants the session back to that terminal before the laptop's registration says it
// closed, and the laptop hands it on with no error, so a phone prompt runs in its daemon (handoff.md §2.2 A5). Round 5: a
// new terminal closes while the laptop's network is down without a sleep; when the welcome confirms the terminal's
// suspended lease, the laptop gives it back, so a phone prompt runs in its daemon (modes.md §5.5, §5.7). Round 6: the
// owner stops the machine, where the session stays; at the switch the laptop's daemon dies between the return's stop and
// its restart; the wrapper registers again with the stopped session and the new daemon, which gets no grant to bring it
// back, gives the terminal the stale text (agents.md §4.4, config.md §3 WrapperHello). Round 7: a prompt from the phone
// while the laptop sleeps waits, and runs once in the laptop's daemon after the wake; the terminal says how to go on. The
// stand-in claude plays the TUI (stubs.ts FAKE_TUI_ENV): it registers itself as claude does, runs the SessionStart hook,
// then idles (it never runs SessionEnd).
import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { HttpError } from "../src/http.ts";
import { harnessEnv } from "../src/paths.ts";
import { ManagedProcess } from "../src/proc.ts";
import { agentText, continueOnMachine, eventsOf, findTranscript, localTree, step, waitsForLaptop } from "../src/scenario.ts";
import { LAPTOP_NAME, MACHINE_NAME, startStack } from "../src/stack.ts";
import { FAKE_TUI_ENV, FAKE_TUI_PIDS, FAKE_TUI_SLOW_STOP_ENV } from "../src/stubs.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const SYNC_MS = 60_000;
const HANDOFF_MS = 90_000;
const TUI_READY = "lunafold e2e: fake claude TUI on session";
/** agents.md §4.4: the in_cloud stop's text and, with no terminal to ask on (stdin is a pipe here), the kept-there text. */
const IN_CLOUD = "Lunafold: this session is on the cloud machine. It stays there until you switch it to this laptop.";
const STAYS = 'Lunafold: the session stays on the cloud machine. "Switch to laptop" on the web page brings it back into this terminal.';

if (gate.binaries === null) {
  it.skip(`terminal round trip waits for: ${gate.missing.join("; ")}`, () => {});
}

describe.skipIf(gate.binaries === null)("terminal round trip: lunafold claude → sleep → Continue → cloud → wake → Switch → same terminal", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));

  it("restarts claude -r <id> in the wrapper each time the owner brings the session back", async () => {
    const s = stack();
    const { laptop, stubs, provider } = s;
    const bin = gate.binaries;
    if (laptop === null || stubs === null || provider === null || bin === null) throw new Error("the stack has no devices");
    const phone = s.phone;
    const laptopId = s.boot.laptop.device.deviceId;
    const machineId = s.machine.device.deviceId;
    const wrapperLog = join(s.logsDir, "wrapper.log");
    /** The terminal's `claude`, started again by its wrapper: nobody types it, so it names the mode (agents.md §2.4). */
    const again = (id: string) => `--permission-mode default -r ${id}`;
    const tuiStarts = (id: string) => stubs.calls().filter((c) => c.tool === "claude" && (c.args === `--resume ${id}` || c.args === again(id)));
    const logText = (log = wrapperLog) => (existsSync(log) ? readFileSync(log, "utf8") : "");
    const tuisReady = (log = wrapperLog) => logText(log).split(TUI_READY).length - 1;
    /** agents.md §4.4: the line a return prints in the terminal; the stale text would tell the user to exit. */
    const returningLines = () => (logText().match(/Lunafold: this session continued on [^\r\n]+; continuing here with its work\./g) ?? []).length;
    const staleShown = () => logText().includes("so this copy is out of date");
    /** How often the terminal said the session stays on the cloud machine (stop in_cloud, then the kept-there text). */
    const inCloudLines = () => Math.min(logText().split(IN_CLOUD).length - 1, logText().split(STAYS).length - 1);
    /**
     * D-450: after the laptop's welcome the session stays on the cloud machine: the terminal says so for the n-th time,
     * claude does not start again, and the session offers Switch to laptop; held a while, nothing moves.
     */
    const staysInCloud = async (n: number) => {
      await waitFor("the terminal says the session stays on the cloud machine", () => (inCloudLines() === n ? true : undefined), { timeoutMs: HANDOFF_MS });
      await waitFor("the session offers Switch to laptop", async (seen) => {
        const ss = await phone.session(sessionId);
        seen.value = ss;
        return ss.canSwitchToLaptop === true && ss.where === "cloud" && ss.lastHolderDeviceId === machineId ? true : undefined;
      }, { timeoutMs: 30_000 });
      const until = Date.now() + 3_000;
      while (Date.now() < until) {
        expect(tuiStarts(sessionId).length, "claude did not start again in the terminal").toBe(n);
        expect((await phone.session(sessionId)).where, "the session stays on the cloud machine").toBe("cloud");
        await sleep(500);
      }
      expect(wrapper.running, "the terminal stays open").toBe(true);
      expect(staleShown(), "the terminal showed the stale text, which says to exit").toBe(false);
    };
    const heldInTerminal = async (id: string, seen: { value?: unknown }) => {
      const ss = await phone.session(id);
      seen.value = ss;
      const a = ss.attached as { deviceId?: string; wrapped?: boolean } | null;
      return ss.state === "idle" && ss.kind === "tui" && ss.runnerDeviceId === laptopId && ss.where === "laptop" && a?.deviceId === laptopId && a.wrapped === true;
    };

    await step("the laptop is online and present", "N1, N2, N3, N5; router presence (modes.md §2)", async () => {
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

    const sleepLaptop = async () => {
      // The terminal's registration reached the router before the laptop sleeps (registration passes, stream.md §7.5).
      await sleep(3_000);
      await laptop.control.power("will_sleep");
      await laptop.control.network(false);
    };
    const wakeLaptop = async () => {
      await laptop.control.power("did_wake");
      await laptop.control.network(true);
      await laptop.waitConnected();
    };
    const pickMachine = async () => expect((await phone.runOn(sessionId, machineId)).status, "the pick of the machine is accepted").toBe(202);

    const promptWhenAccepted = (text: string) =>
      waitFor("the router takes the prompt (no open_in_terminal)", async (seen) => {
        try {
          return (await phone.prompt(sessionId, text)).prompt.promptId;
        } catch (err) {
          if (!(err instanceof HttpError) || err.status !== 409) throw err;
          seen.value = err.message;
          return undefined;
        }
      }, { timeoutMs: 30_000 });
    /** The turn that says `text` ran and ended on the machine, or (`acp`) in the laptop's daemon. */
    const ran = (text: string, where: "cloud" | "laptop") =>
      waitFor(`the turn ran on the ${where === "cloud" ? "machine" : "laptop, in its daemon"}`, async (seen) => {
        const ss = await phone.session(sessionId);
        seen.value = ss;
        if (ss.state !== "idle" || ss.kind !== "acp" || ss.where !== where || ss.lastHolderDeviceId !== (where === "cloud" ? machineId : laptopId)) return undefined;
        return agentText(await phone.allEvents(sessionId)).includes(text) ? true : undefined;
      }, { timeoutMs: HANDOFF_MS });

    /** The machine released the session after its turn (idle release, leaseIdleReleaseMs = 30 s): nobody holds it. */
    const machineReleased = () =>
      waitFor("the machine released the idle session", async (seen) => {
        const ss = await phone.session(sessionId);
        seen.value = ss;
        return ss.runnerDeviceId === null && ss.where === "cloud" && ss.lastHolderDeviceId === machineId ? true : undefined;
      }, { timeoutMs: HANDOFF_MS });

    const terminals: ManagedProcess[] = [];
    /** `lunafold claude --resume <id>` in a new terminal, once the laptop holds the session as tui in it. */
    const openTerminal = async (logFile: string, extraEnv: Record<string, string> = {}) => {
      const p = new ManagedProcess("wrapper", {
        command: bin.lunafold,
        args: ["claude", "--resume", sessionId],
        env: { ...laptop.env(), [FAKE_TUI_ENV]: bin.lunafold, ...extraEnv },
        cwd: laptop.spacePath,
        logFile,
      });
      terminals.push(p);
      await waitFor("the laptop holds the session as tui in a wrapped terminal", async (seen) => {
        if (!p.running) throw new Error(`the wrapper exited (${JSON.stringify(p.exit)}); see ${logFile}`);
        return tuisReady(logFile) === 1 && (await heldInTerminal(sessionId, seen)) ? true : undefined;
      }, { timeoutMs: 60_000 });
      return p;
    };
    /** Closing the window sends SIGHUP to the wrapper only (claude runs on the wrapper's own PTY). */
    const closeWindow = async (p: ManagedProcess) => {
      p.signal("SIGHUP");
      expect(await p.waitFor(15_000), "the wrapper exits on SIGHUP").not.toBeNull();
    };

    const wrapper = await step("the session is opened in `lunafold claude --resume` on the laptop", "agents.md §4.5 (local_resume, idle kind switch), §4.1 SessionStart hook", async () => {
      const p = await openTerminal(wrapperLog);
      expect(tuiStarts(sessionId).map((c) => c.args)).toEqual([`--resume ${sessionId}`]);
      return p;
    });
    /** Switch to laptop: the session comes back into the first terminal for the n-th time, with the machine's work. */
    const switchBack = async (n: number) => {
      const res = await phone.switchToLaptop(sessionId, "turn_end");
      expect(res.status, "Switch to laptop is accepted").toBe(202);
      await waitFor("the wrapper restarted claude -r <id>", () => (tuiStarts(sessionId).length > n ? true : undefined), { timeoutMs: HANDOFF_MS });
      expect(tuiStarts(sessionId).map((c) => c.args)).toEqual([`--resume ${sessionId}`, ...Array.from({ length: n }, () => again(sessionId))]);
      expect(wrapper.running, "the same wrapper (terminal) is still running").toBe(true);
      await waitFor("the laptop holds the session as tui again", async (seen) => (tuisReady() === n + 1 && (await heldInTerminal(sessionId, seen)) ? true : undefined), {
        timeoutMs: 30_000,
      });
      expect(staleShown(), "the terminal showed the stale text, which says to exit").toBe(false);
      expect(returningLines(), "the terminal says once per return that the session continues there").toBe(n);
      const handoffs = eventsOf(await phone.allEvents(sessionId), "handoff");
      expect(handoffs.at(-1)?.data).toMatchObject({ from: { deviceId: machineId, where: "cloud" }, to: { deviceId: laptopId, where: "laptop" }, reason: "bring_back" });
      // The restarted TUI resumes the machine's transcript and files (§2.2 runs before the restart).
      const lt = findTranscript(laptop.claudeConfigDir, sessionId);
      expect(lt !== null && readFileSync(lt, "utf8").includes(`hello from the cloud ${n}`), "the laptop transcript has the cloud turn").toBe(true);
    };

    try {
      await step("the laptop sleeps and wakes with the session at rest; the terminal hears nothing and keeps it", "D-454 (agents.md §4.4); handoff.md §9, §10", async () => {
        const said = logText();
        await sleepLaptop();
        expect((await phone.session(sessionId)).lease, "saved and given back at the sleep").toBeNull();
        await wakeLaptop();
        await sleep(3_000);
        const ss = await phone.session(sessionId);
        expect([ss.state, ss.where, (ss.attached as { wrapped?: boolean } | null)?.wrapped]).toEqual(["idle", "laptop", true]);
        expect(logText(), "the terminal was told nothing").toBe(said);
        expect(tuiStarts(sessionId).length, "claude did not start again in the terminal").toBe(1);
        expect(provider.requests.filter((r) => r.path === "/start"), "no machine started").toEqual([]);
      });

      for (const round of [1, 2]) {
        await step(`round ${round}: the laptop goes to sleep, then loses the network`, "test hooks will_sleep and network (A3); handoff.md §3", () => sleepLaptop());

        await step(`round ${round}: the phone prompts and taps Continue; the turn runs on the cloud machine`, "router prompt (modes.md §7), run-on (§4.1, D-452), machine start, runner", async () => {
          await promptWhenAccepted(`fake:write notes/cloud-${round}.md written on the cloud machine\nfake:echo hello from the cloud ${round}`);
          await continueOnMachine(phone, sessionId, machineId);
          await ran(`hello from the cloud ${round}`, "cloud");
        });

        if (round === 2) {
          await step("round 2: the machine gives the idle session back while the laptop still sleeps", "modes.md §5.7 (leaseIdleReleaseMs)", () => machineReleased());
        }

        await step(`round ${round}: the laptop wakes; the session stays on the cloud machine and the terminal says so`, "D-450 (modes.md §1, handoff.md §5); daemon stop {in_cloud} (agents.md §4.5)", async () => {
          await wakeLaptop();
          await staysInCloud(round);
        });

        await step(`round ${round}: Switch to laptop; the session comes back into the same terminal`, "bring-back (handoff.md §6, lease.granted kind tui), §2.2 and A5 (wrapper restart)", async () => {
          if (round === 2) expect((await phone.session(sessionId)).runnerDeviceId, "no lease to revoke: the machine released the session").toBeNull();
          await switchBack(round);
          await waitFor("the cloud's file reached the laptop", () => (localTree(laptop.spacePath).has(`notes/cloud-${round}.md`) ? true : undefined), { timeoutMs: SYNC_MS });
        });
      }

      await step("round 3: the laptop stays awake and the owner picks the cloud machine; the terminal says that the session moved; a phone prompt runs there", "run-on (modes.md §4.1, D-452); lease_lost banner (agents.md §4.4, D-454); router prompt (§7)", async () => {
        await pickMachine();
        await waitFor("the terminal says that the session moved", () => (logText().includes(`Lunafold: this session moved to ${MACHINE_NAME}; this terminal no longer runs it.`) ? true : undefined), { timeoutMs: 30_000 });
        await promptWhenAccepted("fake:echo hello from the cloud 3");
        await ran("hello from the cloud 3", "cloud");
      });

      await step("round 3: the machine gives the idle session back", "modes.md §5.7 (leaseIdleReleaseMs)", () => machineReleased());

      await step("round 3: the laptop connects again; the session stays on the cloud machine and the terminal says so", "D-450; daemon stop {in_cloud} after a welcome (agents.md §4.5)", async () => {
        await laptop.control.network(false);
        await laptop.control.network(true);
        await laptop.waitConnected();
        await staysInCloud(3);
      });

      await step("round 3: Switch to laptop; the session comes back into the same terminal", "bring-back (handoff.md §6), §2.2 and A5 (wrapper restart)", () => switchBack(3));

      await step("the terminal window closes; a phone prompt runs in the laptop's daemon", "agents.md §4.5; modes.md §5.7 (no idle terminal lease), §7", async () => {
        await closeWindow(wrapper);
        await promptWhenAccepted("fake:echo hello from the daemon");
        await ran("hello from the daemon", "laptop");
      });

      const terminal4 = await step("round 4: the session is opened in a new `lunafold claude --resume`", "agents.md §4.5 (local_resume, idle kind switch)", () =>
        openTerminal(join(s.logsDir, "wrapper-4.log")),
      );

      await step("round 4: a reply runs on the cloud machine; Switch to laptop for its end, then the laptop goes to sleep and loses the network", "run-on, bring-back {when: turn_end} (modes.md §4.1); handoff.md §3", async () => {
        await pickMachine();
        await promptWhenAccepted("fake:sleep 25000\nfake:echo hello from the cloud 4");
        await waitFor("the reply runs on the machine", async (seen) => {
          const ss = await phone.session(sessionId);
          seen.value = ss;
          return ss.state === "running" && ss.runnerDeviceId === machineId ? true : undefined;
        }, { timeoutMs: HANDOFF_MS });
        const res = await phone.switchToLaptop(sessionId, "turn_end");
        expect([res.status, res.body.session?.switchAtTurnEnd], "the switch waits for the reply to end").toEqual([202, true]);
        await sleepLaptop();
      });

      await step("round 4: the reply ends on the cloud machine and the session waits for the laptop: the pick stands", "modes.md §4.1 (D-452)", async () => {
        await waitsForLaptop(phone, sessionId, machineId);
        const events = await phone.allEvents(sessionId);
        const ended = eventsOf(events, "turn.ended").at(-1);
        expect([ended?.deviceId, ended?.data.stopReason], "the reply was not cut").toEqual([machineId, "end_turn"]);
        await waitFor("the reply's text", async () => (agentText(await phone.allEvents(sessionId)).includes("hello from the cloud 4") ? true : undefined), { timeoutMs: 30_000 });
      });

      await step("round 4: the laptop wakes, still offline, and the terminal window closes", "agents.md §4.5 (SIGHUP unregisters the wrapper)", async () => {
        await laptop.control.power("did_wake");
        await closeWindow(terminal4);
      });

      await step("round 4: online again, the return finds the terminal gone and hands the session on with no error", "handoff.md §5 (tui grant at hello), §2.2 A5 (no wrapper)", async () => {
        const errors = eventsOf(await phone.allEvents(sessionId), "session.error").length;
        await laptop.control.network(true);
        await laptop.waitConnected();
        // The router grants the session back to the terminal it remembers at the laptop's hello, before the laptop's
        // registration says it closed; the laptop gives that tui lease back instead of failing it.
        const back = await waitFor("the laptop took the session back and gave the terminal's lease back", async (seen) => {
          const ss = await phone.session(sessionId);
          seen.value = ss;
          if (ss.state === "error") throw new Error(`the session is in error: ${JSON.stringify(ss)}`);
          return ss.runnerDeviceId === null && ss.lastHolderDeviceId === laptopId ? ss : undefined;
        }, { timeoutMs: HANDOFF_MS });
        expect(back.kind, "the router granted the session back to the closed terminal (tui)").toBe("tui");
        expect(back.attached, "the router knows no terminal has the session").toBeNull();
        expect(eventsOf(await phone.allEvents(sessionId), "session.error").length, "session.error events").toBe(errors);
      });

      await step("round 4: a phone prompt runs in the laptop's daemon", "modes.md §5.7, §7", async () => {
        await promptWhenAccepted("fake:echo hello from the daemon 4");
        await ran("hello from the daemon 4", "laptop");
      });

      const terminal5 = await step("round 5: the session is opened in a new `lunafold claude --resume`", "agents.md §4.5 (local_resume, idle kind switch)", () =>
        openTerminal(join(s.logsDir, "wrapper-5.log")),
      );

      await step("round 5: the network drops without a sleep and the terminal window closes; back online, a phone prompt runs in the laptop's daemon", "modes.md §5.5 (suspended leases), §5.7, §7", async () => {
        await laptop.control.network(false);
        await closeWindow(terminal5);
        await sleep(2_000);
        await laptop.control.network(true);
        await laptop.waitConnected();
        // The welcome confirms the terminal's lease, suspended while the socket was down; no terminal has the session any
        // more, so the laptop registers it without one and gives the lease back: the prompt is not held for a terminal.
        await promptWhenAccepted("fake:echo hello from the daemon 5");
        await ran("hello from the daemon 5", "laptop");
      });

      const slowStop = join(laptop.tmpDir, "fake-tui-term.log");
      const log6 = join(s.logsDir, "wrapper-6.log");
      const terminal6 = await step("round 6: the session is opened in a new `lunafold claude --resume` whose claude stops slowly", "agents.md §4.5; stubs.ts FAKE_TUI_SLOW_STOP_ENV", () =>
        openTerminal(log6, { [FAKE_TUI_SLOW_STOP_ENV]: slowStop }),
      );
      const startsBefore = tuiStarts(sessionId).length;

      await step("round 6: the owner picks the cloud machine and a phone prompt runs there; the machine gives the idle session back and the owner stops it: the session stays there", "run-on (D-452); modes.md §5.7, §8 (D-453); POST /v1/machine/stop (files-api.md §13)", async () => {
        await pickMachine();
        await promptWhenAccepted("fake:echo hello from the cloud 6");
        await ran("hello from the cloud 6", "cloud");
        await machineReleased();
        expect((await phone.machineAction("stop")).status, "the machine stop is accepted").toBe(202);
        await waitFor("the cloud machine is stopped", async (seen) => {
          const m = await phone.machine();
          seen.value = m;
          return m.state === "stopped" ? true : undefined;
        }, { timeoutMs: 60_000 });
        await sleep(3_000);
        const ss = await phone.session(sessionId);
        expect([ss.state, ss.where, ss.lease, ss.canSwitchToLaptop], "the stop gave the session to nobody").toEqual(["idle", "cloud", null, true]);
        expect(existsSync(slowStop), "nothing stopped the terminal's claude").toBe(false);
      });

      await step("round 6: Switch to laptop; the laptop's daemon dies between the return's stop and the restart, then starts again", "agents.md §4.4 (stop return), config.md §3 (WrapperHello stopped)", async () => {
        expect((await phone.switchToLaptop(sessionId)).status, "Switch to laptop is accepted").toBe(202);
        // The return's stop reached the terminal: its claude ignores SIGTERM, so the restart waits agentExitWaitMs.
        await waitFor("the return stopped the terminal's claude", () => (existsSync(slowStop) ? true : undefined), { timeoutMs: HANDOFF_MS, intervalMs: 100 });
        const daemon = laptop.daemon;
        if (daemon === null) throw new Error("the laptop has no daemon");
        daemon.signal("SIGKILL");
        expect(await daemon.waitFor(15_000), "the daemon dies").not.toBeNull();
        await laptop.start();
      });

      await step("round 6: the new daemon gives the terminal the stale text; a phone prompt runs in the laptop's daemon", "agents.md §4.4, modes.md §5.7, §7", async () => {
        await waitFor("the terminal shows the stale text after the returning line", () => {
          const t = logText(log6);
          const at = t.search(/Lunafold: this session continued on [^\r\n]+; continuing here with its work\./);
          return at >= 0 && t.indexOf("so this copy is out of date", at) > at ? true : undefined;
        }, { timeoutMs: 60_000 });
        expect(terminal6.running, "the terminal stays open").toBe(true);
        expect(tuiStarts(sessionId).length, "claude did not start again in the terminal").toBe(startsBefore);
        await promptWhenAccepted("fake:echo hello from the daemon 6");
        await ran("hello from the daemon 6", "laptop");
      });

      const log7 = join(s.logsDir, "wrapper-7.log");
      const terminal7 = await step("round 7: the session is opened in a new `lunafold claude --resume`", "agents.md §4.5 (local_resume, idle kind switch)", () => openTerminal(log7));

      await step("round 7: the laptop sleeps and the phone prompts: the prompt waits, then runs once in the laptop's daemon after the wake; the terminal says how to go on", "D-453 (modes.md §7), §5.2 item 7 (kind switch); agents.md §4.4", async () => {
        await sleepLaptop();
        const promptId = await promptWhenAccepted("fake:echo hello after the wake");
        expect((await waitsForLaptop(phone, sessionId, machineId)).queueLength, "the prompt waits").toBe(1);
        await wakeLaptop();
        await ran("hello after the wake", "laptop");
        const turns = eventsOf(await phone.allEvents(sessionId), "turn.started").filter((e) => e.data.promptId === promptId);
        expect(turns.map((e) => e.deviceId), "one turn, on the laptop").toEqual([laptopId]);
        const text = `Lunafold: this session is running on ${LAPTOP_NAME}. Exit, then run "lunafold claude --resume ${sessionId}" to continue here.`;
        await waitFor("the terminal says how to go on there", () => (logText(log7).includes(text) ? true : undefined), { timeoutMs: 30_000 });
        expect(terminal7.running, "the terminal stays open").toBe(true);
      });
    } finally {
      for (const t of terminals) await t.stop({ graceMs: 2_000, group: true });
      const pids = join(laptop.tmpDir, FAKE_TUI_PIDS);
      for (const pid of existsSync(pids) ? readFileSync(pids, "utf8").split("\n").filter((l) => l !== "") : []) {
        try {
          process.kill(Number(pid), "SIGKILL");
        } catch {
          // already gone
        }
      }
    }
  }, 900_000);
});
