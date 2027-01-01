import { execFileSync } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { DEFAULTS, type GpuReport } from "../../../contracts/ts/src/index.ts";
import { GPU_LOOK, gpuReader } from "../../src/add/facts.ts";
import { LEFT, LIST, SAYS, WAITS } from "../../src/add/words.ts";
import { World } from "./world.ts";

// A server's GPU in an add (contracts/machine.md §6.7, §6.8, §7.9): one look, one question for all that changes, and then
// the hub's word on it until the card is ready. Nothing of it changes how the add ends.

const MIN = 60_000;
const gpu = (over: Partial<GpuReport> = {}): GpuReport => ({ state: "ready", maker: "nvidia", card: "NVIDIA L4", count: 1, line: "The GPU on build-box is ready: NVIDIA L4, 23 GB.", at: 1, ...over });
const setting = gpu({ state: "setting_up", line: "Found on build-box: NVIDIA L4.", at: 2 });
const now = gpu({ state: "restart", restart: "now", line: "It starts with a restart.", at: 3 });
const COMMAND = "npx lunafold add sam@build-box --gpu";
const LICENSE = "You accept NVIDIA's license, and one restart if needed.";

/** A server whose GPU needs NVIDIA's driver. */
function withGpu(needs = "driver toolkit", answers: (string | null)[] = [""]): World {
  const w = new World();
  w.server.gpu = { state: "found", needs };
  w.answers = answers;
  return w;
}
/** One that the hub has already, connected and signed in. */
async function added(): Promise<World> {
  const w = new World();
  w.answers = [""];
  expect(await w.add()).toBe(0);
  return w;
}
const text = (w: World) => w.lines().join("\n");
const asked = (w: World) => w.events.filter((e) => e.kind === "ask").length;
const waits = (w: World) => w.events.filter((e) => e.kind === "wait").map((e) => e.text);
/** `--gpu`, `--no-gpu` or neither, as every install of the run had it. */
const flags = (w: World) => [...new Set(w.calls.filter((c) => c.stdin?.includes("--env-stdin")).map((c) => / (--gpu|--no-gpu)/.exec(c.stdin ?? "")?.[1] ?? null))];
const said = (line: string) => line.replaceAll("{name}", "build-box");

describe("the question", () => {
  it("is one for Docker and the driver, and nothing is asked after it", async () => {
    const w = withGpu();
    w.hub.gpu = [{ after: 0, is: gpu() }];
    expect(await w.add()).toBe(0);
    expect(asked(w)).toBe(1);
    expect(text(w)).toContain(`Lunafold sets up Docker and NVIDIA's driver on build-box. ${LICENSE} Your provider bills this server.`);
    expect(flags(w)).toEqual(["--gpu"]);
    expect(w.trace.filter((t) => t === "gpu")).toHaveLength(1);
  });

  it("shows every change at ?", async () => {
    const w = withGpu("driver", ["?", "yes"]);
    await w.add();
    expect(text(w)).toContain("comes signed from Ubuntu, with a newer Ubuntu kernel if it needs one");
    expect(flags(w)).toEqual(["--gpu"]);
  });

  it("does not come where the driver is there, and then the server decides", async () => {
    for (const needs of ["toolkit", ""]) {
      const w = withGpu(needs, []);
      Object.assign(w.server.facts, { docker: "sudo", image: "no", container: "none", volumes: "no" });
      expect(await w.add()).toBe(0);
      expect([asked(w), w.hub.yeses]).toEqual([0, 1]); // the folder is the program's question (contracts/trust.md §17)
      expect(flags(w)).toEqual([null]);
    }
  });

  it("ends nothing with a no to the driver alone", async () => {
    const w = withGpu("driver", ["?", "no"]);
    Object.assign(w.server.facts, { docker: "sudo", image: "no", container: "none", volumes: "no" });
    expect(await w.add()).toBe(0);
    expect(text(w)).toContain(said(SAYS.no_driver));
    expect(text(w)).toContain(COMMAND);
    expect(flags(w)).toEqual(["--no-gpu"]);
    expect(w.hub.server?.state).toBe("ready");
  });

  it("ends the add with a no to Docker and the driver together", async () => {
    const w = withGpu("driver", ["no"]);
    expect(await w.add()).toBe(1);
    expect(text(w)).toContain("Nothing changed on build-box.");
    expect(w.server.started).toBe(0);
  });

  it("is agreed to with --yes, and is left to the owner where nobody can answer", async () => {
    const yes = withGpu("driver", []);
    expect(await yes.add({ yes: true })).toBe(0);
    expect(flags(yes)).toEqual(["--gpu"]);

    const nobody = withGpu("driver", []);
    nobody.terminal = false;
    const ready = { docker: "sudo", image: "no", container: "none", volumes: "no" };
    // The hub has it, with the yes to the whole folder: only the driver is left to ask for.
    Object.assign(nobody.server.facts, { docker: "sudo", image: "no", container: "older", files: "yes", volumes: "yes", who: "connected", device: "dev_1" });
    nobody.hub.server = { deviceId: "dev_1", name: "build-box", state: "offline" };
    nobody.hub.gpu = [{ after: 0, is: gpu({ state: "off", reason: "not_agreed", line: "Found." }) }];
    expect(await nobody.add()).toBe(0);
    expect(text(nobody)).not.toContain("NVIDIA");
    expect(flags(nobody)).toEqual([null]);

    const typed = withGpu("driver", []);
    typed.terminal = false;
    Object.assign(typed.server.facts, ready);
    expect(await typed.add({ gpu: true })).toBe(1);
    expect(text(typed)).toContain("Add --yes to the command.");
  });
});

