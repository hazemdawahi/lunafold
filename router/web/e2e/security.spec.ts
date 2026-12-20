import { NS, S_ELICIT, S_MAIN } from "./mock/ids.ts";
import { expect, openSignedIn, test } from "./fixtures.ts";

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
  await openSignedIn(page, mock);
  await visit(`#/s/${S_MAIN}`, () => expect(page.getByText("timer.Reset(wait)")).toBeVisible());
  await visit(`#/s/${S_ELICIT}`, () => expect(page.getByRole("region", { name: "Question from the agent" })).toBeVisible());
  await visit(`#/file/${NS}?path=docs%2Fbudget.xlsx`, () => expect(page.locator('[data-slot="sheet-table"]')).toContainText("Machine"));
  await visit(`#/file/${NS}?path=docs%2Fphoto.png`, () => expect(page.locator('img[data-slot="image-view"]')).toHaveAttribute("src", /^blob:/));
  await visit(`#/file/${NS}?path=docs%2Freport.pdf`, () => expect(page.locator("iframe[title='PDF preview']")).toBeAttached());
  await visit(`#/edit/${NS}?path=docs%2Fplan.md`, () => expect(page.locator(".cm-content")).toBeVisible());
  await visit("#/status", () => expect(page.getByRole("region", { name: "Cloud machine" })).toBeVisible());
  await visit("#/more", () => expect(page.getByRole("button", { name: "Sign out" })).toBeVisible());
});
