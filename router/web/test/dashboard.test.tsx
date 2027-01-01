// @vitest-environment happy-dom
import closed from "../../../contracts/examples/files-api/KeptFolder.json";
import guardExample from "../../../contracts/examples/state/GuardConfirmation.json";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { valuesYesText, type ValuesView } from "../../../contracts/ts/src/values.ts";
import { D, type DeploymentStatus, type Device, type DeviceSync, type GuardConfirmation, type JoinRequest, type Project, type Warning, type WarningCode } from "../src/contract.ts";
import { setFetch } from "../src/api/http.ts";
import { app, signedOut } from "../src/state/app.ts";
import { jobsOf } from "../src/state/jobs.ts";
import { joins } from "../src/state/joins.ts";
import { machinesOf } from "../src/state/machines.ts";
import { twoVersions } from "../src/state/needs.ts";
import { projectsOf } from "../src/state/projects.ts";
import { Dashboard } from "../src/ui/dashboard/Dashboard.tsx";
import { machineWord } from "../src/ui/dashboard/Machines.tsx";
import { ProjectRow, Projects } from "../src/ui/dashboard/Projects.tsx";
import { JobList } from "../src/ui/dashboard/RunningNow.tsx";
import { showValuesAsk, ValuesAsk } from "../src/ui/dashboard/ValuesAsk.tsx";
import { NeedsPanel } from "../src/ui/home/needs.tsx";
import { KeepRows } from "../src/ui/projects/KeepRows.tsx";
import { WorkspaceShell } from "../src/ui/shell/WorkspaceShell.tsx";
import { apiError, json } from "./helpers/fakeRouter.ts";
import { device, LAPTOP, NS, power, SERVER, serverDevice, status } from "./helpers/hub.ts";
import { render } from "./helpers/render.ts";
import { flush } from "./helpers/timers.ts";

// The first screen of the page without sessions of our own (src/ui/dashboard): what stands on it, and what does not.
// e2e/dashboard*.ts has it in a browser, and the one sentence has upToDate.test.ts.

const PC = "dev_01m3f0e8y8fyaaajtar921pc00";
const KEY = `B${"C".repeat(86)}`;
const NOW = Date.now();

/** The passkey says yes at once. */
const { gives } = vi.hoisted(() => ({ gives: [] as Array<[unknown, string | null]> }));
vi.mock("../src/auth/passkeys.ts", () => ({
  createValuesYes: (project: unknown, deviceId: string | null) => ({
    warm: async () => null,
    run: async () => {
      gives.push([project, deviceId]);
      return { keys: [{ deviceId, sealKey: `B${"C".repeat(86)}` }] };
    },
  }),
  createSignIn: () => ({ warm: () => undefined }),
}));

const fine: DeviceSync = { reportedAt: NOW, state: "in_sync", up: 0, down: 0 };
const mac = (patch: Partial<Device> = {}) => device({ name: "MacBook Air", primary: true, presence: "online", lastSeenAt: NOW, agents: [], fileSync: fine, ...patch });
const pc = (patch: Partial<Device> = {}) => mac({ deviceId: PC, name: "My PC", primary: false, ...patch });
const box = (patch: Partial<Device> = {}) => serverDevice({ name: "gpu-box", presence: "online", lastSeenAt: NOW, agents: [], fileSync: fine, sealKey: KEY, ...patch });
const project = (root: string, patch: Partial<Project> = {}): Project => ({ projectId: `prj_${root}`, spaceId: NS, root, kind: "repository", name: root, mainProjectId: null, parentProjectId: null, state: "present", lastActivityAt: null, ...patch });
const jobId = (n: number) => `job_01m9${String(n).padStart(22, "0")}`;
/** One that began an hour ago; a higher number is a newer one. */
const job = (n: number, patch: object = {}) => ({ jobId: jobId(n), spaceId: NS, cwd: "demo", deviceId: SERVER, startedAt: NOW - 3_600_000 + n, endedAt: null, asOf: NOW, name: `job ${n}`, ...patch });

let asked: string[] = [];
let values: ValuesView = { files: [], yeses: [] };
let root: HTMLElement | null = null;

const width = (px: number) => (window as unknown as { happyDOM: { setViewport(size: { width: number }): void } }).happyDOM.setViewport({ width: px });
const settle = async () => {
  for (let i = 0; i < 12; i++) await flush();
};
/** A hub that has answered, and what it says. */
function hub(patch: Partial<DeploymentStatus> & { jobs?: unknown[] } = {}, projects: Project[] = [project("demo")]): void {
  const s = status({ devices: [mac(), pc(), box()], machine: power({ deviceId: SERVER }), storage: undefined, ...patch } as Partial<DeploymentStatus>);
  s.spaces = [{ ...s.spaces[0]!, spaceId: NS, name: "dev" }];
  app.set({ auth: "signed_in", ourSessions: false, status: s, sessions: {}, sessionsLoaded: true, projectsCame: true, projects: { [NS]: projects }, stale: false, heardAt: NOW, conn: { kind: "open" } as never });
}
async function show(): Promise<HTMLElement> {
  if (!root) {
    root = document.createElement("div");
    document.body.appendChild(root);
  }
  render(<Dashboard />, root);
  await settle();
  return root;
}
const all = (selector: string) => [...(root?.querySelectorAll<HTMLElement>(selector) ?? [])];
const slot = (name: string) => all(`[data-slot="${name}"]`);
const texts = (name: string) => slot(name).map((el) => el.textContent!.replace(/\s+/g, " ").trim());

