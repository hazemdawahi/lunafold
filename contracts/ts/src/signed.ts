// What machines sign and the list of machines (trust.md §1 to §3): the shapes and the bytes. app/internal/contract/signed.go
// is the Go side with the same names, and both check examples/trust/SignedVectors.json. Keys, signatures and random numbers
// travel as base64url without padding.
import type { DeviceId, DeviceName, Sha256, SpaceId, TimestampMs } from "./index.ts";
import type { SealKey, ValuesProject } from "./values.ts";

/** The format of everything that is signed. A reader that meets another one says "Update Lunafold" and uses nothing of it. */
export const SIGNED_FORMAT = 1;
/** This and the format number are the first part of the signed bytes. */
export const SIGNED_PREFIX = "lunafold/signed/";
/** `SignedHead.by` when the recovery key signed. */
export const BY_RECOVERY = "recovery";

/** What a signature is for (trust.md §2.2). One for one purpose is good for no other. */
export const SIGNED_PURPOSES = [
  "list",
  "token",
  "change",
  "start",
  "stop",
  "answer",
  "jobs",
  "values",
  "join-commit",
  "join-number",
  "join-ready",
  "deletes",
  "yes-key",
  "here",
] as const;
export type SignedPurpose = (typeof SIGNED_PURPOSES)[number];

/** Which key of a machine signed. */
export type SignedWith = "day" | "yes" | "recovery";

/** What the signed bytes say before the parts. */
export interface SignedHead {
  format: number;
  /** 0: the contents are not encrypted. */
  key: number;
  /** The machine that signs, or `recovery`. */
  by: DeviceId | typeof BY_RECOVERY;
  /** The newest list of the signer that the hub has taken. */
  list: number;
  /**
   * `listChain` of that list's hash, so two machines with different lists of one number notice it. Absent in a list, whose
   * `before` says it, in the steps of a join and in the box of a yes key.
   */
  chain?: string;
}

/** What `SignedHead.chain` says of a list: the first 16 letters of its hash. */
export const listChain = (hash: Sha256): string => hash.slice(0, 16);

/** A text on the wire. The place where it stands gives its purpose. */
export interface Signed extends SignedHead {
  with: SignedWith;
  text: string;
  /**
   * An Ed25519 signature, 64 bytes. With `yes`, a passkey's, it is by the day key of the same computer: a passkey can travel to
   * another computer and any page on localhost can ask for it, the day key does neither.
   */
  sig: string;
  yes?: PasskeyYes;
  /** On a list that brings another recovery key: the new key's signature over the same bytes. */
  recoverySig?: string;
}

/** What the browser gives back. Its challenge is the SHA-256 of the signed bytes. */
export interface PasskeyYes {
  clientDataJSON: string;
  authenticatorData: string;
  signature: string;
}

/** `signed` on an entry and on a change (state.md §18). */
export interface ChangeSigned extends SignedHead {
  before: number;
  stamp: number;
  sig: string;
}

export type SignedChangeKind = "file" | "symlink" | "dir" | "gone";

/** What the signature of one change covers (trust.md §2.3). */
export interface SignedChange {
  namespace: string;
  path: string;
  kind: SignedChangeKind;
  before: number;
  stamp: number;
  /** The contentId; "" for `dir` and `gone`. */
  content: string;
  exec: boolean;
  mtimeMs: number;
  /** "" when there is none. */
  bytesFrom: string;
  override: boolean;
  /** `result` of the entry. */
  result: boolean;
  /** `cut` of the entry, only with `result`. */
  cut: boolean;
  /** `wal` of the entry, only of a file. */
  wal: boolean;
}

const whole = (n: number): string => {
  if (!Number.isSafeInteger(n) || n < 0) throw new Error("signed: not a whole number from 0 on");
  return String(n);
};

/**
 * The bytes that a signature covers: parts of text, joined by one NUL. A part that holds a NUL or a lone surrogate is
 * refused, so two different things never give the same bytes.
 */
export function signedBytes(purpose: SignedPurpose, workspace: string, head: SignedHead, ...parts: string[]): Uint8Array<ArrayBuffer> {
  if (head.format !== SIGNED_FORMAT) throw new Error(`signed: format ${head.format} is not known`);
  if (head.chain !== undefined && !/^[0-9a-f]{16}$/.test(head.chain)) throw new Error("signed: the hash of the list has another form");
  const list = whole(head.list) + (head.chain === undefined ? "" : `.${head.chain}`);
  const all = [SIGNED_PREFIX + head.format, purpose, workspace, whole(head.key), head.by, list, ...parts];
  if (all.some((p) => /[\0\p{Surrogate}]/u.test(p))) throw new Error("signed: a part holds a NUL or is not UTF-8");
  return new TextEncoder().encode(all.join("\0"));
}

/** The signed bytes of a change, with its parts in the order of trust.md §2.3. */
export const changeBytes = (workspace: string, head: SignedHead, c: SignedChange): Uint8Array<ArrayBuffer> =>
  signedBytes(
    "change",
    workspace,
    head,
    c.namespace,
    c.path,
    c.kind,
    whole(c.before),
    whole(c.stamp),
    c.content,
    c.exec ? "1" : "0",
    whole(c.mtimeMs),
    c.bytesFrom,
    c.override ? "1" : "0",
    resultPart(c),
    c.wal ? "1" : "0",
  );

const resultPart = (c: SignedChange): string => {
  if (c.cut && !c.result) throw new Error("signed: only a result can be cut off");
  return c.cut ? "2" : c.result ? "1" : "0";
};

/** Which machines belong to the workspace and what each may do (trust.md §3.1): the text of a `Signed`, purpose `list`. */
export interface MachineList {
  n: number;
  /** The hash of the list that it follows: the SHA-256 of its signed bytes. Absent: a first one. */
  before?: Sha256;
  at: TimestampMs;
  spaces: ListSpace[];
  recovery: RecoveryKeys;
  machines: Machine[];
  /** The machines that this list takes off since the person lost them. Only a list of the recovery code says it (trust.md §16.1). */
  lost?: DeviceId[];
}

/** A linked folder. */
export interface ListSpace {
  id: SpaceId;
  name: string;
}

/** The public halves of the two keys that come out of the recovery code (trust.md §4.3). */
export interface RecoveryKeys {
  /** Ed25519. */
  sign: string;
  seal: SealKey;
}

export type MachineKind = "computer" | "server";

/** One machine of the list, with its keys and its rights. */
export interface Machine {
  id: DeviceId;
  name: DeviceName;
  kind: MachineKind;
  since: TimestampMs;
  /** Ed25519, 32 bytes. */
  day: string;
  seal: SealKey;
  /** A computer's key for the owner's yes. */
  yes?: MachineYes;
  /** Where a computer has each space. */
  folders?: Record<SpaceId, string>;
  /** On a server: the whole folder, without what stays on one computer. Absent: no file, and no change of it counts. */
  files?: "all";
  values: ValuesScope;
}

/** The public half of a computer's yes key: a passkey (`key` is SPKI) or one that a password locks (Ed25519, 32 bytes). */
export interface MachineYes {
  kind: "passkey" | "password";
  /** The passkey's id. */
  id?: string;
  key: string;
}

/** Of which projects a machine may have the .env values: of all, or only of these. It has one of the two. */
export interface ValuesScope {
  all?: true;
  only?: ValuesProject[];
}
