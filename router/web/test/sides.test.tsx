// @vitest-environment happy-dom
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import project from "../../../contracts/examples/stream/ProjectsChangedMsg.json";
import type { DeploymentStatus, MeResponse, Project } from "../src/contract.ts";
import { setFetch } from "../src/api/http.ts";
import { app, onViewerMessage, OUR_SESSIONS_KEY, refreshStatus, showLastLook, signedIn, signedOut } from "../src/state/app.ts";
import { projectsOf } from "../src/state/projects.ts";
import { lastLook, readLastLook } from "../src/state/remember.ts";
import { App, startOurs } from "../src/ui/App.tsx";
import { projectsKnown } from "../src/ui/projects/known.ts";
import { json } from "./helpers/fakeRouter.ts";
import { byId, NS, SERVER, session, status } from "./helpers/hub.ts";
import { render } from "./helpers/render.ts";
import { flush } from "./helpers/timers.ts";

// The page has two sides (contracts/DECISIONS.md D-1060, D-1061): the workspace, and the page with sessions of our own where
// the hub's status says `agentSessions`. Which one it is, what each asks the hub for, and that it turns in place.

const { installed } = vi.hoisted(() => ({ installed: [] as unknown[] }));
vi.mock("../src/ui/shell/AppShell.tsx", () => ({ AppShell: () => <div data-slot="with-sessions" /> }));
vi.mock("../src/ui/shell/WorkspaceShell.tsx", () => ({ WorkspaceShell: () => <div data-slot="workspace" /> }));
vi.mock("../src/ui/shell/screens.tsx", () => ({ preloadFor: () => undefined }));
vi.mock("../src/state/ours.ts", () => ({ installOurs: (last: unknown) => void installed.push(last) }));

const me = { passkeyId: "psk_1", webSession: { webSessionId: "wss_1", createdAt: 1, lastUsedAt: 1, expiresAt: Date.now() + 86_400_000, passkeyId: "psk_1", userAgent: "UA", current: true } } as MeResponse;
const withSessions = (patch: Partial<DeploymentStatus> = {}) => status({ agentSessions: true, ...patch });
const without = (patch: Partial<DeploymentStatus> = {}): DeploymentStatus => {
  const { agentSessions: _, ...rest } = status(patch);
  return rest;
};
const said = (msg: Record<string, unknown>) => onViewerMessage({ v: 1, ts: 1, ...msg } as never);
const statusSays = (s: DeploymentStatus) => said({ type: "status.changed", status: s });

let asked: string[] = [];
/** The page asks a hub that gives this status, and refuses the sessions where it has none. */
function hub(s: DeploymentStatus): void {
  setFetch(async (url) => {
    asked.push(url.split("?")[0]!);
    if (url.startsWith("/v1/sessions")) return s.agentSessions ? json(200, { sessions: [session({ sessionId: "a" })], nextCursor: null }) : json(403, { error: { code: "forbidden", message: "", details: { reason: "sessions_off" } } });
    if (url.startsWith("/v1/status")) return json(200, s);
    return json(404, { error: { code: "not_found", message: "" } });
  });
}
async function settle(): Promise<void> {
  for (let i = 0; i < 10; i++) await flush();
}
const lists = () => asked.filter((p) => p === "/v1/status" || p === "/v1/sessions").sort();

beforeEach(() => {
  asked = [];
  localStorage.clear();
  app.set({ ourSessions: false });
});
afterEach(() => {
  signedOut();
  app.set({ auth: "unknown", ourSessions: false });
});

describe("the side of the page", () => {
  const startsWith = async (kept: string | null) => {
    vi.resetModules();
    if (kept !== null) localStorage.setItem(OUR_SESSIONS_KEY, kept);
    return (await import("../src/state/app.ts")).app.get().ourSessions;
  };

  it("is known before anything is drawn: what the last status said, and the workspace in a browser that knows nothing", async () => {
    expect(await startsWith(null)).toBe(false);
    expect(await startsWith("on")).toBe(true);
    expect(await startsWith("something else")).toBe(false);
  });

  it("is kept with every status, and one that says nothing of sessions is the workspace", async () => {
    statusSays(withSessions());
    expect([app.get().ourSessions, localStorage.getItem(OUR_SESSIONS_KEY)]).toEqual([true, "on"]);
    statusSays(without());
    expect([app.get().ourSessions, localStorage.getItem(OUR_SESSIONS_KEY)]).toEqual([false, null]);
    hub(withSessions());
    await refreshStatus();
    expect([app.get().ourSessions, localStorage.getItem(OUR_SESSIONS_KEY)]).toEqual([true, "on"]);
  });

  it("works in a browser without storage", () => {
    vi.stubGlobal("localStorage", {
      getItem: () => {
        throw new Error("no storage");
      },
      setItem: () => {
        throw new Error("no storage");
      },
      removeItem: () => {
        throw new Error("no storage");
      },
    });
    statusSays(withSessions());
    expect(app.get().ourSessions).toBe(true);
    vi.unstubAllGlobals();
  });
});

