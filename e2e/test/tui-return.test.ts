// SHOULD (handoff.md §5-§7 and §10, agents.md §4.4-§4.5, modes.md §4.1): a session open in `lunafold claude` on the
// laptop moves to the cloud machine while the laptop sleeps and runs a turn there. When the laptop wakes the session
// stays on the cloud machine (D-129): the daemon stops the terminal's out-of-date claude with stop {in_cloud}, the
// terminal says so, and nothing comes back by itself. "Switch to laptop" (bring-back) then grants it back as `tui` and
// the wrapper restarts `claude -r <id>` in the same terminal. Twice: the second time the laptop's registration of the
// session is the one it sent before it slept, and the laptop wakes only after the machine gave the idle session back
// (leaseIdleReleaseMs), so the switch has no lease to revoke. Then once more through a mode switch while the laptop
// stays awake (cloud, a phone prompt, the machine's idle release, auto: the session stays, then the switch). Each return
// prints the returning text, never the stale text that says to exit (agents.md §4.4). Then the terminal window closes
// (SIGHUP to the wrapper) and a phone prompt runs in the laptop's daemon (modes.md §5.7, §7). Round 4: a new terminal
// closes while the laptop is awake but offline and the session is on the machine, which the owner stops meanwhile (an
// accepted machine stop ends the stay, D-129); at the reconnect the router grants the session back to that terminal
// before the laptop's registration says it closed, and the laptop hands it on with no error, so a phone prompt runs in
// its daemon (handoff.md §2.2 A5). Round 5: a new terminal closes while the laptop's network is down without a sleep;
// when the welcome confirms the terminal's suspended lease, the laptop gives it back, so a phone prompt runs in its
// daemon (modes.md §5.5, §5.7). Round 6: the owner stops the machine while the laptop sleeps (the stay ends), and at the
// wake the laptop's daemon dies between the return's stop and its restart; the wrapper registers again with the stopped
// session and the new daemon, which gets no grant to bring it back, gives the terminal the stale text (agents.md §4.4,
// config.md §3 WrapperHello). The stand-in claude plays the TUI (stubs.ts FAKE_TUI_ENV): it registers itself as claude
// does, runs the SessionStart hook, then idles (it never runs SessionEnd).
import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { HttpError } from "../src/http.ts";
import { harnessEnv } from "../src/paths.ts";
import { ManagedProcess } from "../src/proc.ts";
import { agentText, eventsOf, findTranscript, localTree, step } from "../src/scenario.ts";
import { startStack } from "../src/stack.ts";
import { FAKE_TUI_ENV, FAKE_TUI_PIDS, FAKE_TUI_SLOW_STOP_ENV } from "../src/stubs.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";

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

