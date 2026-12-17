// The local provider server (machine.md §5) driven by the router's own client, providers/src/local.ts, with a
// stand-in runner process.
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterAll, afterEach, beforeAll, describe, expect, it } from "vitest";
import { flySizeOptions } from "../../../contracts/ts/src/machine-provider.ts";
import { LocalProvider } from "../../../providers/src/local.ts";
import { harnessEnv, port, E2E_ROOT } from "../../src/paths.ts";
import { LocalProviderServer, type ProviderServerOptions } from "../../src/provider-server.ts";
import { waitFor } from "../../src/wait.ts";

const STANDIN = join(E2E_ROOT, "test", "fixtures", "standin-runner.mjs");
const providerPort = port(harnessEnv().portBase, "testProvider");

let dir: string;
let server: LocalProviderServer | null = null;

beforeAll(() => {
  dir = mkdtempSync(join(tmpdir(), "lunafold-e2e-provider-"));
});
afterAll(() => {
  rmSync(dir, { recursive: true, force: true });
});
afterEach(async () => {
  await server?.close();
  server = null;
});

function reports(name: string): { pid: number; env: Record<string, string> }[] {
  try {
    return readFileSync(join(dir, name), "utf8").trim().split("\n").filter(Boolean).map((l) => JSON.parse(l) as { pid: number; env: Record<string, string> });
  } catch {
    return [];
  }
}

async function serve(mode: string, extra: Partial<ProviderServerOptions> = {}): Promise<{ client: LocalProvider; report: string }> {
  const report = `${mode}-${Date.now()}.jsonl`;
  server = new LocalProviderServer({
    port: providerPort,
    startGraceMs: 150,
    stopTimeoutMs: 2_000,
    runner: (n) => ({
      command: process.execPath,
      args: [STANDIN],
      cwd: dir,
      logFile: join(dir, "runner.log"),
      env: {
        PATH: "/usr/bin:/bin",
        HOME: join(dir, "home"),
        LUNAFOLD_PROVIDER: "local",
        LUNAFOLD_START: String(n),
        STANDIN_MODE: mode,
        STANDIN_REPORT: join(dir, report),
        STANDIN_MARKER: join(dir, `${report}.marker`),
      },
    }),
    ...extra,
  });
  await server.listen();
  return { client: new LocalProvider({ url: server.url }), report };
}

describe("local provider server", () => {
  it("starts the runner with its environment, follows the process and stops it with SIGTERM", async () => {
    const { client, report } = await serve("serve");
    expect((await client.status()).state).toBe("stopped");
    await client.start();
    const st = await client.status();
    expect(st.state).toBe("started");
    expect(st.lastExit).toBeNull();
    expect(st.size).toBeNull();
    const [first] = reports(report);
    expect(first?.env.LUNAFOLD_PROVIDER).toBe("local");
    expect(first?.env.LUNAFOLD_START).toBe("1");
    expect(first?.env.HOME).toBe(join(dir, "home"));
    // A second start while started is a no-op: still one process.
    await client.start();
    expect(reports(report)).toHaveLength(1);

    await client.stop();
    const stopped = await client.status();
    expect(stopped.state).toBe("stopped");
    expect(stopped.lastExit?.exitCode).toBe(0);
    expect(server?.requests.map((r) => `${r.method} ${r.path}`)).toContain("POST /stop");
  });

  it("reports an idle exit as stopped with exit code 0", async () => {
    const { client, report } = await serve("idle-exit");
    await client.start();
    const st = await waitFor("idle exit", async () => {
      const s = await client.status();
      return s.state === "stopped" ? s : undefined;
    }, { timeoutMs: 5_000 });
    expect(st.lastExit?.exitCode).toBe(0);
    expect(reports(report)).toHaveLength(1);
  });

  it("reports a crashed runner as failed, so start fails with machine_crashed", async () => {
    const { client, report } = await serve("crash");
    await expect(client.start()).rejects.toMatchObject({ code: "machine_crashed" });
    const st = await client.status();
    expect(st.state).toBe("failed");
    expect(st.lastExit).toMatchObject({ exitCode: 3, oomKilled: false });
    expect(reports(report)).toHaveLength(1);
    // Stopping a failed machine is a no-op that LocalProvider accepts.
    await client.stop();
  });

  it("starts a failed machine again", async () => {
    const { client, report } = await serve("crash-once");
    await expect(client.start()).rejects.toMatchObject({ code: "machine_crashed" });
    await client.start();
    const st = await client.status();
    expect(st.state).toBe("started");
    expect(st.lastExit?.exitCode).toBe(3);
    expect(reports(report)).toHaveLength(2);
    await client.stop();
    expect((await client.status()).state).toBe("stopped");
  });

  it("kills a runner that ignores SIGTERM after the stop timeout and reports it failed", async () => {
    const { client } = await serve("ignore-term", { stopTimeoutMs: 500 });
    await client.start();
    await client.stop();
    const st = await client.status();
    expect(st.state).toBe("failed");
    expect(st.lastExit?.exitCode).toBe(137);
  });

  it("starts again once a stopping runner is gone", async () => {
    const { client, report } = await serve("serve", { stopTimeoutMs: 2_000 });
    await client.start();
    const s = server;
    if (s === null) throw new Error("no server");
    const stopping = fetch(`${s.url}/stop`, { method: "POST" });
    await stopping;
    await client.start();
    expect((await client.status()).state).toBe("started");
    expect(reports(report)).toHaveLength(2);
    await client.stop();
  });

  it("resizes only a stopped machine, reports the SizeOption and answers errors with the envelope", async () => {
    const { client } = await serve("serve");
    await client.resize("medium");
    const size = (await client.status()).size;
    expect(size).toEqual(flySizeOptions(1, "paid").find((s) => s.id === "medium"));
    await client.start();
    await expect(client.resize("large")).rejects.toMatchObject({ code: "invalid_state" });
    expect((await client.status()).size?.id).toBe("medium");
    await client.stop();
    const base = server?.url ?? "";
    const code = async (r: Response) => ((await r.json()) as { error: { code: string; retryable: boolean } }).error;
    const bad = await fetch(`${base}/resize`, { method: "POST", body: JSON.stringify({ size: "huge" }) });
    expect(bad.status).toBe(422);
    expect(await code(bad)).toEqual({ code: "provider_error", message: "size must be small, medium or large", retryable: false });
    const notJson = await fetch(`${base}/resize`, { method: "POST", body: "{" });
    expect(notJson.status).toBe(400);
    const wrongMethod = await fetch(`${base}/start`);
    expect(wrongMethod.status).toBe(405);
    expect(wrongMethod.headers.get("allow")).toBe("POST");
    const missing = await fetch(`${base}/destroy`, { method: "POST" });
    expect(missing.status).toBe(404);
    expect((await code(missing)).code).toBe("provider_error");
  });
});
