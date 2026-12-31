// Signed changes (contracts/state.md §18.2) at the real hub under wrangler dev, by a small client in Go with real keys:
// app/internal/hubtest, which says each step.
import { execFile } from "node:child_process";
import { writeFileSync } from "node:fs";
import { join } from "node:path";
import { promisify } from "node:util";
import { describe, expect, it } from "vitest";
import { REPO_ROOT } from "../src/paths.ts";
import { startStack } from "../src/stack.ts";
import { useStack } from "../src/use-stack.ts";

/** Each has a hub of its own, for each makes the first list there. */
const TESTS = {
  TestSignedChangesAtTheHub: "a Go client commits signed changes, reads them back and hears each refusal",
  TestTheTestHubAnswersAsTheRealOne: "the hub of the Go tests answers as this one, story by story",
};

describe.each(Object.entries(TESTS))("%s", (name, what) => {
  const stack = useStack(() => startStack({ runner: null }));

  it(what, async () => {
    const s = stack();
    const hub = join(s.runDir, "hub.json");
    writeFileSync(
      hub,
      JSON.stringify({ url: s.router.url, caFile: s.certs.caCertPath, workspace: s.boot.deploymentId, spaceId: s.space.spaceId, deviceId: s.boot.laptop.device.deviceId, token: s.boot.laptop.token }),
      { mode: 0o600 },
    );
    const run = promisify(execFile)("go", ["test", "-count=1", "-timeout=8m", "-v", "-run", `^${name}$`, "./internal/hubtest/"], {
      cwd: join(REPO_ROOT, "app"),
      env: { ...process.env, LUNAFOLD_TEST_HUB: hub },
    });
    const { stdout } = await run.catch((e: { stdout: string; stderr: string }) => {
      throw new Error(`${e.stdout}\n${e.stderr}`.slice(-12000));
    });
    expect(stdout).toContain(`--- PASS: ${name}`);
    expect(stdout).not.toContain("--- SKIP");
  }, 600_000);
});
