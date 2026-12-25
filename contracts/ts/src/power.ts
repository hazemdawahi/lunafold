// Power: stopping and starting an own machine (contracts/power.md). Types of contracts/schema/power.json and the
// normative tables of power.md §2 and §3; the conformance test compares them with contracts/examples/power/.
import type { DeviceId, SessionId, TimestampMs } from "./index.ts";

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
/** A second tag where the copy of a server can have its tags: which server the first one is for (power.md §5.1). */
export const POWER_SERVER_TAG = "lunafold-server";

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

/** `PUT /v1/devices/{id}/start-key` (power.md §8.5); `orderId`: of the KeyOrder it answers, for a laptop's own token. */
export type StartKeyRequest =
  | { provider: "aws"; id: string; region: string; account: string; keyId: string; secret: string; orderId?: string }
  | { provider: "azure"; id: string; tenant: string; keyId: string; secret: string; endsAt: TimestampMs; orderId?: string };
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
  /** Of the KeyOrder that brought this key: the laptop that made it knows it by this (power.md §8.6). */
  orderId?: string;
}

/** Why a machine has no plan (power.md §4). `not_seen`: no laptop of the owner's has seen a home server on its own network. */
export type NoPlan = "provider" | "grouped" | "system_disk" | "no_return" | "ids" | "wifi" | "wake" | "not_seen";
/** How a server is stopped or started (power.md §11.2, §12.1). */
export type PowerWay = "helper" | "computer" | "key";

/** One start, stop, restart or key order; it runs once (power.md §10.2). */
export const POWER_ORDER_PREFIX = "pwr_";

/** A program that an agent started and that belongs to no running session (power.md §11.5). */
export interface PowerProgram {
  name: string;
  since: TimestampMs;
}
/** What is not with the router yet (power.md §11.3). */
export interface PowerLeft {
  files: number;
  bytes: number;
  /** The first ones, once they cannot go there. One that ends in `/` is a folder: nobody knows which files of it. */
  names?: string[];
  /** Names all of them, also those that `names` leaves out. */
  digest?: string;
}
/** `device.status` of a server (power.md §10.1): either `plan` with `planHash`, or `noPlan`. */
export interface PowerReport {
  provider: HostProvider;
  plan?: PowerPlan;
  planHash?: string;
  noPlan?: NoPlan;
  /** The helper may power this host off. */
  off?: true;
  /** The helper may restart this host. */
  restart?: true;
  programs?: PowerProgram[];
}
/** `device.status` of a laptop: one server that it has adopted (power.md §10.1, §13). */
export interface PowerAdopted {
  machineId: DeviceId;
  planHash: string;
}
/** `machine.plans`: one server, for a laptop that may adopt it (power.md §10.1, §13). */
export interface PowerServer {
  name: string;
  plan: PowerPlan;
}

/** `machine.power` (power.md §10.2). */
export interface PowerOrder {
  orderId: string;
  machineId: DeviceId;
  action: PowerAction;
  planHash: string;
  /** The owner's yes to a stop that erases local disks. */
  eraseOK?: true;
  /** By the router's clock; nothing begins after it. */
  notAfter: TimestampMs;
}
/** `machine.power_result`. */
export interface PowerOrderResult {
  orderId: string;
  result: PowerResult;
}

export type KeyAction = "make" | "remove";
/** `machine.key` (power.md §8.6). */
export interface KeyOrder {
  orderId: string;
  machineId: DeviceId;
  planHash: string;
  action: KeyAction;
  notAfter: TimestampMs;
}
/** `machine.key_result`. */
export interface KeyOrderResult extends PowerError {
  orderId: string;
  machineId: DeviceId;
  action: KeyAction;
}

/** `back`: the stop is taken back. */
export type OffStep = "save" | "off" | "restart" | "back";
/** `device.poweroff`: one step of a stop, for the server (power.md §10.3). */
export interface OffOrder {
  orderId: string;
  step: OffStep;
  /** `save`: files may stay behind when they stall: "any", because they wait on its disk, or exactly those of this digest. */
  leftOK?: string;
  /** `save`: the owner's yes to the end of what an agent started. */
  endPrograms?: true;
  /** `off` and `restart`, by the router's clock: the helper is asked nothing after it. */
  notAfter?: TimestampMs;
  /** `restart`: nobody tapped it, so it does not come where anybody else uses the server (§12.3). */
  idle?: true;
}
export const OFF_STATES = ["saving", "saved", "stalled", "not_saved", "busy", "off", "restarting", "no_helper", "refused", "late"] as const;
/** `device.poweroff_state`: how far the server is (power.md §10.3). */
export interface OffState {
  orderId: string;
  step: OffStep;
  state: (typeof OFF_STATES)[number];
  left?: PowerLeft;
  programs?: PowerProgram[];
  /** `busy`: the helper's words (power.md §6.3). */
  reasons?: string[];
}

/** `POST /v1/machines/{id}/stop` (power.md §14). */
export interface PowerStopRequest {
  /** Cut the replies that run. */
  now?: true;
  /** Yes to the end of what is on its local disks. */
  eraseOK?: true;
  /** Yes to the end of what an agent started. */
  endPrograms?: true;
  /** Yes to the loss of exactly the files of this digest. */
  loseLeft?: string;
}

export type MachinePowerState = "on" | "stopping" | "off" | "starting" | "not_started" | "not_stopped";
/** `MachineStatus.power` (power.md §14): a server's power as the router sees it. */
export interface MachinePower {
  state: MachinePowerState;
  since: TimestampMs;
  /** `stopping` only. */
  step?: "reply" | "saving" | "going_off";
  /** This stop or start is a restart. */
  restarting?: true;
  /** Tapped too late to change what goes on; it runs when that has ended. */
  next?: "start" | "stop";
  /** The sessions whose reply it waits for. */
  waitsFor?: SessionId[];
  left?: PowerLeft;
  /** What works right now. */
  can: { start: boolean; stop: boolean; restart: boolean };
  /** The ways that work right now, in their order. */
  by: PowerWay[];
  /** A laptop that could do it is asleep or away. */
  asleep?: true;
  provider: HostProvider;
  noPlan?: NoPlan;
  /** A stop erases local disks, or may; absent: it does not. */
  erases?: "yes" | "unknown";
  programs?: PowerProgram[];
  /** Why the last order did not end as asked. */
  result?: PowerError;
  /** `not_started` only: the server may run all the same, and cost money. */
  mayRun?: true;
  key: StartKeyState;
  /** One tap makes the start key now (power.md §8.6). */
  keyOffer?: true;
  keyError?: PowerError;
}
