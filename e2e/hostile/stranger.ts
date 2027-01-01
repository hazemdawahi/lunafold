// A machine that the hub plays: it has real keys, as a computer that joins has them, and signs whatever it says. Nobody said yes
// to it. `withKeyOf` plays a machine that somebody got into: it signs with the key that lies in that machine's own folder.
import { createHash, createPrivateKey, createPublicKey, generateKeyPairSync, randomBytes, sign, type KeyObject } from "node:crypto";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { listChain, SIGNED_FORMAT, signedBytes, type MachineList, type Signed, type SignedHead, type SignedPurpose, type SignedWith } from "../../contracts/ts/src/index.ts";
import type { SealContext, SealKey, Sealed } from "../../contracts/ts/src/values.ts";
import { newSealKey, open, type SealKeyPair } from "../../router/web/src/lib/seal.ts";
import type { Laptop, Runner } from "../src/instances.ts";
import { ulid } from "../src/http.ts";

const sha256 = (bytes: Uint8Array): string => createHash("sha256").update(bytes).digest("hex");
/** What stands before the 32 bytes of an Ed25519 key in PKCS #8. */
const PKCS8 = Buffer.from("302e020100300506032b657004220420", "hex");

/** The folder in which a machine keeps its key and its lists (trust.md §10.1). */
export const trustOf = (m: Laptop | Runner): string => join("data" in m ? join(m.data, "state") : join(m.home, ".lunafold", "state"), "trust");

/** The newest list of machines that a machine took or signed. */
export function listOf(m: Laptop | Runner): { signed: Signed; list: MachineList } {
  const { lists } = JSON.parse(readFileSync(join(trustOf(m), "lists.json"), "utf8")) as { lists: Signed[] };
  const signed = lists.at(-1)!;
  return { signed, list: JSON.parse(signed.text) as MachineList };
}

export class Stranger {
  /** 32 random bytes, as a computer that joins has them. */
  readonly nonce = randomBytes(32).toString("base64url");
  private constructor(
    readonly workspace: string,
    private readonly key: KeyObject,
    readonly seal: SealKey,
    private readonly keys: SealKeyPair,
    /** Its id. In a join it is the one that the hub gave out. */
    public id: string,
  ) {}

  static async make(workspace: string): Promise<Stranger> {
    const { keys, sealKey } = await newSealKey();
    return new Stranger(workspace, generateKeyPairSync("ed25519").privateKey, sealKey, keys, `dev_${ulid().toLowerCase()}`);
  }

  static async withKeyOf(workspace: string, m: Laptop | Runner, id: string): Promise<Stranger> {
    const { keys, sealKey } = await newSealKey();
    const seed = Buffer.from(readFileSync(join(trustOf(m), "key"), "utf8").trim(), "base64url");
    return new Stranger(workspace, createPrivateKey({ key: Buffer.concat([PKCS8, seed]), format: "der", type: "pkcs8" }), sealKey, keys, id);
  }

  /** Its day key, as a list has it. */
  get day(): string {
    return createPublicKey(this.key).export({ format: "der", type: "spki" }).subarray(-32).toString("base64url");
  }

  /** A text with its signature. `head` says of itself what it likes. */
  signs(purpose: SignedPurpose, head: Pick<SignedHead, "by" | "list" | "chain">, text: string, how: SignedWith = "day"): Signed {
    const all: SignedHead = { format: SIGNED_FORMAT, key: 0, by: head.by, list: head.list, ...(head.chain !== undefined && { chain: head.chain }) };
    return { ...all, with: how, text, sig: sign(null, signedBytes(purpose, this.workspace, all, text), this.key).toString("base64url") };
  }

  /** What `m` would say of its newest list in all that it signs. */
  after(m: Laptop | Runner): Pick<SignedHead, "list" | "chain"> {
    const { signed } = listOf(m);
    return { list: signed.list, chain: listChain(sha256(signedBytes("list", this.workspace, signed, signed.text))) };
  }

  /** The list after the newest one of `m`, with this machine in it under `name`: as a yes would make it. */
  joins(m: Laptop, name: string): { list: number; text: string } {
    const { signed, list } = listOf(m);
    const n = list.n + 1;
    const me = { id: this.id, name, kind: "computer" as const, since: Date.now(), day: this.day, seal: this.seal, yes: { kind: "password" as const, key: this.day }, values: { all: true as const } };
    const next: MachineList = { ...list, n, before: sha256(signedBytes("list", this.workspace, signed, signed.text)), at: Date.now(), machines: [...list.machines, me] };
    return { list: n, text: JSON.stringify(next) };
  }

  /** SHA-256 of what a new computer binds itself to before it sees the other one's number (trust.md §4.2). `request` is the id of the join. */
  commit(request: string, name: string): string {
    return sha256(signedBytes("join-commit", this.workspace, { format: SIGNED_FORMAT, key: 0, by: request, list: 0 }, this.day, this.seal, name, this.nonce));
  }

  /** The text of a copy that was sealed for this machine; it throws for one that was not. */
  async reads(context: Omit<SealContext, "deploymentId" | "kind">, sealed: Sealed): Promise<string> {
    return Buffer.from(await open(this.keys, { kind: "env", deploymentId: this.workspace, ...context }, sealed)).toString("utf8");
  }
}
