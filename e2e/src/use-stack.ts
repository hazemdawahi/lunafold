import { afterAll, beforeAll, beforeEach } from "vitest";
import { ensureBinaries, missingNeeds, type Binaries } from "./binaries.ts";
import type { HarnessEnv } from "./paths.ts";
import type { Stack } from "./stack.ts";

export interface ScenarioGate {
  /** null when the binaries miss a need: the scenario must not start them. */
  binaries: Binaries | null;
  missing: string[];
}

/**
 * Builds the binaries and probes their test switches. Missing switches skip the scenario (the reason lists the
 * needs), or fail it with LUNAFOLD_E2E_REQUIRE_SCENARIOS=1.
 */
export async function scenarioGate(env: HarnessEnv): Promise<ScenarioGate> {
  const binaries = await ensureBinaries(env);
  const missing = missingNeeds(binaries);
  if (missing.length === 0) return { binaries, missing };
  if (env.requireScenarios) throw new Error(`LUNAFOLD_E2E_REQUIRE_SCENARIOS=1 but ${binaries.lunafold} misses: ${missing.join("; ")}`);
  return { binaries: null, missing };
}

/**
 * One stack per test file: started in beforeAll, torn down in afterAll (also after a failed start). A failing test or
 * hook keeps the run directory for its logs. The getter throws until the stack is up.
 */
export function useStack(start: () => Promise<Stack>): () => Stack {
  let stack: Stack | null = null;
  beforeAll(async () => {
    stack = await start();
  });
  beforeEach((ctx) => {
    ctx.onTestFailed(() => stack?.markFailed());
  });
  afterAll(async ({}, suite) => {
    if (suite.result?.state === "fail") stack?.markFailed(); // a beforeAll of the file: its tests are skipped, none of them fails
    await stack?.stop();
  });
  return () => {
    if (stack === null) throw new Error("the stack did not start");
    return stack;
  };
}
