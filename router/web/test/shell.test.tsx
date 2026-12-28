// @vitest-environment happy-dom
import { flushSync } from "react-dom";
import { afterEach, describe, expect, it, vi } from "vitest";
import statusExample from "../../../contracts/examples/files-api/DeploymentStatus.json";
import spacesExample from "../../../contracts/examples/files-api/SpacesResponse.json";
import detailExample from "../../../contracts/examples/stream/SessionDetail.json";
import type { DeploymentStatus, SessionSummary, Space } from "../src/contract.ts";
import { app } from "../src/state/app.ts";
import { AppSidebar } from "../src/ui/shell/AppSidebar.tsx";
import { ScreenBoundary } from "../src/ui/shell/ScreenBoundary.tsx";
import { render } from "./helpers/render.ts";
import { flush } from "./helpers/timers.ts";

// Parts of the app shell that hold without a browser's layout.

let root: HTMLElement | null = null;
afterEach(() => {
  if (root) render(null, root);
  root?.remove();
  root = null;
  app.set({ sessions: {}, sessionsLoaded: false, status: null });
  vi.restoreAllMocks();
});

function mount(): HTMLElement {
  root = document.createElement("div");
  document.body.appendChild(root);
  return root;
}

async function settle(): Promise<void> {
  for (let i = 0; i < 10; i++) await flush();
}

function Broken(): never {
  throw new Error("a screen that cannot render");
}

describe("ScreenBoundary", () => {
  it("keeps an error thrown while a screen renders inside that screen, and shows the next route's screen", () => {
    // React reports the caught error on the console.
    vi.spyOn(console, "error").mockImplementation(() => undefined);
    const el = mount();
    const shell = (key: string, screen: React.ReactNode) => (
      <>
        <nav>tabs</nav>
        <ScreenBoundary resetKey={key}>{screen}</ScreenBoundary>
      </>
    );
    render(shell("#/status", <Broken />), el);
    expect(el.querySelector("nav")!.textContent).toBe("tabs");
    expect(el.querySelector('[role="alert"]')!.textContent).toContain("This screen failed to show.");
    expect([...el.querySelectorAll("button")].map((b) => b.textContent)).toEqual(["Reload"]);
    // The same route stays failed; another route gets its screen.
    render(shell("#/status", <p>status</p>), el);
    expect(el.querySelector('[role="alert"]')).not.toBeNull();
    render(shell("#/files", <p>files</p>), el);
    expect(el.querySelector('[role="alert"]')).toBeNull();
    expect(el.querySelector("p")!.textContent).toBe("files");
  });
});

describe("ScreenBoundary for a part of the page", () => {
  it("shows what stands in for the failed part, tells its owner, and shows the part again on retry", () => {
    vi.spyOn(console, "error").mockImplementation(() => undefined);
    const el = mount();
    const failures: string[] = [];
    let works = false;
    function Part() {
      if (!works) throw new Error("a part that cannot render");
      return <p>the part</p>;
    }
    const page = (
      <>
        <h1>the page</h1>
        <ScreenBoundary resetKey="" onError={(e) => failures.push((e as Error).message)} fallback={(retry) => <button onClick={retry}>Try again</button>}>
          <Part />
        </ScreenBoundary>
      </>
    );
    render(page, el);
    expect(el.querySelector("h1")!.textContent).toBe("the page");
    expect(el.querySelector("p")).toBeNull();
    expect(failures).toEqual(["a part that cannot render"]);
    // Still broken: the stand-in stays, and the owner hears of the new failure.
    flushSync(() => el.querySelector("button")!.click());
    expect(el.querySelector("p")).toBeNull();
    expect(failures).toHaveLength(2);
    works = true;
    flushSync(() => el.querySelector("button")!.click());
    expect(el.querySelector("p")!.textContent).toBe("the part");
    expect(el.querySelector("button")).toBeNull();
  });

  it("can stand in with nothing, and gives a failed full screen a link out", () => {
    vi.spyOn(console, "error").mockImplementation(() => undefined);
    const el = mount();
    render(
      <>
        <ScreenBoundary resetKey="" fallback={null}>
          <Broken />
        </ScreenBoundary>
        <ScreenBoundary resetKey="" homeHref="#/">
          <Broken />
        </ScreenBoundary>
      </>,
      el,
    );
    expect(el.querySelectorAll('[role="alert"]')).toHaveLength(1);
    expect([...el.querySelectorAll('[role="alert"] a')].map((a) => [a.textContent, a.getAttribute("href")])).toEqual([["Home", "#/"]]);
  });
});

