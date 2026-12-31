// Machines with real keys and the lists that they sign (trust.md §1 to §3), as the program makes them.
import { listChain, signedBytes, type Machine, type MachineList, type PasskeyYes, type Signed, type SignedPurpose } from "../../../contracts/ts/src/index.ts";
import { base64url, randomBytes, sha256Hex } from "../../src/lib/crypto.ts";
import { SoftAuthenticator } from "./authenticator.ts";

const raw = async (k: CryptoKey): Promise<string> => base64url(new Uint8Array((await crypto.subtle.exportKey("raw", k)) as ArrayBuffer));

/** An Ed25519 key: `pub` as a list has it. */
export class Ed {
  private constructor(
    readonly pub: string,
    private readonly key: CryptoKey,
  ) {}
  static async make(): Promise<Ed> {
    const pair = (await crypto.subtle.generateKey({ name: "Ed25519" }, true, ["sign", "verify"])) as CryptoKeyPair;
    return new Ed(await raw(pair.publicKey), pair.privateKey);
  }
  async sign(bytes: Uint8Array<ArrayBuffer>): Promise<string> {
    return base64url(new Uint8Array(await crypto.subtle.sign({ name: "Ed25519" }, this.key, bytes)));
  }
}

export const sealKey = async (): Promise<string> => raw(((await crypto.subtle.generateKey({ name: "ECDH", namedCurve: "P-256" }, true, ["deriveBits"])) as CryptoKeyPair).publicKey);

/** A new device id, of a time of its own. */
export const newId = (): string => `dev_0${[...randomBytes(25)].map((b) => "0123456789abcdefghjkmnpqrstvwxyz"[b & 31]).join("")}`;

/** A passkey for the page on `localhost`. */
export class LocalPasskey {
  private readonly auth: SoftAuthenticator;
  key = "";
  constructor(origin = "http://localhost:18790", rpId = "localhost", alg: -7 | -8 | -257 = -7) {
    this.auth = new SoftAuthenticator(origin, rpId, alg);
  }
  get id(): string {
    return this.auth.id;
  }
  async make(): Promise<this> {
    await this.auth.register({ challenge: "AAAA", user: { id: "AAAA" } } as Parameters<SoftAuthenticator["register"]>[0]);
    const { publicKey } = (this.auth as unknown as { keys: CryptoKeyPair }).keys;
    this.key = base64url(new Uint8Array((await crypto.subtle.exportKey("spki", publicKey)) as ArrayBuffer));
    return this;
  }
  async yes(bytes: Uint8Array<ArrayBuffer>, userVerified = true): Promise<PasskeyYes> {
    const challenge = base64url(new Uint8Array(await crypto.subtle.digest("SHA-256", bytes)));
    const { response: r } = await this.auth.assert({} as Parameters<SoftAuthenticator["assert"]>[0], { challenge, userVerified });
    return { clientDataJSON: r.clientDataJSON, authenticatorData: r.authenticatorData, signature: r.signature };
  }
}

export interface M {
  id: string;
  day: Ed;
  yes?: Ed;
  passkey?: LocalPasskey;
  line: Machine;
}

/** A machine as a list has it. A computer's yes is a password, or the passkey. */
export async function newMachine(kind: Machine["kind"], name: string, id = newId(), passkey?: LocalPasskey): Promise<M> {
  const [day, seal] = [await Ed.make(), await sealKey()];
  const yes = kind === "computer" && passkey === undefined ? await Ed.make() : undefined;
  const line: Machine = {
    id,
    name,
    kind,
    since: 1,
    day: day.pub,
    seal,
    ...(yes && { yes: { kind: "password", key: yes.pub } }),
    ...(passkey && { yes: { kind: "passkey", id: passkey.id, key: passkey.key } }),
    ...(kind === "server" && { files: "all" }),
    values: kind === "computer" ? { all: true } : { only: [] },
  };
  return { id, day, line, ...(yes && { yes }), ...(passkey && { passkey }) };
}

export interface Code {
  sign: Ed;
  seal: string;
}
export const newCode = async (): Promise<Code> => ({ sign: await Ed.make(), seal: await sealKey() });

/** One workspace's lists, the newest last. */
export class Chain {
  readonly lists: Signed[] = [];
  constructor(
    readonly workspace: string,
    readonly spaces: MachineList["spaces"],
    public code: Code,
  ) {}

  get last(): Signed {
    return this.lists.at(-1)!;
  }
  get list(): MachineList {
    return JSON.parse(this.last.text) as MachineList;
  }
  hash(s: Signed): Promise<string> {
    return sha256Hex(this.bytes("list", s));
  }
  bytes(purpose: SignedPurpose, s: Pick<Signed, "by" | "list" | "chain" | "text">): Uint8Array<ArrayBuffer> {
    return signedBytes(purpose, this.workspace, { format: 1, key: 0, by: s.by, list: s.list, ...(s.chain !== undefined && { chain: s.chain }) }, s.text);
  }

  /** A text, signed. `by`: a machine or `code`. */
  async sign(purpose: SignedPurpose, list: number, text: string, by: M | "code", how: "day" | "yes" = "day"): Promise<Signed> {
    const named = purpose === "list" ? undefined : this.lists.find((l) => l.list === list);
    const head = { format: 1, key: 0, by: by === "code" ? "recovery" : by.id, list, ...(named && { chain: listChain(await this.hash(named)) }) };
    const bytes = this.bytes(purpose, { ...head, text });
    if (by === "code") return { ...head, with: "recovery", text, sig: await this.code.sign.sign(bytes) };
    if (how === "day") return { ...head, with: "day", text, sig: await by.day.sign(bytes) };
    return { ...head, with: "yes", text, ...(by.passkey ? { yes: await by.passkey.yes(bytes), sig: await by.day.sign(bytes) } : { sig: await by.yes!.sign(bytes) }) };
  }

  first(...machines: M[]): Promise<Signed> {
    const l: MachineList = { n: 1, at: Date.now(), spaces: this.spaces, recovery: { sign: this.code.sign.pub, seal: this.code.seal }, machines: machines.map((m) => m.line) };
    return this.sign("list", 1, JSON.stringify(l), "code");
  }

  /** The next list, not kept: `change` works on a copy of the newest one. */
  async next(by: M | "code", how: "day" | "yes", change: (l: MachineList) => void): Promise<Signed> {
    const l: MachineList = { ...this.list, n: this.list.n + 1, before: await this.hash(this.last) };
    delete l.lost; // it is of one list alone
    change(l);
    return this.sign("list", l.n, JSON.stringify(l), by, how);
  }
}
