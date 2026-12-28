import { beforeAll } from "vitest";

// Runs before each unit test file (vite.config.ts `setupFiles`). Most of them are about the page with sessions of our own,
// so the browser says from last time that it is that page (state/app.ts OUR_SESSIONS_KEY). A test of the page without them
// says `app.set({ ourSessions: false })` itself, or takes the entry away before it imports state/app.ts.
//
// It imports nothing of the page: what a test puts in a module's place has to come first.

const KEY = "lunafold.sessions";
if (typeof localStorage === "undefined") {
  const kept = new Map([[KEY, "on"]]);
  const storage = { getItem: (k: string) => kept.get(k) ?? null, setItem: (k: string, v: string) => void kept.set(k, String(v)), removeItem: (k: string) => void kept.delete(k), clear: () => kept.clear() };
  Object.defineProperty(globalThis, "localStorage", { value: storage, configurable: true, writable: true });
  // Only while the test's modules load: a test in Node has no storage, as before.
  beforeAll(() => void Reflect.deleteProperty(globalThis, "localStorage"));
} else localStorage.setItem(KEY, "on");
