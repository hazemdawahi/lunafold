// The routes of a computer that joins (files-api.md §12, auth.md §4.7); joins.ts has the rules.
import { DEFAULTS, joinText, type CreateJoinRequest, type JoinClaim, type Signed } from "../../../contracts/ts/src/index.ts";
import type { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { SEAL_KEY } from "../../../contracts/ts/src/values.ts";
import { bodyOf, int, invalid, isDevice, notFound, optStr, queryInt, reply, requireStepUp, route, str, type Req, type Route } from "./http.ts";
import { isRecord } from "../lib/json.ts";
import { JOIN_STEPS, type JoinStep } from "./join-steps.ts";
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

const computer = (b: Record<string, unknown>) => ({
  os: str(b, "os", { pattern: /^(darwin|linux|windows)$/ }) as CreateJoinRequest["os"],
  arch: str(b, "arch", { pattern: /^(arm64|amd64)$/ }) as CreateJoinRequest["arch"],
  appVersion: str(b, "appVersion", SEMVER),
});

// ---- with signatures (trust.md §15) --------------------------------------------------------------------------------------

/** 32 bytes and 65 bytes, base64url without padding. */
const KEY32 = { pattern: /^[A-Za-z0-9_-]{43}$/ };
const KEY65 = { pattern: /^[A-Za-z0-9_-]{87}$/ };

function askWithKeys(req: Req, b: Record<string, unknown>) {
  const wanted = {
    ...computer(b),
    claimSha256: str(b, "claimSha256", HASH),
    accountProof: str(b, "accountProof", { max: 200 }),
    ...(b["roomBytes"] === undefined ? {} : { roomBytes: int(b, "roomBytes", { min: 0 }) }),
  };
  return reply(201, req.app.joins.askWithKeys(wanted, req.call.auth.ip, req.at));
}

/** The form alone: whether it is good only the other computer can say. */
function signedOf(b: Record<string, unknown>, field: string): Signed {
  const s = b[field];
  if (!isRecord(s) || typeof s["text"] !== "string" || typeof s["by"] !== "string" || typeof s["with"] !== "string") throw invalid(field, "form");
  if (new TextEncoder().encode(s["text"]).byteLength > DEFAULTS.trustListMaxBytes) throw invalid(field, "length");
  return s as unknown as Signed;
}

function stepBody(step: JoinStep, b: Record<string, unknown>): unknown {
  switch (step) {
    case "commit":
      return { name: str(b, "name", NAME), day: str(b, "day", KEY32), seal: str(b, "seal", KEY65), commit: str(b, "commit", HASH) };
    case "answer":
      return { list: signedOf(b, "list"), nonce: str(b, "nonce", KEY32) };
    case "open":
      return { nonce: str(b, "nonce", KEY32) };
    case "ready":
      return { ready: signedOf(b, "ready") };
    case "no":
      return { why: str(b, "why", { pattern: /^(number|person|code)$/ }) };
  }
}

/** The request, for the computer that made it or one that is on. */
function party(req: Req) {
  const { app, principal } = req;
  if (isDevice(principal) && principal.deviceKind === "laptop") return { j: app.joins.steps.find(id(req)) ?? notFound("no such request"), by: principal.id };
  return { j: ownRequest(req), by: undefined };
}

function ownRequest(req: Req) {
  const claim = req.call.auth.joinClaim;
  try {
    return req.app.joins.steps.mine(id(req), claim ?? undefined);
  } catch (err) {
    req.app.quota.check(req.at);
    throw req.app.rate.fail("code", req.call.auth.ip, req.at, err as FilesError); // counted, as any wrong code
  }
}

function putStep(req: Req) {
  const step = req.params["step"] as JoinStep;
  if (!JOIN_STEPS.includes(step)) notFound("no such step");
  const { j, by } = party(req);
  if (step !== "no" && (step === "answer") !== (by !== undefined)) throw invalid("step", "of_the_other_side");
  req.app.joins.steps.put(j, step, stepBody(step, bodyOf(req)), by, req.at);
  return reply(204);
}

/** The lists for a computer that has no token yet: whoever holds the Cloudflare account can read them anyway. */
function lists(req: Req) {
  const j = ownRequest(req);
  return reply(200, req.app.joins.steps.listsAfter(j, queryInt(req.query, "after", { min: 0 }) ?? 0, req.at));
}

async function putList(req: Req) {
  const j = ownRequest(req);
  const n = Number(req.params["n"]);
  if (!Number.isSafeInteger(n) || n < 1) throw invalid("n", "integer");
  await req.app.joins.steps.putList(j, n, signedOf({ list: bodyOf(req) }, "list"), req.at);
  return reply(204);
}

// ---- without a list of machines (auth.md §4.7) ----------------------------------------------------------------------------

function openDoor(req: Req) {
  requireStepUp(req);
  return reply(201, req.app.joins.openDoor(req.at));
}

function ask(req: Req) {
  const b = bodyOf(req);
  if (b["numberSha256"] === undefined && b["door"] === undefined) return askWithKeys(req, b);
  req.app.quota.check(req.at);
  const door = optStr(b, "door", { max: 200 });
  const accountProof = optStr(b, "accountProof", { max: 200 });
  if ((door === undefined) === (accountProof === undefined)) throw invalid("door", "one_of_door_and_accountProof");
  const wanted: CreateJoinRequest = {
    name: str(b, "name", NAME),
    ...computer(b),
    ...hashes(b),
    ...(b["sealKey"] === undefined ? {} : { sealKey: str(b, "sealKey", { pattern: SEAL_KEY }) }),
    ...(b["roomBytes"] === undefined ? {} : { roomBytes: int(b, "roomBytes", { min: 0 }) }),
    ...(door === undefined ? {} : { door }),
    ...(accountProof === undefined ? {} : { accountProof }),
  };
  return reply(201, req.app.joins.ask(wanted, req.call.auth.ip, req.at));
}

function state(req: Req) {
  if (req.app.joins.steps.find(id(req)) !== null) return reply(200, req.app.joins.steps.view(party(req).j, req.at));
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
    // With the recovery code a lost computer is taken off, also after the hub's day: these ask for the day themselves (D-1129).
    { ...route("POST", "/v1/join-requests", ["none"], ask), ownDay: true },
    { ...route("PUT", "/v1/join-requests/{id}/steps/{step}", ["none", "laptop"], putStep), ownDay: true },
    route("GET", "/v1/join-requests/{id}/trust", ["none"], lists),
    { ...route("PUT", "/v1/join-requests/{id}/trust/{n}", ["none"], putList), ownDay: true },
    route("GET", "/v1/join-requests/{id}", ["none"], state),
    route("POST", "/v1/join-requests/{id}/again", ["none"], again),
    route("POST", "/v1/join-requests/{id}/device", ["none"], device),
    route("POST", "/v1/join-requests/{id}/withdraw", ["none"], withdraw),
    route("POST", "/v1/join-requests/{id}/yes/options", ["web"], yesOptions),
    route("POST", "/v1/join-requests/{id}/yes", ["web"], giveYes),
    route("POST", "/v1/join-requests/{id}/deny", ["web"], deny),
  ];
}
