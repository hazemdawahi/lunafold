// @vitest-environment happy-dom
import { flushSync } from "react-dom";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Project, SessionSummary, Warning } from "../src/contract.ts";
import { setFetch } from "../src/api/http.ts";
import { app, onViewerMessage, signedOut } from "../src/state/app.ts";
import { projectsOf } from "../src/state/projects.ts";
import { bestFirst, find, fits, rowValue } from "../src/ui/projects/find.ts";
import { inOrder, shortList } from "../src/ui/projects/nowWords.ts";
import { projectLine } from "../src/ui/projects/projectLine.ts";
import { ProjectScreen } from "../src/ui/projects/ProjectScreen.tsx";
import { ProjectsScreen } from "../src/ui/projects/ProjectsScreen.tsx";
import { useRoute } from "../src/ui/router.ts";
import { apiError, json } from "./helpers/fakeRouter.ts";
import { byId, NS, session, status } from "./helpers/hub.ts";
import { render, typeInto } from "./helpers/render.ts";
import { flush } from "./helpers/timers.ts";

// Projects and a project's page (src/ui/projects): the order of what is in them, what the search finds, and what they
// say when something is missing. e2e/projects.spec.ts has them in a browser.

const DAY = 86_400_000;
const NOW = Date.now();
const at = (sessionId: string, cwd: string, patch: Partial<SessionSummary> = {}): SessionSummary => session({ sessionId, cwd, spaceId: NS, title: sessionId, lastActivityAt: NOW - DAY, projectId: undefined, ...patch } as never);
const needs = { state: "awaiting_permission", pendingInputs: 1 } as Partial<SessionSummary>;
/** What a hub that knows projects puts on every session: the id of its project. */
const named = (projectId: string) => ({ projectId }) as Partial<SessionSummary>;
const hub = status({ spaces: [{ ...status().spaces[0]!, spaceId: NS, name: "dev", trackedFiles: 12, totalBytes: 2048 }] });

const project = (n: number, root: string, patch: Partial<Project> = {}): Project => ({
  projectId: `prj_0${n}`,
  spaceId: NS,
  root,
  kind: root === "" ? "workspace" : "repository",
  name: root.split("/").at(-1) || "dev",
  mainProjectId: null,
  parentProjectId: null,
  state: "present",
  lastActivityAt: NOW - DAY,
  ...patch,
});

let root: HTMLElement | null = null;
afterEach(() => {
  if (root) render(null, root);
  root?.remove();
  root = null;
  signedOut();
  app.set({ auth: "unknown", toasts: [], status: null, sessions: {}, sessionsLoaded: false, projects: {} });
});
function show(node: React.ReactNode): HTMLElement {
  if (!root) {
    root = document.createElement("div");
    document.body.appendChild(root);
  }
  render(node, root);
  return root;
}
const settle = async () => {
  for (let i = 0; i < 12; i++) await flush();
};
const texts = (el: ParentNode, selector: string) => [...el.querySelectorAll(selector)].map((x) => x.textContent);
const load = (sessions: SessionSummary[], projects: Project[] = [], warnings: Warning[] = []) =>
  app.set({ status: { ...hub, warnings }, sessions: byId(...sessions), sessionsLoaded: true, projects: projects.length > 0 ? { [NS]: projects } : {} });

