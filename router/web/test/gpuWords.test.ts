import { describe, expect, it } from "vitest";
import type { GpuReport, MachinePower } from "../src/contract.ts";
import { gpuCard, stopWarning } from "../src/state/gpuWords.ts";
import type { Machine } from "../src/state/machines.ts";
import { afterTap, powerCard, restartSheet } from "../src/state/serverPower.ts";
import { serverDevice } from "./helpers/hub.ts";

// The words for a server's graphics card (contracts/files-api.md §12, contracts/machine.md §7.11), and its restart.

const LINE = "The server's own words.";
const gpu = (over: Partial<GpuReport> = {}): GpuReport => ({ state: "ready", maker: "nvidia", card: "NVIDIA L4", count: 1, line: LINE, at: 1, ...over });
const power = (over: Partial<MachinePower> = {}): MachinePower => ({
  state: "on", since: 1, can: { start: false, stop: true, restart: true }, by: ["computer"], provider: "aws", key: "none", ...over,
});
const card = (g?: GpuReport, p: MachinePower | null = power(), state: Machine["state"] = "online") =>
  gpuCard({ name: "build-box", state, device: { ...serverDevice(), gpu: g }, power: p });

describe("a server's graphics card", () => {
  it("is ready in one line, by its own name", () => {
    expect(card(gpu())).toEqual({ title: "NVIDIA L4, ready" });
    expect(card(gpu({ card: "NVIDIA GeForce RTX 4090" }))).toEqual({ title: "RTX 4090, ready" });
    expect(card(gpu({ card: "NVIDIA H100 PCIe", count: 8 }))).toEqual({ title: "8 × NVIDIA H100 PCIe, ready" });
    expect(card(gpu({ reason: "in_use" }))).toEqual({ title: "NVIDIA L4, ready", note: "Other programs use it now." });
  });

  it("says the server's own line in every other state", () => {
    expect(card(gpu({ state: "setting_up" }))).toEqual({ title: "Setting up the GPU, about 5 minutes", note: "Sessions can start meanwhile.", line: LINE });
    expect(card(gpu({ state: "setting_up", reason: "waits_for_quiet" }))).toEqual({ title: "The GPU waits for a quiet moment", line: LINE });
    expect(card(gpu({ state: "restarting" }))).toEqual({ title: "build-box restarts to use its GPU", line: LINE });
    expect(card(gpu({ state: "off", reason: "not_agreed" }))).toEqual({ title: "NVIDIA L4, not set up", line: LINE, off: true });
    expect(card(gpu({ state: "unavailable", reason: "low_disk" }))).toEqual({ title: "NVIDIA L4, not ready", line: LINE });
    expect(card(gpu({ state: "unavailable", reason: "next_kernel_incomplete" }))).toEqual({ title: "Do not restart build-box yet", line: LINE });
    expect(card(gpu({ state: "of_a_newer_hub" as never }))).toEqual({ title: "NVIDIA L4, not ready", line: LINE });
  });

  it("offers a restart only where the hub can do one", () => {
    const asks = { title: "Restart build-box to use its GPU", line: LINE };
    for (const restart of ["now", "owner"] as const) expect(card(gpu({ state: "restart", restart }))).toEqual({ ...asks, restart: true });
    const g = gpu({ state: "restart", restart: "owner" });
    expect(card(g, power({ can: { start: false, stop: true, restart: false } }))).toEqual(asks);
    expect(card(g, null)).toEqual(asks);
    expect(card(g, power({ state: "stopping", restarting: true }), "stopping")).toEqual({ title: "build-box restarts to use its GPU" });
  });

  it("is not there without a word of it, and while its server is away", () => {
    expect(card()).toBeNull();
    for (const state of ["off", "offline", "failed", "asleep"] as const) expect(card(gpu(), power(), state)).toBeNull();
  });
});

describe("a restart", () => {
  it("shows at once that it begins, and that the server comes back", () => {
    const now = afterTap(power({ result: { class: "timeout", message: "" } }), { action: "restart" }, 9);
    expect(now).toMatchObject({ state: "stopping", step: "reply", restarting: true, since: 9, can: { start: false, stop: false, restart: false } });
    expect(now.result).toBeUndefined();
    expect(powerCard({ name: "build-box", power: now }, [], 9)?.line).toBe("Restarting");
  });

  it("asks about programs only", () => {
    expect(restartSheet("build-box", {})).toBeUndefined();
    expect(restartSheet("build-box", { programs: [{ name: "train.py", since: 1 }, { name: "train.py", since: 2 }] })).toEqual({
      title: "Restart build-box?", lines: ["This program ends:", "train.py"], yes: { words: "Restart", action: "restart", body: { endPrograms: true } },
    });
  });
});

describe("a Stop while the next kernel is not whole", () => {
  it("says that first, and asks", () => {
    expect(stopWarning(gpu({ state: "unavailable", reason: "low_disk" }))).toBeUndefined();
    expect(stopWarning(undefined)).toBeUndefined();
    const warn = stopWarning(gpu({ state: "unavailable", reason: "next_kernel_incomplete" }));
    expect(warn).toBe(LINE);
    expect(powerCard({ name: "build-box", warn, power: power() }, [], 9)?.sheet).toEqual({ title: "Stop build-box?", lines: [LINE], yes: { words: "Stop", action: "stop", body: {} } });
    expect(powerCard({ name: "build-box", warn, power: power({ programs: [{ name: "train.py", since: 1 }] }) }, [], 9)?.sheet).toMatchObject({
      lines: [LINE, "This program ends:", "train.py"], yes: { body: { endPrograms: true } },
    });
  });
});
