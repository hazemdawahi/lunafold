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
  type PasskeyId,
  type PublicKeyCredentialRequestOptionsJSON,
  type RelPath,
  type RelPathOrRoot,
  type SpaceId,
  type TimestampMs,
} from "./index.ts";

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

/** A project, named by its folder: `root` is "" for the space's own folder. */
export interface ValuesProject {
  spaceId: SpaceId;
  root: RelPathOrRoot;
}
/** An environment file: its project and its path there. */
export interface ValuesFileRef extends ValuesProject {
  name: RelPath;
}
/** An environment file sealed for one machine. */
export interface SealedCopy {
  to: DeviceId;
  /** The public key it is sealed for. */
  sealKey: SealKey;
  /** Above the version it replaces; it is part of the seal. */
  version: number;
  /** The version of the router's copy that it replaces, 0 for none: any other one held answers `stale`. */
  replaces: number;
  sealed: Sealed;
}
export interface PutValuesFileRequest extends ValuesFileRef {
  names: string[];
  /** Empty: only the names. */
  copies: SealedCopy[];
  /** When the file got its present text on this computer (§4.4): the later edit wins; 0 gives way to every other one. */
  edited?: TimestampMs;
}
/**
 * `stored`; `stale`: another copy came first; `no_key`: the device is unknown, removed or no machine, or has another key
 * than the one it was sealed for.
 */
export type CopyStatus = "stored" | "stale" | "no_key";
export interface CopyResult {
  to: DeviceId;
  status: CopyStatus;
  /** What the router holds now; 0 for none. */
  version: number;
}
export interface PutValuesFileResponse {
  copies: CopyResult[];
}
export interface ValuesCopy {
  to: DeviceId;
  version: number;
  /** Null when the router holds no bytes for the machine's key any more, or the project moved (§5.4); the version goes on. */
  sealKey: SealKey | null;
  by: DeviceId;
  at: TimestampMs;
  /** `edited` of the request that brought it; absent when that had none. */
  edited?: TimestampMs;
}
export interface ValuesFile extends ValuesFileRef {
  /** Empty: no computer has the file any more, or none that it sends (§4.4). */
  names: string[];
  /** The computer whose names these are. */
  by: DeviceId;
  at: TimestampMs;
  copies: ValuesCopy[];
}
export interface ValuesView {
  files: ValuesFile[];
  yeses: ValuesYes[];
  /** The router's clock, by which a computer puts the times of its files right (values.md §4.4). */
  now?: TimestampMs;
}
export interface MyValuesFile extends ValuesFileRef {
  version: number;
  /** When the owner asked for the computer's values in place of the machine's own ones (§6.6); a machine does it once for each time. */
  again?: TimestampMs;
}
export interface MyValuesResponse {
  /** The copies for this machine that a yes covers. */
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
export interface MyValuesCopy {
  version: number;
  sealed: Sealed;
}

// -- the owner's yes (values.md §5) ---------------------------------------------------------------------------

export interface ValuesYesOptionsRequest {
  /** Null: every project. */
  project: ValuesProject | null;
  /** Null: every machine, also one that is added later. */
  deviceId: DeviceId | null;
}
export interface ValuesYesOptionsResponse {
  ceremonyId: CeremonyId;
  /** The challenge is the SHA-256 of `statement`. `LoginVerifyRequest` answers it. */
  optionsJSON: PublicKeyCredentialRequestOptionsJSON;
  statement: string;
}
/** The statement as the passkey signed it and the parts of that WebAuthn assertion, base64url. */
export interface ValuesYes {
  yesId: YesId;
  statement: string;
  clientDataJSON: string;
  authenticatorData: string;
  signature: string;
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
  /** 32 random bytes, base64url. */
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