beforeAll(async () => void (await Promise.all([NeedsPanel.preload(), ValuesAsk.preload(), JobList.preload(), import("../src/ui/dashboard/bigLine.ts"), import("../src/ui/shell/parts/projectMenu.ts"), import("../src/ui/shell/parts/storage.ts")])));
beforeEach(() => {
  asked = [];
  gives.length = 0;
  values = { files: [], yeses: [] };
  setFetch(async (url) => {
    asked.push(url.split("?")[0]!);
    return url.startsWith("/v1/values") ? json(200, values) : apiError(404, "not_found");
  });
  width(1280);
  app.set({ lastNeeds: 0, lastJobs: 0 });
  twoVersions.set({ byNs: { [NS]: [] }, files: {} });
});
afterEach(() => {
  if (root) render(null, root);
  root?.remove();
  root = null;
  signedOut();
  app.set({ auth: "unknown", toasts: [], conn: { kind: "idle" }, projectsCame: false });
});
afterAll(() => width(1024));

describe("a quiet day", () => {
  it("has the sentence, the projects and the machines, and no panel that is empty", async () => {
    hub();
    await show();
    expect(all("h1").map((h) => h.textContent)).toEqual(["My workspace"]);
    expect(all("h2").map((h) => h.textContent)).toEqual(["Projects", "Machines"]);
    expect(texts("workspace-state")).toEqual(["Everything is up to date."]);
    expect(slot("workspace-state")[0]!.dataset.tone).toBe("fine");
    expect(texts("project-row")).toEqual(["demoAll computers + gpu-box"]);
    expect(texts("machine-word")).toEqual(["On", "On", "On"]);
    expect([...slot("needs-panel"), ...slot("running-now"), ...slot("values-ask"), ...slot("storage-card")]).toEqual([]);
    expect(all("h2 a").map((a) => a.getAttribute("href"))).toEqual(["#/projects", "#/machines"]);
    expect(all('a[aria-label="Settings"]').map((a) => [a.getAttribute("href"), a.className.includes("hidden")])).toEqual([["#/settings", false]]);
    expect(all('a[href="#/machines?connect"]')).toHaveLength(1);
    // Nothing of sessions, and no question about values that no job waits for.
    expect(root!.textContent).not.toMatch(/session/i);
    expect(asked.filter((p) => p.startsWith("/v1/values") || p.startsWith("/v1/sessions"))).toEqual([]);
  });

  it("keeps the room of the sentence and says nothing in it while the page only shows how it was", async () => {
    hub();
    app.set({ stale: true });
    await show();
    expect(texts("workspace-state")).toEqual([""]);
    expect(texts("project-row")).toHaveLength(1);
    app.set({ stale: false });
    await settle();
    expect(texts("workspace-state")).toEqual(["Everything is up to date."]);
    app.set({ conn: { kind: "connecting" } as never });
    await settle();
    expect(texts("workspace-state")).toEqual([""]);
  });

  it("leads to the machine that needs a person", async () => {
    hub({ devices: [mac(), pc({ fileSync: { ...fine, state: "folder_missing", spaceId: NS } }), box()] });
    await show();
    const line = slot("workspace-state")[0]!;
    expect(line.textContent).toBe("The folder dev is missing on My PC.");
    expect(line.querySelector("a")!.getAttribute("href")).toBe(`#/machines/${PC}`);
    expect(texts("machine-word")).toContain("Its folder is missing");
  });
});

