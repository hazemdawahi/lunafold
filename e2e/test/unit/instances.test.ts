// The device instances' environments: the runner gets exactly what machine.md §5 lists (plus the harness's test
// switches), and the laptop daemon sees nothing of the harness's own environment, so it cannot reach the owner's
// HOME, ~/.lunafold, ~/.claude or Keychain.
import { readFileSync, rmSync } from "node:fs";
import { join } from "node:path";
import { afterAll, describe, expect, it } from "vitest";
import type { Binaries } from "../../src/binaries.ts";
import { Laptop, Runner } from "../../src/instances.ts";
import { harnessEnv, newRunDir } from "../../src/paths.ts";
import type { BootstrapResult } from "../../src/phone.ts";
import { switchEnv } from "../../src/position.ts";
import { writeStubs } from "../../src/stubs.ts";

const run = newRunDir(harnessEnv().stateDir);
afterAll(() => rmSync(run.dir, { recursive: true, force: true }));

const binaries: Binaries = { lunafold: "/opt/e2e/lunafold", fakeAgent: "/opt/e2e/fake-acp-agent", unixProxy: null, version: "0.0.0", versionJson: true, testHooks: [] };
const stubs = writeStubs(join(run.dir, "stubs"));
const routerUrl = "https://localhost:18900";
const caFile = join(run.dir, "tls", "ca.pem");

describe("device instances", () => {
  it("starts the runner with the environment of machine.md §5 and one fake credential", () => {
    const r = new Runner({ dir: join(run.dir, "m"), logFile: join(run.dir, "runner.log"), binaries, stubs, routerUrl, caFile, machineToken: `lfd_${"A".repeat(43)}` });
    const spec = r.spec(1);
    expect(spec.command).toBe(binaries.lunafold);
    expect(spec.args).toEqual(["runner"]);
    expect(spec.env).toEqual({
      HOME: r.home,
      PATH: `${stubs.binDir}:/usr/bin:/bin:/usr/sbin:/sbin`,
      TMPDIR: r.tmpDir,
      CLAUDE_CODE_TMPDIR: r.tmpDir,
      LUNAFOLD_ROUTER_URL: routerUrl,
      LUNAFOLD_MACHINE_TOKEN: `lfd_${"A".repeat(43)}`,
      ANTHROPIC_API_KEY: "lunafold-e2e-fake-api-key",
      LUNAFOLD_PROVIDER: "local",
      LUNAFOLD_IDLE_EXIT: "600",
      LUNAFOLD_DATA: r.data,
      LUNAFOLD_PATH_MODE: "rewrite",
      LUNAFOLD_LOG_LEVEL: "debug",
      LUNAFOLD_ACP_AGENT_COMMAND: JSON.stringify([binaries.fakeAgent]),
      ...switchEnv(),
      LUNAFOLD_TEST_HOOKS: "1",
      LUNAFOLD_TEST_CA_FILE: caFile,
      LUNAFOLD_TEST_IDLE_PULL_MS: "1000",
      LUNAFOLD_E2E_RUNNER_START: "1",
      HTTPS_PROXY: "http://127.0.0.1:9",
      HTTP_PROXY: "http://127.0.0.1:9",
      NO_PROXY: "127.0.0.1,localhost",
    });
    expect(r.spaceRoot("Demo")).toBe(join(r.data, "work", "Demo"));
  });

  it("gives the laptop daemon only run directories and writes its config.json there", () => {
    const boot: BootstrapResult = {
      deploymentId: "dep_e2e",
      laptop: {
        device: { deviceId: "dev_e2e_laptop", kind: "laptop", name: "e2e-laptop", primary: true, presence: "offline", claudeCodeVersion: null },
        token: `lfd_${"B".repeat(43)}`,
      },
      admin: { token: `lfa_${"C".repeat(43)}` },
      machine: null,
      space: { spaceId: "spc_e2e", name: "Demo", davName: "Demo", caseInsensitive: true, headSeq: 0 },
    };
    const l = new Laptop({ dir: join(run.dir, "l"), logFile: join(run.dir, "daemon.log"), binaries, stubs, routerUrl, caFile, boot, deviceName: "e2e-laptop" });
    const env = l.env();
    expect(Object.keys(env).sort()).toEqual(
      ["CLAUDE_CODE_TMPDIR", "CLAUDE_CONFIG_DIR", "HOME", "HTTPS_PROXY", "HTTP_PROXY", "LUNAFOLD_ACP_AGENT_COMMAND", ...Object.keys(switchEnv()), "LUNAFOLD_TEST_CA_FILE", "LUNAFOLD_TEST_HOOKS", "LUNAFOLD_TEST_SECRETS_DIR", "NO_PROXY", "PATH", "TMPDIR"].sort(),
    );
    for (const k of ["HOME", "CLAUDE_CODE_TMPDIR", "CLAUDE_CONFIG_DIR", "LUNAFOLD_TEST_SECRETS_DIR", "TMPDIR"] as const) expect(env[k]?.startsWith(`${run.dir}/`)).toBe(true);
    expect(l.socketPath).toBe(join(l.home, ".lunafold", "run", "daemon.sock"));

    l.writeConfig();
    const config = JSON.parse(readFileSync(join(l.home, ".lunafold", "config.json"), "utf8")) as Record<string, unknown>;
    expect(config).toMatchObject({
      version: 1,
      routerUrl,
      deploymentId: "dep_e2e",
      deviceId: "dev_e2e_laptop",
      spaces: [{ spaceId: "spc_e2e", path: l.spacePath, name: "Demo" }],
      agents: { claude: { enabled: true, executable: stubs.claude, configDir: l.claudeConfigDir, acpAdapter: "@agentclientprotocol/claude-agent-acp@0.118.1" } },
    });
  });
});