describe("the page without sessions of our own", () => {
  it("asks the hub for its status and never for sessions", async () => {
    hub(without());
    signedIn(me);
    await settle();
    expect(lists()).toEqual(["/v1/status"]);
    expect(app.get()).toMatchObject({ ourSessions: false, sessionsLoaded: true });
    expect(app.get().sessions).toEqual({});
  });

  it("keeps no session that the live connection sends", () => {
    statusSays(without());
    said({ type: "sessions.changed", sessions: [session({ sessionId: "a" })], removed: [] });
    said({ type: "session.changed", session: session({ sessionId: "b" }) });
    expect(app.get().sessions).toEqual({});
    expect(app.get().projectsCame).toBe(true);
  });

  it("shows the copy of last time without its sessions, and is fresh with the hub's status", () => {
    app.set({ auth: "signed_in", me, sessionsLoaded: true, status: withSessions(), sessions: byId(session({ sessionId: "a" })) });
    const last = readLastLook(lastLook(app.get(), 0, {}))!;
    expect(Object.keys(last.sessions)).toEqual(["a"]);
    signedOut();
    showLastLook(last);
    expect(app.get()).toMatchObject({ stale: true, sessionsLoaded: true });
    expect(app.get().sessions).toEqual({});
    hub(without());
    signedIn(me);
    expect(app.get().stale).toBe(true);
    // No session is on its way: nobody waits for the live connection to say so.
    statusSays(without());
    expect(app.get().stale).toBe(false);
  });

  it("knows its projects once the list of each linked folder is here, or the hub has sent all it has", () => {
    const two = without({ spaces: [{ ...status().spaces[0]!, spaceId: NS }, { ...status().spaces[0]!, spaceId: "spc_2" }] });
    const at = (more: Partial<ReturnType<typeof app.get>>) => projectsKnown({ ...app.get(), ourSessions: false, status: two, projects: {}, projectsCame: false, ...more });
    expect(at({ status: null })).toBe(false);
    expect(at({})).toBe(false);
    expect(at({ projects: { [NS]: [] } })).toBe(false);
    expect(at({ projects: { [NS]: [], spc_2: [] } })).toBe(true);
    expect(at({ projectsCame: true })).toBe(true);
    // With sessions of our own it is as before: only a session that names its project makes the page wait.
    expect(at({ ourSessions: true })).toBe(true);
  });
});

describe("the servers of a project", () => {
  const { servers: _, ...given } = project.projects[0] as unknown as Project; // the example names them
  const of = (p: Project) => projectsOf({ spaces: [{ ...status().spaces[0]!, spaceId: p.spaceId }] }, {}, { [p.spaceId]: [p] })[0]!.servers;

  it("are the ones that the hub names, and unknown where it names none", () => {
    expect(of(given as Project)).toBeNull();
    expect(of({ ...given, servers: [SERVER] } as Project)).toEqual([SERVER]);
    expect(of({ ...given, servers: [] } as Project)).toEqual([]);
  });

  it("are in the copy of last time", () => {
    const copy = (p: Project) => {
      app.set({ auth: "signed_in", me, stale: false, sessionsLoaded: true, status: without(), projects: { [p.spaceId]: [p] } });
      return readLastLook(lastLook(app.get(), 0, {}))!.projects[p.spaceId]![0]!;
    };
    expect(of(copy({ ...given, servers: [SERVER] } as Project))).toEqual([SERVER]);
    expect("servers" in copy(given as Project)).toBe(false);
  });
});

describe("the root of the page", () => {
  let root: HTMLElement;
  const shows = () => [...root.querySelectorAll("[data-slot=workspace], [data-slot=with-sessions]")].map((n) => (n as HTMLElement).dataset.slot);
  // The first download of a part takes as long as the computer is busy: it is there before a test counts on it.
  beforeAll(async () => void (await import("../src/ui/shell/parts/ours.ts")));
  beforeEach(() => {
    root = document.createElement("div");
    document.body.append(root);
    hub(without());
  });
  afterEach(() => {
    render(null, root);
    root.remove();
  });

  it("draws the workspace, and turns to the other side in place when a status says so, and back", async () => {
    app.set({ auth: "signed_in", me });
    render(<App setup={null} />, root);
    await settle();
    expect(shows()).toEqual(["workspace"]);
    expect(installed).toEqual([]);
    statusSays(withSessions());
    await settle();
    expect(shows()).toEqual(["with-sessions"]);
    // What that side starts with has run, once, however often the page turns.
    expect(installed).toHaveLength(1);
    app.set({ sessions: byId(session({ sessionId: "a" })), newSession: {} as never });
    statusSays(without());
    await settle();
    expect(shows()).toEqual(["workspace"]);
    expect(app.get()).toMatchObject({ newSession: null, sessionsLoaded: true });
    expect(app.get().sessions).toEqual({});
    statusSays(withSessions());
    await settle();
    expect(shows()).toEqual(["with-sessions"]);
    expect(installed).toHaveLength(1);
  });

  it("asks for the sessions when the status that it asked for says that there are some", async () => {
    hub(withSessions());
    signedIn(me);
    await settle();
    expect(lists()).toEqual(["/v1/sessions", "/v1/status"]);
    expect(Object.keys(app.get().sessions)).toEqual(["a"]);
    expect(app.get().sessionsLoaded).toBe(true);
  });

  it("draws the side with sessions at once where the browser knows it from last time", async () => {
    app.set({ auth: "signed_in", me, ourSessions: true });
    await startOurs(null, { parts: [], query: new URLSearchParams() }, false);
    render(<App setup={null} />, root);
    expect(shows()).toEqual(["with-sessions"]);
  });
});
