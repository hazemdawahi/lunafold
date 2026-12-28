// @vitest-environment happy-dom
import guardExample from "../../../contracts/examples/state/GuardConfirmation.json";
import { useMemo } from "react";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import type { DataLine, DeploymentStatus, Device, DeviceSync, GuardConfirmation } from "../src/contract.ts";
import { setFetch, setSleep } from "../src/api/http.ts";
import { app, onViewerMessage, onViewerState, signedOut } from "../src/state/app.ts";
import { machinesOf } from "../src/state/machines.ts";
import { useStore } from "../src/state/store.ts";
import { useWorkspaceLine } from "../src/ui/dashboard/line.ts";
import { StateLine } from "../src/ui/dashboard/StateLine.tsx";
import { apiError, json } from "./helpers/fakeRouter.ts";
import { device, LAPTOP, NS, power, SERVER, serverDevice, status } from "./helpers/hub.ts";
import { render } from "./helpers/render.ts";
import { flush } from "./helpers/timers.ts";

// Where the one sentence under "My workspace" takes what it says from, and when it knows it (src/ui/dashboard/line.ts,
// contracts/DECISIONS.md D-1063). What it says, rule by rule, is in upToDate.test.ts.

const FINE = "Everything is up to date.";
const NS2 = "spc_01m4ct3ve8hmpcbsmmqz5y9jy2";
const NOW = Date.now();
const fine: DeviceSync = { reportedAt: NOW, state: "in_sync", up: 0, down: 0 };
const mac = (patch: Partial<Device> = {}) => device({ name: "MacBook Air", primary: true, presence: "online", lastSeenAt: NOW, agents: [], fileSync: fine, ...patch });
const box = (patch: Partial<Device> = {}) => serverDevice({ name: "gpu-box", presence: "online", lastSeenAt: NOW, agents: [], fileSync: fine, ...patch });
const big = (path: string, more: Partial<DataLine> = {}): DataLine => ({ path, size: 12e9, on: [LAPTOP], coming: [], ...more });

type Folder = { spaceId: string; name: string };
const says = (patch: Partial<DeploymentStatus> & { jobs?: unknown[] } = {}, folders: Folder[] = [{ spaceId: NS, name: "dev" }]): DeploymentStatus => {
  const s = status({ devices: [mac(), box()], machine: power({ deviceId: SERVER }), storage: undefined, guards: [], serverTime: NOW, ...patch } as Partial<DeploymentStatus>);
  return { ...s, spaces: folders.map((f) => ({ ...s.spaces[0]!, ...f })) };
};
/** The live connection as it is since the hub's word at `serverTime`. */
const open = (serverTime = NOW) => ({ kind: "open", welcome: { serverTime } }) as never;

let root: HTMLElement;
let asked: string[];
/** The hub's answer about big files, by the linked folder. */
let data: (spaceId: string) => Response | Promise<Response>;
const none = () => json(200, { spaceId: NS, lines: [] });
const has = (...lines: DataLine[]) => () => json(200, { spaceId: NS, lines });

const settle = async () => {
  for (let i = 0; i < 12; i++) await flush();
};
function Screen() {
  const s = useStore(app, (x) => x.status);
  const machines = useMemo(() => machinesOf(s, {}), [s]);
  const { known } = useWorkspaceLine(machines);
  return (
    <>
      <StateLine machines={machines} />
      <output>{known ? "known" : "on its way"}</output>
    </>
  );
}
/** What a hub that has answered says, and the page that shows it. */
async function show(s = says(), more: object = {}): Promise<void> {
  app.set({ auth: "signed_in", ourSessions: false, status: s, sessions: {}, sessionsLoaded: true, stale: false, heardAt: NOW, conn: open(), ...more } as never);
  render(<Screen />, root);
  await settle();
}
const sentence = () => root.querySelector<HTMLElement>('[data-slot="workspace-state"]')!;
/** The sentence, and whether more of it is on its way. */
const line = () => [sentence().textContent, root.querySelector("output")!.textContent];

beforeAll(async () => void (await import("../src/ui/dashboard/bigLine.ts")));
beforeEach(() => {
  asked = [];
  data = none;
  setSleep(async () => undefined);
  setFetch(async (url) => {
    if (!url.startsWith("/v1/data?")) return apiError(404, "not_found");
    const ns = new URLSearchParams(url.split("?")[1]).get("spaceId")!;
    asked.push(ns);
    return data(ns);
  });
  root = document.createElement("div");
  document.body.append(root);
});
afterEach(() => {
  render(null, root);
  root.remove();
  signedOut();
  app.set({ auth: "unknown", conn: { kind: "idle" }, status: null } as never);
});

