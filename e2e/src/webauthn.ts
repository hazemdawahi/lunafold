// A software WebAuthn platform authenticator (ES256, discoverable credentials, user verification always performed,
// attestation "none"): what a phone's passkey does, for the owner flows of auth.md §2 without a browser.
import { createHash, createHmac, generateKeyPairSync, randomBytes, sign, type KeyObject } from "node:crypto";
import { encode, type CborValue } from "./cbor.ts";

export interface CredentialDescriptorJSON {
  id: string;
  type: string;
  transports?: string[] | undefined;
}

export interface CreationOptionsJSON {
  rp: { name: string; id?: string | undefined };
  user: { id: string; name: string; displayName: string };
  challenge: string;
  pubKeyCredParams: { alg: number; type: string }[];
  excludeCredentials?: CredentialDescriptorJSON[] | undefined;
  extensions?: { credProps?: boolean | undefined } | undefined;
}

export interface RequestOptionsJSON {
  challenge: string;
  rpId?: string | undefined;
  allowCredentials?: CredentialDescriptorJSON[] | undefined;
  userVerification?: string | undefined;
}

export interface RegistrationResponseJSON {
  id: string;
  rawId: string;
  type: "public-key";
  response: {
    clientDataJSON: string;
    attestationObject: string;
    authenticatorData: string;
    transports: string[];
    publicKeyAlgorithm: number;
    publicKey: string;
  };
  clientExtensionResults: Record<string, unknown>;
  authenticatorAttachment: "platform";
}

export interface AuthenticationResponseJSON {
  id: string;
  rawId: string;
  type: "public-key";
  response: { clientDataJSON: string; authenticatorData: string; signature: string; userHandle: string };
  clientExtensionResults: Record<string, unknown>;
  authenticatorAttachment: "platform";
}

interface StoredCredential {
  id: Buffer;
  rpId: string;
  userHandle: string;
  privateKey: KeyObject;
  counter: number;
  /** What its `prf` answers with (CTAP's hmac-secret). */
  prfSecret: Buffer;
}

const ES256 = -7;
const FLAG_UP = 0x01;
const FLAG_UV = 0x04;
const FLAG_AT = 0x40;

const b64u = (b: Uint8Array): string => Buffer.from(b).toString("base64url");
const sha256 = (b: Uint8Array | string): Buffer => createHash("sha256").update(b).digest();

export class SoftAuthenticator {
  private readonly creds: StoredCredential[] = [];

  /** Credential ids (base64url) this authenticator holds for `rpId`. */
  credentialIds(rpId: string): string[] {
    return this.creds.filter((c) => c.rpId === rpId).map((c) => b64u(c.id));
  }

  /** navigator.credentials.create({publicKey}) on a page at `origin`. */
  create(options: CreationOptionsJSON, origin: string): RegistrationResponseJSON {
    const rpId = options.rp.id ?? new URL(origin).hostname;
    checkOrigin(origin, rpId);
    if (!options.pubKeyCredParams.some((p) => p.type === "public-key" && p.alg === ES256)) {
      throw new Error("NotSupportedError: the relying party does not accept ES256");
    }
    const excluded = new Set((options.excludeCredentials ?? []).map((c) => c.id));
    if (this.creds.some((c) => c.rpId === rpId && excluded.has(b64u(c.id)))) {
      throw new Error("InvalidStateError: this authenticator already holds an excluded credential");
    }
    const { privateKey, publicKey } = generateKeyPairSync("ec", { namedCurve: "P-256" });
    const jwk = publicKey.export({ format: "jwk" });
    if (jwk.x === undefined || jwk.y === undefined) throw new Error("EC key export failed");
    const id = randomBytes(32);
    const cred: StoredCredential = { id, rpId, userHandle: options.user.id, privateKey, counter: 0, prfSecret: randomBytes(32) };
    const cose = encode(
      new Map<number, number | Uint8Array>([
        [1, 2],
        [3, ES256],
        [-1, 1],
        [-2, Buffer.from(jwk.x, "base64url")],
        [-3, Buffer.from(jwk.y, "base64url")],
      ]),
    );
    const idLen = Buffer.alloc(2);
    idLen.writeUInt16BE(id.length);
    const authData = Buffer.concat([authDataHead(rpId, FLAG_UP | FLAG_UV | FLAG_AT, 0), Buffer.alloc(16), idLen, id, cose]);
    const clientData = clientDataJSON("webauthn.create", options.challenge, origin);
    const attestationObject = encode(
      new Map<string, CborValue>([
        ["fmt", "none"],
        ["attStmt", new Map()],
        ["authData", authData],
      ]),
    );
    this.creds.push(cred);
    const ext: Record<string, unknown> = {};
    if (options.extensions?.credProps === true) ext.credProps = { rk: true };
    return {
      id: b64u(id),
      rawId: b64u(id),
      type: "public-key",
      response: {
        clientDataJSON: b64u(clientData),
        attestationObject: b64u(attestationObject),
        authenticatorData: b64u(authData),
        transports: ["internal"],
        publicKeyAlgorithm: ES256,
        publicKey: b64u(publicKey.export({ format: "der", type: "spki" })),
      },
      clientExtensionResults: ext,
      authenticatorAttachment: "platform",
    };
  }

