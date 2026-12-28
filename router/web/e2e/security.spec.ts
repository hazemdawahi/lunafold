import { NS, S_ELICIT, S_MAIN } from "./mock/ids.ts";
import { expect, onBothSides, openSignedIn, test, toPlace } from "./fixtures.ts";

// auth.md §9: the shell's headers, no inline script, and the page working under its CSP without violations.

const CSP =
  "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' blob: data:; media-src 'self' blob:; connect-src 'self'; frame-src 'self'; worker-src 'self'; manifest-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'";

test("the built shell carries the security headers of auth.md §9", async ({ request }) => {
  const res = await request.get("/");
  const h = res.headers();
  expect(h["content-security-policy"]).toBe(CSP);
  expect(h["x-frame-options"]).toBe("DENY");
  expect(h["x-content-type-options"]).toBe("nosniff");
  expect(h["referrer-policy"]).toBe("no-referrer");
  expect(h["cross-origin-opener-policy"]).toBe("same-origin");
  expect(h["cross-origin-resource-policy"]).toBe("same-origin");
  expect(h["strict-transport-security"]).toBe("max-age=31536000");
  const html = await res.text();
  // Every script is an external module from 'self'; nothing inline for the CSP to allow.
  expect(html).not.toMatch(/<script(?![^>]*\bsrc=)[^>]*>/);
  expect(html).not.toMatch(/\son[a-z]+=/i);
  const sw = await request.get("/sw.js");
  expect(sw.headers()["cache-control"]).toBe("no-cache");
  const manifest = await request.get("/manifest.webmanifest");
  expect(manifest.headers()["content-type"]).toBe("application/manifest+json");
  const m = (await manifest.json()) as { display: string; start_url: string; icons: Array<{ sizes: string }> };
  expect(m.display).toBe("standalone");
  expect(m.icons.map((i) => i.sizes)).toEqual(expect.arrayContaining(["192x192", "512x512"]));
});

onBothSides(() => {
  test("the main screens run under the CSP without a violation", async ({ page, mock }) => {
    await page.addInitScript(() => {
      const seen: string[] = [];
      Object.defineProperty(window, "__cspViolations", { value: seen });
      document.addEventListener("securitypolicyviolation", (e) => seen.push(`${e.violatedDirective} ${e.blockedURI}`));
    });
    const violations = () => page.evaluate(() => (window as unknown as { __cspViolations: string[] }).__cspViolations);
    const visit = async (hash: string, ready: () => Promise<void>) => {
      await page.goto(`/${hash}`);
      await ready();
      expect(await violations(), hash).toEqual([]);
    };
    const card = page.locator(mock.ourSessions ? '[data-slot="need-card"]' : '[data-part="needs"] [data-slot="guard-card"]').first();
    const inProject = mock.ourSessions ? page.locator('[data-slot="project-screen"] [data-slot="session-row"]').first() : page.getByRole("heading", { level: 1, name: "lunafold", exact: true });
    await openSignedIn(page, mock);
    if (mock.ourSessions) {
      await visit(`#/s/${S_MAIN}`, () => expect(page.getByText("timer.Reset(wait)")).toBeVisible());
      await visit(`#/s/${S_ELICIT}`, () => expect(page.getByRole("region", { name: "Question from the agent" })).toBeVisible());
    }
    await visit(`#/file/${NS}?path=docs%2Fbudget.xlsx`, () => expect(page.locator('[data-slot="sheet-table"]')).toContainText("Machine"));
    await visit(`#/file/${NS}?path=docs%2Fphoto.png`, () => expect(page.locator('img[data-slot="image-view"]')).toHaveAttribute("src", /^blob:/));
    await visit(`#/file/${NS}?path=docs%2Freport.pdf`, () => expect(page.locator("iframe[title='PDF preview']")).toBeAttached());
    await visit(`#/edit/${NS}?path=docs%2Fplan.md`, () => expect(page.locator(".cm-content")).toBeVisible());
    await visit("#/", () => expect(card).toBeVisible());
    await visit("#/needs", () => expect(page.locator('[data-slot="guard-card"]')).toBeVisible());
    await visit("#/projects", () => expect(page.locator('[data-slot="project-row"]').first()).toBeVisible());
    await visit(`#/p/${NS}?root=lunafold`, () => expect(inProject).toBeVisible());
    await visit("#/machines", () => expect(page.getByRole("region", { name: "cloud", exact: true })).toBeVisible());
    await visit("#/machines/hub", () => expect(page.getByLabel("Keep file history")).toBeVisible());
    await visit("#/settings", () => expect(page.getByRole("button", { name: "Sign out" })).toBeVisible());
    await visit("#/settings/file-apps", () => expect(page.getByRole("heading", { name: "Connect a file app" })).toBeVisible());
    // A list of a chip, a sheet and a screen's transition, too.
    await visit("#/", () => expect(card).toBeVisible());
    if (mock.ourSessions) await page.getByRole("button", { name: "New session" }).click();
    else await mock.join();
    await expect(page.getByRole("dialog", { name: mock.ourSessions ? "New session" : "Add MacBook-Air?" })).toBeVisible();
    await page.keyboard.press("Escape");
    await toPlace(page, mock, "Machines").click();
    await expect(page.locator('[data-slot="machines-screen"]')).toBeVisible();
    expect(await violations(), "after a sheet and a transition").toEqual([]);
  });

  test("nothing of the page comes from elsewhere: no font, script, style or picture of another origin", async ({ page, mock, request, baseURL }) => {
    const elsewhere: string[] = [];
    page.on("request", (r) => {
      const url = new URL(r.url());
      if (/^https?:$/.test(url.protocol) && url.origin !== new URL(baseURL!).origin) elsewhere.push(r.url());
    });
    await mock.home("busy");
    await openSignedIn(page, mock);
    for (const route of ["/#/projects", "/#/machines", "/#/machines/hub", "/#/settings", "/#/settings/passkeys", ...(mock.ourSessions ? [`/#/s/${S_MAIN}`] : [])]) {
      await page.goto(route);
      await expect(page.locator('[data-slot="screen-header"]').first()).toBeVisible();
    }
    expect(elsewhere).toEqual([]);
    // Every font the page names is a file of its own or a font of the device.
    const sources = await page.evaluate(() =>
      [...document.styleSheets]
        .flatMap((sheet) => [...sheet.cssRules])
        .filter((rule) => rule instanceof CSSFontFaceRule)
        .flatMap((rule) => [...rule.style.getPropertyValue("src").matchAll(/(url|local)\(["']?([^"')]+)/g)])
        .map(([, kind, at]) => (kind === "url" ? new URL(at!, location.href).href : kind!)),
    );
    const files = sources.filter((at) => at !== "local");
    expect(files.map((at) => at.replace(`${new URL(baseURL!).origin}/fonts/`, "")).sort()).toEqual(["InstrumentSans-Variable.woff2", "InstrumentSerif-Regular.woff2", "JetBrainsMono-Variable.woff2"]);
    // Each has its license beside it.
    for (const at of files) expect(await (await request.get(at.replace(/([^/-]+)-[^/]+$/, "LICENSE-$1.txt"))).text(), at).toContain("SIL OPEN FONT LICENSE");
  });
});
