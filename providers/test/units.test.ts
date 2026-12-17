import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { systemClock } from "../src/clock.ts";
import { FLY_SIZES, ProviderError } from "../src/contracts.ts";
import { CAPACITY_FIX, isTransient, mapHttpFailure, retryAfterMs } from "../src/errors.ts";
import { guestFor, guestIs, regionMultiplier, REGION_MULTIPLIERS, sizeById, sizeOfGuest } from "../src/fly/sizes.ts";
import { isCrash, isNewer, lastExit, mapFlyState, newestEvent } from "../src/fly/state.ts";
import { TokenBucket } from "../src/rate-limit.ts";
import { drive, elapsed, useFakeTime } from "./helpers/drive.ts";

beforeEach(useFakeTime);
afterEach(() => {
  vi.useRealTimers();
});

describe("TokenBucket", () => {
  it("lets a burst through, then paces in call order", async () => {
    const bucket = new TokenBucket(1, 3, systemClock);
    const order: [number, number][] = [];
    await drive(Promise.all([0, 1, 2, 3, 4].map((i) => bucket.take().then(() => order.push([i, elapsed()])))));
    expect(order).toEqual([
      [0, 0],
      [1, 0],
      [2, 0],
      [3, 1000],
      [4, 2000],
    ]);
  });

  it("refills while idle, up to the burst", async () => {
    const bucket = new TokenBucket(5, 10, systemClock);
    await drive(Promise.all(Array.from({ length: 10 }, () => bucket.take())));
    vi.advanceTimersByTime(60_000);
    await drive(Promise.all(Array.from({ length: 11 }, () => bucket.take())));
    expect(elapsed()).toBe(60_000 + 200);
  });

  it("never waits past a caller's deadline, and an abandoned turn takes no token", async () => {
    const blocked = new TokenBucket(1, 3, systemClock);
    blocked.blockUntil(Date.now() + 5000);
    expect(await drive(blocked.take(Date.now() + 4000))).toBe(false);
    expect(elapsed()).toBe(0);
    expect(blocked.readyAt()).toBe(Date.now() + 5000);

    const bucket = new TokenBucket(1, 1, systemClock);
    const times: [string, boolean, number][] = [];
    const note = (name: string) => (ok: boolean) => times.push([name, ok, elapsed()]);
    await drive(
      Promise.all([
        bucket.take().then(note("a")),
        bucket.take().then(note("b")),
        bucket.take(Date.now() + 500).then(note("c")),
        bucket.take().then(note("d")),
      ]),
    );
    expect(times).toEqual([
      ["a", true, 0],
      ["c", false, 500],
      ["b", true, 1000],
      ["d", true, 2000],
    ]);

    // A deadline that has already passed gets no token, even from a full bucket.
    const full = new TokenBucket(1, 1, systemClock);
    const at = elapsed();
    expect(await drive(full.take(Date.now()))).toBe(false);
    expect(await drive(full.take())).toBe(true);
    expect(elapsed()).toBe(at);
  });

  it("blocks until a Retry-After time, then allows one call before pacing again", async () => {
    const bucket = new TokenBucket(1, 3, systemClock);
    bucket.blockUntil(Date.now() + 5000);
    bucket.blockUntil(Date.now() + 1000); // an earlier block never shortens a later one
    const times: number[] = [];
    await drive(Promise.all([0, 1].map(() => bucket.take().then(() => times.push(elapsed())))));
    expect(times).toEqual([5000, 6000]);
  });
});

describe("state mapping and events", () => {
  it("maps every documented Fly state and nothing else", () => {
    expect(mapFlyState("started")).toBe("started");
    expect(mapFlyState("launch_failed")).toBe("failed");
    expect(mapFlyState("constructor")).toBe("unknown");
    expect(mapFlyState("toString")).toBe("unknown");
    expect(mapFlyState("")).toBe("unknown");
  });

  it("orders events by ULID, else by timestamp", () => {
    expect(isNewer({ id: "01J0000000000000000000000B" }, { id: "01J0000000000000000000000A" })).toBe(true);
    expect(isNewer({ timestamp: 2 }, { timestamp: 1 })).toBe(true);
    expect(newestEvent([{ id: "01B" }, { id: "01C" }, { id: "01A" }])?.id).toBe("01C");
    expect(newestEvent(undefined)).toBeUndefined();
  });

  it("finds the newest exit, optionally after a marker", () => {
    const events = [
      { id: "03", type: "exit", timestamp: 30, request: { exit_event: { exit_code: 0 } } },
      { id: "02", type: "start", timestamp: 20 },
      { id: "01", type: "exit", timestamp: 10, request: { exit_event: { exit_code: 1, oom_killed: true } } },
      { id: "04", type: "exit", timestamp: 40 },
    ];
    expect(lastExit(events)).toEqual({ exitCode: 0, oomKilled: false, at: 30 });
    expect(lastExit(events, { id: "03" })).toBeNull();
    expect(lastExit(events.slice(1))).toEqual({ exitCode: 1, oomKilled: true, at: 10 });
    expect(lastExit([])).toBeNull();
    expect(isCrash({ exitCode: 0, oomKilled: false, at: 1 })).toBe(false);
    expect(isCrash({ exitCode: 0, oomKilled: true, at: 1 })).toBe(true);
    expect(isCrash({ exitCode: 2, oomKilled: false, at: 1 })).toBe(true);
    expect(isCrash(null)).toBe(false);
  });
});

