// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import folder from "../../../contracts/examples/files-api/EntriesPage.folder.json";
import type { Project, Warning } from "../src/contract.ts";
import { setFetch } from "../src/api/http.ts";
import { app, signedOut } from "../src/state/app.ts";
import { SetupScreen } from "../src/ui/auth/SetupScreen.tsx";
import { FilesScreen } from "../src/ui/files/FilesScreen.tsx";
import { HubPage } from "../src/ui/machines/HubPage.tsx";
import { MachinePage } from "../src/ui/machines/MachinePage.tsx";
import { MachinesScreen } from "../src/ui/machines/MachinesScreen.tsx";
import { SettingsScreen } from "../src/ui/more/SettingsScreen.tsx";
import { AllProjects, NoProject } from "../src/ui/projects/AllProjects.tsx";
import { apiError, json } from "./helpers/fakeRouter.ts";
import { device, LAPTOP, NS, SERVER, serverDevice, status } from "./helpers/hub.ts";
import { render, typeInto } from "./helpers/render.ts";
import { flush } from "./helpers/timers.ts";

// The other screens of the page without sessions of our own (contracts/DECISIONS.md D-1060): projects, a project's page, the
// machines, the hub, Settings and the setup link. e2e/ways.spec.ts has them in a browser.

const NOW = Date.now();
const project = (n: number, root: string, patch: Partial<Project> = {}): Project =>
  ({ projectId: `prj_0${n}`, spaceId: NS, root, kind: root === "" ? "workspace" : "repository", name: root.split("/").at(-1) || "dev", mainProjectId: null, parentProjectId: null, state: "present", lastActivityAt: NOW - n * 1000, ...patch }) as Project;
const hub = status({ spaces: [{ ...status().spaces[0]!, spaceId: NS, name: "dev", trackedFiles: 12, totalBytes: 2048 }] });

let root: HTMLElement;
beforeEach(() => {
  setFetch(async (url) => (url.startsWith("/v1/status") ? json(200, hub) : url.includes("/entries") ? json(200, { ...folder, nextCursor: null }) : apiError(404, "not_found")));
  app.set({ ourSessions: false, status: hub, sessionsLoaded: true, projectsCame: true });
  root = document.createElement("div");
  document.body.append(root);
});
afterEach(() => {
  render(null, root);
  root.remove();
  signedOut();
  vi.restoreAllMocks();
  app.set({ auth: "unknown", ourSessions: true, status: null, sessionsLoaded: false, projects: {}, toasts: [] });
});

const settle = async () => {
  for (let i = 0; i < 12; i++) await flush();
};
const show = (node: React.ReactNode): HTMLElement => (render(node, root), root);
const texts = (selector: string) => [...root.querySelectorAll(selector)].map((x) => x.textContent!.replace(/\u00a0/g, " "));
const load = (projects: Project[], warnings: Warning[] = []) => app.set({ status: { ...hub, warnings }, projects: { [NS]: projects } });
const noSessions = () => expect(root.textContent).not.toMatch(/\bsessions?\b|\brepl(y|ies)\b|\bHome\b/i);

describe("Projects", () => {
  it("has every project by its name, the ones used last first, and the linked folder itself last", () => {
    load([project(3, "old/notes"), project(1, "shop"), project(2, "gone", { state: "missing" } as never), project(4, "")]);
    show(<AllProjects />);
    expect(texts('[data-slot="project-row"] a')).toEqual(["shop", "notes"]);
    expect(texts('[data-slot="space-row"] a')).toEqual(["All of dev"]);
    expect(texts('[data-slot="space-row"] [data-slot="project-place"]')[0]).toMatch(/^12 files/);
    expect(root.querySelector('[data-slot="project-row"] a')!.getAttribute("href")).toBe("#/p/prj_01");
    expect(root.querySelector('[data-slot="back-link"]')!.getAttribute("href")).toBe("#/");
    noSessions();
  });

  it("finds a project by its name, and says when there is none", () => {
    load([project(1, "shop"), project(2, "notes")]);
    show(<AllProjects />);
    const type = (text: string) => {
      typeInto(root.querySelector("input")!, text);
      render(<AllProjects />, root);
    };
    type("no");
    expect(texts('[data-slot="project-row"] a')).toEqual(["notes"]);
    expect(texts('[role="status"]')).toContain("1 project found");
    type("nothing like it");
    expect(texts('[data-slot="project-row"] a')).toEqual([]);
    type("");
    expect(texts('[data-slot="project-row"] a')).toEqual(["shop", "notes"]);
  });

  it("says where the first project goes, and says so only once the hub's list is here", () => {
    app.set({ projectsCame: false, projects: {} });
    show(<AllProjects />);
    expect(root.textContent).not.toContain("No projects yet.");
    render(null, root);
    load([project(4, "")]);
    show(<AllProjects />);
    expect(root.textContent).toContain("No projects yet.");
    expect(root.textContent).toContain("What you put into dev syncs by itself. A git repository in it shows here as a project. Open with any tool.");
    expect(texts('[data-slot="space-row"] a')).toEqual(["All of dev"]);
    noSessions();
  });

  it("says of an address that no project has any more that it is gone", () => {
    load([project(1, "shop")]);
    show(<NoProject id="prj_old" root="" />);
    expect(texts("h1")).toEqual(["Project"]);
    expect(root.textContent).toContain("This project is gone.");
  });
});

