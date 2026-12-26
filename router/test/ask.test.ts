// A question to a device (D-853): asked once on the open connection, answered by that device alone, and over when nobody
// can answer it any more. The clock is the real one: what should come has minutes, only what never comes has little time.
import { describe, expect, it } from "vitest";
import { Ask } from "../src/control/ask.ts";
import type { OutMsg } from "../src/control/hub.ts";

const LAPTOP = "dev_01m9zkxhfgt1v2w3x4y5z6a7b8";
const SERVER = "dev_01m9zkxhfgt1v2w3x4y5z6a7b9";
const LONG = 60_000;

/** A hub on which the devices of `there` have a connection. */
function setup(openMax = 8, there = new Set([LAPTOP, SERVER])) {
  const sent: { to: string; msg: OutMsg }[] = [];
  const hub = {
    toDevice(to: string, msg: OutMsg): boolean {
      if (!there.has(to)) return false;
      sent.push({ to, msg });
      return true;
    },
  };
  return { ask: new Ask(hub, openMax), sent, there, id: (n: number) => sent[n]!.msg["id"] };
}

const code = (p: Promise<unknown>) => p.then(() => "answered", (err: { code?: string }) => err.code);

describe("a question to a device", () => {
  it("goes out once, with an id of its own, and brings the answer", async () => {
    const { ask, sent, id } = setup();
    const said = ask.ask(LAPTOP, { type: "job.read", jobId: "j" }, LONG);
    expect(sent).toEqual([{ to: LAPTOP, msg: { type: "job.read", jobId: "j", id: expect.stringMatching(/^r[0-9a-z]{26}$/) } }]);
    expect(ask.answered(LAPTOP, id(0), { size: 3 })).toBe(true);
    expect(await said).toEqual({ size: 3 });
    expect(ask.answered(LAPTOP, id(0), { size: 4 })).toBe(false);
    expect(sent).toHaveLength(1);
  });

  it("gives each of two questions its own answer, also in the other order", async () => {
    const { ask, id } = setup();
    const both = [ask.ask(LAPTOP, { type: "a" }, LONG), ask.ask(LAPTOP, { type: "b" }, LONG)];
    ask.answered(LAPTOP, id(1), { to: "b" });
    ask.answered(LAPTOP, id(0), { to: "a" });
    expect(await Promise.all(both)).toEqual([{ to: "a" }, { to: "b" }]);
  });

  it("is unavailable at once without a connection, and nothing goes out when the device comes back", async () => {
    const { ask, sent, there } = setup(8, new Set());
    expect(await code(ask.ask(LAPTOP, { type: "job.stop" }, LONG))).toBe("unavailable");
    there.add(LAPTOP);
    expect(sent).toEqual([]);
  });

  it("is unavailable without an answer in time, and drops the one that comes later", async () => {
    const { ask, sent, id } = setup();
    expect(await code(ask.ask(LAPTOP, { type: "job.stop" }, 20))).toBe("unavailable");
    expect(ask.answered(LAPTOP, id(0), {})).toBe(false);
    expect(ask.refused(LAPTOP, id(0), { code: "not_found" })).toBe(false);
    expect(sent).toHaveLength(1);
  });

  it("ends with the connection of its own device, not of another one", async () => {
    const { ask, id } = setup();
    const lost = ask.ask(LAPTOP, { type: "a" }, LONG);
    const stays = ask.ask(SERVER, { type: "b" }, LONG);
    ask.gone(LAPTOP);
    expect(await code(lost)).toBe("unavailable");
    expect(ask.answered(LAPTOP, id(0), {})).toBe(false);
    expect(ask.answered(SERVER, id(1), { ok: 1 })).toBe(true);
    expect(await stays).toEqual({ ok: 1 });
  });

  it("takes no answer from another device, and none without a proper id", async () => {
    const { ask, id } = setup();
    const said = ask.ask(LAPTOP, { type: "a" }, LONG);
    expect(ask.answered(SERVER, id(0), { from: "another" })).toBe(false);
    expect(ask.refused(SERVER, id(0), { code: "forbidden" })).toBe(false);
    for (const replyTo of [undefined, null, 7, {}, "", "__proto__", "r1"]) expect(ask.answered(LAPTOP, replyTo, {})).toBe(false);
    ask.answered(LAPTOP, id(0), { from: "it" });
    expect(await said).toEqual({ from: "it" });
  });

  it("reads an answer without a result as an empty one", async () => {
    const { ask, id } = setup();
    for (const [n, result] of [undefined, null, "text", [1]].entries()) {
      const said = ask.ask(LAPTOP, { type: "a" }, LONG);
      ask.answered(LAPTOP, id(n), result);
      expect(await said).toEqual({});
    }
  });

  it("passes on forbidden, not_found and what is wrong with a file, makes anything else unavailable, and repeats no word of the device", async () => {
    const { ask, id } = setup();
    const refusals = ["forbidden", "not_found", "insufficient_storage", "invalid_request", "invalid_path", "never_synced_path", "protected_path"];
    const cases: [unknown, string][] = [...refusals.map((c): [string, string] => [c, c]), ["unauthorized", "unavailable"], ["constructor", "unavailable"], [undefined, "unavailable"]];
    for (const [n, [said, heard]] of cases.entries()) {
      const p = ask.ask(LAPTOP, { type: "a" }, LONG);
      expect(ask.refused(LAPTOP, id(n), { code: said, message: "MARKED" } as { code?: unknown })).toBe(true);
      const err = (await p.catch((e: unknown) => e)) as { code: string; message: string };
      expect(err.code).toBe(heard);
      expect(err.message).not.toContain("MARKED");
    }
  });

  it("holds at most so many open questions for each device, and counts none that is over", async () => {
    const { ask, sent, id } = setup(2);
    const open = [ask.ask(LAPTOP, { type: "a" }, LONG), ask.ask(LAPTOP, { type: "b" }, LONG)];
    const err = (await ask.ask(LAPTOP, { type: "c" }, LONG).catch((e: unknown) => e)) as { code: string; details: { retryAfterMs: number } };
    expect(err.code).toBe("rate_limited");
    expect(err.details.retryAfterMs).toBeGreaterThan(0);
    expect(err.details.retryAfterMs).toBeLessThanOrEqual(LONG);
    expect(sent).toHaveLength(2);
    const other = ask.ask(SERVER, { type: "d" }, LONG);
    ask.answered(LAPTOP, id(0), {});
    await open[0];
    const next = ask.ask(LAPTOP, { type: "e" }, LONG);
    expect(sent).toHaveLength(4);
    ask.gone(LAPTOP);
    ask.gone(SERVER);
    expect(await Promise.all([open[1]!, other, next].map(code))).toEqual(["unavailable", "unavailable", "unavailable"]);
  });

  it("sends an urgent one however many are open, and does not count it", async () => {
    const { ask, sent, id } = setup(1);
    const urgent = [ask.ask(LAPTOP, { type: "stop" }, LONG, true)];
    const read = ask.ask(LAPTOP, { type: "read" }, LONG);
    urgent.push(ask.ask(LAPTOP, { type: "stop" }, LONG, true));
    expect(await code(ask.ask(LAPTOP, { type: "read" }, LONG))).toBe("rate_limited");
    expect(sent.map((s) => s.msg.type)).toEqual(["stop", "read", "stop"]);
    for (const n of [0, 1, 2]) ask.answered(LAPTOP, id(n), { n });
    expect(await Promise.all([...urgent, read])).toEqual([{ n: 0 }, { n: 2 }, { n: 1 }]);
  });
});
