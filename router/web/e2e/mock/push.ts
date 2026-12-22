import statusExample from "../../../../contracts/examples/push/PushStatus.json" with { type: "json" };
import { D, PUSH_HOSTS, type AddPushAddressRequest, type PushAddress, type PushStatus, type PushTestResponse } from "../../src/contract.ts";
import type { State, WebSessionRec } from "./state.ts";
import { fail, noContent, ok, ulid, type ApiReq, type Out } from "./util.ts";

// Push notifications of the mock router (push.md §7). It sends no push: a test hands its message to the browser itself.

export interface PushState extends Omit<PushStatus, "addresses"> {
  /** With what an answer never has: the endpoint, and the web session that sent it last (null: of a browser the test made up). */
  addresses: Array<PushAddress & { endpoint: string; webSessionId: string | null }>;
  /** What `POST /v1/push/test` answers. */
  test: PushTestResponse;
}

export const createPush = (): PushState => ({ publicKey: statusExample.publicKey, waits: true, finished: true, last: null, open: [], addresses: [], removed: [], test: { result: "sent" } });

const shown = ({ endpoint: _endpoint, webSessionId: _session, ...address }: PushState["addresses"][number]): PushAddress => address;

function status(st: State): PushStatus {
  const { test: _test, addresses, ...rest } = st.push;
  return { ...rest, addresses: addresses.map(shown) };
}

function endpointAllowed(endpoint: unknown): boolean {
  if (typeof endpoint !== "string" || endpoint.length > D.pushEndpointMaxChars || !URL.canParse(endpoint)) return false;
  const { protocol, port, hostname } = new URL(endpoint);
  const known = (PUSH_HOSTS.exact as readonly string[]).includes(hostname) || PUSH_HOSTS.under.some((h) => hostname.endsWith(`.${h}`));
  return protocol === "https:" && port === "" && known;
}

export function pushRoutes(st: State, r: ApiReq, ws: WebSessionRec | null): Out | null {
  const push = st.push;
  // An address goes with its web session: logout, revocation, a deleted passkey (push.md §6).
  const alive = new Set([...st.webSessions.values()].map((w) => w.webSessionId));
  push.addresses = push.addresses.filter((a) => a.webSessionId === null || alive.has(a.webSessionId));
  const body = (r.body ?? {}) as Record<string, unknown>;
  switch (`${r.method} ${r.path}`) {
    case "GET /v1/push":
      return ok(status(st));
    case "PATCH /v1/push": {
      const keys = Object.keys(body);
      if (keys.length === 0 || keys.some((k) => !["waits", "finished"].includes(k) || typeof body[k] !== "boolean")) fail(422, "invalid_request");
      Object.assign(push, body);
      return ok(status(st));
    }
    case "POST /v1/push/addresses": {
      const { endpoint, keys } = body as Partial<AddPushAddressRequest>;
      if (!endpointAllowed(endpoint)) fail(422, "invalid_request", { field: "endpoint" });
      if (!/^[\w-]{87}$/.test(keys?.p256dh ?? "") || !/^[\w-]{22}$/.test(keys?.auth ?? "")) fail(422, "invalid_request", { field: "keys" });
      const old = push.addresses.find((a) => a.endpoint === endpoint);
      const address = { pushId: old?.pushId ?? `psh_${ulid()}`, userAgent: ws!.userAgent, seenAt: Date.now(), endpoint: endpoint!, webSessionId: ws!.webSessionId };
      push.addresses = [...push.addresses.filter((a) => a !== old), address];
      return ok(shown(address));
    }
    case "POST /v1/push/test": {
      const address = push.addresses.find((a) => a.pushId === body.pushId);
      if (!address) fail(404, "not_found");
      if (push.test.result === "gone") push.addresses = push.addresses.filter((a) => a !== address);
      if (push.test.result === "refused") address!.refused = true;
      return ok(push.test);
    }
  }
  const id = /^\/v1\/push\/addresses\/([^/]+)$/.exec(r.path)?.[1];
  if (!id || r.method !== "DELETE") return null;
  // `off=1` turns another browser off: its id waits in `removed` until that browser has deleted it (push.md §6).
  const off = r.query.get("off") === "1";
  const left = push.addresses.filter((a) => a.pushId !== id);
  if (left.length === push.addresses.length && (off || !push.removed.includes(id))) fail(404, "not_found");
  push.addresses = left;
  push.removed = [...push.removed.filter((x) => x !== id), ...(off ? [id] : [])];
  return noContent();
}
