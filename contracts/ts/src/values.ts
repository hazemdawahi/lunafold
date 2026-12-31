// Environment values (contracts/values.md, contracts/schema/values.json): a project's environment files, sealed for the
// machines the owner allows. The router holds names and sealed bytes, never a value. app/internal/contract/values.go and
// seal.go hold the same shapes and rules; the examples in contracts/examples/values check both.
//
// The sealing itself (HPKE on the browser's WebCrypto) is router/web/src/lib/seal.ts: this file has no dependency.
import {
  DEFAULTS,
  PATH_RULES,
  type CeremonyId,
  type DeploymentId,
  type DeviceId,
  type DeviceName,
  type PasskeyId,
  type PublicKeyCredentialRequestOptionsJSON,
  type RelPath,
  type RelPathOrRoot,
  type SpaceId,
  type TimestampMs,
} from "./index.ts";
import type { JoinClaim } from "./join.ts";
import type { Signed } from "./signed.ts";

/** The public half of a seal key: a P-256 point, 65 bytes uncompressed, base64url. */
export type SealKey = string;
/** The encapsulated key (65 bytes) and the ciphertext, base64url. */
export type Sealed = string;
export type YesId = string;

/** The form of a `SealKey`: 65 bytes that start with 0x04. */
export const SEAL_KEY = /^B[A-P][A-Za-z0-9_-]{85}$/;

// -- the context of a sealed value (values.md §2.2) -------------------------------------------------------------

/** The first part of every context: this format, with its suite. */
export const SEAL_FORMAT = "lunafold/seal/v1";
export type SealKind = "env";

/** What a sealed value is bound to: it opens only with every part as it was sealed. */
export interface SealContext {
  kind: SealKind;
  deploymentId: DeploymentId;
  /** The id of whoever holds the private key. */
  to: string;
  spaceId: SpaceId;
  root: RelPathOrRoot;
  name: RelPath;
  version: number;
}

/**
 * The context as HPKE's `info`: the format and the parts in order, joined by one NUL byte. A part that holds a NUL is
 * refused, so two different contexts never give the same bytes.
 */
export function sealInfo(c: SealContext): Uint8Array<ArrayBuffer> {
  const parts = [SEAL_FORMAT, c.kind, c.deploymentId, c.to, c.spaceId, c.root, c.name, String(c.version)];
  if (parts.some((p) => p.includes("\0"))) throw new Error("seal: a part of the context holds a NUL");
  return new TextEncoder().encode(parts.join("\0"));
}

// -- names ----------------------------------------------------------------------------------------------------

/**
 * Whether a path names an environment file: `.env`, `.env.<anything>` but the example files, or `.dev.vars`. Each of them
 * is never synced (state.md §10.3), so none travels through the file sync. The example names count in any case: a space that
 * does not tell cases apart syncs those.
 */
export function isValuesFile(path: RelPath): boolean {
  const base = path.slice(path.lastIndexOf("/") + 1);
  return base === ".env" || base === ".dev.vars" || (base.startsWith(".env.") && base.length > ".env.".length && !PATH_RULES.neverSyncedExceptions.includes(base.toLowerCase()));
}

/** Whether a name may reach the router: a variable's name in the usual form, at most `valueNameMaxChars`. */
export function isValueName(name: string): boolean {
  return name.length <= DEFAULTS.valueNameMaxChars && /^[A-Za-z_][A-Za-z0-9_]*$/.test(name);
}

// -- files and copies (values.md §4) --------------------------------------------------------------------------

