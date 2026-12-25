// An agent that the owner added (contracts/agents.md §3.12), through the real router, daemon and runner with the fake
// ACP agent as OpenCode. The owner adds it once and every machine has it. A session of it starts on the computer, goes
// to the server and comes back, and its agent knows what was said on the other machine. A server from before added
// agents is asked for none, and has it after its update.
import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { releaseBinaries } from "../src/binaries.ts";
import { idle, OTHER, OtherAgent, ownersMessages, sessionOf, startMachine } from "../src/other-agent.ts";
import { harnessEnv } from "../src/paths.ts";
import { agentText, step } from "../src/scenario.ts";
import { startStack, type Stack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const HANDOFF_MS = 90_000;
/** The last release that knows no agent beside Claude. */
const OLDER = "v0.1.3";
const older = gate.binaries === null ? null : await releaseBinaries(env, OLDER);

if (gate.binaries === null) {
  it.skip(`an added agent waits for: ${gate.missing.join("; ")}`, () => {});
} else if (older === null) {
  it.skip(`an older server waits for: the tag ${OLDER} in this clone`, () => {});
}

function devices(s: Stack) {
  if (s.laptop === null || s.runner === null || s.provider === null) throw new Error("the stack has no devices");
  return { laptop: s.laptop, runner: s.runner, provider: s.provider, laptopId: s.boot.laptop.device.deviceId, machineId: s.machine.device.deviceId };
}

describe.skipIf(gate.binaries === null)("an agent that the owner added", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));
  /** The agent's words reach the hub with its conversation, a moment after the end of its reply. */
  const answer = (sid: string, text: string): Promise<true> =>
    waitFor(`the answer "${text}"`, async (seen) => {
      seen.value = agentText(await stack().phone.allEvents(sid));
      return String(seen.value).includes(text) || undefined;
    }, { timeoutMs: HANDOFF_MS });

  it("is on every machine, and its session goes to the server and back with all that was said", async () => {
    const s = stack();
    const { laptop, runner, laptopId, machineId } = devices(s);
    const phone = s.phone;
    const other = new OtherAgent(s);
    const move = async (sid: string, to: string): Promise<void> => {
      expect((await phone.runOn(sid, to)).status).toBe(202);
      await idle(s, sid, to);
    };

    await step("before the owner adds it no session of it starts", "router: settings.agents (files-api.md §10.3)", async () => {
      const refused = await phone.web<{ error: { details?: Record<string, unknown> } }>("POST", "/v1/sessions", {
        idempotencyKey: "not-added-yet-0001", agent: OTHER, spaceId: s.space.spaceId, cwd: "", prompt: [{ type: "text", text: "fake:echo no" }], deviceId: laptopId,
      }, [422]);
      expect([refused.status, refused.body.error.details]).toEqual([422, { field: "agent", reason: "unknown" }]);
    });

    await step("the owner adds it once, and both machines have it", "POST /v1/agents, the agents' manager on a device, device.status (agents.md §3.12)", async () => {
      await startMachine(s);
      await other.add(laptopId, machineId);
      for (const id of [laptopId, machineId]) expect((await phone.agentOn(id, "claude"))?.agent, "Claude is there too").toBe("claude");
    });

    const sid = await step("a session of it runs on the computer", "engine: the adapter of the session's agent", async () => {
      const id = await sessionOf(s, OTHER, laptopId, "fake:write from-the-computer.md written by the other agent\nfake:echo the first answer");
      await answer(id, "the first answer");
      expect((await phone.session(id)).agent).toBe(OTHER);
      expect(readFileSync(join(laptop.spacePath, "from-the-computer.md"), "utf8")).toBe("written by the other agent");
      return id;
    });

    await step("on the server its agent knows the first part, and has the file", "agent state of agt_opencode, the handover of a basic agent (agent-profiles.md §7)", async () => {
      await move(sid, machineId);
      await phone.prompt(sid, "fake:read from-the-computer.md\nfake:write from-the-server.md written on the server\nfake:echo the second answer");
      await answer(sid, "the second answer");
      await idle(s, sid, machineId);
      const [given] = other.chatWith(runner.home, "the second answer");
      expect(given, "what was said stands before its first message there").toContain("the first answer");
      expect(given, "no path of the computer").not.toContain(laptop.home);
    });

    await step("back on the computer it knows the second part", "agent state both ways", async () => {
      await move(sid, laptopId);
      await phone.prompt(sid, "fake:read from-the-server.md\nfake:echo the third answer");
      await answer(sid, "the third answer");
      await idle(s, sid, laptopId);
      expect(other.chatWith(laptop.home, "the third answer").join("\n")).toContain("the second answer");
      expect(await ownersMessages(s, sid), "each message once").toEqual(["the first answer", "the second answer", "the third answer"].map((t) => `${OTHER}: fake:echo ${t}`));
      expect(existsSync(join(laptop.spacePath, "from-the-server.md"))).toBe(true);
    });

    await step("nothing of its sign-in or its own chats is in the hub", "only its records sync (agent-profiles.md §3)", async () => {
      const page = (await phone.bearer<{ entries: { path: string }[] }>(laptop.deviceToken(), "GET", `/v1/ns/agt_${OTHER}/index`)).body;
      expect(page.entries.map((e) => e.path).filter((p) => p !== "sessions" && !p.startsWith(`sessions/${sid}`))).toEqual([]);
    });

    await step("removed, it starts no reply, and its session can be read", "DELETE /v1/agents/{kind}", async () => {
      expect(await phone.removeAgent(OTHER)).not.toContain(OTHER);
      const refused = await phone.web<{ error: { code: string; details?: { reason?: string } } }>("POST", `/v1/sessions/${sid}/prompt`, { idempotencyKey: "after-the-removal-01", content: [{ type: "text", text: "fake:echo no" }] }, [409]);
      expect([refused.status, refused.body.error.code, refused.body.error.details?.reason]).toEqual([409, "agent_not_available", "not_added"]);
      expect(agentText(await phone.allEvents(sid))).toContain("the third answer");
      await waitFor("the computer to have forgotten it", async () => ((await phone.agentOn(laptopId, OTHER)) === undefined ? true : undefined), { timeoutMs: HANDOFF_MS });
    });
  }, 420_000);
});

