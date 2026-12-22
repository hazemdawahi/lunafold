// Push notifications (push.md) through the real router, the real daemon with the fake ACP agent, and a fake push service
// that reads each push as the phone's browser would. No page is open, so nothing is on a screen. Each push is compared
// whole and all of them as one list: nothing else is in them, and each thing rang once.
// - A permission question rings notifyDelayMs after it came. One answered before that rings nothing, and neither does
//   the end of its short reply; a reply that ends with a question does.
// - A plan in a plain claude in a terminal rings until the terminal took the answer. This process plays that claude: it
//   runs the hooks, so the daemon takes it for the terminal's, and it is in the list of live sessions that claude keeps.
// - A laptop that falls asleep in the middle of a reply rings notifySleepAfterMs later, and a nap rings nothing.
import { execFileSync } from "node:child_process";
import { mkdirSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { afterAll, describe, expect, it } from "vitest";
import { DEFAULTS, type CurrentTurn, type PendingPermission, type PushAddress, type PushStatus, type PushTestResponse } from "../../contracts/ts/src/index.ts";
import { harnessEnv, port } from "../src/paths.ts";
import { FakePushService } from "../src/push.ts";
import { eventsOf, step } from "../src/scenario.ts";
import { LAPTOP_NAME, SPACE_NAME, startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);

if (gate.binaries === null) {
  it.skip(`push notifications wait for: ${gate.missing.join("; ")}`, () => {});
}

describe.skipIf(gate.binaries === null)("push notifications with the app closed", () => {
  const service = new FakePushService(port(env.portBase, "push"));
  const stack = useStack(async () => {
    await service.listen();
    return startStack({ env, binaries: gate.binaries, routerVars: { LOCAL_PUSH_URL: service.url } });
  });
  afterAll(() => service.close());

  it("rings once for what waits for the owner, and for nothing else", async () => {
    const s = stack();
    const { laptop, phone } = s;
    const bin = gate.binaries?.lunafold;
    if (laptop === null || bin === undefined) throw new Error("the stack has no laptop");

    const expected: unknown[] = [];
    /** Waits for the next push, which says `body` and opens `path`; returns when it came. */
    const rings = async (body: string, path: string, title = `${SPACE_NAME} on ${LAPTOP_NAME}`, timeoutMs = 30_000): Promise<number> => {
      expected.push({ web_push: 8030, notification: { title, body, navigate: s.router.origin + path, tag: expect.any(String), renotify: true } });
      const push = await waitFor(`the push "${body}"`, () => {
        if (service.wrong.length > 0) throw service.wrong[0];
        return service.got[expected.length - 1];
      }, { timeoutMs });
      expect(service.got.map((p) => p.message)).toEqual(expected);
      return push.at;
    };
    const notifications = async () => (await phone.web<PushStatus>("GET", "/v1/push")).body;
    /** What the page would show for the last ring; null once that is answered. */
    const waitsNoMore = () => waitFor("nothing waits any more", async () => ((await notifications()).last?.path === null ? true : undefined), { timeoutMs: 15_000 });

    const start = async (prompt: string): Promise<string> => {
      const { requestId } = await phone.createSession(s.space.spaceId, prompt);
      return waitFor("the session is created", async (seen) => {
        const r = await phone.sessionRequest(requestId);
        seen.value = r;
        return r.sessionId ?? undefined;
      }, { timeoutMs: 60_000 });
    };
    const inState = (id: string, state: string) =>
      waitFor(`the session is ${state}`, async (seen) => {
        const ss = await phone.session(id);
        seen.value = ss;
        return ss.state === state ? ss : undefined;
      }, { timeoutMs: 60_000 });
    const asked = (id: string) => waitFor("the agent asks for permission", async () => ((await phone.session(id)).permissions as PendingPermission[])[0], { timeoutMs: 60_000 });
    const sayNo = (id: string, requestId: string) => phone.web("POST", `/v1/sessions/${id}/permissions/${requestId}`, { outcome: { outcome: "selected", optionId: "reject" } });
    const repliesEnded = (id: string, n: number) =>
      waitFor(`${n} replies ended`, async () => (eventsOf(await phone.allEvents(id), "turn.ended").length === n ? true : undefined), { timeoutMs: 60_000 });

    await step("the phone's browser gives its address; a test push reaches it", "router routes and sender (push.md §6, §7)", async () => {
      await waitFor("the laptop is online", async () => ((await phone.devices()).find((d) => d.kind === "laptop")?.presence === "online" ? true : undefined), { timeoutMs: 30_000 });
      const { pushId } = (await phone.web<PushAddress>("POST", "/v1/push/addresses", await service.subscribe((await notifications()).publicKey))).body;
      expect((await phone.web<PushTestResponse>("POST", "/v1/push/test", { pushId })).body).toEqual({ result: "sent" });
      await rings("Notifications work on this device.", "/#/", "Lunafold");
    });

    const first = await step("a permission question rings once, notifyDelayMs after it came", "daemon permission.requested; router rules and alarm (push.md §1, §2)", async () => {
      const id = await start("fake:permission\nfake:echo done");
      const { requestId, requestedAt } = await asked(id);
      const rangAt = await rings("Claude asks before it runs a command.", `/#/s/${id}`);
      expect(rangAt - requestedAt).toBeGreaterThanOrEqual(DEFAULTS.notifyDelayMs);
      expect((await notifications()).last?.path).toBe(`/#/s/${id}`);
      await sayNo(id, requestId);
      await waitsNoMore();
      await repliesEnded(id, 1);
      return id;
    });

    await step("an answer within notifyDelayMs keeps the phone silent, and so does the end of a short reply", "push.md §2", async () => {
      await phone.prompt(first, "fake:permission\nfake:echo done");
      const { requestId, requestedAt } = await asked(first);
      await sayNo(first, requestId);
      expect(Date.now() - requestedAt, "the test answered in time").toBeLessThan(DEFAULTS.notifyDelayMs);
      await repliesEnded(first, 2);
      await sleep(DEFAULTS.notifyDelayMs + 3_000);
      expect(service.got).toHaveLength(expected.length);
    });

    await step("a reply that ends with a question rings", "daemon tailer: the text can come after turn.ended (push.md §1)", async () => {
      await phone.prompt(first, "fake:echo Which file do you mean?");
      await rings("Claude asks you a question.", `/#/s/${first}`);
    });

    await step("a plan in a plain claude in a terminal rings until the terminal took the answer", "hooks: terminalAsk, Claude Code's list of live sessions (agents.md §3.4, §4.1)", async () => {
      const live = join(laptop.claudeConfigDir, "sessions", `${process.pid}.json`);
      const claudeSays = (status: string) => writeFileSync(live, JSON.stringify({ pid: process.pid, sessionId: first, cwd: laptop.spacePath, entrypoint: "cli", status }));
      const hook = (event: string, extra: Record<string, unknown> = {}) => {
        const input = JSON.stringify({ session_id: first, cwd: laptop.spacePath, hook_event_name: event, permission_mode: "plan", ...extra });
        return execFileSync(bin, ["hook", event], { env: laptop.env(), cwd: laptop.spacePath, input, timeout: 15_000 }).toString();
      };
      const plan = { tool_name: "ExitPlanMode", tool_input: { plan: "1. Write it" } };
      mkdirSync(join(live, ".."), { recursive: true });
      claudeSays("busy");
      hook("SessionStart", { source: "resume" });
      hook("UserPromptSubmit", { prompt: "plan it", source: "user" });
      hook("PreToolUse", { ...plan, tool_use_id: "toolu_e2eplan" });
      expect(hook("PermissionRequest", plan), "the terminal shows its own dialog").toBe("");
      claudeSays("waiting");
      expect((await inState(first, "awaiting_permission")).terminalAsk).toBe("plan");
      await rings("Claude asks about its plan.", `/#/s/${first}`);
      claudeSays("busy");
      await inState(first, "running");
      await waitsNoMore();
      hook("Stop", { stop_hook_active: false });
      await inState(first, "idle");
      rmSync(live);
    });

    await step("a laptop that falls asleep in the middle of a reply rings notifySleepAfterMs later; a nap rings nothing", "presence.sleeping, the paused session, presence.awake (push.md §3)", async () => {
      await phone.setMode("laptop"); // else the reply goes on at the machine, which rings nothing
      const id = await start("fake:sleep 120000");
      await inState(id, "running");
      await laptop.control.power("will_sleep");
      await inState(id, "paused");
      await laptop.control.power("did_wake");
      // The agent goes on with the reply that was cut and ends it at once; then it takes this prompt.
      const { prompt } = await phone.prompt(id, "fake:sleep 120000");
      await waitFor("the second reply runs", async () => ((await phone.session(id)).currentTurn as CurrentTurn | null)?.promptId === prompt.promptId || undefined, { timeoutMs: 60_000 });
      const sleptAt = Date.now();
      await laptop.control.power("will_sleep");
      await laptop.control.network(false);
      // A ring that the nap had left behind would come earlier.
      expect((await rings("The computer fell asleep in the middle of a reply.", `/#/s/${id}`, undefined, 120_000)) - sleptAt).toBeGreaterThanOrEqual(DEFAULTS.notifySleepAfterMs);
      await laptop.control.power("did_wake");
      await laptop.control.network(true);
      await waitsNoMore();
    });

    expect(service.got.map((p) => p.message)).toEqual(expected);
    expect(service.wrong).toEqual([]);
  }, 600_000);
});
