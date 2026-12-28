import { describe, expect, it } from "vitest";
import cards from "../../../contracts/card-names.json";
import type { Device, GpuReport } from "../src/contract.ts";
import { cardName, factOf, hasGpu } from "../src/state/machineFacts.ts";
import { machinesOf } from "../src/state/machines.ts";
import { factsOf, type Fact } from "../src/ui/machines/facts.ts";
import { device, power, serverDevice, status } from "./helpers/hub.ts";

// What a machine says about itself, in short (src/state/machineFacts.ts) and on its page (src/ui/machines/facts.ts):
// today's hub knows the system of each machine; a newer one passes on what the machine reports.

const GIB = 1024 ** 3;
const reported = (patch: Partial<Device>) => device(patch as Partial<Device>) as Device;
const table = (list: readonly Fact[]) => Object.fromEntries(list.map((f) => [f.label, f.value]));

describe("the short fact beside a machine's name", () => {
  it("is what the machine is good at: its graphics card, else many CPUs, else its memory", () => {
    const gpu = { cpus: 32, memoryBytes: 125.6 * GIB, gpus: [{ model: "NVIDIA GeForce RTX 4090", vramBytes: 24 * GIB }] };
    expect(factOf(reported({ hardware: gpu }))).toBe("RTX 4090");
    expect(factOf(reported({ hardware: { ...gpu, gpus: [gpu.gpus[0]!, gpu.gpus[0]!] } }))).toBe("2 × RTX 4090");
    expect(factOf(reported({ hardware: { cpus: 32, memoryBytes: 125.6 * GIB, gpus: [] } }))).toBe("32 CPUs");
    // 62.7 of the 64 GB it was sold with: the system keeps the rest to itself.
    expect(factOf(reported({ hardware: { cpus: 12, memoryBytes: 62.7 * GIB } }))).toBe("64 GB RAM");
  });

  it("names a server's card before it is set up, and says that it is not ready", () => {
    const gpu: GpuReport = { state: "setting_up", maker: "nvidia", card: "NVIDIA GeForce RTX 4090", count: 1, line: "Found.", at: 1 };
    const hardware = { cpus: 32, memoryBytes: 125.6 * GIB };
    expect(factOf(reported({ hardware, gpu }))).toBe("RTX 4090, not ready");
    expect(factOf(reported({ gpu: { ...gpu, card: "NVIDIA L4", count: 8, state: "off" } }))).toBe("8 × L4, not ready");
    const there = { ...hardware, gpus: [{ model: "NVIDIA GeForce RTX 4090" }] };
    expect(factOf(reported({ hardware: there, gpu: { ...gpu, state: "restart", reason: "lost", restart: "owner" } }))).toBe("RTX 4090, not ready");
    // Ready, also before its hardware came with the next report.
    for (const h of [hardware, there]) expect(factOf(reported({ hardware: h, gpu: { ...gpu, state: "ready" } }))).toBe("RTX 4090");
    // The icon of a machine with a card to work with is for one that works.
    expect(hasGpu({ device: reported({ hardware, gpu }) })).toBe(false);
  });

  it("is nothing while the machine has said nothing, whatever the hub says of a server's size", () => {
    expect(factOf(null)).toBeNull();
    expect(factOf(device())).toBeNull();
    expect(factOf(reported({ hardware: { cpus: 32, memoryBytes: 125.6 * GIB, xcode: true } }))).toBe("Xcode");
    // A report that is not what it should be is no fact.
    expect(factOf(reported({ hardware: { cpus: -1, memoryBytes: Number.NaN, gpus: [{ model: "" }] } }))).toBeNull();
    const sized = power({ provider: "fly", size: { cpuKind: "shared", cpus: 2, memoryMb: 4096 } as never });
    expect(machinesOf(status({ machine: sized })).map((m) => m.fact)).toEqual([null, null]);
  });

  it("names the card with the most memory, and counts only its like", () => {
    const small = { model: "NVIDIA GeForce GTX 1650", vramBytes: 4 * GIB };
    const big = { model: "NVIDIA GeForce RTX 4090", vramBytes: 24 * GIB };
    expect(factOf(reported({ hardware: { gpus: [small, big] } }))).toBe("RTX 4090");
    expect(factOf(reported({ hardware: { gpus: [small, big, big] } }))).toBe("2 × RTX 4090");
    // One name can stand for two different cards, above all where the system's list does not know them.
    const two = (model: string, ...gib: number[]) => factOf(reported({ hardware: { gpus: gib.map((n) => ({ model, vramBytes: n * GIB })) } }));
    expect(two("AMD graphics card", 8, 16)).toBe("AMD graphics card");
    expect(two("NVIDIA GeForce RTX 3060", 12, 8)).toBe("RTX 3060");
    expect(two("NVIDIA GeForce RTX 3060", 12, 8, 12)).toBe("2 × RTX 3060");
  });

  // The table is also the one of the Go program's tests (app/internal/contract, app/internal/runtime/cli).
  it("a card has one short name everywhere, without its maker where the rest names it", () => {
    expect(cards.names.map(([model]) => [model, cardName(model!)])).toEqual(cards.names.map(([model, , without]) => [model, without]));
    expect(factOf(reported({ hardware: { cpus: 32, gpus: [{ model: "(TM)" }] } }))).toBe("32 CPUs");
  });

  it("a server with a graphics card is told from one without", () => {
    const [, plain] = machinesOf(status());
    const [, gpu] = machinesOf(status({ devices: [device(), serverDevice({ hardware: { gpus: [{ model: "Tesla T4" }] } } as Partial<Device>)] }));
    expect([hasGpu(plain!), hasGpu(gpu!)]).toEqual([false, true]);
  });
});

