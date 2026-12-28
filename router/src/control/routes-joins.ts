// The routes of a computer that joins (files-api.md §12, auth.md §4.7); joins.ts has the rules.
import { DEFAULTS, joinText, type CreateJoinRequest, type JoinClaim } from "../../../contracts/ts/src/index.ts";
import { SEAL_KEY } from "../../../contracts/ts/src/values.ts";
import { bodyOf, int, invalid, optStr, reply, requireStepUp, route, str, type Req, type Route } from "./http.ts";
import { askForYes, verifyAssertion } from "./routes-auth.ts";

/** A host name has no spaces, and with one a name could read like a sentence of the page. */
const NAME = { pattern: /^[A-Za-z0-9_-]{1,32}$/ };
const SEMVER = { max: 64, pattern: /^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$/ };
const HASH = { pattern: /^[0-9a-f]{64}$/ };
const NUMBER = { pattern: new RegExp(`^[0-9]{${DEFAULTS.joinNumberDigits}}$`) };

const id = (req: Req): string => req.params["id"]!;
const hashes = (b: Record<string, unknown>) => ({ claimSha256: str(b, "claimSha256", HASH), numberSha256: str(b, "numberSha256", HASH) });
/** One of another form is a wrong one (auth.md §3): it gets the same answer. */
const claimOf = (b: Record<string, unknown>): JoinClaim => str(b, "claim", { max: 200 });

function openDoor(req: Req) {
  requireStepUp(req);
  return reply(201, req.app.joins.openDoor(req.at));
}

function ask(req: Req) {
  const b = bodyOf(req);
  const door = optStr(b, "door", { max: 200 });
  const accountProof = optStr(b, "accountProof", { max: 200 });
  if ((door === undefined) === (accountProof === undefined)) throw invalid("door", "one_of_door_and_accountProof");
  const wanted: CreateJoinRequest = {
    name: str(b, "name", NAME),
    os: str(b, "os", { pattern: /^(darwin|linux|windows)$/ }) as CreateJoinRequest["os"],
    arch: str(b, "arch", { pattern: /^(arm64|amd64)$/ }) as CreateJoinRequest["arch"],
    appVersion: str(b, "appVersion", SEMVER),
    ...hashes(b),
    ...(b["sealKey"] === undefined ? {} : { sealKey: str(b, "sealKey", { pattern: SEAL_KEY }) }),
    ...(b["roomBytes"] === undefined ? {} : { roomBytes: int(b, "roomBytes", { min: 0 }) }),
    ...(door === undefined ? {} : { door }),
    ...(accountProof === undefined ? {} : { accountProof }),
  };
  return reply(201, req.app.joins.ask(wanted, req.call.auth.ip, req.at));
}

function state(req: Req) {
  const out = req.app.joins.state(id(req), req.at);
  if (out.state === "asks") req.app.quota.check(req.at); // nobody can say yes today, so nobody waits for it (D-1126)
  return reply(200, out);
}

function again(req: Req) {
  const b = bodyOf(req);
  return reply(200, req.app.joins.again(id(req), { claim: claimOf(b), ...hashes(b) }, req.call.auth.ip, req.at));
}

function device(req: Req) {
  const b = bodyOf(req);
  const oldTokenSha256 = optStr(b, "oldTokenSha256", HASH);
  return reply(201, req.app.joins.letIn(id(req), { claim: claimOf(b), ...(oldTokenSha256 === undefined ? {} : { oldTokenSha256 }) }, req.call.auth, req.at));
}

function withdraw(req: Req) {
  req.app.joins.withdraw(id(req), claimOf(bodyOf(req)), req.call.auth.ip, req.at);
  return reply(204);
}

async function yesOptions(req: Req) {
  const { app, at } = req;
  const number = str(bodyOf(req), "number", NUMBER);
  const { requestId, claimSha256, numberSha256, sealKey, name } = app.joins.asking(id(req), at);
  const key = sealKey === undefined ? {} : { numberSha256, sealKey };
  return reply(200, await askForYes(req, "join", (by) => joinText({ ...by, host: app.rpId, requestId, claimSha256, ...key, name, number }), sealKey !== undefined));
}

async function giveYes(req: Req) {
  const { app, at } = req;
  app.joins.asking(id(req), at); // else the ceremony is gone, and the answer would only say that it is
  const yes = (await verifyAssertion(req, "join-yes")).yes!;
  if ((JSON.parse(yes.statement) as { requestId: string }).requestId !== id(req)) throw invalid("ceremonyId", "another_request");
  return reply(200, app.joins.yes(id(req), yes, at));
}

function deny(req: Req) {
  req.app.joins.deny(id(req));
  return reply(204);
}

export function joinRoutes(): Route[] {
  return [
    route("POST", "/v1/join-doors", ["web"], openDoor),
    route("POST", "/v1/join-requests", ["none"], ask),
    route("GET", "/v1/join-requests/{id}", ["none"], state),
    route("POST", "/v1/join-requests/{id}/again", ["none"], again),
    route("POST", "/v1/join-requests/{id}/device", ["none"], device),
    route("POST", "/v1/join-requests/{id}/withdraw", ["none"], withdraw),
    route("POST", "/v1/join-requests/{id}/yes/options", ["web"], yesOptions),
    route("POST", "/v1/join-requests/{id}/yes", ["web"], giveYes),
    route("POST", "/v1/join-requests/{id}/deny", ["web"], deny),
  ];
}
