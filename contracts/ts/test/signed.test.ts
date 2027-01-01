// What machines sign (trust.md §2): the bytes, the numbers and the keys of examples/trust/SignedVectors.json. Go checks the
// same file in app/internal/contract/signed_test.go.
import { createECDH, createHash, createHmac, createPrivateKey, createPublicKey, hkdfSync, verify, webcrypto } from "node:crypto";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";
import {
  changeBytes,
  DEFAULTS,
  listChain,
  signedBytes,
  SIGNED_PURPOSES,
  type MachineList,
  type PasskeyYes,
  type SignedChange,
  type SignedHead,
  type SignedPurpose,
} from "../src/index.ts";

const contractsDir = join(dirname(fileURLToPath(import.meta.url)), "..", "..");
const readJson = (...path: string[]): any => JSON.parse(readFileSync(join(contractsDir, ...path), "utf8"));
const unb64 = (s: string) => Buffer.from(s, "base64url");
const sha256 = (b: Uint8Array | string) => createHash("sha256").update(b).digest();

type Vector = {
  name: string;
  purpose: SignedPurpose;
  head: SignedHead;
  parts: string[];
  hash: string;
  signer?: string;
  sig?: string;
  yes?: PasskeyYes;
  /** Whose day key made `sig`, beside the passkey's `yes`. */
  beside?: string;
  number?: string;
};
const file: {
  workspace: string;
  keys: { name: string; seed: string; public: string }[];
  passkey: { name: string; public: string };
  code: { text: string; bytes: string; signSeed: string; sign: string; seal: string };
  signed: Vector[];
} = readJson("examples", "trust", "SignedVectors.json");

/** An Ed25519 seed as PKCS#8, and its public half. */
const publicOf = (seed: string): string => {
  const key = createPrivateKey({ key: Buffer.concat([Buffer.from("302e020100300506032b657004220420", "hex"), unb64(seed)]), format: "der", type: "pkcs8" });
  return createPublicKey(key).export({ format: "jwk" }).x!;
};

describe("the signed vectors", () => {
  it.each(file.keys.map((k) => [k.name, k] as const))("%s: the public half belongs to the seed", (_name, k) => expect(publicOf(k.seed)).toBe(k.public));

  it.each(file.signed.map((v) => [v.name, v] as const))("%s", async (_name, v) => {
    const raw = signedBytes(v.purpose, file.workspace, v.head, ...v.parts);
    expect(sha256(raw).toString("hex")).toBe(v.hash);
    if (v.signer !== undefined) {
      const by = v.yes === undefined ? v.signer : v.beside;
      const key = await webcrypto.subtle.importKey("raw", unb64(file.keys.find((k) => k.name === by)!.public), "Ed25519", false, ["verify"]);
      expect(await webcrypto.subtle.verify("Ed25519", key, unb64(v.sig!), raw)).toBe(true);
    }
    if (v.yes !== undefined) {
      const client = unb64(v.yes.clientDataJSON);
      expect(JSON.parse(client.toString("utf8"))).toMatchObject({ type: "webauthn.get", challenge: sha256(raw).toString("base64url") });
      const key = createPublicKey({ key: unb64(file.passkey.public), format: "der", type: "spki" });
      expect(verify("sha256", Buffer.concat([unb64(v.yes.authenticatorData), sha256(client)]), key, unb64(v.yes.signature))).toBe(true);
    }
    if (v.number !== undefined) {
      const digits = DEFAULTS.trustNumberDigits;
      expect(String(sha256(raw).readBigUInt64BE() % 10n ** BigInt(digits)).padStart(digits, "0")).toBe(v.number);
    }
  });

  it("a change gives the same bytes from its fields", () => {
    const changes = file.signed.filter((v) => v.purpose === "change");
    expect(changes.length).toBeGreaterThan(1);
    for (const v of changes) {
      const [namespace, path, kind, before, stamp, content, exec, mtimeMs, bytesFrom, override, result, wal] = v.parts as [string, string, SignedChange["kind"], ...string[]];
      const change: SignedChange = {
        namespace,
        path,
        kind,
        before: Number(before),
        stamp: Number(stamp),
        content: content!,
        exec: exec === "1",
        mtimeMs: Number(mtimeMs),
        bytesFrom: bytesFrom!,
        override: override === "1",
        result: result !== "0",
        cut: result === "2",
        wal: wal === "1",
      };
      expect(sha256(changeBytes(file.workspace, v.head, change)).toString("hex")).toBe(v.hash);
      expect(changeBytes(file.workspace, v.head, { ...change, wal: !change.wal })).not.toEqual(changeBytes(file.workspace, v.head, change));
      if (!change.result) expect(() => changeBytes(file.workspace, v.head, { ...change, cut: true })).toThrow();
      expect(() => changeBytes(file.workspace, v.head, { ...change, before: -1 })).toThrow();
      expect(() => changeBytes(file.workspace, v.head, { ...change, stamp: 1.5 })).toThrow();
    }
  });

  it("list 2 follows list 1, whose recovery key is that of the code", () => {
    const lists = file.signed.filter((v) => v.purpose === "list");
    const [one, two] = lists.map((v) => JSON.parse(v.parts[0]!) as MachineList) as [MachineList, MachineList];
    expect(one.recovery).toEqual({ sign: file.code.sign, seal: file.code.seal });
    expect(two).toMatchObject({ n: one.n + 1, before: lists[0]!.hash });
    const after = file.signed.filter((v) => v.head.list === two.n && v.purpose !== "list");
    expect(after.length).toBeGreaterThan(1);
    for (const v of after) expect(v.head.chain).toBe(listChain(lists[1]!.hash));
  });
});