describe("the order of a project's sessions", () => {
  it("has what needs the owner first, then what goes on, then what was done last", () => {
    const list = [at("old", "shop", { lastActivityAt: 1 }), at("new", "shop", { lastActivityAt: 9 }), at("works", "shop", { state: "running", lastActivityAt: 2 }), at("asks", "shop", { ...needs, lastActivityAt: 1 }), at("failed", "shop", { state: "error", lastActivityAt: 3 } as never)];
    expect(inOrder(list).map((s) => s.sessionId)).toEqual(["failed", "asks", "works", "new", "old"]);
  });

  it("shows three under a project in the workspace, and more only where more goes on, up to five", () => {
    const done = Array.from({ length: 6 }, (_, i) => at(`d${i}`, "shop", { lastActivityAt: i }));
    const going = Array.from({ length: 7 }, (_, i) => at(`g${i}`, "shop", { state: "running", lastActivityAt: i }));
    expect(shortList(inOrder(done)).map((s) => s.sessionId)).toEqual(["d5", "d4", "d3"]);
    expect(shortList(inOrder([...done, ...going.slice(0, 4)])).map((s) => s.sessionId)).toEqual(["g3", "g2", "g1", "g0"]);
    expect(shortList(inOrder([...done, ...going]))).toHaveLength(5);
  });

  it("says in one line what goes on in a project", () => {
    const plain = (s: string) => s.replace(/\u00a0/g, " ");
    expect(plain(projectLine({ lastActivityAt: NOW }, [at("a", "shop", needs), at("b", "shop", { state: "error" } as never), at("c", "shop", { state: "running" })], NOW))).toBe("2 need you · 1 working");
    expect(plain(projectLine({ lastActivityAt: NOW }, [at("a", "shop", needs)], NOW))).toBe("1 needs you");
    expect(projectLine({ lastActivityAt: NOW - 5 * DAY }, [], NOW)).toBe("Done 5 d ago");
    expect(projectLine({ lastActivityAt: null }, [], NOW)).toBe("No session yet");
  });
});

describe("the search over projects and sessions", () => {
  const sessions = [at("s1", "shop", { title: "Fix the checkout" }), at("s2", "shop", { title: "Search is slow" }), at("s3", "notes", { title: "Checklist for the trip" })];
  const projects = projectsOf(hub, byId(...sessions));
  const own = (p: { root: string }) => sessions.filter((s) => s.cwd === p.root);
  const found = (text: string) => find(text, projects, own).map((f) => [f.project.root, f.sessions.map((s) => s.sessionId)]);

  it("shows a project whose name fits as it always is, and else the sessions of it that fit", () => {
    expect(found("shop")).toEqual([["shop", ["s1", "s2"]]]);
    expect(found("check")).toEqual([
      ["notes", ["s3"]],
      ["shop", ["s1"]],
    ]);
    expect(found("nothing like it")).toEqual([]);
  });

  it("needs every word that was typed, from the title or the project's name", () => {
    expect(found("shop slow")).toEqual([["shop", ["s2"]]]);
    expect(found("slow trip")).toEqual([]);
    // A row's id is no name to find.
    expect(fits("prj_shop Notes", "shop")).toBe(0);
  });
});

describe("the search over the whole app", () => {
  const group = (title: string, ...rows: Array<[string, string[]?]>) => ({ title, rows: rows.map(([name, words], i) => ({ id: `${title} ${i}`, name, words })) });
  const order = (typed: string, ...groups: Array<ReturnType<typeof group>>) => bestFirst(groups, typed).map((g) => g.title);

  it("puts the group with the best find first, so that Enter opens it, and keeps the order of equal ones", () => {
    const projects = group("Projects", ["lunafold"], ["shop"]);
    const machines = group("Machines", ["build-box"], ["MacBook Air"]);
    const own = group("Sessions", ["Add a sales chart", ["shop"]], ["Repair the build", ["lunafold"]], ["Shop for a new name", ["notes"]]);
    // A session that is only in the project "shop" is no better find than the project itself.
    expect(order("sho", group("Sessions", ["Add a sales chart", ["shop"]]), machines, projects)).toEqual(["Projects", "Sessions", "Machines"]);
    // One whose own title begins with it is as good: then the order of the list decides.
    expect(order("shop", projects, machines, own)).toEqual(["Projects", "Sessions", "Machines"]);
    expect(order("shop", own, projects, machines)).toEqual(["Sessions", "Projects", "Machines"]);
    expect(order("repair", projects, machines, own)[0]).toBe("Sessions");
    expect(order("air", projects, machines, own)).toEqual(["Machines", "Sessions", "Projects"]);
  });

  it("compares with a row's name and never with its id, also when a folder with spaces is in the id", () => {
    const row = { id: "spc_1:my own shop", name: "tools" };
    expect(fits(rowValue(row), "shop")).toBe(0);
    expect(fits(rowValue(row), "too")).toBe(1);
  });
});

