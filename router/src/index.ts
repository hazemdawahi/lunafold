// Router entry (B1): WebDAV first (webdav.md §1), then device and viewer WebSockets, the share target, the JSON API
// and finally the web app's static assets.
import { FilesError } from "../../contracts/ts/src/files-service.ts";
import { awakeIn, NOT_IN_THIS_VERSION } from "../../contracts/ts/src/launch.ts";
import type { Env } from "./env.ts";
import { emptyResponse, errorResponse } from "./lib/http.ts";
import { handleWebDav } from "./webdav/index.ts";
import { handleApi } from "./worker/api.ts";
import { davContext } from "./worker/files-service.ts";
import { control, unreachable, unwrap } from "./worker/rpc.ts";

export { Blobs } from "./blobs/shard.ts";
export { Control } from "./control/control.ts";
export type { Env } from "./env.ts";

const isDav = (path: string) => path === "/dav" || path.startsWith("/dav/");

/** files-api.md §11.4: without a service worker the share POST is bounced to the page, body unread. */
function shareTarget(request: Request): Response {
  if (request.method !== "POST") return errorResponse(new FilesError("method_not_allowed", "use POST", { allow: ["POST"] }));
  return emptyResponse(303, { Location: "/#/share?error=no_service_worker" });
}

/** Where the web app has its scripts, fonts and pictures. */
const FILE = /^\/(?:assets|fonts|icons)\/|^\/theme\.js$/;

/**
 * A path of the web app (config.md §4, D-1128): Cloudflare hands the Worker only one without a file. The page answers it,
 * but never in the place of a file that this version does not have: a browser would keep it under that name for a year.
 */
async function asset(request: Request, env: Env): Promise<Response> {
  const url = new URL(request.url);
  if (!FILE.test(url.pathname)) return env.ASSETS.fetch(new Request(new URL("/", url), request));
  const file = await env.ASSETS.fetch(request);
  const gone = file.status === 404 || file.headers.get("Content-Type")?.startsWith("text/html") === true;
  return gone ? emptyResponse(404) : file;
}

export default {
  async fetch(request, env, ctx): Promise<Response> {
    const path = new URL(request.url).pathname;
    const waitUntil = (p: Promise<unknown>) => ctx.waitUntil(p);
    const awake = awakeIn(env);
    // launch.md §3: nobody is asked for a password, and nothing of the request is read.
    if (isDav(path) && !awake("file_apps")) return new Response(NOT_IN_THIS_VERSION, { status: 501, headers: { "Content-Type": "text/plain; charset=utf-8" } });
    try {
      if (isDav(path)) return (await unwrap(control(env).davSleeps())) ? emptyResponse(404) : await handleWebDav(request, davContext(env, waitUntil));
      if (path.startsWith("/v1/ws/")) {
        try {
          return await control(env).fetch(request);
        } catch (err) {
          return errorResponse(unreachable(err));
        }
      }
      if (path === "/share-target") return awake("page_files") ? shareTarget(request) : emptyResponse(303, { Location: "/" });
      if (path === "/v1" || path.startsWith("/v1/")) return await handleApi(request, env, ctx);
      return await asset(request, env);
    } catch (err) {
      return errorResponse(err);
    }
  },
} satisfies ExportedHandler<Env>;
