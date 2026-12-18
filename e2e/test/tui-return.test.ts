// SHOULD (handoff.md §5, §7 and §10, agents.md §4.4–§4.5): a session open in `lunafold claude` on the laptop moves to
// the cloud machine while the laptop sleeps, runs a turn there, and comes back into the same terminal when the laptop
// wakes: the router grants it back as `tui` and the wrapper restarts `claude -r <id>`. Twice: the second time the
// laptop's registration of the session is the one it sent before it slept, and the laptop wakes only after the machine
// gave the idle session back (leaseIdleReleaseMs). Then once more through a mode switch while the laptop stays awake
// (cloud, a phone prompt, the machine's idle release, auto). Last, the terminal window closes (SIGHUP to the wrapper)
// and a phone prompt runs in the laptop's daemon (modes.md §5.7, §7). The stand-in claude plays the TUI (stubs.ts
// FAKE_TUI_ENV): it registers itself as claude does, runs the SessionStart hook, then idles (it never runs SessionEnd).
import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { HttpError } from "../src/http.ts";
import { harnessEnv } from "../src/paths.ts";
import { ManagedProcess } from "../src/proc.ts";
import { agentText, eventsOf, findTranscript, localTree, step } from "../src/scenario.ts";
import { startStack } from "../src/stack.ts";
import { FAKE_TUI_ENV, FAKE_TUI_PIDS } from "../src/stubs.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const SYNC_MS = 60_000;
const HANDOFF_MS = 90_000;
const TUI_READY = "lunafold e2e: fake claude TUI on session";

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
    const tuiStarts = (id: string) => stubs.calls().filter((c) => c.tool === "claude" && (c.args === `--resume ${id}` || c.args === `-r ${id}`));
    const tuisReady = () => (existsSync(wrapperLog) ? readFileSync(wrapperLog, "utf8").split(TUI_READY).length - 1 : 0);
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
      await waitFor("the first turn ran on the laptop", async (seen) => {
        const ss = await phone.session(id);
        seen.value = ss;
        return ss.state === "idle" && ss.lastHolderDeviceId === laptopId && ss.where === "laptop" ? true : undefined;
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
        return tuisReady() === 1 && (await heldInTerminal(sessionId, seen)) ? true : undefined;
      }, { timeoutMs: 60_000 });
      expect(tuiStarts(sessionId).map((c) => c.args)).toEqual([`--resume ${sessionId}`]);
      return p;
    });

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

        await step(`round ${round}: the laptop wakes; the session comes back into the same terminal`, "handoff.md §5 (lease.granted kind tui), §2.2 and A5 (wrapper restart)", async () => {
          await laptop.control.power("did_wake");
          await laptop.control.network(true);
          await laptop.waitConnected();
          await waitFor("the wrapper restarted claude -r <id>", () => (tuiStarts(sessionId).length > round ? true : undefined), { timeoutMs: HANDOFF_MS });
          expect(tuiStarts(sessionId).map((c) => c.args)).toEqual([`--resume ${sessionId}`, ...Array.from({ length: round }, () => `-r ${sessionId}`)]);
          expect(wrapper.running, "the same wrapper (terminal) is still running").toBe(true);
          await waitFor("the laptop holds the session as tui again", async (seen) => (tuisReady() === round + 1 && (await heldInTerminal(sessionId, seen)) ? true : undefined), {
            timeoutMs: 30_000,
          });
          const handoffs = eventsOf(await phone.allEvents(sessionId), "handoff");
          expect(handoffs.at(-1)?.data).toMatchObject({ from: { deviceId: machineId, where: "cloud" }, to: { deviceId: laptopId, where: "laptop" } });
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

      await step("round 3: back to auto; the session comes back into the same terminal", "handoff.md §7 (cloud → auto with the laptop present behaves like §5)", async () => {
        await phone.setMode("auto");
        await waitFor("the wrapper restarted claude -r <id>", () => (tuiStarts(sessionId).length > 3 ? true : undefined), { timeoutMs: HANDOFF_MS });
        expect(wrapper.running, "the same wrapper (terminal) is still running").toBe(true);
        await waitFor("the laptop holds the session as tui again", async (seen) => (tuisReady() === 4 && (await heldInTerminal(sessionId, seen)) ? true : undefined), {
          timeoutMs: 30_000,
        });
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