/** Who holds the private half: a device, or for an owner's key the passkey that opens it (§11). */
export type SealTarget = DeviceId | PasskeyId | "recovery";
/** A project, named by its folder: `root` is "" for the space's own folder. */
export interface ValuesProject {
  spaceId: SpaceId;
  root: RelPathOrRoot;
}
/** An environment file: its project and its path there. */
export interface ValuesFileRef extends ValuesProject {
  name: RelPath;
}
/** An environment file sealed for one holder of a key: a machine, a computer (§10) or an owner's key (§11). */
export interface SealedCopy {
  /** A device, or the passkey whose owner's key it is. */
  to: SealTarget;
  /** The public key it is sealed for. */
  sealKey: SealKey;
  /** Above the version it replaces; it is part of the seal. */
  version: number;
  /** The version of the router's copy that it replaces, 0 for none: any other one held answers `stale`. */
  replaces: number;
  sealed: Sealed;
}
/** A copy in a workspace with a list of machines (§12.2): the text of `signed` is a `ValuesText`, its purpose `values`. */
export interface SignedCopy {
  signed: Signed;
  replaces: number;
}
/** One sealed copy, by the computer that sealed it. */
export interface ValuesText extends ValuesFileRef {
  /** A machine of the list, or `recovery`: only the recovery code opens it. */
  to: DeviceId | "recovery";
  version: number;
  edited: TimestampMs;
  /** The names that the file had there and that were taken out: only these leave a file that came from other computers. */
  out?: string[];
  /** Its computer found this text, and did not see the edit: where a later text is, this one brings nothing. */
  found?: true;
  /** The computer that sealed it, when that one is about to be removed and another one signs its copy again. */
  was?: DeviceId;
  sealed: Sealed;
}
/** `GET /v1/values/recovery`: one copy of each file; `next` asks for the ones after it. */
export interface RecoveryCopies {
  copies: Signed[];
  next?: string;
}
export interface PutValuesFileRequest extends ValuesFileRef {
  names: string[];
  /** Empty: only the names. */
  copies: (SealedCopy | SignedCopy)[];
  /** When the file got its present text on this computer (§4.4): the later edit wins; 0 gives way to every other one. */
  edited?: TimestampMs;
  /** Why the file, which is there, is not sent (§4.1); then `names` and `copies` are empty. */
  left?: ValuesLeft;
}
/** Why an environment file stays on its computer (§4.1). */
export type ValuesLeft = "tracked" | "too_large" | "not_text" | "link" | "unreadable" | "too_many";
/**
 * `stored`; `stale`: another copy came first, or this one brings the computer nothing (§10.5); `no_key`: the device or the
 * owner's key is unknown or removed, has another key than the one it was sealed for, or takes no copies now (§10.2, §10.4).
 */
export type CopyStatus = "stored" | "stale" | "no_key";
export interface CopyResult {
  to: SealTarget;
  status: CopyStatus;
  /** What the router holds now; 0 for none. */
  version: number;
}
export interface PutValuesFileResponse {
  copies: CopyResult[];
}
export interface ValuesCopy {
  to: SealTarget;
  version: number;
  /** Null when the router holds no bytes for the machine's key any more, or the project moved (§5.4); the version goes on. */
  sealKey: SealKey | null;
  by: DeviceId;
  at: TimestampMs;
  /** `edited` of the request that brought it; absent when that had none. */
  edited?: TimestampMs;
  /** Of the copy for the recovery code: the computer that made it, when another one signed it again (§12.6). */
  was?: DeviceId;
}
export interface ValuesFile extends ValuesFileRef {
  /** Empty: no computer has the file any more, or none that it sends (§4.4). */
  names: string[];
  /** The computer whose names these are. */
  by: DeviceId;
  at: TimestampMs;
  /** `edited` of the request that brought the names; absent when that had none. */
  edited?: TimestampMs;
  /** The computer `by` has the file and does not send it; then `names` is empty. */
  left?: ValuesLeft;
  copies: ValuesCopy[];
  /** The computers that said what they have of this file (§10.5); absent for none, and from an older router. */
  on?: ValuesOn[];
}
/** A computer that has the file since `at`. What another one changes in its own after that stays there. */
export interface ValuesOn {
  deviceId: DeviceId;
  at: TimestampMs;
  /** The latest `edited` of the copies that it took, or compared its own file with; absent: it compared that with none yet. */
  edited?: TimestampMs;
  /** The names in the other computers' files that this one never had (§10.5); absent for none. */
  lacks?: string[];
  /** Its file stays as it is, so nothing comes for it: that it lacks nothing says not that a name was taken out there (§10.5). */
  asIs?: true;
}
export interface ValuesView {
  files: ValuesFile[];
  yeses: ValuesYes[];
  /** The router's clock, by which a computer puts the times of its files right (values.md §4.4). */
  now?: TimestampMs;
  /** The owner's computers that are not removed (§10); absent from an older router. */
  computers?: ValuesComputer[];
  /** The owner's keys that computers seal for (§11); absent while there is none. */
  ownerKeys?: OwnerKey[];
}

