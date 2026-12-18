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
  retries: 0,
  timeout: 30_000,
  expect: { timeout: 7_000 },
  reporter: [["list"]],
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
  projects: [
    { name: "chromium-phone", use: { ...devices["Pixel 7"] } },
    { name: "webkit-iphone", use: { ...devices["iPhone 15"] } },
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
