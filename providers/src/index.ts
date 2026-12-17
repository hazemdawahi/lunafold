// @lunafold/providers: MachineProvider implementations (machine.md §2-§6). The router and setup build providers only
// through createProvider (CreateProvider in contracts/ts/src/machine-provider.ts).
import type { CreateProvider, MachineProvider, MachineProviderSetup, ProviderConfig } from "./contracts.ts";
import { FlyProvider } from "./fly/provider.ts";
import { LocalProvider } from "./local.ts";
import { OwnProvider } from "./own.ts";

export { systemClock, type Clock } from "./clock.ts";
export { CAPACITY_FIX } from "./errors.ts";
export { FLY_API_BASE } from "./fly/api.ts";
export { FlyProvider, type FlyProviderOptions } from "./fly/provider.ts";
export { REGION_MULTIPLIERS, regionMultiplier } from "./fly/sizes.ts";
export { LocalProvider, type LocalProviderOptions } from "./local.ts";
export { OwnProvider } from "./own.ts";

/** The factory the router and setup call. Throws TypeError for a kind it cannot build (e.g. `none`). */
export function createProvider(config: ProviderConfig): MachineProvider {
  switch (config.kind) {
    case "fly":
      return createFlyProvider(config);
    case "own":
      return new OwnProvider();
    case "local":
      if (!config.localProviderUrl) throw new TypeError("the local provider needs localProviderUrl (LOCAL_PROVIDER_URL)");
      return new LocalProvider({ url: config.localProviderUrl, fetch: config.fetch });
    default:
      throw new TypeError(`unknown machine provider kind ${JSON.stringify((config as { kind: unknown }).kind)}`);
  }
}

createProvider satisfies CreateProvider;

/** The Fly provider with its setup members (MachineProviderSetup) for `lunafold init` (C2). */
export function createFlyProvider(config: ProviderConfig): FlyProvider {
  return new FlyProvider({
    token: config.flyApiToken,
    app: config.flyApp,
    machineId: config.flyMachineId,
    plan: config.flyPlan,
    fetch: config.fetch,
  });
}

/** True for providers with the setup-only members (today only Fly). */
export function isSetupProvider(p: MachineProvider): p is MachineProvider & MachineProviderSetup {
  return p instanceof FlyProvider;
}