// -- the owner's computers (values.md §10) --------------------------------------------------------------------

/** Why a computer takes no values by itself: a company manages it, or another person has admin rights there (§10.4). */
export type ValuesApart = "managed" | "shared";
/**
 * Why a project's values are not on a computer yet, by a computer that has them: it is on and sends them (`coming`), it is
 * off or asleep (`off`), its Lunafold is older (`old`), or it was removed (`gone`). Two of them no copy ends: a name came
 * there after this computer got its values (`later`), or a file stays there (`left`, §4.1).
 */
export type ValuesWaitWhy = "coming" | "off" | "old" | "gone" | "later" | "left";
export interface ComputerWait {
  why: ValuesWaitWhy;
  /** The computer that has what is missing: the one with the latest edit where it is one of them. */
  by: DeviceId;
  /** Its name once it is removed: no list of devices for the page has it any more. */
  name?: DeviceName;
  projects: number;
}
/** What the router knows of the values on one of the owner's computers (§10.6): numbers, never a name of a value. */
export interface ValuesComputer {
  deviceId: DeviceId;
  /** Null: its Lunafold is older and has no key. */
  sealKey: SealKey | null;
  /**
   * The yes that names `sealKey`: a `JoinStatement` of version 2, or a `ValuesYesStatement` for this computer and every
   * project. Absent while there is none for this key, and after Stop.
   */
  yes?: ComputerYes;
  /** Its values wait until then: the place is new to the owner's computers (§10.3). */
  heldUntil?: TimestampMs;
  apart?: ValuesApart;
  /** The computers that could not check `yes`, so they seal nothing for it. */
  refusedBy?: DeviceId[];
  /** The projects with values, and those of which this computer lacks nothing. */
  projects: number;
  here: number;
  /** The other projects; their numbers add up to `projects - here`. */
  waits: ComputerWait[];
  /** Of those, how many an owner's key can open now (§11.4); absent for none. */
  openable?: number;
}
/** `POST /v1/values/mine/have`: these files are on the disk of the computer that asks. Each list has at most `valueHaveFilesMax`. */
export interface ValuesHaveRequest {
  files: ValuesHere[];
  /** Files of `MyValuesResponse.ended` that this computer is done with. */
  ended?: ValuesFileRef[];
}
export interface ValuesHere extends ValuesFileRef {
  /** The copy that it took, or compared its own file with; absent: it compared that with none yet. */
  version?: number;
  /** The names in the file, with those of that copy that were to come; absent: it stays there as it is, whatever the others have. */
  names?: string[];
  /** When the file got its present text there, as in `PutValuesFileRequest`. With the time of that copy it is the copy's text. */
  edited?: TimestampMs;
}
/** `POST /v1/values/refused`: the computer that asks cannot check the yes that names this key. */
export interface ValuesRefusedRequest {
  deviceId: DeviceId;
  sealKey: SealKey;
}
/** `POST /v1/values/hold/end`: another of the owner's computers says that this one is his (§10.3). */
export interface ValuesHoldEndRequest {
  deviceId: DeviceId;
}

// -- the owner's key (values.md §11) --------------------------------------------------------------------------

/** 32 random bytes of the router, base64url: part of `ownerKeyText`, and what the passkey's `prf` is asked with. */
export type OwnerKeyMix = string;
/** 12 bytes and the AES-256-GCM ciphertext of the private half (PKCS #8) with its tag, base64url. */
export type WrappedKey = string;
/**
 * What the page does about the asked passkey's owner's key (§11.2): `offer` one in the same request, `keep` the one that
 * it offered, or `open` the one that is there.
 */
