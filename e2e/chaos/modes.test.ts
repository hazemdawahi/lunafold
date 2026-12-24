// The five permission modes in hard moments (modes.md §6.1, D-374 to D-376): after every kill and every move a session
// is in the mode that the owner picked, or in one that asks where the contract says so. On the real binaries with the
// fake ACP agent, whose `fake:permission` asks in every mode but Auto mode and Bypass permissions, and which goes on
// after a resume in the mode of the transcript's last prompt where it is on offer, as Claude Code does. One stack for
// the file.
//
// Each round has every session in the middle of a reply, with one more prompt waiting behind it that asks for a
// permission. Then something is killed or moved, and nobody picks a mode. What ran since then says the mode three
// times: each prompt in the transcript names the one it ran in, the waiting prompt asked or did not, and the phone
// shows it.
//
// - M1 Killed, and it goes on where it was: the laptop loses power and starts again, the agents crash, the hub dies.
// - M2 The lid closes and he continues on the server, the server loses power, Switch to laptop: that takes along what was
//   picked on the server too.
// - M3 Gone for good: a laptop that never heard the last picks, so he continues on the server; then the server, and he
//   continues on the laptop, which goes on in what was picked on the server as well.
// - M4 The yes ends while the laptop is off with its own record of it: nothing runs unasked again, there neither. He moves
//   the sessions in the middle of a reply, there and back.
//
// Not covered: the real Claude Code; a session in a terminal (test/tui-return.test.ts); a laptop that has no network
// when the yes ends, which hears of it at its next contact (D-373); one that was frozen in the middle of a reply
// (sessions.test.ts S1a), whose agent goes on in its old mode for the moment until the daemon stops it.
import { execFileSync } from "node:child_process";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { OWNER_YES_MODES } from "../../contracts/ts/src/index.ts";
import { harnessEnv } from "../src/paths.ts";
import { ManagedProcess } from "../src/proc.ts";
import { continueOnMachine, eventsOf, findTranscript, step } from "../src/scenario.ts";
import { startStack, type Stack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";
import { groupsOf, killLaptop, signalGroups } from "./lib/power-faults.ts";
import { EXPIRY_MS, HANDOFF_MS, turnEnded, turnStarted } from "./lib/power-world.ts";
import { recoverAfterFailure } from "./lib/recover.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const BYPASS = "bypassPermissions";
const MODES = ["default", "acceptEdits", "plan", "auto", BYPASS];
/** Up to eight sessions are read side by side: more often would slow down the hub that they all wait for. */
const POLL_MS = 1_000;
/**
 * The project every session runs in, with standing instructions, as most have. It is a repository of its own: the run
 * folder can lie inside this one (e2e/.state), whose instructions would count for it otherwise.
 */
const PROJECT = "app";
const NO_START = { status: 503, code: "provider_error", message: "chaos: the server does not start again", retryable: true };

if (gate.binaries === null) {
  it.skip(`the permission modes in hard moments wait for: ${gate.missing.join("; ")}`, () => {});
}

type Side = "laptop" | "server";
interface Session {
  id: string;
  /** The mode it must be in: the owner's last pick, or `default` from where the contract makes it ask. */
  mode: string;
  /** The prompt that waits behind the reply. */
  waiting: string;
}

const asksIn = (mode: string) => !(OWNER_YES_MODES as readonly string[]).includes(mode);

/** The hub dies (SIGKILL to all of it) and starts again on what it stored. */
async function restartHub(s: Stack): Promise<void> {
  const dead = s.router.process;
  dead.killGroup("SIGKILL");
  await dead.wait();
  await dead.closeLog();
  const next = new ManagedProcess("router", dead.spec);
  s.router = { ...s.router, process: next, stop: async () => void (await next.stop({ graceMs: 10_000, group: true })) };
  const health = () => fetch(`${s.router.url}/v1/health`, { signal: AbortSignal.timeout(5_000) }).then((r) => r.ok || undefined, () => undefined);
  await waitFor("the hub to answer again", health, { timeoutMs: 90_000 });
}

describe.skipIf(gate.binaries === null)("the permission modes after every kill and move", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));
  let taps = 0;
  recoverAfterFailure(stack, {
    then: async (s) => {
      if ((await s.phone.machine()).state !== "ready") await s.phone.machineAction("start", {}, [200, 202, 409]);
    },
  });

  const world = () => {
    const s = stack();
    const { laptop, runner, provider, phone } = s;
    if (laptop === null || runner === null || provider === null) throw new Error("the stack has no devices");
    const deviceOf = { laptop: s.boot.laptop.device.deviceId, server: s.machine.device.deviceId };
    const online = (side: Side) =>
      waitFor(`the ${side} to be online`, async (seen) => {
        seen.value = (await phone.devices()).find((d) => d.deviceId === deviceOf[side])?.presence;
        return seen.value === "online" || undefined;
      }, { timeoutMs: HANDOFF_MS });
    return {
      s, laptop, provider, phone, online, deviceOf,

      /** The laptop is awake and has the project, and the yes stands. */
      ready: async () => {
        await online("laptop");
        const project = join(laptop.spacePath, PROJECT);
        if (!existsSync(project)) {
          execFileSync("git", ["init", "-q", "--template=", project]);
          writeFileSync(join(project, "CLAUDE.md"), "Answer in one line.\n");
        }
        await waitFor("the hub to have the project", async () => (await phone.tree(s.space.spaceId)).has(`${PROJECT}/CLAUDE.md`) || undefined, { timeoutMs: HANDOFF_MS });
        if ((await phone.status()).ownerYes === undefined) await phone.giveYes();
      },

      /**
       * A new session on `side` in each of `modes`, one after another: each start makes its device renew all its leases,
       * and it would give up one whose session the hub has not registered yet. The first one in Auto mode waits until he
       * trusts the project, whose instructions its second model reads as his word (D-379): one tap, on the laptop or on
       * the server, is for both.
       */
      open: async (modes: string[], side: Side): Promise<Session[]> => {
        const made: Session[] = [];
        for (const mode of modes) {
          const { requestId } = await phone.createSession(s.space.spaceId, "fake:echo hello", PROJECT, mode, deviceOf[side]);
          const id = await waitFor(`a session in ${mode} to start`, async (seen) => {
            const r = await phone.sessionRequest(requestId);
            seen.value = r;
            if (r.state === "failed") throw new Error(JSON.stringify(r.error));
            if (r.trust !== undefined) {
              taps += 1;
              expect([mode, taps, r.trust.groups]).toEqual(["auto", 1, [{ group: "instructions", count: 1, names: ["CLAUDE.md"] }]]);
              await phone.trustRequest(requestId, r.trust);
            }
            return r.sessionId ?? undefined;
          }, { timeoutMs: HANDOFF_MS });
          made.push({ id, mode, waiting: "" });
        }
        return made;
      },

      /** Every session is in the middle of `reply` on `side`, and one more prompt waits that asks for a permission. */
      busy: (all: Session[], side: Side, reply = "fake:sleep 900000") =>
        Promise.all(all.map(async (x) => {
          const { promptId } = (await phone.prompt(x.id, reply)).prompt;
          const started = await waitFor(`a reply in ${x.mode} to run`, async (seen) => {
            const events = await phone.allEvents(x.id);
            seen.value = events.slice(-3).map((e) => e.eventKey);
            // With the hub's own copy of the prompt: a device that dies before it sent one leaves nothing to go on from.
            return events.some((e) => e.type === "acp.update" && e.data.promptId === promptId) ? turnStarted(events, promptId) : undefined;
          }, { timeoutMs: HANDOFF_MS, intervalMs: POLL_MS });
          expect(started.deviceId, `the reply in ${x.mode} runs on the ${side}`).toBe(deviceOf[side]);
          x.waiting = (await phone.prompt(x.id, "fake:permission")).prompt.promptId;
        })),

      /** Ends the replies of `fake:elicit`, which nothing cut: an answer to that question of Claude's own opens no mode. */
      answer: (all: Session[]) =>
        Promise.all(all.map(async (x) => {
          const asked = await waitFor(`Claude's own question in the session in ${x.mode}`, async () => eventsOf(await phone.allEvents(x.id), "elicitation.requested").at(-1), { timeoutMs: HANDOFF_MS });
          await phone.web("POST", `/v1/sessions/${x.id}/elicitations/${String(asked.data.requestId)}`, { response: { action: "cancel" } });
        })),

      /** The waiting prompt ran on `side`, and it and whatever ran before it since `cut` ran in the session's mode. */
      goesOn: (all: Session[], side: Side, cut: number) =>
        Promise.all(all.map(async (x) => {
          let asked = false;
          const started = await waitFor(`the prompt that waited in the session in ${x.mode} to end`, async (seen) => {
            const events = await phone.allEvents(x.id);
            const start = turnStarted(events, x.waiting);
            seen.value = events.slice(-3).map((e) => e.eventKey);
            if (start === undefined) return undefined;
            const question = events.find((e) => e.type === "permission.requested" && e.seq > start.seq);
            if (question !== undefined && !asked) {
              asked = true;
              await phone.answerPermission(x.id, String(question.data.requestId), "reject");
            }
            return turnEnded(events, start.data.turnId).length > 0 ? start : undefined;
          }, { timeoutMs: 2 * EXPIRY_MS, intervalMs: POLL_MS });
          const transcript = findTranscript(side === "laptop" ? laptop.claudeConfigDir : runner.claudeConfigDir, x.id);
          const records = transcript === null ? [] : readFileSync(transcript, "utf8").split("\n").filter((l) => l !== "").map((l) => JSON.parse(l) as { permissionMode?: string; timestamp: string });
          const ran = records.filter((r) => r.permissionMode !== undefined && Date.parse(r.timestamp) > cut).map((r) => r.permissionMode);
          expect(
            { on: started.deviceId, asked, ranIn: [...new Set(ran)], shows: (await phone.session(x.id)).agentModeId },
            `the session that has to be in ${x.mode}`,
          ).toEqual({ on: deviceOf[side], asked: asksIn(x.mode), ranIn: [x.mode], shows: x.mode });
        })),

      /** The server loses power: SIGKILL to every process of it. */
      killServer: async () => {
        const server = provider.current;
        if (server?.pid === undefined) throw new Error("the server is not running");
        signalGroups(groupsOf(server.pid), "SIGKILL");
        await server.wait();
      },
      /** Its power is back: a server of his own starts by itself then, this one with Start. */
      startServer: async () => {
        const state = await waitFor("the hub to see that the server is gone", async () => {
          if (provider.current !== null) return "starting"; // by the hub: ready again a moment later, which a look at its state can miss
          const now = (await phone.machine()).state;
          return now === "ready" ? undefined : now;
        }, { timeoutMs: HANDOFF_MS });
        if (state !== "starting") await phone.machineAction("start", {}, [200, 202, 409]); // else the hub was faster
      },
      sleep: async () => {
        await laptop.control.power("will_sleep");
        await laptop.control.network(false);
      },
      wake: async () => {
        await laptop.control.power("did_wake");
        await laptop.control.network(true);
        await online("laptop");
      },
    };
  };

  it("M1 power loss on the laptop, a crash of the agents, a dead hub: each session goes on there in its mode", async () => {
    const w = world();
    await w.ready();
    const all = await w.open(MODES, "laptop");
    await step("the laptop loses power in the middle of a reply and starts again", "owner.json and pickedModeId (modes.md §6.1); hello of a new instance (§2)", async () => {
      await w.busy(all, "laptop");
      const cut = Date.now();
      await killLaptop(w.laptop);
      await w.laptop.start();
      await w.goesOn(all, "laptop", cut);
    });
    await step("the agents crash in the middle of a reply", "engine restartAgent: SessionMeta(picked) again (D-375)", async () => {
      const cut = Date.now();
      await w.busy(all, "laptop", "fake:sleep 3000\nfake:crash");
      await w.goesOn(all, "laptop", cut);
    });
    await step("the hub dies in the middle of a reply and starts again", "pickedModeId and the wish are stored with the session (D-374)", async () => {
      await w.busy(all, "laptop", "fake:elicit");
      const cut = Date.now();
      await restartHub(w.s);
      await w.online("laptop");
      await w.answer(all);
      await w.goesOn(all, "laptop", cut);
    });
  }, 600_000);

  it("M2 the lid closes, the server loses power, Switch to laptop: each session goes on in its mode", async () => {
    const w = world();
    await w.ready();
    const all = await w.open(MODES, "laptop");
    await step("the lid closes in the middle of a reply, and he continues on the server", "lease.granted pickedModeId to the server, which checks the yes itself (D-372, D-374)", async () => {
      await w.busy(all, "laptop");
      const cut = Date.now();
      await w.sleep();
      for (const x of all) await continueOnMachine(w.phone, x.id, w.deviceOf.server);
      await w.goesOn(all, "server", cut);
    });
    await step("the server loses power in the middle of a reply and starts again", "the runner's owner.json; a crash moves nothing (modes.md §1)", async () => {
      all.push(...(await w.open([...OWNER_YES_MODES], "server"))); // picked on the server
      await w.busy(all, "server");
      const cut = Date.now();
      await w.killServer();
      await w.startServer();
      await w.goesOn(all, "server", cut);
    });
    await step("the owner moves them to the laptop in the middle of a reply", "bring-back: his own move takes along what he picked on the server (modes.md §6.1)", async () => {
      await w.wake();
      await w.busy(all, "server");
      const cut = Date.now();
      for (const x of all) expect((await w.phone.switchToLaptop(x.id, "now")).status).toBe(202);
      await w.goesOn(all, "laptop", cut);
    });
  }, 600_000);

  it("M3 a device goes away for good: the last pick counts though it never heard it, and what was picked on the server goes along to the laptop that he picks", async () => {
    const w = world();
    await w.ready();
    const all = await w.open([BYPASS, "acceptEdits", "default", "acceptEdits", "auto", BYPASS], "laptop");
    await step("the laptop loses power, and he picks other modes meanwhile", "agent-mode while the dead holder's lease lasts: the wish goes with the next grant (files-api.md §10.9, D-378)", async () => {
      await w.busy(all, "laptop");
      const cut = Date.now();
      await killLaptop(w.laptop);
      for (const [i, mode] of ["default", "plan", BYPASS].entries()) {
        const x = all[i]!;
        expect((await w.phone.setAgentMode(x.id, mode)).status).toBe(202);
        x.mode = mode;
      }
      for (const x of all) await continueOnMachine(w.phone, x.id, w.deviceOf.server, EXPIRY_MS);
      await w.goesOn(all, "server", cut);
    });
    await step("the server goes away for good while the laptop is awake, and he continues there", "carryModes: his own move takes along what he picked on the server (D-374)", async () => {
      all.push(...(await w.open([...OWNER_YES_MODES], "server")));
      await w.laptop.start();
      await w.online("laptop");
      await w.busy(all, "server");
      const cut = Date.now();
      w.provider.refuseStart = NO_START;
      await w.killServer();
      for (const x of all) {
        await waitFor(`the session in ${x.mode} to wait and offer the laptop`, async (seen) => {
          const ss = await w.phone.session(x.id);
          seen.value = [ss.state, ss.pausedReason, ss.continueOn];
          return ss.state === "paused" && ss.pausedReason === "machine_start_failed" && ss.continueOn === w.deviceOf.laptop ? true : undefined;
        }, { timeoutMs: EXPIRY_MS + HANDOFF_MS });
        expect((await w.phone.runOn(x.id, w.deviceOf.laptop)).status).toBe(202);
      }
      await w.goesOn(all, "laptop", cut);
      w.provider.refuseStart = null;
    });
  }, 900_000);

  it("M4 the yes ends while the laptop is off: on both machines Auto mode and Bypass permissions are over", async () => {
    const w = world();
    await w.startServer(); // M3 left it dead
    await w.online("server");
    await w.ready();
    const all = await w.open(MODES, "laptop");
    await step("he moves them to the server in the middle of a reply", "run-on now, revoke owner (modes.md §4.1, D-452)", async () => {
      await w.busy(all, "laptop");
      const cut = Date.now();
      for (const x of all) expect((await w.phone.runOn(x.id, w.deviceOf.server, "now")).status).toBe(202);
      await w.goesOn(all, "server", cut);
    });
    await step("he takes the yes back during a reply on the server, with the laptop off", "DELETE /v1/owner-yes; Engine.EndYes (D-373)", async () => {
      await killLaptop(w.laptop);
      await w.busy(all, "server", "fake:elicit");
      const cut = Date.now();
      await w.phone.endYes();
      for (const x of all) if (!asksIn(x.mode)) x.mode = "default";
      await w.answer(all);
      await w.goesOn(all, "server", cut);
    });
    await step("he moves them to the laptop, whose own record still has the yes when it starts", "welcome owner endedAt (stream.md §5); a mode that rested on the yes ends too (D-378)", async () => {
      const record = join(w.laptop.home, ".lunafold", "state", "owner.json");
      expect(existsSync(record) && (JSON.parse(readFileSync(record, "utf8")) as { yes: unknown }).yes).toBeTruthy();
      await w.laptop.start();
      await w.online("laptop");
      await w.busy(all, "server");
      for (const x of all) if (x.mode === "acceptEdits") x.mode = "default"; // a laptop asks the passkey for it again
      const cut = Date.now();
      for (const x of all) expect((await w.phone.switchToLaptop(x.id, "now")).status).toBe(202);
      await w.goesOn(all, "laptop", cut);
    });
  }, 600_000);
});
