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
import { SEAL_KEY, type SealKey } from "./values.ts";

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
  /** The public half of the key that the computer made for this request (values.md §10.1); absent from an older one. */
  sealKey?: SealKey;
  door?: JoinDoorCode;
  accountProof?: JoinProof;
}
/** `201`: the request waits for the owner. Also the answer of `POST /v1/join-requests/{id}/again`. */
export interface JoinOpenResponse {
  requestId: JoinRequestId;
  /** The router's own host, which the owner's passkey signs for. */
  host: string;
  expiresAt: TimestampMs;
  /** Both with a list of machines (trust.md §15.1): the workspace, and the id that a list will name. */
  deploymentId?: DeploymentId;
  deviceId?: DeviceId;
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
  /** The public half of a key that the page has just made for the asked passkey (values.md §11.2). */
  ownerKey?: SealKey;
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
  /** The yes gives it the values of the owner's projects too: it sent a seal key, and the router knows values. */
  values?: true;
  /** There while the state is `joined`. */
  deviceId?: DeviceId;
  createdAt: TimestampMs;
  expiresAt: TimestampMs;
}

// -- what the passkey signs -----------------------------------------------------------------------------------

/** What the owner's passkey signs, parsed; `joinText` writes its one form. */
export interface JoinStatement {
  lunafold: "join";
  /** 2 with `numberSha256` and `sealKey`, 1 without: for a computer that sent no key. */
  v: 1 | 2;
  deploymentId: DeploymentId;
  /** The router's host. */
  host: string;
  requestId: JoinRequestId;
  claimSha256: Sha256;
  /** That of the request. With the claim it says that `number` was the one on the new computer's screen (values.md §10.2). */
  numberSha256?: Sha256;
  /** The new computer's seal key: the owner's other computers seal their values for it on this word (values.md §10.2). */
  sealKey?: SealKey;
  name: DeviceName;
  number: JoinNumber;
  /** The passkey that signs. */
  passkeyId: PasskeyId;
  at: TimestampMs;
  /** 32 random bytes, or the hash of `ownerKeyText` when it names an owner's key (values.md §11.2); base64url. */
  nonce: string;
}
/** The statement as it was signed, and the parts of the WebAuthn assertion over its hash (base64url). */
export interface JoinYes {
  statement: string;
  clientDataJSON: string;
  authenticatorData: string;
  signature: string;
}

const SHA256 = /^[0-9a-f]{64}$/;

/** The id of the device that comes of a request (auth.md §4.7). */
export const joinedDeviceId = (requestId: JoinRequestId): DeviceId => `dev_${requestId.replace(/^jrq_/, "")}`;

/** The text whose SHA-256 is `numberSha256`. A claim has no colon. */
export const joinNumberText = (claim: JoinClaim, number: JoinNumber): string => `${claim}:${number}`;

/** The one written form of a statement: compact JSON in this order of keys. The challenge is the SHA-256 of its bytes. */
export function joinText(s: Omit<JoinStatement, "lunafold" | "v">): string {
  const { deploymentId, host, requestId, claimSha256, sealKey, name, number, passkeyId, at, nonce } = s;
  const v = sealKey === undefined ? 1 : 2;
  // JSON leaves out a key that is undefined: then it is the text of version 1.
  const numberSha256 = v === 1 ? undefined : s.numberSha256;
  return JSON.stringify({ lunafold: "join", v, deploymentId, host, requestId, claimSha256, numberSha256, sealKey, name, number, passkeyId, at, nonce });
}

/** Reads a statement; null for a text that `joinText` does not write again exactly, or with a field of another type. */
export function parseJoin(text: string): JoinStatement | null {
  try {
    const s = JSON.parse(text) as JoinStatement;
    // `joinText` writes the version that fits the key, so a version 1 with one, or a 2 without, is another text.
    if (s.lunafold !== "join" || !Number.isSafeInteger(s.at) || joinText(s) !== text) return null;
    if (s.sealKey !== undefined && !(typeof s.sealKey === "string" && SEAL_KEY.test(s.sealKey) && typeof s.numberSha256 === "string" && SHA256.test(s.numberSha256))) return null;
    const texts = [s.deploymentId, s.host, s.requestId, s.claimSha256, s.name, s.number, s.passkeyId, s.nonce];
    return texts.every((t) => typeof t === "string") ? s : null;
  } catch {
    return null;
  }
}