export type OwnerKeyAsk = { do: "offer" } | { do: "keep"; mix: OwnerKeyMix } | { do: "open"; mix: OwnerKeyMix; sealKey: SealKey; wrapped: WrappedKey };
/** An owner's key as computers check it: the statement whose nonce names it, as that passkey signed it. */
export interface OwnerKey {
  passkeyId: PasskeyId;
  sealKey: SealKey;
  mix: OwnerKeyMix;
  statement: string;
  clientDataJSON: string;
  authenticatorData: string;
  signature: string;
}
/** An owner's copy that a computer still lacks, and what the copy for that computer has to say. */
export interface OwnerCopy extends ValuesFileRef {
  /** The version of the owner's copy: part of its seal. */
  version: number;
  sealed: Sealed;
  /** The next version for the computer, and the one that it replaces (0: none). */
  next: number;
  replaces: number;
}
/** `GET /v1/values/owner/copies?deviceId&passkeyId`: at most `valueCopiesPerRequestMax`; none are left when it is empty. */
export interface OwnerCopiesResponse {
  /** The present key of the computer. */
  sealKey: SealKey;
  files: OwnerCopy[];
}
/** What the page sealed for the computer from one owner's copy. */
export interface OpenedCopy extends ValuesFileRef {
  /** The version of the owner's copy that it opened. */
  from: number;
  version: number;
  replaces: number;
  sealed: Sealed;
}
/** `POST /v1/values/owner/copies`; `PutValuesFileResponse` answers it. */
export interface PutOwnerCopiesRequest {
  deviceId: DeviceId;
  passkeyId: PasskeyId;
  sealKey: SealKey;
  copies: OpenedCopy[];
}

/** The text whose SHA-256, base64url, is the nonce of a statement that names an owner's key. Neither part holds a NUL. */
export const ownerKeyText = (sealKey: SealKey, mix: OwnerKeyMix): string => `lunafold/owner-key/v1\0${sealKey}\0${mix}`;

/** What the passkey signs at a step-up that names an owner's key and says yes to nothing else. */
export interface OwnerKeyStatement {
  lunafold: "owner-key";
  v: 1;
  deploymentId: DeploymentId;
  passkeyId: PasskeyId;
  at: TimestampMs;
  /** The hash of `ownerKeyText`. */
  nonce: string;
}
/** The one written form of an `OwnerKeyStatement`. */
export function ownerKeyStatement({ deploymentId, passkeyId, at, nonce }: Omit<OwnerKeyStatement, "lunafold" | "v">): string {
  return JSON.stringify({ lunafold: "owner-key", v: 1, deploymentId, passkeyId, at, nonce });
}
export interface MyValuesFile extends ValuesFileRef {
  version: number;
  /** When the owner asked for the computer's values in place of the machine's own ones (§6.6); a machine does it once for each time. */
  again?: TimestampMs;
}
/** For a computer (§10.5) only `files` and `ended` say something: what ended there is the place of another project now. */
export interface MyValuesResponse {
  /** The copies for this device that a yes covers. */
  files: MyValuesFile[];
  /** The files whose yes the owner took back or whose project moved away (§5.4). A file in neither list changes nothing. */
  ended: ValuesFileRef[];
  yeses: ValuesYes[];
  /** The projects with values that the owner has not decided for this machine (§6.1). */
  asks?: ValuesAsk[];
  /** The projects of which a yes covers files that have no copy for the machine's present key yet (§6.5). */
  waiting?: ValuesWait[];
}
/** `files` of a project are not sealed for the machine yet; `soon`: the computer that sent their names is connected. */
export interface ValuesWait extends ValuesProject {
  files: number;
  soon: boolean;
}
/** A project with values that a machine may ask the owner for: how many files have one, and how many names they hold. */
export interface ValuesAsk extends ValuesProject {
  files: number;
  names: number;
}
/** `POST /v1/values/again`: the machine writes the computer's values over its own ones (§6.6). */
export interface ValuesAgainRequest extends ValuesProject {
  deviceId: DeviceId;
}
/** `GET /v1/values/mine/copy`: the bytes. The reader opens them with the place it asked for, never with one from an answer. */
export type MyValuesCopy = { version: number; sealed: Sealed } | { signed: Signed };

// -- the owner's yes (values.md §5) ---------------------------------------------------------------------------

