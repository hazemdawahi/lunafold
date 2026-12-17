import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { DEFAULTS, FakeMachineProvider, flySizeOptions, ProviderError, type CreateProvider, type ProviderStatus } from "../src/contracts.ts";
import { createFlyProvider, createProvider, FlyProvider, isSetupProvider, LocalProvider, OwnProvider } from "../src/index.ts";
// @ts-expect-error The package has no config type of its own: ProviderConfig carries localProviderUrl (decisions-machine.md #1).
import type { LunafoldProviderConfig } from "../src/index.ts";
import { drive, elapsed, useFakeTime } from "./helpers/drive.ts";
import { json } from "./helpers/fake-fly.ts";

async function codeOf(p: Promise<unknown>): Promise<string> {
  const err = await p.then(
    () => undefined,
    (e: unknown) => e,
  );
  expect(err).toBeInstanceOf(ProviderError);
  return (err as ProviderError).code;
}

describe("own provider (machine.md §6)", () => {
  it("is always on, has no sizes, and refuses stop and resize", async () => {
    const p = new OwnProvider({ now: () => 1797431405000, sleep: async () => {}, setTimer: () => () => {} });
    expect(p.kind).toBe("own");
    expect(await p.status()).toEqual({
      state: "always_on",
      providerState: "always_on",
      region: null,
      size: null,
      image: null,
      updatedAt: 1797431405000,
      lastExit: null,
    });
    await expect(p.start()).resolves.toBeUndefined();
    expect(await codeOf(p.stop())).toBe("invalid_state");
    expect(await codeOf(p.resize())).toBe("invalid_state");
    expect(await p.sizes()).toEqual([]);
  });
});

/** A stand-in for the E2E local provider server (machine.md §5). */
function localServer() {
  const seen: { method: string; path: string; body: string | null }[] = [];
  let state: ProviderStatus = { state: "stopped", providerState: "exited", region: null, size: null, image: null, updatedAt: 1, lastExit: null };
  const answers: Response[] = [];
  const fetchFn: typeof fetch = async (input, init) => {
    const url = new URL(String(input));
    seen.push({ method: init?.method ?? "GET", path: url.pathname, body: typeof init?.body === "string" ? init.body : null });
    const queued = answers.shift();
    if (queued) return queued;
    switch (`${init?.method ?? "GET"} ${url.pathname}`) {
      case "GET /status":
        return json(200, state);
      case "POST /start":
        state = { ...state, state: "started", providerState: "running", updatedAt: 2 };
        return json(200, state);
      case "POST /stop":
        state = { ...state, state: "stopped", providerState: "exited", updatedAt: 3, lastExit: { exitCode: 0, oomKilled: false, at: 3 } };
        return json(200, state);
      case "POST /resize":
        return json(200, state);
      default:
        return json(404, { error: { code: "not_found", message: "no route" } });
    }
  };
  return { seen, answers, fetchFn };
}

