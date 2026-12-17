import { KEYCHAIN_SERVICE } from "./contract.ts";

/** config.md §2. Setup never touches the Keychain; these names only appear in printed instructions. */
export const KEYCHAIN = { service: KEYCHAIN_SERVICE, deviceTokenAccount: "device-token" } as const;
