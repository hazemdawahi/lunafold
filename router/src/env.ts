import type { Plan, ProviderKind, StorageKind } from "../../contracts/ts/src/index.ts";
import type { Blobs, Control } from "./index.ts";

/** Worker bindings, vars and secrets (contracts/config.md §4). Only the router reads them; B2 and B3 never do. */
export interface Env {
  CONTROL: DurableObjectNamespace<Control>;
  /** The router's own storage (state.md §2.4): bound where a deployment has it, or had it before its bucket. */
  BLOBS?: DurableObjectNamespace<Blobs>;
  /** Present when `LUNAFOLD_STORAGE` is `r2`. */
  BUCKET?: R2Bucket;
  ASSETS: Fetcher;
  LUNAFOLD_PLAN: Plan;
  LUNAFOLD_ORIGIN: string;
  LUNAFOLD_RP_ID: string;
  LUNAFOLD_STORAGE: StorageKind;
  LUNAFOLD_MACHINE_PROVIDER: ProviderKind | "none";
  /** Exactly `on`: sessions of our own (config.md §3); any other value, or none, means off. */
  LUNAFOLD_SESSIONS?: string;
  /** Exactly `on`, for tests alone: the separate way for very large files is awake (config.md §3). Any other value, or none: asleep. */
  LUNAFOLD_BIG_FILES?: string;
  /** Tests only: what is awake of the features that this version does not have (launch.md §2). Setup never writes it. */
  LUNAFOLD_AWAKE?: string;
  LUNAFOLD_ZONE_BODY_LIMIT_BYTES?: string;
  LUNAFOLD_WEBDAV_PUT_MAX_BYTES?: string;
  FLY_APP_NAME?: string;
  FLY_MACHINE_ID?: string;
  FLY_REGION?: string;
  FLY_PLAN?: Plan;
  LOCAL_PROVIDER_URL?: string;
  LOCAL_PUSH_URL?: string;
  /**
   * Image reference setup recorded (`ghcr.io/hazemdawahi/lunafold-machine:<version>@sha256:<digest>`), compared with
   * `ProviderStatus.image` (machine.md §1.1, SEC-12). Not in config.md §4: B1 contract issue; optional.
   */
  LUNAFOLD_MACHINE_IMAGE?: string;
  /** SHA-256 of this release's `deploy/install.sh`, for the line that a person pastes on a new server (machine.md §6.6). */
  LUNAFOLD_INSTALL_SHA256?: string;
  S3_ENDPOINT?: string;
  S3_BUCKET?: string;
  S3_REGION?: string;
  LUNAFOLD_BOOTSTRAP_SHA256: string;
  /** The newest proof that a new computer's owner holds this account (auth.md §4.7). */
  LUNAFOLD_JOIN_SHA256?: string;
  FLY_API_TOKEN?: string;
  S3_ACCESS_KEY_ID?: string;
  S3_SECRET_ACCESS_KEY?: string;
  /** Seals the start keys (power.md §8.2); without it the router takes none. */
  LUNAFOLD_START_KEY_SECRET?: string;
}

type RouterEnv = Env;

// Types `env` and `exports` from "cloudflare:workers" (tests use both) after the router's Env and main module.
declare global {
  namespace Cloudflare {
    interface Env extends RouterEnv {}
    interface GlobalProps {
      mainModule: typeof import("./index.ts");
      durableNamespaces: "Control" | "Blobs";
    }
  }
}
