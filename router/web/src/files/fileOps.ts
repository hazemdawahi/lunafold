import { isProtectedIn, type Change, type CommitResult, type Entry } from "../contract.ts";
import { isApiError } from "../api/errors.ts";
import { withStepUp } from "../auth/stepUp.ts";
import { escapeRemote } from "../render/remoteText.tsx";
import { caseInsensitiveOf } from "./pathRules.ts";
import { commit } from "./upload.ts";

// Single-change commits from the file screens. Changes that touch a protected path go out with `allowProtected`
// after a step-up (state.md §10.4); the caller has already asked the owner. The router also checks every entry a
// recursive delete, a move or a copy removes or creates, so a protected file inside a folder comes back as
// `403 protected_path {path}`: then the page asks for the passkey and sends the change again with `allowProtected`.

/** Whether the change's own paths are protected; `caseInsensitive` is the space's flag (folded rules). */
export function touchesProtected(change: Change, caseInsensitive: boolean): boolean {
  if (change.op === "move" || change.op === "copy") return isProtectedIn(change.from, caseInsensitive) || isProtectedIn(change.to, caseInsensitive);
  return isProtectedIn(change.path, caseInsensitive);
}

export async function commitOne(ns: string, change: Change, message: string): Promise<CommitResult | null> {
  const allowed = () => commit(ns, [change], { message, autoParents: true, allowProtected: true });
  if (touchesProtected(change, await caseInsensitiveOf(ns))) return withStepUp(allowed, { reason: "Change a protected file" });
  try {
    return await commit(ns, [change], { message, autoParents: true });
  } catch (e) {
    if (!isApiError(e, "protected_path")) throw e;
    const inside = change.op === "move" || change.op === "copy" || (change.op === "delete" && change.recursive === true);
    const what = inside ? "Change protected files inside this folder" : "Change a protected file";
    const path = typeof e.details.path === "string" ? e.details.path : null;
    return withStepUp(allowed, { reason: path ? `${what} (${escapeRemote(path)})` : what });
  }
}

export function deleteChange(e: Entry): Change {
  return { op: "delete", path: e.path, base: { version: e.version }, ...(e.kind === "dir" ? { recursive: true } : {}) };
}

export function moveChange(e: Entry, to: string): Change {
  return { op: "move", from: e.path, to, base: { version: e.version }, toBase: { absent: true } };
}

/** "Use this version" for a conflict copy: move it over the original (files-api.md §8.7). */
export function resolveWithCopy(copy: Entry, original: Entry | null): Change {
  return { op: "move", from: copy.path, to: copy.conflictOf!.path, base: { version: copy.version }, toBase: original ? { version: original.version } : { absent: true } };
}
