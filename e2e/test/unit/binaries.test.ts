// The scenario gate: `lunafold version --json` (need N5) tells which test switches a binary honours; scenarios start
// the binaries only when every switch is there.
import { chmodSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterAll, describe, expect, it } from "vitest";
import { missingNeeds, probeTestHooks, REQUIRED_TEST_HOOKS } from "../../src/binaries.ts";

const dir = mkdtempSync(join(tmpdir(), "lunafold-e2e-probe-test-"));
afterAll(() => rmSync(dir, { recursive: true, force: true }));

function fakeLunafold(name: string, script: string): string {
  const p = join(dir, name);
  writeFileSync(p, `#!/bin/sh\n${script}\n`);
  chmodSync(p, 0o755);
  return p;
}

describe("scenario gate", () => {
  it("reads the version and the test switches from lunafold version --json under LUNAFOLD_TEST_HOOKS=1", async () => {
    const bin = fakeLunafold(
      "json",
      `[ "$1 $2" = "version --json" ] || exit 2
if [ "$LUNAFOLD_TEST_HOOKS" = 1 ]; then echo '{"version":"1.2.3","testHooks":["power","network"]}'; else echo '{"version":"1.2.3","testHooks":[]}'; fi`,
    );
    expect(await probeTestHooks(bin)).toEqual({ version: "1.2.3", versionJson: true, testHooks: ["power", "network"] });
  });

  it("treats a binary without version --json as having no switches", async () => {
    const bin = fakeLunafold("plain", 'echo "lunafold 0.0.0-dev"');
    expect(await probeTestHooks(bin)).toEqual({ version: "0.0.0-dev", versionJson: false, testHooks: [] });
  });

  it("names N5 first, then every switch the binary lacks", () => {
    const all = Object.keys(REQUIRED_TEST_HOOKS);
    const none = missingNeeds({ versionJson: false, testHooks: [] });
    expect(none[0]).toMatch(/^N5 /);
    expect(none.slice(1)).toEqual(Object.values(REQUIRED_TEST_HOOKS));
    expect(missingNeeds({ versionJson: true, testHooks: ["power", "network"] })).toEqual(
      all.filter((h) => h !== "power" && h !== "network").map((h) => REQUIRED_TEST_HOOKS[h]),
    );
    expect(missingNeeds({ versionJson: true, testHooks: all })).toEqual([]);
  });
});