describe("the recovery code", () => {
  const derive = (info: string) => Buffer.from(hkdfSync("sha256", unb64(file.code.bytes), file.workspace, info, 32));

  it("reads as its 20 bytes, in the letters of Crockford", () => {
    let bits = 0n;
    for (const c of file.code.text.replaceAll("-", "")) bits = bits * 32n + BigInt("0123456789ABCDEFGHJKMNPQRSTVWXYZ".indexOf(c));
    expect(bits.toString(16).padStart(40, "0")).toBe(unb64(file.code.bytes).toString("hex"));
  });
  it("gives the key that signs", () => {
    expect(derive("lunafold/recovery-sign/1").toString("base64url")).toBe(file.code.signSeed);
    expect(publicOf(file.code.signSeed)).toBe(file.code.sign);
  });
  // DeriveKeyPair of RFC 9180, §7.1.3, for DHKEM(P-256, HKDF-SHA256).
  it("gives the key that opens values", () => {
    const hmac = (key: Uint8Array, ...data: (string | Uint8Array)[]) => {
      const h = createHmac("sha256", key);
      for (const d of data) h.update(d);
      return h.digest();
    };
    const suite = Buffer.from("4b454d0010", "hex");
    const prk = hmac(Buffer.alloc(32), "HPKE-v1", suite, "dkp_prk", derive("lunafold/recovery-seal/1"));
    const pair = createECDH("prime256v1");
    pair.setPrivateKey(hmac(prk, Buffer.from([0, 32]), "HPKE-v1", suite, "candidate", Buffer.from([0]), Buffer.from([1])));
    expect(pair.getPublicKey("base64url")).toBe(file.code.seal);
  });
});

describe("the signed bytes", () => {
  const head: SignedHead = { format: 1, key: 0, by: "recovery", list: 1 };

  it("refuse what could give the same bytes twice", () => {
    expect(() => signedBytes("list", "dep", head, "a\0b")).toThrow();
    expect(() => signedBytes("list", "a\0b", head)).toThrow();
    expect(() => signedBytes("list", "dep", head, "\ud800")).toThrow();
    expect(signedBytes("list", "dep", head, "\u{1f319}").length).toBeGreaterThan(0);
  });
  it("refuse another form of a list's hash", () => expect(() => signedBytes("start", "dep", { ...head, chain: "0123456789abcde" })).toThrow());
  it("refuse a format that is not known", () => expect(() => signedBytes("list", "dep", { ...head, format: 2 })).toThrow());
  it("have the purposes of the schema", () => expect([...SIGNED_PURPOSES]).toEqual(readJson("schema", "trust.json").$defs.SignedPurpose.enum));
});
