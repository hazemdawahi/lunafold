import { describe, expect, it } from "vitest";
import type { GpuReport } from "../src/contract.ts";
import { factOf, hasGpu, type Reported } from "../src/state/machineFacts.ts";
import { machinesOf } from "../src/state/machines.ts";
import { factsOf, syncWords, type Fact } from "../src/ui/machines/facts.ts";
import { device, power, serverDevice, status } from "./helpers/hub.ts";

// What a machine says about itself, in short (src/state/machineFacts.ts) and on its page (src/ui/machines/facts.ts):
// today's hub knows the system of each machine; a newer one passes on what the machine reports.

const GIB = 1024 ** 3;
const reported = (patch: Partial<Reported>) => device(patch as Partial<Reported>) as Reported;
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
  });

  it("a server with a graphics card is told from one without", () => {
    const [, plain] = machinesOf(status());
    const [, gpu] = machinesOf(status({ devices: [device(), serverDevice({ hardware: { gpus: [{ model: "Tesla T4" }] } } as Partial<Reported>)] }));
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
    const [, server] = machinesOf(status({ devices: [device(), serverDevice({ hardware, diskFreeBytes: 900 * GIB } as Partial<Reported>)] }));
    expect(table(factsOf(server!))).toMatchObject({ Processor: "32 CPUs", Memory: "128 GB", Graphics: "RTX 4090, 24 GB", "Free disk": "900 GB of 1.8 TB" });
  });

  it("of a Mac with Xcode, and of a machine whose disk is full", () => {
    const [computer] = machinesOf(status({ devices: [device({ hardware: { xcode: true, diskBytes: 1800 * GIB }, diskFreeBytes: 0 } as Partial<Reported>), serverDevice()] }));
    expect(table(factsOf(computer!))).toMatchObject({ Xcode: "Installed", "Free disk": "0 B of 1.8 TB" });
  });

  it("keeps a place for what the copy of last time does not have", () => {
    const bare = { ...device(), os: null, arch: null } as unknown as Reported;
    const [computer, server] = machinesOf(status({ devices: [bare, serverDevice({ os: null, arch: null } as unknown as Partial<Reported>)] }));
    const waiting = (m: typeof computer, coming: boolean) => factsOf(m!, coming).filter((f) => f.value === null);
    expect(waiting(computer, true)).toEqual([{ label: "System", value: null }]);
    expect(waiting(server, true)).toEqual([{ label: "System", value: null }]);
    // Once the hub has answered, what is not known takes no place.
    expect(waiting(server, false)).toEqual([]);
  });
});

describe("how far a machine's files are", () => {
  const at = (presence: "online" | "sleeping", sync?: Record<string, unknown>) => {
    const [computer] = machinesOf(status({ devices: [device({ presence, lastSeenAt: 5, ...(sync ? { sync } : {}) } as Partial<Reported>), serverDevice()] }));
    return syncWords(computer!);
  };
  const namespaces = (up: number, down: number) => [{ pendingUploads: up, pendingDownloads: down }];

  it("says the number of changes on the way once the hub passes it on", () => {
    expect(at("online", { state: "idle", namespaces: namespaces(0, 0) })).toBe("Has everything");
    expect(at("online", { state: "syncing", namespaces: namespaces(30, 7) })).toBe("37 changes on the way");
    expect(at("sleeping", { state: "idle", namespaces: namespaces(1, 0) })).toBe("1 change waits");
    expect(at("online", { state: "paused", namespaces: [] })).toBe("Sync is paused there");
    expect(at("online", { state: "guard_pending", namespaces: [] })).toBe("Waits for your answer on Home");
  });

  it("says only what is certain while the hub does not", () => {
    expect(at("online")).toBeNull();
    expect(at("sleeping")).toBe("Gets what changed once it is back");
  });
});