describe("Projects", () => {
  it("is the workspace as a tree: the ones used last first, the older ones behind a row that counts them, the linked folder last", () => {
    load([at("a", "shop"), at("b", "notes", { lastActivityAt: NOW - 1000 })], [project(1, "shop"), project(2, "notes", { lastActivityAt: NOW - 1000 }), project(3, "attic", { lastActivityAt: NOW - 90 * DAY }), project(4, "cellar", { lastActivityAt: null }), project(5, "")]);
    const page = show(<ProjectsScreen />);
    expect(texts(page, '[data-slot="project-row"] a')).toEqual(["notes", "shop"]);
    expect(page.querySelector('[data-slot="older-projects"] button')?.textContent).toBe("2 more projects");
    expect(texts(page, '[data-slot="space-row"] a')).toEqual(["All of dev"]);
    expect(page.querySelector('[data-slot="space-row"]')?.textContent).toMatch(/12\sfiles/);
    // One linked folder is the workspace itself: its name is on no heading.
    expect(page.querySelector('[data-slot="project-folder-name"]')).toBeNull();
  });

  it("finds as one types, says when nothing fits, and comes back with Escape", async () => {
    load([at("a", "shop", { title: "Fix the checkout" }), at("b", "notes", { title: "Plan the trip" })]);
    const page = show(<ProjectsScreen />);
    const field = page.querySelector<HTMLInputElement>('input[type="search"]')!;
    typeInto(field, "checkout");
    await settle();
    expect(texts(page, '[data-slot="project-row"] a')).toEqual(["shop"]);
    expect(texts(page, '[data-slot="session-row"] a')).toEqual(["Fix the checkout"]);
    expect(page.querySelector('[data-slot="search-results"] [role="status"]')?.textContent).toBe("1 project found");
    typeInto(field, "zzz");
    await settle();
    expect(page.querySelector('[data-slot="search-results"]')?.textContent).toBe("Nothing here has that name.");
    field.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    await settle();
    expect(field.value).toBe("");
    expect(texts(page, '[data-slot="project-row"] a')).toHaveLength(2);
  });

  it("keeps what is typed when the projects come", async () => {
    const page = show(<ProjectsScreen />);
    expect(page.querySelector('[data-slot="skeleton-region"]')).not.toBeNull();
    typeInto(page.querySelector<HTMLInputElement>('input[type="search"]')!, "trip");
    await settle();
    load([at("a", "shop"), at("b", "notes", { title: "Plan the trip" })]);
    await settle();
    expect(page.querySelector<HTMLInputElement>('input[type="search"]')!.value).toBe("trip");
    expect(texts(page, '[data-slot="session-row"] a')).toEqual(["Plan the trip"]);
  });

  it("says before the first session what makes a project, with the one next step and the way to the files", () => {
    load([]);
    const page = show(<ProjectsScreen />);
    const empty = page.querySelector('[data-slot="empty-state"]')!;
    expect(empty.textContent).toContain("No projects yet.");
    expect([...empty.querySelectorAll("button")].map((b) => b.textContent)).toEqual(["New session"]);
    expect(page.querySelector('[data-slot="space-row"] a')?.getAttribute("href")).toBe(`#/files/${NS}`);
    expect(page.querySelector('input[type="search"]')).toBeNull();
  });

  it("goes by the folders where the live connection brings the sessions without a list: the hub could not store one", async () => {
    // contracts/state.md §17.3: a viewer then gets the sessions without projects.changed, and they keep the project they had.
    const named1 = at("a", "shop", named("prj_01"));
    load([named1]);
    const page = show(<ProjectsScreen />);
    expect(page.querySelector('[data-slot="skeleton-region"]')).not.toBeNull();
    onViewerMessage({ v: 1, type: "sessions.changed", ts: 1, sessions: [named1], removed: [], snapshot: { done: true } });
    await settle();
    expect(page.querySelector('[data-slot="skeleton-region"]')).toBeNull();
    expect(texts(page, '[data-slot="project-row"] a')).toEqual(["shop"]);
  });

  it("names a project whose folder is gone, and still leads to its sessions", () => {
    load([at("a", "shop")], [project(1, "shop", { state: "missing" }), project(5, "")]);
    const page = show(<ProjectsScreen />);
    expect(page.querySelector('[data-slot="project-row"]')?.textContent).toBe("shopIts folder is gone");
  });

  it("waits for the hub's own projects when the sessions name one, and draws the tree once", async () => {
    // The sessions and the linked folders are here, over HTTP; the hub's list comes over the live connection.
    load([at("a", "shop", named("prj_01"))]);
    const page = show(<ProjectsScreen />);
    expect(page.querySelector('[data-slot="skeleton-region"]')).not.toBeNull();
    expect(page.querySelector('[data-slot="project-row"]')).toBeNull();
    expect(page.querySelector('[data-slot="empty-state"]')).toBeNull();
    expect(page.querySelector('[data-slot="what-is-a-project"]')).toBeNull();
    app.set({ projects: { [NS]: [project(1, "shop"), project(2, "attic", { lastActivityAt: NOW - 1000 }), project(5, "")] } });
    await settle();
    expect(page.querySelector('[data-slot="skeleton-region"]')).toBeNull();
    // The one without a session is there too: no session could have told the page of it.
    expect(texts(page, '[data-slot="project-row"] a')).toEqual(["attic", "shop"]);
  });

  it("says that there are no projects yet only when the hub's list has come", async () => {
    // The one session ran in the linked folder itself and is archived: by the folders alone there would be no project.
    load([at("a", "", { ...named("prj_05"), archived: true })]);
    const page = show(<ProjectsScreen />);
    expect(page.querySelector('[data-slot="skeleton-region"]')).not.toBeNull();
    expect(page.querySelector('[data-slot="empty-state"]')).toBeNull();
    // The hub knows a repository in which no session ran yet.
    app.set({ projects: { [NS]: [project(2, "attic", { lastActivityAt: null }), project(5, "")] } });
    await settle();
    expect(page.querySelector('[data-slot="empty-state"]')).toBeNull();
    expect(texts(page, '[data-slot="project-row"] a')).toEqual(["attic"]);
  });

  it("goes by the folders at once on a hub that names no project", () => {
    load([at("a", "shop"), at("b", "notes", { lastActivityAt: NOW - 1000 })]);
    const page = show(<ProjectsScreen />);
    expect(page.querySelector('[data-slot="skeleton-region"]')).toBeNull();
    expect(texts(page, '[data-slot="project-row"] a')).toEqual(["notes", "shop"]);
  });
});

