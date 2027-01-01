// What control/lists.ts uses beside node-crypto.d.ts: a passkey's key comes as a SubjectPublicKeyInfo.
declare module "node:crypto" {
  interface KeyObject {
    readonly asymmetricKeyType?: string;
    readonly asymmetricKeyDetails?: { namedCurve?: string };
  }
  export function createPublicKey(key: { key: Uint8Array; format: "der"; type: "spki" }): KeyObject;
  /** An ECDSA signature is in DER, as a passkey gives it. */
  export function verify(algorithm: "sha256", data: Uint8Array, key: KeyObject, signature: Uint8Array): boolean;
}
