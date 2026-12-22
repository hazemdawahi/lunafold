// Power: stopping and starting an own machine (contracts/power.md). Types of contracts/schema/power.json and the
// normative tables of power.md §2 and §3; the conformance test compares them with contracts/examples/power/.
import type { DeviceId, TimestampMs } from "./index.ts";

/** Where a machine's host runs; `other`: Lunafold neither stops nor starts it. */
export type HostProvider = "aws" | "gcp" | "azure" | "hetzner" | "digitalocean" | "home" | "other";
/** Whether a stop erases disks. */
export type LocalDisks = "yes" | "no" | "unknown";
/** The network card's setting for the magic packet; `no`: the card cannot. */
export type WakeSetting = "on" | "off" | "no" | "unknown";
/** A power-off from inside the host; `checked`: power.md §6.1 decides per host. */
export type InsideRule = "never" | "checked";
export type PowerAction = "read" | "start" | "stop";
/** `stopping_billed`, `stopped_billed`: Azure, shut down but not deallocated, so still at full price. */
export type ServerState = "running" | "starting" | "stopping" | "stopped" | "stopping_billed" | "stopped_billed" | "gone" | "unknown";
/** How a read, a start or a stop ended (power.md §3). A reader takes a class it does not know as `failed`. */
export const POWER_CLASSES = [
  "ok",
  "already",
  "busy",
  "not_signed_in",
  "not_allowed",
  "not_found",
  "not_tagged",
  "no_capacity",
  "protected",
  "would_erase",
  "too_many_rights",
  "not_adopted",
  "no_tool",
  "no_way",
  "unreachable",
  "timeout",
  "failed",
] as const;
export type PowerClass = (typeof POWER_CLASSES)[number];

/** The tag key a server carries at its provider; the value is the machine's device id (power.md §5.1). */
export const POWER_TAG = "lunafold";

export interface HostCard {
  name: string;
  mac: string;
  /** IPv4 with its prefix length. */
  ip: string;
  gatewayMac?: string;
  wired: boolean;
  wake: WakeSetting;
}
/** `lunafold runner facts` (power.md §1). */
export interface HostFacts {
  provider: HostProvider;
  id?: string;
  region?: string;
  zone?: string;
  project?: string;
  account?: string;
  spot?: true;
  grouped?: true;
  systemDiskLocal?: true;
  /** Lunafold is there again by itself after the server's next start (power.md §1.5). */
  comesBack?: true;
  /** The provider's name for the kind of server, where that can bring local disks. */
  size?: string;
  localDisks: LocalDisks;
  model?: string;
  card?: HostCard;
  at: TimestampMs;
}
/** What a laptop has to know to stop and start one machine: which server it is, and what a stop does there (power.md §4). */
export interface PowerPlan {
  machineId: DeviceId;
  provider: Exclude<HostProvider, "other">;
  id?: string;
  region?: string;
  zone?: string;
  project?: string;
  account?: string;
  size?: string;
  localDisks: LocalDisks;
  card?: HostCard;
}
export interface PowerError {
  class: PowerClass;
  /** The provider's own words, without secrets. */
  message: string;
}
export interface PowerResult extends PowerError {
  machineId: DeviceId;
  action: PowerAction;
  state: ServerState;
  at: TimestampMs;
}

export interface PowerProvider {
  provider: HostProvider;
  name: string;
  /** The provider's command line tool; "" for none. */
  tool: string;
  inside: InsideRule;
  startKey: boolean;
  /** What the owner reads about the bill of a stopped server; "" for nothing to say. */
  stopped: string;
}
export interface PowerProviders {
  providers: PowerProvider[];
  /** What the owner reads before a stop with these `localDisks`. */
  erases: { yes: string; unknown: string };
}
const saves = (name: string) => `${name} bills no computing time while it is stopped, only its disks and any fixed address. What you reserved stays billed.`;
const savesNothing = (name: string) => `${name} bills this server until you delete it, on or off.`;
export const POWER_PROVIDERS: PowerProviders = {
  providers: [
    { provider: "aws", name: "AWS", tool: "aws", inside: "never", startKey: true, stopped: saves("AWS") },
    { provider: "gcp", name: "Google Cloud", tool: "gcloud", inside: "checked", startKey: false, stopped: saves("Google Cloud") },
    { provider: "azure", name: "Azure", tool: "az", inside: "never", startKey: true, stopped: saves("Azure") },
    { provider: "hetzner", name: "Hetzner", tool: "hcloud", inside: "checked", startKey: false, stopped: savesNothing("Hetzner") },
    { provider: "digitalocean", name: "DigitalOcean", tool: "doctl", inside: "checked", startKey: false, stopped: savesNothing("DigitalOcean") },
    { provider: "home", name: "Home", tool: "", inside: "checked", startKey: false, stopped: "" },
  ],
  erases: {
    yes: "Stopping it erases its local disks.",
    unknown: "Stopping it erases its local disks, if it has any.",
  },
};

