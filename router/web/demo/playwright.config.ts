import { defineConfig, devices } from "@playwright/test";

// The demo in a browser (`make demo-check`, which builds it first).
const PORT = Number(process.env.LF_MOCK_PORT ?? 18510);

export default defineConfig({
  testDir: "test",
  outputDir: "test-results",
  workers: 1,
  // As the app's own browser tests (../playwright.config.ts): GitHub's machines stand still at times.
  retries: process.env.CI ? 1 : 0,
  timeout: 60_000,
  expect: { timeout: 15_000 },
  reporter: process.env.CI ? [["list"], ["github"]] : [["list"]],
  use: { baseURL: `http://localhost:${PORT}`, trace: "retain-on-failure", screenshot: "only-on-failure" },
  // Every test on a phone. A laptop's window differs in the page around the app, WebKit in what it lets a page do.
  projects: [
    { name: "chromium-phone", use: { ...devices["Pixel 7"], viewport: { width: 390, height: 844 } } },
    { name: "chromium-laptop", grep: /the three things|Start over/, use: { ...devices["Desktop Chrome"], viewport: { width: 1366, height: 768 } } },
    { name: "webkit-phone", grepInvert: /dark|no screen shows|at every size/, use: { ...devices["iPhone 15"], viewport: { width: 390, height: 844 }, trace: process.platform === "darwin" ? "off" : "retain-on-failure" } },
  ],
  webServer: { command: "node serve.mjs", url: `http://127.0.0.1:${PORT}/seen`, reuseExistingServer: false, timeout: 20_000 },
});