describe("all that is known of a machine, for its own page", () => {
  it("of a computer today: its system, its Claude Code and its Lunafold", () => {
    const [computer] = machinesOf(status());
    expect(factsOf(computer!)).toEqual([
      { label: "System", value: "macOS, Apple chip" },
      { label: "Claude Code", value: "2.1.340" },
      { label: "Lunafold", value: "0.1.0" },
    ]);
  });

  it("of a server today: the same, and nothing of a size, a price or a place that the hub rents", () => {
    const [, server] = machinesOf(status({ machine: power({ provider: "fly", region: "iad" }), devices: [device(), serverDevice({ os: "linux", arch: "amd64" })] }));
    const known = table(factsOf(server!));
    expect(known).toMatchObject({ System: "Linux, x86" });
    for (const gone of ["Processor", "Memory", "Runs at", "Size", "Price"]) expect(known).not.toHaveProperty(gone);
    expect(JSON.stringify(known)).not.toMatch(/shared|iad|fly/i);
  });

  it("of a machine that reports its hardware: its processor, memory, graphics and free disk", () => {
    const hardware = { cpus: 32, memoryBytes: 125.6 * GIB, diskBytes: 1800 * GIB, gpus: [{ model: "NVIDIA GeForce RTX 4090", vramBytes: 24 * GIB }] };
    const [, server] = machinesOf(status({ devices: [device(), serverDevice({ hardware, diskFreeBytes: 900 * GIB } as Partial<Device>)] }));
    expect(table(factsOf(server!))).toMatchObject({ Processor: "32 CPUs", Memory: "128 GB", Graphics: "RTX 4090, 24 GB", "Free disk": "900 GB of 1.8 TB" });
  });

  it("of a computer with a card of AMD or Intel, whose memory can be unknown", () => {
    const graphics = (...gpus: Array<{ model: string; vramBytes?: number }>) => table(factsOf(machinesOf(status({ devices: [device({ hardware: { gpus } } as Partial<Device>)] }))[0]!))["Graphics"];
    const radeon = { model: "AMD Radeon RX 7900 XTX", vramBytes: 23.98 * GIB };
    expect(graphics(radeon)).toBe("Radeon RX 7900 XTX, 24 GB");
    expect(graphics(radeon, radeon)).toBe("2 × Radeon RX 7900 XTX, 24 GB");
    expect(graphics({ model: "Intel(R) Arc(TM) B580 Graphics" })).toBe("Arc B580");
    expect(graphics()).toBeUndefined();
  });

  it("of a machine with different cards: each one, with its number and its memory, and one whose memory nobody knows last", () => {
    const graphics = (...gpus: Array<{ model: string; vramBytes?: number }>) => factsOf(machinesOf(status({ devices: [device({ hardware: { gpus } } as Partial<Device>)] }))[0]!).find((f) => f.label === "Graphics");
    const wide = (value: string) => ({ label: "Graphics", value, wide: true });
    const card = (model: string, gib?: number) => ({ model, ...(gib ? { vramBytes: gib * GIB } : {}) });
    const rtx = card("NVIDIA GeForce RTX 4090", 24);
    expect(graphics(card("Intel Arc B580"), card("AMD Radeon 610M", 4))).toEqual(wide("Radeon 610M, 4 GB and Arc B580"));
    expect(graphics(rtx, card("NVIDIA GeForce GT 1030", 2), rtx)).toEqual(wide("2 × RTX 4090, 24 GB and GT 1030, 2 GB"));
    expect(graphics(card("Intel Arc A380"), card("Intel Arc B580"), card("Intel Arc A380"))).toEqual(wide("2 × Arc A380 and Arc B580"));
    expect(graphics(card("AMD graphics card", 8), card("AMD graphics card", 16))).toEqual(wide("AMD graphics card, 16 GB and AMD graphics card, 8 GB"));
    // One card, and two alike, have the place of one value, behind the memory. A wide one before it leaves no place empty.
    expect(graphics(rtx)?.wide || graphics(rtx, rtx)?.wide).toBeFalsy();
    const order = (...gpus: Array<{ model: string }>) => factsOf(machinesOf(status({ devices: [device({ hardware: { cpus: 12, memoryBytes: 64 * GIB, gpus } } as Partial<Device>)] }))[0]!).map((f) => f.label);
    expect(order(rtx, rtx).slice(0, 4)).toEqual(["System", "Processor", "Memory", "Graphics"]);
    expect(order(rtx, card("NVIDIA GeForce GT 1030")).slice(0, 4)).toEqual(["System", "Processor", "Graphics", "Memory"]);
  });

  it("of a Mac with Xcode, and of a machine whose disk is full", () => {
    const [computer] = machinesOf(status({ devices: [device({ hardware: { xcode: true, diskBytes: 1800 * GIB }, diskFreeBytes: 0 } as Partial<Device>), serverDevice()] }));
    expect(table(factsOf(computer!))).toMatchObject({ Xcode: "Installed", "Free disk": "0 B of 1.8 TB" });
  });

  it("keeps a place for what the copy of last time does not have", () => {
    const bare = { ...device(), os: null, arch: null } as unknown as Device;
    const [computer, server] = machinesOf(status({ devices: [bare, serverDevice({ os: null, arch: null } as unknown as Partial<Device>)] }));
    const waiting = (m: typeof computer, coming: boolean) => factsOf(m!, coming).filter((f) => f.value === null);
    expect(waiting(computer, true)).toEqual([{ label: "System", value: null }]);
    expect(waiting(server, true)).toEqual([{ label: "System", value: null }]);
    // Once the hub has answered, what is not known takes no place.
    expect(waiting(server, false)).toEqual([]);
  });
});
