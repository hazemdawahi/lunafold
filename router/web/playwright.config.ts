import { defineConfig, devices } from "@playwright/test";

// Browser tests against the mock router (e2e/mock/server.ts) serving the built page. Run `npm run build` first.
// One worker: the tests share the mock router's state and reset it before each test.

// LF_MOCK_PORT moves the mock router to another port (e2e/mock/server.ts reads it from the inherited environment).
const PORT = Number(process.env.LF_MOCK_PORT ?? 18510);

export default defineConfig({
  testDir: "e2e",
  testMatch: "**/*.spec.ts",
  fullyParallel: false,
  workers: 1,
  // GitHub's machines stand still at times, and many tests look at single frames: a red one gets one more try there. The run
  // names each test that needed it ("flaky") and keeps its trace.
  retries: process.env.CI ? 1 : 0,
  timeout: 30_000,
  expect: { timeout: 7_000 },
  reporter: process.env.CI ? [["list"], ["github"]] : [["list"]],
  outputDir: "test-results",
  use: {
    // localhost, not 127.0.0.1: WebAuthn needs a domain as the relying party id.
    baseURL: `http://localhost:${PORT}`,
    serviceWorkers: "block",
    // A failed test leaves its trace and a screenshot in test-results/, which CI uploads (ci.yml, web job). No
    // video: recording every test to keep the failed ones costs too much, and the trace has the page's frames.
    trace: "retain-on-failure",
    screenshot: "only-on-failure",
  },
  // The phone projects run every spec but the laptop ones; `*.laptop.spec.ts` runs at laptop size (the sidebar layout).
  projects: [
    { name: "chromium-phone", testIgnore: "**/*.laptop.spec.ts", use: { ...devices["Pixel 7"] } },
    // No trace on a Mac: there WebKit keeps the frames of each one in graphics memory, up to 400 MB for one test, and never
    // gives them back. CI runs on Linux and has them.
    { name: "webkit-iphone", testIgnore: "**/*.laptop.spec.ts", use: { ...devices["iPhone 15"], trace: process.platform === "darwin" ? "off" : "retain-on-failure" } },
    { name: "chromium-laptop", testMatch: "**/*.laptop.spec.ts", use: { ...devices["Desktop Chrome"], viewport: { width: 1440, height: 900 } } },
  ],
  webServer: {
    command: "node e2e/mock/server.ts",
    url: `http://127.0.0.1:${PORT}/__mock/health`,
    reuseExistingServer: false,
    stdout: "pipe",
    stderr: "pipe",
    timeout: 20_000,
  },
});
