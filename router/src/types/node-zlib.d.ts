// The one node:zlib export the router uses (available under the nodejs_compat flag; no @types/node installed).
declare module "node:zlib" {
  export function crc32(data: Uint8Array | string, value?: number): number;
}
