// `/v1/machines/{id}/stop`, `start`, `restart` and `start-key` (power.md §14). Not in the router's table yet.
import type { DeviceId, PowerStopRequest } from "../../../../contracts/ts/src/index.ts";
import { bodyOf, invalid, isAdmin, isDevice, optStr, reply, requireStepUp, route, type Req, type Route } from "../http.ts";
import type { ApiReply } from "../types.ts";
import type { Orders, Refusal } from "./orders.ts";

const WORDS: Record<Refusal["code"], string> = {
  would_erase: "stopping this server erases its local disks",
  machine_busy: "programs that an agent started still run on this server",
  invalid_state: "this server cannot do that now",
  machine_always_on: "Lunafold cannot stop this server and start it again",
  start_key_unavailable: "there is no start key for this server",
};

export function stopRequest(b: Record<string, unknown>): PowerStopRequest {
  const yes = (name: "now" | "eraseOK" | "endPrograms"): Partial<PowerStopRequest> => {
    if (b[name] === undefined) return {};
    if (b[name] !== true) throw invalid(name, "type");
    return { [name]: true };
  };
  const loseLeft = optStr(b, "loseLeft", { pattern: /^[0-9a-f]{64}$/ });
  return { ...yes("now"), ...yes("eraseOK"), ...yes("endPrograms"), ...(loseLeft !== undefined && { loseLeft }) };
}

/** `status` builds the MachineStatus of a server, and throws `404 not_found` for an id that is no machine's. */
export function powerRoutes(o: Orders, status: (req: Req, id: DeviceId) => unknown): Route[] {
  const act = (req: Req, order: (id: DeviceId, by: DeviceId | null) => Refusal | null): ApiReply => {
    const id = req.params["id"]!;
    status(req, id);
    const refused = order(id, isDevice(req.principal) ? req.principal.id : null);
    if (refused === null) return reply(202, status(req, id));
    const { code, details } = refused;
    return reply(409, { error: { code, message: WORDS[code], retryable: code === "machine_busy", ...(details !== undefined && { details }) } });
  };
  return [
    route("POST", "/v1/machines/{id}/stop", ["laptop", "web", "admin"], (req) => {
      const body = stopRequest(bodyOf(req));
      return act(req, (id, by) => o.stop(id, body, by));
    }),
    route("POST", "/v1/machines/{id}/start", ["laptop", "web", "admin"], (req) => {
      if (o.startNeedsUnlock(req.params["id"]!)) requireStepUp(req);
      return act(req, (id, by) => o.start(id, by));
    }),
    route("POST", "/v1/machines/{id}/restart", ["web", "admin"], (req) => {
      const body = stopRequest(bodyOf(req));
      return act(req, (id) => o.restart(id, body));
    }),
    route("POST", "/v1/machines/{id}/start-key", ["web", "admin"], (req) => {
      requireStepUp(req);
      const asked = isAdmin(req.principal) ? req.principal.issuer : null;
      return act(req, (id) => o.offerKey(id, asked));
    }),
  ];
}