describe.skipIf(gate.binaries === null)("terminal round trip: lunafold claude → sleep → cloud → wake → same terminal", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));

  it("restarts claude -r <id> in the wrapper each time the session comes back", async () => {
    const s = stack();
    const { laptop, stubs } = s;
    const bin = gate.binaries;
    if (laptop === null || stubs === null || s.provider === null || bin === null) throw new Error("the stack has no devices");
    const phone = s.phone;
    const laptopId = s.boot.laptop.device.deviceId;
    const machineId = s.machine.device.deviceId;
    const wrapperLog = join(s.logsDir, "wrapper.log");
    /** The terminal's `claude`, started again by its wrapper: nobody types it, so it names the mode (agents.md §2.4). */
    const again = (id: string) => `--permission-mode default -r ${id}`;
    const tuiStarts = (id: string) => stubs.calls().filter((c) => c.tool === "claude" && (c.args === `--resume ${id}` || c.args === again(id)));
    const logText = (log: string) => (existsSync(log) ? readFileSync(log, "utf8") : "");
    const tuisReady = (log = wrapperLog) => logText(log).split(TUI_READY).length - 1;
    /** agents.md §4.4: the line a return prints in the terminal; the stale text would tell the user to exit. */
    const returningLines = () => (logText(wrapperLog).match(/Lunafold: this session continued on [^\r\n]+; continuing here with its work\./g) ?? []).length;
    const staleShown = () => logText(wrapperLog).includes("so this copy is out of date");
    /** How often the terminal said the session stays on the cloud machine (stop in_cloud, then the kept-there text). */
    const inCloudLines = () => Math.min(logText(wrapperLog).split(IN_CLOUD).length - 1, logText(wrapperLog).split(STAYS).length - 1);
    /**
     * D-129: after the wake (or the change to auto) the session stays on the cloud machine: the terminal says so for the
     * n-th time, claude does not start again, and the session offers Switch to laptop; held a while, nothing moves.
     */
    const staysInCloud = async (n: number, starts: number) => {
      await waitFor("the terminal says the session stays on the cloud machine", () => (inCloudLines() === n ? true : undefined), { timeoutMs: HANDOFF_MS });
      await waitFor("the session offers Switch to laptop", async (seen) => {
        const ss = await phone.session(sessionId);
        seen.value = ss;
        return ss.canSwitchToLaptop === true && ss.where === "cloud" && ss.lastHolderDeviceId === machineId ? true : undefined;
      }, { timeoutMs: 30_000 });
      const until = Date.now() + 3_000;
      while (Date.now() < until) {
        expect(tuiStarts(sessionId).length, "claude did not start again in the terminal").toBe(starts);
        expect((await phone.session(sessionId)).where, "the session stays on the cloud machine").toBe("cloud");
        await new Promise((r) => setTimeout(r, 500));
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

    await step("the laptop is online and present, mode auto", "N1, N2, N3, N5; router presence (modes.md §2)", async () => {
      const mode = (await phone.web<{ mode: string }>("GET", "/v1/mode")).body.mode;
      if (mode !== "auto") await phone.setMode("auto");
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

    /** The machine released the session after its turn (idle release, leaseIdleReleaseMs = 30 s): nobody holds it. */
    const machineReleased = () =>
      waitFor("the machine released the idle session", async (seen) => {
        const ss = await phone.session(sessionId);
        seen.value = ss;
        return ss.runnerDeviceId === null && ss.where === "cloud" && ss.lastHolderDeviceId === machineId ? true : undefined;
      }, { timeoutMs: HANDOFF_MS });

    /** The owner stops the idle cloud machine (files-api.md §13): an accepted stop ends every stay (D-129). */
    const stopMachine = async () => {
      const res = await phone.machineAction("stop");
      expect(res.status, "the machine stop is accepted").toBe(202);
      await waitFor("the cloud machine is stopped", async (seen) => {
        const m = await phone.machine();
        seen.value = m;
        return m.state === "stopped" ? true : undefined;
      }, { timeoutMs: 60_000 });
    };

    /** `lunafold claude --resume <id>` in a new terminal, once the laptop holds the session as tui in it. */
    const openTerminal = async (logFile: string, extraEnv: Record<string, string> = {}) => {
      const p = new ManagedProcess("wrapper", {
        command: bin.lunafold,
        args: ["claude", "--resume", sessionId],
        env: { ...laptop.env(), [FAKE_TUI_ENV]: bin.lunafold, ...extraEnv },
        cwd: laptop.spacePath,
        logFile,
      });
      await waitFor("the laptop holds the session as tui in a wrapped terminal", async (seen) => {
        if (!p.running) throw new Error(`the wrapper exited (${JSON.stringify(p.exit)}); see ${logFile}`);
        return tuisReady(logFile) === 1 && (await heldInTerminal(sessionId, seen)) ? true : undefined;
      }, { timeoutMs: 60_000 });
      return p;
    };

    const wrapper = await step("the session is opened in `lunafold claude --resume` on the laptop", "agents.md §4.5 (local_resume, idle kind switch), §4.1 SessionStart hook", async () => {
      const p = await openTerminal(wrapperLog);
      expect(tuiStarts(sessionId).map((c) => c.args)).toEqual([`--resume ${sessionId}`]);
      return p;
    });
    let second: ManagedProcess | null = null;
    let fifth: ManagedProcess | null = null;
    let sixth: ManagedProcess | null = null;

    try {
      for (const round of [1, 2]) {
        await step(`round ${round}: the laptop goes to sleep, then loses the network`, "test hooks will_sleep and network (A3); handoff.md §3", async () => {
          // The terminal's registration reached the router before the laptop sleeps (registration passes, stream.md §7.5).
          await new Promise((r) => setTimeout(r, 3_000));
          await laptop.control.power("will_sleep");
          await laptop.control.network(false);
        });

        await step(`round ${round}: the phone prompts; the turn runs on the cloud machine`, "router prompt (modes.md §7), machine start, runner", async () => {
          await waitFor("the router takes the prompt (no open_in_terminal once the laptop is away)", async (seen) => {
            try {
              await phone.prompt(sessionId, `fake:write notes/cloud-${round}.md written on the cloud machine\nfake:echo hello from the cloud ${round}`);
              return true;
            } catch (err) {
              if (!(err instanceof HttpError) || err.status !== 409) throw err;
              seen.value = err.message;
              return undefined;
            }
          }, { timeoutMs: 30_000 });
          await waitFor("the turn ran on the machine", async (seen) => {
            const ss = await phone.session(sessionId);
            seen.value = ss;
            if (ss.state !== "idle" || ss.where !== "cloud" || ss.lastHolderDeviceId !== machineId) return undefined;
            return agentText(await phone.allEvents(sessionId)).includes(`hello from the cloud ${round}`) ? true : undefined;
          }, { timeoutMs: HANDOFF_MS });
        });

        if (round === 2) {
          await step("round 2: the machine gives the idle session back while the laptop still sleeps", "modes.md §5.7 (leaseIdleReleaseMs)", () => machineReleased());
        }

        await step(`round ${round}: the laptop wakes; the session stays on the cloud machine and the terminal says so`, "D-129 (modes.md §4.1, handoff.md §5); daemon stop {in_cloud} (agents.md §4.5)", async () => {
          await laptop.control.power("did_wake");
          await laptop.control.network(true);
          await laptop.waitConnected();
          await staysInCloud(round, round);
        });

        await step(`round ${round}: Switch to laptop; the session comes back into the same terminal`, "bring-back (handoff.md §6, lease.granted kind tui), §2.2 and A5 (wrapper restart)", async () => {
          if (round === 2) expect((await phone.session(sessionId)).runnerDeviceId, "no lease to revoke: the machine released the session").toBeNull();
          const res = await phone.switchToLaptop(sessionId, "turn_end");
          expect(res.status, "Switch to laptop is accepted").toBe(202);
          await waitFor("the wrapper restarted claude -r <id>", () => (tuiStarts(sessionId).length > round ? true : undefined), { timeoutMs: HANDOFF_MS });
          expect(tuiStarts(sessionId).map((c) => c.args)).toEqual([`--resume ${sessionId}`, ...Array.from({ length: round }, () => again(sessionId))]);
          expect(wrapper.running, "the same wrapper (terminal) is still running").toBe(true);
          await waitFor("the laptop holds the session as tui again", async (seen) => (tuisReady() === round + 1 && (await heldInTerminal(sessionId, seen)) ? true : undefined), {
            timeoutMs: 30_000,
          });
          expect(staleShown(), "the terminal showed the stale text, which says to exit").toBe(false);
          expect(returningLines(), "the terminal says once per return that the session continues there").toBe(round);
          const handoffs = eventsOf(await phone.allEvents(sessionId), "handoff");
          expect(handoffs.at(-1)?.data).toMatchObject({ from: { deviceId: machineId, where: "cloud" }, to: { deviceId: laptopId, where: "laptop" }, reason: "bring_back" });
          // The restarted TUI resumes the machine's transcript and files (§2.2 runs before the restart).
          const lt = findTranscript(laptop.claudeConfigDir, sessionId);
          expect(lt !== null && readFileSync(lt, "utf8").includes(`hello from the cloud ${round}`), "the laptop transcript has the cloud turn").toBe(true);
          await waitFor("the cloud's file reached the laptop", () => (localTree(laptop.spacePath).has(`notes/cloud-${round}.md`) ? true : undefined), { timeoutMs: SYNC_MS });
        });
      }

      const promptWhenAccepted = (text: string) =>
        waitFor("the router takes the prompt (no open_in_terminal)", async (seen) => {
          try {
            await phone.prompt(sessionId, text);
            return true;
          } catch (err) {
            if (!(err instanceof HttpError) || err.status !== 409) throw err;
            seen.value = err.message;
            return undefined;
          }
        }, { timeoutMs: 30_000 });

      await step("round 3: cloud mode with the laptop awake; the phone prompts; the turn runs on the cloud machine", "modes.md §9 (auto → cloud), router prompt (§7)", async () => {
        await phone.setMode("cloud");
        await promptWhenAccepted("fake:echo hello from the cloud 3");
        await waitFor("the turn ran on the machine", async (seen) => {
          const ss = await phone.session(sessionId);
          seen.value = ss;
          if (ss.state !== "idle" || ss.where !== "cloud" || ss.lastHolderDeviceId !== machineId) return undefined;
          return agentText(await phone.allEvents(sessionId)).includes("hello from the cloud 3") ? true : undefined;
        }, { timeoutMs: HANDOFF_MS });
      });

      await step("round 3: the machine gives the idle session back", "modes.md §5.7 (leaseIdleReleaseMs)", () => machineReleased());

      await step("round 3: back to auto; the session stays on the cloud machine and the terminal says so", "handoff.md §7 (cloud → auto moves no session the machine has run, D-129); daemon stop {in_cloud} when the mode becomes auto", async () => {
        await phone.setMode("auto");
        await staysInCloud(3, 3);
      });

      await step("round 3: Switch to laptop; the session comes back into the same terminal", "bring-back (handoff.md §6), §2.2 and A5 (wrapper restart)", async () => {
        const res = await phone.switchToLaptop(sessionId, "turn_end");
        expect(res.status, "Switch to laptop is accepted").toBe(202);
        await waitFor("the wrapper restarted claude -r <id>", () => (tuiStarts(sessionId).length > 3 ? true : undefined), { timeoutMs: HANDOFF_MS });
        expect(wrapper.running, "the same wrapper (terminal) is still running").toBe(true);
        await waitFor("the laptop holds the session as tui again", async (seen) => (tuisReady() === 4 && (await heldInTerminal(sessionId, seen)) ? true : undefined), {
          timeoutMs: 30_000,
        });
        expect(staleShown(), "the terminal showed the stale text, which says to exit").toBe(false);
        expect(returningLines(), "the terminal says once per return that the session continues there").toBe(3);
        const lt = findTranscript(laptop.claudeConfigDir, sessionId);
        expect(lt !== null && readFileSync(lt, "utf8").includes("hello from the cloud 3"), "the laptop transcript has the cloud turn").toBe(true);
      });

      await step("the terminal window closes; a phone prompt runs in the laptop's daemon", "agents.md §4.5; modes.md §5.7 (no idle terminal lease), §7", async () => {
        // Closing the window sends SIGHUP to the wrapper only (claude runs on the wrapper's own PTY).
        wrapper.signal("SIGHUP");
        expect(await wrapper.waitFor(15_000), "the wrapper exits on SIGHUP").not.toBeNull();
        await promptWhenAccepted("fake:echo hello from the daemon");
        await waitFor("the turn ran in the laptop's daemon", async (seen) => {
          const ss = await phone.session(sessionId);
          seen.value = ss;
          if (ss.state !== "idle" || ss.kind !== "acp" || ss.where !== "laptop" || ss.lastHolderDeviceId !== laptopId) return undefined;
          return agentText(await phone.allEvents(sessionId)).includes("hello from the daemon") ? true : undefined;
        }, { timeoutMs: HANDOFF_MS });
      });

      second = await step("round 4: the session is opened in a new `lunafold claude --resume`", "agents.md §4.5 (local_resume, idle kind switch)", () =>
        openTerminal(join(s.logsDir, "wrapper-4.log")),
      );
      const terminal4 = second;

      await step("round 4: the laptop goes to sleep, then loses the network; the turn of a phone prompt runs on the cloud machine", "handoff.md §3, router prompt (modes.md §7)", async () => {
        await new Promise((r) => setTimeout(r, 3_000));
        await laptop.control.power("will_sleep");
        await laptop.control.network(false);
        await promptWhenAccepted("fake:echo hello from the cloud 4");
        await waitFor("the turn ran on the machine", async (seen) => {
          const ss = await phone.session(sessionId);
          seen.value = ss;
          if (ss.state !== "idle" || ss.where !== "cloud" || ss.lastHolderDeviceId !== machineId) return undefined;
          return agentText(await phone.allEvents(sessionId)).includes("hello from the cloud 4") ? true : undefined;
        }, { timeoutMs: HANDOFF_MS });
      });

      await step("round 4: the machine gives the idle session back", "modes.md §5.7 (leaseIdleReleaseMs)", () => machineReleased());

      await step("round 4: the owner stops the cloud machine, which ends the stay", "POST /v1/machine/stop (files-api.md §13); D-129 (modes.md §4.1, §8)", () => stopMachine());

      await step("round 4: the laptop wakes, still offline, and the terminal window closes", "agents.md §4.5 (SIGHUP unregisters the wrapper)", async () => {
        await laptop.control.power("did_wake");
        terminal4.signal("SIGHUP");
        expect(await terminal4.waitFor(15_000), "the wrapper exits on SIGHUP").not.toBeNull();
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
        await waitFor("the turn ran in the laptop's daemon", async (seen) => {
          const ss = await phone.session(sessionId);
          seen.value = ss;
          if (ss.state !== "idle" || ss.kind !== "acp" || ss.where !== "laptop" || ss.lastHolderDeviceId !== laptopId) return undefined;
          return agentText(await phone.allEvents(sessionId)).includes("hello from the daemon 4") ? true : undefined;
        }, { timeoutMs: HANDOFF_MS });
      });

      const ranInDaemon = (text: string) =>
        waitFor("the turn ran in the laptop's daemon", async (seen) => {
          const ss = await phone.session(sessionId);
          seen.value = ss;
          if (ss.state !== "idle" || ss.kind !== "acp" || ss.where !== "laptop" || ss.lastHolderDeviceId !== laptopId) return undefined;
          return agentText(await phone.allEvents(sessionId)).includes(text) ? true : undefined;
        }, { timeoutMs: HANDOFF_MS });

      fifth = await step("round 5: the session is opened in a new `lunafold claude --resume`", "agents.md §4.5 (local_resume, idle kind switch)", () =>
        openTerminal(join(s.logsDir, "wrapper-5.log")),
      );
      const terminal5 = fifth;

      await step("round 5: the network drops without a sleep and the terminal window closes; back online, a phone prompt runs in the laptop's daemon", "modes.md §5.5 (suspended leases), §5.7, §7", async () => {
        await laptop.control.network(false);
        terminal5.signal("SIGHUP");
        expect(await terminal5.waitFor(15_000), "the wrapper exits on SIGHUP").not.toBeNull();
        await new Promise((r) => setTimeout(r, 2_000));
        await laptop.control.network(true);
        await laptop.waitConnected();
        // The welcome confirms the terminal's lease, suspended while the socket was down; no terminal has the session any
        // more, so the laptop registers it without one and gives the lease back: the prompt is not held for a terminal.
        await promptWhenAccepted("fake:echo hello from the daemon 5");
        await ranInDaemon("hello from the daemon 5");
      });

      const slowStop = join(laptop.tmpDir, "fake-tui-term.log");
      const log6 = join(s.logsDir, "wrapper-6.log");
      sixth = await step("round 6: the session is opened in a new `lunafold claude --resume` whose claude stops slowly", "agents.md §4.5; stubs.ts FAKE_TUI_SLOW_STOP_ENV", () =>
        openTerminal(log6, { [FAKE_TUI_SLOW_STOP_ENV]: slowStop }),
      );
      const terminal6 = sixth;
      const startsBefore = tuiStarts(sessionId).length;

      await step("round 6: the laptop goes to sleep, then loses the network; the turn of a phone prompt runs on the cloud machine", "handoff.md §3, router prompt (modes.md §7)", async () => {
        await new Promise((r) => setTimeout(r, 3_000));
        await laptop.control.power("will_sleep");
        await laptop.control.network(false);
        await promptWhenAccepted("fake:echo hello from the cloud 6");
        await waitFor("the turn ran on the machine", async (seen) => {
          const ss = await phone.session(sessionId);
          seen.value = ss;
          if (ss.state !== "idle" || ss.where !== "cloud" || ss.lastHolderDeviceId !== machineId) return undefined;
          return agentText(await phone.allEvents(sessionId)).includes("hello from the cloud 6") ? true : undefined;
        }, { timeoutMs: HANDOFF_MS });
      });

      await step("round 6: the machine gives the idle session back; the owner stops it, which ends the stay", "modes.md §5.7; POST /v1/machine/stop (files-api.md §13), D-129", async () => {
        await machineReleased();
        await stopMachine();
      });

      await step("round 6: the laptop wakes; its daemon dies between the return's stop and the restart, then starts again", "agents.md §4.4 (stop return), config.md §3 (WrapperHello stopped)", async () => {
        await laptop.control.power("did_wake");
        await laptop.control.network(true);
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
        await ranInDaemon("hello from the daemon 6");
      });
    } finally {
      await wrapper.stop({ graceMs: 2_000, group: true });
      await second?.stop({ graceMs: 2_000, group: true });
      await fifth?.stop({ graceMs: 2_000, group: true });
      await sixth?.stop({ graceMs: 2_000, group: true });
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