describe("a project's page", () => {
  it("is its folder, with what is said of it and a way to rename it, and without tabs", async () => {
    load([project(1, "shop"), project(2, "notes")], [{ code: "gitdir_outside_space", message: "", details: { spaceId: NS, path: "shop/.git" }, deviceId: SERVER } as unknown as Warning]);
    show(<FilesScreen ns={NS} dir="shop" />);
    await settle();
    expect(texts("h1")).toEqual(["shop"]);
    expect(root.querySelector('[role="tablist"], [data-slot="project-tabs"]')).toBeNull();
    expect(root.querySelector('[data-slot="notices"], [data-slot="notice"]')).not.toBeNull();
    const menu = root.querySelector<HTMLElement>('button[aria-label="Folder actions"]')!;
    menu.click();
    await vi.waitFor(() => expect(document.body.textContent).toContain("Rename"), 5000);
    // A folder in it is no project: it has neither.
    render(<FilesScreen key="in" ns={NS} dir="shop/src" />, root);
    await settle();
    expect(texts("h1")).toEqual(["src"]);
    expect(root.querySelector('[data-slot="notices"], [data-slot="notice"]')).toBeNull();
  });
});

describe("Machines", () => {
  const machines = (servers?: string[]) => {
    load([project(1, "shop", servers ? ({ servers } as never) : {})]);
    app.set((s) => ({ status: { ...s.status!, devices: [device(), serverDevice({ lastSeenAt: NOW, fileSync: { reportedAt: NOW, state: "in_sync", up: 0, down: 0 } })] } }));
  };

  it("lists them without daily limits, and says nothing of sessions", () => {
    machines();
    show(<MachinesScreen />);
    expect(texts('[data-slot="machine-row"]').length).toBeGreaterThanOrEqual(2);
    expect(root.querySelector('[data-slot="limits-row"], [data-slot="no-server"]')).toBeNull();
    noSessions();
  });

  it("a server without a project says so in the list and on its page, once the hub names the servers of a project", () => {
    const words = "No projects yet.";
    const said = () => {
      render(<MachinesScreen />, root);
      const list = root.textContent!.split(words).length - 1;
      render(<MachinePage id={SERVER} />, root);
      return [list, root.textContent!.split(words).length - 1];
    };
    machines();
    expect(said()).toEqual([0, 0]);
    machines([LAPTOP]);
    expect(said()).toEqual([1, 1]);
    machines([SERVER]);
    expect(said()).toEqual([0, 0]);
  });

  it("a machine's page has no sessions and no agents, and a server says what its removal does", async () => {
    machines();
    for (const id of [LAPTOP, SERVER]) {
      render(<MachinePage key={id} id={id} />, root);
      expect(texts("h1")).toHaveLength(1);
      expect(texts("h2").join(" ")).not.toMatch(/Sessions|Agents/);
      noSessions();
    }
    [...root.querySelectorAll("button")].find((b) => b.textContent === "Remove this server")!.click();
    await settle();
    const question = document.querySelector('[role="alertdialog"]')!;
    expect(question.textContent!.replace(/\u00a0/g, " ")).toContain("It is signed out at once. A job that runs there stops. Its files stay on it. To use it again, add it again.");
  });

  it("the hub's page asks nothing about replies", () => {
    machines();
    show(<HubPage />);
    expect(root.textContent).not.toMatch(/Wait for an answer|Longest reply/);
    noSessions();
  });
});

describe("Settings", () => {
  it("is the sign-in, the theme, the hub and the way out", async () => {
    show(<SettingsScreen />);
    await settle();
    expect(texts("h1")).toEqual(["Settings"]);
    expect([...root.querySelectorAll("a")].map((a) => a.getAttribute("href")).filter((h) => h !== "#/")).toEqual(["#/settings/passkeys", "#/settings/browsers", "#/settings/file-apps", "#/machines/hub"]);
    expect(root.textContent).not.toMatch(/New sessions|Agents|Notifications/);
    noSessions();
  });
});

describe("the setup link", () => {
  const agent = (ua: string) => vi.spyOn(navigator, "userAgent", "get").mockReturnValue(ua);
  const open = () => {
    vi.stubGlobal("PublicKeyCredential", class {});
    show(<SetupScreen link={{ code: "ABCD-EFGH", malformed: false }} />);
    vi.unstubAllGlobals();
  };

  it("speaks of this computer, and of the phone in one line", () => {
    agent("Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/140.0");
    open();
    expect(root.textContent).toContain("Create a passkey on this computer.");
    expect(texts("button")).toEqual(["Use Windows Hello"]);
    expect(root.textContent).toContain("A security key or your phone works too");
  });

  it("offers the sign-in first where the hub has a passkey already", () => {
    agent("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Chrome/140.0");
    vi.stubGlobal("PublicKeyCredential", class {});
    show(<SetupScreen link={{ code: "ABCD-EFGH", malformed: false, hasPasskey: true }} />);
    vi.unstubAllGlobals();
    expect(texts("h1")).toEqual(["Lunafold"]);
    expect(root.textContent).toContain("Sign in with your passkey, or make one for this browser.");
    expect(texts("button")).toEqual(["Sign in with Touch ID", "Make a passkey for this browser"]);
  });

  it("speaks of the device on a phone that opened the link", () => {
    agent("Mozilla/5.0 (iPhone; CPU iPhone OS 26_0 like Mac OS X) Safari/604.1");
    open();
    expect(root.textContent).toContain("Create a passkey on this device.");
    expect(root.textContent).not.toContain("your phone");
  });
});