describe("the order while the page is looked at", () => {
  const works = (id: string, cwd: string, lastActivityAt: number) => at(id, cwd, { state: "running", lastActivityAt });
  const rows = (el: ParentNode) => [...el.querySelectorAll('[data-slot="session-row"]')].map((x) => x.getAttribute("data-session"));
  const names = (el: ParentNode) => texts(el, '[data-slot="project-row"] a');
  const says = async (...sessions: SessionSummary[]) => {
    load(sessions);
    await settle();
  };
  /** Nobody looks at the page for a while, then somebody does. */
  const lookAgain = async () => {
    for (const hidden of [true, false]) {
      Object.defineProperty(document, "hidden", { configurable: true, value: hidden });
      document.dispatchEvent(new Event("visibilitychange"));
      await settle();
    }
  };
  afterEach(() => void delete (document as unknown as { hidden?: boolean }).hidden);

  it("stays as it was seen however often two sessions take turns, and a new look has the newest on top", async () => {
    const [a, b, done] = [works("a", "shop", NOW - 1000), works("b", "shop", NOW - 2000), at("done", "shop", { lastActivityAt: NOW - 3000 })];
    load([a, b, done]);
    const page = show(<ProjectScreen id={NS} root="shop" />);
    await settle();
    expect(rows(page)).toEqual(["a", "b", "done"]);
    // The second one says something: no row moves away under a finger.
    await says(a, { ...b, lastActivityAt: NOW }, done);
    expect(rows(page)).toEqual(["a", "b", "done"]);
    // One that asks the owner goes to the top all the same, and a new one comes in where it belongs.
    await says(a, { ...b, ...needs, lastActivityAt: NOW } as SessionSummary, done, works("new", "shop", NOW + 1));
    expect(rows(page)).toEqual(["b", "new", "a", "done"]);
    await says({ ...a, lastActivityAt: NOW + 9 }, { ...b, ...needs, lastActivityAt: NOW } as SessionSummary, done, works("new", "shop", NOW + 1));
    expect(rows(page)).toEqual(["b", "new", "a", "done"]);
    await lookAgain();
    expect(rows(page)).toEqual(["b", "a", "new", "done"]);
  });

  it("holds for the projects too, also while something is typed in the field", async () => {
    const [shop, notes] = [works("s", "shop", NOW - 1000), works("n", "notes", NOW - 2000)];
    load([shop, notes]);
    const page = show(<ProjectsScreen />);
    await settle();
    expect(names(page)).toEqual(["shop", "notes"]);
    await says(shop, { ...notes, lastActivityAt: NOW });
    expect(names(page)).toEqual(["shop", "notes"]);
    const field = page.querySelector<HTMLInputElement>('input[type="search"]')!;
    typeInto(field, "notes");
    await settle();
    expect(names(page)).toEqual(["notes"]);
    typeInto(field, "");
    await settle();
    expect(names(page)).toEqual(["shop", "notes"]);
    await lookAgain();
    expect(names(page)).toEqual(["notes", "shop"]);
  });
});

