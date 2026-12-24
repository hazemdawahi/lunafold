import { idb } from "../lib/idb.ts";
import type { Eol } from "./editorDoc.ts";

// IndexedDB records: editor drafts (files-api.md §11.2 step 4) and open-in-app items (§11.3).

export interface Draft {
  ns: string;
  path: string;
  text: string;
  baseEtag: string;
  bom: boolean;
  eol: Eol;
  savedAt: number;
}

export interface OpenInAppRecord {
  namespace: string;
  path: string;
  version: number;
  contentId: string;
  name: string;
  openedAt: number;
  lockId?: string | null;
}

const key = (ns: string, path: string) => `${ns}\u0000${path}`;

export const drafts = {
  get: (ns: string, path: string) => idb.get<Draft>("drafts", key(ns, path)),
  put: (d: Draft) => idb.put("drafts", key(d.ns, d.path), d),
  remove: (ns: string, path: string) => idb.delete("drafts", key(ns, path)),
  /** Every file with changes that were never saved, the newest first. */
  async list(): Promise<Draft[]> {
    return (await idb.entries<Draft>("drafts")).map(([, d]) => d).sort((a, b) => b.savedAt - a.savedAt);
  },
};

export const openInApp = {
  get: (ns: string, path: string) => idb.get<OpenInAppRecord>("openInApp", key(ns, path)),
  put: (r: OpenInAppRecord) => idb.put("openInApp", key(r.namespace, r.path), r),
  remove: (ns: string, path: string) => idb.delete("openInApp", key(ns, path)),
  async list(): Promise<OpenInAppRecord[]> {
    return (await idb.entries<OpenInAppRecord>("openInApp")).map(([, v]) => v).sort((a, b) => b.openedAt - a.openedAt);
  },
};

/** Empties all of it: the owner signs this browser out (ui/more/signOut.tsx), and who opens it next finds nothing of his. */
export async function forgetRecords(): Promise<void> {
  await Promise.all((["drafts", "openInApp", "shares"] as const).map((store) => idb.clear(store)));
}

/**
 * Matches a received file to recorded open-in-app items by name (files-api.md §11.4): exactly one match is
 * proposed; several or none make the page ask.
 */
export function matchByName(name: string, records: OpenInAppRecord[]): { match: OpenInAppRecord | null; candidates: OpenInAppRecord[] } {
  const exact = records.filter((r) => r.name === name);
  if (exact.length === 1) return { match: exact[0]!, candidates: exact };
  const folded = records.filter((r) => r.name.toLowerCase() === name.toLowerCase());
  if (exact.length === 0 && folded.length === 1) return { match: folded[0]!, candidates: folded };
  return { match: null, candidates: exact.length > 1 ? exact : folded.length > 1 ? folded : records };
}
