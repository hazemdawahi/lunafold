// Claude's own sign-in on a server (agents.md §3.10, D-355), through the real router and runner with the stand-in claude
// (fake-claude-auth.sh) and the fake ACP agent. A server without a credential is online, and a session from the phone
// waits there; `lunafold agent login claude` beside the runner signs Claude in, and the session runs by itself, with no
// restart. The phone hears of the login's end before it comes, and once it has ended a prompt waits for the next sign-in.
// Nothing of a login, of the code the owner typed or of what Claude showed is anywhere but in Claude's own file: not in
// the hub, in a log, or in what syncs. machine/test/imagetest has the same in a container, over SSH and through updates.
import { readdirSync, readFileSync, writeFileSync } from "node:fs";
import { join, relative } from "node:path";
import { describe, expect, it } from "vitest";
import { LAPTOP_LOGIN } from "../src/instances.ts";
import { harnessEnv } from "../src/paths.ts";
import type { Device } from "../src/phone.ts";
import { agentText, eventsOf, localTree, step } from "../src/scenario.ts";
import { startStack } from "../src/stack.ts";
import { FAKE_CODE, FAKE_LOGIN } from "../src/stubs.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const TURN_MS = 60_000;
/** The runner looks for a sign-in every 10 s, and sends its status at the latest every 60 s (agents.md §3.6, §3.10). */
const STATUS_MS = 90_000;
const DAY_MS = 86_400_000;

if (gate.binaries === null) {
  it.skip(`Claude's sign-in on a server waits for: ${gate.missing.join("; ")}`, () => {});
}

type Claude = { kind: string; method: string | null; ok: boolean; loginExpiresAt: number | null; warnings: string[] };
type Warning = { code: string; message: string; details?: Record<string, unknown>; deviceId: string | null };

/** For each text the files below `root` that hold it, by their paths there. The hub and the devices run meanwhile. */
function holding(root: string, texts: string[]): Record<string, string[]> {
  const out = Object.fromEntries(texts.map((t) => [t, [] as string[]]));
  const walk = (dir: string): void => {
    for (const e of readdirSync(dir, { withFileTypes: true }).sort((a, b) => (a.name < b.name ? -1 : 1))) {
      const path = join(dir, e.name);
      if (e.isDirectory()) walk(path); // a link is neither: the hub's sources link to router/node_modules
      if (!e.isFile()) continue;
      let bytes: Buffer;
      try {
        bytes = readFileSync(path);
      } catch (err) {
        if ((err as NodeJS.ErrnoException).code === "ENOENT") continue; // a temporary file that has its name by now
        throw err;
      }
      for (const t of texts) if (bytes.includes(t)) out[t]!.push(relative(root, path));
    }
  };
  walk(root);
  return out;
}

