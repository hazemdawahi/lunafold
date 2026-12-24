// `/v1/devices/{id}/start-key` (power.md §8.5). An admin token adds a key, and the owner approves each of those with a
// fresh passkey step-up (auth.md §4.1). A laptop's own token adds one only with the permit of the owner's yes (power.md
// §8.6). Removing one from the page takes a step-up too: without the key a server that is off stays off until a laptop is on.
import { bodyOf, forbid, isAdmin, isDevice, reply, requireStepUp, route, type Route } from "../http.ts";
import { forgetKey } from "../power/host.ts";

export function startKeyRoutes(): Route[] {
  const path = "/v1/devices/{id}/start-key";
  return [
    route("PUT", path, ["laptop", "admin"], async (req) => {
      const { app, principal: p } = req;
      const id = req.params["id"]!;
      const body = bodyOf(req);
      app.startKeys.requireMachine(id);
      const permitted = () => isDevice(p) && app.devices.get(p.id)?.revokedAt === null && app.orders.permit(id, p.id, body);
      if (isDevice(p) && !permitted()) forbid("a computer adds a start key only after the owner's yes, for the server that he said it for");
      const stillValid = () => (isAdmin(p) ? app.auth.hasAdminToken(p.credHash) : permitted());
      await app.startKeys.put(id, body, req.at, stillValid);
      app.orders.keyStored(id);
      return reply(200, app.startKeys.view(id));
    }),
    route("GET", path, ["laptop", "web", "admin"], (req) => {
      req.app.startKeys.requireMachine(req.params["id"]!);
      return reply(200, req.app.startKeys.view(req.params["id"]!));
    }),
    route("DELETE", path, ["web", "admin"], (req) => {
      requireStepUp(req);
      req.app.startKeys.requireMachine(req.params["id"]!);
      forgetKey(req.app, req.params["id"]!, req.at);
      return reply(204);
    }),
  ];
}
