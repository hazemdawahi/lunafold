import { createHash } from "node:crypto";
import { TOKEN_PREFIXES } from "../contract.ts";

export const sha256Hex = (data: string | Uint8Array): string => createHash("sha256").update(data).digest("hex");

/** auth.md §6: `lfb_` + 32 random bytes in base64url (43 chars); the Worker gets only its SHA-256. */
export function newBootstrapToken(bytes: (n: number) => Uint8Array): { token: string; sha256: string } {
  const token = TOKEN_PREFIXES.bootstrap + Buffer.from(bytes(32)).toString("base64url");
  return { token, sha256: sha256Hex(token) };
}
