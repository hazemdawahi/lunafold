// A permission that the owner removes on his computer goes on his server, too (state.md §14.6, D-906 to D-908), through
// the real router, daemon and runner. The stand-in agent's `fake:bash` reads the allow rules at each question: a command
// that is allowed on the computer runs on the server without one; once the rule is gone from the computer's
// settings.json, the next prompt asks; and what was allowed on the server itself still runs without a question. A
// project's own settings file goes with the files of the workspace, and waits for review once the server wrote it: a
// rule that is removed there goes all the same (state.md §10.4). The server then takes the computer's file as it is, and
// its own text stays in its kept/files (§18.14, D-1588).
import { existsSync, mkdirSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { describe, expect, it } from "vitest";
import { harnessEnv } from "../src/paths.ts";
import type { Entry } from "../src/phone.ts";
import { eventsOf, step } from "../src/scenario.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const SYNC_MS = 60_000;
const REPLY_MS = 90_000;
const [LS, RM, OWN] = ["Bash(ls)", "Bash(rm -rf build)", "Bash(make)"];

if (gate.binaries === null) {
  it.skip(`a removed permission waits for: ${gate.missing.join("; ")}`, () => {});
}

const settings = (dir: string) => join(dir, "settings.json");
const rules = (file: string) => (JSON.parse(readFileSync(file, "utf8")) as { permissions?: { allow?: string[] } }).permissions?.allow ?? [];
const allowed = (dir: string) => rules(settings(dir));

describe.skipIf(gate.binaries === null)("a permission that is removed on the computer", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));

  it("is gone on the server at the next prompt, and the server's own stays", async () => {
    const s = stack();
    const { laptop, runner, phone } = s;
    if (laptop === null || runner === null) throw new Error("the stack has no devices");
    const machineId = s.machine.device.deviceId;

    /** The version of settings.json that the hub holds. */
    const version = async () => {
      const page = (await phone.bearer<{ entries: Entry[] }>(laptop.deviceToken(), "GET", "/v1/ns/agt_claude/index?limit=1000&prefix=config")).body;
      return page.entries.find((e) => e.path === "config/settings.json")?.version ?? 0;
    };
    /** Writes the computer's allow list and waits until the hub has it. */
    const allow = async (...rules: string[]) => {
      const before = await version();
      mkdirSync(laptop.claudeConfigDir, { recursive: true });
      writeFileSync(settings(laptop.claudeConfigDir), `${JSON.stringify({ model: "opus", permissions: { allow: rules } })}\n`);
      await waitFor("the computer's settings at the hub", async () => ((await version()) > before ? true : undefined), { timeoutMs: SYNC_MS });
    };
    let sessionId = "";
    let replies = 0;
    const asked = async () => eventsOf(await phone.allEvents(sessionId), "permission.requested");
    /** Waits for the end of the next reply, which must have run on the server without a new question. */
    const ranUnasked = async (questions: number, rule: string) => {
      const n = ++replies;
      const end = await waitFor(`reply ${n} ended, or asked`, async (seen) => {
        const all = await phone.allEvents(sessionId);
        seen.value = all.slice(-4).map((e) => `${e.type} ${e.eventKey}`);
        if (eventsOf(all, "permission.requested").length > questions) throw new Error(`the server asked for ${rule}`);
        return eventsOf(all, "turn.ended")[n - 1];
      }, { timeoutMs: REPLY_MS });
      expect(end.deviceId, "the device that ran the reply").toBe(machineId);
      await waitFor("the result of the command", async () => (JSON.stringify(await phone.allEvents(sessionId)).includes(`permission: not asked, ${rule} is allowed`) ? true : undefined), { timeoutMs: 30_000 });
    };

    await step("a command that the computer allows runs on the server without a question", "config upload and materialization (config_upload.go, config_apply.go)", async () => {
      await allow(LS, RM);
      const { requestId } = await phone.createSession(s.space.spaceId, "fake:bash rm -rf build", "", undefined, machineId);
      sessionId = await waitFor("the session request is created", async (seen) => {
        const r = await phone.sessionRequest(requestId);
        seen.value = r;
        if (r.state === "failed" || r.state === "cancelled") throw new Error(`session request ${r.state}: ${JSON.stringify(r.error)}`);
        return r.state === "created" && r.sessionId !== null ? r.sessionId : undefined;
      }, { timeoutMs: REPLY_MS });
      await ranUnasked(0, RM);
    });

    await step("a command that was allowed on the server itself runs there, too", "Claude Code writes such a rule into the server's own settings.json", async () => {
      const file = settings(runner.claudeConfigDir);
      const own = JSON.parse(readFileSync(file, "utf8")) as { permissions: { allow: string[] } };
      own.permissions.allow.push(OWN);
      writeFileSync(file, JSON.stringify(own));
      await phone.prompt(sessionId, "fake:bash make");
      await ranUnasked(0, OWN);
    });

    await step("the rule is removed on the computer: at the next prompt the server asks", "the join (sanitize.go), the setup before a prompt (engine/setup.go)", async () => {
      await allow(LS);
      await phone.prompt(sessionId, "fake:bash rm -rf build");
      const question = await waitFor("the question", async () => (await asked())[0], { timeoutMs: REPLY_MS });
      expect(allowed(runner.claudeConfigDir)).toEqual([LS, OWN]);
      await phone.answerPermission(sessionId, String(question.data.requestId), "allow-once");
      const n = ++replies;
      await waitFor("the end of the reply", async () => eventsOf(await phone.allEvents(sessionId), "turn.ended")[n - 1], { timeoutMs: REPLY_MS });
    });

    await step("what the server allowed itself still runs without a question", "the join (sanitize.go)", async () => {
      await phone.prompt(sessionId, "fake:bash make");
      await ranUnasked(1, OWN);
    });
  }, 600_000);

  it("goes out of a project's own settings file, too, though the server's version of it waits for review", async () => {
    const s = stack();
    const { laptop, runner } = s;
    if (laptop === null || runner === null) throw new Error("the stack has no devices");
    const path = "shop/.claude/settings.local.json";
    const mine = join(laptop.spacePath, path);
    const servers = join(runner.spaceRoot(s.space.davName), path);
    const allow = (file: string, ...allow: string[]) => {
      mkdirSync(dirname(file), { recursive: true });
      writeFileSync(file, `${JSON.stringify({ permissions: { allow } })}\n`);
    };
    const serverAllows = async (...want: string[]) => waitFor(`the server allows ${want.join(", ")}`, async (seen) => {
      seen.value = existsSync(servers) ? readFileSync(servers, "utf8") : "no file";
      return existsSync(servers) && JSON.stringify(rules(servers)) === JSON.stringify(want) ? true : undefined;
    }, { timeoutMs: SYNC_MS });

    await step("the server has the computer's rules of a project", "A1 sync of .claude/** (state.md §10)", async () => {
      allow(mine, LS, RM);
      await serverAllows(LS, RM);
    });

    await step("a rule that was allowed on the server waits for review on the computer", "the review of protected files (review.go)", async () => {
      allow(servers, LS, RM, OWN);
      await waitFor("the review", async (seen) => {
        seen.value = (await laptop.cli("review")).stdout;
        return String(seen.value).includes(path) ? true : undefined;
      }, { timeoutMs: SYNC_MS });
      expect(rules(mine)).toEqual([LS, RM]);
    });

    await step("a rule is removed on the computer: it goes on the server, which keeps its own text beside", "takeBack and keepRules (sync/rulefiles.go)", async () => {
      const text = readFileSync(servers, "utf8");
      allow(mine, LS);
      await serverAllows(LS);
      expect(rules(mine)).toEqual([LS]);
      const kept = join(runner.stateDir, "kept", "files");
      const texts = readdirSync(kept, { recursive: true }).map(String).filter((p) => p.endsWith("settings.local.json")).map((p) => readFileSync(join(kept, p), "utf8"));
      expect(texts, "what was allowed there can be looked up").toContain(text);
    });
  }, 300_000);
});