describe("a project's page", () => {
  const button = (name: string) => [...document.querySelectorAll<HTMLElement>("button")].find((b) => b.getAttribute("aria-label") === name || b.textContent === name);

  it("has its sessions, the ones that go on first, and its files one tap away", () => {
    load([at("done", "shop"), at("asks", "shop", needs), at("other", "notes")]);
    const page = show(<ProjectScreen id={NS} root="shop" />);
    expect(page.querySelector("h1")?.textContent).toBe("shop");
    expect(texts(page, '[data-slot="session-row"] a')).toEqual(["asks", "done"]);
    expect([...page.querySelectorAll('[data-slot="project-tabs"] a')].map((a) => [a.textContent, a.getAttribute("aria-current"), a.getAttribute("href")])).toEqual([
      ["Sessions", "page", `#/p/${NS}?root=shop`],
      ["Files", null, `#/files/${NS}?path=shop`],
    ]);
    // Today's hub gives a project no name of its own: there is nothing to rename.
    expect(button("Project actions")).toBeUndefined();
  });

  it("puts its new address in the place of an old one, and never in the place of one that a tap has just opened", () => {
    const Shown = () => {
      useRoute();
      return <ProjectScreen id={NS} root="shop" />;
    };
    const openOld = () => {
      load([at("a", "shop")]);
      location.hash = `#/p/${NS}?root=shop`;
      show(<Shown />);
    };
    const projectsCome = () => flushSync(() => app.set({ projects: { [NS]: [project(1, "shop")] } }));
    openOld();
    projectsCome();
    expect(location.hash).toBe("#/p/prj_01");
    render(null, root!);
    // The browser has the address of the tap already, and the page hears of it with the next event.
    openOld();
    location.hash = "#/machines";
    projectsCome();
    expect(location.hash).toBe("#/machines");
    location.hash = "";
  });

  it("says what the hub knows about the project, where it is, and nothing about another one", () => {
    const said = (path: string): Warning => ({ code: "conflict_branch", message: "x", details: { path: `${path}/.git/refs/heads/main`, spaceId: NS }, deviceId: null }) as unknown as Warning;
    load([at("a", "shop"), at("b", "notes")], [], [said("shop"), said("notes")]);
    const page = show(<ProjectScreen id={NS} root="shop" />);
    expect(page.querySelectorAll('[data-slot="warning"]')).toHaveLength(1);
  });

  it("says it on Projects of a folder that is no project here, and only that", () => {
    const said = (path: string): Warning => ({ code: "gitdir_outside_space", message: "x", details: { path: `${path}/.git`, spaceId: NS }, deviceId: null }) as unknown as Warning;
    load([at("a", "shop"), at("b", "")], [], [said("shop"), said("elsewhere")]);
    const page = show(<ProjectsScreen />);
    expect(texts(page, '[data-slot="warning"]')).toEqual([expect.stringMatching(/^Git does not work in elsewhere on your other machines\./)]);
    // The linked folder itself is a project once a session ran right in it: its page does not say it again.
    expect(texts(show(<ProjectScreen id={NS} root="" />), '[data-slot="warning"]')).toEqual([]);
  });

  it("stands there before the hub has answered: its name from the address, its tabs, and rows of the same shape", () => {
    const page = show(<ProjectScreen id={NS} root="work/shop" />);
    expect(page.querySelector("h1")?.textContent).toBe("shop");
    expect(texts(page, '[data-slot="project-tabs"] span')).toEqual(["Sessions", "Files"]);
    expect(page.querySelector('[data-slot="skeleton-region"]')).not.toBeNull();
    expect(page.querySelector('[data-slot="empty-state"]')).toBeNull();
  });

  it("does not call a project gone while the hub's list of projects is on its way", async () => {
    // A project without a session is in that list alone, and the sessions can be here before it.
    load([at("a", "shop", named("prj_01"))]);
    const page = show(<ProjectScreen id="prj_02" root="" />);
    expect(page.querySelector('[data-slot="skeleton-region"]')).not.toBeNull();
    expect(page.querySelector('[data-slot="empty-state"]')).toBeNull();
    expect(page.textContent).not.toContain("This project is gone.");
    app.set({ projects: { [NS]: [project(1, "shop"), project(2, "attic", { lastActivityAt: null }), project(5, "")] } });
    await settle();
    expect(page.querySelector("h1")?.textContent).toBe("attic");
    expect(page.querySelector('[data-slot="skeleton-region"]')).toBeNull();
    expect(page.querySelector('[data-slot="empty-state"]')?.textContent).toContain("No sessions in this project yet.");
  });

  it("says that a project is gone once the hub's list has come without it", async () => {
    load([at("a", "shop", named("prj_01"))]);
    const page = show(<ProjectScreen id="prj_09" root="" />);
    expect(page.textContent).not.toContain("This project is gone.");
    app.set({ projects: { [NS]: [project(1, "shop"), project(5, "")] } });
    await settle();
    expect(page.querySelector('[data-slot="empty-state"]')?.textContent).toContain("This project is gone.");
    expect(page.querySelector('[data-slot="empty-state"] a')?.getAttribute("href")).toBe("#/projects");
  });

  it("says at once that a project is gone on a hub that names none", () => {
    load([at("a", "shop")]);
    const page = show(<ProjectScreen id={NS} root="attic" />);
    expect(page.querySelector('[data-slot="empty-state"]')?.textContent).toContain("This project is gone.");
  });

  it("shows a new name at once, and the old one again when the hub refuses it", async () => {
    let answer = json(200, project(1, "shop", { name: "The shop" }));
    let asked: unknown = null;
    setFetch(async (_url, init) => {
      asked = JSON.parse(String(init.body));
      return answer;
    });
    load([at("a", "shop")], [project(1, "shop"), project(5, "")]);
    const page = show(<ProjectScreen id="prj_01" root="" />);
    const rename = async (name: string) => {
      button("Project actions")!.click();
      // The panel of a menu is a download of its own.
      await vi.waitFor(() => expect(button("Rename")).toBeDefined());
      button("Rename")!.click();
      await settle();
      typeInto(document.querySelector<HTMLInputElement>('[role="dialog"] input')!, name);
      await settle();
      button("Save")!.click();
      await settle();
    };
    await rename("The shop");
    expect(asked).toEqual({ name: "The shop" });
    expect(page.querySelector("h1")?.textContent).toBe("The shop");
    answer = apiError(422, "invalid_request");
    await rename("Another name");
    expect(page.querySelector("h1")?.textContent).toBe("The shop");
    expect(app.get().toasts.at(-1)?.text).toMatch(/^Not renamed\. /);
  });
});
