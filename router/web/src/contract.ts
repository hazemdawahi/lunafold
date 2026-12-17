// The one import point for the shared contract types and constants (contracts/ts, imported by relative path).
export * from "../../../contracts/ts/src/index.ts";
// The path rules as the router applies them in a space (folded in case-insensitive spaces, state.md §10.3–§10.4).
export { isNeverSyncedIn, isProtectedIn } from "../../../contracts/ts/src/files-service.ts";
import { DEFAULTS } from "../../../contracts/ts/src/index.ts";

/** config.md §9 values (names are the contract's; never use other numbers for them). */
export const D = DEFAULTS;

/** Version string sent as `hello.appVersion` (component semver, architecture.md §4.2). */
export const APP_VERSION = "0.1.0";
