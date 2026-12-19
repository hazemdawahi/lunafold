// MUST (contracts/README.md §6.9): the demo loop. The phone starts a session that runs on the laptop, watches and
// prompts; the laptop sleeps mid-task; the session moves to the cloud machine and keeps going while the phone
// watches and prompts; the laptop wakes and the session stays on the cloud machine until the phone switches it to
// the laptop (D-129), which takes it back with the files and the agent state in place; transcript and files match on
// all sides. Each step names what it depends on.
import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { harnessEnv } from "../src/paths.ts";
import type { CanonicalEvent } from "../src/phone.ts";
import {
  agentText,
  detokenize,
  eventRecords,
  eventsOf,
  expectNothingToResolve,
  findTranscript,
  localTree,
  normalizedTranscript,
  renderMap,
  routerTree,
  step,
  transcriptRecords,
  unmatchedViewerPrompts,
  waitForSameFiles,
} from "../src/scenario.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const SYNC_MS = 60_000;
const HANDOFF_MS = 90_000;

if (gate.binaries === null) {
  it.skip(`demo loop waits for: ${gate.missing.join("; ")}`, () => {});
}

describe.skipIf(gate.binaries === null)("demo loop: phone → laptop → sleep → cloud → wake → laptop", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));

  it("hands a running session to the cloud machine and back with files and agent state", async () => {
    const s = stack();
    const laptop = s.laptop;
    const runner = s.runner;
    const provider = s.provider;
    const stubs = s.stubs;
    if (laptop === null || runner === null || provider === null || stubs === null) throw new Error("the stack has no devices");
    const phone = s.phone;
    const laptopId = s.boot.laptop.device.deviceId;
    const machineRoot = runner.spaceRoot(s.space.davName);
    const v = await s.viewer(["sessions", "status", `files:${s.spaceNs}`]);
    const sessionOf = (id: string) => phone.session(id);

    await step("the laptop is online and present, mode auto", "N1, N2, N3, N5; router presence (modes.md §2)", async () => {
      const mode = (await phone.web<{ mode: string }>("GET", "/v1/mode")).body.mode;
      if (mode !== "auto") await phone.setMode("auto");
      await waitFor("laptop presence online", async () => ((await phone.devices()).find((d) => d.deviceId === laptopId)?.presence === "online" ? true : undefined), {
        timeoutMs: 30_000,
      });
    });

    const sessionId = await step("the phone starts a session and it runs on the laptop", "router session.create (files-api.md §10.3); daemon ACP with the fake agent", async () => {
      const req = await phone.createSession(s.space.spaceId, "fake:write notes/a.md first file from the laptop\nfake:echo hello from the laptop");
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
        const ss = await sessionOf(id);
        seen.value = ss;
        return ss.state === "idle" && ss.lastHolderDeviceId === laptopId && ss.where === "laptop" ? true : undefined;
      }, { timeoutMs: 60_000 });
      return id;
    });
    await v.subscribeSession(sessionId, 0);
    await waitFor("the phone sees the laptop's answer live", () => (agentText(v.sessionEvents(sessionId) as CanonicalEvent[]).includes("hello from the laptop") ? true : undefined), {
      timeoutMs: 30_000,
    });

    await step("the phone prompts a long task; it runs on the laptop", "router prompt queue (modes.md §7); daemon", async () => {
      await phone.prompt(sessionId, "fake:write notes/before-sleep.md written on the laptop before sleep\nfake:sleep 120000\nfake:write notes/never.md this turn was cut");
      await waitFor("the turn runs on the laptop", async (seen) => {
        const ss = await sessionOf(sessionId);
        seen.value = ss.state;
        return ss.state === "running" && localTree(laptop.spacePath).has("notes/before-sleep.md") ? true : undefined;
      }, { timeoutMs: 30_000 });
    });

    await step("the laptop goes to sleep mid-task, then loses the network", "test hooks will_sleep and network (A3); handoff R1–R6 (handoff.md §3)", async () => {
      await laptop.control.power("will_sleep");
      await laptop.control.network(false);
    });

    const machineId = await step(
      "the session moves to the cloud machine and keeps going",
      "R1 (provider factory), local provider server, N2 and N4 (runner), enrollment, materialization, continuation (handoff.md §2, agents.md §3.7)",
      async () => {
        await waitFor("the router starts the machine through the local provider", () => (provider.requests.some((r) => r.method === "POST" && r.path === "/start") ? true : undefined), {
          timeoutMs: 60_000,
        });
        const id = s.machine.device.deviceId;
        await waitFor("the machine device is online", async () => ((await phone.devices()).find((d) => d.deviceId === id)?.presence === "online" ? true : undefined), {
          timeoutMs: 60_000,
        });
        await waitFor("the session ran its continuation on the machine", async (seen) => {
          const ss = await sessionOf(sessionId);
          seen.value = ss;
          return ss.where === "cloud" && ss.lastHolderDeviceId === id && ss.state === "idle" ? true : undefined;
        }, { timeoutMs: HANDOFF_MS });
        const events = await phone.allEvents(sessionId);
        const handoff = eventsOf(events, "handoff").find((e) => (e.data.to as { where?: string } | undefined)?.where === "cloud");
        expect(handoff?.data).toMatchObject({ from: { deviceId: laptopId, where: "laptop" }, to: { deviceId: id, where: "cloud" }, continued: true });
        const continuation = eventsOf(events, "turn.started").find((e) => e.deviceId === id && e.data.source === "continuation");
        expect(continuation, "a continuation turn started on the machine").toBeDefined();
        expect(localTree(machineRoot).has("notes/before-sleep.md")).toBe(true);
        expect(localTree(machineRoot).has("notes/never.md")).toBe(false);
        return id;
      },
    );

    await step("the phone prompts the session on the cloud machine and watches it live", "router prompt delivery to the machine; runner; viewer events", async () => {
      await phone.prompt(sessionId, "fake:write notes/cloud.md written on the cloud machine\nfake:echo hello from the cloud");
      await waitFor("the phone sees the cloud's answer live", () => (agentText(v.sessionEvents(sessionId) as CanonicalEvent[]).includes("hello from the cloud") ? true : undefined), {
        timeoutMs: 60_000,
      });
      await waitFor("the cloud turn ended", async () => {
        const ss = await sessionOf(sessionId);
        return ss.state === "idle" && ss.lastHolderDeviceId === machineId ? true : undefined;
      }, { timeoutMs: 60_000 });
      expect(localTree(machineRoot).has("notes/cloud.md")).toBe(true);
    });

    await step("the laptop wakes and catches up", "test hooks did_wake and network; daemon reconnect and sync (state.md §6)", async () => {
      await laptop.control.power("did_wake");
      await laptop.control.network(true);
      await laptop.waitConnected();
      await waitFor("laptop presence online", async () => ((await phone.devices()).find((d) => d.deviceId === laptopId)?.presence === "online" ? true : undefined), {
        timeoutMs: 30_000,
      });
      await waitFor("the cloud's file reached the laptop", () => (localTree(laptop.spacePath).has("notes/cloud.md") ? true : undefined), { timeoutMs: SYNC_MS });
    });

    await step("the session stays on the cloud machine after the wake; the page offers Switch to laptop", "D-129 (modes.md §4.1, handoff.md §5): no return by itself", async () => {
      const ss = await waitFor("the session offers Switch to laptop", async (seen) => {
        const x = await sessionOf(sessionId);
        seen.value = x;
        return x.canSwitchToLaptop === true ? x : undefined;
      }, { timeoutMs: 30_000 });
      expect([ss.state, ss.where, ss.lastHolderDeviceId]).toEqual(["idle", "cloud", machineId]);
      // Held a while: nothing moves the session to the laptop by itself.
      const until = Date.now() + 5_000;
      while (Date.now() < until) {
        const x = await sessionOf(sessionId);
        expect([x.where, x.lastHolderDeviceId, x.canSwitchToLaptop], "the session stays on the cloud machine").toEqual(["cloud", machineId, true]);
        await sleep(500);
      }
      const last = eventsOf(await phone.allEvents(sessionId), "handoff").at(-1);
      expect(last?.data, "no handoff to the laptop since the move to the cloud").toMatchObject({ to: { deviceId: machineId, where: "cloud" } });
    });

    await step("Switch to laptop; the next prompt runs on the laptop with the agent state in place", "bring-back (handoff.md §6, files-api.md §10.7), agent state sync (state.md §13), resume on the laptop", async () => {
      const res = await phone.switchToLaptop(sessionId, "turn_end");
      expect(res.status, "Switch to laptop is accepted").toBe(202);
      expect(res.body.session?.canSwitchToLaptop, "the switch ends the stay").toBeUndefined();
      await phone.prompt(sessionId, "fake:write notes/back.md back on the laptop\nfake:echo hello again from the laptop");
      await waitFor("the session ran on the laptop again", async (seen) => {
        const ss = await sessionOf(sessionId);
        seen.value = ss;
        return ss.state === "idle" && ss.lastHolderDeviceId === laptopId && ss.where === "laptop" ? true : undefined;
      }, { timeoutMs: HANDOFF_MS });
      await waitFor("the phone sees the laptop's answer", () => (agentText(v.sessionEvents(sessionId) as CanonicalEvent[]).includes("hello again from the laptop") ? true : undefined), {
        timeoutMs: 30_000,
      });
      const handoffs = eventsOf(await phone.allEvents(sessionId), "handoff");
      expect(handoffs.at(-1)?.data).toMatchObject({ from: { deviceId: machineId, where: "cloud" }, to: { deviceId: laptopId, where: "laptop" }, reason: "bring_back" });
    });

    await step("files match on the laptop, the machine and the router", "A1 sync on both devices; router index", async () => {
      const files = await waitForSameFiles({ laptop: laptop.spacePath, machine: machineRoot }, phone, s.spaceNs, SYNC_MS);
      expect([...files.keys()].sort()).toEqual(["notes/a.md", "notes/back.md", "notes/before-sleep.md", "notes/cloud.md"]);
    });

    await step("the transcript and the events match on all sides", "A2 agent state sync and tailer; router events; viewer stream", async () => {
      const events = await phone.allEvents(sessionId);
      // The viewer received every canonical event the router holds (replay plus live).
      await waitFor("the viewer has every event", () => (v.sessionEvents(sessionId).length === events.length ? true : undefined), { timeoutMs: 30_000 });
      expect(v.sessionEvents(sessionId).map((e) => e.eventKey)).toEqual(events.map((e) => e.eventKey));
      const text = agentText(events);
      const order = ["hello from the laptop", "hello from the cloud", "hello again from the laptop"].map((t) => text.indexOf(t));
      expect(order.every((i) => i >= 0)).toBe(true);
      expect([...order].sort((a, b) => a - b)).toEqual(order);
      const prompts = eventsOf(events, "turn.started").filter((e) => e.data.source === "viewer");
      expect(prompts.map((e) => e.deviceId)).toEqual([laptopId, laptopId, machineId, laptopId]);

      const lt = findTranscript(laptop.claudeConfigDir, sessionId);
      const mt = findTranscript(runner.claudeConfigDir, sessionId);
      expect(lt, "the laptop has the transcript").not.toBeNull();
      expect(mt, "the machine has the transcript").not.toBeNull();
      const laptopLines = normalizedTranscript(lt as string, [
        [laptop.spacePath, "<SPACE>"],
        [laptop.home, "<HOME>"],
      ]);
      const machineLines = normalizedTranscript(mt as string, [
        [machineRoot, "<SPACE>"],
        [runner.home, "<HOME>"],
      ]);
      // The laptop took over the machine's transcript at the return (handoff.md A3) and appended the last turn.
      expect(laptopLines.slice(0, machineLines.length)).toEqual(machineLines);
      expect(machineLines.join("\n")).toContain("hello from the cloud");
      expect(laptopLines.join("\n")).toContain("hello again from the laptop");

      // What the phone saw (its render map, stream.md §8.5) is the transcript of both devices: one event per record,
      // in record order, with the record's text once the event's path tokens are resolved for that device (state.md
      // §15); and each prompt it sent shows once, its transcript copy carrying its promptId (IM-20).
      const rendered = renderMap(v.sessionEvents(sessionId) as CanonicalEvent[]);
      expect(unmatchedViewerPrompts(rendered), "viewer prompts the page shows twice").toEqual([]);
      const seen = eventRecords(rendered);
      const laptopRecords = transcriptRecords(lt as string);
      const machineRecords = transcriptRecords(mt as string);
      expect(seen.map((r) => r.uuid)).toEqual(laptopRecords.map((r) => r.uuid));
      expect(laptopRecords.slice(0, machineRecords.length).map((r) => r.uuid)).toEqual(machineRecords.map((r) => r.uuid));
      const cloudAnswer = seen.find((r) => r.text === "hello from the cloud");
      expect(cloudAnswer && machineRecords.some((r) => r.uuid === cloudAnswer.uuid), "the machine's transcript has the cloud turn").toBe(true);
      const sides = [
        { name: "laptop", records: laptopRecords, paths: { spaces: { [s.space.spaceId]: laptop.spacePath }, home: laptop.home } },
        { name: "machine", records: machineRecords, paths: { spaces: { [s.space.spaceId]: machineRoot }, home: runner.home } },
      ];
      for (const side of sides) {
        const byUuid = new Map(side.records.map((r) => [r.uuid, r]));
        const texts = seen.filter((r) => r.text !== null && byUuid.has(r.uuid)).map((r) => [r.uuid, detokenize(r.text as string, side.paths)]);
        expect(texts.length, `${side.name}: message events`).toBeGreaterThan(0);
        expect(texts, `${side.name}: event texts`).toEqual(texts.map(([u]) => [u, byUuid.get(u as string)?.text]));
      }
    });

    await step("the session ends on the laptop with the laptop's paths, the machine kept its own (rewrite)", "return to laptop; A2 path rewrite (state.md §15, LUNAFOLD_PATH_MODE=rewrite)", async () => {
      const ss = await sessionOf(sessionId);
      expect([ss.state, ss.where, ss.lastHolderDeviceId]).toEqual(["idle", "laptop", laptopId]);
      expect([null, laptopId]).toContain(ss.runnerDeviceId);
      expect(machineRoot).not.toBe(laptop.spacePath);
      const sidesPaths = [
        { file: findTranscript(laptop.claudeConfigDir, sessionId) as string, own: laptop.spacePath, foreign: [machineRoot, runner.home] },
        { file: findTranscript(runner.claudeConfigDir, sessionId) as string, own: machineRoot, foreign: [laptop.spacePath, laptop.home] },
      ];
      for (const side of sidesPaths) {
        const cwds = new Set(transcriptRecords(side.file).map((r) => r.cwd));
        expect([...cwds], side.file).toEqual([side.own]);
        const text = readFileSync(side.file, "utf8");
        for (const p of side.foreign) expect(text.includes(p), `${side.file} names ${p}`).toBe(false);
        expect(text.includes("@@LF_"), `${side.file} keeps a path token`).toBe(false);
      }
    });

    await step("nothing to resolve on the clean path: no conflict copies, conflict branches, guards or conflict warnings", "A1 conflict handling (state.md §8), A2 fencing (state.md §13.4), router guards (files-api.md §8.8)", async () => {
      const daemon = await laptop.control.status();
      await expectNothingToResolve(
        phone,
        { space: s.spaceNs, agent: "agt_claude", deviceToken: laptop.deviceToken() },
        [localTree(laptop.spacePath), localTree(machineRoot), await routerTree(phone, s.spaceNs)],
        daemon.guards,
      );
    });

    await step("no agent tools were installed and the real claude never ran", "N4; stand-ins on PATH", async () => {
      expect(stubs.calls().filter((c) => c.tool === "npm" && /\binstall\b/.test(c.args))).toEqual([]);
      const claudeCalls = stubs.calls().filter((c) => c.tool === "claude");
      expect(claudeCalls.filter((c) => !/^(--version|-v|auth status( --json)?)$/.test(c.args))).toEqual([]);
    });
  }, 240_000);
});
