// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { onUnauthorized, setFetch } from "../src/api/http.ts";
import { createSignIn } from "../src/auth/passkeys.ts";
import { app } from "../src/state/app.ts";
import { apiError, json } from "./helpers/fakeRouter.ts";

// The unlock that an Allow asks for (src/auth/passkeys.ts, contracts/files-api.md §10.8): the owner shows his face once, also
// when the link breaks right after it. The hub takes each unlock once.

const face = vi.hoisted(() => ({ shown: 0 }));
vi.mock("@simplewebauthn/browser", () => ({ startAuthentication: async () => ({ id: "cred", shown: ++face.shown }) }));

const NOW = 1_797_431_405_000;
const hub = { open: new Set<string>(), stepUpAt: null as number | null, signedIn: true, checks: 0, lines: [] as Array<"there" | "away" | "lost"> };
const signedOut = vi.fn();

function handle(input: string, init: RequestInit): Response {
  // Each request takes the next line of the list; after the last one the connection is back.
  const line = hub.lines.shift() ?? "there";
  if (line === "away") throw new TypeError("network");
  const answer = answerTo(input, init);
  if (line === "lost") throw new TypeError("network");
  return answer;
}

function answerTo(path: string, init: RequestInit): Response {
  const me = () => json(200, { webSession: { webSessionId: "web_1", stepUpAt: hub.stepUpAt ?? undefined }, passkeyId: "psk_1" });
  if (!hub.signedIn) return apiError(401, "unauthorized", { details: { reason: "revoked" } });
  if (path === "/v1/auth/me") return me();
  if (path === "/v1/auth/login/options") {
    hub.open.add("cer_1");
    return json(200, { ceremonyId: "cer_1", optionsJSON: {} });
  }
  hub.checks++;
  if (!hub.open.delete(String(JSON.parse(String(init.body)).ceremonyId))) return apiError(401, "unauthorized");
  hub.stepUpAt = Date.now();
  return me();
}

/** Lets promises run, and `ms` go by. */
async function after(ms: number): Promise<void> {
  await vi.advanceTimersByTimeAsync(ms);
  for (let i = 0; i < 20; i++) await new Promise((r) => setImmediate(r));
}

/** His tap: the options are there before it, as while a card shows. What comes of it, once it is known. */
async function tap(lines: typeof hub.lines) {
  const signIn = createSignIn(true);
  signIn.warm();
  await after(0);
  hub.lines = lines;
  const came: { of?: unknown } = {};
  signIn.run().then(
    (r) => (came.of = r),
    (e: unknown) => (came.of = e),
  );
  await after(0);
  return came;
}

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"], now: NOW });
  Object.assign(hub, { open: new Set(), stepUpAt: NOW - 3_600_000, signedIn: true, checks: 0, lines: [] });
  app.set({ stepUpAt: hub.stepUpAt });
  face.shown = 0;
  signedOut.mockClear();
  onUnauthorized(signedOut);
  setFetch(async (input, init) => handle(input, init));
});
afterEach(() => {
  onUnauthorized(null);
  vi.useRealTimers();
});

describe("an unlock whose link breaks", () => {
  it("before the hub had it counts when the connection is back, with one look at his face", async () => {
    const came = await tap(["away", "away", "away"]);
    expect(came.of).toBeUndefined();
    await after(60_000);
    expect(came.of).toEqual({ stepUpAt: hub.stepUpAt });
    expect(hub.stepUpAt).toBeGreaterThan(NOW);
    expect([face.shown, hub.checks]).toEqual([1, 1]);
  });

  it("after the hub took it counts too: the web session says so, and nobody is signed out", async () => {
    const came = await tap(["lost"]);
    expect(came.of).toBeUndefined();
    await after(10_000);
    expect(came.of).toEqual({ stepUpAt: NOW });
    expect([face.shown, hub.checks]).toEqual([1, 2]);
    expect(signedOut).not.toHaveBeenCalled();
  });

  it("for as long as the hub keeps it open is over, and asks for nothing more", async () => {
    const came = await tap(Array.from({ length: 200 }, () => "away" as const));
    await after(301_000);
    expect(came.of).toMatchObject({ name: "TapOver" });
  });
});

it("an unlock that came too late says so, and nobody is signed out", async () => {
  const signIn = createSignIn(true);
  signIn.warm();
  await after(0);
  hub.open.clear();
  await expect(signIn.run()).rejects.toThrow("Your hub did not accept the unlock. Try again.");
  expect(signedOut).not.toHaveBeenCalled();
});

it("an unlock of a web session that is over signs the page out", async () => {
  const signIn = createSignIn(true);
  signIn.warm();
  await after(0);
  hub.signedIn = false;
  await expect(signIn.run()).rejects.toMatchObject({ code: "unauthorized" });
  expect(signedOut).toHaveBeenCalled();
});