describe.skipIf(gate.binaries === null)("Claude's own sign-in on a server", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, machineCredential: {} }));

  it("lets a waiting session run, says when it ends, and is nowhere but in Claude's own file", async () => {
    const s = stack();
    const { laptop, runner, provider } = s;
    if (laptop === null || runner === null || provider === null) throw new Error("the stack has no devices");
    const phone = s.phone;
    const machineId = s.machine.device.deviceId;
    const login = join(runner.claudeConfigDir, ".credentials.json");
    const claudeThere = (what: string, is: (c: Claude) => boolean): Promise<Claude> =>
      waitFor(`the hub to show Claude on the machine ${what}`, async (seen) => {
        const machine = (await phone.devices()).find((d) => d.deviceId === machineId) as (Device & { agents: Claude[] }) | undefined;
        const [claude] = machine?.agents ?? [];
        seen.value = machine?.agents;
        return claude !== undefined && is(claude) ? claude : undefined;
      }, { timeoutMs: STATUS_MS });
    const loginWarnings = async (): Promise<Warning[]> => ((await phone.status()).warnings as Warning[]).filter((w) => w.code.startsWith("agent_"));
    const signIn = (code: string) => runner.exec(["agent", "login", "claude"], `${code}\n`);
    const turnOf = (sessionId: string, text: string) =>
      waitFor(`the reply "${text}"`, async () => (agentText(await phone.allEvents(sessionId)).includes(text) ? true : undefined), { timeoutMs: TURN_MS });

    await step("the machine starts without a credential, and says that Claude is not signed in", "runner without a credential (agents.md §2.2); auth status in the agents' home (§3.6)", async () => {
      await phone.setMode("cloud");
      await phone.machineAction("start");
      const claude = await claudeThere("not signed in", (c) => c.kind === "none");
      expect([claude.ok, claude.warnings]).toEqual([false, []]);
    });

    const requestId = await step("a session from the phone waits for the sign-in", "router paused(agent_auth_missing) (modes.md §3.2)", async () => {
      const req = await phone.createSession(s.space.spaceId, "fake:write signed-in.md written after the sign-in\nfake:echo signed in at last");
      await sleep(3_000);
      const waiting = await phone.sessionRequest(req.requestId);
      expect([waiting.state, waiting.pausedReason, waiting.sessionId]).toEqual(["pending", "agent_auth_missing", null]);
      return req.requestId;
    });

    await step("a sign-in that fails changes nothing", "lunafold agent login claude (agents.md §3.10)", async () => {
      const r = await signIn("another-code");
      expect(r.code).toBe(1);
      expect(r.stderr).toContain("lunafold: Claude did not sign in on this server: the sign-in was not finished\n");
      expect((await phone.sessionRequest(requestId)).pausedReason).toBe("agent_auth_missing");
    });

    const sessionId = await step("after the sign-in the session runs by itself, in the same runner", "agent-sign-in.json, the runner's health loop, device.status (agents.md §3.10)", async () => {
      const r = await signIn(FAKE_CODE);
      expect(r.stderr).toBe("");
      expect(r.stdout).toContain("Paste code here if prompted > Login successful.\n");
      expect(r.stdout.endsWith("Signed in to Claude on this server with your plan, until Dec 31, 2099 at the latest.\n"), r.stdout).toBe(true);
      expect(r.code).toBe(0);
      const id = await waitFor("the session to start", async (seen) => {
        const req = await phone.sessionRequest(requestId);
        seen.value = req;
        return req.state === "created" ? req.sessionId! : undefined;
      }, { timeoutMs: STATUS_MS });
      await turnOf(id, "signed in at last");
      expect(eventsOf(await phone.allEvents(id), "turn.started").map((e) => e.deviceId)).toEqual([machineId]);
      await waitFor("the session's file on the laptop", () => (localTree(laptop.spacePath).has("signed-in.md") ? true : undefined), { timeoutMs: TURN_MS });
      expect(provider.processes.map((p) => p.running)).toEqual([true]);
      const claude = await claudeThere("signed in", (c) => c.ok);
      expect(claude).toMatchObject({ kind: "subscription", method: "claude.ai", loginExpiresAt: Date.UTC(2099, 11, 31), warnings: [] });
      expect(await loginWarnings()).toEqual([]);
      return id;
    });

    await step("the phone says so before the login ends", "agent_login_expiring (agents.md §3.6): the check runs again when Claude's file changes", async () => {
      const end = Math.floor(Date.now() / 1000) * 1000 + 5 * DAY_MS;
      writeFileSync(login, JSON.stringify({ fake: FAKE_LOGIN, loginExpiresAt: new Date(end).toISOString() }));
      const claude = await claudeThere("near the login's end", (c) => c.loginExpiresAt === end);
      expect([claude.ok, claude.warnings]).toEqual([true, ["agent_login_expiring"]]);
      const day = new Date(end).toLocaleDateString("en-US", { timeZone: "UTC", month: "short", day: "numeric", year: "numeric" });
      expect(await loginWarnings()).toEqual([
        {
          code: "agent_login_expiring",
          message: `Claude's sign-in on this server ends on ${day} at the latest. Sign in again from your computer: lunafold agent login claude --on <server>`,
          details: { agent: "claude", loginExpiresAt: end },
          deviceId: machineId,
        },
      ]);
    });

    await step("once it has ended a prompt waits, and runs after the next sign-in", "router paused(agent_auth_missing) for a session (modes.md §3.2)", async () => {
      writeFileSync(login, JSON.stringify({ fake: FAKE_LOGIN, loginExpiresAt: new Date(Date.now() - DAY_MS).toISOString() }));
      await claudeThere("signed out", (c) => c.kind === "none");
      await phone.prompt(sessionId, "fake:echo signed in again");
      await waitFor("the session to wait for the sign-in", async (seen) => {
        const ss = await phone.session(sessionId);
        seen.value = ss;
        return ss.state === "paused" && ss.pausedReason === "agent_auth_missing" ? true : undefined;
      }, { timeoutMs: TURN_MS });
      expect((await signIn(FAKE_CODE)).code).toBe(0);
      await turnOf(sessionId, "signed in again");
      expect(await loginWarnings()).toEqual([]);
      expect(provider.processes).toHaveLength(1);
    });

    await step("no login, code or word of Claude's screen is anywhere but in Claude's own file", "D-355: the hub's storage, every log, both devices", async () => {
      const synced = "signed in at last";
      const found = holding(s.runDir, [synced, FAKE_LOGIN, LAPTOP_LOGIN, FAKE_CODE, "another-code", "oauth/authorize"]);
      // What did sync is found in the hub's storage and on both devices, so the search sees them.
      for (const place of [join("router", "state"), join("m", "h", ".claude", "projects"), join("l", "h", ".claude", "projects")]) {
        expect(found[synced]!.some((p) => p.startsWith(place)), `${place} in ${found[synced]!.join(", ")}`).toBe(true);
      }
      delete found[synced];
      const standIn = join("stubs", "bin", "claude"); // its script holds what it says and takes
      expect(found).toEqual({
        [FAKE_LOGIN]: [relative(s.runDir, login), standIn],
        [LAPTOP_LOGIN]: [relative(s.runDir, join(laptop.claudeConfigDir, ".credentials.json"))],
        [FAKE_CODE]: [standIn],
        "another-code": [],
        "oauth/authorize": [standIn],
      });
    });
  }, 600_000);
});
