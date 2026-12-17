// Own Linux machine (machine.md §6): a Docker container on the owner's host, always on. The router answers
// `machine_always_on` / `not_supported` for kind "own" itself; these methods only keep the interface honest.
import { systemClock, type Clock } from "./clock.ts";
import { ProviderError, type MachineProvider, type ProviderStatus, type SizeOption } from "./contracts.ts";

export class OwnProvider implements MachineProvider {
  readonly kind = "own" as const;

  constructor(private readonly clock: Clock = systemClock) {}

  async status(): Promise<ProviderStatus> {
    return {
      state: "always_on",
      providerState: "always_on",
      region: null,
      size: null,
      image: null,
      updatedAt: this.clock.now(),
      lastExit: null,
    };
  }

  /** Already running: start is idempotent, so there is nothing to do. */
  async start(): Promise<void> {}

  async stop(): Promise<void> {
    throw new ProviderError("invalid_state", "stop the machine: an own machine is always on; stop its container on the host");
  }

  async resize(): Promise<void> {
    throw new ProviderError("invalid_state", "resize the machine: an own machine is not resized by Lunafold");
  }

  async sizes(): Promise<SizeOption[]> {
    return [];
  }
}
