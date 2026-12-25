// A new computer joins (auth.md §4.7): the bodies of its routes, and the text that the owner's passkey signs for it. The
// router, the web app and setup share this file; app/internal/contract/join.go is its Go side.
import type {
  Arch,
  Bytes,
  Count,
  DeploymentId,
  Device,
  DeviceId,
  DeviceName,
  DeviceToken,
  Os,
  OwnerPasskey,
  PasskeyId,
  Plan,
  RelPath,
  Semver,
  Sha256,
  Space,
  TimestampMs,
} from "./index.ts";

/** `jrq_<ulid>`: whoever has it may read how the request stands, and nothing else. */
export type JoinRequestId = string;
/** 32 random bytes that the new computer makes for one number, base64url. The router gets its hash first. */
export type JoinClaim = string;
/** `joinNumberDigits` digits. The new computer picks them and shows them; it never sends them. */
export type JoinNumber = string;
/** `ABCD-EFGH`, in the letters of a user code. */
export type JoinDoorCode = string;
/** `lfj_<epoch ms>_<43 characters>`: whoever could set its hash as a secret of the Worker holds the account. */
export type JoinProof = string;

/** `POST /v1/join-doors`: the line for the new computer, shown this once. */
export interface JoinDoorResponse {
  code: JoinDoorCode;
  /** `npx lunafold join <host>/<code>` */
  command: string;
  expiresAt: TimestampMs;
}

/** Why a request may ask: the owner's Cloudflare account, or a line from the web app. */
export type JoinVia = "account" | "line";

/** `POST /v1/join-requests`, with exactly one of `door` and `accountProof`. */
export interface CreateJoinRequest {
  /** The computer's own name, cut to a device name, with no space in it. */
  name: DeviceName;
  os: Os;
  arch: Arch;
  appVersion: Semver;
  /** SHA-256 of the claim. */
  claimSha256: Sha256;
  /** SHA-256 of `joinNumberText(claim, number)`: it says nothing of the number to whoever has not seen the claim. */
  numberSha256: Sha256;
  /** What the disk can take, less what stays free (`joinDiskFreePercent`, `diskReserveMaxBytes`); absent when the computer cannot tell. */
  roomBytes?: Bytes;
  door?: JoinDoorCode;
  accountProof?: JoinProof;
}
/** `201`: the request waits for the owner. Also the answer of `POST /v1/join-requests/{id}/again`. */
export interface JoinOpenResponse {
  requestId: JoinRequestId;
  /** The router's own host, which the owner's passkey signs for. */
  host: string;
  expiresAt: TimestampMs;
}
/** `ended`: the time is over, the numbers are used up, or the computer is in. */
export type JoinWaitState = "asks" | "approved" | "denied" | "ended";
/** `GET /v1/join-requests/{id}`. */
export interface JoinWaitResponse {
  state: JoinWaitState;
  expiresAt: TimestampMs;
  /** Both while the state is `approved`. */
  yes?: JoinYes;
  passkeys?: OwnerPasskey[];
}
/** `POST /v1/join-requests/{id}/again`: another number, in the same request. */
export interface JoinAgainRequest {
  /** The claim of the number before. */
  claim: JoinClaim;
  claimSha256: Sha256;
  numberSha256: Sha256;
}
/** `POST /v1/join-requests/{id}/device`: sent only once the computer has checked the yes itself. */
export interface JoinDeviceRequest {
  claim: JoinClaim;
  /** SHA-256 of the device token that this computer has from before: the device that it was goes in the same step. */
  oldTokenSha256?: Sha256;
}
/** `POST /v1/join-requests/{id}/withdraw`: the computer stopped before it was in. */
export interface JoinWithdrawRequest {
  claim: JoinClaim;
}
export interface JoinDeviceResponse {
  deploymentId: DeploymentId;
  device: Device;
  token: DeviceToken;
  space: Space;
  /** Where the space lies on the computer that made the deployment, below its home folder; null when it is not in there. */
  place: RelPath | null;
  plan: Plan;
  /** The name of the computer that made the deployment, and when it did. */
  madeOn: DeviceName;
  madeAt: TimestampMs;
}

/** `POST /v1/join-requests/{id}/yes/options`: `LoginOptionsResponse` answers it, always with `statement`. */
export interface JoinYesOptionsRequest {
  /** As the owner typed it. */
  number: JoinNumber;
}

/**
 * `approved`: the owner signed, and the computer has not come for its key yet. `joined`: it has, and has not said hello
 * yet. `wrong_number`: it was another number, and the request is over.
 */
export type JoinState = "asks" | "approved" | "joined" | "wrong_number";
/** A computer that asks (`DeploymentStatus.joins`); it never holds a number, a claim, a code or a proof. */
export interface JoinRequest {
  requestId: JoinRequestId;
  via: JoinVia;
  state: JoinState;
  /** As the computer says it. */
  name: DeviceName;
  os: Os;
  arch: Arch;
  /** How many numbers were typed that were not the computer's; absent for none. It shows a new one after each. */
  wrongNumbers?: Count;
  /** Another computer showed the line that let this one ask: one of the two is not the owner's, or he typed it twice. */
  lineUsedTwice?: true;
  /** There while the state is `joined`. */
  deviceId?: DeviceId;
  createdAt: TimestampMs;
  expiresAt: TimestampMs;
}

// -- what the passkey signs -----------------------------------------------------------------------------------

/** What the owner's passkey signs, parsed; `joinText` writes its one form. */
export interface JoinStatement {
  lunafold: "join";
  v: 1;
  deploymentId: DeploymentId;
  /** The router's host. */
  host: string;
  requestId: JoinRequestId;
  claimSha256: Sha256;
  name: DeviceName;
  number: JoinNumber;
  /** The passkey that signs. */
  passkeyId: PasskeyId;
  at: TimestampMs;
  /** 32 random bytes, base64url. */
  nonce: string;
}
/** The statement as it was signed, and the parts of the WebAuthn assertion over its hash (base64url). */
export interface JoinYes {
  statement: string;
  clientDataJSON: string;
  authenticatorData: string;
  signature: string;
}

/** The text whose SHA-256 is `numberSha256`. A claim has no colon. */
export const joinNumberText = (claim: JoinClaim, number: JoinNumber): string => `${claim}:${number}`;

/** The one written form of a statement: compact JSON in this order of keys. The challenge is the SHA-256 of its bytes. */
export function joinText(s: Omit<JoinStatement, "lunafold" | "v">): string {
  const { deploymentId, host, requestId, claimSha256, name, number, passkeyId, at, nonce } = s;
  return JSON.stringify({ lunafold: "join", v: 1, deploymentId, host, requestId, claimSha256, name, number, passkeyId, at, nonce });
}

/** Reads a statement; null for a text that `joinText` does not write again exactly, or with a field of another type. */
export function parseJoin(text: string): JoinStatement | null {
  try {
    const s = JSON.parse(text) as JoinStatement;
    if (s.lunafold !== "join" || s.v !== 1 || !Number.isSafeInteger(s.at) || joinText(s) !== text) return null;
    const texts = [s.deploymentId, s.host, s.requestId, s.claimSha256, s.name, s.number, s.passkeyId, s.nonce];
    return texts.every((t) => typeof t === "string") ? s : null;
  } catch {
    return null;
  }
}
