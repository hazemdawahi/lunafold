// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import type { MachinePower, MachineStatus, ServerAdd } from "../src/contract.ts";
import { setFetch } from "../src/api/http.ts";
import { app, signedOut } from "../src/state/app.ts";
import { machinesOf } from "../src/state/machines.ts";
import { MachinePage } from "../src/ui/machines/MachinePage.tsx";
import { MachinesScreen } from "../src/ui/machines/MachinesScreen.tsx";
import { sendPower } from "../src/ui/machines/power.ts";
import { apiError, json } from "./helpers/fakeRouter.ts";
import { device, power, serverDevice, status } from "./helpers/hub.ts";
import { render } from "./helpers/render.ts";
import { flush } from "./helpers/timers.ts";

// Several servers of the owner's own: a tap on one changes that one alone, and a new one keeps its row from its way in
// until it is there (contracts/files-api.md §14.1, `machines`).

const [A, B, C] = ["dev_01m3f0e8y8fyaaajtar921sh81", "dev_01m3f0e8y8fyaaajtar921sh82", "dev_01m3f0e8y8fyaaajtar921sh83"] as const;
const on: MachinePower = { state: "on", since: 5, can: { start: false, stop: true, restart: false }, by: ["computer"], provider: "aws", key: "none" };
const off: MachinePower = { ...on, state: "off", can: { start: true, stop: false, restart: false } };
const own = (deviceId: string, p?: MachinePower): MachineStatus => power({ provider: "own", deviceId, state: p?.state === "off" ? "stopped" : p ? "ready" : "offline", alwaysOn: !p, power: p });
const seen = (deviceId: string, name: string, patch = {}) => serverDevice({ deviceId, name, presence: "online", ...patch });
/** What a hub says: a server is there with its power, or came in and was not heard yet. */
const hub = (servers: Array<[string, string, MachinePower?]>, adds: ServerAdd[] = [], connects = ["computer", "server", "line"]) => {
  const machines = servers.map(([id, , p]) => own(id, p));
  const devices = [device(), ...servers.map(([id, name, p]) => seen(id, name, p ? {} : { lastSeenAt: null, presence: "offline" }))];
  return status({ devices, machine: machines[0] ?? power({ provider: "none", state: "not_configured", deviceId: null }), ...(machines.length > 0 && { machines }), adds, connects });
};
const add = (n: number, name: string, patch: Partial<ServerAdd> = {}): ServerAdd => ({ addId: `add_${n}`, via: "ssh", state: "waiting", name, createdAt: n, expiresAt: 9e15, ...patch });

let root: HTMLElement;
let answer: (url: string) => Response | Promise<Response>;
beforeEach(() => {
  answer = () => json(200, {});
  setFetch(async (url) => (url === "/v1/status" ? json(200, app.get().status) : answer(url)));
  root = document.body.appendChild(document.createElement("div"));
  app.set({ auth: "signed_in", sessionsLoaded: true, stepUpAt: Date.now() });
});
afterEach(() => {
  render(null, root);
  root.remove();
  signedOut();
  app.set({ auth: "unknown", toasts: [] });
  location.hash = "";
});

const powers = () => app.get().status!.machines!.map((m) => m.power?.state);
const inMachine = () => app.get().status!.machine.power?.state;
const says = async (s: ReturnType<typeof status>) => {
  app.set({ status: s });
  await flush();
  await flush();
};

describe("a tap on one of three servers", () => {
  const three = (b: MachinePower = on, a: MachinePower = on) => hub([[A, "gpu-box", a], [B, "build-box", b], [C, "web", on]]);
  /** Stops a server; the hub answers when the test says so. */
  const stop = async (id: string) => {
    let take: (r: Response) => void = () => {};
    const asked: string[] = [];
    answer = (url) => (asked.push(url), new Promise<Response>((r) => (take = r)));
    const done = sendPower(machinesOf(app.get().status).find((m) => m.id === id)!, { words: "Stop", action: "stop" }).then(() => null, (e: unknown) => e);
    await flush();
    expect(asked).toEqual([`/v1/machines/${id}/stop`]);
    return { take, done };
  };

  it("changes that one at once and with the hub's answer, and `machine` only where it is that one", async () => {
    app.set({ status: three() });
    const b = await stop(B);
    expect([powers(), inMachine()]).toEqual([["on", "stopping", "on"], "on"]);
    b.take(json(202, own(B, { ...on, state: "stopping", step: "saving", can: { start: true, stop: true, restart: false } })));
    expect(await b.done).toBeNull();
    expect([powers(), inMachine()]).toEqual([["on", "stopping", "on"], "on"]);
    expect(app.get().status!.machines![1]!.power!.step).toBe("saving");
    const a = await stop(A);
    expect([powers(), inMachine()]).toEqual([["stopping", "stopping", "on"], "stopping"]);
    a.take(json(202, own(A, off)));
    await a.done;
    expect([powers(), inMachine()]).toEqual([["off", "stopping", "on"], "off"]);
  });

  it("holds while another one changes in the same second, and is put back alone when the hub says no", async () => {
    app.set({ status: three() });
    const b = await stop(B);
    // The hub sends its whole status: A went off, and B is still as it was before the tap.
    app.set({ status: three(on, off) });
    expect(powers()).toEqual(["off", "stopping", "on"]);
    b.take(apiError(409, "machine_always_on"));
    expect(await b.done).toMatchObject({ code: "machine_always_on" });
    expect([powers(), inMachine()]).toEqual([["off", "on", "on"], "off"]);
    // Nothing of the tap is left: what the hub says now counts.
    app.set({ status: three(on, on) });
    expect(powers()).toEqual(["on", "on", "on"]);
  });

  it("gives way to what the hub says of that one meanwhile, also when the server is removed", async () => {
    app.set({ status: three() });
    const b = await stop(B);
    app.set({ status: three(off) });
    b.take(json(202, own(B, { ...on, state: "stopping" })));
    await b.done;
    expect(powers()).toEqual(["on", "off", "on"]);
    const c = await stop(C);
    app.set({ status: hub([[A, "gpu-box", on]]) });
    c.take(json(202, own(C, off)));
    await c.done;
    expect([powers(), inMachine()]).toEqual([["on"], "on"]);
  });
});

