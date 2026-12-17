/// <reference lib="webworker" />
import { handleShareRequest } from "../files/share.ts";

// Service worker: caches only the app shell (DESIGN §9) and receives the Web Share Target POST (files-api.md
// §11.4). API (/v1/*) and WebDAV (/dav/*) traffic is never touched or cached.

declare const self: ServiceWorkerGlobalScope;

const CACHE = "lunafold-shell-v1";
const SHELL_KEY = "/";

self.addEventListener("install", (event) => {
  event.waitUntil(
    caches
      .open(CACHE)
      .then((c) => c.addAll([SHELL_KEY, "/manifest.webmanifest"]))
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

async function networkFirstShell(request: Request): Promise<Response> {
  const cache = await caches.open(CACHE);
  try {
    const res = await fetch(request);
    if (res.ok && (res.headers.get("Content-Type") ?? "").includes("text/html")) await cache.put(SHELL_KEY, res.clone());
    return res;
  } catch {
    return (await cache.match(SHELL_KEY)) ?? Response.error();
  }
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
    event.respondWith(networkFirstShell(req));
    return;
  }
  if (url.pathname.startsWith("/assets/") || url.pathname.startsWith("/icons/")) event.respondWith(cacheFirst(req));
});
