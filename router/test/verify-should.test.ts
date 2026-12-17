// B1-verify: SHOULD item S5, the DO storage warning (files-api.md §3.2). The alarm raises `storage_over_budget`
// `{limitName: "doStorage", percent}` above 50 % and again above 80 % of 10 GB (1 GB on Free) and clears it below 50 %.
// The database size is faked on the Db object: a database that large cannot be made in a test.
import { runDurableObjectAlarm, runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import type { Env } from "../src/env.ts";
import { setClock } from "../src/lib/clock.ts";
import { bootstrap, call, ok, type Deployment, type Json } from "./helpers/client.ts";

// One hour ahead of real time: alarms the router schedules never fire on their own during the run.
const clock = { t: Date.now() + 3_600_000 };
let dep: Deployment;
let size = 0;
const stub = () => env.CONTROL.getByName("control");

/** Makes `db.databaseSize` report `size` instead of the real SQLite size. */
function fakeSize(app: App): void {
  Object.defineProperty(app.db, "databaseSize", { configurable: true, get: () => size });
}

async function doStorage(): Promise<Json[]> {
  const status = await ok(call("GET", "/v1/status", { token: dep.laptop.token }));
  return (status.warnings as Json[]).filter((w) => w.code === "storage_over_budget" && w.details?.limitName === "doStorage").map((w) => w.details);
}

async function alarmWith(bytes: number): Promise<void> {
  size = bytes;
  clock.t += 60_000;
  expect(await runDurableObjectAlarm(stub())).toBe(true);
}

beforeAll(async () => {
  setClock(() => clock.t);
  dep = await bootstrap("none");
  await runInDurableObject(stub(), async (instance: Control) => fakeSize((instance as unknown as { app: App }).app));
});

afterAll(() => setClock(null));

describe("DO storage warning (files-api.md §3.2)", () => {
  it("warns above 50 % and again above 80 % of 10 GB, and clears below 50 %", async () => {
    await alarmWith(4_990_000_000);
    expect(await doStorage()).toEqual([]);
    await alarmWith(5_500_000_000);
    expect(await doStorage()).toEqual([{ limitName: "doStorage", percent: 55 }]);
    // Same band: the warning is not raised again.
    await alarmWith(7_000_000_000);
    expect(await doStorage()).toEqual([{ limitName: "doStorage", percent: 55 }]);
    await alarmWith(8_600_000_000);
    expect(await doStorage()).toEqual([{ limitName: "doStorage", percent: 86 }]);
    await alarmWith(1_000_000_000);
    expect(await doStorage()).toEqual([]);
  });

  it("uses 1 GB on the Free plan", async () => {
    await runInDurableObject(env.CONTROL.getByName("free-do-storage"), async (_instance: Control, state: DurableObjectState) => {
      const app = new App(state, { ...(env as Env), LUNAFOLD_PLAN: "free" } as Env);
      await app.init();
      fakeSize(app);
      size = 550_000_000;
      (app as unknown as { doStorageWarning(at: number): void }).doStorageWarning(clock.t);
      const shown = app.status(clock.t).warnings.filter((w) => w.code === "storage_over_budget").map((w) => w.details);
      expect(shown).toEqual([{ limitName: "doStorage", percent: 55 }]);
    });
  });
});
