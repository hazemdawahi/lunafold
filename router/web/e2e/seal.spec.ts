import { fileURLToPath } from "node:url";
import { build, type Rolldown } from "vite";
import { expect, test } from "./fixtures.ts";

// The seal (contracts/values.md §2) in each browser's own WebCrypto: the cases of test/seal.test.ts, in the page and under
// its CSP. No screen loads the module yet, so it is built here.
test("seals and opens in this browser as Go does", async ({ page }) => {
  const entry = fileURLToPath(new URL("../test/helpers/sealCases.ts", import.meta.url));
  const [bundle] = (await build({
    configFile: false,
    logLevel: "error",
    build: { write: false, target: "es2022", lib: { entry, formats: ["es"] } },
  })) as Rolldown.RolldownOutput[];
  await page.route("**/seal-cases.js", (route) => route.fulfill({ contentType: "text/javascript", body: bundle!.output[0].code }));
  await page.goto("/");
  const results = await page.evaluate(async (url) => {
    const { sealCases } = (await import(url)) as { sealCases: Record<string, () => Promise<void>> };
    const out: Record<string, string> = {};
    for (const [name, run] of Object.entries(sealCases)) out[name] = await run().then(() => "ok", String);
    return out;
  }, "/seal-cases.js");
  expect(Object.keys(results).length).toBeGreaterThan(0);
  for (const [name, result] of Object.entries(results)) expect.soft(result, name).toBe("ok");
});
