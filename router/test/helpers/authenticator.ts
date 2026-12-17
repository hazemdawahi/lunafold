// A software WebAuthn authenticator (ES256, attestation "none", discoverable credential) for tests: it builds real
// registration and assertion responses that @simplewebauthn/server verifies, so no auth bypass exists in the router.
import type { AuthenticationResponseJSON, RegistrationResponseJSON } from "../../../contracts/ts/src/index.ts";

/** The parts of the ceremony options this authenticator reads (contract and @simplewebauthn shapes both fit). */
type CreationOptions = { challenge: string; user: { id: string } };
type RequestOptions = { challenge: string };

const enc = new TextEncoder();

function b64url(bytes: Uint8Array): string {
  let bin = "";
  for (const b of bytes) bin += String.fromCharCode(b);
  return btoa(bin).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

function concat(...parts: Uint8Array[]): Uint8Array<ArrayBuffer> {
  const out = new Uint8Array(parts.reduce((n, p) => n + p.byteLength, 0));
  let off = 0;
  for (const p of parts) {
    out.set(p, off);
    off += p.byteLength;
  }
  return out;
}

// Minimal CBOR encoder: unsigned/negative ints, byte and text strings, maps.
type Cbor = number | string | Uint8Array | Map<number | string, Cbor>;
function cborHead(major: number, n: number): Uint8Array {
  if (n < 24) return new Uint8Array([(major << 5) | n]);
  if (n < 256) return new Uint8Array([(major << 5) | 24, n]);
  if (n < 65536) return new Uint8Array([(major << 5) | 25, n >> 8, n & 255]);
  return new Uint8Array([(major << 5) | 26, (n >>> 24) & 255, (n >>> 16) & 255, (n >>> 8) & 255, n & 255]);
}
function cbor(v: Cbor): Uint8Array {
  if (typeof v === "number") return v >= 0 ? cborHead(0, v) : cborHead(1, -1 - v);
  if (typeof v === "string") {
    const b = enc.encode(v);
    return concat(cborHead(3, b.byteLength), b);
  }
  if (v instanceof Uint8Array) return concat(cborHead(2, v.byteLength), v);
  const parts: Uint8Array[] = [cborHead(5, v.size)];
  for (const [k, val] of v) parts.push(cbor(k), cbor(val));
  return concat(...parts);
}

/** WebCrypto ECDSA signatures are raw r||s; WebAuthn ES256 wants ASN.1 DER. */
function rawToDer(raw: Uint8Array): Uint8Array {
  const int = (b: Uint8Array) => {
    let i = 0;
    while (i < b.length - 1 && b[i] === 0) i++;
    let v = b.slice(i);
    if (v[0]! & 0x80) v = concat(new Uint8Array([0]), v);
    return concat(new Uint8Array([0x02, v.length]), v);
  };
  const r = int(raw.slice(0, 32));
  const s = int(raw.slice(32, 64));
  return concat(new Uint8Array([0x30, r.length + s.length]), r, s);
}

async function sha256(data: Uint8Array): Promise<Uint8Array> {
  return new Uint8Array(await crypto.subtle.digest("SHA-256", data as Uint8Array<ArrayBuffer>));
}

export class SoftAuthenticator {
  readonly credentialId = crypto.getRandomValues(new Uint8Array(32));
  private keys: CryptoKeyPair | null = null;
  private counter = 0;
  private userHandle: string | null = null;

  constructor(
    readonly origin: string,
    readonly rpId: string,
  ) {}

  get id(): string {
    return b64url(this.credentialId);
  }

  async register(options: CreationOptions): Promise<RegistrationResponseJSON> {
    this.keys = (await crypto.subtle.generateKey({ name: "ECDSA", namedCurve: "P-256" }, true, ["sign", "verify"])) as CryptoKeyPair;
    const jwk = (await crypto.subtle.exportKey("jwk", this.keys.publicKey)) as JsonWebKey;
    const x = Uint8Array.from(atob(jwk.x!.replace(/-/g, "+").replace(/_/g, "/") + "="), (c) => c.charCodeAt(0));
    const y = Uint8Array.from(atob(jwk.y!.replace(/-/g, "+").replace(/_/g, "/") + "="), (c) => c.charCodeAt(0));
    const cose = cbor(
      new Map<number, Cbor>([
        [1, 2],
        [3, -7],
        [-1, 1],
        [-2, x],
        [-3, y],
      ]),
    );
    this.userHandle = options.user.id;
    const rpIdHash = await sha256(enc.encode(this.rpId));
    const flags = 0x01 | 0x04 | 0x08 | 0x10 | 0x40; // UP, UV, BE, BS, AT
    const idLen = new Uint8Array([this.credentialId.byteLength >> 8, this.credentialId.byteLength & 255]);
    const authData = concat(rpIdHash, new Uint8Array([flags, 0, 0, 0, 0]), new Uint8Array(16), idLen, this.credentialId, cose);
    const attestationObject = cbor(
      new Map<string, Cbor>([
        ["fmt", "none"],
        ["attStmt", new Map()],
        ["authData", authData],
      ]),
    );
    const clientData = enc.encode(JSON.stringify({ type: "webauthn.create", challenge: options.challenge, origin: this.origin, crossOrigin: false }));
    return {
      id: this.id,
      rawId: this.id,
      response: { clientDataJSON: b64url(clientData), attestationObject: b64url(attestationObject), transports: ["internal"] },
      type: "public-key",
      clientExtensionResults: {},
      authenticatorAttachment: "platform",
    };
  }

  async assert(options: RequestOptions, opts: { userVerified?: boolean; challenge?: string } = {}): Promise<AuthenticationResponseJSON> {
    if (!this.keys) throw new Error("register first");
    this.counter += 1;
    const rpIdHash = await sha256(enc.encode(this.rpId));
    const flags = 0x01 | (opts.userVerified === false ? 0 : 0x04) | 0x08 | 0x10;
    const count = new Uint8Array([(this.counter >>> 24) & 255, (this.counter >>> 16) & 255, (this.counter >>> 8) & 255, this.counter & 255]);
    const authData = concat(rpIdHash, new Uint8Array([flags]), count);
    const clientData = enc.encode(
      JSON.stringify({ type: "webauthn.get", challenge: opts.challenge ?? options.challenge, origin: this.origin, crossOrigin: false }),
    );
    const signed = concat(authData, await sha256(clientData));
    const raw = new Uint8Array(await crypto.subtle.sign({ name: "ECDSA", hash: "SHA-256" }, this.keys.privateKey, signed));
    return {
      id: this.id,
      rawId: this.id,
      response: {
        clientDataJSON: b64url(clientData),
        authenticatorData: b64url(authData),
        signature: b64url(rawToDer(raw)),
        userHandle: this.userHandle ?? undefined,
      },
      type: "public-key",
      clientExtensionResults: {},
      authenticatorAttachment: "platform",
    };
  }
}