describe("the page opens", () => {
  const guard = guardExample as unknown as GuardConfirmation;
  const asking = { guards: [{ ...guard, namespace: NS }] };
  const HELD = "A big delete on MacBook Air waits for your answer.";
  const nobodySaid = () => twoVersions.set({ byNs: {}, files: {} });
  const allSaid = () => twoVersions.set({ byNs: { [NS]: [] }, files: {} });
  const stands = () => ({
    room: slot("asks-room").map((el) => el.style.height),
    line: slot("workspace-state")[0]!.parentElement!.style.minHeight,
    says: texts("workspace-state")[0],
    cards: slot("guard-card").length,
    jobs: slot("job-line").length,
    running: slot("running-room").length,
    projects: slot("project-row").length,
    machines: slot("machine-row").length,
  });
  const nothing = { room: [], line: "", says: "", cards: 0, jobs: 0, running: 0, projects: 0, machines: 0 };
  /** The copy of last time, in a window as wide as this one or not. */
  const copy = (wider = 0) => {
    hub();
    app.set({ stale: true, projectsCame: false, lastNeeds: 1, lastAbove: { width: window.innerWidth + wider, line: 44, asks: 231 } });
  };

  it("for the first time with shapes for the rows, and then with all of it at once", async () => {
    nobodySaid();
    app.set({ auth: "signed_in", ourSessions: false, status: null, projectsCame: false, projects: {} });
    await show();
    expect(all("h1, h2").map((h) => h.textContent)).toEqual(["My workspace", "Projects", "Machines"]);
    expect(slot("skeleton-region")).toHaveLength(2);
    expect(root!.textContent).not.toMatch(/up to date|Put a project/);
    const shapes = all('[data-part="lists"]')[0];
    // The status, then which files two machines changed, then the projects: with the last of them everything stands there.
    hub({ ...asking, jobs: [job(1)] });
    app.set({ projectsCame: false, projects: {} });
    await settle();
    expect(stands()).toEqual(nothing);
    allSaid();
    await settle();
    expect(stands()).toEqual(nothing);
    expect(slot("skeleton-region")).toHaveLength(2);
    app.set({ projects: { [NS]: [project("demo")] } });
    await settle();
    expect(stands()).toEqual({ ...nothing, says: HELD, cards: 1, jobs: 1, projects: 1, machines: 3 });
    expect(slot("skeleton-region")).toEqual([]);
    // It is a new box: no row glides from where a shape was.
    expect(all('[data-part="lists"]')[0]).not.toBe(shapes);
  });

  it("with the copy of last time keeps the room of the sentence and of what asked him until all of it is here", async () => {
    nobodySaid();
    copy();
    await show();
    const held = { ...nothing, room: ["231px"], line: "44px", projects: 1, machines: 3 };
    expect(stands()).toEqual(held);
    // How many there were is no word of today.
    expect(all("h2").map((h) => h.textContent)).toEqual(["Projects", "Machines"]);
    hub({ ...asking, jobs: [job(1)] });
    await settle();
    expect(stands()).toEqual(held);
    allSaid();
    await settle();
    const whole = { ...nothing, says: HELD, cards: 1, jobs: 1, projects: 1, machines: 3 };
    expect(stands()).toEqual(whole);
    // From then on nothing stands in for a thing: not when the connection breaks, and not when the screen is opened again.
    nobodySaid();
    app.set({ conn: { kind: "connecting" } as never });
    await settle();
    expect(stands()).toEqual({ ...whole, says: "" });
    render(null, root!);
    render(<Dashboard />, root!);
    expect(stands()).toEqual({ ...whole, says: "" });
  });

  it("keeps the room of as many jobs as last time, and says of them nothing, until all of it is here", async () => {
    nobodySaid();
    copy();
    app.set({ lastJobs: 2, lastAbove: null });
    await show();
    const held = { ...nothing, running: 1, projects: 1, machines: 3 };
    expect(stands()).toEqual(held);
    expect(slot("home-jobs-coming")[0]!.querySelectorAll(".size-11")).toHaveLength(2);
    expect(slot("running-room")[0]!.querySelector("h2 .invisible")!.textContent).toBe("Jobs");
    // The status has them, and one machine's files are still asked for: the room stays as it is.
    hub({ jobs: [job(1), job(2), job(3)] });
    app.set({ lastJobs: 0 });
    await settle();
    expect(stands()).toEqual(held);
    allSaid();
    await settle();
    expect(stands()).toEqual({ ...nothing, says: "Everything is up to date.", jobs: 3, projects: 1, machines: 3 });
    expect(all("h2").map((h) => h.textContent)).toEqual(["Running now", "Projects", "Machines"]);
  });

  it("keeps no room for a window of another width, nor where nothing asked him", async () => {
    nobodySaid();
    copy(1);
    await show();
    expect(stands()).toEqual({ ...nothing, projects: 1, machines: 3 });
    render(null, root!);
    app.set({ lastAbove: { width: window.innerWidth, line: 22, asks: 0 } });
    await show();
    expect(stands()).toEqual({ ...nothing, line: "22px", projects: 1, machines: 3 });
  });

  it("keeps none while the hub is away: what is known stands there, also when the hub is back", async () => {
    nobodySaid();
    copy();
    await show();
    app.set({ auth: "offline" });
    await settle();
    expect(stands()).toEqual({ ...nothing, projects: 1, machines: 3 });
    app.set({ auth: "signed_in" });
    await settle();
    expect(stands()).toEqual({ ...nothing, projects: 1, machines: 3 });
    hub(asking);
    await settle();
    expect(stands()).toEqual({ ...nothing, says: HELD, cards: 1, projects: 1, machines: 3 });
  });

  it.each(["first", "again"] as const)("shows what is there two seconds after the status at the latest, %s", async (start) => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    /** The page draws, and no time goes by. */
    const drawn = async () => {
      for (let i = 0; i < 12; i++) await new Promise((done) => setImmediate(done));
    };
    try {
      nobodySaid();
      if (start === "again") copy();
      else app.set({ auth: "signed_in", ourSessions: false, status: null, projectsCame: false, projects: {} });
      root = document.createElement("div");
      document.body.appendChild(root);
      render(<Dashboard />, root);
      await drawn();
      // The hub takes its time: the two seconds begin with what it says.
      await vi.advanceTimersByTimeAsync(D.webSlowAfterMs);
      await drawn();
      hub(asking);
      await drawn();
      await vi.advanceTimersByTimeAsync(D.webSlowAfterMs - 1);
      await drawn();
      expect(stands().cards).toBe(0);
      await vi.advanceTimersByTimeAsync(1);
      await drawn();
      expect(stands()).toEqual({ ...nothing, says: HELD, cards: 1, projects: 1, machines: 3 });
    } finally {
      vi.useRealTimers();
    }
  });

  it("waits for the download of a card", async () => {
    let comes = (): void => undefined;
    vi.spyOn(NeedsPanel, "preload").mockReturnValue(new Promise((done) => void (comes = done)));
    try {
      copy();
      await show();
      hub(asking);
      await settle();
      expect(stands()).toEqual({ ...nothing, room: ["231px"], line: "44px", projects: 1, machines: 3 });
      comes();
      await settle();
      expect(stands()).toEqual({ ...nothing, says: HELD, cards: 1, projects: 1, machines: 3 });
    } finally {
      vi.restoreAllMocks();
    }
  });

  it("waits for the card of a computer that asks to join", async () => {
    const join: JoinRequest = { requestId: "jrq_1", via: "account", state: "asks", name: "MacBook-Pro", os: "darwin", arch: "arm64", createdAt: NOW, expiresAt: NOW + 600_000 };
    copy();
    await show();
    hub({ joins: [join] });
    await settle();
    expect(stands()).toEqual({ ...nothing, room: ["231px"], line: "44px", projects: 1, machines: 3 });
    // What ui/App.tsx follows has its download.
    joins.set({ list: [join] });
    await settle();
    expect([stands().room, all('[data-part="needs"]')[0]?.textContent]).toEqual([[], expect.stringContaining("MacBook-Pro")]);
  });

  it("waits for the words of a card for values", async () => {
    let says = (): void => undefined;
    const values: ValuesView = { files: [{ spaceId: NS, root: "demo", name: ".env", names: ["TOKEN"], by: LAPTOP, at: 1, copies: [] }], yeses: [] };
    setFetch((url) => (url.startsWith("/v1/values") ? new Promise((done) => void (says = () => done(json(200, values)))) : Promise.resolve(apiError(404, "not_found"))));
    copy();
    await show();
    hub({ jobs: [job(1, { waits: "env" })] });
    await settle();
    expect(stands()).toEqual({ ...nothing, room: ["231px"], line: "44px", projects: 1, machines: 3 });
    says();
    await settle();
    expect([stands().room, stands().jobs, slot("values-ask").length]).toEqual([[], 1, 1]);
  });

  it("asks which files two machines changed as soon as the status is here, and not when the browser has nothing to do", async () => {
    vi.stubGlobal("requestIdleCallback", () => 1);
    vi.stubGlobal("cancelIdleCallback", () => undefined);
    try {
      nobodySaid();
      copy();
      root = document.createElement("div");
      document.body.appendChild(root);
      render(<WorkspaceShell screens={{ screenFor: () => null, warm: () => undefined }} />, root);
      await settle();
      expect(asked).toEqual([]);
      app.set({ stale: false });
      await settle();
      expect(asked).toEqual([`/v1/ns/${NS}/conflicts`]);
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("loads what the next taps need only once the first screen stands, and another screen has the hub's answer", async () => {
    vi.stubGlobal("requestIdleCallback", (run: () => void) => (run(), 1));
    vi.stubGlobal("cancelIdleCallback", () => undefined);
    const warm = vi.fn();
    let says = (): void => undefined;
    setFetch((url) => (url.endsWith("/conflicts") ? new Promise((done) => void (says = () => done(apiError(404, "not_found")))) : Promise.resolve(apiError(404, "not_found"))));
    try {
      nobodySaid();
      root = document.createElement("div");
      document.body.appendChild(root);
      const shell = <WorkspaceShell screens={{ screenFor: (r) => (r.parts.length > 0 ? null : <Dashboard />), warm }} />;
      app.set({ auth: "signed_in", ourSessions: false, status: null, projectsCame: false, projects: {} });
      render(shell, root);
      await settle();
      hub(asking);
      await settle();
      expect([slot("project-row").length, warm.mock.calls.length]).toEqual([0, 0]);
      says();
      await settle();
      expect([slot("project-row").length, warm.mock.calls.length]).toEqual([1, 1]);
      render(null, root);
      signedOut();
      location.hash = "#/machines";
      window.dispatchEvent(new Event("hashchange"));
      hub(asking);
      render(shell, root);
      await settle();
      expect(warm).toHaveBeenCalledTimes(2);
    } finally {
      location.hash = "";
      window.dispatchEvent(new Event("hashchange"));
      vi.unstubAllGlobals();
    }
  });

  it("keeps for the next start how much room the sentence and the cards have, while the hub is there", async () => {
    const heights: Record<string, number> = { "workspace-state": 44, "workspace-asks": 231 };
    vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockImplementation(function (this: HTMLElement) {
      return heights[this.dataset.slot ?? ""] ?? 0;
    });
    let changed = (): void => undefined;
    vi.stubGlobal(
      "ResizeObserver",
      class {
        constructor(done: () => void) {
          this.done = done;
        }
        done: () => void;
        observe(el: HTMLElement) {
          if (el.querySelector('[data-slot="moon-line"]')) changed = this.done;
        }
        disconnect() {
          if (changed === this.done) changed = () => undefined;
        }
      },
    );
    try {
      hub(asking);
      await show();
      changed();
      expect(app.get().lastAbove).toEqual({ width: window.innerWidth, line: 44, asks: 231 });
      // The connection breaks: the sentence goes, and that is nothing to keep.
      app.set({ conn: { kind: "connecting" } as never });
      await settle();
      heights["workspace-state"] = 22;
      changed();
      expect(app.get().lastAbove!.line).toBe(44);
      // The card is answered. While it fades out it takes no room any more.
      hub();
      await settle();
      changed();
      expect(app.get().lastAbove).toEqual({ width: window.innerWidth, line: 22, asks: 0 });
    } finally {
      vi.restoreAllMocks();
      vi.unstubAllGlobals();
    }
  });
});

describe("the projects", () => {
  const many = (n: number) => Array.from({ length: n }, (_, i) => project(`p${String(i).padStart(2, "0")}`, { lastActivityAt: NOW - i }));

  it("show the ones used last, eight on a phone and ten on a laptop, and then how many more there are", async () => {
    hub({}, [...many(11), project("gone", { state: "missing", lastActivityAt: NOW + 1 })].reverse());
    width(390);
    await show();
    expect(texts("project-row").map((t) => t.slice(0, 3))).toEqual(["p00", "p01", "p02", "p03", "p04", "p05", "p06", "p07"]);
    expect(slot("workspace-projects")[0]!.textContent).toContain("3 more projects");
    width(1280);
    await settle();
    expect(texts("project-row")).toHaveLength(10);
    const more = all('[data-slot="workspace-projects"] ul a[href="#/projects"]');
    expect(more.map((a) => a.textContent)).toEqual(["1 more project"]);
  });

  it("have no row for the linked folder itself, but for one that is a repository", async () => {
    hub({}, [project("", { kind: "workspace", name: "dev" }), project("demo")]);
    await show();
    expect(texts("project-row")).toHaveLength(1);
    hub({}, [project("", { name: "dev" })]);
    await settle();
    expect(texts("project-row")).toEqual(["All of devAll computers + gpu-box"]);
  });

  it("keep a place for a menu at the end of a row, and for rows of their own after the last one", async () => {
    root = document.createElement("div");
    document.body.appendChild(root);
    hub();
    const { status: s, projects } = app.get();
    const [views, machines] = [projectsOf(s, {}, projects), machinesOf(s)];
    const p = views.find((v) => v.root === "demo")!;
    render(<ProjectRow project={p} place="Only on MacBook Air" end={<button type="button">Menu</button>} />, root);
    expect(texts("project-row")).toEqual(["demoOnly on MacBook AirMenu"]);
    render(<Projects projects={views} machines={machines} loading={false} last={<li>1 private project</li>} />, root);
    expect(all("li").map((li) => li.textContent)).toEqual(["demoAll computers + gpu-box", "1 private project"]);
  });

  it("show the ones that a computer keeps: a closed one by its name and without a menu, the others as a number", async () => {
    hub({ devices: [mac({ keptHere: 1 }), pc(), box()] }, [project("demo", { lastActivityAt: closed.since - 1 }), project("old", { lastActivityAt: 1 })]);
    app.set({ kept: { [NS]: [closed] } });
    await show();
    expect(texts("project-row")).toEqual(["ml-trainingOnly on MacBook AirYour hub still has the old copy.", "demoAll computers + gpu-box", "oldAll computers + gpu-box"]);
    expect(texts("private-row")).toEqual(["1 private projectOnly on MacBook Air"]);
    expect(slot("project-row").map((li) => li.querySelector("button")?.getAttribute("aria-label") ?? null)).toEqual([null, "Actions for demo", "Actions for old"]);
    expect(slot("project-row")[0]!.querySelector("a")!.getAttribute("href")).toBe(`#/files/${NS}?path=ml-training`);
  });

  it("say what a computer said of a click that it has not finished, and offer no second one", async () => {
    const said = "A session is working in demo on gpu-box. Stop it first.";
    hub({}, [project("demo", { lastActivityAt: 2 }), project("old", { lastActivityAt: 1 })]);
    app.set({ keeping: { [`${NS}:demo`]: said } });
    await show();
    expect(texts("project-row")).toEqual([`demo${said}`, "oldAll computers + gpu-box"]);
    expect(slot("project-row").map((li) => li.querySelector("button")?.getAttribute("aria-label") ?? null)).toEqual([null, "Actions for old"]);
  });

  it("speak of the other copies under the way to keep one, where there are some", async () => {
    root = document.createElement("div");
    document.body.appendChild(root);
    const rows = (devices: Device[], servers?: string[]) => {
      const view = projectsOf(status(), {}, { [NS]: [{ ...project("demo"), servers } as Project] }).find((p) => p.root === "demo")!;
      render(<KeepRows project={view} machines={machinesOf(status({ devices, machine: power({ deviceId: SERVER }) }))}>{null}</KeepRows>, root!);
      return all("button").map((b) => b.textContent);
    };
    const able = { capabilities: ["keep_here"] };
    const copies = "The copies on your other machines stay there and stop syncing.";
    expect(rows([mac(able)])).toEqual(["Keep on MacBook Air only"]);
    expect(rows([mac(able), box()])).toEqual([`Keep on MacBook Air only${copies}`]);
    expect(rows([mac(able), box()], [])).toEqual(["Keep on MacBook Air only"]);
    expect(rows([mac(able), pc(able)])).toEqual([`Keep on one computer only${copies}`]);
    expect(rows([mac({ ...able, presence: "offline" }), box()])).toEqual(["Keep on MacBook Air onlyOff now"]);
  });
});

describe("the first day", () => {
  it("says what to do with an empty folder, and names it", async () => {
    hub({}, []);
    await show();
    expect(texts("no-project")).toEqual(["What you put into dev syncs by itself. A git repository in it shows here as a project.Open with any tool."]);
    // The same words stand there once.
    expect(root!.textContent!.match(/Open with any tool/g)).toHaveLength(1);
    expect(texts("workspace-state")).toEqual(["Everything is up to date."]);
  });

  it("asks for no project where a computer keeps some for itself", async () => {
    hub({ devices: [mac({ keptHere: 3 })] }, []);
    await show();
    expect(texts("no-project")).toEqual([]);
    expect(texts("private-row")).toEqual(["3 private projectsOnly on MacBook Air"]);
  });

  it("says that a computer is on its way until it has said hello, and later that it did not come", async () => {
    hub({ devices: [mac({ lastSeenAt: null, presence: "offline", fileSync: undefined })], machine: power({ provider: "none", state: "not_configured", deviceId: null }) }, []);
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      root = document.createElement("div");
      document.body.appendChild(root);
      render(<Dashboard />, root);
      await vi.waitFor(() => expect(texts("no-project")).toEqual(["MacBook Air is connecting. That takes a few seconds."]));
      expect(texts("workspace-state")).toEqual([""]);
      await vi.advanceTimersByTimeAsync(D.setupHelloWaitMs + 100);
      await vi.waitFor(() => expect(texts("no-project")).toEqual(["MacBook Air has not connected yet. The terminal there says what to do."]));
    } finally {
      vi.useRealTimers();
    }
  });
});

describe("the machines", () => {
  const word = (d: Device, machine: Parameters<typeof power>[0] = { deviceId: SERVER }) => machineWord(machinesOf(status({ devices: [d], machine: power(machine) })).find((m) => m.id === d.deviceId)!, NOW);

  it("say one word each", () => {
    expect(word(mac())).toBe("On");
    expect(word(mac({ presence: "sleeping" }))).toBe("Asleep");
    expect(word(mac({ presence: "offline" }))).toBe("Offline");
    expect(word(mac({ fileSync: { ...fine, state: "paused" } }))).toBe("Sync paused");
    expect(word(mac({ lastSeenAt: null, presence: "offline" }))).toBeNull();
    expect(word(box())).toBe("On");
    // The power of a server says that it runs, and its connection that it is not there.
    expect(word(box({ presence: "offline" }), { deviceId: SERVER, state: "ready" })).toBe("Offline");
    expect(word(box({ presence: "offline" }), { deviceId: SERVER, state: "stopped" })).toBe("Off");
    expect(word(box({ presence: "offline" }), { deviceId: SERVER, state: "starting" })).toBe("Starting");
    expect(word(box({ presence: "offline" }), { deviceId: SERVER, state: "failed" })).toBe("Did not start");
    expect(word(box({ presence: "offline", lastSeenAt: null }), { deviceId: SERVER, state: "offline" })).toBe("Not connected");
  });

  it("say of a server that no project has one only when the hub names the servers of its projects", async () => {
    hub();
    await show();
    expect(slot("machine-empty")).toEqual([]);
    hub({}, [project("demo", { servers: [] } as Partial<Project>)]);
    await settle();
    expect(texts("machine-empty")).toEqual(["No projects yet."]);
    expect(texts("project-place")).toEqual(["All computers"]);
  });
});

describe("what needs a yes", () => {
  const guard = (n: number): GuardConfirmation => ({ ...(guardExample as unknown as GuardConfirmation), confirmationId: `gdc_${n}`, namespace: NS, createdAt: n });
  const warning = (code: WarningCode, details: object = {}): Warning => ({ code, message: "", deviceId: LAPTOP, details: { spaceId: NS, path: "demo/.env", agent: "claude", ...details } }) as Warning;

  it("is all there, and never a number of what does not show", async () => {
    hub({ guards: [1, 2, 3, 4, 5].map(guard) });
    await show();
    expect(all('[data-slot="need-card"], [data-slot="guard-card"]').length).toBe(5);
    expect(all('a[href="#/needs"]')).toEqual([]);
    expect(all("h2")[0]!.textContent).toBe("Needs you · 5");
  });

  it("has no card about an agent's sign-in", async () => {
    hub({ warnings: [warning("multiple_credentials"), warning("agent_auth_failed")] });
    await show();
    expect(slot("needs-panel")).toEqual([]);
    hub({ warnings: [warning("multiple_credentials"), warning("settings_contains_secret")] });
    await settle();
    expect(all("h2")[0]!.textContent).toBe("Needs you · 1");
  });

  it("has both answers to a big delete that waits on a computer, to copy, and only the words when a server made it", async () => {
    await import("../src/ui/machines/JoinCard.tsx");
    const waits = (deviceId: string): Warning => ({ code: "change_not_used", message: "", deviceId, details: { reason: "deletes", line: "You deleted 812 files." } }) as Warning;
    hub({ warnings: [waits(PC)] });
    await show();
    expect(all('[data-slot="held-answers"] [data-slot="copy-line"]').map((l) => l.textContent!.replace(/\s+/g, " "))).toEqual([
      expect.stringMatching(/^Put the files back: on My PC.*lunafold sync reject$/),
      expect.stringMatching(/^Delete everywhere: on My PC.*lunafold sync confirm$/),
    ]);
    hub({ warnings: [waits(SERVER)] });
    await settle();
    expect(slot("held-answers")).toEqual([]);
    expect(root!.textContent).toContain("A big delete waits on gpu-box");
  });

  it("has the hub's question about storage beside the rest", async () => {
    hub({ guards: [guard(1)], storage: { kind: "do", usedBytes: 3e9, waiting: { bytes: 4.7e9, files: 41_200, for: "room", deviceId: LAPTOP } } as DeploymentStatus["storage"] });
    await show();
    expect([slot("needs-panel").length, slot("storage-card").length]).toEqual([1, 1]);
    // One heading over all of them: a screen reader goes from the title to it, and from it to each card.
    expect(all("h1, h2, h3").slice(0, 2).map((h) => [h.tagName, h.textContent])).toEqual([["H1", "My workspace"], ["H2", "Needs you · 2"]]);
  });
});

describe("the jobs", () => {
  const headings = () => all("h2").map((h) => h.textContent);
  const lines = () => slot("job-line").map((li) => `${li.getAttribute("aria-label")}: ${li.querySelector('[data-slot="job-now"]')!.textContent!.replace(/\s+/g, " ")}`);

  it("have their own lines under one heading, three at first and the rest in place", async () => {
    hub({ jobs: [job(1, { deviceId: PC, name: "python train.py", done: 12, total: 40 }), job(2, { waits: "data" }), job(3, { waits: "setup" }), job(4, { endedAt: NOW, failed: true })] });
    await show();
    // What runs is in sight, whatever stands before it.
    expect(lines()).toEqual(["job 4 on gpu-box: gpu-box · failed after 59 min", "job 3 on gpu-box: gpu-box · getting ready", "python train.py on My PC: My PC · 12 of 40 · 1 h"]);
    expect(headings()).toEqual(["Running now", "Projects", "Machines"]);
    const list = all('section[aria-labelledby="workspace-running"]');
    expect(list).toHaveLength(1);
    expect(list[0]!.querySelector("ul")!.getAttribute("aria-labelledby")).toBe("workspace-running");
    slot("jobs-rest")[0]!.click();
    await settle();
    expect(slot("job-line")).toHaveLength(4);
  });

  it("do not run now when they are over, and go with the day", async () => {
    hub({ jobs: [job(4, { endedAt: NOW, failed: true }), job(5, { endedAt: NOW })] });
    await show();
    expect(headings()).toEqual(["Jobs", "Projects", "Machines"]);
    // The hub still has them, and no heading stands over nothing.
    hub({ jobs: [job(5, { startedAt: NOW - 30 * 3_600_000, endedAt: NOW - 25 * 3_600_000 })] });
    await settle();
    expect([slot("running-now"), slot("home-jobs")]).toEqual([[], []]);
    hub({ jobs: [] });
    await settle();
    expect(slot("running-now")).toEqual([]);
  });

  it("lead from a yes that they need to its card, and to the page of the server where no card is", async () => {
    values = { files: [{ spaceId: NS, root: "demo", name: ".env", names: ["TOKEN"], by: LAPTOP, at: 1, copies: [] }], yeses: [] };
    hub({ jobs: [job(1, { waits: "env" })] });
    await show();
    /** Presses it, and says whether the browser would go to its address. */
    const goes = () => {
      const a = slot("job-line")[0]!.querySelector<HTMLAnchorElement>('[data-slot="job-now"] a')!;
      expect([a.textContent, a.getAttribute("href")]).toEqual(["waits for its values", `#/machines/${SERVER}`]);
      let went = false;
      const seen = (e: Event) => {
        went = !e.defaultPrevented;
        e.preventDefault();
      };
      window.addEventListener("click", seen);
      a.click();
      window.removeEventListener("click", seen);
      return went;
    };
    expect(goes()).toBe(false);
    expect(document.activeElement?.textContent).toBe("Give demo its 1 value?");
    // What a server that is not connected waits for nobody knows: it has no card.
    hub({ devices: [mac(), pc(), box({ presence: "offline" })], jobs: [job(1, { waits: "env" })] });
    await settle();
    expect(slot("values-ask").filter((c) => !c.closest("[data-leaving]"))).toEqual([]);
    expect(goes()).toBe(true);
  });
});

describe("the values that a job waits for", () => {
  const file = (root: string, ...names: string[]) => ({ spaceId: NS, root, name: ".env", names, by: LAPTOP, at: 1, copies: [] });
  const waits = (n: number, patch: object = {}) => job(n, { waits: "env", ...patch });
  const two = [project("demo"), project("api")];

  it("have one card for each project and server, with their names and one yes", async () => {
    values = { files: [file("demo", "DATABASE_URL", "TOKEN"), file("api", "KEY")], yeses: [] };
    // Two jobs of one project, one in a folder of it; another project; and a computer, which has the values itself.
    hub({ jobs: [waits(1), waits(2, { cwd: "demo/tests" }), waits(3, { cwd: "api" }), waits(4, { deviceId: PC })] }, two);
    await show();
    expect(texts("values-ask")).toEqual([
      expect.stringMatching(/^A job on gpu-box waits for the values in its \.env files ?Give api its 1 value\?\.env: KEY.*can read it\./),
      expect.stringMatching(/^2 jobs on gpu-box wait for the values in its \.env files ?Give demo its 2 values\?\.env: DATABASE_URL, TOKEN.*can read them\./),
    ]);
    expect(asked.filter((p) => p === "/v1/values")).toHaveLength(1);
    expect(all('[data-slot="values-yes"]')).toHaveLength(2);

    // From the line of a job to its card.
    const [first] = jobsOf(app.get().status).filter((j) => j.cwd === "demo/tests");
    expect(showValuesAsk(first!)).toBe(true);
    expect(document.activeElement?.textContent).toBe("Give demo its 2 values?");
  });

  /** The owner's yes for one project on the server, as the hub keeps it. */
  const yes = (root: string): ValuesView["yeses"][number] => {
    const statement = valuesYesText({ lunafold: "values-yes", v: 1, deploymentId: "dep_1", passkeyId: "psk_1", project: { spaceId: NS, root }, deviceId: SERVER, keys: [{ deviceId: SERVER, sealKey: KEY }], at: 1, nonce: "n" });
    return { yesId: `yes_${root}`, statement, clientDataJSON: "", authenticatorData: "", signature: "" };
  };
  const standing = () => slot("values-ask").filter((c) => !c.closest("[data-leaving]"));
  const QUIET = "A job on gpu-box waits for the values in its .env files";

  it("stay after the yes and say that they are on their way, until the job waits no more", async () => {
    values = { files: [file("demo", "TOKEN", "KEY"), file("api", "KEY")], yeses: [] };
    hub({ jobs: [waits(1), waits(2, { cwd: "api" })] }, two);
    await show();
    const give = slot("values-ask").find((c) => c.textContent!.includes("Give demo"))!.querySelector<HTMLButtonElement>('[data-slot="values-yes"]')!;
    values = { ...values, yeses: [yes("demo")] };
    give.focus();
    give.click();
    await settle();
    expect(gives).toEqual([[{ spaceId: NS, root: "demo" }, SERVER]]);
    expect(texts("values-ask")).toEqual([expect.stringContaining("Give api its 1 value?"), `${QUIET}demo gets its 2 valuesThe job starts when they are there.`]);
    // Its button went: the keyboard goes on at what the card says now.
    expect(all('[data-slot="values-yes"]')).toHaveLength(1);
    expect(document.activeElement?.textContent).toBe("demo gets its 2 values");
    // It has them, and the other job was stopped.
    hub({ jobs: [waits(1, { waits: undefined })] }, two);
    await settle();
    expect(standing()).toEqual([]);
    expect(document.activeElement?.tagName).toBe("H1");
    const before = asked.length;
    hub({ jobs: [] }, two);
    await settle();
    expect(asked.slice(before).filter((p) => p === "/v1/values")).toEqual([]);
  });

  it("say after a yes from anywhere which computer has to wake up first", async () => {
    values = { files: [file("demo", "TOKEN", "KEY"), file("api", "KEY")], yeses: [yes("demo"), yes("api")] };
    hub({ devices: [mac({ presence: "sleeping" }), pc(), box()], jobs: [waits(1), waits(2, { cwd: "api" }), waits(3, { cwd: "api" })] }, two);
    await show();
    expect(texts("values-ask")).toEqual([
      "2 jobs on gpu-box wait for the values in its .env filesapi gets its 1 valueIt comes when MacBook Air is awake. Then the jobs start.",
      `${QUIET}demo gets its 2 valuesThey come when MacBook Air is awake. Then the job starts.`,
    ]);
    expect(all('[data-slot="values-ask"] button')).toEqual([]);
    // It wakes up, and brings them: the page looks at once.
    const before = asked.length;
    hub({ jobs: [waits(1), waits(2, { cwd: "api" }), waits(3, { cwd: "api" })] }, two);
    await settle();
    expect(asked.slice(before)).toEqual(["/v1/values"]);
    expect(texts("values-ask")[1]).toBe(`${QUIET}demo gets its 2 valuesThe job starts when they are there.`);
  });

  it("say what the job waits for while the hub knows no name, and ask as soon as it knows some", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      hub({ jobs: [waits(1)] });
      root = document.createElement("div");
      document.body.appendChild(root);
      render(<Dashboard />, root);
      await vi.waitFor(() => expect(texts("values-ask")).toEqual(["A job on gpu-box waitsdemo waits for its .env valuesThey come from the computer that has the file, when it is on."]));
      expect(all('[data-slot="values-ask"] button')).toEqual([]);
      // The computer sends the names a moment after it woke up, and nothing tells the page.
      values = { files: [file("demo", "TOKEN")], yeses: [] };
      await vi.advanceTimersByTimeAsync(D.webStartReadEveryMs);
      await vi.waitFor(() => expect(texts("values-ask")[0]).toContain("Give demo its 1 value?"));
      // It goes on to look, each time later: he may say yes on his phone.
      const before = asked.length;
      await vi.advanceTimersByTimeAsync(60_000);
      expect(asked.slice(before).filter((p) => p === "/v1/values")).toHaveLength(4);
    } finally {
      vi.useRealTimers();
    }
  });

  it("stand only for a server that is connected, and only once the hub has said what they ask for", async () => {
    values = { files: [file("demo", "TOKEN")], yeses: [] };
    // Nothing can be sealed for one that has not sent its key yet.
    for (const about of [{ presence: "offline" }, { presence: "sleeping" }, { sealKey: undefined }] as const) {
      hub({ devices: [mac(), box(about)], jobs: [waits(1)] });
      await show();
      expect(slot("values-ask")).toEqual([]);
    }
    expect(asked.filter((p) => p === "/v1/values")).toEqual([]);

    let says = (): void => undefined;
    setFetch((url) => (url.startsWith("/v1/values") ? new Promise((done) => void (says = () => done(json(200, values)))) : Promise.resolve(apiError(404, "not_found"))));
    hub({ jobs: [waits(1)] });
    await settle();
    expect(slot("values-ask")).toEqual([]);
    says();
    await settle();
    expect(texts("values-ask")[0]).toContain("Give demo its 1 value?");
    // A job of another project joins: its card waits for its words, and the first one stands.
    hub({ jobs: [waits(1), waits(2, { cwd: "api" })] }, two);
    await settle();
    expect(slot("values-ask")).toHaveLength(1);
    values = { files: [...values.files, file("api", "KEY")], yeses: [] };
    says();
    await settle();
    expect(slot("values-ask")).toHaveLength(2);
  });

  it("say when they could not be asked for, with a way to ask again", async () => {
    let broken = true;
    setFetch(async (url) => (url.startsWith("/v1/values") ? (broken ? apiError(500, "internal") : json(200, { files: [file("demo", "TOKEN")], yeses: [] })) : apiError(404, "not_found")));
    hub({ jobs: [waits(1)] });
    await show();
    expect(texts("values-ask")[0]).toContain("demo");
    broken = false;
    all('[data-slot="values-ask"] button').find((b) => b.textContent === "Try again")!.click();
    await settle();
    expect(texts("values-ask")[0]).toContain("Give demo its 1 value?");
  });
});
