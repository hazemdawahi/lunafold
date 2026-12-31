import type { Page } from "@playwright/test";
import { WARNING_CODES } from "../src/contract.ts";
import { expect, leaveApp, onBothSides, openSignedIn, test } from "./fixtures.ts";
import { cleanupFailing, COMPUTER, SERVER, statusOverlay } from "./machines-cases.ts";
import { noSidewaysScroll, PHONE, readable } from "./look.ts";
import { SCENE } from "./mock/home.ts";
import { NS } from "./mock/ids.ts";
import { chat } from "./shell-cases.ts";

// Every warning that the hub can raise (files-api.md §3.2) says what it means in words, at one place of the app and at no
// other (contracts/DECISIONS.md D-414). The table is written out here: a code that gets another place, or another
// sentence, is a change of this file too.

test.use({ viewport: PHONE });

/** Each place by its address, with the sentences it has when every warning is there at once. */
const PLACES: Record<string, Partial<Record<(typeof WARNING_CODES)[number], string>>> = {
  "/#/needs": {
    settings_contains_secret: "A password is in .claude/settings.json",
    project_file_contains_secret: "A password is in shop/.mcp.json",
    multiple_credentials: "Claude has two sign-ins on build-box",
    lease_lost_edits: "2 files changed on build-box after the session had moved",
    agent_auth_failed: "Claude's sign-in on build-box was refused",
    protected_change_pending: "1 protected file waits for your OK on build-box",
    auth_failures_high: "Many sign-ins at your hub failed",
    app_password_exposed: "The app password Finder was sent without encryption",
    change_not_used: "Your hub sent changes that no machine of yours signed",
  },
  [`/#/machines/${SERVER}`]: {
    git_locked: "Git is busy in shop, so its changes wait",
    hooks_disabled: "Claude Code's hooks are off here",
    // Its line stands among the machine's files, where every file that is only there has one (e2e/sync-cases.ts).
    invalid_name: "shop/a:b.txt is only there: its name cannot sync. Give it another name.",
    machine_setup_failed: "Your setup script failed here",
    machine_setup_slow: "The server is still setting up",
    trees_not_persistent: "The server could not keep its files on its own disk",
    start_key_failed: "Your phone cannot start build-box by itself any more",
    values_not_written: "The values of shop/.env are not on build-box",
    stays_on_server: "build-box has its own lib",
    change_not_used: "Some changes were not used on build-box",
    unsafe_path: "shop/CON is not on build-box: another file there has the same name",
    config_files_skipped: "12 files of your Claude Code setup do not sync",
    claude_version_skew: "Claude Code has another version here than on your other machines",
    agent_token_expiring: "Claude's sign-in here ends soon",
    agent_login_expiring: "Claude's sign-in here ends in 9 d",
    api_key_billing: "Claude uses an API key here",
    mirror_unavailable: "/Users/me/dev cannot have the same path here",
    tool_install_failed: "typescript could not be installed here",
    setup_held: "Update Lunafold on Old MacBook",
    setup_conflict: "settings.json was different on Old MacBook",
  },
  [`/#/machines/${COMPUTER}`]: { duplicate_instance: "Lunafold runs twice on Studio MacBook" },
  "/#/machines/hub": {
    cleanup_failing: "Your hub's cleanup keeps failing",
    free_plan_quota: "80% of Cloudflare's free day is used",
    storage_over_budget: "85% of your storage limit is used",
  },
  [`/#/files/${NS}`]: { delete_kept: "old is back" },
  [`/#/p/${NS}?root=shop`]: { conflict_branch: "Two machines moved a git branch at once" },
  // Its folder is no project here: no session ran in it.
  "/#/projects": { gitdir_outside_space: "Git does not work in wt on your other machines", projects_too_many: "Lunafold cannot list more projects" },
  [chat(SCENE.search)]: { session_large: "A large session: this move takes longer" },
  "/#/settings/file-apps": { bic_blocked: "Cloudflare blocks file apps" },
  "/#/settings/browsers": { security_event: "A passkey was added: iPhone" },
};

/** Without sessions of our own Lunafold starts no agent, and says nothing about the sign-in of one. */
const ABOUT_SIGN_IN: readonly string[] = ["multiple_credentials", "agent_auth_failed", "agent_token_expiring", "agent_login_expiring", "api_key_billing"];

/** The same places without sessions of our own; what is about one conversation stands with its machine. */
const WITHOUT_SESSIONS: typeof PLACES = Object.fromEntries(
  Object.entries(PLACES)
    .filter(([at]) => !at.startsWith("/#/s/"))
    .map(([at, own]) => [
      at,
      {
        ...Object.fromEntries(Object.entries(own).filter(([code]) => !ABOUT_SIGN_IN.includes(code))),
        ...(own.lease_lost_edits && { lease_lost_edits: "2 files changed on build-box while the work went on somewhere else" }),
        ...(at === `/#/machines/${SERVER}` && { session_large: "A long conversation takes a while to sync" }),
      },
    ]),
);

