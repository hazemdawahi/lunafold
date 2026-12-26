import type { ElicitationAnswer, PromptContentBlock } from "../contract.ts";

// The browser's small database of the taps that the hub may not have yet (contracts/auth.md §9): the words of a message with
// the ids of its photos, and the ids of an answer. Never what a form asks for in secret, a photo's bytes or a token.
// state/sending.ts is the only one that uses it.

export interface Tap {
  /** The key of a message, or the request that an answer is for. */
  id: string;
  /** When the web session began that it belongs to; null while the page did not know it. */
  owner: number | null;
  sessionId: string;
  at: number;
  /** The page that sends it now, and until when no other page does. */
  by: string;
  until: number;
  message?: {
    text: string;
    /** What the hub gets; null until its photos and files are there. */
    content: PromptContentBlock[] | null;
    after: string | null;
    waits: boolean;
    first?: string | undefined;
  };
  answer?: { optionId: string } | { response: ElicitationAnswer };
}

let opened: Promise<IDBDatabase> | null = null;

const open = (): Promise<IDBDatabase> =>
  (opened ??= new Promise((resolve, reject) => {
    const req = indexedDB.open("lunafold-taps", 1);
    req.onupgradeneeded = () => void req.result.createObjectStore("taps", { keyPath: "id" });
    req.onsuccess = () => {
      req.result.onclose = () => (opened = null);
      resolve(req.result);
    };
    req.onerror = () => reject(req.error);
  }));

async function once(mode: IDBTransactionMode, work: (taps: IDBObjectStore) => void): Promise<void> {
  const tx = (await open()).transaction("taps", mode);
  work(tx.objectStore("taps"));
  await new Promise<void>((resolve, reject) => {
    tx.oncomplete = () => resolve();
    tx.onabort = () => reject(tx.error);
  });
}

/** `work` may run twice: a browser can end the database under a page that goes on, as iOS does with an app that nobody sees. */
function run(mode: IDBTransactionMode, work: (taps: IDBObjectStore) => void): Promise<void> {
  return once(mode, work).catch(() => {
    opened = null;
    return once(mode, work);
  });
}

export const tapsDb = {
  async all(): Promise<Tap[]> {
    let all: Tap[] = [];
    await run("readonly", (taps) => {
      const req = taps.getAll() as IDBRequest<Tap[]>;
      req.onsuccess = () => (all = req.result);
    });
    return all;
  },
  /** Reads an entry and writes what `next` makes of it, with no other page in between; undefined takes it out. */
  change: (id: string, next: (tap: Tap | undefined) => Tap | undefined): Promise<void> =>
    run("readwrite", (taps) => {
      const req = taps.get(id) as IDBRequest<Tap | undefined>;
      req.onsuccess = () => {
        const tap = next(req.result);
        if (tap) taps.put(tap);
        else taps.delete(id);
      };
    }),
  clear: (): Promise<void> => run("readwrite", (taps) => void taps.clear()),
};
