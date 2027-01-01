// What travels around the list of machines (trust.md §10 to §17): the token, the lists, the steps of a join, and what setup says
// to a server over SSH. app/internal/contract/trustwire.go is the Go side, contracts/schema/trust.json the schema.
import type {
  Arch,
  Bytes,
  DeploymentId,
  Device,
  DeviceId,
  DeviceName,
  DeviceToken,
  Os,
  Plan,
  RelPath,
  Semver,
  Sha256,
  Space,
  SpaceId,
  TimestampMs,
} from "./index.ts";
import type { JoinProof } from "./join.ts";
import type { MachineYes, Signed } from "./signed.ts";
import type { SealKey } from "./values.ts";

/** Purpose `token`. The body of `POST /v1/trust/token` is the Signed (§10.2). */
export interface TokenText {
  /** The hub's own host, so that a false hub cannot use it at the real one. */
  host: string;
  /** The clock of the machine; after `clock` the hub's `now`. */
  at: TimestampMs;
  /** 16 random bytes. */
  nonce: string;
}
export interface TokenAnswer {
  token: DeviceToken;
  device: Device;
}

/** `GET /v1/trust?after=<n>` and `GET /v1/join-requests/{id}/trust?after=<n>` (§11.1). */
export interface ListsAnswer {
  lists: Signed[];
  /** Ask again after the last one. */
  more?: true;
}

/** `POST /v1/join-requests` with a list of machines (§15.1). The answer is a JoinOpenResponse. */
export interface JoinAsk {
  os: Os;
  arch: Arch;
  appVersion: Semver;
  /** SHA-256 of the claim, which opens the steps of this request. */
  claimSha256: Sha256;
  accountProof: JoinProof;
  roomBytes?: Bytes;
}

/** Step `commit`, by the new computer: its keys, and the hash that binds them to a random number (§4.2). */
export interface JoinCommit {
  name: DeviceName;
  day: string;
  seal: SealKey;
  commit: Sha256;
}
/** Step `answer`, by the computer that is on: its newest list and 32 random bytes. */
export interface JoinAnswer {
  list: Signed;
  nonce: string;
}
/** Step `open`, by the new computer: the random number behind `commit`. */
export interface JoinOpen {
  nonce: string;
}
/** Step `ready`, by the new computer: purpose `join-ready`, its text a JoinReadyText. */
export interface JoinReady {
  ready: Signed;
}
export interface JoinReadyText {
  /** Absent: it cannot say yes. */
  yes?: MachineYes;
  /** Where each space will lie there, as far as it is known. */
  folders: Record<SpaceId, string>;
  /** Somebody else manages it, so it gets no .env values (values.md §12.4). */
  apart?: "managed" | "shared";
  /** The computer that this one was before it lost its keys. */
  was?: DeviceId;
}
/** Step `no`, by either side. */
export interface JoinNo {
  why: "number" | "person" | "code";
}

/** `GET /v1/join-requests/{id}` (§15.2). Only the steps count, and each side checks them itself. */
export interface JoinView {
  /** `in`: a list names `deviceId` with the day key of `commit`. */
  state: "asks" | "in" | "no" | "ended";
  expiresAt: TimestampMs;
  deviceId: DeviceId;
  /** The computers that are on. */
  on: DeviceName[];
  /** Those of `on` that are a Mac or a Windows PC, where Lunafold's icon can be. Absent from an older hub. */
  icon?: DeviceName[];
  answeredBy?: DeviceId;
  steps: { commit?: JoinCommit; answer?: JoinAnswer; open?: JoinOpen; ready?: JoinReady; no?: JoinNo };
  /** These five only with `in`, as in JoinDeviceResponse. */
  space?: Space;
  place?: RelPath | null;
  plan?: Plan;
  madeOn?: DeviceName;
  madeAt?: TimestampMs;
}

/** What `lunafold runner keys` says over SSH (§17). */
export interface RunnerKeys {
  v: 1;
  day: string;
  seal: SealKey;
  hostname: string;
  /** Of the list that the server has, with its id there. */
  workspace?: DeploymentId;
  device?: DeviceId;
}
/** What `lunafold runner trust` reads there, and what it answers. */
export interface RunnerTrust {
  workspace: DeploymentId;
  device: DeviceId;
  list: Signed;
}
/** `dropped`: the list names a machine that the server saw taken off, `name`. */
export type RunnerTrustAnswer = { ok: true } | { ok: false; reason: "not_me" | "form" | "older" } | { ok: false; reason: "dropped"; name: DeviceName };