/** What stands at a second place too: a file that is only on one machine is named on its project's page (e2e/sync-cases.ts). */
const ALSO = { [`/#/p/${NS}?root=shop`]: "shop/a:b.txt is only on build-box: its name cannot sync. Give it another name." };

/** Screens that have no warning of their own: they say none, or on Machines the first one of a machine in short. */
const NONE = ["/#/settings", "/#/settings/passkeys", `/#/files/${NS}?path=shop`, `/#/p/${NS}?root=notes`, chat(SCENE.checkout)];

/** Of these only with sessions of our own: a session, and a project's folder, which is the project's page without them. */
const WITH_SESSIONS = [`/#/files/${NS}?path=shop`, chat(SCENE.checkout)];

/** Everything the screen says, with the list of machines of a session open: what a move costs is said there. */
async function saidAt(page: Page, at: string): Promise<string> {
  await leaveApp(page);
  await page.goto(at);
  const main = page.locator('[data-slot="app-main"]');
  await expect(main.locator("h1")).toBeVisible();
  await expect(main.locator('[data-slot="skeleton-region"]')).toHaveCount(0);
  if (!at.startsWith("/#/s/")) return main.innerText();
  await page.getByRole("button", { name: /^Machine: / }).click();
  const list = page.getByRole("dialog", { name: "Machine" });
  await expect(list.locator('[data-slot="machine-option"]').first()).toBeVisible();
  return `${await main.innerText()}\n${await list.innerText()}`;
}

onBothSides(() => {
  test("every warning of the hub says what it means at one place, and no screen shows a code", async ({ page, mock }) => {
    test.setTimeout(120_000);
    await mock.home("busy");
    await mock.warnings();
    await mock.signIn(page.context());
    const table = Object.entries(mock.ourSessions ? PLACES : WITHOUT_SESSIONS);
    expect(table.flatMap(([, own]) => Object.keys(own)).sort()).toEqual(WARNING_CODES.filter((code) => mock.ourSessions || !ABOUT_SIGN_IN.includes(code)).sort());

    const said = new Map<string, string>();
    for (const at of [...table.map(([to]) => to), ...NONE].filter((to) => mock.ourSessions || !WITH_SESSIONS.includes(to))) {
      // A script and a tool that failed, and changes that were not used, bring the hub's own words along; in the mock hub these name the code.
      const text = (await saidAt(page, at)).replace(/The hub's words for it \((machine_setup_failed|tool_install_failed|change_not_used)\)\./g, "");
      expect(text, at).not.toMatch(/\b[a-z]+_[a-z_]+\b/);
      said.set(at, text);
      await noSidewaysScroll(page);
    }
    for (const [at, own] of table) {
      for (const [code, words] of Object.entries(own)) expect([code, [...said].filter(([, text]) => text.includes(words)).map(([where]) => where)]).toEqual([code, [at]]);
    }
    const signIns = Object.values(PLACES).flatMap((own) => Object.entries(own)).filter(([code]) => ABOUT_SIGN_IN.includes(code));
    if (!mock.ourSessions) for (const [code, words] of signIns) expect([code, [...said].filter(([, text]) => text.includes(words)).map(([where]) => where)]).toEqual([code, []]);
    for (const [at, words] of Object.entries(ALSO)) expect([...said].filter(([, text]) => text.includes(words)).map(([where]) => where)).toEqual([at]);

    // What needs the owner is counted, and nothing else of it: seven sessions, a held delete, a file, and these eight.
    await page.goto("/#/");
    const these = Object.keys(table[0]![1]).length;
    if (mock.ourSessions) await expect(page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: `Home, ${8 + these} need you` })).toBeVisible();
    else await expect(page.locator("#workspace-needs")).toHaveText(`Needs you · ${2 + these}`);
  });
});

test("on the first day too, before any session has run, a warning of a folder has its place", async ({ page, mock }) => {
  await mock.home("first");
  await mock.warnings(["gitdir_outside_space"]);
  await openSignedIn(page, mock, "/#/projects");
  const screen = page.locator('[data-slot="projects-screen"]');
  await expect(screen.getByRole("heading", { level: 1 })).toHaveText("Projects");
  const said = screen.locator('[data-slot="warning"]');
  await expect(said).toHaveCount(1);
  await expect(said).toContainText("Git does not work in wt on your other machines");
  await readable(page, said, "a warning on the first day");
  await noSidewaysScroll(page);
});

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("a session that went on in two places at once says so over its prompt box", async ({ page, mock }) => {
    const overlay = await statusOverlay(page);
    overlay.warnings([{ code: "conflict_branch", message: "x", details: { sessionId: SCENE.checkout, path: "shop/.git/refs/heads/main" }, deviceId: SERVER }, cleanupFailing(Date.now())]);
    await mock.home("busy");
    await openSignedIn(page, mock, chat(SCENE.checkout));
    const said = page.locator('[data-slot="composer"] [data-slot="warning"]');
    await expect(said).toHaveText("This session went on in two places at once. What build-box wrote is kept beside it.");
    await readable(page, said, "a session's own notice");
    await page.goto(chat(SCENE.readme));
    await expect(page.getByText("The README is written")).toBeVisible();
    await expect(said).toHaveCount(0);
  });
});
