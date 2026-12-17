// The one seam through which the router gets a MachineProvider (machine.md §2, §4): providers/ `createProvider`,
// registered at module load (tests may replace it). With LUNAFOLD_MACHINE_PROVIDER=none, or a configuration the factory
// refuses (e.g. `local` without LOCAL_PROVIDER_URL), there is no provider and machine actions answer
// `409 machine_not_configured`.
import type { CreateProvider, MachineProvider, ProviderConfig } from "../../../contracts/ts/src/machine-provider.ts";
import { createProvider } from "../../../providers/src/index.ts";
import type { Env } from "../env.ts";

let factory: CreateProvider | null = null;
let cached: { key: string; provider: MachineProvider | null } | null = null;

export function setProviderFactory(f: CreateProvider | null): void {
  factory = f;
  cached = null;
}

setProviderFactory(createProvider);

export function providerFor(env: Env): MachineProvider | null {
  const kind = env.LUNAFOLD_MACHINE_PROVIDER;
  if (kind === "none" || factory === null) return null;
  const key = [kind, env.FLY_APP_NAME ?? "", env.FLY_MACHINE_ID ?? "", env.FLY_PLAN ?? "", env.LOCAL_PROVIDER_URL ?? ""].join("|");
  if (cached !== null && cached.key === key) return cached.provider;
  const config: ProviderConfig = { kind };
  if (env.FLY_API_TOKEN !== undefined) config.flyApiToken = env.FLY_API_TOKEN;
  if (env.FLY_APP_NAME !== undefined) config.flyApp = env.FLY_APP_NAME;
  if (env.FLY_MACHINE_ID !== undefined) config.flyMachineId = env.FLY_MACHINE_ID;
  if (env.FLY_PLAN !== undefined) config.flyPlan = env.FLY_PLAN;
  if (env.LOCAL_PROVIDER_URL !== undefined) config.localProviderUrl = env.LOCAL_PROVIDER_URL;
  let provider: MachineProvider | null;
  try {
    provider = factory(config);
  } catch (err) {
    // The factory refuses a kind or configuration it cannot build (TypeError): the deployment has no usable machine.
    console.error(`machine provider ${kind}: ${err instanceof Error ? err.message : String(err)}`);
    provider = null;
  }
  cached = { key, provider };
  return provider;
}
