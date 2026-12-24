/// <reference lib="webworker" />
import { D } from "../contract.ts";
import { handleShareRequest } from "../files/share.ts";
import { HOME, OPEN_PATH, shownFor } from "./notification.ts";

// Service worker: caches only the app shell (DESIGN §9), receives the Web Share Target POST (files-api.md §11.4) and
// shows the pushes (push.md §8). API (/v1/*) and WebDAV (/dav/*) traffic is never touched or cached.

declare const self: ServiceWorkerGlobalScope;

const CACHE = "lunafold-shell-v1";
const SHELL_KEY = "/";

// With the page all that it starts with: this worker was not in charge yet when the first visit loaded it.
self.addEventListener("install", (event) => {
  event.waitUntil(
    caches
      .open(CACHE)
      .then(async (c) => Promise.all([c.add("/manifest.webmanifest"), keep(c, await fetch(SHELL_KEY))]))
      .catch(() => undefined)
      .then(() => self.skipWaiting()),
  );
});

self.addEventListener("activate", (event) => {
  event.waitUntil(
    (async () => {
      for (const key of await caches.keys()) if (key !== CACHE) await caches.delete(key);
      await self.clients.claim();
    })(),
  );
});

function bypass(path: string): boolean {
  return path.startsWith("/v1/") || path === "/dav" || path.startsWith("/dav/") || path === "/sw.js" || path === "/share-target";
}

/** What a page starts with: its scripts, its styles, its fonts. */
const startFiles = (html: string): string[] => [...new Set([...html.matchAll(/(?:src|href)="(\/(?:assets|fonts)\/[^"]+|\/theme\.js)"/g)].map((m) => m[1]!))];
const isAsset = (file: string): boolean => file.startsWith("/assets/");

/**
 * Keeps a page for the next time, once all it starts with is kept beside it. One that names no script of ours is another
 * page, of whatever stands in front of the hub: the last one stays.
 */
async function keep(cache: Cache, page: Response): Promise<void> {
  if (!page.ok || page.redirected || !(page.headers.get("Content-Type") ?? "").includes("text/html")) return;
  const files = startFiles(await page.clone().text());
  if (!files.some(isAsset)) return;
  const have = await Promise.all(files.map((file) => cache.match(file)));
  await cache.addAll(files.filter((_, i) => !have[i]));
  await cache.put(SHELL_KEY, page);
}

/**
 * The kept shell, or null: one whose script or stylesheet is not kept beside it, or that names none, would show nothing
 * at all.
 */
async function keptShell(cache: Cache): Promise<Response | null> {
  const shell = await cache.match(SHELL_KEY);
  if (!shell) return null;
  const files = startFiles(await shell.clone().text()).filter(isAsset);
  const have = await Promise.all(files.map((file) => cache.match(file)));
  return files.length > 0 && have.every(Boolean) ? shell : null;
}

/**
 * The page from the network, kept for the next time. When the network has not answered after a moment, or not at all,
 * the kept page shows at once: it opens with what it knew last time and asks the hub itself.
 */
async function networkFirstShell(event: FetchEvent): Promise<Response> {
  const cache = await caches.open(CACHE);
  const network = fetch(event.request);
  // The answer that comes after the kept page was shown is still kept, with its files, for the next time.
  event.waitUntil(network.then((res) => keep(cache, res.clone())).catch(() => undefined));
  const late = new Promise<"late">((resolve) => setTimeout(() => resolve("late"), D.webShellFallbackMs));
  const first = await Promise.race([network.catch(() => null), late]);
  if (first instanceof Response) return first;
  const kept = await keptShell(cache);
  if (kept) return kept;
  if (first === null) return (await cache.match(SHELL_KEY)) ?? Response.error();
  return network.catch(() => Response.error());
}

async function cacheFirst(request: Request): Promise<Response> {
  const cache = await caches.open(CACHE);
  const hit = await cache.match(request);
  if (hit) return hit;
  const res = await fetch(request);
  if (res.ok) await cache.put(request, res.clone());
  return res;
}

self.addEventListener("fetch", (event) => {
  const req = event.request;
  const url = new URL(req.url);
  if (url.origin !== self.location.origin) return;
  if (req.method === "POST" && url.pathname === "/share-target") {
    event.respondWith(handleShareRequest(req, self.location.origin));
    return;
  }
  if (req.method !== "GET" || bypass(url.pathname)) return;
  if (req.mode === "navigate") {
    event.respondWith(networkFirstShell(event));
    return;
  }
  // All of these keep their names for good: a file that changes gets another one.
  if (/^\/(assets|fonts|icons)\//.test(url.pathname) || url.pathname === "/theme.js") event.respondWith(cacheFirst(req));
});

self.addEventListener("push", (event) => {
  // Safari and Firefox show the message by themselves. One that asks the worker first hands it over ready-made: it stays.
  if ((event as { notification?: unknown }).notification) return;
  const { title, options } = shownFor(event.data?.text() ?? "", self.location.origin);
  event.waitUntil(self.registration.showNotification(title, options));
});

self.addEventListener("notificationclick", (event) => {
  event.notification.close();
  event.waitUntil(show((event.notification.data as { path: string } | null)?.path ?? HOME));
});

/** Brings the app's open window to the front on this path, or opens one. An approval is a page of its own. */
async function show(path: string): Promise<void> {
  const open = await self.clients.matchAll({ type: "window", includeUncontrolled: true });
  const app = open.find((w) => w.frameType !== "nested" && new URL(w.url).pathname === "/");
  if (!app || !path.startsWith("/#")) return void (await self.clients.openWindow(path));
  app.postMessage({ type: OPEN_PATH, path });
  await app.focus();
}