describe.skipIf(gate.binaries === null || older === null)(`an added agent and a server of ${OLDER}`, () => {
  const stack = useStack(() => startStack({ env, binaries: older, laptopBinaries: gate.binaries }));

  it("asks nothing of the server before its update, and has the agent there after it", async () => {
    const s = stack();
    const { runner, provider, laptopId, machineId } = devices(s);
    const phone = s.phone;
    const other = new OtherAgent(s);
    const start = (): Promise<{ status: number; body: { error?: { code: string; details?: { reason?: string } } } }> =>
      phone.web("POST", "/v1/sessions", {
        idempotencyKey: `older-server-${Date.now()}`, agent: OTHER, spaceId: s.space.spaceId, cwd: "", prompt: [{ type: "text", text: "fake:echo on the server" }], deviceId: machineId,
      }, [202, 409]);
    const outdated = (r: { status: number; body: { error?: { code: string; details?: { reason?: string } } } }): void =>
      expect([r.status, r.body.error?.code, r.body.error?.details?.reason]).toEqual([409, "agent_not_available", "device_outdated"]);

    const sid = await step("the computer has it, and the server is refused before anything is stored", "router: the capability agents (stream.md §5)", async () => {
      await startMachine(s);
      await other.add(laptopId);
      outdated(await start());
      const id = await sessionOf(s, OTHER, laptopId, "fake:echo on the computer");
      outdated(await phone.runOn(id, machineId, undefined, [409]) as Awaited<ReturnType<typeof start>>);
      expect((await phone.session(id)).lastHolderDeviceId, "the session stays where it is").toBe(laptopId);
      return id;
    });

    await step("Claude works on that server as before", "an older device beside this hub (contracts/README.md §2)", async () => {
      await sessionOf(s, "claude", machineId, "fake:echo Claude on the older server");
    });

    await step("after its update the server has the agent, and the session goes there", "the runner of this build on the same data", async () => {
      await phone.machineAction("stop");
      await waitFor("the machine stopped", async () => ((await phone.machine()).state === "stopped" && provider.current === null) || undefined, { timeoutMs: HANDOFF_MS });
      runner.o.binaries = gate.binaries!;
      await startMachine(s);
      await other.on(machineId, (a) => a.state === "ready");
      expect((await phone.runOn(sid, machineId)).status).toBe(202);
      await idle(s, sid, machineId);
      await phone.prompt(sid, "fake:echo after the update");
      await waitFor("the answer on the server", async () => agentText(await phone.allEvents(sid)).includes("after the update") || undefined, { timeoutMs: HANDOFF_MS });
      expect(other.chatWith(runner.home, "after the update").join("\n")).toContain("on the computer");
    });
  }, 420_000);
});
