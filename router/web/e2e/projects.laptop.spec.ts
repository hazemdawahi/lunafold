import { expect, openSignedIn, test } from "./fixtures.ts";
import { LAPTOP, TABLET } from "./look.ts";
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

// Projects beside the sidebar, at laptop size, 1440x900, and on a tablet, 820x1180, and the search over all of them. The
// Playwright project "chromium-laptop" runs this file; projects.spec.ts has the phone.

for (const size of [TABLET, LAPTOP]) {
  test.describe(`${size.width} wide`, () => {
    test.use({ viewport: size });

    test.describe("with sessions of our own", () => {
      test.use({ ourSessions: true });

      test("each linked folder with its projects, and the archived sessions under them", async ({ page, mock }) => {
        await projectsAndArchived(page, mock);
      });

      test("a project's page has its sessions and its files, and what the next session starts with", async ({ page, mock }) => {
        await projectPage(page, mock);
      });

      test("a project without sessions keeps the button for the next one beside its bar, and nothing moves when it arrives", async ({ page, mock }) => {
        await projectWithoutSessions(page, mock);
      });

      test("while the hub's list of projects is on its way nothing is drawn twice, and no project is said to be gone", async ({ page, mock }) => {
        await projectsComeLater(page, mock);
      });
    });
  });
}

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("a project's rows keep their places while they are looked at, and one that needs the owner is seen to go up", async ({ page, mock }) => {
    await rowsKeepTheirPlaces(page, mock);
  });

  test("the field over the projects finds as one types, and the keyboard goes on into what it found", async ({ page, mock, browserName }) => {
    await findsAsOneTypes(page, mock, browserName);
  });

  test("projects without a use for a month stand behind a row that counts them", async ({ page, mock }) => {
    await olderProjects(page, mock);
  });

  test("before the first session Projects has one line, one step and the way to the files", async ({ page, mock }) => {
    await noProjectsYet(page, mock);
  });

  test("a project has its new name at once, and the old one again when the hub refuses it", async ({ page, mock }) => {
    await renamesAProject(page, mock);
  });

  test("what the hub knows about a project stands on its page", async ({ page, mock }) => {
    await warningsOnTheProject(page, mock);
  });

  test("search finds a session, a project, a machine and a page by a few letters, from the keyboard alone", async ({ page, mock }) => {
    await mock.home("busy");
    await openSignedIn(page, mock);
    const dialog = page.getByRole("dialog", { name: "Search" });
    const main = page.getByRole("main");
    for (const [typed, found, title] of [
      ["flaky", "Find the flaky sync test", "Find the flaky sync test"],
      // Its sessions are found by its name too, and stand after it: Enter opens the project.
      ["sho", "shop", "shop"],
      ["air", "MacBook Air", "MacBook Air"],
      ["passk", "Passkeys", "Passkeys"],
    ] as const) {
      await page.keyboard.press("ControlOrMeta+k");
      await expect(dialog).toBeVisible();
      // The field has a name of its own: its grey words go with the first letter.
      await expect(dialog.getByRole("combobox", { name: "Search" })).toBeFocused();
      await page.keyboard.type(typed);
      await expect(dialog.getByRole("option").first()).toContainText(found);
      await page.keyboard.press("Enter");
      await expect(dialog).toHaveCount(0);
      await expect(main.getByRole("heading", { level: 1 })).toHaveText(title);
    }
    // A name that nothing has; Escape gives the focus back to the button that opened it.
    const opener = page.locator('[data-slot="sidebar"]').getByRole("button", { name: "Search" });
    await opener.focus();
    await page.keyboard.press("Enter");
    await page.keyboard.type("zzz");
    // It is no choice in a list but a line that a screen reader says.
    await expect(dialog.getByRole("status")).toHaveText("Nothing here has that name.");
    await expect(dialog.getByRole("listbox")).toHaveCount(0);
    await page.keyboard.press("Escape");
    await expect(dialog).toHaveCount(0);
    await expect(opener).toBeFocused();
  });
});