export interface ValuesYesOptionsRequest {
  /** Null: every project. For a computer always null. */
  project: ValuesProject | null;
  /** Null: every machine, also one that is added later. */
  deviceId: DeviceId | null;
  /** The public half of a key that the page has just made for the asked passkey (§11.2). */
  ownerKey?: SealKey;
}
export interface ValuesYesOptionsResponse {
  ceremonyId: CeremonyId;
  /** The challenge is the SHA-256 of `statement`. `LoginVerifyRequest` answers it. */
  optionsJSON: PublicKeyCredentialRequestOptionsJSON;
  statement: string;
  /** Absent while owner's keys are switched off (`ownerKeysMax`), and from an older router. */
  ownerKey?: OwnerKeyAsk;
}
/**
 * The statement as the passkey signed it and the parts of that WebAuthn assertion, base64url.
 */
export interface ValuesYes {
  yesId: YesId;
  statement: string;
  clientDataJSON: string;
  authenticatorData: string;
  signature: string;
}
/** The yes for a computer (§10.2): one to values for it and every project, or that to its join, which has the claim beside it. */
export interface ComputerYes extends ValuesYes {
  /** What the computer proved its number with: with `numberSha256` it says that the owner typed the number on its screen. */
  claim?: JoinClaim;
}
/** A machine and the seal key that a yes was given for. A pinned key wins over it (values.md §3.3). */
export interface YesKey {
  deviceId: DeviceId;
  sealKey: SealKey;
}
/** What the passkey signs, parsed. */
export interface ValuesYesStatement {
  lunafold: "values-yes";
  v: 1;
  deploymentId: DeploymentId;
  /** The passkey that signs. */
  passkeyId: PasskeyId;
  project: ValuesProject | null;
  deviceId: DeviceId | null;
  /** The keys it was given for: that machine's, or those of every machine there was. */
  keys: YesKey[];
  at: TimestampMs;
  /** 32 random bytes, or the hash of `ownerKeyText` when it names an owner's key (§11.2); base64url. */
  nonce: string;
}

/**
 * The statement's one written form: compact JSON in this order of the fields, the keys sorted by device. The challenge is
 * the SHA-256 of its UTF-8 bytes. Go's JSON writes U+2028 and U+2029 as escapes, so this does too.
 */
export function valuesYesText(s: ValuesYesStatement): string {
  const project = s.project === null ? null : { spaceId: s.project.spaceId, root: s.project.root };
  const keys = [...s.keys].sort((a, b) => (a.deviceId < b.deviceId ? -1 : a.deviceId > b.deviceId ? 1 : 0)).map((k) => ({ deviceId: k.deviceId, sealKey: k.sealKey }));
  const text = JSON.stringify({ lunafold: s.lunafold, v: s.v, deploymentId: s.deploymentId, passkeyId: s.passkeyId, project, deviceId: s.deviceId, keys, at: s.at, nonce: s.nonce });
  return text.replace(/[\u2028\u2029]/g, (c) => `\\u${c.charCodeAt(0).toString(16)}`);
}

/**
 * Reads a statement; null for a text that `valuesYesText` does not write again exactly, or with a field of another type:
 * what Go's reader refuses, this one refuses too.
 */
export function parseValuesYes(text: string): ValuesYesStatement | null {
  try {
    const s = JSON.parse(text) as ValuesYesStatement;
    if (s.lunafold !== "values-yes" || s.v !== 1 || !Number.isSafeInteger(s.at) || valuesYesText(s) !== text) return null;
    const place = s.project === null ? [] : [s.project.spaceId, s.project.root];
    const texts = [s.deploymentId, s.passkeyId, s.nonce, ...place, ...(s.deviceId === null ? [] : [s.deviceId]), ...s.keys.flatMap((k) => [k.deviceId, k.sealKey])];
    return texts.every((t) => typeof t === "string") ? s : null;
  } catch {
    return null;
  }
}

/**
 * Whether the yes lets the machine with this key have the project's values. A yes for one machine holds for the key it
 * names only.
 */
export function valuesYesCovers(s: ValuesYesStatement, project: ValuesProject, deviceId: DeviceId, sealKey: SealKey): boolean {
  if (s.project !== null && (s.project.spaceId !== project.spaceId || s.project.root !== project.root)) return false;
  return s.deviceId === null || (s.deviceId === deviceId && s.keys.some((k) => k.deviceId === deviceId && k.sealKey === sealKey));
}