describe("the look", () => {
  it("that gives no answer leaves it to the server, and the add goes on", async () => {
    const w = withGpu();
    w.server.gpu = null;
    expect(await w.add()).toBe(0);
    expect(flags(w)).toEqual([null]);
    expect(text(w)).not.toContain("GPU");

    // With --gpu the question names the driver, which may be missing.
    const typed = withGpu();
    typed.server.gpu = null;
    expect(await typed.add({ gpu: true })).toBe(0);
    expect([asked(typed), flags(typed)]).toEqual([1, ["--gpu"]]);
    expect(text(typed)).toContain(LICENSE);
  });

  it("does not come with --no-gpu", async () => {
    const w = withGpu();
    expect(await w.add({ gpu: false })).toBe(0);
    expect(w.trace).not.toContain("gpu");
    expect(flags(w)).toEqual(["--no-gpu"]);
    expect(text(w)).not.toContain("NVIDIA");
  });

  it("does not come where nothing is missing, and nothing is asked", async () => {
    const w = await added();
    w.server.gpu = { state: "found", needs: "driver" };
    expect(await w.add()).toBe(0);
    expect(w.trace).not.toContain("gpu");
    expect(asked(w)).toBe(0);
    expect(text(w)).toBe("build-box is connected, and nothing is missing.");
  });

  it("does not ask again after a no, until --gpu is typed", async () => {
    const w = await added();
    w.server.gpu = { state: "found", needs: "driver" };
    w.hub.gpu = [{ after: 0, is: gpu({ state: "off", reason: "turned_off", line: "Left alone.", at: 5 }) }];
    expect(await w.add()).toBe(0);
    expect(asked(w)).toBe(0);
    // An update has no question about it either.
    w.server.facts.container = "older";
    expect(await w.add()).toBe(0);
    expect([asked(w), flags(w)]).toEqual([0, [null]]);

    w.answers = [""];
    expect(await w.add({ gpu: true })).toBe(0);
    expect(asked(w)).toBe(1);
    expect(text(w)).toContain(LICENSE);
    expect(flags(w)).toEqual(["--gpu"]);
  });

  it("sends what he typed to a server where nothing is missing", async () => {
    for (const [typed, state, sent] of [[true, "off", ["--gpu"]], [true, "ready", []], [false, "ready", ["--no-gpu"]], [false, "off", []]] as const) {
      const w = await added();
      w.server.gpu = { state: "found", needs: "" };
      w.hub.gpu = [{ after: 0, is: gpu({ state }) }];
      expect(await w.add({ gpu: typed })).toBe(0);
      expect([asked(w), flags(w)], `${typed} ${state}`).toEqual([0, sent]);
    }
  });

  it("reads only an answer that is whole and of its form", () => {
    const read = (lines: string) => {
      const r = gpuReader();
      r.read(lines);
      return r.gpu();
    };
    expect(read("hello\ngpu_state=found\ngpu_needs=driver toolkit\ngpu_line=Found.\n")).toEqual({ there: true, driver: true });
    expect(read("gpu_state=found\ngpu_needs=toolkit\ngpu_line=Found.\n")).toEqual({ there: true, driver: false });
    expect(read("gpu_state=none\ngpu_needs=\ngpu_line=No.\n")).toEqual({ there: false, driver: false });
    for (const none of ["", "gpu_state=found\ngpu_needs=driver\n", "gpu_state=found\ngpu_needs=driver\ngpu_line=cut", "gpu_line=x\n", "gpu_state=found\ngpu_needs=rm -rf\ngpu_line=x\n"]) expect(read(none), none).toBeNull();
  });

  it("is the command that gpu.sh answers", () => {
    const root = mkdtempSync(join(tmpdir(), "lfgpu-"));
    try {
      const script = new URL("../../../deploy/gpu.sh", import.meta.url);
      const out = execFileSync("sh", ["-c", `${GPU_LOOK} < "$1"`, "sh", script.pathname], { encoding: "utf8", env: { PATH: "/usr/bin:/bin", LUNAFOLD_TEST_ROOT: root }, stdio: ["ignore", "pipe", "ignore"] });
      const r = gpuReader();
      expect(r.read(out)).toBe(true);
      expect(r.gpu()).toEqual({ there: false, driver: false });
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
  });
});

describe("after the add", () => {
  const WAY = [
    { after: 5_000, is: setting },
    { after: 5 * MIN, is: now },
    { after: 5 * MIN + 4_000, is: gpu({ state: "restarting", at: 4 }) },
    { after: 5 * MIN + 10_000, away: true as const },
    { after: 7 * MIN },
    { after: 7 * MIN + 20_000, is: gpu({ at: 5 }) },
  ];

  it("tells how the GPU gets ready, over the restart, and ends with its line", async () => {
    const w = withGpu();
    w.hub.gpu = WAY;
    expect(await w.add()).toBe(0);
    const lines = w.lines();
    expect(lines.at(-1)).toBe(gpu().line);
    // What comes next stands there first.
    expect(lines.slice(-4, -1)).toEqual([SAYS.projects, SAYS.next, LIST]);
    const seen = waits(w);
    expect(seen.slice(-2)).toEqual([said(WAITS.gpu), said(WAITS.gpu_restart)]);
    // Another setup can run meanwhile, and the server has one login less.
    expect(w.locked).toBe(false);
    expect(w.calls.at(-1)?.args.slice(0, 2)).toEqual(["-O", "exit"]);
  });

  it("goes on where the hub does not answer for a while", async () => {
    const w = withGpu();
    w.hub.gpu = WAY;
    let failed = 0;
    w.before = (what) => {
      if (what === "hub" && waits(w).at(-1) === said(WAITS.gpu) && failed < 5) w.hub.failures[failed++] = { error: { code: "no_hub", message: "" } };
    };
    expect(await w.add()).toBe(0);
    expect(failed).toBe(5);
    expect(w.lines().at(-1)).toBe(gpu().line);
  });

  it("ends at Ctrl-C with the status of the add", async () => {
    const w = withGpu();
    w.hub.gpu = WAY;
    w.before = () => {
      if (waits(w).at(-1) === said(WAITS.gpu_restart)) w.stop.abort();
    };
    expect(await w.add()).toBe(0);
    expect(w.lines().slice(-3)).toEqual([SAYS.projects, SAYS.next, LIST]);
    for (const line of Object.values(LEFT)) expect(text(w)).not.toContain(said(line));
    // The same command goes on telling.
    w.before = null;
    expect(await w.add()).toBe(0);
    expect(w.lines()).toEqual(["build-box is connected, and nothing is missing.", gpu().line]);
  });

  it("says why there is none, and what helps", async () => {
    const w = withGpu();
    w.hub.gpu = [{ after: 3_000, is: setting }, { after: MIN, is: gpu({ state: "unavailable", reason: "low_disk", line: "Found on build-box: NVIDIA L4, without a driver. \u001b[31m`x`" }) }];
    expect(await w.add()).toBe(0);
    expect(w.lines().at(-1)).toBe("Found on build-box: NVIDIA L4, without a driver. `x`");

    const off = withGpu("driver", []);
    off.terminal = false;
    // The hub has it, with the yes to the whole folder.
    Object.assign(off.server.facts, { docker: "sudo", image: "no", container: "older", files: "yes", volumes: "yes", who: "connected", device: "dev_1" });
    off.hub.server = { deviceId: "dev_1", name: "build-box", state: "offline" };
    off.server.signedIn = [{ agent: "claude", at: 0 }];
    off.hub.gpu = [{ after: 3_000, is: gpu({ state: "off", reason: "not_agreed", line: "Found." }) }];
    expect(await off.add()).toBe(0);
    expect(off.lines().slice(-2)).toEqual(["Found.", COMMAND]);
  });

  it("waits no longer than its limit", async () => {
    const w = withGpu();
    w.hub.gpu = [{ after: 0, is: gpu({ state: "setting_up", reason: "waits_for_quiet", line: "It works.", at: 2 }) }];
    const since = w.clock.time;
    expect(await w.add()).toBe(0);
    expect(waits(w).at(-1)).toBe(said(WAITS.gpu_quiet));
    expect(w.lines().slice(-2)).toEqual([said(SAYS.gpu_goes_on), LIST]);
    expect(w.clock.time - since).toBeLessThan(DEFAULTS.addGpuWaitMs + 5 * MIN);
  });

  it("does not wait long for a server that says nothing of a GPU", async () => {
    const w = withGpu();
    const since = w.clock.time;
    expect(await w.add()).toBe(0);
    expect(w.lines().slice(-3)).toEqual([SAYS.projects, SAYS.next, LIST]);
    expect(w.clock.time - since).toBeLessThan(DEFAULTS.addLookTimeoutMs + 4 * MIN);
  });

  it("tells of no setup where another add was quicker, and this one changed nothing", async () => {
    const w = await added();
    w.server.gpu = { state: "found", needs: "" };
    w.server.facts.container = "older";
    w.before = (what) => {
      if (what === "install") w.server.facts.container = "running";
    };
    expect(await w.add()).toBe(0);
    expect(flags(w)).toEqual([null]);
    expect(waits(w)).not.toContain(said(WAITS.gpu));
  });

  it("takes the state from before the install for none", async () => {
    const w = await added();
    w.server.gpu = { state: "found", needs: "driver" };
    const old = gpu({ state: "off", reason: "turned_off", line: "Left alone.", at: 1 });
    w.hub.gpu = [{ after: 0, is: old }];
    // Today's install.sh leaves a connected server alone, so its settings are another one's here.
    w.server.facts.container = "older";
    w.before = (what) => {
      if (what === "install") w.hub.gpu = [{ after: 0, is: old }, { after: 8_000, is: setting }, { after: 3 * MIN, is: gpu({ at: 9 }) }];
    };
    w.answers = [""];
    expect(await w.add({ gpu: true })).toBe(0);
    expect(w.lines().at(-1)).toBe(gpu().line);
    expect(text(w)).not.toContain("Left alone.");
  });
});