describe("the list of machines", () => {
  const rows = () => [...root.querySelectorAll<HTMLElement>('[data-slot="machine-row"]')];
  const row = (name: string) => rows().find((r) => r.textContent!.includes(name))!;
  const open = async (s: ReturnType<typeof status>) => {
    location.hash = "#/machines";
    app.set({ status: s });
    render(<MachinesScreen />, root);
    await flush();
  };

  it("keeps the row of each of two adds until its server is there, and says of the one that stopped that it did", async () => {
    const [x, y] = [add(1, "x-box"), add(2, "y-box")];
    await open(hub([[A, "gpu-box", on]], [y, x]));
    expect(rows().map((r) => r.querySelector('[data-slot="row-name"]')?.textContent ?? r.textContent)).toHaveLength(4);
    const [rowA, rowX, rowY] = [row("gpu-box"), row("x-box"), row("y-box")];
    expect(rowX.textContent).toContain("Getting ready");
    // The second one is quicker, and each step comes by itself.
    await says(hub([[A, "gpu-box", on], [B, "y-box"]], [{ ...y, deviceId: B }, x]));
    expect(rows()).toHaveLength(4);
    expect([row("gpu-box"), row("x-box"), row("y-box")].map((r, i) => r === [rowA, rowX, rowY][i])).toEqual([true, true, true]);
    expect(rowY.textContent).toContain("Getting ready");
    await says(hub([[A, "gpu-box", on], [B, "y-box", on]], [{ ...x, state: "stopped" }]));
    expect([row("x-box") === rowX, row("y-box") === rowY]).toEqual([true, true]);
    expect(rowY.textContent).toContain("Ready");
    expect(rowX.textContent).toContain("Stopped before it was ready");
    expect(rowA.textContent).toContain("Ready");
    // It is tried again and comes in: the row that was made for the new add stays too.
    const again = add(3, "x-box");
    await says(hub([[A, "gpu-box", on], [B, "y-box", on]], [again]));
    const rowAgain = row("x-box");
    await says(hub([[A, "gpu-box", on], [B, "y-box", on], [C, "x-box"]], [{ ...again, deviceId: C }]));
    await says(hub([[A, "gpu-box", on], [B, "y-box", on], [C, "x-box", on]]));
    expect([row("x-box") === rowAgain, row("y-box") === rowY, rows().length]).toEqual([true, true, 4]);
  });

  it("has the way to add another while the hub takes one, and says at its page when a server is gone", async () => {
    const connect = () => root.querySelector('[data-slot="connect-row"]')?.textContent;
    await open(hub([[A, "gpu-box", on], [B, "build-box", off], [C, "web", on]]));
    expect(connect()).toBe("Connect a machine");
    const starts = [...root.querySelectorAll("button")].map((b) => b.getAttribute("aria-label")).filter((l) => /^St(art|op) /.test(l ?? ""));
    expect(starts).toEqual(["Stop gpu-box", "Start build-box", "Stop web"]);
    // It takes 16 servers and no more.
    await says(hub([[A, "gpu-box", on], [B, "build-box", off]], [], ["computer"]));
    expect(connect()).toBe("Add a computer");
    render(<MachinePage id={B} />, root);
    await flush();
    expect(root.querySelector("h1")?.textContent).toBe("build-box");
    await says(hub([[A, "gpu-box", on]]));
    expect(root.textContent).toContain("This machine is gone.");
  });
});