describe("the hub's status", () => {
  it("says nothing when it is from before this connection", async () => {
    await show(says(), { conn: open(NOW + 1) });
    expect(line()).toEqual(["", "on its way"]);
    // The first one that comes with this connection.
    app.set({ status: says({ serverTime: NOW + 1 }) });
    await settle();
    expect(line()).toEqual([FINE, "known"]);
  });

  it("says nothing while the page is not connected, or shows the copy of last time", async () => {
    await show();
    expect(line()).toEqual([FINE, "known"]);
    for (const now of [{ conn: { kind: "waiting" } }, { stale: true }]) {
      app.set(now as never);
      await settle();
      expect(line()).toEqual(["", "on its way"]);
      app.set({ conn: open(), stale: false });
      await settle();
      expect(line()).toEqual([FINE, "known"]);
    }
  });

  it("has nothing to wait for when a machine that is on has not said how it is", async () => {
    await show(says({ devices: [mac(), box({ fileSync: { ...fine, state: "unknown" } })] }));
    expect(line()).toEqual(["", "known"]);
  });

  it("says what the hub holds, without a way: the card that asks stands below", async () => {
    const guard = { ...(guardExample as GuardConfirmation), namespace: NS, principal: { kind: "device", id: LAPTOP, name: "MacBook Air" }, state: "pending" };
    await show(says({ devices: [mac({ presence: "offline", fileSync: { ...fine, state: "behind", up: 412 } }), box()], guards: [guard] as never }));
    expect(line()).toEqual(["A big delete on MacBook Air waits for your answer.", "known"]);
    expect([sentence().dataset.tone, sentence().querySelector("a")]).toEqual(["person", null]);
  });

  it("names a machine that is gone while a job of it goes on, and not one whose jobs have an end", async () => {
    const job = (patch: object = {}) => ({ jobId: "job_01m90000000000000000000001", spaceId: NS, cwd: "demo", deviceId: SERVER, startedAt: NOW - 9e6, endedAt: null, asOf: NOW, name: "train", ...patch });
    const gone = box({ presence: "offline", lastSeenAt: NOW - 60_000, fileSync: { ...fine, state: "unknown" } });
    await show(says({ devices: [mac(), gone], jobs: [job()] }));
    expect(line()).toEqual([expect.stringMatching(/^gpu-box has not been heard of since .+\. Everything else is up to date\.$/), "known"]);
    expect(sentence().querySelector("a")!.getAttribute("href")).toBe(`#/machines/${SERVER}`);
    for (const ended of [{ endedAt: NOW - 1000 }, { lost: true }]) {
      app.set({ status: says({ devices: [mac(), gone], jobs: [job(ended)] }) });
      await settle();
      expect(line()).toEqual([FINE, "known"]);
    }
  });
});

describe("big files", () => {
  it("are asked for in every linked folder, and the calm sentence waits for each answer", async () => {
    let give: (r: Response) => void = () => undefined;
    data = (ns) => (ns === NS2 ? new Promise<Response>((r) => (give = r)) : none());
    await show(says({}, [{ spaceId: NS, name: "dev" }, { spaceId: NS2, name: "work" }]));
    expect(asked).toEqual([NS, NS2]);
    expect(line()).toEqual(["", "on its way"]);
    give(none());
    await settle();
    expect(line()).toEqual([FINE, "known"]);
  });

  it("hold back no sentence that is about something else", async () => {
    data = () => new Promise<Response>(() => undefined);
    await show(says({ devices: [mac({ fileSync: { ...fine, state: "moving", up: 3 } }), box()] }));
    expect(line()).toEqual(["Sending 3 files.", "known"]);
  });

  it("are none at a hub that does not know them, and nobody knows when the answer did not come", async () => {
    data = () => apiError(404, "not_found");
    await show();
    expect(line()).toEqual([FINE, "known"]);
    data = () => apiError(500, "internal");
    onViewerMessage({ v: 1, type: "data.view_changed", spaceId: NS } as never);
    await settle();
    expect(line()).toEqual(["", "known"]);
  });

  it("are said when one is on its way, and when it is only on one machine, to be read and not tapped", async () => {
    data = has(big("train/last.pt", { coming: [{ to: SERVER, state: "moving", left: 6e9, secondsLeft: 1500 }] }));
    await show();
    expect(line()).toEqual(["Everything else is up to date. last.pt is coming to gpu-box, about 25 min.", "known"]);
    expect([sentence().dataset.tone, sentence().querySelector("a")]).toEqual(["moves", null]);
    data = has(big("train/last.pt"));
    onViewerMessage({ v: 1, type: "data.view_changed", spaceId: NS } as never);
    await settle();
    expect(line()).toEqual(["Everything else is up to date. last.pt is only on MacBook Air.", "known"]);
    expect([sentence().dataset.tone, sentence().querySelector("a")]).toEqual(["fine", null]);
  });

  it("are asked for anew with a new connection, and what was said before it does not count", async () => {
    await show();
    expect(line()).toEqual([FINE, "known"]);
    onViewerState({ kind: "waiting" } as never);
    let give: (r: Response) => void = () => undefined;
    data = () => new Promise<Response>((r) => (give = r));
    onViewerState(open(NOW + 5));
    app.set({ status: says({ serverTime: NOW + 6 }) });
    await settle();
    expect(line()).toEqual(["", "on its way"]);
    give(has(big("train/last.pt"))());
    await settle();
    expect(line()).toEqual(["Everything else is up to date. last.pt is only on MacBook Air.", "known"]);
  });

  it("have a download of their own: the calm sentence waits for it, and a lost one is tried again", async () => {
    vi.resetModules();
    const real = await vi.importActual<object>("../src/ui/dashboard/bigLine.ts");
    let lost = true;
    vi.doMock("../src/ui/dashboard/bigLine.ts", () => {
      if (lost) throw new Error("Failed to fetch dynamically imported module");
      return real;
    });
    // The page anew, as after a reload.
    const { useWorkspaceLine: useLine } = await import("../src/ui/dashboard/line.ts");
    const page = (await import("../src/state/app.ts")).app;
    (await import("../src/api/http.ts")).setFetch(async () => apiError(404, "not_found"));
    const s = says();
    page.set({ ...app.get(), auth: "signed_in", ourSessions: false, status: s, stale: false, conn: open() } as never);
    const machines = machinesOf(s, {});
    const seen: unknown[] = [];
    function Probe() {
      const { line: now, known } = useLine(machines);
      seen.push([now?.text ?? "", known]);
      return null;
    }
    render(<Probe />, root);
    await settle();
    expect([seen[0], seen.at(-1)]).toEqual([["", false], ["", true]]);
    lost = false;
    await vi.waitFor(() => expect(seen.at(-1)).toEqual([FINE, true]), 10_000);
    vi.doUnmock("../src/ui/dashboard/bigLine.ts");
  });
});
