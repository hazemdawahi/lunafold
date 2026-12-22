// The routes of push notifications (push.md §7), for a web session alone and without a step-up: whoever has one sees
// more than a push says.
import { DEFAULTS, type PushTestResponse } from "../../../../contracts/ts/src/index.ts";
import { isRecord } from "../../lib/json.ts";
import { bodyOf, forbid, invalid, isWeb, notFound, optBool, queryBool, reply, route, str, type Req, type Route } from "../http.ts";
import { addressView } from "./notify.ts";
import { browserKey, pushUrl } from "./webpush.ts";

const PUBLIC_KEY = { pattern: /^[A-Za-z0-9_-]{87}$/ };
const AUTH_SECRET = { pattern: /^[A-Za-z0-9_-]{22}$/ };

async function status(req: Req) {
  return reply(200, await req.app.notify.status(req.at));
}

async function update(req: Req) {
  const b = bodyOf(req);
  const waits = optBool(b, "waits");
  const finished = optBool(b, "finished");
  if (waits === undefined && finished === undefined) throw invalid("waits", "required");
  req.app.notify.setSwitches({ ...(waits === undefined ? {} : { waits }), ...(finished === undefined ? {} : { finished }) });
  return status(req);
}

async function addAddress(req: Req) {
  const b = bodyOf(req);
  const p = req.principal;
  if (!isWeb(p)) forbid("only a web session has a push address");
  const endpoint = str(b, "endpoint", { max: DEFAULTS.pushEndpointMaxChars });
  if (pushUrl(endpoint) === null) throw invalid("endpoint", "not_allowed");
  if (!isRecord(b["keys"])) throw invalid("keys", "required");
  const p256dh = str(b["keys"], "p256dh", PUBLIC_KEY);
  const auth = str(b["keys"], "auth", AUTH_SECRET);
  try {
    await browserKey(p256dh);
  } catch {
    throw invalid("p256dh", "format");
  }
  const { address, created } = req.app.run(() =>
    req.app.notify.sender.put({ endpoint, p256dh, auth, wssId: p.id, passkeyId: p.passkeyId, userAgent: (req.call.auth.userAgent ?? "").slice(0, 200) }, req.at),
  );
  // It can outlive the sign-in that added it (push.md §6).
  if (created) req.app.warnings.security("push_address_added", { pushId: address.pushId }, req.at);
  return reply(created ? 201 : 200, addressView(address));
}

function removeAddress(req: Req) {
  const pushId = req.params["pushId"]!;
  const { sender } = req.app.notify;
  const known = queryBool(req.query, "off") ? sender.turnOff(pushId, req.at) : sender.drop((a) => a.pushId === pushId) > 0;
  if (!known) notFound("no such push address");
  return reply(204);
}

async function test(req: Req) {
  const pushId = str(bodyOf(req), "pushId", { max: 64 });
  const to = req.app.notify.sender.get(pushId) ?? notFound("no such push address");
  const { result } = await req.app.notify.test(to);
  return reply(200, { result } satisfies PushTestResponse);
}

export function pushRoutes(): Route[] {
  return [
    route("GET", "/v1/push", ["web"], status),
    route("PATCH", "/v1/push", ["web"], update),
    route("POST", "/v1/push/addresses", ["web"], addAddress),
    route("DELETE", "/v1/push/addresses/{pushId}", ["web"], removeAddress),
    route("POST", "/v1/push/test", ["web"], test),
  ];
}
