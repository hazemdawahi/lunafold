// Claude's own sign-in on a server in its hard moments (agents.md §3.6, §3.10, D-357), on the real binaries, with the
// stand-in claude (src/fake-claude-auth.sh) and the fake ACP agent. One stack for the file; its server has no credential.
//
// - L1 Four sessions work at the same time on one login. They start no check of the login and leave Claude's file alone,
//   and when the login has ended all four wait, for one sign-in.
// - L2 Power loss (SIGKILL to every process of the server) while a check renews the login. Cut before the new login took
//   the old one's place, the server goes on by itself after its start. Cut in the middle of the file, the login is lost:
//   the phone hears of it, a prompt waits, and one sign-in lets it run.
//
// Not covered: how the real Claude Code writes its file, and what Anthropic says to a renewal that was cut or to four
// programs that renew one login at the same moment.
import { existsSync, readFileSync, renameSync, rmSync, statSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { harnessEnv } from "../src/paths.ts";
import type { Device } from "../src/phone.ts";
import { agentText, step } from "../src/scenario.ts";
import { startStack } from "../src/stack.ts";
import { FAKE_CODE, FAKE_LOGIN } from "../src/stubs.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";
import { aliveIn, groupsOf, signalGroups } from "./lib/power-faults.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const TURN_MS = 90_000;
/** A server says what changed about its login at the latest with its status of every 60 s (agents.md §3.6). */
const STATUS_MS = 120_000;
const DAY_MS = 86_400_000;

if (gate.binaries === null) {
  it.skip(`Claude's sign-in in its hard moments waits for: ${gate.missing.join("; ")}`, () => {});
}

type Claude = { kind: string; ok: boolean; loginExpiresAt: number | null; checkedAt: number };

describe.skipIf(gate.binaries === null)("Claude's own sign-in on a server, in its hard moments", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, machineCredential: {} }));

  const world = () => {
    const s = stack();
    const { phone, runner, provider, stubs } = s;
    if (runner === null || provider === null || stubs === null) throw new Error("the stack has no server");
    const login = join(runner.claudeConfigDir, ".credentials.json");
    return {
      s, phone, runner, provider, stubs, login,
      claudeThere: (what: string, is: (c: Claude) => boolean) =>
        waitFor(`the hub to show Claude on the server ${what}`, async (seen) => {
          const [claude] = ((await phone.devices()).find((d) => d.deviceId === s.machine.device.deviceId) as (Device & { agents: Claude[] }) | undefined)?.agents ?? [];
          seen.value = claude;
          return claude !== undefined && is(claude) ? claude : undefined;
        }, { timeoutMs: STATUS_MS }),
      /** Another claude from its next start on. In one step, since the server may be starting it right now. */
      replaceClaude: (script: string) => {
        writeFileSync(`${stubs.claude}.new`, script, { mode: 0o755 });
        renameSync(`${stubs.claude}.new`, stubs.claude);
      },
      signIn: async () => expect((await runner.exec(["agent", "login", "claude"], `${FAKE_CODE}\n`)).code, "lunafold agent login claude").toBe(0),
      waits: (id: string) =>
        waitFor("the session to wait for the sign-in", async (seen) => {
          const ss = await phone.session(id);
          seen.value = [ss.state, ss.pausedReason];
          return ss.state === "paused" && ss.pausedReason === "agent_auth_missing" ? true : undefined;
        }, { timeoutMs: TURN_MS }),
      says: (id: string, text: string) =>
        waitFor(`the reply "${text}"`, async () => (agentText(await phone.allEvents(id)).includes(text) ? true : undefined), { timeoutMs: TURN_MS }),
      create: async (prompt: string) => {
        const { requestId } = await phone.createSession(s.space.spaceId, prompt);
        return waitFor("the session to start", async (seen) => {
          const r = await phone.sessionRequest(requestId);
          seen.value = r;
          return r.sessionId ?? undefined;
        }, { timeoutMs: TURN_MS });
      },
    };
  };

  it("L1 four sessions on one login: no check of their own, and one sign-in for all once it has ended", async () => {
    const w = world();
    const names = ["one", "two", "three", "four"];
    // The two devices share one stand-in. Only the laptop's daemon names a Claude folder, so what has none is the server's.
    const calls = join(w.s.runDir, "server-claude.log");
    w.replaceClaude(readFileSync(w.stubs.claude, "utf8").replace("#!/bin/sh\n", `#!/bin/sh\n[ -n "\${CLAUDE_CONFIG_DIR:-}" ] || echo "$*" >> '${calls}'\n`));
    const checks = () => readFileSync(calls, "utf8").split("\n").filter((l) => l.startsWith("auth status")).length;
    await step("the owner signs in", "lunafold agent login claude (agents.md §3.10)", async () => {
      await w.phone.setMode("cloud");
      await w.phone.machineAction("start");
      await w.claudeThere("not signed in", (c) => c.kind === "none");
      await w.signIn();
      await w.claudeThere("signed in", (c) => c.ok);
    });

    const file = () => [readFileSync(w.login, "utf8"), statSync(w.login).mtimeMs, checks()];
    const before = file();
    const ids = await step("four sessions are in the middle of a reply at once, and each ends its own", "one agent for each session, without a credential (agents.md §2.2)", async () => {
      const created = await Promise.all(names.map((n) => w.create(`fake:permission\nfake:echo reply of ${n}`)));
      const asked = await waitFor("all four to ask at the same time", async (seen) => {
        const all = await Promise.all(created.map((id) => w.phone.session(id)));
        seen.value = all.map((x) => x.state);
        return all.every((x) => x.state === "awaiting_permission") ? all.map((x) => (x.permissions as { requestId: string }[])[0]!.requestId) : undefined;
      }, { timeoutMs: TURN_MS });
      await Promise.all(created.map((id, i) => w.phone.web("POST", `/v1/sessions/${id}/permissions/${asked[i]}`, { outcome: { outcome: "selected", optionId: "reject" } })));
      await Promise.all(created.map((id, i) => w.says(id, `reply of ${names[i]}`)));
      return created;
    });
    expect(file(), "Claude's file and the server's checks of it").toEqual(before);
    expect(before[2]).toBeGreaterThan(0);

    await step("the login ends: all four wait, and go on by themselves after one sign-in", "paused(agent_auth_missing) (modes.md §3.2)", async () => {
      writeFileSync(w.login, JSON.stringify({ fake: FAKE_LOGIN, loginExpiresAt: new Date(Date.now() - DAY_MS).toISOString() }));
      await w.claudeThere("signed out", (c) => c.kind === "none");
      await Promise.all(ids.map((id, i) => w.phone.prompt(id, `fake:echo ${names[i]} again`)));
      await Promise.all(ids.map((id) => w.waits(id)));
      await w.signIn();
      await Promise.all(ids.map((id, i) => w.says(id, `${names[i]} again`)));
      expect(w.provider.processes, "no restart").toHaveLength(1);
    });
  });

  it("L2 power loss while a check renews the login: the old login goes on, or the phone asks for a new one", async () => {
    const w = world();
    const standIn = readFileSync(w.stubs.claude, "utf8");
    const renewing = join(w.s.runDir, "renewing");
    /** Cuts the power in the middle of a renewal that writes to `target`; returns when. Only the server's claude renews. */
    const cut = async (target: string): Promise<number> => {
      const renew = `if [ "$1 $2" = "auth status" ] && [ -z "\${CLAUDE_CONFIG_DIR:-}" ]; then printf '{"fake":"half of a new lo' > '${target}'; : > '${renewing}'; sleep 600; fi`;
      w.replaceClaude(standIn.replace("#!/bin/sh\n", `#!/bin/sh\n${renew}\n`)); // another claude: the kept answer does not hold
      await waitFor("a check to be in the middle of the renewal", () => existsSync(renewing) || undefined, { timeoutMs: STATUS_MS });
      const server = w.provider.current;
      if (server?.pid === undefined) throw new Error("the server is not running");
      const groups = groupsOf(server.pid);
      const at = Date.now();
      signalGroups(groups, "SIGKILL");
      await server.wait();
      await waitFor("nothing to run on the server any more", () => aliveIn(groups).length === 0 || undefined, { timeoutMs: 10_000 });
      w.replaceClaude(standIn);
      rmSync(renewing);
      await waitFor("the hub to see the server gone", async (seen) => {
        const { state } = await w.phone.machine();
        seen.value = state;
        return state === "stopped" || state === "failed" ? true : undefined;
      }, { timeoutMs: TURN_MS });
      await w.phone.machineAction("start");
      return at;
    };
    const signedIn = join(w.runner.data, "state", "agent-sign-in.json");
    await w.claudeThere("signed in", (c) => c.ok);
    const [login, time] = [readFileSync(w.login, "utf8"), readFileSync(signedIn, "utf8")];

    await step("cut beside the old login: the server works on after its start, with no question", "the login file is Claude's own; the runner looks again after a start (agents.md §3.6)", async () => {
      const at = await cut(`${w.login}.tmp.1`);
      await w.claudeThere("signed in after the start", (c) => c.ok && c.checkedAt > at && c.loginExpiresAt === Date.UTC(2099, 11, 31));
      await w.says(await w.create("fake:echo on the old login"), "on the old login");
      expect([readFileSync(w.login, "utf8"), readFileSync(signedIn, "utf8")]).toEqual([login, time]);
    });

    await step("cut in the middle of the file: the server says that Claude is signed out, and one sign-in lets the prompt run", "paused(agent_auth_missing), agent login (agents.md §3.10)", async () => {
      const at = await cut(w.login);
      await w.claudeThere("signed out after the start", (c) => c.kind === "none" && c.checkedAt > at);
      const { requestId } = await w.phone.createSession(w.s.space.spaceId, "fake:echo on a new login");
      await waitFor("the prompt to wait for the sign-in", async (seen) => {
        seen.value = await w.phone.sessionRequest(requestId);
        return (seen.value as { pausedReason: string | null }).pausedReason === "agent_auth_missing" || undefined;
      }, { timeoutMs: TURN_MS });
      await w.signIn();
      const id = await waitFor("the session to start", async () => (await w.phone.sessionRequest(requestId)).sessionId ?? undefined, { timeoutMs: STATUS_MS });
      await w.says(id, "on a new login");
      expect(w.provider.processes).toHaveLength(3);
    });
  });
});