  /** navigator.credentials.get({publicKey}) on a page at `origin` (discoverable when allowCredentials is empty). */
  get(options: RequestOptionsJSON, origin: string): AuthenticationResponseJSON {
    const rpId = options.rpId ?? new URL(origin).hostname;
    checkOrigin(origin, rpId);
    const allowed = new Set((options.allowCredentials ?? []).map((c) => c.id));
    const cred = this.creds.find((c) => c.rpId === rpId && (allowed.size === 0 || allowed.has(b64u(c.id))));
    if (cred === undefined) throw new Error(`NotAllowedError: no credential for ${rpId}`);
    cred.counter += 1;
    const authData = authDataHead(rpId, FLAG_UP | FLAG_UV, cred.counter);
    const clientData = clientDataJSON("webauthn.get", options.challenge, origin);
    const signature = sign("sha256", Buffer.concat([authData, sha256(clientData)]), cred.privateKey);
    return {
      id: b64u(cred.id),
      rawId: b64u(cred.id),
      type: "public-key",
      response: {
        clientDataJSON: b64u(clientData),
        authenticatorData: b64u(authData),
        signature: b64u(signature),
        userHandle: cred.userHandle,
      },
      clientExtensionResults: {},
      authenticatorAttachment: "platform",
    };
  }

  /**
   * What the `prf` extension gives the page with an assertion of this credential, for `eval.first`: the same bytes for the
   * same input (https://www.w3.org/TR/webauthn-3/#prf-extension). It is not in `get`'s answer, which goes to the hub.
   */
  prf(credentialId: string, first: Uint8Array): Buffer {
    const cred = this.creds.find((c) => b64u(c.id) === credentialId);
    if (cred === undefined) throw new Error("NotAllowedError: no such credential");
    return createHmac("sha256", cred.prfSecret).update(sha256(Buffer.concat([Buffer.from("WebAuthn PRF\0"), first]))).digest();
  }
}

function authDataHead(rpId: string, flags: number, counter: number): Buffer {
  const head = Buffer.alloc(37);
  sha256(rpId).copy(head, 0);
  head.writeUInt8(flags, 32);
  head.writeUInt32BE(counter, 33);
  return head;
}

function clientDataJSON(type: string, challenge: string, origin: string): Buffer {
  return Buffer.from(JSON.stringify({ type, challenge, origin, crossOrigin: false }), "utf8");
}

/** The browser rule: the RP ID must be the origin's host or a registrable suffix of it, over https (or localhost). */
function checkOrigin(origin: string, rpId: string): void {
  const u = new URL(origin);
  const host = u.hostname;
  if (u.protocol !== "https:" && host !== "localhost") throw new Error(`SecurityError: ${origin} is not a secure context`);
  if (host !== rpId && !host.endsWith(`.${rpId}`)) throw new Error(`SecurityError: RP ID ${rpId} does not match ${origin}`);
}
