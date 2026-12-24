// Folder trust (agents.md §3.9, files-api.md §10.3, D-344 to D-349), through the real router, daemon and runner with the
// fake ACP agent. A folder whose own files hold a hook and an MCP server waits for the owner's tap with a passkey and
// starts no agent; the tap starts it; a second session there asks nothing; a changed hook asks again and names it; a
// folder that Claude Code trusts on the laptop (its own trust, written by this test into the laptop instance's
// `<home>/.claude.json`, never the owner's) asks nothing. With a new hook in the folder when the lid closes and the owner
// taps Continue, the reply that was cut goes on at the server and one line names the hook, and a prompt to a session at
// rest waits for the tap on the hook.
import { execFileSync } from "node:child_process";
import { mkdirSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { describe, expect, it } from "vitest";
import { harnessEnv } from "../src/paths.ts";
import type { Phone, SessionRequest, TrustCard } from "../src/phone.ts";
import { agentText, continueOnMachine, eventsOf, step } from "../src/scenario.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const SYNC_MS = 60_000;
const HANDOFF_MS = 120_000;

if (gate.binaries === null) {
  it.skip(`folder trust waits for: ${gate.missing.join("; ")}`, () => {});
}

const settings = (hooks: Record<string, string>) =>
  JSON.stringify({ hooks: Object.fromEntries(Object.entries(hooks).map(([event, command]) => [event, [{ matcher: "Edit", hooks: [{ type: "command", command }] }]])) }, null, 2);

function write(path: string, text: string): void {
  mkdirSync(dirname(path), { recursive: true });
  writeFileSync(path, text);
}

/** The request once it is created (its session id), or once it waits for trust; any other end fails the test. */
async function settled(phone: Phone, requestId: string, seen: string[] = []): Promise<SessionRequest> {
  return waitFor(`session request ${requestId} created or waiting for trust`, async (s) => {
    const r = await phone.sessionRequest(requestId);
    s.value = r;
    seen.push(r.pausedReason ?? r.state);
    if (r.state === "failed" || r.state === "cancelled") throw new Error(`session request ${r.state}: ${JSON.stringify(r.error)}`);
    return (r.state === "created" && r.sessionId !== null) || r.pausedReason === "trust_needed" ? r : undefined;
  }, { timeoutMs: 60_000 });
}

describe.skipIf(gate.binaries === null)("folder trust: one tap for a folder's own commands, silent where Claude or the record trusts it", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));

  it("waits, starts after the tap, asks again for a change, and never holds up a reply that moves", async () => {
    const s = stack();
    const { laptop } = s;
    if (laptop === null || s.runner === null) throw new Error("the stack has no devices");
    const phone = s.phone;
    const spaceId = s.space.spaceId;
    const laptopId = s.boot.laptop.device.deviceId;
    const machineId = s.machine.device.deviceId;
    const a = join(laptop.spacePath, "trust-a");
    const b = join(laptop.spacePath, "trust-b");

    await step("a folder with a hook and an MCP server, one with a hook, both synced", "A1 sync of .claude/** and .mcp.json (state.md §10)", async () => {
      await waitFor("laptop presence online", async () => ((await phone.devices()).find((d) => d.deviceId === laptopId)?.presence === "online" ? true : undefined), { timeoutMs: 30_000 });
      // Each a repository of its own: Claude's trust counts for the repository root, and the run folder can lie inside
      // this repository's checkout (e2e/.state), whose root and own .claude files would count otherwise.
      for (const dir of [a, b]) execFileSync("git", ["init", "-q", "--template=", dir]);
      write(join(a, ".claude", "settings.json"), settings({ PostToolUse: "echo e2e-post" }));
      write(join(a, ".mcp.json"), JSON.stringify({ mcpServers: { "e2e-db": { command: "e2e-never-run", args: ["--db"] } } }));
      write(join(b, ".claude", "settings.json"), settings({ SessionStart: "echo e2e-start" }));
      await waitFor("the hub has both folders", async () => {
        const tree = await phone.tree(spaceId);
        return tree.has("trust-a/.mcp.json") && tree.has("trust-a/.claude/settings.json") && tree.has("trust-b/.claude/settings.json") ? true : undefined;
      }, { timeoutMs: SYNC_MS });
    });

    const first = await step("a session there waits for trust and starts no agent", "device FolderTrust gate (create.go), trust_required, router paused(trust_needed) and the card", async () => {
      const req = await phone.createSession(spaceId, "fake:echo trusted at last", "trust-a");
      const waiting = await settled(phone, req.requestId);
      expect(waiting.state).toBe("pending");
      expect(waiting.pausedReason).toBe("trust_needed");
      expect(waiting.trust).toEqual({
        spaceId,
        cwd: "trust-a",
        listedAt: expect.any(Number),
        groups: [
          { group: "hooks", count: 1, names: ["PostToolUse"] },
          { group: "mcp", count: 1, names: ["e2e-db"] },
        ],
        changes: [],
      });
      const card = JSON.stringify(waiting.trust);
      for (const value of ["e2e-post", "e2e-never-run", "--db"]) expect(card, "names only reach the hub, never values").not.toContain(value);
      expect(card, "never digests").not.toMatch(/[0-9a-f]{64}/);
      await new Promise((r) => setTimeout(r, 3_000));
      const still = await phone.sessionRequest(req.requestId);
      expect([still.state, still.pausedReason, still.sessionId], "nothing started while it waits").toEqual(["pending", "trust_needed", null]);
      const sessions = (await phone.web<{ sessions: { cwd: string }[] }>("GET", `/v1/sessions?spaceId=${spaceId}`)).body.sessions;
      expect(sessions.filter((x) => x.cwd === "trust-a"), "no session registered in the folder").toEqual([]);
      return { requestId: req.requestId, card: waiting.trust! };
    });

    const sessionId = await step("one tap with a fresh passkey starts it on the laptop", "POST /v1/session-requests/{id}/trust (step-up), session.create with the record", async () => {
      const tapped = await phone.trustRequest(first.requestId, first.card);
      expect(tapped.pausedReason).toBeNull();
      const created = await settled(phone, first.requestId);
      expect(created.state).toBe("created");
      const id = created.sessionId!;
      await waitFor("the first turn ran on the laptop", async (seen) => {
        const ss = await phone.session(id);
        seen.value = ss;
        return eventsOf(await phone.allEvents(id), "turn.ended").length > 0 && ss.state === "idle" && ss.where === "laptop" ? true : undefined;
      }, { timeoutMs: 60_000 });
      await waitFor("the agent's reply", async () => (agentText(await phone.allEvents(id)).includes("trusted at last") ? true : undefined), { timeoutMs: 30_000 });
      return id;
    });

    await step("a second session in the folder asks nothing", "router record (trust.ts), session.create trust", async () => {
      const seen: string[] = [];
      const req = await phone.createSession(spaceId, null, "trust-a");
      const r = await settled(phone, req.requestId, seen);
      expect([r.state, seen.includes("trust_needed")]).toEqual(["created", false]);
    });

    const second = await step("a changed hook asks again and names the change", "device digests, router card changes", async () => {
      write(join(a, ".claude", "settings.json"), settings({ PostToolUse: "echo e2e-post --changed" }));
      const req = await phone.createSession(spaceId, null, "trust-a");
      const r = await settled(phone, req.requestId);
      expect(r.pausedReason).toBe("trust_needed");
      expect(r.trust?.groups, "only what nobody trusted yet").toEqual([{ group: "hooks", count: 1, names: ["PostToolUse"] }]);
      expect(r.trust?.changes).toEqual([{ group: "hooks", name: "PostToolUse", change: "changed" }]);
      await phone.trustRequest(req.requestId, r.trust!);
      const created = await settled(phone, req.requestId);
      expect(created.state).toBe("created");
      return created.sessionId!;
    });

    await step("a folder that Claude Code trusts on the laptop asks nothing", "Claude's own trust (projects[<dir>].hasTrustDialogAccepted)", async () => {
      laptop.trustInClaude(b);
      const seen: string[] = [];
      const req = await phone.createSession(spaceId, null, "trust-b");
      const r = await settled(phone, req.requestId, seen);
      expect([r.state, seen.includes("trust_needed")]).toEqual(["created", false]);
    });

    await step("a reply runs on the laptop when a new hook arrives and the lid closes", "D-344 gate at the start only; A1 sync of .claude/**", async () => {
      const { prompt } = await phone.prompt(second, "fake:sleep 120000");
      await waitFor("the reply runs on the laptop", async () => (await phone.allEvents(second)).find((e) => e.type === "turn.started" && e.data.promptId === prompt.promptId), { timeoutMs: 60_000 });
      write(join(a, ".claude", "settings.json"), settings({ PostToolUse: "echo e2e-post --changed", PreToolUse: "echo e2e-pre" }));
      await waitFor("the hub has the new hook", async () => {
        const entry = (await phone.tree(spaceId)).get("trust-a/.claude/settings.json");
        return entry !== undefined && Number(entry.size) > 200 ? true : undefined;
      }, { timeoutMs: SYNC_MS });
      await laptop.control.power("will_sleep");
      await laptop.control.network(false);
    });

    await step("after Continue the reply goes on at the server without a question; one line names the hook", "run-on (D-452); lease.granted with a continuation, notice:trust (engine trust.go noteTrust, D-345)", async () => {
      await continueOnMachine(phone, second, machineId);
      await waitFor("the reply went on at the server", async () => (await phone.allEvents(second)).find((e) => e.type === "turn.started" && e.deviceId === machineId && e.data.source === "continuation"), { timeoutMs: HANDOFF_MS });
      const lines = await waitFor("the line", async () => {
        const found = (await phone.allEvents(second)).filter((e) => e.eventKey.startsWith("notice:trust:"));
        return found.length > 0 ? found : undefined;
      }, { timeoutMs: 30_000 });
      expect(lines.map((e) => [e.deviceId, e.data.update])).toEqual([[machineId, { sessionUpdate: "notice", severity: "info", title: "New in this folder", description: "1 hook (PreToolUse)." }]]);
    });

    await step("after Continue a prompt to a session at rest waits there for the tap on the hook, then runs", "run-on (D-452); session.trust_needed, paused(trust_needed), POST /v1/sessions/{id}/trust (D-348)", async () => {
      const { prompt } = await phone.prompt(sessionId, "fake:echo hello from the server");
      await continueOnMachine(phone, sessionId, machineId);
      const waiting = await waitFor("the session waits for trust", async (seen) => {
        const ss = await phone.session(sessionId);
        seen.value = ss;
        return ss.pausedReason === "trust_needed" && ss.lease === null ? ss : undefined;
      }, { timeoutMs: HANDOFF_MS });
      const card = waiting.trust as TrustCard;
      expect([waiting.state, card.cwd, card.changes]).toEqual(["paused", "trust-a", [{ group: "hooks", name: "PreToolUse", change: "added" }]]);
      const started = async () => (await phone.allEvents(sessionId)).find((e) => e.type === "turn.started" && e.data.promptId === prompt.promptId);
      expect(await started(), "nothing ran while it waits").toBeUndefined();
      await phone.trustSession(sessionId, card);
      expect((await waitFor("the prompt runs on the server", started, { timeoutMs: HANDOFF_MS })).deviceId).toBe(machineId);
      await waitFor("the reply ended on the server", async () => (agentText(await phone.allEvents(sessionId)).includes("hello from the server") ? true : undefined), { timeoutMs: 60_000 });
      await laptop.control.power("did_wake");
      await laptop.control.network(true);
    });
  }, 600_000);
});
