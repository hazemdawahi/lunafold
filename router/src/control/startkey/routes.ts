// `/v1/devices/{id}/start-key` (power.md §8.5). Only an admin token adds a key, and the owner approves each of those with
// a fresh passkey step-up (auth.md §4.1): neither a laptop's own token nor an open page is enough. Removing one from the
// page takes a step-up too: without the key a server that is off stays off until a laptop is on.
import { bodyOf, isAdmin, reply, requireStepUp, route, type Route } from "../http.ts";

export function startKeyRoutes(): Route[] {
  const path = "/v1/devices/{id}/start-key";
  return [
    route("PUT", path, ["admin"], async (req) => {
      const admin = req.principal;
      const stillValid = () => isAdmin(admin) && req.app.auth.hasAdminToken(admin.credHash);
      return reply(200, await req.app.startKeys.put(req.params["id"]!, bodyOf(req), req.at, stillValid));
    }),
    route("GET", path, ["laptop", "web", "admin"], (req) => {
      req.app.startKeys.requireMachine(req.params["id"]!);
      return reply(200, req.app.startKeys.view(req.params["id"]!));
    }),
    route("DELETE", path, ["web", "admin"], (req) => {
      requireStepUp(req);
      req.app.startKeys.requireMachine(req.params["id"]!);
      req.app.startKeys.remove(req.params["id"]!, req.at);
      return reply(204);
    }),
  ];
}
