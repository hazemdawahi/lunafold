// The Fly seam: providers/ `FlyProvider` is the only Fly Machines API client (machine.md §2, §3.3; architecture.md
// §4.1). esbuild bundles providers/ into dist/main.js (it has no runtime dependencies).
import { createFlyProvider, isSetupProvider } from "../../../providers/src/index.ts";
import type { FlyProviderConfig, SetupFly } from "./types.ts";

/** `fetchFn` is for tests; the provider uses the global fetch otherwise. */
export function flyProvider(config: FlyProviderConfig, fetchFn?: typeof fetch): SetupFly {
  const p = createFlyProvider({
    kind: "fly",
    flyApiToken: config.token,
    flyPlan: config.plan,
    ...(config.app !== undefined ? { flyApp: config.app } : {}),
    ...(config.machineId !== undefined ? { flyMachineId: config.machineId } : {}),
    ...(fetchFn !== undefined ? { fetch: fetchFn } : {}),
  });
  if (!isSetupProvider(p)) throw new Error("internal: the Fly provider has no setup members");
  return p;
}