export interface PowerErrorWord {
  match: string;
  class: PowerClass;
}
export type PowerErrors = Partial<Record<HostProvider, PowerErrorWord[]>>;

/** The providers a start key exists for (power.md §8). */
export type StartKeyProvider = "aws" | "azure";
const words = (cls: PowerClass, ...matches: string[]): PowerErrorWord[] => matches.map((match) => ({ match, class: cls }));
/** The two lists of contracts/examples/power/PowerErrors.json that the router needs; Go's `PowerErrors` holds all. */
export const POWER_ERRORS: Record<StartKeyProvider, PowerErrorWord[]> = {
  aws: [
    ...words("unreachable", "RequestLimitExceeded"),
    ...words("not_allowed", "UnauthorizedOperation", "AccessDenied"),
    ...words("not_found", "InvalidInstanceID"),
    ...words("busy", "IncorrectInstanceState"),
    ...words("no_capacity", "Insufficient", "LimitExceeded"),
    ...words("protected", "OperationNotPermitted"),
    ...words("no_way", "UnsupportedOperation"),
    ...words("not_signed_in", "AuthFailure", "InvalidClientTokenId", "SignatureDoesNotMatch", "ExpiredToken", "RequestExpired"),
    ...words("not_signed_in", "UnrecognizedClient", "MissingAuthenticationToken", "IncompleteSignature"),
    ...words("not_signed_in", "Unable to locate credentials", "SSO", "Token has expired", "aws login", "config profile"),
    ...words("unreachable", "Could not connect", "timeout on endpoint", "Connection was closed", "SSL validation failed"),
    ...words("unreachable", "Unavailable", "InternalError", "InternalFailure", "ServerInternal"),
  ],
  azure: [
    ...words("not_allowed", "AuthorizationFailed"),
    ...words("not_found", "NotFound"),
    ...words("no_capacity", "AllocationFailed", "Overconstrained", "SkuNotAvailable", "QuotaExceeded", "quota"),
    ...words("protected", "ScopeLocked"),
    ...words("busy", "AnotherOperationInProgress", "another operation is in progress", "ongoing operation", "OperationPreempted"),
    ...words("busy", "Conflict", "RetryableError"),
    ...words("no_way", "OperationNotAllowed"),
    ...words("unreachable", "temporarily_unavailable"),
    ...words("not_signed_in", "az login", "AADSTS", "InvalidAuthenticationToken", "ExpiredAuthenticationToken"),
    ...words("not_signed_in", "AuthenticationFailed", "invalid_client", "Subscription '"),
    ...words("unreachable", "TooManyRequests", "ServiceUnavailable", "InternalServerError", "GatewayTimeout", "ServerTimeout"),
    ...words("unreachable", "HTTPSConnection"),
  ],
};
/** The class of a provider's error: the first word of its list that `text` holds, white space as single spaces, else `failed`. */
export function classifyPower(provider: StartKeyProvider, text: string): PowerClass {
  const t = text.replace(/\s+/g, " ");
  return POWER_ERRORS[provider].find((w) => t.includes(w.match))?.class ?? "failed";
}

/** `PUT /v1/devices/{id}/start-key` (power.md §8.5). */
export type StartKeyRequest =
  | { provider: "aws"; id: string; region: string; account: string; keyId: string; secret: string }
  | { provider: "azure"; id: string; tenant: string; keyId: string; secret: string; endsAt: TimestampMs };
export type StartKeyState = "none" | "checking" | "ready" | "failed";
/** What a client may know about a start key: never the key or its id. */
export interface StartKeyStatus {
  state: StartKeyState;
  provider?: StartKeyProvider;
  id?: string;
  addedAt?: TimestampMs;
  checkedAt?: TimestampMs;
  /** Azure: the client secret stops working. */
  endsAt?: TimestampMs;
  /** The last failed check. */
  error?: PowerError;
}
