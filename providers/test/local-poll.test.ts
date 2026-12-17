// LocalProvider follows `starting`/`stopping` at config.md §9 `localProviderPollMs`. The contract value is moved here
// so the test tells that name apart from any other one-second constant.
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { LocalProvider } from "../src/local.ts";
import { drive, elapsed, useFakeTime } from "./helpers/drive.ts";
import { json } from "./helpers/fake-fly.ts";

const POLL_MS = 250;

vi.mock("../src/contracts.ts", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../src/contracts.ts")>();
  return { ...actual, DEFAULTS: { ...actual.DEFAULTS, localProviderPollMs: 250 } };
});

beforeEach(useFakeTime);
afterEach(() => {
  vi.useRealTimers();
});

function server(states: string[]) {
  const seen: { path: string; at: number }[] = [];
  const fetchFn: typeof fetch = async (input) => {
    seen.push({ path: new URL(String(input)).pathname, at: elapsed() });
    const state = states.shift() ?? "unknown";
    return json(200, { state, providerState: state, region: null, size: null, image: null, updatedAt: 1, lastExit: null });
  };
  return { seen, fetchFn };
}

it("follows a starting machine with GET /status every localProviderPollMs", async () => {
  const srv = server(["starting", "starting", "started"]);
  await drive(new LocalProvider({ url: "http://127.0.0.1:18790", fetch: srv.fetchFn }).start());
  expect(srv.seen).toEqual([
    { path: "/start", at: 0 },
    { path: "/status", at: POLL_MS },
    { path: "/status", at: 2 * POLL_MS },
  ]);
});

it("follows a stopping machine with GET /status every localProviderPollMs", async () => {
  const srv = server(["stopping", "stopped"]);
  await drive(new LocalProvider({ url: "http://127.0.0.1:18790", fetch: srv.fetchFn }).stop());
  expect(srv.seen).toEqual([
    { path: "/stop", at: 0 },
    { path: "/status", at: POLL_MS },
  ]);
});
