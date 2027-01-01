// What a server and a laptop say of its power, against the examples of the contracts (power.md §10, stream.md §7.6).
import { describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { takeKeyResult, takeOffState, takePower, takePowers, takeResult } from "../src/control/power/checks.ts";
import type { Json } from "./helpers/client.ts";

declare global {
  interface ImportMeta {
    glob<T>(pattern: string, options: { eager: true; query?: string; import: "default" }): Record<string, T>;
  }
}

const files = import.meta.glob<Json>("../../contracts/examples/power/*.json", { eager: true, import: "default" });
const one = (v: unknown) => takePowers([v])?.[0];
const plan = (v: Json) => takePower({ provider: v.provider, plan: v, planHash: "a".repeat(64) })?.plan;
const TAKES: Record<string, (v: Json) => unknown> = { PowerReport: takePower, PowerAdopted: one, PowerPlan: plan, PowerOrderResult: takeResult, KeyOrderResult: takeKeyResult, OffState: takeOffState };
const PLAIN = { ...files["../../contracts/examples/power/PowerReport.json"] };
const RESULT = files["../../contracts/examples/power/PowerOrderResult.json"];

describe("what a device says of a server's power", () => {
  it("takes every right example as it is, and no wrong one", () => {
    const seen = { right: 0, wrong: 0 };
    for (const [path, value] of Object.entries(files)) {
      const [, invalid, kind] = /\/(invalid-)?(\w+)[^/]*\.json$/.exec(path)!;
      const take = TAKES[kind!];
      if (take === undefined) continue;
      const taken = take(value);
      if (invalid === undefined) expect(taken, path).toEqual(value);
      // An unknown field is a newer device's: it is left out, and the rest counts.
      else if (taken != null) expect(Object.keys(value as object).length, path).toBeGreaterThan(Object.keys(taken).length);
      seen[invalid === undefined ? "right" : "wrong"] += 1;
    }
    expect(seen.right).toBeGreaterThan(18);
    expect(seen.wrong).toBeGreaterThan(12);
  });

  it("drops a report with one wrong field whole, and keeps a newer device's words out", () => {
    for (const wrong of [{ planHash: "x" }, { off: false }, { off: "yes" }, { provider: "aws" }, { noPlan: "ids" }, { plan: { ...PLAIN.plan, id: "42; reboot" } }, { plan: undefined }, { programs: [] }, { programs: [{ name: "a\nb", since: 1 }] }]) {
      expect(takePower({ ...PLAIN, ...wrong }), JSON.stringify(wrong)).toBeUndefined();
    }
    expect(takePower({ ...PLAIN, new: 1, plan: { ...PLAIN.plan, command: "rm" } })).toEqual(PLAIN);
    for (const none of [null, 1, "x", [], {}]) expect(takePower(none)).toBeUndefined();
  });

  it("leaves out a wrong adopted server alone", () => {
    const good = files["../../contracts/examples/power/PowerAdopted.json"];
    expect(takePowers([good, { machineId: good.machineId }, 7, { ...good, planHash: "x" }])).toEqual([good]);
    expect(takePowers("x")).toBeUndefined();
  });

  it("reads a class and a state that it does not know, and cuts only the message", () => {
    const take = (more: Json) => takeResult({ ...RESULT, result: { ...RESULT.result, ...more } })?.result;
    expect(take({ class: "a_new_one" })?.class).toBe("failed");
    expect(take({ state: "a_new_one" })?.state).toBe("unknown");
    expect(take({ message: "ä".repeat(5000) })?.message).toBe("ä".repeat(DEFAULTS.powerMessageMaxChars));
    for (const wrong of [{ class: 1 }, { machineId: "dev_x" }, { action: "erase" }, { at: -1 }, { message: undefined }]) expect(take(wrong), JSON.stringify(wrong)).toBeUndefined();
  });
});
