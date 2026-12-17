import { describe, expect, it } from "vitest";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import {
  FakeMachineProvider,
  FLY_PAID_PLAN_REASON,
  flySizeOptions,
  imageDigestOf,
  MACHINE_IMAGE_REF,
  ProviderError,
  sameImage,
} from "../src/machine-provider.ts";

const digestA = `sha256:${"a".repeat(64)}`;
const digestB = `sha256:${"b".repeat(64)}`;

describe("image references (machine.md §1.1, SEC-12)", () => {
  it("accepts only <repository>:<version>@sha256:<64 hex>", () => {
    expect(MACHINE_IMAGE_REF.exec(`ghcr.io/hazemdawahi/lunafold-machine:1.2.3@${digestA}`)?.slice(1)).toEqual(["1.2.3", digestA]);
    for (const bad of [
      "ghcr.io/hazemdawahi/lunafold-machine:1.2.3",
      `ghcr.io/hazemdawahi/lunafold-machine@${digestA}`,
      `ghcr.io/hazemdawahi/lunafold-machine:1.2.3@sha256:${"A".repeat(64)}`,
      `ghcr.io/x y:1@${digestA}`,
    ]) {
      expect(MACHINE_IMAGE_REF.test(bad), bad).toBe(false);
    }
  });
  it("compares digests when the expected reference pins one, else whole strings", () => {
    expect(imageDigestOf(`r:1@${digestA}`)).toBe(digestA);
    expect(imageDigestOf("r:1")).toBeNull();
    expect(imageDigestOf(null)).toBeNull();
    expect(sameImage(`ghcr.io/hazemdawahi/lunafold-machine:1.2.3@${digestA}`, `registry-1.example/lunafold-machine:1.2.3@${digestA}`)).toBe(true);
    expect(sameImage(`ghcr.io/hazemdawahi/lunafold-machine:1.2.3@${digestA}`, `ghcr.io/hazemdawahi/lunafold-machine:1.2.3@${digestB}`)).toBe(false);
    expect(sameImage(`ghcr.io/hazemdawahi/lunafold-machine:1.2.3@${digestA}`, "ghcr.io/hazemdawahi/lunafold-machine:1.2.3")).toBe(false);
    expect(sameImage(`ghcr.io/hazemdawahi/lunafold-machine:1.2.3@${digestA}`, null)).toBe(false);
    expect(sameImage("registry.fly.io/lunafold:test", "registry.fly.io/lunafold:test")).toBe(true);
    expect(sameImage("registry.fly.io/lunafold:test", "registry.fly.io/lunafold:other")).toBe(false);
  });
});

describe("examples/machine", () => {
  it("SizeOption.unavailable.json carries FLY_PAID_PLAN_REASON", () => {
    const ex = JSON.parse(readFileSync(join(import.meta.dirname, "..", "..", "examples", "machine", "SizeOption.unavailable.json"), "utf8"));
    expect(ex.unavailableReason).toBe(FLY_PAID_PLAN_REASON);
  });
});

describe("flySizeOptions", () => {
  it("marks performance sizes unavailable on the Fly Free plan with the paid-plan reason", () => {
    const free = flySizeOptions(1, "free");
    expect(free.filter((s) => !s.available).map((s) => s.id)).toEqual(["medium", "large"]);
    for (const s of free.filter((o) => !o.available)) expect(s.unavailableReason).toBe(FLY_PAID_PLAN_REASON);
    expect(free.find((s) => s.id === "small")?.unavailableReason).toBeNull();
  });
  it("offers every size on a paid plan and applies the region multiplier", () => {
    const paid = flySizeOptions(1.2, "paid");
    expect(paid.every((s) => s.available && s.unavailableReason === null)).toBe(true);
    expect(paid.find((s) => s.id === "small")?.pricePerHourUsd).toBe(0.0424);
  });
});

describe("FakeMachineProvider", () => {
  it("starts, stops, refuses resize while started and injects failures", async () => {
    const p = new FakeMachineProvider();
    await p.start();
    expect((await p.status()).state).toBe("started");
    await expect(p.resize("medium")).rejects.toMatchObject({ code: "invalid_state" });
    await p.stop();
    await p.resize("medium");
    expect((await p.status()).size?.id).toBe("medium");
    p.failNext("start", new ProviderError("machine_insufficient_capacity", "no capacity"));
    await expect(p.start()).rejects.toMatchObject({ code: "machine_insufficient_capacity", retryable: true });
    expect(p.calls).toEqual(["start", "status", "resize", "stop", "resize", "status", "start"]);
  });
  it("reports the scripted image in status", async () => {
    const p = new FakeMachineProvider();
    expect((await p.status()).image).toBeNull();
    p.image = `ghcr.io/hazemdawahi/lunafold-machine:1.2.3@${digestA}`;
    expect((await p.status()).image).toBe(p.image);
  });
});
