// The end of a run without sessions of our own (D-1131): it fails when an agent was started on any of its devices, and says
// where. Every other run in this position ends with the same look, and finds nothing.
import { execFileSync } from "node:child_process";
import { mkdirSync, rmSync } from "node:fs";
import { expect, it } from "vitest";
import { harnessEnv } from "../src/paths.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate } from "../src/use-stack.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);

it.skipIf(gate.binaries === null)("a run in which an agent was started fails at its end", async () => {
  const s = await startStack({ env, binaries: gate.binaries });
  const folder = `${s.runDir}/an-agent-here`;
  mkdirSync(folder);
  // What the daemon and the server would start.
  for (const vars of [s.laptop!.env(), s.runner!.spec(1).env]) {
    const [command, ...args] = JSON.parse(vars.LUNAFOLD_ACP_AGENT_COMMAND!) as string[];
    expect(() => execFileSync(command!, args, { cwd: folder }), "it ends with an error").toThrow();
    expect(vars).not.toHaveProperty("LUNAFOLD_SESSIONS");
    expect(vars).not.toHaveProperty("ANTHROPIC_API_KEY");
  }
  const failed = await s.stop().then(() => null, (err: unknown) => err as AggregateError);
  expect(failed?.errors.map(String)).toEqual([expect.stringMatching(/Lunafold started an agent.*an-agent-here\n.*an-agent-here$/)]);
  rmSync(s.runDir, { recursive: true, force: true }); // kept, as of every failed run
});