describe("sizes", () => {
  it("maps sizes to Fly guests and back", () => {
    for (const s of FLY_SIZES) {
      expect(guestIs(guestFor(s.id), s.id)).toBe(true);
      expect(sizeOfGuest(guestFor(s.id), "iad", "paid")?.id).toBe(s.id);
    }
    expect(guestFor("medium")).toEqual({ cpu_kind: "performance", cpus: 2, memory_mb: 4096 });
    expect(sizeOfGuest({ cpu_kind: "shared", cpus: 2, memory_mb: 2048 }, "iad", "paid")).toBeNull();
    expect(sizeOfGuest(undefined, "iad", "paid")).toBeNull();
    expect(() => sizeById("xl" as never)).toThrow(RangeError);
  });

  it("uses the machine.md §3.5 multipliers and 1 for unknown regions", () => {
    expect([REGION_MULTIPLIERS.iad, REGION_MULTIPLIERS.lhr, REGION_MULTIPLIERS.fra, REGION_MULTIPLIERS.sjc, REGION_MULTIPLIERS.sin, REGION_MULTIPLIERS.nrt]).toEqual([
      1, 1.135, 1.154, 1.192, 1.269, 1.308,
    ]);
    expect(regionMultiplier("zzz")).toBe(1);
    expect(regionMultiplier(null)).toBe(1);
    expect(regionMultiplier("hasOwnProperty")).toBe(1);
  });
});

describe("HTTP failure mapping (machine.md §3.4)", () => {
  const map = (status: number, body: unknown, headers: Record<string, string> = {}, conflict?: "machine_lease_conflict") =>
    mapHttpFailure(
      { status, body, text: typeof body === "string" ? body : JSON.stringify(body ?? ""), headers: new Headers(headers) },
      { what: "do it", now: Date.now(), ...(conflict ? { conflict } : {}) },
    );

  it("maps statuses to codes", () => {
    expect(map(401, {}).code).toBe("provider_auth_failed");
    expect(map(403, {}).code).toBe("provider_auth_failed");
    expect(map(404, { error: "not found" }).code).toBe("machine_not_found");
    expect(map(409, { error: "leased" }).code).toBe("provider_error");
    expect(map(409, { error: "leased" }, {}, "machine_lease_conflict").code).toBe("machine_lease_conflict");
    expect(map(429, {}).code).toBe("provider_rate_limited");
    expect(map(500, {}).code).toBe("provider_unavailable");
    expect(map(503, "<html>").code).toBe("provider_unavailable");
    expect(map(400, { error: "bad" }).code).toBe("provider_error");
    expect(map(412, {}).code).toBe("provider_error");
  });

  it("puts the capacity status before the HTTP status", () => {
    for (const status of [400, 409, 412, 422, 500, 503]) {
      const err = map(status, { error: "x", status: "insufficient_capacity" });
      expect(err.code).toBe("machine_insufficient_capacity");
      expect(err.message).toContain(CAPACITY_FIX);
      expect(err.providerStatus).toBe(status);
    }
    expect(map(409, "insufficient CPUs available to fulfill request").code).toBe("machine_insufficient_capacity");
    expect(map(400, { error: "insufficient CPUs available to fulfill request" }).code).toBe("provider_error");
  });

  it("reads Retry-After as seconds or an HTTP date, else one action interval", () => {
    const now = Date.now();
    expect(retryAfterMs(new Headers({ "retry-after": "7" }), now)).toBe(7000);
    expect(retryAfterMs(new Headers({ "retry-after": new Date(now + 4000).toUTCString() }), now)).toBe(4000);
    expect(retryAfterMs(new Headers({ "retry-after": "soon" }), now)).toBe(1000);
    expect(retryAfterMs(new Headers(), now)).toBe(1000);
    expect(map(429, {}, { "retry-after": "2" }).retryAfterMs).toBe(2000);
  });

  it("treats only unavailable and rate limited as transient", () => {
    expect(isTransient(new ProviderError("provider_unavailable", "x"))).toBe(true);
    expect(isTransient(new ProviderError("provider_rate_limited", "x"))).toBe(true);
    expect(isTransient(new ProviderError("provider_error", "x"))).toBe(false);
    expect(isTransient(new Error("x"))).toBe(false);
  });
});
