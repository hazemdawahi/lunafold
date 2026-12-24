// Router entry (B1): WebDAV first (webdav.md §1), then device and viewer WebSockets, the share target, the JSON API
// and finally the web app's static assets.
import { FilesError } from "../../contracts/ts/src/files-service.ts";
import type { Env } from "./env.ts";
import { emptyResponse, errorResponse } from "./lib/http.ts";
import { handleWebDav } from "./webdav/index.ts";
import { handleApi } from "./worker/api.ts";
import { davContext } from "./worker/files-service.ts";
import { control, unreachable } from "./worker/rpc.ts";

export { Blobs } from "./blobs/shard.ts";
export { Control } from "./control/control.ts";
export type { Env } from "./env.ts";

const isDav = (path: string) => path === "/dav" || path.startsWith("/dav/");

/** files-api.md §11.4: without a service worker the share POST is bounced to the page, body unread. */
function shareTarget(request: Request): Response {
  if (request.method !== "POST") return errorResponse(new FilesError("method_not_allowed", "use POST", { allow: ["POST"] }));
  return emptyResponse(303, { Location: "/#/share?error=no_service_worker" });
}

export default {
  async fetch(request, env, ctx): Promise<Response> {
    const path = new URL(request.url).pathname;
    const waitUntil = (p: Promise<unknown>) => ctx.waitUntil(p);
    if (isDav(path)) return handleWebDav(request, davContext(env, waitUntil));
    try {
      if (path.startsWith("/v1/ws/")) {
        try {
          return await control(env).fetch(request);
        } catch (err) {
          return errorResponse(unreachable(err));
        }
      }
      if (path === "/share-target") return shareTarget(request);
      if (path === "/v1" || path.startsWith("/v1/")) return await handleApi(request, env, ctx);
      return await env.ASSETS.fetch(request);
    } catch (err) {
      return errorResponse(err);
    }
  },
} satisfies ExportedHandler<Env>;