describe("local provider (machine.md §5)", () => {
  it("speaks GET /status, POST /start, POST /stop and POST /resize {size}", async () => {
    const srv = localServer();
    const p = new LocalProvider({ url: "http://127.0.0.1:18790/", fetch: srv.fetchFn });
    expect(p.kind).toBe("local");
    expect((await p.status()).state).toBe("stopped");
    await p.start();
    expect((await p.status()).state).toBe("started");
    await p.stop();
    await p.resize("medium");
    expect(await p.sizes()).toEqual([]);
    expect(srv.seen).toEqual([
      { method: "GET", path: "/status", body: null },
      { method: "POST", path: "/start", body: null },
      { method: "GET", path: "/status", body: null },
      { method: "POST", path: "/stop", body: null },
      { method: "POST", path: "/resize", body: '{"size":"medium"}' },
    ]);
  });

  it("maps the error envelope's provider codes and otherwise the HTTP status", async () => {
    const srv = localServer();
    const p = new LocalProvider({ url: "http://127.0.0.1:18790", fetch: srv.fetchFn });
    srv.answers.push(json(503, { error: { code: "machine_insufficient_capacity", message: "no room", retryable: true, retryAfterMs: 5000 } }));
    const err = await p.start().then(
      () => undefined,
      (e: unknown) => e as ProviderError,
    );
    expect(err).toMatchObject({ code: "machine_insufficient_capacity", retryAfterMs: 5000, providerStatus: 503 });
    srv.answers.push(json(409, { error: { code: "invalid_state", message: "running" } }));
    expect(await codeOf(p.resize("large"))).toBe("invalid_state");
    srv.answers.push(json(409, { error: { code: "conflict", message: "not a provider code" } }));
    expect(await codeOf(p.resize("large"))).toBe("provider_error");
    srv.answers.push(json(502, "bad gateway"));
    expect(await codeOf(p.status())).toBe("provider_unavailable");
    srv.answers.push(json(404, {}));
    expect(await codeOf(p.status())).toBe("machine_not_found");
  });

  it("rejects malformed status answers and maps unknown states to unknown", async () => {
    const srv = localServer();
    const p = new LocalProvider({ url: "http://127.0.0.1:18790", fetch: srv.fetchFn });
    const base = { state: "stopped", providerState: "x", region: null, size: null, image: null, updatedAt: 5, lastExit: null };
    for (const bad of [
      "not json",
      { ...base, state: 3 },
      { ...base, updatedAt: -1 },
      { ...base, updatedAt: 1.5 },
      { ...base, region: 7 },
      { ...base, size: { id: "huge" } },
      { ...base, lastExit: { exitCode: "1", oomKilled: false, at: 1 } },
      { ...base, providerState: undefined },
    ]) {
      srv.answers.push(json(200, bad));
      expect(await codeOf(p.status())).toBe("provider_error");
    }
    srv.answers.push(json(200, { ...base, state: "hibernating" }));
    expect((await p.status()).state).toBe("unknown");
  });

  it("reports a start that ends in a crash, and a stop that does not stop", async () => {
    const srv = localServer();
    const p = new LocalProvider({ url: "http://127.0.0.1:18790", fetch: srv.fetchFn });
    const base = { providerState: "x", region: null, size: null, image: null, updatedAt: 5 };
    srv.answers.push(json(200, { ...base, state: "failed", lastExit: { exitCode: 3, oomKilled: false, at: 4 } }));
    expect(await codeOf(p.start())).toBe("machine_crashed");
    srv.answers.push(json(200, { ...base, state: "stopped", lastExit: null }));
    expect(await codeOf(p.start())).toBe("provider_error");
    srv.answers.push(json(200, { ...base, state: "started", lastExit: null }));
    expect(await codeOf(p.stop())).toBe("provider_error");
  });

  it("reports network errors as provider_unavailable and checks sizes and the URL", async () => {
    const p = new LocalProvider({
      url: "http://127.0.0.1:18790",
      fetch: async () => {
        throw new TypeError("fetch failed");
      },
    });
    expect(await codeOf(p.status())).toBe("provider_unavailable");
    await expect(p.resize("xl" as never)).rejects.toBeInstanceOf(RangeError);
    expect(() => new LocalProvider({ url: "not a url" })).toThrow(TypeError);
    expect(() => new LocalProvider({ url: "file:///tmp/x" })).toThrow(TypeError);
  });

  it("returns only the SizeOption fields of a status", async () => {
    const srv = localServer();
    const p = new LocalProvider({ url: "http://127.0.0.1:18790", fetch: srv.fetchFn });
    const size = { ...flySizeOptions(1, "paid")[0], extra: "not in v1" };
    srv.answers.push(json(200, { state: "stopped", providerState: "x", region: null, size, image: null, updatedAt: 5, lastExit: null }));
    expect((await p.status()).size).toEqual(flySizeOptions(1, "paid")[0]);
  });
});

