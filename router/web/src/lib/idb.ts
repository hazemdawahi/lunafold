// A minimal promise wrapper over IndexedDB, shared by the page and the service worker.
export const DB_NAME = "lunafold";
export const DB_VERSION = 1;
export type StoreName = "drafts" | "openInApp" | "shares";
const STORES: StoreName[] = ["drafts", "openInApp", "shares"];

let dbPromise: Promise<IDBDatabase> | null = null;

function promisify<T>(req: IDBRequest<T>): Promise<T> {
  return new Promise((resolve, reject) => {
    req.onsuccess = () => resolve(req.result);
    req.onerror = () => reject(req.error);
  });
}

export function openDb(): Promise<IDBDatabase> {
  if (dbPromise) return dbPromise;
  dbPromise = new Promise<IDBDatabase>((resolve, reject) => {
    const req = indexedDB.open(DB_NAME, DB_VERSION);
    req.onupgradeneeded = () => {
      const db = req.result;
      for (const name of STORES) if (!db.objectStoreNames.contains(name)) db.createObjectStore(name);
    };
    req.onsuccess = () => resolve(req.result);
    req.onerror = () => reject(req.error);
    req.onblocked = () => reject(new Error("IndexedDB upgrade blocked"));
  });
  dbPromise.catch(() => {
    dbPromise = null;
  });
  return dbPromise;
}

async function withStore<T>(store: StoreName, mode: IDBTransactionMode, fn: (s: IDBObjectStore) => IDBRequest<T>): Promise<T> {
  const db = await openDb();
  const tx = db.transaction(store, mode);
  const result = promisify(fn(tx.objectStore(store)));
  await new Promise<void>((resolve, reject) => {
    tx.oncomplete = () => resolve();
    tx.onerror = () => reject(tx.error);
    tx.onabort = () => reject(tx.error ?? new Error("transaction aborted"));
  });
  return result;
}

export const idb = {
  get<T>(store: StoreName, key: string): Promise<T | undefined> {
    return withStore(store, "readonly", (s) => s.get(key) as IDBRequest<T | undefined>);
  },
  put<T>(store: StoreName, key: string, value: T): Promise<IDBValidKey> {
    return withStore(store, "readwrite", (s) => s.put(value, key));
  },
  delete(store: StoreName, key: string): Promise<undefined> {
    return withStore(store, "readwrite", (s) => s.delete(key));
  },
  clear(store: StoreName): Promise<undefined> {
    return withStore(store, "readwrite", (s) => s.clear());
  },
  async entries<T>(store: StoreName): Promise<Array<[string, T]>> {
    const db = await openDb();
    const tx = db.transaction(store, "readonly");
    const out: Array<[string, T]> = [];
    await new Promise<void>((resolve, reject) => {
      const req = tx.objectStore(store).openCursor();
      req.onsuccess = () => {
        const cursor = req.result;
        if (!cursor) return resolve();
        out.push([String(cursor.key), cursor.value as T]);
        cursor.continue();
      };
      req.onerror = () => reject(req.error);
    });
    return out;
  },
  /** Test hook: forget the cached connection. */
  _reset(): void {
    dbPromise = null;
  },
};
