// The node:crypto exports the router uses (available under the nodejs_compat flag; no @types/node installed). WebCrypto
// cannot check a signature inside a SQLite transaction, since it answers later.
declare module "node:crypto" {
  interface KeyObject {
    readonly type: string;
  }
  export function createPublicKey(key: { key: { kty: "OKP"; crv: "Ed25519"; x: string }; format: "jwk" }): KeyObject;
  /** `null`: the algorithm is the key's. */
  export function verify(algorithm: null, data: Uint8Array, key: KeyObject, signature: Uint8Array): boolean;
}
