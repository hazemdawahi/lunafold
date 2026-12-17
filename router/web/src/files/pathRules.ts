import { isProtectedIn, type Space } from "../contract.ts";
import { statusApi } from "../api/routes.ts";
import { app } from "../state/app.ts";

// The never-synced and protected rules (state.md §10.3–§10.4) as the router applies them in one space: in a space with
// `caseInsensitive: true` they compare folded, so `.VSCODE/tasks.json` is protected there and not in a case-sensitive
// space. The flag is the space's (files-api.md §6).

/** A space the page has not loaded yet counts as case-insensitive, the default for new spaces (files-api.md §6). */
export function caseInsensitiveIn(spaces: readonly Pick<Space, "spaceId" | "caseInsensitive">[] | null | undefined, ns: string): boolean {
  return spaces?.find((s) => s.spaceId === ns)?.caseInsensitive ?? true;
}

/** The flag from the status the page holds, else from `GET /v1/spaces`. */
export async function caseInsensitiveOf(ns: string): Promise<boolean> {
  const held = app.get().status?.spaces;
  if (held?.some((s) => s.spaceId === ns)) return caseInsensitiveIn(held, ns);
  try {
    return caseInsensitiveIn((await statusApi.spaces()).spaces, ns);
  } catch {
    return true;
  }
}

/** For writes: whether the router treats `path` as protected in space `ns`. */
export async function isProtectedPath(ns: string, path: string): Promise<boolean> {
  return isProtectedIn(path, await caseInsensitiveOf(ns));
}

/** For rendering: the rules with the flag of the spaces the page holds now. */
export function isProtectedAt(spaces: readonly Pick<Space, "spaceId" | "caseInsensitive">[] | null | undefined, ns: string, path: string): boolean {
  return isProtectedIn(path, caseInsensitiveIn(spaces, ns));
}
