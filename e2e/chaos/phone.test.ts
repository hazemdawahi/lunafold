// Chaos: a permission question while the phone or the computer loses its connection (files-api.md §10.8, D-687; stream.md
// §4.1, §4.3). The phone reaches the hub through a TCP fault proxy. Wherever the link breaks, before the answer leaves,
// after the hub took it, or while the computer is away, the tap that is sent again counts once and the command runs once.
import { existsSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import type { Binaries } from "../src/binaries.ts";
import { requestJson } from "../src/http.ts";
import { harnessEnv } from "../src/paths.ts";
import { SESSION_COOKIE, type CanonicalEvent } from "../src/phone.ts";
import { step } from "../src/scenario.ts";
import { scenarioGate } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { createSessionOn, KeptConnection, lastContiguousSeq, useNetworkRig, viewerVia, waitSession, waitTurnEnded, waitTurnStarted } from "./lib/network-stack.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);

if (gate.binaries === null) {
  it.skip(`chaos phone waits for: ${gate.missing.join("; ")}`, () => {});
}

interface Question {
  requestId: string;
  turnId: string;
  epoch: number;
  /** What the command writes: one line each time it runs. */
  file: string;
}

describe.skipIf(gate.binaries === null)("chaos phone: an answer around a cut (N14)", () => {
  const rig = useNetworkRig(env, gate.binaries as Binaries);
  let sessionId = "";

  const laptop = () => {
    const l = rig().stack.laptop;
    if (l === null) throw new Error("no laptop");
    return l;
  };

  /** The agent asks, and after the answer it runs a command that writes one line. */
  async function ask(name: string): Promise<Question> {
    const { phone } = rig().stack;
    await phone.stepUp();
    const file = `n14-${name}.txt`;
    const { prompt } = await phone.prompt(sessionId, `fake:permission\nfake:run echo ran >> ${file}`);
    const started = await waitTurnStarted(phone, sessionId, prompt.promptId);
    const open = await waitFor("an open question", async () => ((await phone.session(sessionId)).permissions as { requestId: string }[] | undefined)?.[0], { timeoutMs: 30_000, intervalMs: 100 });
    return { requestId: open.requestId, turnId: String(started.data.turnId), epoch: Number(started.epoch), file };
  }

  /** The tap as the page sends it, through the phone's link: the hub's status, or null when no answer came. */
  async function tap(q: Question, optionId = "allow-once"): Promise<number | null> {
    const { stack: s, phoneProxy } = rig();
    try {
      const res = await requestJson<unknown>(`${phoneProxy.httpsUrl()}/v1/sessions/${sessionId}/permissions/${q.requestId}`, {
        method: "POST",
        body: { outcome: { outcome: "selected", optionId } },
        headers: { origin: s.router.origin, cookie: `${SESSION_COOKIE}=${s.phone.sessionCookie}`, "lunafold-request": "1", "user-agent": s.phone.userAgent },
        accept: [409],
        timeoutMs: 5_000,
      });
      return res.status;
    } catch {
      return null;
    }
  }

  const answersTo = async (q: Question): Promise<CanonicalEvent[]> => (await rig().stack.phone.allEvents(sessionId)).filter((e) => e.type === "permission.resolved" && e.data.requestId === q.requestId);
  const runs = (q: Question): number => {
    const path = join(laptop().spacePath, q.file);
    return existsSync(path) ? readFileSync(path, "utf8").split("\n").filter((l) => l === "ran").length : 0;
  };

  /** The reply goes on under the same lease, with one answer in the conversation, and the command ran once. */
  async function ranOnce(q: Question): Promise<void> {
    const { phone } = rig().stack;
    const ended = await waitTurnEnded(phone, sessionId, q.turnId);
    expect([ended.data.stopReason, Number(ended.epoch)]).toEqual(["end_turn", q.epoch]);
    const answers = await answersTo(q);
    expect(answers.map((e) => e.data.outcome)).toEqual([{ outcome: "selected", optionId: "allow-once" }]);
    expect(runs(q), "how often the command ran").toBe(1);
    const s = await waitSession(phone, sessionId, "the session is idle again", (x) => x.state === "idle");
    expect(s.pendingInputs, "nothing is left to answer").toBe(0);
  }

  it("setup: a session on the laptop", async () => {
    const { stack: s } = rig();
    const laptopId = s.boot.laptop.device.deviceId;
    await waitFor("laptop presence online", async () => ((await s.phone.devices()).find((d) => d.deviceId === laptopId)?.presence === "online" ? true : undefined), { timeoutMs: 30_000 });
    sessionId = await createSessionOn(s.phone, s.space.spaceId, "fake:echo ready", laptopId);
  });

  it("N14: the phone loses its link before the answer leaves; the question is still there after it, and the same tap counts", async () => {
    const { stack: s, phoneProxy } = rig();
    const page = await viewerVia(s, phoneProxy);
    await page.subscribeSession(sessionId, 0);
    const q = await ask("before");
    await step("no answer leaves the phone, and nothing runs", "files-api.md §10.8", async () => {
      phoneProxy.setAccept("refuse");
      phoneProxy.reset();
      expect(await tap(q)).toBeNull();
      await sleep(2_000);
      expect(await answersTo(q)).toEqual([]);
      expect(runs(q)).toBe(0);
    });
    await step("the page is back, shows the open question and sends the tap again", "stream.md §4.3; D-687", async () => {
      phoneProxy.heal();
      phoneProxy.setAccept("pass");
      const [since, before] = [lastContiguousSeq(page, sessionId), page.frames.length];
      await page.connect();
      await page.subscribe(["sessions", "status"]);
      await page.subscribeSession(sessionId, since);
      const changed = await waitFor("the session after the reconnect", () => page.frames.slice(before).find((f) => f.type === "session.changed"), { timeoutMs: 30_000 });
      const { permissions } = (changed as unknown as { session: { permissions: { requestId: string }[] } }).session;
      expect(permissions.map((p) => p.requestId)).toEqual([q.requestId]);
      expect(await tap(q)).toBe(200);
    });
    await ranOnce(q);
  });

  it("N14: the link breaks after the hub took the answer; the same tap again finds it answered", async () => {
    const { stack: s, phoneProxy } = rig();
    const q = await ask("after");
    const conn = new KeptConnection(s, phoneProxy);
    try {
      const before = new Set(phoneProxy.links().map((l) => l.id));
      expect((await conn.send("GET", "/v1/sessions")).status).toBe(200);
      const kept = phoneProxy.openLinks().filter((l) => !before.has(l.id)).map((l) => l.id);
      expect(kept, "one kept-alive connection").toHaveLength(1);
      phoneProxy.setFlow("down", { mode: "stall" }, { future: false, filter: (l) => l.id === kept[0] });
      let settled = "no answer yet";
      const first = conn.send("POST", `/v1/sessions/${sessionId}/permissions/${q.requestId}`, { outcome: { outcome: "selected", optionId: "allow-once" } }).then(
        (r) => (settled = String(r.status)),
        () => (settled = "cut"),
      );
      await waitFor("the hub took the answer", async () => ((await answersTo(q)).length > 0 ? true : undefined), { timeoutMs: 30_000, intervalMs: 50 });
      expect(settled, "the phone knows nothing of it").toBe("no answer yet");
      phoneProxy.reset((l) => l.id === kept[0]);
      await first;
      expect(settled).toBe("cut");
    } finally {
      conn.close();
    }
    expect(await tap(q), "the same tap again").toBe(409);
    expect(await tap(q, "reject"), "another answer changes nothing").toBe(409);
    await ranOnce(q);
  });

  it("N14: the computer is away when the phone answers; the answer waits in the hub and reaches the agent once", async () => {
    const q = await ask("away");
    const { control } = laptop();
    await control.network(false);
    try {
      await waitFor("the computer is away", async () => ((await control.status()).router.connected ? undefined : true), { timeoutMs: 30_000, intervalMs: 50 });
      expect(await tap(q)).toBe(200);
      expect(await tap(q), "sent once more").toBe(409);
      await sleep(5_000);
      expect(runs(q), "nothing runs while it is away").toBe(0);
    } finally {
      await control.network(true);
    }
    await ranOnce(q);
  });
});
