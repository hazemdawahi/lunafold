// What sleeps in this version (contracts/launch.md): every door of the hub stands in exactly one list.
import { describe, expect, it } from "vitest";
import refusal from "../../contracts/examples/common/ErrorResponse.not-in-this-version.json";
import { awakeIn, SLEEPING, SLEEPING_MESSAGES, SLEEPING_SETTINGS } from "../../contracts/ts/src/launch.ts";
import { MESSAGES } from "../src/control/background.ts";
import { route, type Route } from "../src/control/http.ts";
import { ASLEEP, HERE, PAGE_WRITES, refuseAsleep, refuseSettings } from "../src/control/launch.ts";
import type { Principal } from "../src/control/types.ts";
import { inApp } from "./helpers/push.ts";

const none = awakeIn({});
const all = awakeIn({ LUNAFOLD_AWAKE: "all" });
const laptop = { kind: "device", id: "dev_x", name: "x", deviceKind: "laptop" } as const satisfies Principal;
const page = { kind: "web_session" } as Principal;
const of = (name: string): Route => {
  const [method, pattern] = name.split(" ") as [string, string];
  return route(method, pattern, ["web"], () => ({ status: 200 }));
};
/** What a caller gets for a route: null when it goes on. */
const answer = (name: string, by: Principal | null, awake = none): unknown => {
  try {
    refuseAsleep(of(name), by, awake);
    return null;
  } catch (e) {
    return (e as { toBody(): unknown }).toBody();
  }
};
const no = (feature: string) => ({ ...refusal.error, details: { ...refusal.error.details, feature } });

describe("the lists of this version", () => {
  it("have every route of the hub exactly once, and none that it does not have", async () => {
    const routes = await inApp((app) => (app as unknown as { routes: Route[] }).routes.map((r) => `${r.method} /${r.pattern.join("/")}`));
    expect([...Object.values(ASLEEP).flat(), ...PAGE_WRITES, ...HERE].sort()).toEqual(routes.sort());
  });

  it("agree with the lists of a hub without sessions of our own", () => {
    const { refused, dropped, orders } = MESSAGES;
    const sessions = Object.entries(SLEEPING_MESSAGES).filter(([, feature]) => feature === "sessions").map(([type]) => type);
    expect(sessions.sort()).toEqual([...refused, ...dropped, ...orders].sort());
  });

  it("refuse each route of a feature that sleeps, whoever asks, and none that is awake", () => {
    for (const [feature, routes] of Object.entries(ASLEEP)) {
      for (const name of routes) {
        for (const by of [laptop, page]) {
          expect([name, answer(name, by)]).toEqual([name, feature === "sessions" ? null : no(feature)]); // background.ts answers for sessions
          expect([name, answer(name, by, all)]).toEqual([name, null]);
        }
      }
    }
    for (const name of HERE) expect([name, answer(name, page), answer(name, laptop), answer(name, null)]).toEqual([name, null, null, null]);
  });

  it("refuse a page's change of a file, and let a computer's through", () => {
    for (const name of PAGE_WRITES) {
      expect([name, answer(name, page), answer(name, laptop), answer(name, page, all)]).toEqual([name, no("page_files"), null, null]);
    }
  });

  it("refuse a route that stands in none", () => {
    expect(answer("POST /v1/new", laptop, all)).toMatchObject({ code: "not_supported", message: "POST /v1/new stands in no list of launch.ts" });
  });

  it("refuse a setting of a feature that sleeps, and no other", () => {
    for (const [field, feature] of Object.entries(SLEEPING_SETTINGS)) {
      expect(() => refuseSettings({ massDeletePercent: 40, [field]: 1 }, none)).toThrow(expect.objectContaining({ details: no(feature).details }));
      expect(() => refuseSettings({ [field]: 1 }, all)).not.toThrow();
    }
    expect(() => refuseSettings({ massDeleteMinFiles: 1, massDeletePercent: 40, historyRetentionDays: 30, storageBudgetBytes: 1, pathMode: "mirror", newSessionModes: {} }, none)).not.toThrow();
  });

  it("name features that there are", () => {
    expect(Object.keys(ASLEEP).filter((f) => !(SLEEPING as readonly string[]).includes(f))).toEqual([]);
  });
});
