import projectsExample from "../../../contracts/examples/files-api/ProjectsResponse.json" with { type: "json" };
import type { Project, SessionSummary } from "../src/contract.ts";
import { expect, openSignedIn, test } from "./fixtures.ts";
import { PHONE } from "./look.ts";
import { NS, S_LONG } from "./mock/ids.ts";
import {
  findsAsOneTypes,
  noProjectsYet,
  olderProjects,
  projectPage,
  projectsAndArchived,
  projectsComeLater,
  projectWithoutSessions,
  renamesAProject,
  rowsKeepTheirPlaces,
  warningsOnTheProject,
} from "./projects-cases.ts";

// Projects in both phone browsers: the projects of the linked folders, a project's sessions, and what is archived.
// projects.laptop.spec.ts has the same cases beside the sidebar.

test.use({ viewport: PHONE });

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("phone: each linked folder with its projects, and the archived sessions under them", async ({ page, mock }) => {
    await projectsAndArchived(page, mock);
  });

  test("phone: a project's page has its sessions and its files, and what the next session starts with", async ({ page, mock }) => {
    await projectPage(page, mock);
  });

  test("phone: the field over the projects finds as one types, and the keyboard goes on into what it found", async ({ page, mock, browserName }) => {
    await findsAsOneTypes(page, mock, browserName);
  });

  test("phone: projects without a use for a month stand behind a row that counts them", async ({ page, mock }) => {
    await olderProjects(page, mock);
  });

  test("phone: before the first session Projects has one line, one step and the way to the files", async ({ page, mock }) => {
    await noProjectsYet(page, mock);
  });

  test("phone: a project has its new name at once, and the old one again when the hub refuses it", async ({ page, mock }) => {
    await renamesAProject(page, mock);
  });

  test("phone: what the hub knows about a project stands on its page", async ({ page, mock }) => {
    await warningsOnTheProject(page, mock);
  });

  test("phone: a project without sessions has one line and the one next step, and nothing moves when it arrives", async ({ page, mock }) => {
    await projectWithoutSessions(page, mock);
  });

  test("phone: while the hub's list of projects is on its way nothing is drawn twice, and no project is said to be gone", async ({ page, mock }) => {
    await projectsComeLater(page, mock);
  });

  test("phone: a project's rows keep their places while they are looked at, and one that needs the owner is seen to go up", async ({ page, mock }) => {
    await rowsKeepTheirPlaces(page, mock);
  });

  test("a project whose sessions are all archived says so, with the one next step in its own folder", async ({ page, mock }) => {
    await mock.home("busy");
    await openSignedIn(page, mock, `/#/p/${NS}?root=notes`);
    await expect(page.locator('[data-slot="session-row"]')).toHaveCount(3);
    await page.goto(`/#/p/${NS}`);
    const screen = page.locator('[data-slot="project-screen"]');
    await expect(screen.getByRole("heading", { level: 1 })).toHaveText("All of dev");
    await expect(screen).toContainText("No sessions in this project yet.");
    await screen.getByRole("button", { name: "New session here" }).click();
    await expect(page.getByRole("dialog", { name: "New session" }).getByRole("button", { name: /^Project: (All of )?dev$/ })).toBeVisible();
  });
});

test("a project that is gone says so and leads back", async ({ page, mock }) => {
  await openSignedIn(page, mock, "/#/p/prj_01m9jrsq3071hfe865v215dzzz");
  await expect(page.getByText("This project is gone.")).toBeVisible();
  await page.getByRole("link", { name: "All projects" }).click();
  await expect(page.locator('[data-slot="projects-screen"]')).toBeVisible();
});

// This keeps the mock's projects as the router's (files-api.md §6.1, stream.md §6).
test("the mock router has the projects of the contracts, ahead of the sessions and again when one changed", async ({ page, mock }) => {
  const frames: Array<{ type: string; spaceId?: string; projects?: Project[]; sessions?: SessionSummary[] }> = [];
  page.on("websocket", (ws) => ws.on("framereceived", (f) => void frames.push(JSON.parse(String(f.payload)))));
  await openSignedIn(page, mock);
  const { projects } = (await (await page.request.get("/v1/projects")).json()) as { projects: Project[] };
  expect(projects).toEqual(projectsExample.projects);
  const pushed = () => frames.filter((f) => f.type === "projects.changed" || f.type === "sessions.changed");
  await expect.poll(() => pushed().map((f) => f.type)).toEqual(["projects.changed", "projects.changed", "sessions.changed"]);
  expect(pushed().flatMap((f) => f.projects ?? [])).toEqual(projects);
  for (const s of pushed()[2]!.sessions!) expect(projects.find((p) => p.projectId === s.projectId)?.root).toBe("lunafold");

  const shop = projects.find((p) => p.root === "shop")!;
  const rename = (name: string | null) =>
    page.evaluate(async ([id, body]) => (await fetch(`/v1/projects/${id}`, { method: "PATCH", headers: { "Content-Type": "application/json", "Lunafold-Request": "1" }, body: body! })).json(), [shop.projectId, JSON.stringify({ name })]);
  expect(await rename("Store")).toEqual({ ...shop, name: "Store" });
  await expect.poll(() => pushed().at(-1)?.projects?.find((p) => p.root === "shop")?.name).toBe("Store");
  expect(await rename(null)).toEqual(shop);
  expect((await page.request.get(`/v1/projects?spaceId=${NS}`)).ok()).toBe(true);
});

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("a hub that knows projects names them; the address from before opens the hub's own", async ({ page, mock }) => {
    await mock.projects([
      { root: "lunafold", name: "Lunafold" },
      { root: "docs", kind: "folder", lastActivityAt: Date.now() },
    ]);
    await openSignedIn(page, mock, "/#/projects");
    const names = page.locator('[data-slot="project-row"]').getByRole("link");
    // One without a session is there too: the page could not find it by itself.
    await expect(names).toHaveText(["docs", "Lunafold"]);
    await page.goto(`/#/p/${NS}?root=lunafold`);
    await expect(page.locator('[data-slot="project-screen"]').getByRole("heading", { level: 1 })).toHaveText("Lunafold");
    await expect(page).toHaveURL(/#\/p\/prj_[0-9a-z]+$/);
    // A session that goes to another folder changes its project with the hub's word.
    await mock.patchSession(S_LONG, { cwd: "docs", projectId: undefined });
    await expect(page.locator('[data-slot="session-row"]').filter({ hasText: "Long refactor" })).toHaveCount(0);
  });

  test("a project whose folder is gone still has its sessions, and says where its folder was", async ({ page, mock }) => {
    await mock.home("busy");
    await mock.projects([{ root: "shop", state: "missing" }, { root: "notes" }]);
    await openSignedIn(page, mock, "/#/projects");
    const shop = page.locator('[data-slot="project-row"]').filter({ hasText: "shop" });
    await expect(shop).toContainText("Its folder is gone");
    await shop.getByRole("link", { name: "shop" }).click();
    await expect(page.getByText("Its folder is gone from dev. Its sessions are still here.")).toBeVisible();
    await expect(page.locator('[data-slot="project-screen"] [data-slot="session-row"]')).toHaveCount(4);
    await expect(page.getByRole("navigation", { name: "Project" })).toHaveCount(0);
  });
});
