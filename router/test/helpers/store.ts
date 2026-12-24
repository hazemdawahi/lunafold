// What the hub has stored, looked at beside its routes: in its bucket, or in its own storage (state.md §2.4).
import { env } from "cloudflare:workers";
import { blobStore } from "../../src/lib/store.ts";

const store = blobStore(env);

export const inStore = {
  head: (key: string) => store.head(key),
  /** By name, as a bucket lists them; the own storage has an order of its own. */
  list: async (o: { prefix: string }) => ({ objects: (await store.list(o.prefix, null, 1000)).objects.sort((a, b) => (a.key < b.key ? -1 : 1)) }),
  get: async (key: string) => {
    const text = await store.getText(key);
    return text === null ? null : { text: async () => text, json: async <T>() => JSON.parse(text) as T };
  },
  put: (key: string, body: string | Uint8Array) => store.put(key, body),
  delete: (key: string) => store.delete([key]),
};
