import { createHash } from "node:crypto";
import { cloudflareTest } from "@cloudflare/vitest-plugin";
import { configDefaults, defineConfig } from "vitest/config";

// wrangler.json lists LUNAFOLD_BOOTSTRAP_SHA256 as a required secret; the plugin takes secrets from the environment.
// Tests bootstrap through the real flow with this obviously fake token (test/helpers/client.ts uses the same string).
export const TEST_BOOTSTRAP_TOKEN = "lfb_" + "test-bootstrap-token-".padEnd(43, "0");
process.env.LUNAFOLD_BOOTSTRAP_SHA256 = createHash("sha256").update(TEST_BOOTSTRAP_TOKEN).digest("hex");

// Tests run inside workerd with the bindings of wrangler.json (CONTROL on SQLite, BUCKET on local R2); storage is
// isolated per test file. router/web/ is B2's own package with its own tests. The machine provider kind is "fly" so
// tests can plug FakeMachineProvider in through setProviderFactory; otherwise the real providers/ factory builds a Fly
// provider without app, machine or token, which fails every call before any request (machine_not_found). The image
// reference has the release form setup records (machine.md §1.1), with an obviously fake digest.
const TEST_IMAGE = "ghcr.io/hazemdawahi/lunafold-machine:0.0.0-test@sha256:" + "ab".repeat(32);

export default defineConfig({
  plugins: [
    cloudflareTest({
      wrangler: { configPath: "./wrangler.json" },
      miniflare: { bindings: { LUNAFOLD_MACHINE_PROVIDER: "fly", LUNAFOLD_MACHINE_IMAGE: TEST_IMAGE } },
    }),
  ],
  test: {
    include: ["test/**/*.test.ts", "src/**/*.test.ts"],
    exclude: [...configDefaults.exclude, "web/**"],
    // Vitest's own limits (5 s a test, 10 s a hook) fail good tests on a busy machine: some tests reach a real limit of
    // the contracts with hundreds of requests, and the first request of a file, usually in its beforeAll, loads the
    // whole Worker. A test that needs more sets its own limit.
    testTimeout: 60_000,
    hookTimeout: 60_000,
  },
});
