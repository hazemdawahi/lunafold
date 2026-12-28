import { afterEach, beforeEach, describe, expect, it } from "vitest";
import type { ServerAdd } from "../src/contract.ts";
import { setFetch } from "../src/api/http.ts";
import { describeError } from "../src/api/errors.ts";
import { addsOf, createServerLine, letIn, takeAway, turnAway } from "../src/state/adds.ts";
import { app, signedOut } from "../src/state/app.ts";
import { lastLook } from "../src/state/remember.ts";
import { apiError, json } from "./helpers/fakeRouter.ts";
import { status } from "./helpers/hub.ts";

// New servers on their way in (src/state/adds.ts): what the hub lists, and what this page has just answered over it.

const add = (patch: Partial<ServerAdd> = {}): ServerAdd => ({ addId: "add_1", via: "line", state: "asks", name: "fsn1", word: "K7QM", createdAt: 1, expiresAt: 2, ...patch });
const hub = (...adds: ServerAdd[]) => status({ connects: ["server", "line"], adds });
const shown = () => addsOf(app.get().status);

let asked: Array<{ method: string; url: string; body: unknown }> = [];
let answer: () => Response | Promise<Response> = () => new Response(null, { status: 204 });
beforeEach(() => {
  asked = [];
  answer = () => new Response(null, { status: 204 });
  setFetch(async (url, init) => {
    asked.push({ method: init.method ?? "GET", url, body: init.body ? JSON.parse(String(init.body)) : null });
    return answer();
  });
  app.set({ auth: "signed_in", status: hub(add()) });
});
afterEach(() => {
  signedOut();
  app.set({ auth: "unknown", toasts: [] });
});

describe("the new servers", () => {
  it("are the hub's list, and none for a hub from before", () => {
    expect(shown()).toEqual([add()]);
    expect(addsOf(null)).toEqual([]);
    expect(addsOf(status())).toEqual([]);
    expect(addsOf(status({ adds: "x" as never }))).toEqual([]);
  });

  it("a yes waits for the hub, and holds against a status from before it", async () => {
    let take = (_: Response) => {};
    answer = () => new Promise<Response>((resolve) => (take = resolve));
    const done = letIn(add());
    await Promise.resolve();
    // Nothing is let in before the hub has said so.
    expect(shown()[0]!.state).toBe("asks");
    take(new Response(null, { status: 204 }));
    await done;
    expect(asked).toEqual([{ method: "POST", url: "/v1/adds/add_1/answer", body: { yes: true } }]);
    expect(shown()).toEqual([add({ state: "waiting", word: undefined })]);
    app.set({ status: hub(add()) });
    expect(shown()[0]!.state).toBe("waiting");
    // What comes after it is the hub's to say.
    app.set({ status: hub(add({ state: "stopped", word: undefined })) });
    expect(shown()[0]!.state).toBe("stopped");
  });

  it("a no takes the question away at once, and brings it back when the hub did not hear it", async () => {
    answer = () => apiError(500, "internal");
    const failed = turnAway(add());
    expect(shown()).toEqual([]);
    expect(await failed).toBe(false);
    expect(shown()).toHaveLength(1);
    expect(app.get().toasts.at(-1)?.text).toMatch(/^Not answered\. /);
    answer = () => new Response(null, { status: 204 });
    expect(await turnAway(add())).toBe(true);
    expect(asked.at(-1)).toEqual({ method: "POST", url: "/v1/adds/add_1/answer", body: { yes: false } });
    expect(shown()).toEqual([]);
  });

  it("a card that is gone at the hub already is taken away without a word", async () => {
    answer = () => apiError(404, "not_found");
    expect(await takeAway(add())).toBe(true);
    expect(asked[0]).toMatchObject({ method: "DELETE", url: "/v1/adds/add_1" });
    expect(shown()).toEqual([]);
    expect(app.get().toasts).toEqual([]);
  });

  it("a hub that takes no more servers says how many it has, in one line, and the question stands", async () => {
    const refused = async () => [await createServerLine().then(() => "", describeError), await letIn(add()).then(() => "", describeError)];
    answer = () => apiError(409, "invalid_state", { details: { state: "too_many", limit: 16 } });
    expect(await refused()).toEqual(Array(2).fill("Your hub has 16 servers. Remove one first."));
    expect(shown()[0]!.state).toBe("asks");
    // Any other refusal keeps its own words.
    answer = () => apiError(409, "invalid_state", { details: { state: "no_line" } });
    expect(await refused()).toEqual(Array(2).fill("Not possible right now."));
  });

  it("the line is asked for as one, and is in no copy of the page", async () => {
    const command = "LUNAFOLD_ENROLL_CODE=lfe_secret sh -c x";
    answer = () => json(201, { code: "lfe_secret", expiresAt: 5, addId: "add_2", command });
    expect((await createServerLine()).command).toBe(command);
    expect(asked[0]).toEqual({ method: "POST", url: "/v1/enrollment-codes", body: { kind: "machine", for: "new", via: "line" } });
    expect(JSON.stringify(app.get())).not.toContain("lfe_");
    app.set({ sessionsLoaded: true, me: { webSession: { expiresAt: Date.now() + 1e9 } } as never });
    // Nor is the question with its word: the hub says it anew.
    const look = lastLook(app.get(), 1, {});
    expect(look).not.toBeNull();
    expect(look).not.toMatch(/K7QM|fsn1|add_1/);
  });
});