describe("local provider transitions and deadlines", () => {
  beforeEach(useFakeTime);
  afterEach(() => {
    vi.useRealTimers();
  });

  const base = { providerState: "x", region: null, size: null, image: null, updatedAt: 5, lastExit: null };

  it("follows a starting machine with GET /status once a second until it is started", async () => {
    const srv = localServer();
    const p = new LocalProvider({ url: "http://127.0.0.1:18790", fetch: srv.fetchFn });
    srv.answers.push(json(200, { ...base, state: "starting" }), json(200, { ...base, state: "starting" }), json(200, { ...base, state: "started" }));
    await drive(p.start());
    expect(srv.seen.map((r) => `${r.method} ${r.path}`)).toEqual(["POST /start", "GET /status", "GET /status"]);
    expect(elapsed()).toBe(2000);
  });

  it("gives up with machine_start_timeout when the machine stays starting for machineStartTimeoutMs", async () => {
    const srv = localServer();
    const p = new LocalProvider({ url: "http://127.0.0.1:18790", fetch: srv.fetchFn });
    for (let i = 0; i < 200; i++) srv.answers.push(json(200, { ...base, state: "starting" }));
    expect(await codeOf(drive(p.start()))).toBe("machine_start_timeout");
    expect(elapsed()).toBeLessThanOrEqual(DEFAULTS.machineStartTimeoutMs);
    expect(elapsed()).toBeGreaterThan(DEFAULTS.machineStartTimeoutMs - 2000);
  });

  it("reports a crash seen while following a start", async () => {
    const srv = localServer();
    const p = new LocalProvider({ url: "http://127.0.0.1:18790", fetch: srv.fetchFn });
    srv.answers.push(json(200, { ...base, state: "starting" }), json(200, { ...base, state: "stopped", lastExit: { exitCode: 137, oomKilled: true, at: 6 } }));
    expect(await codeOf(drive(p.start()))).toBe("machine_crashed");
  });

  it("follows a stopping machine until it is stopped, within timeoutS + flyWaitTimeoutS", async () => {
    const srv = localServer();
    const p = new LocalProvider({ url: "http://127.0.0.1:18790", fetch: srv.fetchFn });
    srv.answers.push(json(200, { ...base, state: "stopping" }), json(200, { ...base, state: "stopped" }));
    await drive(p.stop());
    expect(srv.seen.map((r) => `${r.method} ${r.path}`)).toEqual(["POST /stop", "GET /status"]);

    for (let i = 0; i < 200; i++) srv.answers.push(json(200, { ...base, state: "stopping" }));
    const from = elapsed();
    expect(await codeOf(drive(p.stop({ timeoutS: 10 })))).toBe("provider_error");
    expect(elapsed() - from).toBeLessThanOrEqual((10 + DEFAULTS.flyWaitTimeoutS) * 1000);
    await expect(p.stop({ timeoutS: 0 })).rejects.toBeInstanceOf(RangeError);
  });

  it("abandons a hung server at the deadline with provider_unavailable", async () => {
    const hung: typeof fetch = (_input, init) =>
      new Promise((_, reject) => init?.signal?.addEventListener("abort", () => reject(new DOMException("aborted", "AbortError"))));
    const p = new LocalProvider({ url: "http://127.0.0.1:18790", fetch: hung });
    expect(await codeOf(drive(p.start()))).toBe("provider_unavailable");
    expect(elapsed()).toBe(DEFAULTS.machineStartTimeoutMs);
    expect(await codeOf(drive(p.status()))).toBe("provider_unavailable");
  });
});

describe("createProvider", () => {
  it("is the contract's CreateProvider and builds each kind", () => {
    const factory: CreateProvider = createProvider;
    const fly = factory({ kind: "fly", flyApiToken: "FlyV1 fm2_fake", flyApp: "lunafold-abc123", flyMachineId: "148e1", flyPlan: "free" });
    expect(fly).toBeInstanceOf(FlyProvider);
    expect(fly.kind).toBe("fly");
    expect(isSetupProvider(fly)).toBe(true);
    expect((fly as FlyProvider).plan).toBe("free");
    expect(createProvider({ kind: "own" })).toBeInstanceOf(OwnProvider);
    expect(isSetupProvider(createProvider({ kind: "own" }))).toBe(false);
    expect(createProvider({ kind: "local", localProviderUrl: "http://127.0.0.1:18790" })).toBeInstanceOf(LocalProvider);
    expect(() => createProvider({ kind: "local" })).toThrow(TypeError);
    expect(() => createProvider({ kind: "none" as never })).toThrow(TypeError);
  });

  it("defaults the Fly plan to paid, like FakeMachineProvider", async () => {
    const p = createFlyProvider({ kind: "fly" });
    expect(p.plan).toBe("paid");
    expect(p.appName).toBeUndefined();
    const fake = new FakeMachineProvider("fly");
    expect((await fake.sizes()).every((s) => s.available)).toBe(true);
  });
});
