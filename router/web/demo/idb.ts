import type { idb as real, StoreName } from "../src/lib/idb.ts";

// The app's database (src/lib/idb.ts) in memory: words that a visitor typed and did not save end with the page. vite.config.ts
// puts this file in its place. Like the real one it keeps and gives copies, and lists them by their keys.

const stores = new Map<StoreName, Map<string, unknown>>();
const of = (store: StoreName) => stores.get(store) ?? stores.set(store, new Map()).get(store)!;

export const idb: Omit<typeof real, "_reset"> = {
  get: async <T>(store: StoreName, key: string) => structuredClone(of(store).get(key)) as T | undefined,
  put: async (store, key, value) => (of(store).set(key, structuredClone(value)), key),
  delete: async (store, key) => void of(store).delete(key),
  clear: async (store) => of(store).clear() as undefined,
  entries: async <T>(store: StoreName) => structuredClone([...of(store)].sort(([a], [b]) => (a < b ? -1 : 1))) as Array<[string, T]>,
};
