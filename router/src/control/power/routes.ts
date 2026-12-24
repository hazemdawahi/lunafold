// `/v1/machines/{id}/stop`, `start`, `restart` and `start-key` (power.md §14).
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

/** Builds the MachineStatus of a server; throws `404 not_found` for an id that is no machine's. */
type Status = (req: Req, id: DeviceId) => unknown;

function act(req: Req, id: DeviceId, status: Status, order: (by: DeviceId | null) => Refusal | null): ApiReply {
  status(req, id);
  const refused = order(isDevice(req.principal) ? req.principal.id : null);
  if (refused === null) return reply(202, status(req, id));
  const { code, details } = refused;
  return reply(409, { error: { code, message: WORDS[code], retryable: code === "machine_busy", ...(details !== undefined && { details }) } });
}

/** Also behind `/v1/machine/stop` and `/v1/machine/start`. */
export const stopServer = (o: Orders, status: Status, req: Req, id: DeviceId, body: PowerStopRequest): ApiReply => act(req, id, status, (by) => o.stop(id, body, by));
export function startServer(o: Orders, status: Status, req: Req, id: DeviceId): ApiReply {
  if (o.startNeedsUnlock(id)) requireStepUp(req);
  return act(req, id, status, (by) => o.start(id, by));
}

export function powerRoutes(o: Orders, status: Status): Route[] {
  const idOf = (req: Req): DeviceId => req.params["id"]!;
  return [
    route("POST", "/v1/machines/{id}/stop", ["laptop", "web", "admin"], (req) => stopServer(o, status, req, idOf(req), stopRequest(bodyOf(req)))),
    route("POST", "/v1/machines/{id}/start", ["laptop", "web", "admin"], (req) => startServer(o, status, req, idOf(req))),
    route("POST", "/v1/machines/{id}/restart", ["web", "admin"], (req) => {
      const body = stopRequest(bodyOf(req));
      return act(req, idOf(req), status, () => o.restart(idOf(req), body));
    }),
    route("POST", "/v1/machines/{id}/start-key", ["web", "admin"], (req) => {
      requireStepUp(req);
      const asked = isAdmin(req.principal) ? req.principal.issuer : null;
      return act(req, idOf(req), status, () => o.offerKey(idOf(req), asked));
    }),
  ];
}