describe("AppSidebar", () => {
  const spaces = spacesExample.spaces as unknown as Space[];
  const base = detailExample as unknown as SessionSummary;
  const session = (sessionId: string, patch: Partial<SessionSummary>): SessionSummary => ({ ...base, sessionId, pendingInputs: 0, state: "idle", ...patch });

  it("lists what goes on under its project in its linked folder, with the open session, and marks that one and what waits", async () => {
    const [first, second] = spaces;
    app.set({
      status: { ...statusExample, spaces, warnings: [{ code: "auth_failures_high", message: "", details: null, deviceId: null }] } as unknown as DeploymentStatus,
      sessionsLoaded: true,
      sessions: {
        a: session("a", { title: "Older", spaceId: first!.spaceId, lastActivityAt: 100 }),
        b: session("b", { title: "Newer", spaceId: first!.spaceId, lastActivityAt: 200, pendingInputs: 2, state: "awaiting_permission" }),
        c: session("c", { title: "Hidden", spaceId: first!.spaceId, lastActivityAt: 300, archived: true, state: "running" }),
        // Done, and not the open one: Home and its project's page have it.
        e: session("e", { title: "Done long ago", spaceId: first!.spaceId, lastActivityAt: 90 }),
        f: session("f", { title: "In another project", spaceId: first!.spaceId, cwd: "shop", lastActivityAt: 80, state: "paused", pausedReason: "laptop_away" }),
        d: session("d", { title: "Elsewhere", spaceId: "spc_00000000000000000000000000", lastActivityAt: 50, state: "running" }),
      },
    });
    const el = mount();
    render(<AppSidebar tab="home" sessionId="a" collapsed={false} onNewSession={() => undefined} onSearch={() => undefined} />, el);
    await settle();
    const workspace = el.querySelector('[data-slot="sidebar-workspace"]')!;
    expect(workspace.querySelector('[data-slot="sidebar-group-label"]')!.textContent).toBe("My workspace");
    const groups = [...workspace.querySelectorAll('[data-slot="sidebar-folder"]')].map((g) => ({
      name: g.querySelector('[data-slot="sidebar-folder-name"]')!.textContent,
      rows: [...g.querySelectorAll('[data-slot="sidebar-session"], [data-slot="sidebar-project"]')].map((a) => `${a.getAttribute("data-slot") === "sidebar-project" ? "" : "- "}${a.querySelector("bdi")!.textContent}`),
    }));
    // Each project with its sessions under it, the newest first.
    expect(groups).toEqual([
      { name: first!.name, rows: ["lunafold", "- Newer", "- Older", "shop", "- In another project"] },
      { name: second!.name, rows: [] },
      // A session of a folder the status does not list still shows.
      { name: "Other projects", rows: ["lunafold", "- Elsewhere"] },
    ]);
    const link = (title: string) => [...el.querySelectorAll('[data-slot="sidebar-session"]')].find((a) => a.textContent!.includes(title))!;
    expect(link("Older").getAttribute("aria-current")).toBe("page");
    expect(link("Older").getAttribute("href")).toBe("#/s/a");
    expect(link("Newer").getAttribute("aria-current")).toBeNull();
    expect(link("Newer").textContent).toContain("Needs you");
    expect(link("Older").textContent).toContain("Done");
    expect(link("In another").textContent).toContain("Waiting");
    expect(link("Elsewhere").textContent).toContain("Working");
    // The app's places, with what waits counted for a screen reader too.
    const places = [...el.querySelectorAll('nav[aria-label="Main"] a')].map((a) => [a.getAttribute("aria-label") ?? a.textContent, a.getAttribute("href"), a.getAttribute("aria-current")]);
    expect(places.map((p) => p[1])).toEqual(["#/", "#/projects", "#/machines"]);
    // The one session, and the hub's one warning.
    expect(places[0]).toEqual(["Home, 2 need you", "#/", "page"]);
    expect(places[1]).toEqual(["Projects", "#/projects", null]);
  });
});
